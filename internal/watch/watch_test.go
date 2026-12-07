package watch

import (
	"slices"
	"testing"

	"github.com/smartcard-go/pcsc/internal/scard"
)

const pnp = `\\?PnP?\Notification`

func wait(t *testing.T, tr *Tracker, readers []string, pnpName string, events ...scard.State) []Change {
	t.Helper()
	set := tr.WaitSet(readers, pnpName)
	if len(events) != len(set) {
		t.Fatalf("%d events for a wait set of %d", len(events), len(set))
	}
	for i := range set {
		set[i].Event = events[i]
	}
	return tr.Absorb(readers, pnpName, set)
}

func TestACardAlreadyPresentIsReported(t *testing.T) {
	tr := New()
	got := wait(t, tr, []string{"A"}, "", scard.StateChanged|scard.StatePresent)
	if want := []Change{{Reader: "A", Card: Present}}; !slices.Equal(got, want) {
		t.Fatalf("changes = %v, want %v", got, want)
	}
	if got := tr.WaitSet([]string{"A"}, ""); got[0].Current != scard.StatePresent {
		t.Errorf("next wait carries %#x, want the state without CHANGED", got[0].Current)
	}
}

func TestInsertAndRemove(t *testing.T) {
	tr := New()
	wait(t, tr, []string{"A"}, "", scard.StateEmpty)
	if got := wait(t, tr, []string{"A"}, "", scard.StatePresent); !slices.Equal(got, []Change{{Reader: "A", Card: Present}}) {
		t.Errorf("insert = %v", got)
	}
	if got := wait(t, tr, []string{"A"}, "", scard.StateEmpty); !slices.Equal(got, []Change{{Reader: "A", Card: Empty}}) {
		t.Errorf("removal = %v", got)
	}
	if got := wait(t, tr, []string{"A"}, "", scard.StateEmpty); got != nil {
		t.Errorf("no change reported %v", got)
	}
}

// A card that is there but does not answer, or a reader the service cannot read,
// is not nothing: a reader holding one is not reported as if it were empty.
func TestACardThatDoesNotAnswerIsReportedAsSuch(t *testing.T) {
	for name, tc := range map[string]struct {
		event scard.State
		want  Card
	}{
		"mute":        {scard.StatePresent | scard.StateMute, Unresponsive},
		"unavailable": {scard.StatePresent | scard.StateUnavailable, Unavailable},
		"mute alone":  {scard.StateMute, Unresponsive},
	} {
		tr := New()
		want := []Change{{Reader: "A", Card: tc.want}}
		if got := wait(t, tr, []string{"A"}, "", tc.event|scard.StateChanged); !slices.Equal(got, want) {
			t.Errorf("%s at the start: %v, want %v", name, got, want)
		}
		if got := wait(t, tr, []string{"A"}, "", tc.event); got != nil {
			t.Errorf("%s again: %v, want nothing", name, got)
		}
	}
}

func TestACardThatBeginsToAnswerAndThenGoes(t *testing.T) {
	tr := New()
	readers := []string{"A"}
	at := func(event scard.State, atr string) []Change {
		set := tr.WaitSet(readers, "")
		set[0].Event, set[0].ATR = event, []byte(atr)
		return tr.Absorb(readers, "", set)
	}
	steps := []struct {
		event scard.State
		atr   string
		want  []Change
	}{
		{scard.StatePresent | scard.StateMute, "", []Change{{Reader: "A", Card: Unresponsive}}},
		{scard.StatePresent, "\x3B\x00", []Change{{Reader: "A", Card: Present, ATR: "\x3B\x00"}}},
		{scard.StatePresent | scard.StateMute, "\x3B\x00", []Change{{Reader: "A", Card: Unresponsive}}}, // an ATR does not outlive the answering
		{scard.StateEmpty, "", []Change{{Reader: "A", Card: Empty}}},
	}
	for i, step := range steps {
		if got := at(step.event, step.atr); !slices.Equal(got, step.want) {
			t.Errorf("step %d: %v, want %v", i, got, step.want)
		}
	}
}

// A reader that goes while holding a card that does not answer is reported empty,
// as it is when the card answered.
func TestAReaderThatDetachesWithAMuteCard(t *testing.T) {
	tr := New()
	wait(t, tr, []string{"A"}, "", scard.StatePresent|scard.StateMute)
	if got, want := tr.Sync(nil), []Change{{Reader: "A", Card: Empty}}; !slices.Equal(got, want) {
		t.Errorf("Sync = %v, want %v", got, want)
	}
}

func TestSyncReportsAReaderThatDetachedWithACard(t *testing.T) {
	tr := New()
	wait(t, tr, []string{"A", "B"}, "", scard.StatePresent, scard.StateEmpty)
	got := tr.Sync([]string{"B"})
	if want := []Change{{Reader: "A", Card: Empty}}; !slices.Equal(got, want) {
		t.Errorf("Sync = %v, want %v", got, want)
	}
	if got := tr.Sync([]string{"B"}); got != nil {
		t.Errorf("a reader reported gone twice: %v", got)
	}
}

