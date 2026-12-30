//go:build windows && (amd64 || arm64) && cgobindings

package scard

import (
	"C"
	"fmt"
	"runtime"
	"runtime/cgo"
	"unsafe"
)

const (
	// winscard.dll ships with Windows (the Smart Card service, SCardSvr).
	library = "winscard.dll"

	// Windows uses LLP64: DWORD is a 32-bit unsigned int, while SCARDCONTEXT and
	// SCARDHANDLE are ULONG_PTR — pointer-sized.
	readerStateSize = 64
)

//cgo:dynload pcscLib
//cgo:func pcscLib.EstablishContext SCardEstablishContext
//cgo:func pcscLib.ReleaseContext SCardReleaseContext
//cgo:func pcscLib.ListReaders SCardListReadersA
//cgo:func pcscLib.Connect SCardConnectA
//cgo:func pcscLib.Disconnect SCardDisconnect
//cgo:func pcscLib.Transmit SCardTransmit
//cgo:func pcscLib.Control SCardControl
//cgo:func pcscLib.GetAttrib SCardGetAttrib
//cgo:func pcscLib.SetAttrib SCardSetAttrib
//cgo:func pcscLib.ListGroups SCardListReaderGroupsA
//cgo:func pcscLib.GetStatusChange SCardGetStatusChangeA
//cgo:func pcscLib.Cancel SCardCancel
//cgo:func pcscLib.BeginTransaction SCardBeginTransaction
//cgo:func pcscLib.EndTransaction SCardEndTransaction
//cgo:func pcscLib.Status SCardStatusA

type pcscLib struct {
	cgo.Library
}

func (*pcscLib) EstablishContext(scope uint32, reserved1, reserved2 uintptr, ctx *uintptr) uint32
func (*pcscLib) ReleaseContext(ctx uintptr) uint32
func (*pcscLib) ListReaders(ctx uintptr, groups *byte, readers *byte, length *uint32) uint32
func (*pcscLib) Connect(ctx uintptr, reader *byte, shareMode, protocols uint32, card *uintptr, activeProtocol *uint32) uint32
func (*pcscLib) Disconnect(card uintptr, disposition uint32) uint32
func (*pcscLib) Transmit(card uintptr, sendPci unsafe.Pointer, sendBuf *byte, sendLen uint32, recvPci unsafe.Pointer, recvBuf *byte, recvLen *uint32) uint32
func (*pcscLib) Control(card uintptr, code uint32, in *byte, inLen uint32, out *byte, outLen uint32, returned *uint32) uint32
func (*pcscLib) GetAttrib(card uintptr, id uint32, attr *byte, attrLen *uint32) uint32
func (*pcscLib) SetAttrib(card uintptr, id uint32, attr *byte, attrLen uint32) uint32
func (*pcscLib) ListGroups(ctx uintptr, groups *byte, length *uint32) uint32
func (*pcscLib) GetStatusChange(ctx uintptr, timeout uint32, states *byte, nStates uint32) uint32
func (*pcscLib) Cancel(ctx uintptr) uint32
func (*pcscLib) BeginTransaction(card uintptr) uint32
func (*pcscLib) EndTransaction(card uintptr, disposition uint32) uint32
func (*pcscLib) Status(card uintptr, readerName *byte, readerLen *uint32, state *uint32, proto *uint32, atr *byte, atrLen *uint32) uint32

func load() (Backend, error) {
	lib, err := cgo.Open[pcscLib](library)
	if err != nil {
		return nil, fmt.Errorf("load %s (is the Smart Card service running?): %w", library, err)
	}
	return &binding[uintptr, uint32]{
		fn: funcs[uintptr, uint32]{
			establishContext: lib.EstablishContext,
			releaseContext:   lib.ReleaseContext,
			listReaders:      lib.ListReaders,
			connect: func(ctx uintptr, reader string, shareMode, protocols uint32, card *uintptr, activeProtocol *uint32) uint32 {
				z := append([]byte(reader), 0)
				rc := lib.Connect(ctx, &z[0], shareMode, protocols, card, activeProtocol)
				runtime.KeepAlive(z)
				return rc
			},
			disconnect: lib.Disconnect,
			transmit: func(card uintptr, sendPci *ioRequest[uint32], sendBuf *byte, sendLen uint32, recvPci *ioRequest[uint32], recvBuf *byte, recvLen *uint32) uint32 {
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
		caps: Caps{
			PnPNotification:    `\\?PnP?\Notification`,
			CancelUnblocksWait: true,
		},
		stateSize: readerStateSize,
	}, nil
}
