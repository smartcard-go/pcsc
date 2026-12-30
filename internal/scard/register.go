//go:build (darwin || linux || windows) && (amd64 || arm64) && !cgobindings

package scard

import (
	"sync"

	"github.com/ebitengine/purego"
)

// symbols are the entry points whose names differ between platforms. winscard
// exports ANSI (…A) and wide (…W) functions only, and macOS's SCardControl is
// the old five-argument form: the seven-argument one is SCardControl132.
type symbols struct {
	listReaders, connect, getStatusChange, status, control, listGroups string
}

func bind[H handleType, D wordType](lib uintptr, s symbols, stateSize int, caps Caps) *binding[H, D] {
	b := &binding[H, D]{caps: caps, stateSize: stateSize}
	reg := func(fptr any, name string) { purego.RegisterLibFunc(fptr, lib, name) }
	reg(&b.fn.establishContext, "SCardEstablishContext")
	reg(&b.fn.releaseContext, "SCardReleaseContext")
	reg(&b.fn.listReaders, s.listReaders)
	reg(&b.fn.connect, s.connect)
	reg(&b.fn.disconnect, "SCardDisconnect")
	reg(&b.fn.transmit, "SCardTransmit")
	reg(&b.fn.control, s.control)
	reg(&b.fn.getAttrib, "SCardGetAttrib")
	reg(&b.fn.setAttrib, "SCardSetAttrib")
	reg(&b.fn.listGroups, s.listGroups)
	reg(&b.fn.getStatusChange, s.getStatusChange)
	reg(&b.fn.cancel, "SCardCancel")
	reg(&b.fn.beginTransaction, "SCardBeginTransaction")
	reg(&b.fn.endTransaction, "SCardEndTransaction")
	reg(&b.fn.status, s.status)
	return b
}

// Load loads the platform's PC/SC library once and returns its Backend.
var Load = sync.OnceValues(load)
