package pcsc

import (
	"encoding/hex"
	"fmt"
	"strings"

	"github.com/smartcard-go/pcsc/internal/scard"
)

// Reader is a reader's name as the service lists it.
type Reader string

//go:generate go tool -modfile=tools/go.mod enumer -type=Protocol,ShareMode,Disposition,Attribute,CardState -linecomment -text -output types_enumer.go

// Protocol is the transmission protocol a card and reader agreed on.
type Protocol uint32

const (
	T0 Protocol = 1 // T=0
	T1 Protocol = 2 // T=1
)

// Protocols is the set a connection may agree on, as opposed to the one it did.
type Protocols uint32

// AnyProtocol lets the card and reader agree on T=0 or T=1, and is what
// [Reader.Connect] asks for by default.
const AnyProtocol = Protocols(T0 | T1)

// Allow is the set of the given protocols.
func Allow(ps ...Protocol) Protocols {
	var set Protocols
	for _, p := range ps {
		set |= Protocols(p)
	}
	return set
}

// Has reports whether p is in the set.
func (s Protocols) Has(p Protocol) bool { return s&Protocols(p) != 0 }

// ShareMode is whether others may connect to the card too.
type ShareMode uint32

const (
	Exclusive ShareMode = 1 // exclusive

	Shared ShareMode = 2 // shared

	// Direct connects to the reader itself, with or without a card in it, and
	// negotiates no protocol: only Control works, for the reader's own escapes.
	Direct ShareMode = 3 // direct
)

// Disposition is what happens to the card when a transaction ends or a
// connection closes.
type Disposition uint32

const (
	Leave   Disposition = 0 // leave
	Reset   Disposition = 1 // reset
	Unpower Disposition = 2 // unpower
	Eject   Disposition = 3 // eject
)

// Attribute names a SCARD_ATTR_* property of the reader or card, for
// [Tx.Attribute]. A driver answers the ones it has.
type Attribute uint32

const (
	VendorName         Attribute = 0x00010100 // vendor name
	SuppressT1IFS      Attribute = 0x7FFF0007 // suppress T=1 IFS request
	VendorIFDType      Attribute = 0x00010101 // vendor IFD type
	VendorIFDVersion   Attribute = 0x00010102 // vendor IFD version
	VendorIFDSerial    Attribute = 0x00010103 // vendor IFD serial number
	ChannelID          Attribute = 0x00020110 // channel id
	ATRString          Attribute = 0x00090303 // ATR string
	DeviceFriendlyName Attribute = 0x7FFF0003 // device friendly name
	DeviceSystemName   Attribute = 0x7FFF0004 // device system name
)

// ATR is a card's Answer To Reset. It is a string so that it can be compared and
// used as a map key; Bytes has the bytes.
type ATR string

// String is the ATR in upper-case hex, such as 3B8F8001.
func (a ATR) String() string { return strings.ToUpper(hex.EncodeToString([]byte(a))) }

// Bytes is a copy of the ATR's bytes.
func (a ATR) Bytes() []byte { return []byte(a) }

// Status is what the reader reports about the card in it.
type Status struct {
	Reader   Reader
	Protocol Protocol
	ATR      ATR
}

// CardState is what a reader holds, as far as a program can tell.
type CardState uint8

const (
	CardEmpty        CardState = iota // empty
	CardPresent                       // present
	CardUnresponsive                  // unresponsive
	CardUnavailable                   // unavailable
)

// Event is a reader coming to hold something different. A card that is there
// but mute, such as one the wrong way round, is not nothing, and a reader that
// detaches while holding anything is reported empty.
type Event struct {
	Reader Reader
	State  CardState

	// ATR is the card's, when it answers.
	ATR ATR
}

// Present reports whether the reader holds a card that answers: State is
// [CardPresent].
func (e Event) Present() bool { return e.State == CardPresent }

func (e Event) String() string {
	switch e.State {
	case CardEmpty:
		return fmt.Sprintf("%s: card removed", e.Reader)
	case CardPresent:
		if e.ATR == "" {
			return fmt.Sprintf("%s: card present", e.Reader)
		}
		return fmt.Sprintf("%s: card present, ATR %s", e.Reader, e.ATR)
	case CardUnresponsive:
		return fmt.Sprintf("%s: a card is in the reader but does not respond", e.Reader)
	case CardUnavailable:
		return fmt.Sprintf("%s: the service cannot tell what the reader holds", e.Reader)
	}
	return fmt.Sprintf("%s: the card is %s", e.Reader, e.State) // a state this version does not know
}

// ControlCode addresses a reader escape command; its value differs by platform.
type ControlCode uint32

// CtlCode is the platform's SCARD_CTL_CODE for a function number.
func CtlCode(function uint32) ControlCode { return ControlCode(scard.CtlCode(function)) }
