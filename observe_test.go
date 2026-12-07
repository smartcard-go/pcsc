package pcsc

import (
	"bytes"
	"log/slog"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/smartcard-go/pcsc/internal/scard"
)

// syncBuffer is read by the test while a collected Conn's cleanup writes to it.
type syncBuffer struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (s *syncBuffer) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.Write(p)
}

func (s *syncBuffer) String() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.String()
}

func debugLogger(buf *syncBuffer) *slog.Logger {
	return slog.New(slog.NewTextHandler(buf, &slog.HandlerOptions{Level: slog.LevelDebug}))
}

var secret = []byte{0xDE, 0xAD, 0xBE, 0xEF}

func TestLoggingNeverIncludesPayloadsByDefault(t *testing.T) {
	be := useFake(t, scard.Caps{})
	var buf syncBuffer
	c := open(t, be, newCard(), WithLogger(debugLogger(&buf)))

	if _, err := c.Do(t.Context(), transmit(secret)); err != nil {
		t.Fatal(err)
	}
	out := buf.String()
	for _, want := range []string{"connected", "op=transmit", "command_len=4", "response_len=2", "took="} {
		if !strings.Contains(out, want) {
			t.Errorf("no %q in the log:\n%s", want, out)
		}
	}
	for _, leak := range []string{"deadbeef", "9000"} {
		if strings.Contains(strings.ToLower(out), leak) {
			t.Errorf("the log holds the payload %q:\n%s", leak, out)
		}
	}
}

func TestPayloadLoggingAddsTheBytes(t *testing.T) {
	be := useFake(t, scard.Caps{})
	var buf syncBuffer
	c := open(t, be, newCard(), WithLogger(debugLogger(&buf)), WithPayloadLogging())

	if _, err := c.Do(t.Context(), transmit(secret)); err != nil {
		t.Fatal(err)
	}
	if out := buf.String(); !strings.Contains(out, "command=deadbeef") || !strings.Contains(out, "response=9000") {
		t.Errorf("the log lacks the bytes:\n%s", out)
	}
}

func TestLoggingAFailureAndAReconnection(t *testing.T) {
	be := useFake(t, scard.Caps{})
	var buf syncBuffer
	c := open(t, be, newCard(), WithLogger(debugLogger(&buf)))

	be.FailNext("Transmit", codeOther)
	_, _ = c.Do(t.Context(), transmit(secret))
	if out := buf.String(); !strings.Contains(out, "error=") || !strings.Contains(out, "0x80100011") {
		t.Errorf("a failed exchange is not in the log:\n%s", out)
	}

	buf = syncBuffer{}
	be.Reset("A")
	if _, err := c.Do(t.Context(), transmit(secret)); err != nil {
		t.Fatal(err)
	}
	if out := buf.String(); !strings.Contains(out, "connecting again") {
		t.Errorf("a reconnection is not in the log:\n%s", out)
	}
}

func TestWithNoLoggerNothingIsLogged(t *testing.T) {
	be := useFake(t, scard.Caps{})
	for _, opts := range [][]Option{nil, {WithLogger(nil)}} {
		c := open(t, be, newCard(), opts...)
		if _, err := c.Do(t.Context(), transmit(secret)); err != nil {
			t.Fatal(err)
		}
	}
}

// settled waits for the collector to have run a cleanup, which it does on its own
// schedule.
func collected(be interface{ Open() (int, int) }) bool {
	for range 200 {
		runtime.GC()
		if contexts, handles := be.Open(); contexts == 0 && handles == 0 {
			return true
		}
		time.Sleep(10 * time.Millisecond)
	}
	return false
}

func TestACardForgottenWithoutCloseIsReleased(t *testing.T) {
	be := useFake(t, scard.Caps{})
	be.AddReader("A", newCard())
	var buf syncBuffer

	func() {
		c, err := Reader("A").Connect(t.Context(), WithLogger(debugLogger(&buf)))
		if err != nil {
			t.Fatal(err)
		}
		if _, err := c.Do(t.Context(), transmit(secret)); err != nil {
			t.Fatal(err)
		}
	}() // c is dropped here, without Close

	if !collected(be) {
		contexts, handles := be.Open()
		t.Fatalf("a forgotten Conn was never released: %d contexts and %d handles open", contexts, handles)
	}
	if out := buf.String(); !strings.Contains(out, "collected without Close") || !strings.Contains(out, "level=WARN") {
		t.Errorf("the leak was not warned of:\n%s", out)
	}
}

func TestACardThatWasClosedIsNotReleasedAgain(t *testing.T) {
	be := useFake(t, scard.Caps{})
	be.AddReader("A", newCard())
	var buf syncBuffer

	func() {
		c, err := Reader("A").Connect(t.Context(), WithLogger(debugLogger(&buf)))
		if err != nil {
			t.Fatal(err)
		}
		if err := c.Close(); err != nil {
			t.Fatal(err)
		}
	}()
	for range 10 {
		runtime.GC()
		time.Sleep(5 * time.Millisecond)
	}
	if got := be.Calls("Disconnect"); got != 1 {
		t.Errorf("%d disconnects, want the one Close made", got)
	}
	if strings.Contains(buf.String(), "collected without Close") {
		t.Errorf("a closed Conn was reported as leaked:\n%s", buf.String())
	}
}
