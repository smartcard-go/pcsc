package scard

import (
	"errors"
	"io/fs"
	"testing"
)

func TestMultiStringRejectsOversizedAllocation(t *testing.T) {
	_, err := multiString[uint64]("list readers", func(buf *byte, n *uint64) uint64 {
		if buf == nil {
			*n = maxMultiString + 1
			return 0
		}
		t.Fatal("call invoked with buffer despite oversized length")
		return 0
	})
	if err == nil {
		t.Fatal("expected error for oversized multiString length")
	}
}

func TestListReadersRejectsEmbeddedNUL(t *testing.T) {
	b := &binding[int64, uint64]{}
	if _, err := b.ListReaders(0, "foo\x00bar"); !errors.Is(err, fs.ErrInvalid) {
		t.Fatalf("ListReaders with embedded NUL = %v, want fs.ErrInvalid", err)
	}
}
