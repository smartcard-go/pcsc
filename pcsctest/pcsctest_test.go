package pcsctest_test

import (
	"bytes"
	"context"
	"errors"
	"testing"
	"testing/synctest"
	"time"

	"github.com/smartcard-go/pcsc"
	"github.com/smartcard-go/pcsc/pcsctest"
)

func connect(t *testing.T, r pcsc.Reader) *pcsc.Conn {
	t.Helper()
	c, err := r.Connect(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := c.Close(); err != nil {
			t.Error(err)
		}
	})
	return c
}

func transmit(ctx context.Context, command []byte) func(*pcsc.Tx) ([]byte, error) {
	return func(tx *pcsc.Tx) ([]byte, error) { return tx.Transmit(ctx, command) }
}

func TestACardAnswersThroughPackagePcsc(t *testing.T) {
	svc := pcsctest.Use(t)
	svc.AddReader("A", &pcsctest.Card{
		ATR:     "\x3B\x00",
		Respond: func(command []byte) ([]byte, error) { return append(command, 0x90, 0x00), nil },
	})

	readers, err := pcsc.Readers()
	if err != nil || len(readers) != 1 || readers[0] != "A" {
		t.Fatalf("Readers = %v, %v; want [A]", readers, err)
	}
	c, err := readers[0].Connect(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	reply, err := c.Do(t.Context(), transmit(t.Context(), []byte{0x01}))
	if err != nil || !bytes.Equal(reply, []byte{0x01, 0x90, 0x00}) {
		t.Errorf("reply = % X, %v; want 01 90 00", reply, err)
	}
	st, err := c.Do(t.Context(), func(tx *pcsc.Tx) (pcsc.Status, error) { return tx.Status() })
	if err != nil || st.ATR != "\x3B\x00" || st.Protocol != pcsc.T1 {
		t.Errorf("status = %+v, %v; want ATR 3B00 over T=1", st, err)
	}
	if err := c.Close(); err != nil {
		t.Fatal(err)
	}
	if contexts, handles := svc.Open(); contexts != 0 || handles != 0 {
		t.Errorf("%d contexts and %d handles left open after Close", contexts, handles)
	}
}

func TestACardWithoutRespondAnswers9000(t *testing.T) {
	pcsctest.Use(t).AddReader("A", &pcsctest.Card{ATR: "\x3B\x00"})
	reply, err := connect(t, "A").Do(t.Context(), transmit(t.Context(), []byte{0x00, 0xA4, 0x04, 0x00}))
	if err != nil || !bytes.Equal(reply, []byte{0x90, 0x00}) {
		t.Errorf("reply = % X, %v; want 90 00", reply, err)
	}
}

func TestFailNextFailsTheCallItNames(t *testing.T) {
	svc := pcsctest.Use(t)
	svc.AddReader("A", &pcsctest.Card{ATR: "\x3B\x00"})

	svc.FailNext(pcsctest.Establish, pcsc.ErrNoService)
	if _, err := pcsc.Readers(); !errors.Is(err, pcsc.ErrNoService) {
		t.Errorf("Readers = %v, want ErrNoService", err)
	}

	c := connect(t, "A")
	svc.FailNext(pcsctest.Transmit, pcsc.ErrCommError)
	if _, err := c.Do(t.Context(), transmit(t.Context(), []byte{0x01})); !errors.Is(err, pcsc.ErrCommError) {
		t.Errorf("Do = %v, want ErrCommError", err)
	}
	if _, err := c.Do(t.Context(), transmit(t.Context(), []byte{0x01})); err != nil {
		t.Errorf("the failure was used again: %v", err)
	}
}

func TestAMuteCardIsUnresponsive(t *testing.T) {
	pcsctest.Use(t).AddReader("A", &pcsctest.Card{ATR: "\x3B\x00", Mute: true})
	if _, err := pcsc.Reader("A").Connect(t.Context()); !errors.Is(err, pcsc.ErrUnresponsiveCard) {
		t.Errorf("Connect = %v, want ErrUnresponsiveCard", err)
	}
}

func TestAResetMakesTheNextTransactionFresh(t *testing.T) {
	svc := pcsctest.Use(t)
	svc.AddReader("A", &pcsctest.Card{ATR: "\x3B\x00"})
	c := connect(t, "A")
	fresh := func() bool {
		t.Helper()
		f, err := c.Do(t.Context(), func(tx *pcsc.Tx) (bool, error) { return tx.Fresh(), nil })
		if err != nil {
			t.Fatal(err)
		}
		return f
	}
	if !fresh() || fresh() {
		t.Fatal("only the first transaction should be fresh")
	}
	svc.Reset("A")
	if !fresh() {
		t.Error("the first transaction after a reset was not fresh")
	}
}

func TestWatchSeesReadersAndCardsComeAndGo(t *testing.T) {
	svc := pcsctest.Use(t)
	svc.AddReader("A", &pcsctest.Card{ATR: "\x3B\x00"})
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()

	events := make(chan pcsc.Event)
	go func() {
		defer close(events)
		for ev, err := range pcsc.Watch(ctx) {
			if err != nil {
				t.Error(err)
				return
			}
			events <- ev
		}
	}()
	next := func(want string) {
		t.Helper()
		select {
		case ev := <-events:
			if ev.String() != want {
				t.Errorf("event %q, want %q", ev, want)
			}
		case <-time.After(5 * time.Second):
			t.Fatalf("no event, want %q", want)
		}
	}

	next("A: card present, ATR 3B00")
	svc.AddReader("B", &pcsctest.Card{Mute: true})
	next("B: a card is in the reader but does not respond")
	svc.SetCard("A", nil)
	next("A: card removed")
	cancel()
	for range events {
	}
}

// The background cleanup pcsctest's doc describes, inside a bubble.
func TestWatchInASynctestBubble(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		pcsctest.Use(t).AddReader("A", &pcsctest.Card{ATR: "\x3B\x00"})
		ctx, cancel := context.WithCancel(t.Context())
		for ev, err := range pcsc.Watch(ctx) {
			if err != nil || !ev.Present() {
				t.Fatalf("event %v, %v; want a card present", ev, err)
			}
			break
		}
		cancel()
		time.Sleep(time.Second)
	})
}

func TestUseRefusesAParallelTest(t *testing.T) {
	t.Parallel()
	t.Run("parallel", func(t *testing.T) {
		t.Parallel()
		defer func() {
			if recover() == nil {
				t.Error("Use did not refuse a parallel test")
			}
		}()
		pcsctest.Use(t)
	})
}

func TestEveryOpHasItsCallsName(t *testing.T) {
	seen := map[string]bool{}
	for op := pcsctest.Establish; op <= pcsctest.Status; op++ {
		name := op.String()
		if name == "" || name == "Op(?)" || seen[name] {
			t.Errorf("Op %d is named %q", op, name)
		}
		seen[name] = true
	}
	if got := pcsctest.Op(-1).String(); got != "Op(?)" {
		t.Errorf("an unknown Op is named %q", got)
	}
}
