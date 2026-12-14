// Package scard is the platform's PC/SC service behind one Backend, loaded with
// purego on macOS, Linux and Windows.
//
// The platforms differ in scalar widths and two struct layouts, not in their
// calls, so binding is generic over them. The Backend widens scalars to uint32
// and uint64: every flag fits in 32 bits and a handle survives a round trip.
package scard

import (
	"errors"
	"fmt"
	"time"
)

type (
	Context uint64
	Handle  uint64
)

//go:generate go tool -modfile=../../tools/go.mod enumer -type=State -linecomment -output state_enumer.go

// State is a reader's SCARD_STATE_* bits, identical on every platform. The
// service also keeps an event counter in the high word of the PnP pseudo-reader's
// state, so a State holds more than the named flags, and String names only a
// value that is exactly one of them.
type State uint32

const (
	StateChanged     State = 0x0002 // changed
	StateUnavailable State = 0x0008 // unavailable
	StateEmpty       State = 0x0010 // empty
	StatePresent     State = 0x0020 // present
	StateMute        State = 0x0200 // mute
)

// Has reports whether every bit of flags is set.
func (s State) Has(flags State) bool { return s&flags == flags }

// ReaderState is one entry of a GetStatusChange wait set.
type ReaderState struct {
	Name    string
	Current State  // the state the caller last saw; zero if unaware
	Event   State  // filled in by the call
	ATR     []byte // the ATR of the card in the reader, filled in by the call
}

type Status struct {
	Reader   string
	Protocol uint32
	ATR      []byte
}

// Caps are what the platform's service can do.
type Caps struct {
	// PnPNotification names the pseudo-reader that changes state when a reader
	// attaches or detaches; empty if there is none.
	PnPNotification string

	// CancelUnblocksWait is false on macOS, where SCardCancel against a wait in
	// flight faults the process from inside the framework.
	CancelUnblocksWait bool
}

// Failure is a call that returned a code other than success.
type Failure struct {
	Op   string
	Code uint32
}

func (f *Failure) Error() string { return fmt.Sprintf("%s: PC/SC error 0x%08X", f.Op, f.Code) }

var ErrUnsupported = fmt.Errorf("PC/SC is not available here: %w", errors.ErrUnsupported)

// Backend is the PC/SC API, one call per method. Flag arguments are the
// platform's SCARD_* values.
type Backend interface { //nolint:interfacebloat // mirrors the PC/SC WinSCard C API one call per method
	Caps() Caps

	EstablishContext() (Context, error)
	ReleaseContext(ctx Context) error
	Cancel(ctx Context) error
	// ListReaders names the readers in group, or all of them for "".
	ListReaders(ctx Context, group string) ([]string, error)
	ListGroups(ctx Context) ([]string, error)
	// GetStatusChange blocks until a reader's state differs from its Current,
	// filling in every Event, or fails with SCARD_E_TIMEOUT. A negative timeout
	// waits as long as it takes.
	GetStatusChange(ctx Context, timeout time.Duration, states []ReaderState) error

	// Connect returns the handle and the protocol agreed on.
	Connect(ctx Context, reader string, share, protocols uint32) (Handle, uint32, error)
	Disconnect(h Handle, disposition uint32) error
	BeginTransaction(h Handle) error
	EndTransaction(h Handle, disposition uint32) error
	Transmit(h Handle, protocol uint32, command []byte) ([]byte, error)
	Control(h Handle, code uint32, in []byte) ([]byte, error)
	// Attribute reads a SCARD_ATTR_* of the reader or card behind the handle.
	Attribute(h Handle, id uint32) ([]byte, error)
	SetAttribute(h Handle, id uint32, value []byte) error
	Status(h Handle) (Status, error)
}
