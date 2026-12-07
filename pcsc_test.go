package pcsc

import (
	"bytes"
	"context"
	"encoding"
	"errors"
	"fmt"
	"io/fs"
	"slices"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/smartcard-go/pcsc/internal/scard"
	"github.com/smartcard-go/pcsc/internal/scardtest"
)

func useFake(tb testing.TB, caps scard.Caps) *scardtest.Backend {
	tb.Helper()
	return scardtest.Use(tb, caps)
}

var atr = []byte{0x3B, 0x8F, 0x80, 0x01}

func newCard() *scardtest.Card { return &scardtest.Card{ATR: atr} }

func open(tb testing.TB, be *scardtest.Backend, card *scardtest.Card, opts ...Option) *Conn {
	tb.Helper()
	be.AddReader("A", card)
	c, err := Reader("A").Connect(tb.Context(), opts...)
	if err != nil {
		tb.Fatalf("Connect: %v", err)
	}
	tb.Cleanup(func() { _ = c.Close() })
	return c
}

func transmit(command []byte) func(*Tx) ([]byte, error) {
	return func(tx *Tx) ([]byte, error) { return tx.Transmit(context.Background(), command) }
}

func TestReaders(t *testing.T) {
	be := useFake(t, scard.Caps{})
	if _, err := Readers(); !errors.Is(err, ErrNoReadersAvailable) {
		t.Fatalf("Readers with none = %v, want ErrNoReadersAvailable", err)
	}
	be.AddReader("A", nil)
	be.AddReader("B", newCard())
	got, err := Readers()
	if err != nil || !slices.Equal(got, []Reader{"A", "B"}) {
		t.Fatalf("Readers = %q, %v", got, err)
	}
	if ctxs, _ := be.Open(); ctxs != 0 {
		t.Errorf("Readers left %d contexts open", ctxs)
	}
}

func TestUnsupportedPlatform(t *testing.T) {
	old := scard.Load
	scard.Load = func() (scard.Backend, error) { return nil, scard.ErrUnsupported }
	t.Cleanup(func() { scard.Load = old })

	if _, err := Readers(); !errors.Is(err, ErrUnsupportedPlatform) || !errors.Is(err, errors.ErrUnsupported) {
		t.Errorf("Readers = %v", err)
	}
	if _, err := Reader("A").Connect(t.Context()); !errors.Is(err, errors.ErrUnsupported) {
		t.Errorf("Connect = %v", err)
	}
	for _, err := range Watch(t.Context()) {
		if !errors.Is(err, errors.ErrUnsupported) {
			t.Errorf("Watch = %v", err)
		}
	}
}

func TestDoRunsWorkInsideATransaction(t *testing.T) {
	be := useFake(t, scard.Caps{})
	card := newCard()
	card.Respond = func(cmd []byte) ([]byte, error) { return append(bytes.Clone(cmd), 0x90, 0x00), nil }
	c := open(t, be, card)

	got, err := c.Do(t.Context(), transmit([]byte{1, 2}))
	if err != nil || !bytes.Equal(got, []byte{1, 2, 0x90, 0x00}) {
		t.Fatalf("Do = % x, %v", got, err)
	}
	want := []string{"EstablishContext", "Connect", "BeginTransaction", "Transmit", "EndTransaction"}
	if log := be.Log(); !slices.Equal(log, want) {
		t.Errorf("calls = %v, want %v", log, want)
	}
}

func TestDoOfAnythingButBytes(t *testing.T) {
	be := useFake(t, scard.Caps{})
	c := open(t, be, newCard())

	st, err := c.Do(t.Context(), func(tx *Tx) (Status, error) { return tx.Status() })
	if err != nil {
		t.Fatal(err)
	}
	if st.Reader != "A" || st.Protocol != T1 || st.ATR != ATR(atr) {
		t.Errorf("Status = %+v", st)
	}
	if got := st.ATR.String(); got != "3B8F8001" {
		t.Errorf("ATR = %s", got)
	}
}

func TestAFailedDoReturnsTheZeroValue(t *testing.T) {
	be := useFake(t, scard.Caps{})
	c := open(t, be, newCard())
	boom := errors.New("boom")

	got, err := c.Do(t.Context(), func(*Tx) (int, error) { return 7, boom })
	if !errors.Is(err, boom) || got != 0 {
		t.Errorf("Do = %d, %v, want 0 and boom", got, err)
	}
	if be.Calls("BeginTransaction") != 1 {
		t.Error("a failing piece of work was run again")
	}
}

