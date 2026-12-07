// Package pcsctest is a PC/SC service in memory, for testing code that uses
// package pcsc without a reader or a card: readers that come and go, cards put
// in and taken out, commands answered by a function, and calls made to fail.
//
//	func TestReadsTheSerial(t *testing.T) {
//		svc := pcsctest.Use(t)
//		svc.AddReader("Reader 0", &pcsctest.Card{
//			ATR:     "\x3B\x8F\x80\x01",
//			Respond: func(command []byte) ([]byte, error) { return []byte{0x12, 0x34, 0x90, 0x00}, nil },
//		})
//		serial, err := readSerial(t.Context(), "Reader 0") // code under test, using package pcsc
//		…
//	}
//
// The service behaves as pcsc-lite does on Linux, reader-attach events
// included, whatever the platform the test runs on.
//
// [pcsc.Watch] returns as soon as its context ends and finishes letting go of
// the service in the background. Inside a testing/synctest bubble, where time
// moves only while the test waits, let it finish before the bubble ends: a
// time.Sleep(time.Second) after cancelling the watch does.
package pcsctest

import (
	"testing"

	"github.com/smartcard-go/pcsc"
	"github.com/smartcard-go/pcsc/internal/scard"
	"github.com/smartcard-go/pcsc/internal/scardtest"
)

// Service is the PC/SC service a test has put in place of the platform's.
// It is safe for concurrent use.
type Service struct{ be *scardtest.Backend }

// Use puts a new Service, with no readers, in place of the platform's for
// every call of package pcsc until the test ends. It replaces the service for
// the whole test binary, so a test that uses it cannot run in parallel: Use
// panics in one that called t.Parallel, as t.Setenv does.
func Use(tb testing.TB) *Service {
	tb.Helper()
	tb.Setenv("PCSCTEST", "in use") // refuses a parallel test
	return &Service{be: scardtest.Use(tb, scard.Caps{
		PnPNotification:    `\\?PnP?\Notification`,
		CancelUnblocksWait: true,
	})}
}

// Card is a card a reader can hold. Its fields are read when it is put in a
// reader; to change them, put it in again with [Service.SetCard].
type Card struct {
	ATR pcsc.ATR

	// Protocol is the protocol the card speaks, [pcsc.T1] when zero.
	Protocol pcsc.Protocol

	// Respond answers each command sent to the card. Nil answers every one
	// with the status word 90 00.
	Respond func(command []byte) ([]byte, error)

	// Mute is a card in the reader that does not answer: connecting to it
	// fails with [pcsc.ErrUnresponsiveCard], and a watch reports it as
	// [pcsc.CardUnresponsive].
	Mute bool
}

func (c *Card) fake() *scardtest.Card {
	if c == nil {
		return nil
	}
	f := &scardtest.Card{ATR: []byte(c.ATR), Protocol: uint32(c.Protocol), Respond: c.Respond}
	if c.Mute {
		f.Flags = scard.StateMute
	}
	return f
}

// AddReader attaches a reader holding card, or an empty one for nil.
func (s *Service) AddReader(name pcsc.Reader, card *Card) { s.be.AddReader(string(name), card.fake()) }

// RemoveReader detaches a reader, and the card in it with it.
func (s *Service) RemoveReader(name pcsc.Reader) { s.be.RemoveReader(string(name)) }

// SetCard puts card in a reader, replacing the one there, or takes the card
// out for nil.
func (s *Service) SetCard(name pcsc.Reader, card *Card) { s.be.SetCard(string(name), card.fake()) }

// Reset resets the card in a reader, as another application can: every
// connection to it finds out on its next call, and its next transaction is
// [pcsc.Tx.Fresh].
func (s *Service) Reset(name pcsc.Reader) { s.be.Reset(string(name)) }

// Group puts readers in a reader group, for [pcsc.ReadersIn].
func (s *Service) Group(name string, readers ...pcsc.Reader) {
	names := make([]string, len(readers))
	for i, r := range readers {
		names[i] = string(r)
	}
	s.be.Group(name, names...)
}

// FailNext makes the next call of op fail with code. Failures queued for the
// same op are used in order.
func (s *Service) FailNext(op Op, code pcsc.Code) { s.be.FailNext(op.String(), uint32(code)) }

// Open is the number of service contexts and connections not yet released:
// both are zero once everything a test opened has been closed.
func (s *Service) Open() (contexts, handles int) { return s.be.Open() }

// Op is a call to the PC/SC service, for [Service.FailNext].
type Op int

const (
	Establish    Op = iota // establishing a context, which every call of pcsc begins with
	ListReaders            // listing readers
	ListGroups             // listing reader groups
	StatusChange           // waiting for a reader to change, as pcsc.Watch does
	Connect                // connecting to a reader
	Disconnect             // closing a connection
	Begin                  // beginning a transaction
	End                    // ending a transaction
	Transmit               // sending a command to the card
	Control                // sending an escape to the reader
	Attribute              // reading an attribute
	SetAttribute           // writing an attribute
	Status                 // asking the card's status
)

var opNames = [...]string{
	Establish:    "EstablishContext",
	ListReaders:  "ListReaders",
	ListGroups:   "ListGroups",
	StatusChange: "GetStatusChange",
	Connect:      "Connect",
	Disconnect:   "Disconnect",
	Begin:        "BeginTransaction",
	End:          "EndTransaction",
	Transmit:     "Transmit",
	Control:      "Control",
	Attribute:    "Attribute",
	SetAttribute: "SetAttribute",
	Status:       "Status",
}

// String is the PC/SC call op stands for, without its SCard prefix.
func (op Op) String() string {
	if op < 0 || int(op) >= len(opNames) {
		return "Op(?)"
	}
	return opNames[op]
}
