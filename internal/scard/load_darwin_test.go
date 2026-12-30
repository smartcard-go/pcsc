//go:build darwin && (amd64 || arm64) && !cgobindings

package scard

import "testing"

// The binding makes the seven-argument call, and the name SCardControl is the
// five-argument one on macOS: bound to it, every Control fails as an invalid
// parameter.
func TestDarwinBindsTheSevenArgumentControl(t *testing.T) {
	if got := darwinSymbols.control; got != "SCardControl132" {
		t.Errorf("control is bound as %q, want SCardControl132", got)
	}
}
