package pcsc

import (
	"context"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/smartcard-go/pcsc/internal/scard"
	"github.com/smartcard-go/pcsc/internal/scardtest"
	"github.com/smartcard-go/pcsc/internal/watch"
)

// pnp is a platform with the PnP pseudo-reader and a SCardCancel that works
// (pcsc-lite, Windows); bare is one with neither (macOS).
var (
	pnp  = scard.Caps{PnPNotification: `\\?PnP?\Notification`, CancelUnblocksWait: true}
	bare = scard.Caps{}
)

func watching(ctx context.Context, t *testing.T) <-chan Event {
	t.Helper()
	events := make(chan Event)
	go func() {
		defer close(events)
		for ev, err := range Watch(ctx) {
			if err != nil {
				t.Errorf("Watch: %v", err)
				return
			}
			events <- ev
		}
	}()
	return events
}

// stop ends the watch, and gives a wait that cannot be canceled the time it
// has left to return, as a program that carries on does.
func stop(cancel context.CancelFunc, events <-chan Event) {
	cancel()
	for range events {
	}
	time.Sleep(2 * scanInterval) // a wait left behind is canceled again, or ends by itself
	synctest.Wait()
}

func expect(t *testing.T, events <-chan Event, want Event) {
	t.Helper()
	var ev Event
	var ok bool
	select {
	case ev, ok = <-events:
	case <-time.After(time.Minute): // virtual time in a bubble: a missing event fails, it does not hang
		t.Fatalf("no event within a minute, want %v", want)
	}
	if !ok || ev.Reader != want.Reader || ev.State != want.State || (want.ATR != "" && ev.ATR != want.ATR) {
		t.Fatalf("event = %v (open: %v), want %v", ev, ok, want)
	}
}

func TestWatchReportsWhatIsThereAndWhatChanges(t *testing.T) {
	for name, caps := range map[string]scard.Caps{"pnp": pnp, "bare": bare} {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				be := useFake(t, caps)
				be.AddReader("A", newCard())
				be.AddReader("B", nil)

				ctx, cancel := context.WithCancel(t.Context())
				events := watching(ctx, t)

				expect(t, events, Event{Reader: "A", State: CardPresent})
				be.SetCard("B", newCard())
				expect(t, events, Event{Reader: "B", State: CardPresent})
				be.SetCard("A", nil)
				expect(t, events, Event{Reader: "A", State: CardEmpty})

				be.AddReader("C", newCard())
				expect(t, events, Event{Reader: "C", State: CardPresent})
				be.RemoveReader("B")
				expect(t, events, Event{Reader: "B", State: CardEmpty})

				cancel()
				if ev, ok := <-events; ok {
					t.Errorf("event %+v after the context ended", ev)
				}
				time.Sleep(2 * scanInterval) // a wait left behind is canceled again, and returns
				synctest.Wait()
				if ctxs, _ := be.Open(); ctxs != 0 {
					t.Errorf("the watch left %d contexts open", ctxs)
				}
			})
		})
	}
}

func TestWatchWithNoReadersWaitsForOne(t *testing.T) {
	for name, caps := range map[string]scard.Caps{"pnp": pnp, "bare": bare} {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				be := useFake(t, caps)
				ctx, cancel := context.WithCancel(t.Context())
				events := watching(ctx, t)

				time.Sleep(time.Hour) // an idle watch asks for nothing but backs off
				be.AddReader("A", newCard())
				expect(t, events, Event{Reader: "A", State: CardPresent})

				stop(cancel, events)
			})
		})
	}
}

// The smart card service stopping drops every reader, and the watch picks up
// again when it is back.
func TestWatchSurvivesTheServiceStopping(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		be := useFake(t, pnp)
		be.AddReader("A", newCard())
		ctx, cancel := context.WithCancel(t.Context())
		events := watching(ctx, t)

		expect(t, events, Event{Reader: "A", State: CardPresent})
		be.FailNext("ListReaders", scardtest.CodeServiceStopped)
		be.AddReader("B", nil) // wakes the wait, and the re-list fails
		expect(t, events, Event{Reader: "A", State: CardEmpty})
		expect(t, events, Event{Reader: "A", State: CardPresent})

		stop(cancel, events)
	})
}

func TestWatchStopsWhenTheLoopDoes(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		be := useFake(t, pnp)
		be.AddReader("A", newCard())
		be.AddReader("B", newCard())

		n := 0
		for _, err := range Watch(t.Context()) {
			if err != nil {
				t.Fatal(err)
			}
			if n++; n == 1 {
				break
			}
		}
		synctest.Wait()
		if ctxs, _ := be.Open(); ctxs != 0 {
			t.Errorf("breaking out left %d contexts open", ctxs)
		}
	})
}

