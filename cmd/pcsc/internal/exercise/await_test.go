package exercise

import (
	"context"
	"errors"
	"iter"
	"testing"

	"github.com/smartcard-go/pcsc"
)

func events(evs ...pcsc.Event) iter.Seq2[pcsc.Event, error] {
	return func(yield func(pcsc.Event, error) bool) {
		for _, ev := range evs {
			if !yield(ev, nil) {
				return
			}
		}
	}
}

func TestAwaitCardTakesTheFirstReaderWithACard(t *testing.T) {
	got, err := AwaitCard(t.Context(), events(
		pcsc.Event{Reader: "A", State: pcsc.CardEmpty},
		pcsc.Event{Reader: "B", State: pcsc.CardPresent},
		pcsc.Event{Reader: "C", State: pcsc.CardPresent},
	), "")
	if err != nil || got != "B" {
		t.Errorf("AwaitCard = %q, %v, want B", got, err)
	}
}

func TestAwaitCardWithAReaderWantedIgnoresTheOthers(t *testing.T) {
	got, err := AwaitCard(t.Context(), events(
		pcsc.Event{Reader: "B", State: pcsc.CardPresent},
		pcsc.Event{Reader: "C", State: pcsc.CardPresent},
	), "C")
	if err != nil || got != "C" {
		t.Errorf("AwaitCard = %q, %v, want C", got, err)
	}
}

func TestAwaitCardStopsTheWatchWhenItHasAnAnswer(t *testing.T) {
	pulled := 0
	seq := func(yield func(pcsc.Event, error) bool) {
		for range 3 {
			pulled++
			if !yield(pcsc.Event{Reader: "A", State: pcsc.CardPresent}, nil) {
				return
			}
		}
	}
	if _, err := AwaitCard(t.Context(), seq, ""); err != nil {
		t.Fatal(err)
	}
	if pulled != 1 {
		t.Errorf("%d events pulled, want the watch stopped after the first", pulled)
	}
}

func TestAwaitCardEnding(t *testing.T) {
	if _, err := AwaitCard(t.Context(), events(pcsc.Event{Reader: "A"}), ""); !errors.Is(err, ErrNoCard) {
		t.Errorf("a watch with no card in it ended with %v, want ErrNoCard", err)
	}

	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := AwaitCard(ctx, events(), ""); !errors.Is(err, context.Canceled) {
		t.Errorf("a cancelled wait ended with %v, want context.Canceled", err)
	}

	boom := errors.New("boom")
	seq := func(yield func(pcsc.Event, error) bool) { yield(pcsc.Event{}, boom) }
	if _, err := AwaitCard(t.Context(), seq, ""); !errors.Is(err, boom) {
		t.Errorf("a watch that failed ended with %v, want its error", err)
	}
}
