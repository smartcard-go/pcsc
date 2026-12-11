package scard

import (
	"encoding/binary"
	"errors"
	"fmt"
	"io/fs"
	"runtime"
	"slices"
	"strings"
	"time"
	"unsafe"
)

const (
	// maxRecvLength is 65536 bytes of extended-length data plus the two status
	// word bytes.
	maxRecvLength = 65538

	scopeSystem uint32 = 0x0002

	// infinite is SCardGetStatusChange's INFINITE: wait until something changes
	// rather than until a clock runs out.
	infinite uint32 = 0xFFFFFFFF

	// offStateCurrent is past two 8-byte pointers: every platform that loads is
	// 64-bit.
	offStateCurrent = 16
)

type handleType interface{ ~int32 | ~int64 | ~uintptr }

type wordType interface{ ~uint32 | ~uint64 }

// ioRequest mirrors SCARD_IO_REQUEST: two DWORDs, so 8 bytes where DWORD is 32
// bits and 16 where it is a C unsigned long.
type ioRequest[D wordType] struct {
	Protocol  D
	PciLength D
}

type funcs[H handleType, D wordType] struct {
	establishContext func(scope D, reserved1, reserved2 uintptr, ctx *H) D
	releaseContext   func(ctx H) D
	listReaders      func(ctx H, groups *byte, readers *byte, length *D) D
	connect          func(ctx H, reader string, shareMode, protocols D, card *H, activeProtocol *D) D
	disconnect       func(card H, disposition D) D
	transmit         func(card H, sendPci *ioRequest[D], sendBuf *byte, sendLen D, recvPci *ioRequest[D], recvBuf *byte, recvLen *D) D
	control          func(card H, code D, in *byte, inLen D, out *byte, outLen D, returned *D) D
	getAttrib        func(card H, id D, attr *byte, attrLen *D) D
	setAttrib        func(card H, id D, attr *byte, attrLen D) D
	listGroups       func(ctx H, groups *byte, length *D) D
	getStatusChange  func(ctx H, timeout D, states *byte, nStates D) D
	cancel           func(ctx H) D
	beginTransaction func(card H) D
	endTransaction   func(card H, disposition D) D
	status           func(card H, readerName *byte, readerLen *D, state *D, proto *D, atr *byte, atrLen *D) D
}

// binding is a Backend over funcs. SCARD_READERSTATE is encoded by hand, as it
// is 61 bytes packed on macOS, 80 on pcsc-lite and 64 on Windows. Every layout
// holds two pointers, then the current and event DWORDs, so only the stride
// differs.
type binding[H handleType, D wordType] struct {
	fn        funcs[H, D]
	caps      Caps
	stateSize int
}

var _ Backend = (*binding[int32, uint32])(nil)

func wordSize[D wordType]() int { return int(unsafe.Sizeof(D(0))) }

func putWord[D wordType](b []byte, v uint32) {
	if wordSize[D]() == 8 {
		binary.LittleEndian.PutUint64(b, uint64(v))
		return
	}
	binary.LittleEndian.PutUint32(b, v)
}

func getWord[D wordType](b []byte) uint32 {
	if wordSize[D]() == 8 {
		return uint32(binary.LittleEndian.Uint64(b))
	}
	return binary.LittleEndian.Uint32(b)
}

func check[D wordType](op string, code D) error {
	if code == 0 {
		return nil
	}
	return &Failure{Op: op, Code: uint32(code)}
}

func (b *binding[H, D]) Caps() Caps { return b.caps }

func (b *binding[H, D]) EstablishContext() (Context, error) {
	var ctx H
	if err := check("establish context", b.fn.establishContext(D(scopeSystem), 0, 0, &ctx)); err != nil {
		return 0, err
	}
	return Context(ctx), nil
}

func (b *binding[H, D]) ReleaseContext(ctx Context) error {
	return check("release context", b.fn.releaseContext(H(ctx)))
}

func (b *binding[H, D]) Cancel(ctx Context) error {
	return check("cancel", b.fn.cancel(H(ctx)))
}

const (
	// maxMultiString bounds the size of reader/group lists allocated from PC/SC.
	maxMultiString = 1 << 20
	// maxAttributeSize bounds the size of an attribute buffer allocated from PC/SC.
	maxAttributeSize = 64 << 10
	// maxStatusReaderLen and maxStatusATRLen bound Status buffer allocations.
	maxStatusReaderLen = 64 << 10
	maxStatusATRLen    = 4 << 10
)