// The PnP pseudo-reader's state is handed back exactly as the service gave it,
// less the CHANGED bit: a number of our own makes every wait return at once.
func TestPnPStateIsEchoed(t *testing.T) {
	tr := New()
	wait(t, tr, []string{"A"}, pnp, scard.StateEmpty, 0x00050000|scard.StateChanged)
	set := tr.WaitSet([]string{"A"}, pnp)
	if len(set) != 2 || set[1].Name != pnp || set[1].Current != 0x00050000 {
		t.Fatalf("wait set = %+v", set)
	}
	if got := tr.WaitSet([]string{"A"}, ""); len(got) != 1 {
		t.Errorf("no PnP name still added the pseudo-reader: %+v", got)
	}
}

func TestDrainForgetsEverything(t *testing.T) {
	tr := New()
	wait(t, tr, []string{"A"}, pnp, scard.StatePresent, 0x00050000)
	if got := tr.Drain(); !slices.Equal(got, []Change{{Reader: "A", Card: Empty}}) {
		t.Errorf("Drain = %v", got)
	}
	if set := tr.WaitSet([]string{"A"}, pnp); set[0].Current != 0 || set[1].Current != 0 {
		t.Errorf("state survived the service stopping: %+v", set)
	}
}

// held is what a reader's state means it holds, written out again here, as a
// table in order of precedence, so that the tracker is held to something other
// than itself.
func held(s scard.State) Card {
	for _, row := range []struct {
		flag scard.State
		card Card
	}{
		{scard.StateUnavailable, Unavailable},
		{scard.StateMute, Unresponsive},
		{scard.StatePresent, Present},
	} {
		if s&row.flag != 0 {
			return row.card
		}
	}
	return Empty
}

// stateOf decodes a byte into the flags of a reader's state, and the event
// counter that rides in the high word, so that every combination can be reached.
func stateOf(b byte) scard.State {
	var s scard.State
	for bit, flag := range []scard.State{scard.StatePresent, scard.StateMute, scard.StateUnavailable, scard.StateChanged, scard.StateEmpty} {
		if b&(1<<bit) != 0 {
			s |= flag
		}
	}
	return s | scard.State(b>>5)<<16
}

// FuzzTracker drives the tracker with arbitrary waits, listings and service
// restarts, and holds it to a model of what a watcher reports: what a reader
// holds is reported when it changes, once each time, and never the same twice in
// a row; a reader that is gone is reported empty if it held anything; and nothing
// outlives the service stopping.
func FuzzTracker(f *testing.F) {
	f.Add([]byte{0, 7, 0x01, 0, 7, 0x10, 1, 1, 0, 2, 0, 0})
	f.Add([]byte{0, 3, 0x01, 0, 3, 0x03, 0, 3, 0x05, 0, 3, 0x21})
	f.Add([]byte{})
	f.Fuzz(func(t *testing.T, ops []byte) {
		names := []string{"A", "B", "C"}
		pick := func(mask byte) []string {
			var chosen []string
			for i, n := range names {
				if mask&(1<<i) != 0 {
					chosen = append(chosen, n)
				}
			}
			return chosen
		}

		tr := New()
		model := map[string]Card{} // reader → what the watcher last reported it to hold

		flips := func(got []Change, want map[string]Card) {
			t.Helper()
			seen := map[string]bool{}
			for _, c := range got {
				if seen[c.Reader] {
					t.Fatalf("%s reported twice in one round: %v", c.Reader, got)
				}
				seen[c.Reader] = true
				if model[c.Reader] == c.Card {
					t.Fatalf("%s reported %v when the watcher already thought so", c.Reader, c.Card)
				}
				if c.Card != Present && c.ATR != "" {
					t.Fatalf("%s carries an ATR with %v", c.Reader, c.Card)
				}
				model[c.Reader] = c.Card
			}
			for reader, card := range want {
				if model[reader] != card {
					t.Fatalf("%s is %v after the round, want %v", reader, model[reader], card)
				}
			}
		}

		for i := 0; i+2 < len(ops); i += 3 {
			readers := pick(ops[i+1])
			switch ops[i] % 3 {
			case 0: // a wait comes back with a state for each reader in the set
				set := tr.WaitSet(readers, "")
				if len(set) != len(readers) {
					t.Fatalf("a wait set of %d for %d readers", len(set), len(readers))
				}
				want := map[string]Card{}
				for j := range set {
					set[j].Event = stateOf(ops[i+2] ^ byte(j*53))
					set[j].ATR = []byte{0x3B, byte(j)}
					want[set[j].Name] = held(set[j].Event)
				}
				flips(tr.Absorb(readers, "", set), want)
			case 1: // the readers are listed again
				want := map[string]Card{}
				for _, n := range names {
					if !slices.Contains(readers, n) {
						want[n] = Empty // not listed: gone, and reported if it held anything
					}
				}
				flips(tr.Sync(readers), want)
			case 2: // the service stops
				all := map[string]Card{}
				for _, n := range names {
					all[n] = Empty
				}
				flips(tr.Drain(), all)
				if got := tr.Sync(nil); got != nil {
					t.Fatalf("a drained tracker still had %v to report", got)
				}
			}
		}
	})
}
