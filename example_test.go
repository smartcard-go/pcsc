package pcsc_test

import (
	"context"
	"errors"
	"fmt"
	"log"
	"time"

	"github.com/smartcard-go/pcsc"
)

func ExampleReaders() {
	readers, err := pcsc.Readers()
	if errors.Is(err, pcsc.ErrNoReadersAvailable) {
		fmt.Println("no readers attached")
		return
	}
	if err != nil {
		log.Fatal(err)
	}
	for _, reader := range readers {
		fmt.Println(reader)
	}
}

func ExampleConn_Do() {
	ctx := context.Background()
	conn, err := pcsc.Reader("Example Reader 00 00").Connect(ctx)
	if err != nil {
		log.Fatal(err)
	}
	defer func() {
		if err := conn.Close(); err != nil {
			log.Print(err)
		}
	}()

	reply, err := conn.Do(ctx, func(tx *pcsc.Tx) ([]byte, error) {
		return tx.Transmit(ctx, []byte{0x00, 0xA4, 0x04, 0x00})
	})
	if err != nil {
		log.Fatal(err)
	}
	fmt.Printf("% X\n", reply)
}

func ExampleConn_Transact() {
	ctx := context.Background()
	conn, err := pcsc.Reader("Example Reader 00 00").Connect(ctx)
	if err != nil {
		log.Fatal(err)
	}
	defer func() { _ = conn.Close() }()

	if err := conn.Transact(ctx, func(tx *pcsc.Tx) error {
		reply, err := tx.Transmit(ctx, []byte{0x00, 0xA4, 0x04, 0x00})
		if err != nil {
			return err
		}
		fmt.Printf("% X\n", reply)
		return nil
	}); err != nil {
		log.Fatal(err)
	}
}

// Tx.Fresh is how work learns that the card was reset or removed since the
// last transaction, and so that whatever it left there is gone.
func ExampleTx_Fresh() {
	ctx := context.Background()
	var conn *pcsc.Conn // from Reader.Connect

	_, err := conn.Do(ctx, func(tx *pcsc.Tx) (struct{}, error) {
		if tx.Fresh() {
			fmt.Println("new connection")
		}
		return struct{}{}, nil
	})
	if err != nil {
		log.Fatal(err)
	}
}

func ExampleReader_Connect() {
	conn, err := pcsc.Reader("Example Reader 00 00").Connect(context.Background(),
		pcsc.WithExchangeTimeout(10*time.Second),
		pcsc.WithProtocols(pcsc.Allow(pcsc.T1)),
	)
	if err != nil {
		log.Fatal(err)
	}
	defer func() {
		if err := conn.Close(); err != nil {
			log.Print(err)
		}
	}()
}

func ExampleWatch() {
	ctx, stop := context.WithTimeout(context.Background(), time.Minute)
	defer stop()

	for ev, err := range pcsc.Watch(ctx) {
		if err != nil {
			log.Fatal(err)
		}
		fmt.Println(ev.Reader, "present:", ev.Present())
	}
}
