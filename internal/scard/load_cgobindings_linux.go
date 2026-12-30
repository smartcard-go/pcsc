//go:build linux && (amd64 || arm64) && cgobindings

package scard

import (
	"C"
	"fmt"
	"runtime"
	"runtime/cgo"
	"unsafe"
)

const (
	// library ships with pcscd on Linux distributions; install libpcsclite1.
	library = "libpcsclite.so.1"

	// pcsc-lite defines LONG as C long and DWORD as C unsigned long, so both are
	// 64-bit here, and its SCARD_READERSTATE is not packed: 80 bytes with an
	// 8-byte stride.
	readerStateSize = 80

	// pnpNotification is what makes SCardGetStatusChange wake on reader attach or
	// detach; its current state must be the one the service last reported.
	pnpNotification = `\\?PnP?\Notification`
)

//cgo:dynload pcscLib
//cgo:func pcscLib.EstablishContext SCardEstablishContext
//cgo:func pcscLib.ReleaseContext SCardReleaseContext
//cgo:func pcscLib.ListReaders SCardListReaders
//cgo:func pcscLib.Connect SCardConnect
//cgo:func pcscLib.Disconnect SCardDisconnect
//cgo:func pcscLib.Transmit SCardTransmit
//cgo:func pcscLib.Control SCardControl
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

func (*pcscLib) EstablishContext(scope uint64, reserved1, reserved2 uintptr, ctx *int64) uint64
func (*pcscLib) ReleaseContext(ctx int64) uint64
func (*pcscLib) ListReaders(ctx int64, groups *byte, readers *byte, length *uint64) uint64
func (*pcscLib) Connect(ctx int64, reader *byte, shareMode, protocols uint64, card *int64, activeProtocol *uint64) uint64
func (*pcscLib) Disconnect(card int64, disposition uint64) uint64
func (*pcscLib) Transmit(card int64, sendPci unsafe.Pointer, sendBuf *byte, sendLen uint64, recvPci unsafe.Pointer, recvBuf *byte, recvLen *uint64) uint64
func (*pcscLib) Control(card int64, code uint64, in *byte, inLen uint64, out *byte, outLen uint64, returned *uint64) uint64
func (*pcscLib) GetAttrib(card int64, id uint64, attr *byte, attrLen *uint64) uint64
func (*pcscLib) SetAttrib(card int64, id uint64, attr *byte, attrLen uint64) uint64
func (*pcscLib) ListGroups(ctx int64, groups *byte, length *uint64) uint64
func (*pcscLib) GetStatusChange(ctx int64, timeout uint64, states *byte, nStates uint64) uint64
func (*pcscLib) Cancel(ctx int64) uint64
func (*pcscLib) BeginTransaction(card int64) uint64
func (*pcscLib) EndTransaction(card int64, disposition uint64) uint64
func (*pcscLib) Status(card int64, readerName *byte, readerLen *uint64, state *uint64, proto *uint64, atr *byte, atrLen *uint64) uint64

func load() (Backend, error) {
	lib, err := cgo.Open[pcscLib](library)
	if err != nil {
		return nil, fmt.Errorf("load %s (is pcsc-lite installed and pcscd running?): %w", library, err)
	}
	return &binding[int64, uint64]{
		fn: funcs[int64, uint64]{
			establishContext: lib.EstablishContext,
			releaseContext:   lib.ReleaseContext,
			listReaders:      lib.ListReaders,
			connect: func(ctx int64, reader string, shareMode, protocols uint64, card *int64, activeProtocol *uint64) uint64 {
				z := append([]byte(reader), 0)
				rc := lib.Connect(ctx, &z[0], shareMode, protocols, card, activeProtocol)
				runtime.KeepAlive(z)
				return rc
			},
			disconnect: lib.Disconnect,
			transmit: func(card int64, sendPci *ioRequest[uint64], sendBuf *byte, sendLen uint64, recvPci *ioRequest[uint64], recvBuf *byte, recvLen *uint64) uint64 {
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
			PnPNotification:    pnpNotification,
			CancelUnblocksWait: true,
		},
		stateSize: readerStateSize,
	}, nil
}
