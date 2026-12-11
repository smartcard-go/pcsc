package pcsc

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"runtime"
	"sync"
	"sync/atomic"
	"time"
)

// Conn is a connection to one reader, which keeps working as cards come and go:
// [Tx.Fresh] says when the card may be a different one. It holds no
// transaction, so other applications can use the card between calls of
// [Conn.Do]. It is safe for concurrent use; transactions run one at a time.
type Conn struct {
	link *link

	// cleanup releases the connection if the Conn is collected without Close.
	cleanup runtime.Cleanup

	// token is held by whoever is using link: a transaction, a begin its caller
	// gave up on, or Close.
	token    chan struct{}
	tornDown bool
	inflight chan struct{} // closed when an outstanding exchange returns

	closed    atomic.Bool
	abandoned atomic.Bool

	wakeMu sync.Mutex
	wake   chan struct{} // closed and replaced when the connection is closed or abandoned
}

func newConn(c link) *Conn {
	return &Conn{link: &c, token: make(chan struct{}, 1), wake: make(chan struct{})}
}

// Reader is the reader the card is in.
func (c *Conn) Reader() Reader { return c.link.reader }

// Do holds the card for the length of work and returns what work returns. The
// result of a failed Do is the zero value.
//
// Waiting for another application's transaction is bounded by ctx, and every
// failure before work runs wraps [ErrNotBegun]. A failure inside work is never
// retried, since work may already have changed the card.
func (c *Conn) Do[T any](ctx context.Context, work func(*Tx) (T, error), opts ...TxOption) (T, error) {
	var out T
	err := c.run(ctx, func(tx *Tx) (err error) {
		out, err = work(tx)
		return err
	}, opts)
	if err != nil {
		var zero T
		return zero, err
	}
	return out, nil
}

// Transact holds the card for the length of work, as [Conn.Do] does when work
// returns only an error. Having a non-generic method allows *Conn to satisfy
// transport interfaces such as github.com/smartcard-go/piv.Transport[*Tx].
func (c *Conn) Transact(ctx context.Context, work func(*Tx) error) error {
	return c.run(ctx, work, nil)
}

var errPanicked = errors.New("pcsc: the transaction's work panicked")

func (c *Conn) run(ctx context.Context, work func(*Tx) error, opts []TxOption) error {
	cfg := txConfig{end: c.link.cfg.endWith}
	for _, opt := range opts {
		opt(&cfg)
	}
	if err := ctx.Err(); err != nil {
		return cmp.Or(c.usable(), fmt.Errorf("%w: %w", ErrNotBegun, err))
	}
	if err := c.await(ctx); err != nil {
		return err
	}
	if err := c.usable(); err != nil {
		c.release()
		return err
	}

	_, gaveUp, err := detach(ctx, func() (struct{}, error) {
		return struct{}{}, c.link.begin(ctx)
	}, func(_ struct{}, err error) {
		if err == nil {
			c.link.endOrDrop(context.WithoutCancel(ctx), Leave)
		}
		c.release()
	})
	if err != nil {
		if !gaveUp {
			c.release()
		}
		return fmt.Errorf("%w: %w", ErrNotBegun, err)
	}

	tx := &Tx{conn: c, fresh: c.link.fresh}
	c.link.fresh = false
	func() {
		defer func() {
			if p := recover(); p != nil {
				_ = c.finish(ctx, tx, errPanicked, cfg.end) // the panic is the failure
				panic(p)
			}
		}()
		err = work(tx)
	}()
	return c.finish(ctx, tx, err, cfg.end)
}

func (c *Conn) await(ctx context.Context) error {
	for {
		c.wakeMu.Lock()
		wake := c.wake
		c.wakeMu.Unlock()
		if err := c.usable(); err != nil {
			return err
		}
		select {
		case c.token <- struct{}{}:
			return nil
		case <-wake:
		case <-ctx.Done():
			return fmt.Errorf("%w: %w", ErrNotBegun, ctx.Err())
		}
	}
}

func (c *Conn) wakeWaiters() {
	c.wakeMu.Lock()
	close(c.wake)
	c.wake = make(chan struct{})
	c.wakeMu.Unlock()
}

func (c *Conn) abandon(ctx context.Context) {
	c.link.warn(ctx, "pcsc: an exchange timed out; the connection is abandoned until it returns",
		slog.Duration("timeout", c.link.cfg.exchangeTimeout))
	c.abandoned.Store(true)
	c.wakeWaiters()
}

func (c *Conn) usable() error {
	switch {
	case c.abandoned.Load():
		return ErrAbandoned
	case c.closed.Load():
		return ErrClosed
	}
	return nil
}

