package exercise_test

import (
	"bytes"
	"context"
	"errors"
	"slices"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/smartcard-go/pcsc"
	"github.com/smartcard-go/pcsc/cmd/pcsc/internal/exercise"
	"github.com/smartcard-go/pcsc/internal/scard"
	"github.com/smartcard-go/pcsc/internal/scardtest"
)

type mover struct {
	be   *scardtest.Backend
	card *scardtest.Card
	n    int
}

func (m *mover) Say(string) {
	if m.n++; m.n == 1 {
		m.be.SetCard("A", nil)
	} else {
		m.be.SetCard("A", m.card)
	}
}

func newEnv(t *testing.T) (exercise.Env, *scardtest.Backend, *scardtest.Card) {
	t.Helper()
	be := scardtest.Use(t, scard.Caps{})
	card := &scardtest.Card{ATR: []byte{0x3B, 0x00}}
	be.AddReader("A", card)
	m := &mover{be: be, card: card}
	return exercise.Env{Reader: "A", Say: m.Say, RemovalWait: 3 * time.Second}, be, card
}

// only is the checks whose names contain any of the words.
func only(words ...string) []exercise.Check {
	return slices.DeleteFunc(exercise.Checks(), func(c exercise.Check) bool {
		return !slices.ContainsFunc(words, func(w string) bool { return strings.Contains(c.Name, w) })
	})
}

func run(t *testing.T, env exercise.Env, checks ...exercise.Check) (exercise.Summary, string) {
	t.Helper()
	var out bytes.Buffer
	sum := exercise.RunChecks(t.Context(), &out, env, checks)
	return sum, out.String()
}

func TestEveryCheckPassesAgainstAServiceThatBehaves(t *testing.T) {
	env, _, _ := newEnv(t)
	sum, out := run(t, env, exercise.Checks()...)
	t.Log("\n" + out)
	if sum.Failed != 0 {
		t.Errorf("%d checks failed", sum.Failed)
	}
	for _, c := range exercise.Checks() {
		if !strings.Contains(out, c.Name) {
			t.Errorf("no line for the check %q", c.Name)
		}
	}
	if !strings.Contains(out, "SKIP  a second connection") {
		t.Errorf("a service that lets exclusive in beside shared was not skipped:\n%s", out)
	}
}

func TestRemovalIsSkippedWhenTurnedOff(t *testing.T) {
	env, _, _ := newEnv(t)
	env.RemovalWait = 0
	if sum, out := run(t, env, only("removal")...); sum != (exercise.Summary{Skipped: 1}) {
		t.Errorf("Run = %+v:\n%s", sum, out)
	}
}

func TestRemovalIsSkippedWhenNobodyRemovesTheCard(t *testing.T) {
	env, _, _ := newEnv(t)
	env.Say = nil
	env.RemovalWait = 300 * time.Millisecond
	sum, out := run(t, env, only("removal")...)
	if sum != (exercise.Summary{Skipped: 1}) || !strings.Contains(out, "nothing was removed within 300ms") {
		t.Errorf("Run = %+v:\n%s", sum, out)
	}
}

// The macOS service lets a transaction begin on a card that has gone, and only
// the first command finds out. A check that did nothing in the transaction would
// pass over it.
func TestRemovalWhereOnlyACommandNoticesTheCardIsGone(t *testing.T) {
	env, be, _ := newEnv(t)
	be.BeginSucceedsOnGoneCards()
	if sum, out := run(t, env, only("removal")...); sum != (exercise.Summary{Passed: 1}) {
		t.Errorf("Run = %+v:\n%s", sum, out)
	}
}

func TestACardNotPutBackIsAFailure(t *testing.T) {
	env, be, _ := newEnv(t)
	env.Say = func(string) { be.SetCard("A", nil) } // removes it, and again, and never returns it
	env.ReinsertWait = 300 * time.Millisecond
	sum, out := run(t, env, only("removal")...)
	if sum.Failed != 1 || !strings.Contains(out, "the card was not put back within 300ms") {
		t.Errorf("Run = %+v:\n%s", sum, out)
	}
}

func TestACheckThatFailsIsReportedAgainstItsName(t *testing.T) {
	env, _, card := newEnv(t)
	card.Respond = func([]byte) ([]byte, error) { return []byte{0x90}, nil }
	sum, out := run(t, env, only("talk")...)
	if sum.Failed != 1 || !strings.Contains(out, "FAIL  talk to the card") {
		t.Errorf("a reply with no status word: %+v\n%s", sum, out)
	}
}