func TestATxIsOverWhenItsWorkIs(t *testing.T) {
	be := useFake(t, scard.Caps{})
	c := open(t, be, newCard())

	tx, err := c.Do(t.Context(), func(tx *Tx) (*Tx, error) { return tx, nil })
	if err != nil {
		t.Fatal(err)
	}
	if _, err := tx.Transmit(t.Context(), []byte{1}); !errors.Is(err, ErrTxEnded) {
		t.Errorf("Transmit after Do = %v, want ErrTxEnded", err)
	}
	if _, err := tx.Control(t.Context(), CtlCode(1), nil); !errors.Is(err, ErrTxEnded) {
		t.Errorf("Control after Do = %v, want ErrTxEnded", err)
	}
	if _, err := tx.Status(); !errors.Is(err, ErrTxEnded) {
		t.Errorf("Status after Do = %v, want ErrTxEnded", err)
	}
	if be.Calls("Transmit") != 0 {
		t.Error("a command reached the card after the transaction ended")
	}
}

func TestEmptyCommandIsInvalid(t *testing.T) {
	be := useFake(t, scard.Caps{})
	c := open(t, be, newCard())
	_, err := c.Do(t.Context(), transmit(nil))
	if !errors.Is(err, fs.ErrInvalid) {
		t.Errorf("Transmit of nothing = %v, want fs.ErrInvalid", err)
	}
}

func TestControl(t *testing.T) {
	be := useFake(t, scard.Caps{})
	c := open(t, be, newCard())
	got, err := c.Do(t.Context(), func(tx *Tx) ([]byte, error) {
		return tx.Control(t.Context(), 0x42, []byte{0xAB})
	})
	if err != nil || string(got) != "42:ab" {
		t.Errorf("Control = %q, %v", got, err)
	}
}

func TestFreshMarksANewConnection(t *testing.T) {
	be := useFake(t, scard.Caps{})
	c := open(t, be, newCard())
	fresh := func() bool {
		t.Helper()
		f, err := c.Do(t.Context(), func(tx *Tx) (bool, error) { return tx.Fresh(), nil })
		if err != nil {
			t.Fatal(err)
		}
		return f
	}

	if !fresh() {
		t.Error("the first transaction is not fresh")
	}
	if fresh() {
		t.Error("the second transaction is fresh")
	}

	be.Reset("A")
	if !fresh() {
		t.Error("the transaction after a reset is not fresh")
	}
	if fresh() {
		t.Error("the transaction after that is fresh")
	}
	if be.Calls("Connect") != 2 {
		t.Errorf("%d connects, want the first and one after the reset", be.Calls("Connect"))
	}
}

func TestACardTakenOutAndPutBack(t *testing.T) {
	be := useFake(t, scard.Caps{})
	card := newCard()
	c := open(t, be, card)

	be.SetCard("A", nil)
	if _, err := c.Do(t.Context(), transmit([]byte{1})); !errors.Is(err, ErrNoSmartcard) || !errors.Is(err, ErrNotBegun) {
		t.Fatalf("Do with no card = %v, want ErrNoSmartcard under ErrNotBegun", err)
	}
	be.SetCard("A", card)
	if _, err := c.Do(t.Context(), transmit([]byte{1})); err != nil {
		t.Errorf("Do after the card came back = %v", err)
	}
}

func TestConnectWithNoCard(t *testing.T) {
	be := useFake(t, scard.Caps{})
	be.AddReader("A", nil)
	_, err := Reader("A").Connect(t.Context())
	if !errors.Is(err, ErrNoSmartcard) {
		t.Fatalf("Connect = %v, want ErrNoSmartcard", err)
	}
	if ctxs, handles := be.Open(); ctxs != 0 || handles != 0 {
		t.Errorf("a failed Connect left %d contexts and %d handles", ctxs, handles)
	}
}

func TestCloseLetsGoOfEverything(t *testing.T) {
	be := useFake(t, scard.Caps{})
	c := open(t, be, newCard(), WithCloseDisposition(Reset))
	if err := c.Close(); err != nil {
		t.Fatal(err)
	}
	if err := c.Close(); err != nil {
		t.Errorf("second Close = %v", err)
	}
	if ctxs, handles := be.Open(); ctxs != 0 || handles != 0 {
		t.Errorf("Close left %d contexts and %d handles", ctxs, handles)
	}
	if _, err := c.Do(t.Context(), transmit([]byte{1})); !errors.Is(err, ErrClosed) {
		t.Errorf("Do after Close = %v, want ErrClosed", err)
	}
}

