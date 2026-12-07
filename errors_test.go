package pcsc

import (
	"context"
	"errors"
	"runtime"
	"testing"
	"testing/synctest"
	"time"

	"github.com/smartcard-go/pcsc/internal/scard"
)

// The failures that mean the card has gone are not these: they are met by
// connecting again, and are tested with the transactions.
const (
	codeOther  uint32 = 0x80100011
	codeOther2 uint32 = 0x80100013
)

func wantCode(t *testing.T, what string, err error, code uint32) {
	t.Helper()
	if !errors.Is(err, Code(code)) {
		t.Errorf("%s: %v, want an error matching code %#x", what, err, code)
	}
	if _, ok := errors.AsType[*Error](err); !ok {
		t.Errorf("%s: %T is not a *Error", what, err)
	}
}

func TestConnectFailures(t *testing.T) {
	t.Run("no context", func(t *testing.T) {
		be := useFake(t, scard.Caps{})
		be.AddReader("A", newCard())
		be.FailNext("EstablishContext", codeOther)
		_, err := Reader("A").Connect(t.Context())
		wantCode(t, "Connect", err, codeOther)
	})

	t.Run("a service that stopped is tried again", func(t *testing.T) {
		be := useFake(t, scard.Caps{})
		be.AddReader("A", newCard())
		be.FailNext("Connect", uint32(ErrServiceStopped))
		c, err := Reader("A").Connect(t.Context())
		if err != nil {
			t.Fatalf("Connect: %v", err)
		}
		_ = c.Close()
		if got := be.Calls("EstablishContext"); got != 2 {
			t.Errorf("%d contexts established, want a second after the service stopped", got)
		}
		if ctxs, _ := be.Open(); ctxs != 0 {
			t.Errorf("%d contexts left open", ctxs)
		}
	})

	t.Run("a service that stays stopped is reported", func(t *testing.T) {
		be := useFake(t, scard.Caps{})
		be.AddReader("A", newCard())
		be.FailNext("Connect", uint32(ErrServiceStopped))
		be.FailNext("Connect", uint32(ErrServiceStopped))
		_, err := Reader("A").Connect(t.Context())
		wantCode(t, "Connect", err, uint32(ErrServiceStopped))
	})

	t.Run("no connection", func(t *testing.T) {
		be := useFake(t, scard.Caps{})
		be.AddReader("A", newCard())
		be.FailNext("Connect", uint32(ErrSharingViolation))
		_, err := Reader("A").Connect(t.Context())
		wantCode(t, "Connect", err, uint32(ErrSharingViolation))
		if ctxs, _ := be.Open(); ctxs != 0 {
			t.Errorf("a failed Connect left %d contexts open", ctxs)
		}
	})

	t.Run("and the context will not be released either", func(t *testing.T) {
		be := useFake(t, scard.Caps{})
		be.AddReader("A", newCard())
		be.FailNext("Connect", uint32(ErrSharingViolation))
		be.FailNext("ReleaseContext", codeOther)
		_, err := Reader("A").Connect(t.Context())
		wantCode(t, "the connection failure", err, uint32(ErrSharingViolation))
		wantCode(t, "the release failure", err, codeOther)
	})

	t.Run("no reader", func(t *testing.T) {
		be := useFake(t, scard.Caps{})
		_ = be
		_, err := Reader("nonesuch").Connect(t.Context())
		wantCode(t, "Connect", err, uint32(ErrUnknownReader))
		if !errors.Is(err, ErrReaderUnavailable) {
			t.Errorf("an unknown reader is not an unavailable one: %v", err)
		}
	})
}

func TestReadersFailures(t *testing.T) {
	be := useFake(t, scard.Caps{})
	be.AddReader("A", nil)

	be.FailNext("EstablishContext", codeOther)
	_, err := Readers()
	wantCode(t, "Readers without a context", err, codeOther)

	be.FailNext("ListReaders", codeOther)
	be.FailNext("ReleaseContext", codeOther2)
	_, err = Readers()
	wantCode(t, "the listing", err, codeOther)
	wantCode(t, "the release", err, codeOther2)

	if _, err := Readers(); err != nil {
		t.Errorf("Readers after the failures: %v", err)
	}
}

