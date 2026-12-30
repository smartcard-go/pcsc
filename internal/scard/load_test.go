//go:build (darwin || linux || windows) && (amd64 || arm64)

package scard

import (
	"runtime"
	"testing"
)

// Loading binds every entry point by name, and a name the library does not
// export is a panic, so this finds a symbol that is wrong for the platform —
// which no fake can.
func TestLoadBindsEveryEntryPoint(t *testing.T) {
	be, err := Load()
	if err != nil {
		if runtime.GOOS == "darwin" || runtime.GOOS == "windows" {
			t.Fatalf("Load: %v", err) // the library ships with the OS
		}
		t.Skipf("no PC/SC library here: %v", err)
	}
	if be == nil {
		t.Fatal("Load returned no backend")
	}
}

func BenchmarkRealCall(b *testing.B) {
	be, err := Load()
	if err != nil {
		b.Skipf("no PC/SC library here: %v", err)
	}
	b.ReportAllocs()
	for b.Loop() {
		_ = be.ReleaseContext(0)
	}
}
