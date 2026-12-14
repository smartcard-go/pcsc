package pcsc

import (
	"context"
	"errors"
	"runtime"

	"github.com/smartcard-go/pcsc/internal/scard"
)

// Readers lists the attached readers, or fails with [ErrNoReadersAvailable].
func Readers() ([]Reader, error) { return ReadersContext(context.Background()) }

// ReadersContext is [Readers], honoring cancellation of ctx.
func ReadersContext(ctx context.Context) ([]Reader, error) { return ReadersInContext(ctx, "") }

// ReadersIn lists the readers in a group, as [ReaderGroups] names them, or all of
// them for "". It fails with [ErrNoReadersAvailable] when there are none.
func ReadersIn(group string) ([]Reader, error) { return ReadersInContext(context.Background(), group) }

// ReadersInContext is [ReadersIn], honoring cancellation of ctx.
func ReadersInContext(ctx context.Context, group string) ([]Reader, error) {
	names, err := listed(ctx, func(svc service, sc scard.Context) ([]string, error) { return svc.readers(sc, group) })
	if err != nil {
		return nil, err
	}
	readers := make([]Reader, len(names))
	for i, name := range names {
		readers[i] = Reader(name)
	}
	return readers, nil
}

// ReaderGroups names the reader groups the service keeps.
func ReaderGroups() ([]string, error) { return ReaderGroupsContext(context.Background()) }

// ReaderGroupsContext is [ReaderGroups], honoring cancellation of ctx.
func ReaderGroupsContext(ctx context.Context) ([]string, error) {
	return listed(ctx, service.groups)
}

func listed(ctx context.Context, list func(service, scard.Context) ([]string, error)) ([]string, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	svc, err := connectService()
	if err != nil {
		return nil, err
	}
	sc, err := svc.establish()
	if err != nil {
		return nil, err
	}
	names, err := list(svc, sc)
	if err := errors.Join(err, svc.release(sc)); err != nil {
		return nil, err
	}
	return names, nil
}

// Connect connects to the card in the reader without beginning a transaction.
// It fails with [ErrNoSmartcard] if the reader is empty.
func (r Reader) Connect(ctx context.Context, opts ...Option) (*Conn, error) {
	svc, err := connectService()
	if err != nil {
		return nil, err
	}
	cfg := defaults
	for _, opt := range opts {
		opt(&cfg)
	}
	if cfg.share == Direct {
		cfg.protocols = 0
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	c := newConn(&link{svc: svc, reader: r, cfg: cfg})
	// Connecting cannot be interrupted, so a card that arrives late is closed.
	card, _, err := detach(ctx, func() (*Conn, error) {
		if err := c.link.open(ctx); err != nil {
			return nil, errors.Join(err, c.link.releaseContext())
		}
		c.cleanup = runtime.AddCleanup(c, (*link).leaked, c.link)
		return c, nil
	}, func(late *Conn, err error) {
		if err == nil {
			_ = late.Close() // nobody left to tell
		}
	})
	return card, err
}
