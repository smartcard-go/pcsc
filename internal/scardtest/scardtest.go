// Package scardtest is an in-memory PC/SC service for tests: readers that cards
// come and go from, transactions that exclude each other, and a transmit a
// test can leave outstanding. Only test files and package pcsctest, its public face,
// may import it.
package scardtest

import (
	"bytes"
	"fmt"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/smartcard-go/pcsc/internal/scard"
)

const (
	CodeCancelled          uint32 = 0x80100002
	CodeInvalid            uint32 = 0x80100003
	CodeUnknownReader      uint32 = 0x80100009
	CodeTimeout            uint32 = 0x8010000A
	CodeNoSmartcard        uint32 = 0x8010000C
	CodeNoReaders          uint32 = 0x8010002E
	CodeProtoMismatch      uint32 = 0x8010000F
	CodeSharingViolation   uint32 = 0x8010000B
	CodeUnresponsive       uint32 = 0x80100066
	CodeUnsupportedFeature uint32 = 0x8010001F
	CodeServiceStopped     uint32 = 0x8010001E
	CodeResetCard          uint32 = 0x80100068
	CodeRemovedCard        uint32 = 0x80100069
)

const shareDirect = 3

// Card is a card a reader can hold.
type Card struct {
	Respond func(command []byte) ([]byte, error)
	ATR     []byte

	// ProtocolRefusal is the code Connect fails with when asked only for a
	// protocol the card does not speak: a mismatch by default, as pcsc-lite
	// answers, or CodeUnresponsive, as some drivers do.
	ProtocolRefusal uint32

	// Flags are reported with the card's state: StateMute for a card that does
	// not answer, StateUnavailable for a reader whose state the service cannot
	// tell.
	Flags scard.State

	generation int    // bumped on a reset, so older handles are told
	Protocol   uint32 // what Connect reports; 2 (T=1) when zero
	txHeld     bool
}

type reader struct {
	name string
	card *Card
}

type conn struct {
	reader     string
	card       *Card // nil for a direct connection to an empty reader
	generation int
	inTx       bool
	direct     bool
	attrs      map[uint32][]byte // what SetAttribute has written
}

// Backend is the fake service.
type Backend struct {
	contexts map[scard.Context]bool
	conns    map[scard.Handle]*conn
	changed  chan struct{}
	cancel   map[scard.Context]chan struct{}
	fail     map[string][]uint32 // op → codes to fail with, in order
	txFree   *sync.Cond
	caps     scard.Caps
	readers  []*reader
	groups   map[string][]string
	log      []string
	next     uint64
	resets   int
	mu       sync.Mutex
	pnpCount uint32 // bumped whenever the reader list changes
	// staleBegin and directWantsProtocol reproduce macOS quirks; see the
	// methods that set them.
	directWantsProtocol bool
	staleBegin          bool
}

var _ scard.Backend = (*Backend)(nil)

// Use puts a new fake in place of the platform's service until the test ends.
func Use(tb testing.TB, caps scard.Caps) *Backend {
	tb.Helper()
	be := New(caps)
	old := scard.Load
	scard.Load = func() (scard.Backend, error) { return be, nil }
	tb.Cleanup(func() { scard.Load = old })
	return be
}

// New is a service with no readers and the given capabilities.
func New(caps scard.Caps) *Backend {
	b := &Backend{
		caps:     caps,
		contexts: make(map[scard.Context]bool),
		conns:    make(map[scard.Handle]*conn),
		changed:  make(chan struct{}),
		cancel:   make(map[scard.Context]chan struct{}),
		fail:     make(map[string][]uint32),
	}
	b.txFree = sync.NewCond(&b.mu)
	return b
}

// AddReader attaches a reader, holding card, which may be nil.
func (b *Backend) AddReader(name string, card *Card) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.readers = append(b.readers, &reader{name: name, card: card})
	b.pnpCount++
	b.broadcast()
}

// RemoveReader detaches a reader, and the card in it with it.
func (b *Backend) RemoveReader(name string) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.readers = slices.DeleteFunc(b.readers, func(r *reader) bool { return r.name == name })
	b.pnpCount++
	b.broadcast()
}

// SetCard puts card in a reader, or takes the card out when card is nil.
func (b *Backend) SetCard(name string, card *Card) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if r := b.find(name); r != nil {
		r.card = card
	}
	b.broadcast()
}

// Reset resets the card in a reader under whoever has it connected: their next
// call is told so, with SCARD_W_RESET_CARD.
func (b *Backend) Reset(name string) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if r := b.find(name); r != nil && r.card != nil {
		r.card.generation++
	}
}

