package pcsc

import (
	"errors"
	"fmt"
	"slices"

	"github.com/smartcard-go/pcsc/internal/scard"
)

var (
	// ErrUnsupportedPlatform matches [errors.ErrUnsupported].
	ErrUnsupportedPlatform = scard.ErrUnsupported

	// ErrNotBegun wraps a failure before the work reached the card, so nothing
	// was done and retrying is safe.
	ErrNotBegun = errors.New("pcsc: nothing was done on the card")

	// ErrClosed is [Conn.Do] on a connection that [Conn.Close] has let go of,
	// including a Do that was waiting its turn when Close came.
	ErrClosed = errors.New("pcsc: closed")

	// ErrTxEnded is a call on a [Tx] after the work it was handed to has
	// returned.
	ErrTxEnded = errors.New("pcsc: the transaction has ended")

	// ErrDirect is a command sent over a [Direct] connection, which has no
	// protocol to send it with. Use [Tx.Control].
	ErrDirect = errors.New("pcsc: a direct connection has no protocol, so only Control works")

	// ErrAbandoned reports an exchange that outran the exchange timeout. The
	// connection refuses work until that exchange returns, which removing the
	// card forces.
	ErrAbandoned = errors.New("pcsc: the card stopped answering; the connection is abandoned until it does, or the card is removed")

	// ErrPendingCommand reports [Tx.Status] called while an earlier card
	// command on the connection has not yet returned.
	ErrPendingCommand = errors.New("pcsc: the card still has an earlier command")
)

//go:generate go tool -modfile=tools/go.mod enumer -type=Code -linecomment -output errors_enumer.go

// Code is a PC/SC SCARD_F_*, SCARD_E_* or SCARD_W_* code. The platforms agree on every
// value but one: Windows reports an unsupported feature as 0x80100022, which
// is reported here as ErrUnsupportedFeature.
type Code uint32

const (
	ErrInternal           Code = 0x80100001 // internal error
	ErrCancelled          Code = 0x80100002 // operation canceled
	ErrInvalidHandle      Code = 0x80100003 // invalid handle
	ErrInvalidParameter   Code = 0x80100004 // invalid parameter
	ErrNoMemory           Code = 0x80100006 // not enough memory
	ErrInsufficientBuffer Code = 0x80100008 // insufficient buffer
	ErrUnknownReader      Code = 0x80100009 // unknown reader
	ErrTimeout            Code = 0x8010000A // timeout
	ErrSharingViolation   Code = 0x8010000B // sharing violation
	ErrNoSmartcard        Code = 0x8010000C // no smart card in reader
	ErrUnknownCard        Code = 0x8010000D // unknown card
	ErrProtoMismatch      Code = 0x8010000F // protocol mismatch
	ErrNotReady           Code = 0x80100010 // reader or card not ready
	ErrInvalidValue       Code = 0x80100011 // invalid value
	ErrSystemCancelled    Code = 0x80100012 // cancelled by the system
	ErrCommError          Code = 0x80100013 // communication error
	ErrInvalidATR         Code = 0x80100015 // invalid ATR
	ErrNotTransacted      Code = 0x80100016 // transaction failed
	ErrReaderUnavailable  Code = 0x80100017 // reader unavailable
	ErrReaderUnsupported  Code = 0x8010001A // reader unsupported
	ErrDuplicateReader    Code = 0x8010001B // duplicate reader
	ErrCardUnsupported    Code = 0x8010001C // card unsupported
	ErrNoService          Code = 0x8010001D // smart card service not running
	ErrServiceStopped     Code = 0x8010001E // smart card service stopped
	ErrNoReadersAvailable Code = 0x8010002E // no readers available
	ErrUnsupportedFeature Code = 0x8010001F // unsupported feature
	ErrUnsupportedCard    Code = 0x80100065 // unsupported card
	ErrUnresponsiveCard   Code = 0x80100066 // unresponsive card
	ErrUnpoweredCard      Code = 0x80100067 // unpowered card
	ErrResetCard          Code = 0x80100068 // card was reset
	ErrRemovedCard        Code = 0x80100069 // card was removed
	ErrSecurityViolation  Code = 0x8010006A // security violation
)

func (c Code) Error() string {
	if c.IsACode() {
		return fmt.Sprintf("%s (0x%08X)", c.String(), uint32(c))
	}
	return fmt.Sprintf("PC/SC error 0x%08X", uint32(c))
}

// Is treats two pairs of codes as one, since platforms differ in which they
// return: a removed card is an empty reader, an unknown reader an unavailable
// one.
func (c Code) Is(target error) bool {
	switch c {
	case ErrRemovedCard:
		return target == ErrNoSmartcard
	case ErrUnknownReader:
		return target == ErrReaderUnavailable
	default:
		return false
	}
}

// Error is a failed PC/SC call. It unwraps to its [Code].
type Error struct {
	Op   string
	Code Code
}

func (e *Error) Error() string { return e.Op + ": " + e.Code.Error() }
func (e *Error) Unwrap() error { return e.Code }

const windowsUnsupportedFeature uint32 = 0x80100022

func fail(err error) error {
	if f, ok := errors.AsType[*scard.Failure](err); ok {
		if f.Code == windowsUnsupportedFeature {
			return &Error{Op: f.Op, Code: ErrUnsupportedFeature}
		}
		return &Error{Op: f.Op, Code: Code(f.Code)}
	}
	return err
}

var goneCodes = []Code{
	ErrRemovedCard, ErrResetCard, ErrNoSmartcard, ErrUnpoweredCard,
	ErrUnresponsiveCard, ErrReaderUnavailable, ErrInvalidHandle, ErrNotReady,
}

func cardGone(err error) bool { return hasCode(err, goneCodes...) }

func serviceGone(err error) bool {
	return hasCode(err, ErrNoService, ErrServiceStopped, ErrInvalidHandle)
}

func hasCode(err error, codes ...Code) bool {
	e, ok := errors.AsType[*Error](err)
	return ok && slices.Contains(codes, e.Code)
}
