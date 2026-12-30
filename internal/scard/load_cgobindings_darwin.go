//go:build darwin && (amd64 || arm64) && cgobindings

package scard

import (
	"C"
	"fmt"
	"runtime"
	"runtime/cgo"
	"unsafe"
)

const (
	library = "/System/Library/Frameworks/PCSC.framework/PCSC"

	// Apple's PCSC framework uses 32-bit handles and DWORDs, and its pcsclite.h
	// wraps SCARD_READERSTATE in #pragma pack(1): 61 bytes, no padding, where a
	// natural Go struct would be padded to a 64-byte stride.
	readerStateSize = 61
)

//cgo:dynload pcscLib
//cgo:func pcscLib.EstablishContext SCardEstablishContext
//cgo:func pcscLib.ReleaseContext SCardReleaseContext
//cgo:func pcscLib.ListReaders SCardListReaders
//cgo:func pcscLib.Connect SCardConnect
//cgo:func pcscLib.Disconnect SCardDisconnect
//cgo:func pcscLib.Transmit SCardTransmit
//cgo:func pcscLib.Control SCardControl132
//cgo:func pcscLib.GetAttrib SCardGetAttrib
//cgo:func pcscLib.SetAttrib SCardSetAttrib
//cgo:func pcscLib.ListGroups SCardListReaderGroups
//cgo:func pcscLib.GetStatusChange SCardGetStatusChange
//cgo:func pcscLib.Cancel SCardCancel
//cgo:func pcscLib.BeginTransaction SCardBeginTransaction
//cgo:func pcscLib.EndTransaction SCardEndTransaction
//cgo:func pcscLib.Status SCardStatus

type pcscLib struct {
	cgo.Library
}

func (*pcscLib) EstablishContext(scope uint32, reserved1, reserved2 uintptr, ctx *int32) uint32
func (*pcscLib) ReleaseContext(ctx int32) uint32
func (*pcscLib) ListReaders(ctx int32, groups *byte, readers *byte, length *uint32) uint32
func (*pcscLib) Connect(ctx int32, reader *byte, shareMode, protocols uint32, card *int32, activeProtocol *uint32) uint32
func (*pcscLib) Disconnect(card int32, disposition uint32) uint32
func (*pcscLib) Transmit(card int32, sendPci unsafe.Pointer, sendBuf *byte, sendLen uint32, recvPci unsafe.Pointer, recvBuf *byte, recvLen *uint32) uint32
func (*pcscLib) Control(card int32, code uint32, in *byte, inLen uint32, out *byte, outLen uint32, returned *uint32) uint32
func (*pcscLib) GetAttrib(card int32, id uint32, attr *byte, attrLen *uint32) uint32
func (*pcscLib) SetAttrib(card int32, id uint32, attr *byte, attrLen uint32) uint32
func (*pcscLib) ListGroups(ctx int32, groups *byte, length *uint32) uint32
func (*pcscLib) GetStatusChange(ctx int32, timeout uint32, states *byte, nStates uint32) uint32
func (*pcscLib) Cancel(ctx int32) uint32
func (*pcscLib) BeginTransaction(card int32) uint32
func (*pcscLib) EndTransaction(card int32, disposition uint32) uint32
func (*pcscLib) Status(card int32, readerName *byte, readerLen *uint32, state *uint32, proto *uint32, atr *byte, atrLen *uint32) uint32

func load() (Backend, error) {
	lib, err := cgo.Open[pcscLib](library)
	if err != nil {
		return nil, fmt.Errorf("load %s: %w", library, err)
	}
	return &binding[int32, uint32]{
		fn: funcs[int32, uint32]{
			establishContext: lib.EstablishContext,
			releaseContext:   lib.ReleaseContext,
			listReaders:      lib.ListReaders,
			connect: func(ctx int32, reader string, shareMode, protocols uint32, card *int32, activeProtocol *uint32) uint32 {
				z := append([]byte(reader), 0)
				rc := lib.Connect(ctx, &z[0], shareMode, protocols, card, activeProtocol)
				runtime.KeepAlive(z)
				return rc
			},
			disconnect: lib.Disconnect,
			transmit: func(card int32, sendPci *ioRequest[uint32], sendBuf *byte, sendLen uint32, recvPci *ioRequest[uint32], recvBuf *byte, recvLen *uint32) uint32 {
				return lib.Transmit(card, unsafe.Pointer(sendPci), sendBuf, sendLen, unsafe.Pointer(recvPci), recvBuf, recvLen)
			},
			control:          lib.Control,
			getAttrib:        lib.GetAttrib,
			setAttrib:        lib.SetAttrib,
			listGroups:       lib.ListGroups,
			getStatusChange:  lib.GetStatusChange,
			cancel:           lib.Cancel,
			beginTransaction: lib.BeginTransaction,
			endTransaction:   lib.EndTransaction,
			status:           lib.Status,
		},
		caps:      Caps{},
		stateSize: readerStateSize,
	}, nil
}