func TestWatchReportsWhatEndsIt(t *testing.T) {
	be := useFake(t, pnp)
	be.AddReader("A", newCard())
	be.FailNext("ListReaders", scardtest.CodeInvalid+1) // not a service failure
	var got error
	for _, err := range Watch(t.Context()) {
		got = err
		break
	}
	if got == nil {
		t.Fatal("the failure that ended the watch was not reported")
	}
}

// Where the platform cannot cancel a wait under way (macOS), a canceled
// context still ends the watch at once, and SCardCancel is still not called:
// the wait is left to finish on a goroutine of its own, which lets go of the
// context after.
func TestWatchEndsAtOnceWhereAWaitCannotBeCancelled(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		be := useFake(t, bare)
		be.AddReader("A", newCard())
		ctx, cancel := context.WithCancel(t.Context())
		events := watching(ctx, t)
		expect(t, events, Event{Reader: "A", State: CardPresent})

		time.Sleep(scanInterval / 5) // part way through a wait
		start := time.Now()
		cancel()
		<-events
		if got := time.Since(start); got != 0 {
			t.Errorf("the watch took %v to end after the context did", got)
		}
		if be.Calls("Cancel") != 0 {
			t.Error("SCardCancel was called where it must not be")
		}

		time.Sleep(scanInterval) // the wait it left behind returns
		synctest.Wait()
		if ctxs, _ := be.Open(); ctxs != 0 {
			t.Errorf("%d contexts left open after the wait left behind returned", ctxs)
		}
	})
}

// With no event for a reader attaching, a reader is found by looking, and the
// looking does not slow down the longer nothing happens: a person plugging a
// token in after an hour waits as long as one who did so at once.
func TestAReaderAttachingIsFoundWithinAScanInterval(t *testing.T) {
	for name, idle := range map[string]time.Duration{"at once": 0, "after an hour": time.Hour} {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				be := useFake(t, bare)
				ctx, cancel := context.WithCancel(t.Context())
				events := watching(ctx, t)

				time.Sleep(idle + scanInterval/3) // out of step with the scans
				start := time.Now()
				be.AddReader("A", newCard())
				expect(t, events, Event{Reader: "A", State: CardPresent})
				if got := time.Since(start); got > scanInterval {
					t.Errorf("found the reader after %v, want within %v", got, scanInterval)
				}

				start = time.Now()
				be.RemoveReader("A")
				expect(t, events, Event{Reader: "A", State: CardEmpty})
				if got := time.Since(start); got > scanInterval {
					t.Errorf("lost the reader after %v, want within %v", got, scanInterval)
				}

				start = time.Now()
				be.AddReader("A", newCard())
				expect(t, events, Event{Reader: "A", State: CardPresent})
				if got := time.Since(start); got > scanInterval {
					t.Errorf("found the reader again after %v, want within %v", got, scanInterval)
				}
				stop(cancel, events)
			})
		})
	}
}

// A reader that goes between the listing and the wait is found by listing
// again at once, and only one that keeps failing is waited on, so as not to
// spin on it.
func TestAReaderThatGoesMidWaitIsNotSleptOn(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		be := useFake(t, pnp)
		card := newCard()
		be.AddReader("A", card)
		ctx, cancel := context.WithCancel(t.Context())
		events := watching(ctx, t)
		expect(t, events, Event{Reader: "A", State: CardPresent})

		synctest.Wait() // let the watch settle into its wait, or it meets the failure early
		be.FailNext("GetStatusChange", scardtest.CodeUnknownReader)
		be.SetCard("A", nil) // wakes the wait; the one after it fails
		expect(t, events, Event{Reader: "A", State: CardEmpty})
		start := time.Now()
		be.SetCard("A", card)
		expect(t, events, Event{Reader: "A", State: CardPresent})
		if got := time.Since(start); got != 0 {
			t.Errorf("one failure delayed the next change by %v, want nothing", got)
		}

		synctest.Wait()
		be.FailNext("GetStatusChange", scardtest.CodeUnknownReader)
		be.FailNext("GetStatusChange", scardtest.CodeUnknownReader)
		be.SetCard("A", nil)
		expect(t, events, Event{Reader: "A", State: CardEmpty})
		start = time.Now()
		be.SetCard("A", card) // while the watch is pausing
		expect(t, events, Event{Reader: "A", State: CardPresent})
		if got := time.Since(start); got != pollInterval {
			t.Errorf("a reader failing twice delayed the next change by %v, want %v", got, pollInterval)
		}
		stop(cancel, events)
	})
}

