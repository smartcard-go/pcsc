package main

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"iter"
	"os"
	"regexp"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/urfave/cli/v3"

	"github.com/smartcard-go/pcsc"
	"github.com/smartcard-go/pcsc/cmd/pcsc/internal/version"
)

var errReachedService = errors.New("a test reached the card service")

// TestMain keeps every test off the real service: a command that gets as far as
// waiting for a card fails the test, where it would otherwise talk to hardware.
func TestMain(m *testing.M) {
	awaitCard = func(context.Context, *cli.Command) (pcsc.Reader, error) {
		return "", errReachedService
	}
	watchEvents = func(context.Context) iter.Seq2[pcsc.Event, error] {
		return func(yield func(pcsc.Event, error) bool) { yield(pcsc.Event{}, errReachedService) }
	}
	os.Exit(m.Run())
}

func execute(t *testing.T, args ...string) (out string, err error) {
	t.Helper()
	var buf bytes.Buffer
	app := newApp()
	app.Writer, app.ErrWriter = &buf, &buf
	err = app.Run(context.Background(), append([]string{"pcsc"}, args...))
	return buf.String(), err
}

func TestParseHex(t *testing.T) {
	got, err := parseHex([]string{"00 A4 04 00", "00ca015f", "  "})
	if err != nil {
		t.Fatal(err)
	}
	want := [][]byte{{0x00, 0xA4, 0x04, 0x00}, {0x00, 0xCA, 0x01, 0x5F}}
	if !slices.EqualFunc(got, want, bytes.Equal) {
		t.Errorf("parseHex = % X, want % X", got, want)
	}
	if got, err := parseHex(nil); err != nil || got != nil {
		t.Errorf("parseHex of nothing = %v, %v", got, err)
	}
	if _, err := parseHex([]string{"0G"}); err == nil {
		t.Error("parseHex accepted a non-hex command")
	}
}

func TestHelpNamesTheCommands(t *testing.T) {
	out, err := execute(t, "--help")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"list", "send", "watch", "check", "--reader", "--wait"} {
		if !strings.Contains(out, want) {
			t.Errorf("help does not mention %q:\n%s", want, out)
		}
	}
	for _, gone := range []string{"bench", "stress", "probe", "hold"} {
		if strings.Contains(out, gone) {
			t.Errorf("help still shows %q:\n%s", gone, out)
		}
	}
}

// watch prints every event with the time it was seen, or only one reader's when
// asked, and passes on a failure of the watch.
func TestWatchPrintsEachEventWithItsTime(t *testing.T) {
	sent := []pcsc.Event{
		{Reader: "A", State: pcsc.CardPresent, ATR: "\x3B\x00"},
		{Reader: "B", State: pcsc.CardUnresponsive},
		{Reader: "A", State: pcsc.CardEmpty},
	}
	defer func(saved func(context.Context) iter.Seq2[pcsc.Event, error]) { watchEvents = saved }(watchEvents)
	watchEvents = func(context.Context) iter.Seq2[pcsc.Event, error] {
		return func(yield func(pcsc.Event, error) bool) {
			for _, ev := range sent {
				if !yield(ev, nil) {
					return
				}
			}
		}
	}
	line := regexp.MustCompile(`^\d\d:\d\d:\d\d\.\d{3}  (.*)$`)
	said := func(out string) []string {
		var events []string
		for l := range strings.Lines(out) {
			m := line.FindStringSubmatch(strings.TrimSuffix(l, "\n"))
			if m == nil {
				t.Fatalf("a line without its time: %q", l)
			}
			events = append(events, m[1])
		}
		return events
	}

	out, err := execute(t, "watch")
	if err != nil {
		t.Fatal(err)
	}
	if got, want := said(out), []string{"A: card present, ATR 3B00", "B: a card is in the reader but does not respond", "A: card removed"}; !slices.Equal(got, want) {
		t.Errorf("watch said %q, want %q", got, want)
	}
	out, err = execute(t, "--reader", "A", "watch")
	if err != nil {
		t.Fatal(err)
	}
	if got := said(out); len(got) != 2 || strings.Contains(out, "B:") {
		t.Errorf("watch --reader A said %q, want only A's two events", got)
	}
}

func TestWatchPassesOnItsFailure(t *testing.T) {
	if _, err := execute(t, "watch"); !errors.Is(err, errReachedService) {
		t.Errorf("watch = %v, want the watch's failure", err)
	}
}

func TestTheReportSaysWhatMadeIt(t *testing.T) {
	got := built()
	for _, want := range []string{"pcsc ", version.Read().String(), runtime.Version(), runtime.GOOS + "/" + runtime.GOARCH} {
		if !strings.Contains(got, want) {
			t.Errorf("built() = %q, want it to name %q", got, want)
		}
	}
}

func TestCheckIsTheDefaultCommand(t *testing.T) {
	for name, args := range map[string][]string{"no arguments": nil, "a root flag first": {"--wait", "1s"}} {
		if _, err := execute(t, args...); !errors.Is(err, errReachedService) {
			t.Errorf("%s: %v, want check to have gone looking for a card", name, err)
		}
	}
}

