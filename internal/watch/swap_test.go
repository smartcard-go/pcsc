package watch

import (
	"testing"

	"github.com/smartcard-go/pcsc/internal/scard"
)

func TestTrackerDetectsFastCardSwap(t *testing.T) {
	t.Parallel()
	tr := New()
	readers := []string{"Reader 0"}

	// Initial card A arrives.
	c1 := tr.Absorb(readers, "", []scard.ReaderState{
		{Name: "Reader 0", Event: scard.StatePresent | (1 << 16), ATR: []byte{0x3B, 0x01}},
	})
	if len(c1) != 1 || c1[0].Card != Present {
		t.Fatalf("initial arrival = %+v", c1)
	}

	// Same card state, no ATR or event counter change -> no event.
	if c := tr.Absorb(readers, "", []scard.ReaderState{
		{Name: "Reader 0", Event: scard.StatePresent | (1 << 16), ATR: []byte{0x3B, 0x01}},
	}); len(c) != 0 {
		t.Fatalf("steady state emitted %+v", c)
	}

	// Fast swap to card B (different ATR while remaining Present) -> emits change.
	c2 := tr.Absorb(readers, "", []scard.ReaderState{
		{Name: "Reader 0", Event: scard.StatePresent | (1 << 16), ATR: []byte{0x3B, 0x02}},
	})
	if len(c2) != 1 || c2[0].Card != Present || c2[0].ATR != "\x3B\x02" {
		t.Fatalf("ATR swap = %+v", c2)
	}

	// Fast swap with same ATR but bumped event counter -> emits change.
	c3 := tr.Absorb(readers, "", []scard.ReaderState{
		{Name: "Reader 0", Event: scard.StatePresent | (2 << 16), ATR: []byte{0x3B, 0x02}},
	})
	if len(c3) != 1 || c3[0].Card != Present {
		t.Fatalf("counter swap = %+v", c3)
	}
}
