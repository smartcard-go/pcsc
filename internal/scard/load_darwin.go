//go:build darwin && (amd64 || arm64) && !cgobindings

package scard

import (
	"fmt"

	"github.com/ebitengine/purego"
)

const (
	library = "/System/Library/Frameworks/PCSC.framework/PCSC"

	// Apple's PCSC framework uses 32-bit handles and DWORDs, and its pcsclite.h
	// wraps SCARD_READERSTATE in #pragma pack(1): 61 bytes, no padding, where a
	// natural Go struct would be padded to a 64-byte stride.
	readerStateSize = 61
)

// darwinSymbols are unsuffixed but for SCardControl, which is the
// five-argument form here; see symbols.
var darwinSymbols = func() symbols {
	s := unsuffixed
	s.control = "SCardControl132"
	return s
}()

func load() (Backend, error) {
	lib, err := purego.Dlopen(library, purego.RTLD_NOW|purego.RTLD_GLOBAL)
	if err != nil {
		return nil, fmt.Errorf("load %s: %w", library, err)
	}
	return bind[int32, uint32](lib, darwinSymbols, readerStateSize, Caps{}), nil
}