func TestBadInputIsRefusedBeforeTheServiceIsUsed(t *testing.T) {
	for name, args := range map[string][]string{
		"send without a command":             {"send"},
		"send of non-hex":                    {"send", "zz"},
		"a negative removal wait":            {"check", "--removal-wait", "-1s"},
		"a bad flag for the default command": {"--removal-wait=-1s"},
		"a negative wait":                    {"--wait=-1s", "list"},
		"an unknown command":                 {"nonesuch"},
	} {
		_, err := execute(t, args...)
		switch {
		case err == nil:
			t.Errorf("%s: no error", name)
		case errors.Is(err, errReachedService):
			t.Errorf("%s: got as far as the service before failing", name)
		}
	}
}

type failingWriter struct{}

func (failingWriter) Write([]byte) (int, error) { return 0, errClosed }

var errClosed = errors.New("closed pipe")

func TestAReportKeepsItsFirstWriteFailure(t *testing.T) {
	r := &report{w: failingWriter{}}
	_, _ = r.Write([]byte("a"))
	_, _ = r.Write([]byte("b"))
	if !errors.Is(r.finish(nil), errClosed) {
		t.Error("the write failure was lost")
	}
	boom := errors.New("boom")
	if err := r.finish(boom); !errors.Is(err, boom) || !errors.Is(err, errClosed) {
		t.Errorf("finish = %v, want both the command's error and the write failure", err)
	}
	if err := (&report{w: &bytes.Buffer{}}).finish(nil); err != nil {
		t.Errorf("a report that wrote fine returned %v", err)
	}
}

func TestVersion(t *testing.T) {
	out, err := execute(t, "--version")
	if err != nil || !strings.Contains(out, "pcsc version "+version.Read().String()) {
		t.Errorf("--version = %q, %v", out, err)
	}
}

func TestExplainSaysWhatAFailureToReachACardMeans(t *testing.T) {
	wrapped := func(c pcsc.Code) error {
		return fmt.Errorf("connect to %q: %w", "R", &pcsc.Error{Op: "connect", Code: c})
	}
	for _, tc := range []struct {
		err  error
		want string
	}{
		{wrapped(pcsc.ErrNoSmartcard), "no card"},
		{wrapped(pcsc.ErrRemovedCard), "no card"},
		{wrapped(pcsc.ErrUnresponsiveCard), "does not answer"},
		{wrapped(pcsc.ErrUnpoweredCard), "is not powered"},
		{wrapped(pcsc.ErrUnsupportedCard), "cannot use"},
		{wrapped(pcsc.ErrSharingViolation), "another application"},
		{wrapped(pcsc.ErrNoService), "smart card service not running"}, // not ours to reword
		{errors.New("boom"), "boom"},
	} {
		if got := explain(tc.err); !strings.Contains(got, tc.want) {
			t.Errorf("explain(%v) = %q, want it to say %q", tc.err, got, tc.want)
		}
	}
	if got := explain(wrapped(pcsc.ErrUnresponsiveCard)); !strings.Contains(got, "0x80100066") {
		t.Errorf("explain dropped the code: %q", got)
	}
}

func TestNotingSaysAloudWhyACardCannotBeUsed(t *testing.T) {
	sent := []pcsc.Event{
		{Reader: "A", State: pcsc.CardEmpty},
		{Reader: "B", State: pcsc.CardUnresponsive},
		{Reader: "C", State: pcsc.CardUnavailable},
		{Reader: "D", State: pcsc.CardPresent},
	}
	events := func(yield func(pcsc.Event, error) bool) {
		for _, ev := range sent {
			if !yield(ev, nil) {
				return
			}
		}
	}

	var out bytes.Buffer
	var got []pcsc.Event
	for ev, err := range noting(events, &out) {
		if err != nil {
			t.Fatal(err)
		}
		got = append(got, ev)
	}
	if !slices.Equal(got, sent) {
		t.Errorf("events passed on = %v, want all of %v in order", got, sent)
	}
	said := out.String()
	for _, want := range []string{"B: a card is in the reader but does not respond", "C: the service cannot tell what the reader holds"} {
		if !strings.Contains(said, want) {
			t.Errorf("%q is not said:\n%s", want, said)
		}
	}
	for _, not := range []string{"A:", "D:"} {
		if strings.Contains(said, not) {
			t.Errorf("an event that needs no explaining was said (%s):\n%s", not, said)
		}
	}

	// Stopping early stops what feeds it.
	pulled := 0
	counted := func(yield func(pcsc.Event, error) bool) {
		for range 5 {
			pulled++
			if !yield(pcsc.Event{Reader: "A"}, nil) {
				return
			}
		}
	}
	for _, err := range noting(counted, &out) {
		if err != nil {
			t.Fatal(err)
		}
		break
	}
	if pulled != 1 {
		t.Errorf("%d events pulled after the loop stopped at the first", pulled)
	}
}
