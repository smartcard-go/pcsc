package pcsc

import (
	"context"
	"errors"
	"iter"
	"runtime"
	"time"

	"github.com/smartcard-go/pcsc/internal/scard"
	"github.com/smartcard-go/pcsc/internal/watch"
)

const (
	// scanInterval is how often a platform without a reader-attach event looks
	// for new readers. A token that is its own reader is one, so this is the
	// delay a person sees on plugging it in.
	scanInterval = 250 * time.Millisecond

	// pollInterval is the first retry after the service is down; it backs off
	// to maxBackoff.
	pollInterval = 500 * time.Millisecond
	maxBackoff   = 5 * time.Second

	// maxWait bounds a wait that the PnP pseudo-reader wakes. It is finite
	// because a cancel that arrives before the wait begins is not remembered.
	maxWait = time.Minute
)

var errEnded = errors.New("pcsc: the watch ended")

// Watch reports cards arriving and leaving, starting with the readers that
// already hold one.
//
// It waits on the service's own events. macOS has no reader-attach event, so
// there new readers are found by listing again every scanInterval. The watch
// survives the service stopping and starting.
//
// The sequence runs in the caller's goroutine and ends without an error when
// ctx does. Any other error is its last element.
func Watch(ctx context.Context) iter.Seq2[Event, error] {
	return func(yield func(Event, error) bool) {
		svc, err := connectService()
		if err != nil {
			yield(Event{}, err)
			return
		}
		w := &watcher{svc: svc, tracker: watch.New(), yield: yield, pnp: svc.caps().PnPNotification}
		if err := w.loop(ctx); err != nil && ctx.Err() == nil && !errors.Is(err, errEnded) {
			yield(Event{}, err)
		}
	}
}

type watcher struct {
	svc     service
	tracker *watch.Tracker
	yield   func(Event, error) bool

	pnp        string // pseudo-reader in the wait set; empty if none or rejected
	pnpProven  bool   // a PnP wait has succeeded
	leftBehind <-chan struct{}
}

func (w *watcher) emit(ctx context.Context, changes []watch.Change) bool {
	for _, c := range changes {
		if ctx.Err() != nil || !w.yield(Event{Reader: Reader(c.Reader), State: CardState(c.Card), ATR: ATR(c.ATR)}, nil) {
			return false
		}
	}
	return true
}

func (w *watcher) loop(ctx context.Context) error {
	for {
		hctx, err := w.establish(ctx)
		if err != nil {
			return err
		}
		release := func() {}
		if w.svc.caps().CancelUnblocksWait {
			release = cancelOnDone(ctx, func() { _ = w.svc.cancel(hctx) })
		}
		err = w.session(ctx, hctx)
		release()
		err = errors.Join(err, w.letGo(hctx))

		if ctx.Err() != nil || !serviceGone(err) {
			return err
		}
		if !w.emit(ctx, w.tracker.Drain()) {
			return errEnded
		}
		if err := sleep(ctx, pollInterval); err != nil {
			return err
		}
	}
}

// letGo releases the context, once a wait that ctx cut short has returned. If
// waits can be canceled it keeps cancelling it: a cancel that came before the
// wait began is lost.
func (w *watcher) letGo(hctx scard.Context) error {
	leftBehind := w.leftBehind
	if leftBehind == nil {
		return w.svc.release(hctx)
	}
	w.leftBehind = nil
	canCancel := w.svc.caps().CancelUnblocksWait
	go func() {
		for canCancel {
			select {
			case <-leftBehind:
				canCancel = false
			case <-time.After(scanInterval):
				_ = w.svc.cancel(hctx)
			}
		}
		<-leftBehind
		_ = w.svc.release(hctx)
	}()
	return nil
}

// wait runs GetStatusChange so that ctx can end it at once even where it
// cannot be canceled. A wait left behind keeps the context until it returns.
func (w *watcher) wait(ctx context.Context, hctx scard.Context, timeout time.Duration, set []scard.ReaderState) error {
	returned := make(chan struct{})
	_, gaveUp, err := detach(ctx, func() (struct{}, error) {
		return struct{}{}, w.svc.statusChange(hctx, timeout, set)
	}, func(struct{}, error) { close(returned) })
	if gaveUp {
		w.leftBehind = returned
	}
	return err
}

func (w *watcher) session(ctx context.Context, hctx scard.Context) error {
	gone := false // the last wait failed because a reader had gone
	for {
		if err := ctx.Err(); err != nil {
			return err
		}

		names, err := w.svc.readers(hctx, "")
		if errors.Is(err, ErrNoReadersAvailable) {
			names, err = nil, nil
		}
		if err != nil {
			return err
		}
		if !w.emit(ctx, w.tracker.Sync(names)) {
			return errEnded
		}

		set := w.tracker.WaitSet(names, w.pnp)
		if len(set) == 0 {
			if err := sleep(ctx, scanInterval); err != nil {
				return err
			}
			continue
		}

		ready, err := w.waitStep(ctx, hctx, set, &gone)
		if err != nil {
			return err
		}
		if !ready {
			continue
		}
		if !w.emit(ctx, w.tracker.Absorb(names, w.pnp, set)) {
			return errEnded
		}
	}
}

func (w *watcher) waitStep(ctx context.Context, hctx scard.Context, set []scard.ReaderState, gone *bool) (bool, error) {
	timeout := scanInterval
	if w.pnp != "" {
		timeout = maxWait
	}
	switch err := w.wait(ctx, hctx, timeout, set); {
	case errors.Is(err, ErrTimeout):
		*gone = false
		return false, nil
	case errors.Is(err, ErrCancelled):
		return false, ctx.Err()
	case errors.Is(err, ErrUnknownReader) && w.pnp != "" && !w.pnpProven:
		w.pnp = "" // an old pcsc-lite rejects the pseudo-reader
		return false, nil
	case errors.Is(err, ErrUnknownReader), errors.Is(err, ErrReaderUnavailable):
		// A reader went mid-wait: list again at once, and pause only if
		// it keeps happening.
		if *gone {
			if err := sleep(ctx, pollInterval); err != nil {
				return false, err
			}
		}
		*gone = true
		return false, nil
	case err != nil:
		return false, err
	}
	*gone = false
	w.pnpProven = w.pnpProven || w.pnp != ""
	return true, nil
}

// establish retries while the service may yet appear: with no readers, and on
// macOS with no service, which runs only while a reader is attached.
func (w *watcher) establish(ctx context.Context) (scard.Context, error) {
	wait := pollInterval
	for {
		hctx, err := w.svc.establish()
		retry := errors.Is(err, ErrNoReadersAvailable) ||
			runtime.GOOS == "darwin" && (errors.Is(err, ErrNoService) || errors.Is(err, ErrServiceStopped))
		if err == nil || !retry {
			return hctx, err
		}
		if err := sleep(ctx, wait); err != nil {
			return 0, err
		}
		wait = backoff(wait)
	}
}

func backoff(d time.Duration) time.Duration { return min(2*d, maxBackoff) }

// cancelOnDone runs cancel when ctx ends. Its returned function waits for a
// cancel in flight, unlike AfterFunc's stop: macOS traps if the context is
// released while SCardCancel is still inside the framework.
func cancelOnDone(ctx context.Context, cancel func()) func() {
	finished := make(chan struct{})
	stop := context.AfterFunc(ctx, func() {
		defer close(finished)
		cancel()
	})
	return func() {
		if !stop() {
			<-finished
		}
	}
}

func sleep(ctx context.Context, d time.Duration) error {
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-time.After(d):
		return nil
	}
}
