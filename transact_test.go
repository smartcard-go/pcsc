package pcsc_test

import (
	"context"
	"testing"

	"github.com/smartcard-go/pcsc"
	"github.com/smartcard-go/pcsc/pcsctest"
)

type transportCheck interface {
	Transact(ctx context.Context, fn func(*pcsc.Tx) error) error
}

var _ transportCheck = (*pcsc.Conn)(nil)

func TestConnTransact(t *testing.T) {
	svc := pcsctest.Use(t)
	svc.AddReader("Reader 0", &pcsctest.Card{
		ATR: "\x3B\x00",
		Respond: func([]byte) ([]byte, error) {
			return []byte{0x90, 0x00}, nil
		},
	})
	conn, err := pcsc.Reader("Reader 0").Connect(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = conn.Close() }()

	var called bool
	if err := conn.Transact(t.Context(), func(tx *pcsc.Tx) error {
		called = true
		_, err := tx.Transmit(t.Context(), []byte{0x00, 0xA4, 0x04, 0x00})
		return err
	}); err != nil || !called {
		t.Fatalf("Transact = %v (called=%v)", err, called)
	}
}
