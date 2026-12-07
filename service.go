package pcsc

import (
	"time"

	"github.com/smartcard-go/pcsc/internal/scard"
)

type service struct{ be scard.Backend }

func connectService() (service, error) {
	be, err := scard.Load()
	return service{be}, err
}

func (s service) caps() scard.Caps { return s.be.Caps() }

func outcome[T any](v T, err error) (T, error) { return v, fail(err) }

func (s service) establish() (scard.Context, error) { return outcome(s.be.EstablishContext()) }
func (s service) release(ctx scard.Context) error   { return fail(s.be.ReleaseContext(ctx)) }
func (s service) cancel(ctx scard.Context) error    { return fail(s.be.Cancel(ctx)) }

func (s service) readers(ctx scard.Context, group string) ([]string, error) {
	return outcome(s.be.ListReaders(ctx, group))
}

func (s service) groups(ctx scard.Context) ([]string, error) { return outcome(s.be.ListGroups(ctx)) }

func (s service) setAttribute(h scard.Handle, a Attribute, value []byte) error {
	return fail(s.be.SetAttribute(h, uint32(a), value))
}

func (s service) statusChange(ctx scard.Context, timeout time.Duration, set []scard.ReaderState) error {
	return fail(s.be.GetStatusChange(ctx, timeout, set))
}

func (s service) connect(ctx scard.Context, r Reader, share ShareMode, protocols Protocols) (scard.Handle, Protocol, error) {
	h, agreed, err := s.be.Connect(ctx, string(r), uint32(share), uint32(protocols))
	return h, Protocol(agreed), fail(err)
}

func (s service) disconnect(h scard.Handle, d Disposition) error {
	return fail(s.be.Disconnect(h, uint32(d)))
}

func (s service) begin(h scard.Handle) error { return fail(s.be.BeginTransaction(h)) }

func (s service) end(h scard.Handle, d Disposition) error {
	return fail(s.be.EndTransaction(h, uint32(d)))
}

func (s service) transmit(h scard.Handle, p Protocol, command []byte) ([]byte, error) {
	return outcome(s.be.Transmit(h, uint32(p), command))
}

func (s service) control(h scard.Handle, code ControlCode, in []byte) ([]byte, error) {
	return outcome(s.be.Control(h, uint32(code), in))
}

func (s service) attribute(h scard.Handle, a Attribute) ([]byte, error) {
	return outcome(s.be.Attribute(h, uint32(a)))
}

func (s service) status(h scard.Handle) (Status, error) {
	st, err := s.be.Status(h)
	if err != nil {
		return Status{}, fail(err)
	}
	return Status{Reader: Reader(st.Reader), Protocol: Protocol(st.Protocol), ATR: ATR(st.ATR)}, nil
}