func TestCloseDuringATransaction(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		be := useFake(t, scard.Caps{})
		c := open(t, be, newCard())

		inside, finish := make(chan struct{}), make(chan struct{})
		done := make(chan error, 1)
		go func() {
			_, err := c.Do(t.Context(), func(*Tx) (struct{}, error) {
				close(inside)
				<-finish
				return struct{}{}, nil
			})
			done <- err
		}()
		<-inside
		if err := c.Close(); err != nil {
			t.Fatal(err)
		}
		if _, handles := be.Open(); handles != 1 {
			t.Fatalf("%d handles while the work still runs, want 1", handles)
		}
		close(finish)
		if err := <-done; err != nil {
			t.Fatal(err)
		}
		synctest.Wait()
		if ctxs, handles := be.Open(); ctxs != 0 || handles != 0 {
			t.Errorf("%d contexts and %d handles left after the work finished", ctxs, handles)
		}
	})
}

func TestAPanickingWorkDoesNotKeepTheCard(t *testing.T) {
	be := useFake(t, scard.Caps{})
	c := open(t, be, newCard())

	func() {
		defer func() {
			if recover() == nil {
				t.Error("the panic was swallowed")
			}
		}()
		_, _ = c.Do(t.Context(), func(*Tx) (struct{}, error) { panic("work") })
	}()
	if _, err := c.Do(t.Context(), transmit([]byte{1})); err != nil {
		t.Errorf("Do after a panic = %v", err)
	}
}

func TestEndWith(t *testing.T) {
	be := useFake(t, scard.Caps{})
	c := open(t, be, newCard())
	work := func(*Tx) (struct{}, error) { return struct{}{}, nil }

	if _, err := c.Do(t.Context(), work); err != nil {
		t.Fatal(err)
	}
	if be.Resets() != 0 {
		t.Error("a transaction left the card as it was and reset it")
	}
	if _, err := c.Do(t.Context(), work, EndWith(Reset)); err != nil {
		t.Fatal(err)
	}
	if be.Resets() != 1 {
		t.Errorf("%d resets after a transaction ended with Reset, want 1", be.Resets())
	}
}

// A command left outstanding past the exchange timeout abandons the connection: it
// refuses work until the command returns, and then is usable again.
func TestATransmitPastTheTimeoutAbandonsTheConnection(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		be := useFake(t, scard.Caps{})
		release := make(chan struct{})
		card := newCard()
		card.Respond = func([]byte) ([]byte, error) { <-release; return []byte{0x90, 0x00}, nil }
		c := open(t, be, card, WithExchangeTimeout(time.Minute))

		start := time.Now()
		_, err := c.Do(t.Context(), transmit([]byte{1}))
		if !errors.Is(err, ErrAbandoned) {
			t.Fatalf("Do = %v, want ErrAbandoned", err)
		}
		if got := time.Since(start); got != time.Minute {
			t.Errorf("gave up after %v, want the timeout", got)
		}
		if _, err := c.Do(t.Context(), transmit([]byte{1})); !errors.Is(err, ErrAbandoned) {
			t.Errorf("Do on an abandoned connection = %v, want ErrAbandoned", err)
		}

		close(release)
		synctest.Wait()
		if _, err := c.Do(t.Context(), transmit([]byte{1})); err != nil {
			t.Errorf("Do after the command returned = %v", err)
		}
	})
}

// A caller giving up says nothing about the card: nothing is abandoned, and
// the card is used again once the command it left returns.
func TestAContextEndingDoesNotAbandonTheConnection(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		be := useFake(t, scard.Caps{})
		release := make(chan struct{})
		card := newCard()
		card.Respond = func([]byte) ([]byte, error) { <-release; return []byte{0x90, 0x00}, nil }
		c := open(t, be, card)

		ctx, cancel := context.WithTimeout(t.Context(), time.Second)
		defer cancel()
		_, err := c.Do(ctx, func(tx *Tx) ([]byte, error) { return tx.Transmit(ctx, []byte{1}) })
		if !errors.Is(err, context.DeadlineExceeded) || errors.Is(err, ErrAbandoned) {
			t.Fatalf("Do = %v, want the context's error and no abandonment", err)
		}

		close(release)
		synctest.Wait()
		if _, err := c.Do(t.Context(), transmit([]byte{1})); err != nil {
			t.Errorf("Do after the command returned = %v", err)
		}
	})
}