func TestACheckThatHangsIsStopped(t *testing.T) {
	env, _, card := newEnv(t)
	release := make(chan struct{})
	card.Respond = func([]byte) ([]byte, error) { <-release; return []byte{0x90, 0x00}, nil }
	env.Timeout = 100 * time.Millisecond
	t.Cleanup(func() { close(release) })
	sum, out := run(t, env, only("talk")...)
	if sum.Failed != 1 || !strings.Contains(out, "the check took longer than 100ms") {
		t.Errorf("a card that never answers: %+v\n%s", sum, out)
	}
}

func TestEveryCheckFailsWithNoCardAndNoneBlocks(t *testing.T) {
	be := scardtest.Use(t, scard.Caps{})
	be.AddReader("A", nil)
	sum, out := run(t, exercise.Env{Reader: "A", Timeout: 2 * time.Second}, exercise.Checks()...)
	if sum.Failed == 0 || sum.Passed > 3 { // direct, groups and watch's cancel need no card
		t.Errorf("no card: %+v:\n%s", sum, out)
	}
}

func TestAHandleThatWillNotCloseFailsTheCheckThatClosedIt(t *testing.T) {
	env, be, _ := newEnv(t)
	be.FailNext("Disconnect", 0x80100011)
	sum, out := run(t, env, only("talk")...)
	if sum.Failed != 1 || !strings.Contains(out, "FAIL  talk to the card") {
		t.Errorf("a Close that fails: %+v\n%s", sum, out)
	}
}

func TestAProtocolTheCardLacksIsRefusedInMoreThanOneWay(t *testing.T) {
	for name, tc := range map[string]struct {
		refusal uint32
		passes  bool
		detail  string
	}{
		"a mismatch":           {scardtest.CodeProtoMismatch, true, "protocol mismatch"},
		"an unresponsive card": {scardtest.CodeUnresponsive, true, "unresponsive card (0x80100066)"},
		"something else":       {0x80100011, false, ""}, // invalid value
	} {
		env, _, card := newEnv(t)
		card.ProtocolRefusal = tc.refusal
		sum, out := run(t, env, only("protocols")...)
		if (sum.Passed == 1) != tc.passes {
			t.Errorf("%s: %+v:\n%s", name, sum, out)
		}
		if tc.passes && !strings.Contains(out, tc.detail) {
			t.Errorf("%s: the refusal is not in the detail:\n%s", name, out)
		}
	}
}

func TestAwaitCardThroughWatch(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		be := scardtest.Use(t, scard.Caps{PnPNotification: `\\?PnP?\Notification`, CancelUnblocksWait: true})
		be.AddReader("A", nil)
		be.AddReader("B", nil)

		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		found := make(chan pcsc.Reader, 1)
		go func() {
			r, err := exercise.AwaitCard(ctx, pcsc.Watch(ctx), "B")
			if err != nil {
				t.Errorf("AwaitCard: %v", err)
			}
			found <- r
		}()

		time.Sleep(time.Minute) // nothing to find yet, and nothing asked for
		be.SetCard("A", &scardtest.Card{})
		time.Sleep(time.Minute) // a card in the wrong reader does not count
		select {
		case r := <-found:
			t.Fatalf("found %q before B had a card", r)
		default:
		}
		be.SetCard("B", &scardtest.Card{})
		if r := <-found; r != "B" {
			t.Errorf("found %q, want B", r)
		}
		synctest.Wait()
		if ctxs, _ := be.Open(); ctxs != 0 {
			t.Errorf("the wait left %d contexts open", ctxs)
		}
	})
}

func TestAwaitCardGivesUpWithItsContext(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		be := scardtest.Use(t, scard.Caps{})
		be.AddReader("A", nil)
		ctx, cancel := context.WithTimeout(t.Context(), time.Minute)
		defer cancel()
		if _, err := exercise.AwaitCard(ctx, pcsc.Watch(ctx), ""); !errors.Is(err, context.DeadlineExceeded) {
			t.Errorf("AwaitCard = %v, want the deadline", err)
		}
		time.Sleep(time.Second) // a wait that cannot be canceled returns on its own
	})
}