func TestBeginningFails(t *testing.T) {
	be := useFake(t, scard.Caps{})
	c := open(t, be, newCard())
	ran := false
	work := func(*Tx) (struct{}, error) { ran = true; return struct{}{}, nil }

	be.FailNext("BeginTransaction", codeOther)
	_, err := c.Do(t.Context(), work)
	wantCode(t, "Do", err, codeOther)
	if !errors.Is(err, ErrNotBegun) {
		t.Errorf("Do: %v, want ErrNotBegun", err)
	}
	if ran {
		t.Error("the work ran in a transaction that never began")
	}
	if _, err := c.Do(t.Context(), work); err != nil || !ran {
		t.Errorf("Do after the failure: %v (ran: %v)", err, ran)
	}

	be.FailNext("BeginTransaction", uint32(ErrRemovedCard))
	be.FailNext("BeginTransaction", uint32(ErrRemovedCard))
	ran = false
	_, err = c.Do(t.Context(), work)
	wantCode(t, "Do on a card that keeps going", err, uint32(ErrRemovedCard))
	if !errors.Is(err, ErrNotBegun) || ran {
		t.Errorf("Do: %v (ran: %v), want ErrNotBegun and no work", err, ran)
	}
}

func TestWorkFailuresAreNotRetriedOrHidden(t *testing.T) {
	be := useFake(t, scard.Caps{})
	c := open(t, be, newCard())

	t.Run("transmit", func(t *testing.T) {
		be.FailNext("Transmit", codeOther)
		_, err := c.Do(t.Context(), transmit([]byte{1}))
		wantCode(t, "Transmit", err, codeOther)
		if be.Calls("Transmit") != 1 {
			t.Errorf("%d transmits, want the one that failed", be.Calls("Transmit"))
		}
	})
	t.Run("control", func(t *testing.T) {
		be.FailNext("Control", codeOther)
		_, err := c.Do(t.Context(), func(tx *Tx) ([]byte, error) { return tx.Control(t.Context(), CtlCode(1), nil) })
		wantCode(t, "Control", err, codeOther)
	})
	t.Run("status", func(t *testing.T) {
		be.FailNext("Status", codeOther)
		_, err := c.Do(t.Context(), func(tx *Tx) (Status, error) { return tx.Status() })
		wantCode(t, "Status", err, codeOther)
	})
}

// A card that goes during the work is let go of, and found again by the next
// transaction.
func TestACardGoneDuringTheWorkIsConnectedToAgain(t *testing.T) {
	be := useFake(t, scard.Caps{})
	c := open(t, be, newCard())
	fresh := func() bool {
		f, err := c.Do(t.Context(), func(tx *Tx) (bool, error) { return tx.Fresh(), nil })
		if err != nil {
			t.Fatal(err)
		}
		return f
	}
	fresh()

	be.FailNext("Transmit", uint32(ErrRemovedCard))
	_, err := c.Do(t.Context(), transmit([]byte{1}))
	wantCode(t, "Transmit", err, uint32(ErrRemovedCard))
	if !errors.Is(err, ErrNoSmartcard) {
		t.Errorf("a removed card is not a reader with no card: %v", err)
	}
	if !fresh() {
		t.Error("the transaction after the card went is not fresh")
	}
}

// A transaction that will not end after work that succeeded does not take the
// work's result from it; the failure is Close's to report, and the connection
// is not trusted again.
func TestATransactionThatWillNotEnd(t *testing.T) {
	be := useFake(t, scard.Caps{})
	c := open(t, be, newCard())
	if _, err := c.Do(t.Context(), func(*Tx) (struct{}, error) { return struct{}{}, nil }); err != nil {
		t.Fatal(err)
	}

	be.FailNext("EndTransaction", codeOther)
	got, err := c.Do(t.Context(), func(*Tx) (int, error) { return 7, nil })
	if err != nil || got != 7 {
		t.Fatalf("Do = %d, %v, want the work's result", got, err)
	}
	fresh, err := c.Do(t.Context(), func(tx *Tx) (bool, error) { return tx.Fresh(), nil })
	if err != nil || !fresh {
		t.Errorf("after a transaction that would not end: fresh = %v, %v, want a new connection", fresh, err)
	}

	wantCode(t, "Close", c.Close(), codeOther)
	if err := c.Close(); err != nil {
		t.Errorf("the second Close reported it again: %v", err)
	}
}

func TestAWorkFailureIsNotHiddenByAFailureToEnd(t *testing.T) {
	be := useFake(t, scard.Caps{})
	c := open(t, be, newCard())
	boom := errors.New("boom")

	be.FailNext("EndTransaction", codeOther)
	_, err := c.Do(t.Context(), func(*Tx) (struct{}, error) { return struct{}{}, boom })
	if !errors.Is(err, boom) {
		t.Errorf("Do = %v, want the work's error", err)
	}
	wantCode(t, "Close", c.Close(), codeOther)
}