// ListReaders reads SCardListReaders's multi-string: NUL-separated names
// ended by an empty one.
func (b *binding[H, D]) ListReaders(ctx Context, group string) ([]string, error) {
	var groups *byte
	if group != "" {
		if strings.IndexByte(group, 0) >= 0 {
			return nil, fmt.Errorf("list readers: group name contains NUL byte: %w", fs.ErrInvalid)
		}
		z := append([]byte(group), 0, 0)
		groups = &z[0]
		defer runtime.KeepAlive(z)
	}
	return multiString("list readers", func(buf *byte, n *D) D { return b.fn.listReaders(H(ctx), groups, buf, n) })
}

// ListGroups names the reader groups.
func (b *binding[H, D]) ListGroups(ctx Context) ([]string, error) {
	return multiString("list reader groups", func(buf *byte, n *D) D { return b.fn.listGroups(H(ctx), buf, n) })
}

// multiString reads a NUL-separated list from a call that first reports the size
// it needs, then fills a buffer of that size.
func multiString[D wordType](op string, call func(buf *byte, n *D) D) ([]string, error) {
	const insufficientBuffer = 0x80100008
	for range 4 {
		var length D
		if err := check(op, call(nil, &length)); err != nil {
			return nil, err
		}
		if length == 0 {
			return nil, nil
		}
		if uint64(length) > maxMultiString {
			return nil, fmt.Errorf("%s: the service requested %d bytes, exceeding limit %d", op, length, maxMultiString)
		}
		buf := make([]byte, length)
		rc := call(&buf[0], &length)
		if uint32(rc) == insufficientBuffer {
			continue
		}
		if err := check(op, rc); err != nil {
			return nil, err
		}
		if uint64(length) > uint64(len(buf)) {
			return nil, fmt.Errorf("%s: the service reported %d bytes into a %d-byte buffer", op, length, len(buf))
		}
		return parseMultiString(buf[:length]), nil
	}
	return nil, &Failure{Op: op, Code: insufficientBuffer}
}

func parseMultiString(b []byte) []string {
	var names []string
	for name := range strings.SplitSeq(strings.TrimRight(string(b), "\x00"), "\x00") {
		if name != "" {
			names = append(names, name)
		}
	}
	return names
}

func (b *binding[H, D]) GetStatusChange(ctx Context, timeout time.Duration, states []ReaderState) error {
	if len(states) == 0 {
		return &Failure{Op: "get status change", Code: 0x80100004} // SCARD_E_INVALID_PARAMETER
	}
	var pinner runtime.Pinner
	defer pinner.Unpin()

	buf := make([]byte, b.stateSize*len(states))
	for i, s := range states {
		cstr := append([]byte(s.Name), 0)
		pinner.Pin(&cstr[0])
		off := i * b.stateSize
		// cstr is pinned above, and the service reads the name through this pointer.
		binary.LittleEndian.PutUint64(buf[off:], uint64(uintptr(unsafe.Pointer(&cstr[0]))))
		putWord[D](buf[off+offStateCurrent:], uint32(s.Current))
	}

	if err := check("get status change", b.fn.getStatusChange(H(ctx), D(timeoutMillis(timeout)), &buf[0], D(len(states)))); err != nil {
		return err
	}
	for i := range states {
		entry := buf[i*b.stateSize : (i+1)*b.stateSize]
		states[i].Event = State(getWord[D](entry[offStateCurrent+wordSize[D]():]))

		atrLen := offStateCurrent + 2*wordSize[D]()
		atr := entry[atrLen+wordSize[D]():]
		states[i].ATR = slices.Clone(atr[:min(int(getWord[D](entry[atrLen:])), len(atr))])
	}
	return nil
}

func timeoutMillis(d time.Duration) uint32 {
	if d < 0 {
		return infinite
	}
	return uint32(min(d.Milliseconds(), int64(infinite-1)))
}

func (b *binding[H, D]) Connect(ctx Context, reader string, share, protocols uint32) (Handle, uint32, error) {
	var (
		card  H
		proto D
	)
	if err := check(fmt.Sprintf("connect to %q", reader), b.fn.connect(H(ctx), reader, D(share), D(protocols), &card, &proto)); err != nil {
		return 0, 0, err
	}
	return Handle(card), uint32(proto), nil
}

func (b *binding[H, D]) Disconnect(h Handle, disposition uint32) error {
	return check("disconnect", b.fn.disconnect(H(h), D(disposition)))
}

func (b *binding[H, D]) BeginTransaction(h Handle) error {
	return check("begin transaction", b.fn.beginTransaction(H(h)))
}

func (b *binding[H, D]) EndTransaction(h Handle, disposition uint32) error {
	return check("end transaction", b.fn.endTransaction(H(h), D(disposition)))
}

