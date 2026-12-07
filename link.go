package pcsc

import (
	"context"
	"encoding/hex"
	"errors"
	"log/slog"
	"slices"
	"time"

	"github.com/smartcard-go/pcsc/internal/scard"
)

const maxLate = 8

// link is a Conn's handle on the service. It is not safe for concurrent use:
// the Conn's token guards it.
type link struct {
	svc    service
	reader Reader
	cfg    config

	sctx      scard.Context
	hasCtx    bool
	handle    scard.Handle
	agreed    Protocol
	connected bool
	fresh     bool // connected since the last transaction began

	// late holds failures nobody could be told of when they happened, for
	// Close to report; only the last maxLate are kept.
	late []error
}

// debugging reports whether the logger takes debug records for ctx, so that
// nothing is formatted for one that would drop them.
func (c *link) debugging(ctx context.Context) bool {
	return c.cfg.logger != nil && c.cfg.logger.Enabled(ctx, slog.LevelDebug)
}

func (c *link) debug(ctx context.Context, msg string, attrs ...slog.Attr) {
	c.log(ctx, slog.LevelDebug, msg, attrs)
}

func (c *link) warn(ctx context.Context, msg string, attrs ...slog.Attr) {
	c.log(ctx, slog.LevelWarn, msg, attrs)
}

func (c *link) log(ctx context.Context, level slog.Level, msg string, attrs []slog.Attr) {
	if c.cfg.logger == nil || !c.cfg.logger.Enabled(ctx, level) {
		return
	}
	c.cfg.logger.LogAttrs(ctx, level, msg, append([]slog.Attr{slog.String("reader", string(c.reader))}, attrs...)...)
}

func (c *link) logExchange(ctx context.Context, op string, request, response []byte, err error, took time.Duration) {
	if !c.debugging(ctx) {
		return
	}
	attrs := []slog.Attr{slog.String("op", op), slog.Duration("took", took)}
	if c.cfg.payloads {
		attrs = append(attrs, slog.String("command", hex.EncodeToString(request)), slog.String("response", hex.EncodeToString(response)))
	} else {
		attrs = append(attrs, slog.Int("command_len", len(request)), slog.Int("response_len", len(response)))
	}
	if err != nil {
		attrs = append(attrs, slog.String("error", err.Error()))
	}
	c.debug(ctx, "exchange", attrs...)
}

func (c *link) leaked() {
	c.warn(context.Background(), "pcsc: a Conn was collected without Close; releasing it")
	_ = c.close() // nobody is left to tell
}

// open connects, retrying once under a new context if the service stopped under
// the old one.
func (c *link) open(ctx context.Context) error {
	err := c.connect()
	if serviceGone(err) {
		_ = c.releaseContext() // the dead context can only say so again
		err = c.connect()
	}
	if err == nil {
		c.connected, c.fresh = true, true
		c.debug(ctx, "connected", slog.String("protocol", c.agreed.String()), slog.String("share", c.cfg.share.String()))
	}
	return err
}

func (c *link) connect() error {
	if !c.hasCtx {
		ctx, err := c.svc.establish()
		if err != nil {
			return err
		}
		c.sctx, c.hasCtx = ctx, true
	}
	h, agreed, err := c.svc.connect(c.sctx, c.reader, c.cfg.share, c.cfg.protocols)
	if c.cfg.share == Direct && errors.Is(err, ErrInvalidValue) {
		// macOS will not connect directly without a protocol named, though
		// none is used.
		h, agreed, err = c.svc.connect(c.sctx, c.reader, c.cfg.share, AnyProtocol)
	}
	if err == nil {
		c.handle, c.agreed = h, agreed
		if c.cfg.share == Direct {
			c.agreed = 0
		}
	}
	return err
}

// begin starts a transaction, reconnecting once if the card was reset or
// removed since the last one.
func (c *link) begin(ctx context.Context) error {
	if c.cfg.share == Direct {
		// With no protocol there is nothing to take a transaction for, and
		// without a card there may be nothing to take it on.
		if c.connected {
			return nil
		}
		return c.open(ctx)
	}
	if !c.connected {
		if err := c.open(ctx); err != nil {
			return err
		}
	}
	err := c.svc.begin(c.handle)
	if !cardGone(err) {
		return err
	}
	c.debug(ctx, "the card was reset or removed; connecting again")
	c.drop(ctx)
	if err := c.open(ctx); err != nil {
		return err
	}
	return c.svc.begin(c.handle)
}

func (c *link) end(d Disposition) error {
	if c.cfg.share == Direct {
		return nil
	}
	return c.svc.end(c.handle, d)
}

func (c *link) endOrDrop(ctx context.Context, d Disposition) {
	if err := c.end(d); err != nil {
		c.note(err)
		c.drop(ctx)
	}
}

func (c *link) transmit(command []byte) ([]byte, error) {
	return c.svc.transmit(c.handle, c.agreed, command)
}

func (c *link) control(code ControlCode, in []byte) ([]byte, error) {
	return c.svc.control(c.handle, code, in)
}

func (c *link) attribute(a Attribute) ([]byte, error) { return c.svc.attribute(c.handle, a) }

func (c *link) setAttribute(a Attribute, value []byte) error {
	return c.svc.setAttribute(c.handle, a, value)
}

func (c *link) status() (Status, error) { return c.svc.status(c.handle) }

func (c *link) drop(ctx context.Context) {
	if c.connected {
		c.debug(ctx, "dropped the connection")
		c.note(c.svc.disconnect(c.handle, Leave))
		c.connected = false
	}
}

func (c *link) releaseContext() error {
	if !c.hasCtx {
		return nil
	}
	c.hasCtx, c.connected = false, false
	return c.svc.release(c.sctx)
}

func (c *link) close() error {
	var err error
	if c.connected {
		err = c.svc.disconnect(c.handle, c.cfg.closeWith)
		c.connected = false
	}
	err = errors.Join(err, c.releaseContext(), errors.Join(c.late...))
	// Close takes no context, so this logs without one.
	if l := c.cfg.logger; l != nil {
		l.Debug("closed", "reader", string(c.reader), "error", err)
	}
	return err
}

// note records a failure nobody can be told of. A card that has gone is the
// ordinary reason a transaction cannot end, so it is not one.
func (c *link) note(err error) {
	if err == nil || cardGone(err) {
		return
	}
	if len(c.late) == maxLate {
		c.late = slices.Delete(c.late, 0, 1)
	}
	c.late = append(c.late, err)
}