// FailNext makes the next call of op fail with code; queued calls fail in
// order.
func (b *Backend) FailNext(op string, code uint32) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.fail[op] = append(b.fail[op], code)
}

// Log is the calls made so far, as the Backend method's name.
func (b *Backend) Log() []string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return slices.Clone(b.log)
}

// Calls counts the calls of op made so far.
func (b *Backend) Calls(op string) int {
	n := 0
	for _, c := range b.Log() {
		if c == op {
			n++
		}
	}
	return n
}

// BeginSucceedsOnGoneCards makes BeginTransaction succeed on a handle whose card
// has been removed or reset, as it does on macOS, so that only a command finds
// out.
func (b *Backend) BeginSucceedsOnGoneCards() {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.staleBegin = true
}

// DirectWantsAProtocol makes a direct connection refuse no protocol with
// SCARD_E_INVALID_VALUE and accept one, as macOS does.
func (b *Backend) DirectWantsAProtocol() {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.directWantsProtocol = true
}

// Resets counts the transactions that ended by resetting the card.
func (b *Backend) Resets() int {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.resets
}

// CancelAll ends every wait in flight, as a service shutting down would.
func (b *Backend) CancelAll() {
	b.mu.Lock()
	defer b.mu.Unlock()
	for ctx, c := range b.cancel {
		close(c)
		delete(b.cancel, ctx)
	}
}

// Open is the number of contexts and handles not yet released.
func (b *Backend) Open() (contexts, handles int) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return len(b.contexts), len(b.conns)
}

func (b *Backend) find(name string) *reader {
	for _, r := range b.readers {
		if r.name == name {
			return r
		}
	}
	return nil
}

func (b *Backend) broadcast() {
	close(b.changed)
	b.changed = make(chan struct{})
}

func (b *Backend) enter(op string) error {
	b.log = append(b.log, op)
	if q := b.fail[op]; len(q) > 0 {
		b.fail[op] = q[1:]
		return &scard.Failure{Op: op, Code: q[0]}
	}
	return nil
}

func failure(op string, code uint32) error { return &scard.Failure{Op: op, Code: code} }

func (b *Backend) Caps() scard.Caps { return b.caps }

func (b *Backend) EstablishContext() (scard.Context, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if err := b.enter("EstablishContext"); err != nil {
		return 0, err
	}
	b.next++
	ctx := scard.Context(b.next)
	b.contexts[ctx] = true
	return ctx, nil
}

func (b *Backend) ReleaseContext(ctx scard.Context) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	if err := b.enter("ReleaseContext"); err != nil {
		return err
	}
	if !b.contexts[ctx] {
		return failure("release context", CodeInvalid)
	}
	delete(b.contexts, ctx)
	return nil
}

func (b *Backend) Cancel(ctx scard.Context) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	if err := b.enter("Cancel"); err != nil {
		return err
	}
	if !b.contexts[ctx] {
		return failure("cancel", CodeInvalid)
	}
	if c, ok := b.cancel[ctx]; ok {
		close(c)
		delete(b.cancel, ctx)
	}
	return nil
}

func (b *Backend) ListReaders(ctx scard.Context, group string) ([]string, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if err := b.enter("ListReaders"); err != nil {
		return nil, err
	}
	if !b.contexts[ctx] {
		return nil, failure("list readers", CodeInvalid)
	}
	var names []string
	for _, r := range b.readers {
		if group == "" || group == GroupAll || slices.Contains(b.groups[group], r.name) || (group == GroupDefault && b.groups[group] == nil) {
			names = append(names, r.name)
		}
	}
	if len(names) == 0 {
		return nil, failure("list readers", CodeNoReaders)
	}
	return names, nil
}

// The groups every service has. Others are made with Group.
const (
	GroupAll     = "SCard$AllReaders"
	GroupDefault = "SCard$DefaultReaders"
)

// Group puts the named readers in a group of their own, which is made if need be.
func (b *Backend) Group(name string, readers ...string) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.groups == nil {
		b.groups = make(map[string][]string)
	}
	b.groups[name] = readers
}

func (b *Backend) ListGroups(ctx scard.Context) ([]string, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if err := b.enter("ListGroups"); err != nil {
		return nil, err
	}
	if !b.contexts[ctx] {
		return nil, failure("list reader groups", CodeInvalid)
	}
	names := []string{GroupAll, GroupDefault}
	for name := range b.groups {
		if name != GroupDefault {
			names = append(names, name)
		}
	}
	slices.Sort(names)
	return slices.Compact(names), nil
}

func (b *Backend) atrOf(name string) []byte {
	if r := b.find(name); r != nil && r.card != nil {
		return slices.Clone(r.card.ATR)
	}
	return nil
}

