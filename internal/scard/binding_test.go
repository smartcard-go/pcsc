package scard

import (
	"bytes"
	"errors"
	"io/fs"
	"slices"
	"strings"
	"testing"
	"time"
	"unsafe"
)

// The tests that depend on a platform's scalars are written once, generic over
// them, and run for each platform with the stride its SCARD_READERSTATE has
// there.
const (
	strideDarwin  = 61
	strideLinux   = 80
	strideWindows = 64
)

func newBinding[H handleType, D wordType](stride int) *binding[H, D] {
	b := &binding[H, D]{stateSize: stride}
	b.fn.establishContext = func(_ D, _, _ uintptr, ctx *H) D { *ctx = 7; return 0 }
	b.fn.releaseContext = func(H) D { return 0 }
	b.fn.cancel = func(H) D { return 0 }
	return b
}

// view is the n bytes p points at, which is how a C function sees a buffer.
func view(p *byte, n int) []byte { return unsafe.Slice(p, n) }

func TestEstablishContextRoundTripsTheHandle(t *testing.T) {
	for name, b := range map[string]Backend{
		"darwin":  newBinding[int32, uint32](strideDarwin),
		"linux":   newBinding[int64, uint64](strideLinux),
		"windows": newBinding[uintptr, uint32](strideWindows),
	} {
		if ctx, err := b.EstablishContext(); err != nil || ctx != 7 {
			t.Errorf("%s: EstablishContext = %d, %v", name, ctx, err)
		}
	}
}

func TestFailureCarriesTheOpAndCode(t *testing.T) {
	b := newBinding[int32, uint32](strideDarwin)
	b.fn.releaseContext = func(int32) uint32 { return 0x80100003 }
	f, ok := errors.AsType[*Failure](b.ReleaseContext(1))
	if !ok || f.Op != "release context" || f.Code != 0x80100003 {
		t.Fatalf("ReleaseContext failure = %#v", f)
	}
}

func TestListReaders(t *testing.T) {
	t.Run("darwin", func(t *testing.T) { testListReaders[int32, uint32](t, strideDarwin) })
	t.Run("linux", func(t *testing.T) { testListReaders[int64, uint64](t, strideLinux) })
	t.Run("windows", func(t *testing.T) { testListReaders[uintptr, uint32](t, strideWindows) })
}

func testListReaders[H handleType, D wordType](t *testing.T, stride int) {
	t.Helper()
	multi := []byte("Reader A\x00Reader B\x00\x00")
	b := newBinding[H, D](stride)
	b.fn.listReaders = func(_ H, _ *byte, out *byte, n *D) D {
		*n = D(len(multi))
		if out != nil {
			copy(view(out, len(multi)), multi)
		}
		return 0
	}
	got, err := b.ListReaders(1, "")
	if err != nil || len(got) != 2 || got[0] != "Reader A" || got[1] != "Reader B" {
		t.Fatalf("ListReaders = %q, %v", got, err)
	}
}

func TestListReadersEmpty(t *testing.T) {
	b := newBinding[int32, uint32](strideDarwin)
	b.fn.listReaders = func(int32, *byte, *byte, *uint32) uint32 { return 0 }
	if got, err := b.ListReaders(1, ""); err != nil || got != nil {
		t.Fatalf("ListReaders of nothing = %q, %v", got, err)
	}
}

func TestParseMultiString(t *testing.T) {
	for _, tt := range []struct {
		in   string
		want []string
	}{
		{"", nil},
		{"\x00\x00", nil},
		{"A\x00\x00", []string{"A"}},
		{"A\x00B C\x00\x00", []string{"A", "B C"}},
		{"A\x00\x00\x00B\x00\x00", []string{"A", "B"}},
	} {
		got := parseMultiString([]byte(tt.in))
		if len(got) != len(tt.want) {
			t.Errorf("parseMultiString(%q) = %q, want %q", tt.in, got, tt.want)
			continue
		}
		for i := range got {
			if got[i] != tt.want[i] {
				t.Errorf("parseMultiString(%q) = %q, want %q", tt.in, got, tt.want)
			}
		}
	}
}

