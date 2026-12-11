// Package watch tracks which readers hold a usable card, and what to hand the
// service on the next wait. It makes no PC/SC calls.
package watch

import (
	"maps"
	"slices"

	"github.com/smartcard-go/pcsc/internal/scard"
)

//go:generate go tool -modfile=../../tools/go.mod enumer -type=Card -linecomment -output card_enumer.go

// Card is what a reader holds, as far as a program can tell.
type Card uint8

const (
	Empty        Card = iota // no card
	Present                  // a card that answers
	Unresponsive             // a card is there and does not answer
	Unavailable              // the service cannot tell what the reader holds
)

// cardOf is what a reader's state says it holds. A reader the service cannot
// read, or a card that is mute, is not usable, but it is not nothing either.
func cardOf(s scard.State) Card {
	switch {
	case s.Has(scard.StateUnavailable):
		return Unavailable
	case s.Has(scard.StateMute):
		return Unresponsive
	case s.Has(scard.StatePresent):
		return Present
	}
	return Empty
}

// Change is a reader coming to hold something different.
type Change struct {
	Reader string
	Card   Card
	ATR    string // of the card, when it answers
}

type Tracker struct {
	held  map[string]Card // what each reader was last reported to hold
	state map[string]scard.State
	atr   map[string]string // last ATR reported for a Present card

	// pnp is the PnP pseudo-reader's last state exactly as the service gave it.
	// pcsc-lite keeps an event counter in its high word and returns at once on
	// a mismatch, so any other value makes every wait spin.
	pnp scard.State
}

func New() *Tracker {
	return &Tracker{
		held:  map[string]Card{},
		state: map[string]scard.State{},
		atr:   map[string]string{},
	}
}

// Sync returns the removals for readers that have gone while holding anything.
func (t *Tracker) Sync(readers []string) []Change {
	var changes []Change
	for _, reader := range slices.Sorted(maps.Keys(t.state)) {
		if slices.Contains(readers, reader) {
			continue
		}
		if t.held[reader] != Empty {
			changes = append(changes, Change{Reader: reader, Card: Empty})
		}
		delete(t.held, reader)
		delete(t.state, reader)
		delete(t.atr, reader)
	}
	return changes
}

// WaitSet is what to hand GetStatusChange: each reader with the state it was
// last seen in, and the PnP pseudo-reader if pnp names one. A reader not seen
// before starts at zero, so its first wait reports its actual state.
func (t *Tracker) WaitSet(readers []string, pnp string) []scard.ReaderState {
	set := make([]scard.ReaderState, 0, len(readers)+1)
	for _, reader := range readers {
		set = append(set, scard.ReaderState{Name: reader, Current: t.state[reader]})
	}
	if pnp != "" {
		set = append(set, scard.ReaderState{Name: pnp, Current: t.pnp})
	}
	return set
}

// Absorb remembers what a wait came back with, set being the WaitSet it was
// given, and returns the changes worth reporting.
func (t *Tracker) Absorb(readers []string, pnp string, set []scard.ReaderState) []Change {
	if pnp != "" && len(set) > len(readers) {
		t.pnp = set[len(readers)].Event &^ scard.StateChanged
	}
	var changes []Change
	for i, reader := range readers[:min(len(readers), len(set))] {
		if c, changed := t.apply(reader, set[i].Event, string(set[i].ATR)); changed {
			changes = append(changes, c)
		}
	}
	return changes
}

func (t *Tracker) apply(reader string, event scard.State, atr string) (Change, bool) {
	prevState := t.state[reader]
	t.state[reader] = event &^ scard.StateChanged
	card := cardOf(event)
	if card == t.held[reader] {
		if card != Present {
			return Change{}, false
		}
		atrChanged := atr != "" && t.atr[reader] != "" && atr != t.atr[reader]
		countChanged := prevState>>16 != 0 && event>>16 != 0 && prevState>>16 != event>>16
		if !atrChanged && !countChanged {
			return Change{}, false
		}
	}
	t.held[reader] = card
	if card != Present {
		atr = ""
		delete(t.atr, reader)
	} else {
		t.atr[reader] = atr
	}
	return Change{Reader: reader, Card: card, ATR: atr}, true
}

// Drain forgets every reader, as when the service stops, and reports them gone.
func (t *Tracker) Drain() []Change {
	t.pnp = 0
	return t.Sync(nil)
}
