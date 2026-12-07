package scard

import "runtime"

// CtlCode is the platform's SCARD_CTL_CODE: the control code SCardControl
// takes for a function number.
func CtlCode(function uint32) uint32 {
	if runtime.GOOS == "windows" {
		return 0x31<<16 | function<<2
	}
	return 0x42000000 + function
}