func FuzzParseMultiString(f *testing.F) {
	f.Add([]byte("A\x00B\x00\x00"))
	f.Add([]byte{})
	f.Fuzz(func(t *testing.T, b []byte) {
		for _, name := range parseMultiString(b) {
			if name == "" || strings.IndexByte(name, 0) >= 0 {
				t.Fatalf("parseMultiString(%q) produced %q", b, name)
			}
		}
	})
}

func TestGetStatusChangeLayout(t *testing.T) {
	t.Run("darwin", func(t *testing.T) { testGetStatusChange[int32, uint32](t, strideDarwin) })
	t.Run("linux", func(t *testing.T) { testGetStatusChange[int64, uint64](t, strideLinux) })
	t.Run("windows", func(t *testing.T) { testGetStatusChange[uintptr, uint32](t, strideWindows) })
}

// GetStatusChange hands the service an array in the platform's own layout and
// reads the events back from it.
func testGetStatusChange[H handleType, D wordType](t *testing.T, stride int) {
	t.Helper()
	b := newBinding[H, D](stride)
	b.fn.getStatusChange = func(_ H, timeout D, states *byte, n D) D {
		if timeout != 1500 {
			t.Errorf("timeout = %d ms, want 1500", timeout)
		}
		raw := view(states, stride*int(n))
		for i := range int(n) {
			entry := raw[i*stride:]
			if got, want := getWord[D](entry[offStateCurrent:]), uint32(0x100+i); got != want {
				t.Errorf("entry %d current = %#x, want %#x (stride %d)", i, got, want, stride)
			}
			putWord[D](entry[offStateCurrent+wordSize[D]():], uint32(0x2000+i))
			if i == 1 { // the ATR: its length, then the bytes, after the event
				lenAt := offStateCurrent + 2*wordSize[D]()
				putWord[D](entry[lenAt:], uint32(len(wantATR)))
				copy(entry[lenAt+wordSize[D]():], wantATR)
			}
		}
		return 0
	}

	states := []ReaderState{{Name: "A", Current: 0x100}, {Name: "B", Current: 0x101}, {Name: "C", Current: 0x102}}
	if err := b.GetStatusChange(1, 1500*time.Millisecond, states); err != nil {
		t.Fatal(err)
	}
	for i, s := range states {
		if want := State(0x2000 + i); s.Event != want {
			t.Errorf("state %d event = %#x, want %#x", i, s.Event, want)
		}
	}
	if !bytes.Equal(states[1].ATR, wantATR) || len(states[0].ATR) != 0 || len(states[2].ATR) != 0 {
		t.Errorf("ATRs = % x, % x, % x, want only the second: % x", states[0].ATR, states[1].ATR, states[2].ATR, wantATR)
	}
}

var wantATR = []byte{0x3B, 0xFD, 0x13, 0x00, 0x00, 0x81, 0x31, 0xFE}

func TestTimeoutMillis(t *testing.T) {
	for _, tt := range []struct {
		in   time.Duration
		want uint32
	}{
		{0, 0},
		{time.Second, 1000},
		{-1 * time.Millisecond, infinite},
		{-time.Hour, infinite},
		{100000 * time.Hour, infinite - 1},
	} {
		if got := timeoutMillis(tt.in); got != tt.want {
			t.Errorf("timeoutMillis(%v) = %d, want %d", tt.in, got, tt.want)
		}
	}
}

func TestGetStatusChangeNeedsAReader(t *testing.T) {
	b := newBinding[int32, uint32](strideDarwin)
	if err := b.GetStatusChange(1, time.Second, nil); err == nil {
		t.Fatal("GetStatusChange of nothing succeeded")
	}
}

