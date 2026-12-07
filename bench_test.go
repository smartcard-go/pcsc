package pcsc

import (
	"testing"

	"github.com/smartcard-go/pcsc/internal/scard"
)

func BenchmarkDo(b *testing.B) {
	c := open(b, useFake(b, scard.Caps{}), newCard())
	b.ReportAllocs()
	for b.Loop() {
		if _, err := c.Do(b.Context(), transmit([]byte{0x00, 0xA4, 0x04, 0x00})); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkTransmit(b *testing.B) {
	c := open(b, useFake(b, scard.Caps{}), newCard())
	_, err := c.Do(b.Context(), func(tx *Tx) (struct{}, error) {
		b.ReportAllocs()
		for b.Loop() {
			if _, err := tx.Transmit(b.Context(), []byte{0x00, 0xA4, 0x04, 0x00}); err != nil {
				return struct{}{}, err
			}
		}
		return struct{}{}, nil
	})
	if err != nil {
		b.Fatal(err)
	}
}