func (b *Backend) event(name string) (scard.State, bool) {
	if name == b.caps.PnPNotification && name != "" {
		return scard.State(b.pnpCount << 16), true
	}
	r := b.find(name)
	if r == nil {
		return 0, false
	}
	if r.card == nil {
		return scard.StateEmpty, true
	}
	return scard.StatePresent | r.card.Flags, true
}

func (b *Backend) GetStatusChange(ctx scard.Context, timeout time.Duration, states []scard.ReaderState) error {
	b.mu.Lock()
	if err := b.enter("GetStatusChange"); err != nil {
		b.mu.Unlock()
		return err
	}
	if !b.contexts[ctx] {
		b.mu.Unlock()
		return failure("get status change", CodeInvalid)
	}
	cancelled := make(chan struct{})
	b.cancel[ctx] = cancelled
	defer func() {
		b.mu.Lock()
		delete(b.cancel, ctx)
		b.mu.Unlock()
	}()

	var expired <-chan time.Time
	if timeout >= 0 {
		timer := time.NewTimer(timeout)
		defer timer.Stop()
		expired = timer.C
	}
	for {
		differs := false
		for i := range states {
			ev, ok := b.event(states[i].Name)
			if !ok {
				b.mu.Unlock()
				return failure("get status change", CodeUnknownReader)
			}
			states[i].Event = ev
			states[i].ATR = b.atrOf(states[i].Name)
			if ev != states[i].Current&^scard.StateChanged {
				states[i].Event |= scard.StateChanged
				differs = true
			}
		}
		if differs {
			b.mu.Unlock()
			return nil
		}
		changed := b.changed
		b.mu.Unlock()
		select {
		case <-changed:
		case <-cancelled:
			return failure("get status change", CodeCancelled)
		case <-expired:
			return failure("get status change", CodeTimeout)
		}
		b.mu.Lock()
	}
}

func (b *Backend) Connect(ctx scard.Context, name string, share, protocols uint32) (scard.Handle, uint32, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if err := b.enter("Connect"); err != nil {
		return 0, 0, err
	}
	if !b.contexts[ctx] {
		return 0, 0, failure("connect", CodeInvalid)
	}
	r := b.find(name)
	if r == nil {
		return 0, 0, failure("connect", CodeUnknownReader)
	}
	if share == shareDirect {
		// The reader itself, card or not, and no protocol. A fussy driver wants
		// none asked for.
		switch {
		case b.directWantsProtocol && protocols == 0:
			return 0, 0, failure("connect", 0x80100011)
		case !b.directWantsProtocol && protocols != 0:
			return 0, 0, failure("connect", CodeProtoMismatch)
		}
		b.next++
		h := scard.Handle(b.next)
		c := &conn{reader: name, card: r.card, direct: true}
		if r.card != nil {
			c.generation = r.card.generation
		}
		b.conns[h] = c
		return h, protocols, nil
	}
	if r.card == nil {
		return 0, 0, failure("connect", CodeNoSmartcard)
	}
	switch {
	case r.card.Flags.Has(scard.StateMute):
		return 0, 0, failure("connect", CodeUnresponsive)
	case r.card.Flags.Has(scard.StateUnavailable):
		return 0, 0, failure("connect", CodeSharingViolation)
	}
	proto := r.card.Protocol
	if proto == 0 {
		proto = 2
	}
	if protocols != 0 && protocols&proto == 0 { // the protocols are bit flags: T=0 is 1, T=1 is 2
		code := r.card.ProtocolRefusal
		if code == 0 {
			code = CodeProtoMismatch
		}
		return 0, 0, failure("connect", code)
	}
	b.next++
	h := scard.Handle(b.next)
	b.conns[h] = &conn{reader: name, card: r.card, generation: r.card.generation}
	return h, proto, nil
}

func (b *Backend) live(op string, h scard.Handle) (*conn, error) {
	c, ok := b.conns[h]
	if !ok {
		return nil, failure(op, CodeInvalid)
	}
	r := b.find(c.reader)
	if c.direct {
		if r == nil {
			return nil, failure(op, CodeUnknownReader)
		}
		return c, nil
	}
	switch {
	case r == nil || r.card != c.card:
		return nil, failure(op, CodeRemovedCard)
	case c.card.generation != c.generation:
		return nil, failure(op, CodeResetCard)
	}
	return c, nil
}

func (b *Backend) Disconnect(h scard.Handle, _ uint32) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	if err := b.enter("Disconnect"); err != nil {
		return err
	}
	c, ok := b.conns[h]
	if !ok {
		return failure("disconnect", CodeInvalid)
	}
	if c.inTx {
		c.card.txHeld = false
		b.txFree.Broadcast()
	}
	delete(b.conns, h)
	return nil
}