func TestTransmitIORequestWidth(t *testing.T) {
	if got := unsafe.Sizeof(ioRequest[uint32]{}); got != 8 {
		t.Errorf("32-bit DWORD request = %d bytes, want 8", got)
	}
	if got := unsafe.Sizeof(ioRequest[uint64]{}); got != 16 {
		t.Errorf("64-bit DWORD request = %d bytes, want 16", got)
	}

	b := newBinding[int64, uint64](strideLinux)
	b.fn.transmit = func(_ int64, pci *ioRequest[uint64], send *byte, sendLen uint64, _ *ioRequest[uint64], recv *byte, recvLen *uint64) uint64 {
		if pci.Protocol != 2 || pci.PciLength != 16 {
			t.Errorf("send PCI = %+v", *pci)
		}
		if got := view(send, int(sendLen)); !bytes.Equal(got, []byte{1, 2, 3}) {
			t.Errorf("sent % x", got)
		}
		*recvLen = uint64(copy(view(recv, 3), []byte{0xAA, 0x90, 0x00}))
		return 0
	}
	got, err := b.Transmit(9, 2, []byte{1, 2, 3})
	if err != nil || !bytes.Equal(got, []byte{0xAA, 0x90, 0x00}) {
		t.Fatalf("Transmit = % x, %v", got, err)
	}
	if cap(got) > 16 {
		t.Errorf("response keeps a %d-byte buffer alive", cap(got))
	}
}

func TestTransmitRefusesWhatWouldPanic(t *testing.T) {
	b := newBinding[int32, uint32](strideDarwin)
	if _, err := b.Transmit(1, 1, nil); !errors.Is(err, fs.ErrInvalid) {
		t.Errorf("Transmit of nothing = %v, want fs.ErrInvalid", err)
	}
	b.fn.transmit = func(_ int32, _ *ioRequest[uint32], _ *byte, _ uint32, _ *ioRequest[uint32], _ *byte, n *uint32) uint32 {
		*n = maxRecvLength + 1 // a driver claiming more than it was given
		return 0
	}
	if _, err := b.Transmit(1, 1, []byte{0}); err == nil {
		t.Error("Transmit trusted a length past its buffer")
	}
}

func TestControl(t *testing.T) {
	b := newBinding[int32, uint32](strideDarwin)
	b.fn.control = func(_ int32, code uint32, in *byte, inLen uint32, out *byte, _ uint32, n *uint32) uint32 {
		if code != 0x42000003 || inLen != 0 || in != nil {
			t.Errorf("control(%#x, %v, %d)", code, in, inLen)
		}
		*n = uint32(copy(view(out, 2), []byte{9, 8}))
		return 0
	}
	got, err := b.Control(1, 0x42000003, nil)
	if err != nil || !bytes.Equal(got, []byte{9, 8}) {
		t.Fatalf("Control = % x, %v", got, err)
	}
}

func TestStatus(t *testing.T) {
	t.Run("darwin", func(t *testing.T) { testStatus[int32, uint32](t, strideDarwin) })
	t.Run("linux", func(t *testing.T) { testStatus[int64, uint64](t, strideLinux) })
	t.Run("windows", func(t *testing.T) { testStatus[uintptr, uint32](t, strideWindows) })
}

// Status asks for the lengths first, then for the contents.
func testStatus[H handleType, D wordType](t *testing.T, stride int) {
	t.Helper()
	atr := []byte{0x3B, 0x8F, 0x80, 0x01}
	name := []byte("Reader A\x00\x00")
	b := newBinding[H, D](stride)
	b.fn.status = func(_ H, reader *byte, readerLen *D, _ *D, proto *D, atrOut *byte, atrLen *D) D {
		*proto = 2
		*readerLen, *atrLen = D(len(name)), D(len(atr))
		if reader != nil {
			copy(view(reader, len(name)), name)
		}
		if atrOut != nil {
			copy(view(atrOut, len(atr)), atr)
		}
		return 0
	}
	st, err := b.Status(1)
	if err != nil || st.Reader != "Reader A" || st.Protocol != 2 || !bytes.Equal(st.ATR, atr) {
		t.Fatalf("Status = %+v, %v", st, err)
	}
}

func TestCtlCodeConventions(t *testing.T) {
	if CtlCode(1) == CtlCode(2) {
		t.Error("CtlCode ignores its function")
	}
}

