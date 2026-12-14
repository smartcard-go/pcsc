package pcsc

import (
	"bytes"
	"context"
	"fmt"
	"io/fs"
	"sync"
)

// Tx is the card as one transaction sees it. After the work it was handed to
// returns, every call fails with [ErrTxEnded]. It is safe for concurrent use.
type Tx struct {
	conn  *Conn
	fresh bool

	mu    sync.Mutex
	ended bool
}

// Fresh reports whether this is the first transaction since the connection was
// made, or since the card in its reader was reset, removed or replaced. Anything
// an earlier transaction left on the card is gone, and the card may be a
// different one.
func (t *Tx) Fresh() bool { return t.fresh }

// Transmit sends a command and returns the card's answer.
//
// A transmit cannot be interrupted, so it runs on its own goroutine and
// Transmit stops waiting when ctx ends or the exchange timeout passes. See
// [ErrAbandoned].
func (t *Tx) Transmit(ctx context.Context, command []byte) ([]byte, error) {
	if len(command) == 0 {
		return nil, fmt.Errorf("pcsc: empty command: %w", fs.ErrInvalid)
	}
	if t.conn.link.cfg.share == Direct {
		return nil, ErrDirect
	}
	cmd := bytes.Clone(command)
	return t.exchange(ctx, "transmit", cmd, func(c *link) ([]byte, error) { return c.transmit(cmd) })
}

// Control sends a command to the reader itself, as a driver escape. It is
// bounded as [Tx.Transmit] is.
func (t *Tx) Control(ctx context.Context, code ControlCode, in []byte) ([]byte, error) {
	buf := bytes.Clone(in)
	return t.exchange(ctx, "control", buf, func(c *link) ([]byte, error) { return c.control(code, buf) })
}

// Attribute reads a property of the reader or card, such as its vendor name. The
// answer is the driver's bytes: text comes with a trailing NUL. A driver answers
// only the attributes it has, and fails with [ErrUnsupportedFeature] for the
// rest. It is bounded as [Tx.Transmit] is.
func (t *Tx) Attribute(ctx context.Context, a Attribute) ([]byte, error) {
	return t.exchange(ctx, "attribute "+a.String(), nil, func(c *link) ([]byte, error) { return c.attribute(a) })
}

// SetAttribute writes a property of the reader or card. Few drivers allow any,
// and the rest fail with [ErrUnsupportedFeature]. It is bounded as [Tx.Transmit]
// is.
func (t *Tx) SetAttribute(ctx context.Context, a Attribute, value []byte) error {
	buf := bytes.Clone(value)
	_, err := t.exchange(ctx, "set attribute "+a.String(), buf, func(c *link) ([]byte, error) {
		return nil, c.setAttribute(a, buf)
	})
	return err
}

// Status reports the reader, protocol and ATR of the card.
func (t *Tx) Status() (Status, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.ended {
		return Status{}, ErrTxEnded
	}
	c := t.conn
	if c.abandoned.Load() {
		return Status{}, ErrAbandoned
	}
	if c.inflight != nil {
		select {
		case <-c.inflight:
			c.inflight = nil
		default:
			return Status{}, ErrPendingCommand
		}
	}
	return c.link.status()
}

func (t *Tx) exchange(ctx context.Context, op string, request []byte, call func(*link) ([]byte, error)) ([]byte, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.ended {
		return nil, ErrTxEnded
	}
	return t.conn.exchange(ctx, op, request, call)
}

func (t *Tx) expire() {
	t.mu.Lock()
	t.ended = true
	t.mu.Unlock()
}