func TestLettingGoFails(t *testing.T) {
	t.Run("the handle", func(t *testing.T) {
		be := useFake(t, scard.Caps{})
		c := open(t, be, newCard())
		be.FailNext("Disconnect", codeOther)
		wantCode(t, "Close", c.Close(), codeOther)
	})
	t.Run("the context", func(t *testing.T) {
		be := useFake(t, scard.Caps{})
		c := open(t, be, newCard())
		be.FailNext("ReleaseContext", codeOther)
		wantCode(t, "Close", c.Close(), codeOther)
	})
	t.Run("both", func(t *testing.T) {
		be := useFake(t, scard.Caps{})
		c := open(t, be, newCard())
		be.FailNext("Disconnect", codeOther)
		be.FailNext("ReleaseContext", codeOther2)
		err := c.Close()
		wantCode(t, "the handle", err, codeOther)
		wantCode(t, "the context", err, codeOther2)
	})
	t.Run("a handle dropped after the card went", func(t *testing.T) {
		be := useFake(t, scard.Caps{})
		c := open(t, be, newCard())
		be.FailNext("Transmit", uint32(ErrRemovedCard))
		be.FailNext("Disconnect", codeOther) // the drop that follows cannot disconnect
		_, _ = c.Do(t.Context(), transmit([]byte{1}))
		wantCode(t, "Close", c.Close(), codeOther)
	})
}

func TestLateFailuresAreBounded(t *testing.T) {
	be := useFake(t, scard.Caps{})
	c := open(t, be, newCard())
	for range 3 * maxLate {
		be.FailNext("EndTransaction", codeOther)
		if _, err := c.Do(t.Context(), func(*Tx) (struct{}, error) { return struct{}{}, nil }); err != nil {
			t.Fatal(err)
		}
	}
	err := c.Close()
	wantCode(t, "Close", err, codeOther)
	if joined, ok := err.(interface{ Unwrap() []error }); !ok || len(joined.Unwrap()) > maxLate {
		t.Errorf("Close reports %v, want at most %d failures", err, maxLate)
	}
}

func TestWatchFailures(t *testing.T) {
	t.Run("the service cannot be reached", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			be := useFake(t, pnp)
			be.FailNext("EstablishContext", uint32(ErrNoService))
			ctx, cancel := context.WithTimeout(t.Context(), time.Minute)
			defer cancel()
			var got error
			for _, err := range Watch(ctx) {
				got = err
				break
			}
			time.Sleep(2 * scanInterval) // a wait left behind is canceled again, and returns
			synctest.Wait()
			switch {
			case runtime.GOOS == "darwin" && got != nil:
				t.Errorf("Watch failed on a service that macOS waits for: %v", got)
			case runtime.GOOS != "darwin":
				wantCode(t, "Watch", got, uint32(ErrNoService))
			}
		})
	})

	t.Run("listing and releasing", func(t *testing.T) {
		be := useFake(t, pnp)
		be.AddReader("A", newCard())
		be.FailNext("ListReaders", codeOther)
		be.FailNext("ReleaseContext", codeOther2)
		var got error
		for _, err := range Watch(t.Context()) {
			got = err
			break
		}
		wantCode(t, "the listing", got, codeOther)
		wantCode(t, "the release", got, codeOther2)
	})

	t.Run("waiting", func(t *testing.T) {
		be := useFake(t, pnp)
		be.AddReader("A", newCard())
		be.FailNext("GetStatusChange", codeOther)
		var got error
		for _, err := range Watch(t.Context()) {
			got = err
			break
		}
		wantCode(t, "Watch", got, codeOther)
	})
}

// A wait whose cancellation fails does not hold the watch: it ends with its
// context all the same.
func TestWatchEndsWhenTheCancellationFails(t *testing.T) {
	be := useFake(t, pnp)
	be.AddReader("A", newCard())
	be.FailNext("Cancel", codeOther)

	ctx, cancel := context.WithCancel(t.Context())
	events := watching(ctx, t)
	expect(t, events, Event{Reader: "A", State: CardPresent})
	time.Sleep(50 * time.Millisecond) // into the wait, which has no way to end
	cancel()

	ended := make(chan struct{})
	go func() {
		for range events {
		}
		close(ended)
	}()
	select {
	case <-ended:
	case <-time.After(5 * time.Second):
		be.CancelAll()
		t.Fatal("the watch was held by a wait that could not be cancelled")
	}

	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if ctxs, _ := be.Open(); ctxs == 0 {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	be.CancelAll()
	t.Error("the wait left behind was never cancelled again, and never released its context")
}

func TestWindowsUnsupportedFeatureIsTheUnsupportedFeature(t *testing.T) {
	err := fail(&scard.Failure{Op: "connect", Code: 0x80100022})
	wantCode(t, "windows code", err, uint32(ErrUnsupportedFeature))
}