func BenchmarkTransmit(b *testing.B) {
	bd := newBinding[int64, uint64](strideLinux)
	bd.fn.transmit = func(_ int64, _ *ioRequest[uint64], _ *byte, _ uint64, _ *ioRequest[uint64], recv *byte, n *uint64) uint64 {
		*n = uint64(copy(view(recv, 2), []byte{0x90, 0x00}))
		return 0
	}
	command := []byte{0x00, 0xA4, 0x04, 0x00}
	b.ReportAllocs()
	for b.Loop() {
		if _, err := bd.Transmit(1, 2, command); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkParseMultiString(b *testing.B) {
	multi := []byte("Reader A\x00Reader B\x00Reader C\x00\x00")
	b.ReportAllocs()
	for b.Loop() {
		parseMultiString(multi)
	}
}

func TestState(t *testing.T) {
	for _, s := range StateValues() {
		if !s.IsAState() || s.String() == "" {
			t.Errorf("%#x is not named", uint32(s))
		}
	}
	if got := StatePresent.String(); got != "present" {
		t.Errorf("StatePresent = %q", got)
	}
	// The service's event counter rides in the high word, beside the flags.
	counted := State(0x00050000) | StatePresent | StateChanged
	if !counted.Has(StatePresent) || !counted.Has(StatePresent|StateChanged) || counted.Has(StateMute) {
		t.Errorf("Has misreads %#x", uint32(counted))
	}
	if counted.IsAState() {
		t.Error("a state with an event counter is not one flag")
	}
}

// A response can be secret, and the buffer it came in goes back to a pool: it
// must be wiped, on success and on failure.
func TestResponsesAreWipedFromThePooledBuffer(t *testing.T) {
	secret := []byte{0xDE, 0xAD, 0xBE, 0xEF, 0x01, 0x02, 0x03, 0x04}

	t.Run("transmit", func(t *testing.T) {
		var seen *byte
		b := newBinding[int64, uint64](strideLinux)
		b.fn.transmit = func(_ int64, _ *ioRequest[uint64], _ *byte, _ uint64, _ *ioRequest[uint64], recv *byte, n *uint64) uint64 {
			seen = recv
			*n = uint64(copy(view(recv, len(secret)), secret))
			return 0
		}
		got, err := b.Transmit(1, 2, []byte{1})
		if err != nil || !bytes.Equal(got, secret) {
			t.Fatalf("Transmit = % x, %v", got, err)
		}
		if left := view(seen, len(secret)); !bytes.Equal(left, make([]byte, len(secret))) {
			t.Errorf("the pooled buffer still holds % x", left)
		}
	})

	t.Run("control", func(t *testing.T) {
		var seen *byte
		b := newBinding[int32, uint32](strideDarwin)
		b.fn.control = func(_ int32, _ uint32, _ *byte, _ uint32, out *byte, _ uint32, n *uint32) uint32 {
			seen = out
			*n = uint32(copy(view(out, len(secret)), secret))
			return 0
		}
		if _, err := b.Control(1, 1, nil); err != nil {
			t.Fatal(err)
		}
		if left := view(seen, len(secret)); !bytes.Equal(left, make([]byte, len(secret))) {
			t.Errorf("the pooled buffer still holds % x", left)
		}
	})

	t.Run("a failure that wrote something first", func(t *testing.T) {
		var seen *byte
		b := newBinding[int64, uint64](strideLinux)
		b.fn.transmit = func(_ int64, _ *ioRequest[uint64], _ *byte, _ uint64, _ *ioRequest[uint64], recv *byte, _ *uint64) uint64 {
			seen = recv
			copy(view(recv, len(secret)), secret)
			return 0x80100069 // the card was removed, after the driver had written
		}
		if _, err := b.Transmit(1, 2, []byte{1}); err == nil {
			t.Fatal("Transmit succeeded")
		}
		if left := view(seen, len(secret)); !bytes.Equal(left, make([]byte, len(secret))) {
			t.Errorf("the pooled buffer still holds % x after a failure", left)
		}
	})

	t.Run("a driver that claims more than it was given", func(t *testing.T) {
		b := newBinding[int32, uint32](strideDarwin)
		b.fn.transmit = func(_ int32, _ *ioRequest[uint32], _ *byte, _ uint32, _ *ioRequest[uint32], _ *byte, n *uint32) uint32 {
			*n = maxRecvLength + 1
			return 0
		}
		if _, err := b.Transmit(1, 1, []byte{0}); err == nil {
			t.Error("Transmit trusted a length past its buffer")
		}
	})
}

func TestAttributeRetriesWithTheSizeTheDriverAsksFor(t *testing.T) {
	big := bytes.Repeat([]byte{'x'}, 300) // more than the first buffer holds
	calls := 0
	b := newBinding[int64, uint64](strideLinux)
	b.fn.getAttrib = func(_ int64, id uint64, attr *byte, n *uint64) uint64 {
		calls++
		if id != 0x00010100 {
			t.Errorf("attribute %#x", id)
		}
		if int(*n) < len(big) {
			*n = uint64(len(big))
			return insufficientBuffer
		}
		*n = uint64(copy(view(attr, len(big)), big))
		return 0
	}
	got, err := b.Attribute(1, 0x00010100)
	if err != nil || !bytes.Equal(got, big) || calls != 2 {
		t.Errorf("Attribute = %d bytes, %v after %d calls, want 300 bytes after 2", len(got), err, calls)
	}
}

func TestAttributeFailures(t *testing.T) {
	b := newBinding[int32, uint32](strideDarwin)

	b.fn.getAttrib = func(int32, uint32, *byte, *uint32) uint32 { return 0x8010001F }
	if f, ok := errors.AsType[*Failure](func() error { _, err := b.Attribute(1, 1); return err }()); !ok || f.Code != 0x8010001F {
		t.Errorf("an unsupported attribute: %v", f)
	}

	// A driver that keeps asking for more is not given a third try.
	calls := 0
	b.fn.getAttrib = func(_ int32, _ uint32, _ *byte, n *uint32) uint32 {
		calls++
		*n += 1000
		return insufficientBuffer
	}
	if _, err := b.Attribute(1, 1); err == nil || calls != 2 {
		t.Errorf("a driver that never settles: %v after %d calls", err, calls)
	}

	b.fn.getAttrib = func(_ int32, _ uint32, _ *byte, n *uint32) uint32 { *n = 1 << 20; return 0 }
	if _, err := b.Attribute(1, 1); err == nil {
		t.Error("Attribute trusted a length past its buffer")
	}
}

func TestListReadersAsksForTheGroup(t *testing.T) {
	b := newBinding[int32, uint32](strideDarwin)
	var asked string
	b.fn.listReaders = func(_ int32, groups, _ *byte, n *uint32) uint32 {
		if groups != nil {
			asked = string(view(groups, len("mine\x00\x00")))
		}
		*n = 0
		return 0
	}
	if _, err := b.ListReaders(1, "mine"); err != nil || asked != "mine\x00\x00" {
		t.Errorf("group asked for = %q, %v", asked, err)
	}
	asked = "untouched"
	if _, err := b.ListReaders(1, ""); err != nil || asked != "untouched" {
		t.Errorf("no group still named one: %q, %v", asked, err)
	}
}

func TestListGroups(t *testing.T) {
	multi := []byte("one\x00two\x00\x00")
	b := newBinding[int64, uint64](strideLinux)
	b.fn.listGroups = func(_ int64, out *byte, n *uint64) uint64 {
		*n = uint64(len(multi))
		if out != nil {
			copy(view(out, len(multi)), multi)
		}
		return 0
	}
	if got, err := b.ListGroups(1); err != nil || !slices.Equal(got, []string{"one", "two"}) {
		t.Errorf("ListGroups = %q, %v", got, err)
	}
}

func TestSetAttribute(t *testing.T) {
	b := newBinding[int32, uint32](strideDarwin)
	var gotID uint32
	var gotValue []byte
	b.fn.setAttrib = func(_ int32, id uint32, p *byte, n uint32) uint32 {
		gotID = id
		if p != nil {
			gotValue = slices.Clone(view(p, int(n)))
		}
		return 0
	}
	if err := b.SetAttribute(1, 0x7FFF0007, []byte{1, 2}); err != nil || gotID != 0x7FFF0007 || !bytes.Equal(gotValue, []byte{1, 2}) {
		t.Errorf("SetAttribute wrote %#x % x, %v", gotID, gotValue, err)
	}
	b.fn.setAttrib = func(int32, uint32, *byte, uint32) uint32 { return 0x8010001F }
	if err := b.SetAttribute(1, 1, nil); err == nil {
		t.Error("a driver's refusal was lost")
	}
}