// Beginning waits for whoever else has the card; ctx bounds the wait by
// walking away from it, and the transaction it eventually gets is ended at
// once.
func TestWaitingForAnotherApplicationIsBoundedByContext(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		be := useFake(t, scard.Caps{})
		card := newCard()
		holder := open(t, be, card)
		waiter, err := Reader("A").Connect(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = waiter.Close() }()

		inside, finish := make(chan struct{}), make(chan struct{})
		held := make(chan struct{})
		go func() {
			defer close(held)
			_, _ = holder.Do(t.Context(), func(*Tx) (struct{}, error) {
				close(inside)
				<-finish
				return struct{}{}, nil
			})
		}()
		<-inside

		ctx, cancel := context.WithTimeout(t.Context(), time.Second)
		defer cancel()
		_, err = waiter.Do(ctx, transmit([]byte{1}))
		if !errors.Is(err, ErrNotBegun) || !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("Do = %v, want ErrNotBegun and the deadline", err)
		}

		close(finish)
		<-held
		synctest.Wait()
		if _, err := waiter.Do(t.Context(), transmit([]byte{1})); err != nil {
			t.Errorf("Do after the other application let go = %v", err)
		}
	})
}

func TestConcurrentTransactionsRunOneAtATime(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		be := useFake(t, scard.Caps{})
		c := open(t, be, newCard())

		var running, most int
		var wg sync.WaitGroup
		for range 8 {
			wg.Go(func() {
				_, _ = c.Do(t.Context(), func(*Tx) (struct{}, error) {
					running++
					most = max(most, running)
					time.Sleep(time.Millisecond)
					running--
					return struct{}{}, nil
				})
			})
		}
		wg.Wait()
		if most != 1 {
			t.Errorf("%d transactions ran at once", most)
		}
		if got := be.Calls("BeginTransaction"); got != 8 {
			t.Errorf("%d transactions, want 8", got)
		}
	})
}

func TestErrors(t *testing.T) {
	err := fail(&scard.Failure{Op: "transmit", Code: uint32(ErrRemovedCard)})
	pe, ok := errors.AsType[*Error](err)
	if !ok || pe.Op != "transmit" || !errors.Is(pe.Code, ErrRemovedCard) {
		t.Fatalf("fail = %#v", err)
	}
	if !errors.Is(err, ErrRemovedCard) {
		t.Error("an *Error does not match its Code")
	}
	if !errors.Is(err, ErrNoSmartcard) {
		t.Error("a removed card is not a reader with no card")
	}
	if !errors.Is(fail(&scard.Failure{Code: uint32(ErrUnknownReader)}), ErrReaderUnavailable) {
		t.Error("an unknown reader is not an unavailable one")
	}
	if errors.Is(fail(&scard.Failure{Code: uint32(ErrNoSmartcard)}), ErrRemovedCard) {
		t.Error("the pairing runs both ways")
	}
	if fail(nil) != nil {
		t.Error("fail(nil) is not nil")
	}
	other := errors.New("other")
	if !errors.Is(fail(other), other) {
		t.Error("an error that is not the service's was changed")
	}
	if got := Code(0x80100069).Error(); got != "card was removed (0x80100069)" {
		t.Errorf("Code.Error = %q", got)
	}
	if got := Code(0x1).Error(); got != "PC/SC error 0x00000001" {
		t.Errorf("Code.Error of an unknown code = %q", got)
	}
}

func TestProtocols(t *testing.T) {
	if !AnyProtocol.Has(T0) || !AnyProtocol.Has(T1) {
		t.Error("AnyProtocol lacks a protocol")
	}
	if set := Allow(T1); set.Has(T0) || !set.Has(T1) {
		t.Errorf("Allow(T1) = %b", set)
	}
	if T0.String() != "T=0" || T1.String() != "T=1" || Protocol(9).String() != "Protocol(9)" {
		t.Error("Protocol.String")
	}
}

func TestEnumsRoundTripThroughText(t *testing.T) {
	roundTrip(t, ProtocolValues())
	roundTrip(t, ShareModeValues())
	roundTrip(t, DispositionValues())
	roundTrip(t, AttributeValues())
}

func roundTrip[T interface {
	~uint32
	encoding.TextMarshaler
}, P interface {
	*T
	encoding.TextUnmarshaler
}](t *testing.T, values []T) {
	t.Helper()
	if len(values) == 0 {
		t.Fatalf("%T has no values", *new(T))
	}
	for _, v := range values {
		text, err := v.MarshalText()
		if err != nil {
			t.Fatal(err)
		}
		var got T
		if err := P(&got).UnmarshalText(text); err != nil || got != v {
			t.Errorf("%T %d marshalled as %q and came back as %d, %v", v, v, text, got, err)
		}
	}
	var bad T
	if err := P(&bad).UnmarshalText([]byte("no such value")); err == nil {
		t.Errorf("%T accepted a name it does not have", bad)
	}
}

