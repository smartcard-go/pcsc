// Package pcsc is a cgo-free PC/SC binding for macOS, Linux and Windows. It
// moves bytes between a program and a smart card, and knows nothing of what
// they mean.
//
//	conn, err := reader.Connect(ctx)
//	if err != nil { … }
//	defer conn.Close() // reports what failed where no caller could be told
//
//	reply, err := conn.Do(ctx, func(tx *pcsc.Tx) ([]byte, error) {
//		return tx.Transmit(ctx, command)
//	})
//
// A [Tx] exists only inside [Conn.Do], so a command cannot be sent outside a
// transaction. [Watch] reports cards arriving and leaving. [WithLogger] logs what
// a card does, never the bytes unless [WithPayloadLogging] asks. On other
// platforms every call fails with [ErrUnsupportedPlatform].
package pcsc