func (c *Conn) finish(ctx context.Context, tx *Tx, err error, end Disposition) error {
	tx.expire()
	if c.inflight != nil {
		// An exchange the work gave up on still holds the handle; ending now
		// would queue behind it.
		go c.endWhenAnswered(context.WithoutCancel(ctx), c.inflight, end)
		if c.abandoned.Load() && !errors.Is(err, ErrAbandoned) {
			err = errors.Join(err, ErrAbandoned)
		}
		return err
	}
	// A failure to end after successful work is not the work's: it goes to Close.
	if endErr := c.link.end(end); cardGone(err) || endErr != nil {
		c.link.note(endErr)
		c.link.drop(ctx)
	} else if end != Leave {
		c.link.fresh = true
	}
	c.release()
	return err
}

// endWhenAnswered ends the transaction once the exchange the work gave up on
// returns. Past the timeout the connection is abandoned so nobody queues behind
// it.
// ctx is not canceled: the caller has gone, and it only carries what to log.
func (c *Conn) endWhenAnswered(ctx context.Context, returned <-chan struct{}, end Disposition) {
	if !c.abandoned.Load() {
		bounded, cancel := c.bound(ctx)
		select {
		case <-returned:
		case <-bounded.Done():
			c.abandon(ctx)
		}
		cancel()
	}
	<-returned
	c.inflight = nil
	c.abandoned.Store(false)
	c.link.endOrDrop(ctx, end)
	c.release()
}

// release gives the token back, and does the teardown Close left to it if Close
// found the card busy.
func (c *Conn) release() {
	<-c.token
	if !c.closed.Load() {
		return
	}
	select {
	case c.token <- struct{}{}:
		_ = c.teardown() // nobody left to tell
		<-c.token
	default:
	}
}

func (c *Conn) teardown() error {
	if c.tornDown {
		return nil
	}
	c.tornDown = true
	return c.link.close()
}

// Close lets go of the card and is idempotent. It reports what failed in doing
// so, and failures that happened earlier where no caller could be told.
//
// It does not wait: work still running lets go when it finishes, and what fails
// then is not reported.
func (c *Conn) Close() error {
	if c.closed.Swap(true) {
		return nil
	}
	c.cleanup.Stop()
	c.wakeWaiters()
	select {
	case c.token <- struct{}{}:
		defer func() { <-c.token }()
		return c.teardown()
	default:
		if c.abandoned.Load() {
			return ErrAbandoned
		}
		return nil
	}
}

// bound limits ctx to the exchange timeout. Running out of it is the cause
// [ErrAbandoned]; ctx ending first is not.
func (c *Conn) bound(ctx context.Context) (context.Context, context.CancelFunc) {
	if d := c.link.cfg.exchangeTimeout; d > 0 {
		return context.WithTimeoutCause(ctx, d, ErrAbandoned)
	}
	return ctx, func() {}
}

// giveUp is the error for an exchange that stopped waiting. Only the timeout
// abandons the connection: a caller giving up says nothing about it.
func (c *Conn) giveUp(ctx, bounded context.Context, what string) error {
	if errors.Is(context.Cause(bounded), ErrAbandoned) {
		c.abandon(ctx)
		return fmt.Errorf("%w (after %s)", ErrAbandoned, c.link.cfg.exchangeTimeout)
	}
	return fmt.Errorf("pcsc: %s: %w", what, ctx.Err())
}

// exchange runs a call that cannot be interrupted on its own goroutine and
// stops waiting for it when ctx ends or the timeout passes. The call keeps the
// handle: the next exchange and the end of the transaction wait for it.
func (c *Conn) exchange(ctx context.Context, op string, request []byte, call func(*link) ([]byte, error)) ([]byte, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if c.abandoned.Load() {
		return nil, ErrAbandoned
	}
	if err := c.awaitInflight(ctx); err != nil {
		return nil, err
	}

	bounded, cancel := c.bound(ctx)
	defer cancel()

	returned := make(chan struct{})
	reply, gaveUp, err := detach(bounded, func() ([]byte, error) {
		defer clear(request)
		if !c.link.debugging(ctx) {
			return call(c.link)
		}
		start := time.Now()
		reply, err := call(c.link)
		c.link.logExchange(ctx, op, request, reply, err, time.Since(start))
		return reply, err
	}, func([]byte, error) { close(returned) })
	if gaveUp {
		c.inflight = returned
		return nil, c.giveUp(ctx, bounded, "stopped waiting for the card, which still has the command")
	}
	return reply, err
}

func (c *Conn) awaitInflight(ctx context.Context) error {
	if c.inflight == nil {
		return nil
	}
	bounded, cancel := c.bound(ctx)
	defer cancel()
	select {
	case <-c.inflight:
		c.inflight = nil
		return nil
	case <-bounded.Done():
		return c.giveUp(ctx, bounded, "the card still has an earlier command")
	}
}
