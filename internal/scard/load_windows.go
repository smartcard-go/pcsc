//go:build windows && (amd64 || arm64) && !cgobindings

package scard

import (
	"fmt"

	"golang.org/x/sys/windows"
)

const (
	// winscard.dll ships with Windows (the Smart Card service, SCardSvr).
	library = "winscard.dll"

	// Windows uses LLP64: DWORD is a 32-bit unsigned int, while SCARDCONTEXT and
	// SCARDHANDLE are ULONG_PTR — pointer-sized.
	readerStateSize = 64
)

func load() (Backend, error) {
	dll := windows.NewLazySystemDLL(library)
	if err := dll.Load(); err != nil {
		return nil, fmt.Errorf("load %s (is the Smart Card service running?): %w", library, err)
	}
	return bind[uintptr, uint32](dll.Handle(), symbols{"SCardListReadersA", "SCardConnectA", "SCardGetStatusChangeA", "SCardStatusA", "SCardControl", "SCardListReaderGroupsA"}, readerStateSize, Caps{
		PnPNotification:    `\\?PnP?\Notification`,
		CancelUnblocksWait: true,
	}), nil
}