func TestBackoff(t *testing.T) {
	d := time.Second
	for _, want := range []time.Duration{2 * time.Second, 4 * time.Second, maxBackoff, maxBackoff} {
		if d = backoff(d); d != want {
			t.Errorf("backoff = %v, want %v", d, want)
		}
	}
}

// A card arriving is reported with its ATR, so that it can be told from another
// without connecting to it; one leaving has none to report.
func TestAnEventCarriesTheATROfTheCardThatArrived(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		be := useFake(t, bare)
		be.AddReader("A", nil)
		ctx, cancel := context.WithCancel(t.Context())
		events := watching(ctx, t)

		be.SetCard("A", &scardtest.Card{ATR: []byte{0x3B, 0x8F, 0x80, 0x01}})
		expect(t, events, Event{Reader: "A", State: CardPresent, ATR: "\x3B\x8F\x80\x01"})
		be.SetCard("A", &scardtest.Card{ATR: []byte{0x3B, 0xFD}})
		time.Sleep(time.Second)
		be.SetCard("A", nil)
		for ev := range events {
			if !ev.Present() && ev.ATR != "" {
				t.Errorf("a removal carries the ATR %s", ev.ATR)
			}
			if !ev.Present() {
				break
			}
		}
		stop(cancel, events)
	})
}

func TestEventText(t *testing.T) {
	for want, ev := range map[string]Event{
		"A: card removed":                                  {Reader: "A"},
		"A: card present":                                  {Reader: "A", State: CardPresent},
		"A: card present, ATR 3B8F8001":                    {Reader: "A", State: CardPresent, ATR: "\x3B\x8F\x80\x01"},
		"A: a card is in the reader but does not respond":  {Reader: "A", State: CardUnresponsive},
		"A: the service cannot tell what the reader holds": {Reader: "A", State: CardUnavailable},
	} {
		if got := ev.String(); got != want {
			t.Errorf("%+v = %q, want %q", ev, got, want)
		}
	}
	// An ATR compares, and keys a map: it is a string, not a slice.
	seen := map[ATR]bool{"\x3B\x00": true}
	if !seen[ATR([]byte{0x3B, 0x00})] {
		t.Error("an ATR built from bytes is not the same key")
	}
}

// A card that is there but does not answer is not nothing: it is reported when the
// watch starts, and again as it comes to answer, as the service loses track of
// the reader, and as it goes.
func TestAWatchReportsACardThatDoesNotAnswer(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		be := useFake(t, bare)
		be.AddReader("A", &scardtest.Card{ATR: []byte{0x3B, 0x00}, Flags: scard.StateMute})
		ctx, cancel := context.WithCancel(t.Context())
		events := watching(ctx, t)

		expect(t, events, Event{Reader: "A", State: CardUnresponsive}) // there at the start
		be.SetCard("A", &scardtest.Card{ATR: []byte{0x3B, 0x8F}})
		expect(t, events, Event{Reader: "A", State: CardPresent, ATR: "\x3B\x8F"}) // and now it answers
		be.SetCard("A", &scardtest.Card{ATR: []byte{0x3B, 0x8F}, Flags: scard.StateUnavailable})
		expect(t, events, Event{Reader: "A", State: CardUnavailable})
		be.SetCard("A", nil)
		expect(t, events, Event{Reader: "A", State: CardEmpty})
		stop(cancel, events)
	})
}

func TestCardStateIsTheTrackersCard(t *testing.T) {
	for public, tracker := range map[CardState]watch.Card{
		CardEmpty: watch.Empty, CardPresent: watch.Present,
		CardUnresponsive: watch.Unresponsive, CardUnavailable: watch.Unavailable,
	} {
		if uint8(public) != uint8(tracker) {
			t.Errorf("%v is %d here and %d in the tracker", public, public, tracker)
		}
	}
}

func TestEventTextNeverPanics(t *testing.T) {
	for _, state := range append(CardStateValues(), CardState(9)) {
		if got := (Event{Reader: "A", State: state}).String(); !strings.HasPrefix(got, "A: ") {
			t.Errorf("State %d: %q", state, got)
		}
	}
	if got := (Event{Reader: "A", State: CardState(9)}).String(); got != "A: the card is CardState(9)" {
		t.Errorf("an unknown state = %q", got)
	}
}
