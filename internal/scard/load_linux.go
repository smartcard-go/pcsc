//go:build linux && (amd64 || arm64) && !cgobindings

package scard

import (
	"fmt"

	"github.com/ebitengine/purego"
)

const (
	// library ships with pcscd on Linux distributions; install libpcsclite1.
	library = "libpcsclite.so.1"

	// pcsc-lite defines LONG as C long and DWORD as C unsigned long, so both are
	// 64-bit here, and its SCARD_READERSTATE is not packed: 80 bytes with an
	// 8-byte stride.
	readerStateSize = 80

	// pnpNotification is what makes SCardGetStatusChange wake on reader attach or
	// detach; its current state must be the one the service last reported.
	pnpNotification = `\\?PnP?\Notification`
)

func load() (Backend, error) {
	lib, err := purego.Dlopen(library, purego.RTLD_NOW|purego.RTLD_GLOBAL)
	if err != nil {
		return nil, fmt.Errorf("load %s (is pcsc-lite installed and pcscd running?): %w", library, err)
	}
	return bind[int64, uint64](lib, unsuffixed, readerStateSize, Caps{
		PnPNotification:    pnpNotification,
		CancelUnblocksWait: true,
	}), nil
}