func TestEnumNames(t *testing.T) {
	if got, err := ProtocolString("T=1"); err != nil || got != T1 {
		t.Errorf("ProtocolString(T=1) = %v, %v", got, err)
	}
	if got, err := ShareModeString("exclusive"); err != nil || got != Exclusive {
		t.Errorf("ShareModeString(exclusive) = %v, %v", got, err)
	}
	if got, err := DispositionString("reset"); err != nil || got != Reset {
		t.Errorf("DispositionString(reset) = %v, %v", got, err)
	}
	if ShareMode(9).String() != "ShareMode(9)" || Disposition(9).IsADisposition() {
		t.Error("an unknown value is not reported as one")
	}
}

func TestEveryCodeHasAName(t *testing.T) {
	codes := CodeValues()
	if len(codes) == 0 {
		t.Fatal("no codes")
	}
	for _, c := range codes {
		want := fmt.Sprintf("(0x%08X)", uint32(c))
		if got := c.Error(); !strings.HasSuffix(got, want) || strings.HasPrefix(got, "PC/SC error") {
			t.Errorf("%d: Error() = %q, want its name and %s", uint32(c), got, want)
		}
	}
}

func TestADirectConnectionNeedsNoCard(t *testing.T) {
	be := useFake(t, scard.Caps{})
	be.AddReader("A", nil)

	if _, err := Reader("A").Connect(t.Context()); !errors.Is(err, ErrNoSmartcard) {
		t.Fatalf("a shared connection to an empty reader = %v, want ErrNoSmartcard", err)
	}
	c, err := Reader("A").Connect(t.Context(), WithShareMode(Direct))
	if err != nil {
		t.Fatalf("a direct connection to an empty reader: %v", err)
	}
	defer func() {
		if err := c.Close(); err != nil {
			t.Error(err)
		}
	}()

	st, err := c.Do(t.Context(), func(tx *Tx) (Status, error) { return tx.Status() })
	if err != nil || st.Reader != "A" || st.Protocol != 0 || len(st.ATR) != 0 {
		t.Errorf("Status = %+v, %v, want the reader and nothing else", st, err)
	}
	out, err := c.Do(t.Context(), func(tx *Tx) ([]byte, error) { return tx.Control(t.Context(), CtlCode(3400), nil) })
	if err != nil || len(out) == 0 {
		t.Errorf("Control = % x, %v", out, err)
	}
	if got := be.Calls("BeginTransaction") + be.Calls("EndTransaction"); got != 0 {
		t.Errorf("%d transaction calls on a connection with no protocol", got)
	}
}

func TestACommandOverADirectConnectionIsRefusedBeforeItIsSent(t *testing.T) {
	be := useFake(t, scard.Caps{})
	c := open(t, be, newCard(), WithShareMode(Direct))

	_, err := c.Do(t.Context(), transmit([]byte{0x00, 0xA4, 0x04, 0x00}))
	if !errors.Is(err, ErrDirect) {
		t.Errorf("Transmit = %v, want ErrDirect", err)
	}
	if be.Calls("Transmit") != 0 {
		t.Error("the command reached the service")
	}
}

// A driver may refuse protocols on a direct connection, so none are asked for,
// whatever the options say.
func TestADirectConnectionAsksForNoProtocol(t *testing.T) {
	be := useFake(t, scard.Caps{})
	be.AddReader("A", newCard())
	for name, opts := range map[string][]Option{
		"by default":                  {WithShareMode(Direct)},
		"with protocols asked for":    {WithShareMode(Direct), WithProtocols(Allow(T1))},
		"with the option given after": {WithProtocols(Allow(T0, T1)), WithShareMode(Direct)},
	} {
		c, err := Reader("A").Connect(t.Context(), opts...)
		if err != nil {
			t.Errorf("%s: %v", name, err)
			continue
		}
		if err := c.Close(); err != nil {
			t.Errorf("%s: %v", name, err)
		}
	}
}