func (b *binding[H, D]) Transmit(h Handle, protocol uint32, command []byte) ([]byte, error) {
	if len(command) == 0 {
		return nil, fmt.Errorf("transmit: empty command: %w", fs.ErrInvalid)
	}
	defer runtime.KeepAlive(command)
	sendPci := ioRequest[D]{Protocol: D(protocol), PciLength: D(unsafe.Sizeof(ioRequest[D]{}))}
	return withRecv("transmit", func(recv *byte, n *D) D {
		return b.fn.transmit(H(h), &sendPci, &command[0], D(len(command)), nil, recv, n)
	})
}

func (b *binding[H, D]) Control(h Handle, code uint32, in []byte) ([]byte, error) {
	var inPtr *byte
	if len(in) > 0 {
		inPtr = &in[0]
		defer runtime.KeepAlive(in)
	}
	return withRecv("control", func(out *byte, n *D) D {
		size := *n
		return b.fn.control(H(h), D(code), inPtr, D(len(in)), out, size, n)
	})
}

// withRecv runs call with a pooled response buffer and returns a right-sized
// copy of what it reported. Responses can be secret, so the entire buffer is
// wiped before it goes back to the pool.
func withRecv[D wordType](op string, call func(buf *byte, n *D) D) ([]byte, error) {
	buf := recvBuffers.get()
	recv := buf[:]
	defer func() {
		clear(recv)
		recvBuffers.put(buf)
	}()
	n := D(len(recv))

	err := check(op, call(&recv[0], &n))
	if err != nil {
		return nil, err
	}
	return clip(op, recv, n)
}

// clip is the n bytes a call reported of buf, as a copy, so that the 64 KB
// buffer can be reused. A count past the buffer is the driver's mistake.
func clip[D wordType](op string, buf []byte, n D) ([]byte, error) {
	if uint64(n) > uint64(len(buf)) {
		return nil, fmt.Errorf("%s: the driver reported %d response bytes into a %d-byte buffer", op, n, len(buf))
	}
	return slices.Clone(buf[:n]), nil
}

const insufficientBuffer = 0x80100008

func (b *binding[H, D]) SetAttribute(h Handle, id uint32, value []byte) error {
	var p *byte
	if len(value) > 0 {
		p = &value[0]
		defer runtime.KeepAlive(value)
	}
	return check("set attribute", b.fn.setAttrib(H(h), D(id), p, D(len(value))))
}

func (b *binding[H, D]) Attribute(h Handle, id uint32) ([]byte, error) {
	buf := make([]byte, 256)
	for range 2 {
		n := D(len(buf))
		err := check("get attribute", b.fn.getAttrib(H(h), D(id), &buf[0], &n))
		if f, ok := errors.AsType[*Failure](err); ok && f.Code == insufficientBuffer && uint64(n) > uint64(len(buf)) {
			if uint64(n) > maxAttributeSize {
				return nil, fmt.Errorf("get attribute: the driver requested %d bytes, exceeding limit %d", n, maxAttributeSize)
			}
			buf = make([]byte, n)
			continue
		}
		if err != nil {
			return nil, err
		}
		return clip("get attribute", buf, n)
	}
	return nil, errors.New("get attribute: the driver's idea of the size kept changing")
}

func (b *binding[H, D]) Status(h Handle) (Status, error) {
	var readerLen, state, proto, atrLen D
	if err := check("status", b.fn.status(H(h), nil, &readerLen, &state, &proto, nil, &atrLen)); err != nil {
		return Status{}, err
	}
	if uint64(readerLen) > maxStatusReaderLen {
		return Status{}, fmt.Errorf("status: the service requested %d reader bytes, exceeding limit %d", readerLen, maxStatusReaderLen)
	}
	if uint64(atrLen) > maxStatusATRLen {
		return Status{}, fmt.Errorf("status: the service requested %d ATR bytes, exceeding limit %d", atrLen, maxStatusATRLen)
	}

	var (
		readerBuf, atrBuf []byte
		readerPtr, atrPtr *byte
	)
	if readerLen > 0 {
		readerBuf = make([]byte, readerLen)
		readerPtr = &readerBuf[0]
	}
	if atrLen > 0 {
		atrBuf = make([]byte, atrLen)
		atrPtr = &atrBuf[0]
	}
	if err := check("status", b.fn.status(H(h), readerPtr, &readerLen, &state, &proto, atrPtr, &atrLen)); err != nil {
		return Status{}, err
	}
	if uint64(readerLen) > uint64(len(readerBuf)) || uint64(atrLen) > uint64(len(atrBuf)) {
		return Status{}, errors.New("status: the service reported more bytes than it was given room for")
	}

	reader, _, _ := strings.Cut(strings.TrimRight(string(readerBuf[:readerLen]), "\x00"), "\x00")
	return Status{Reader: reader, Protocol: uint32(proto), ATR: slices.Clone(atrBuf[:atrLen])}, nil
}