// BeginTransaction blocks while another connection holds the card's
// transaction, and cannot be interrupted, as the real one cannot.
func (b *Backend) BeginTransaction(h scard.Handle) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	if err := b.enter("BeginTransaction"); err != nil {
		return err
	}
	c, err := b.live("begin transaction", h)
	if known, ok := b.conns[h]; err != nil && b.staleBegin && ok {
		c, err = known, nil
	}
	if err != nil {
		return err
	}
	if c.direct {
		return nil
	}
	for c.card.txHeld {
		b.txFree.Wait()
	}
	c.card.txHeld, c.inTx = true, true
	return nil
}

func (b *Backend) EndTransaction(h scard.Handle, disposition uint32) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	if err := b.enter("EndTransaction"); err != nil {
		return err
	}
	c, ok := b.conns[h]
	if !ok {
		return failure("end transaction", CodeInvalid)
	}
	if c.direct {
		return nil
	}
	if c.inTx {
		c.card.txHeld, c.inTx = false, false
		b.txFree.Broadcast()
	}
	if disposition == 1 { // reset
		b.resets++
		c.card.generation++
		c.generation = c.card.generation
	}
	return nil
}

func (b *Backend) Transmit(h scard.Handle, _ uint32, command []byte) ([]byte, error) {
	b.mu.Lock()
	if err := b.enter("Transmit"); err != nil {
		b.mu.Unlock()
		return nil, err
	}
	c, err := b.live("transmit", h)
	b.mu.Unlock()
	if err != nil {
		return nil, err
	}
	if c.direct {
		return nil, failure("transmit", CodeProtoMismatch)
	}
	if c.card.Respond == nil {
		return []byte{0x90, 0x00}, nil
	}
	return c.card.Respond(bytes.Clone(command))
}

func (b *Backend) Control(h scard.Handle, code uint32, in []byte) ([]byte, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if err := b.enter("Control"); err != nil {
		return nil, err
	}
	if _, err := b.live("control", h); err != nil {
		return nil, err
	}
	if code == scard.CtlCode(3400) {
		return []byte{0x12, 0x04, 0x42, 0x33, 0x00, 0x12, 0x13, 0x04, 0x42, 0x00, 0x00, 0x01}, nil
	}
	return fmt.Appendf(nil, "%x:%x", code, in), nil
}

const (
	attrVendorName         = 0x00010100
	attrATRString          = 0x00090303
	attrDeviceFriendlyName = 0x7FFF0003
)

func (b *Backend) Attribute(h scard.Handle, id uint32) ([]byte, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if err := b.enter("Attribute"); err != nil {
		return nil, err
	}
	c, err := b.live("get attribute", h)
	if err != nil {
		return nil, err
	}
	if v, ok := c.attrs[id]; ok {
		return slices.Clone(v), nil
	}
	switch id {
	case attrVendorName:
		return []byte("Fake Reader Inc.\x00"), nil
	case attrDeviceFriendlyName:
		return append([]byte(c.reader), 0), nil
	case attrATRString:
		if c.card == nil {
			return nil, failure("get attribute", CodeNoSmartcard)
		}
		return slices.Clone(c.card.ATR), nil
	}
	return nil, failure("get attribute", CodeUnsupportedFeature)
}

const attrSuppressT1IFS = 0x7FFF0007

func (b *Backend) SetAttribute(h scard.Handle, id uint32, value []byte) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	if err := b.enter("SetAttribute"); err != nil {
		return err
	}
	c, err := b.live("set attribute", h)
	if err != nil {
		return err
	}
	if id != attrSuppressT1IFS {
		return failure("set attribute", CodeUnsupportedFeature)
	}
	if c.attrs == nil {
		c.attrs = make(map[uint32][]byte)
	}
	c.attrs[id] = slices.Clone(value)
	return nil
}

func (b *Backend) Status(h scard.Handle) (scard.Status, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if err := b.enter("Status"); err != nil {
		return scard.Status{}, err
	}
	c, err := b.live("status", h)
	if err != nil {
		return scard.Status{}, err
	}
	if c.direct {
		st := scard.Status{Reader: c.reader}
		if c.card != nil {
			st.ATR = slices.Clone(c.card.ATR)
		}
		return st, nil
	}
	proto := c.card.Protocol
	if proto == 0 {
		proto = 2
	}
	return scard.Status{Reader: c.reader, Protocol: proto, ATR: slices.Clone(c.card.ATR)}, nil
}