// macOS refuses a direct connection that names no protocol, so one is named
// when the platform says so, and the connection still carries none.
func TestADirectConnectionNamesAProtocolWhereThePlatformWantsOne(t *testing.T) {
	be := useFake(t, scard.Caps{})
	be.DirectWantsAProtocol()
	be.AddReader("A", newCard())

	c, err := Reader("A").Connect(t.Context(), WithShareMode(Direct))
	if err != nil {
		t.Fatal(err)
	}
	_, err = c.Do(t.Context(), func(tx *Tx) (struct{}, error) {
		_, err := tx.Transmit(t.Context(), []byte{0})
		return struct{}{}, err
	})
	if !errors.Is(err, ErrDirect) {
		t.Errorf("Transmit = %v, want ErrDirect", err)
	}
	if err := c.Close(); err != nil {
		t.Error(err)
	}
}

func TestAttributes(t *testing.T) {
	be := useFake(t, scard.Caps{})
	c := open(t, be, newCard())

	read := func(a Attribute) ([]byte, error) {
		return c.Do(t.Context(), func(tx *Tx) ([]byte, error) { return tx.Attribute(t.Context(), a) })
	}
	if got, err := read(VendorName); err != nil || string(got) != "Fake Reader Inc.\x00" {
		t.Errorf("VendorName = %q, %v", got, err)
	}
	if got, err := read(ATRString); err != nil || !bytes.Equal(got, atr) {
		t.Errorf("ATRString = % x, %v, want the card's ATR", got, err)
	}
	if _, err := read(ChannelID); !errors.Is(err, ErrUnsupportedFeature) {
		t.Errorf("an attribute the driver lacks = %v, want ErrUnsupportedFeature", err)
	}

	tx, err := c.Do(t.Context(), func(tx *Tx) (*Tx, error) { return tx, nil })
	if err != nil {
		t.Fatal(err)
	}
	if _, err := tx.Attribute(t.Context(), VendorName); !errors.Is(err, ErrTxEnded) {
		t.Errorf("Attribute after the work = %v, want ErrTxEnded", err)
	}
}

func TestAnAttributeOverADirectConnection(t *testing.T) {
	be := useFake(t, scard.Caps{})
	be.AddReader("A", nil)
	c, err := Reader("A").Connect(t.Context(), WithShareMode(Direct))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = c.Close() }()

	got, err := c.Do(t.Context(), func(tx *Tx) ([]byte, error) { return tx.Attribute(t.Context(), DeviceFriendlyName) })
	if err != nil || string(got) != "A\x00" {
		t.Errorf("DeviceFriendlyName = %q, %v", got, err)
	}
}

func TestReadersCanBeListedByGroup(t *testing.T) {
	be := useFake(t, scard.Caps{})
	be.AddReader("A", newCard())
	be.AddReader("B", newCard())
	be.Group("mine", "B")

	groups, err := ReaderGroups()
	if err != nil || !slices.Contains(groups, "mine") || !slices.Contains(groups, scardtest.GroupDefault) {
		t.Fatalf("ReaderGroups = %q, %v", groups, err)
	}
	if got, err := ReadersIn("mine"); err != nil || !slices.Equal(got, []Reader{"B"}) {
		t.Errorf(`ReadersIn("mine") = %q, %v`, got, err)
	}
	if got, err := ReadersIn(""); err != nil || len(got) != 2 {
		t.Errorf(`ReadersIn("") = %q, %v`, got, err)
	}
	if _, err := ReadersIn("empty"); !errors.Is(err, ErrNoReadersAvailable) {
		t.Errorf("a group with no readers = %v, want ErrNoReadersAvailable", err)
	}
	if got, want := be.Open(); got != 0 || want != 0 {
		t.Errorf("%d contexts and %d handles left open", got, want)
	}
}

func TestAnAttributeCanBeSet(t *testing.T) {
	be := useFake(t, scard.Caps{})
	c := open(t, be, newCard())

	_, err := c.Do(t.Context(), func(tx *Tx) (struct{}, error) {
		if err := tx.SetAttribute(t.Context(), SuppressT1IFS, []byte{1}); err != nil {
			return struct{}{}, err
		}
		got, err := tx.Attribute(t.Context(), SuppressT1IFS)
		if err != nil || !bytes.Equal(got, []byte{1}) {
			t.Errorf("Attribute after set = % x, %v", got, err)
		}
		if err := tx.SetAttribute(t.Context(), VendorName, []byte("x")); !errors.Is(err, ErrUnsupportedFeature) {
			t.Errorf("setting a fixed attribute = %v, want ErrUnsupportedFeature", err)
		}
		return struct{}{}, nil
	})
	if err != nil {
		t.Fatal(err)
	}
}
