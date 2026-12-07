// Package exercise runs the public API against a real card and says what held.
// It uses nothing but package pcsc, so what it finds is what a caller would.
package exercise

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"time"

	"github.com/smartcard-go/pcsc"
)

// command is a SELECT with an empty name, which any ISO 7816 card answers with
// some status word.
var command = []byte{0x00, 0xA4, 0x04, 0x00, 0x00}

const (
	defaultTimeout      = 30 * time.Second
	defaultReinsertWait = time.Minute
)

// Env is what the checks run against.
type Env struct {
	Reader pcsc.Reader

	// Say tells a person what to do to the hardware; nil says nothing. The check
	// that waits for them waits up to RemovalWait, and is skipped if it is zero.
	Say          func(message string)
	RemovalWait  time.Duration
	ReinsertWait time.Duration // how long to wait for it to be put back; a minute if zero
	Timeout      time.Duration // for one check; 30 seconds if zero
}

func (e *Env) reinsertWait() time.Duration { return cmp.Or(e.ReinsertWait, defaultReinsertWait) }

func (e *Env) sayf(format string, args ...any) {
	if e.Say != nil {
		e.Say(fmt.Sprintf(format, args...))
	}
}

func (e *Env) connect(ctx context.Context, opts ...pcsc.Option) (*pcsc.Conn, error) {
	return e.Reader.Connect(ctx, opts...)
}

// Check is one thing to verify.
type Check struct {
	Name  string
	Waits bool // waits for a person to move the hardware
	Run   func(ctx context.Context, e *Env) (detail string, err error)
}

// Checks lists every check, in the order they run.
func Checks() []Check {
	return []Check{
		{Name: "talk to the card", Run: checkTalk},
		{Name: "protocols", Run: checkProtocols},
		{Name: "reset, unpower and close", Run: checkDispositions},
		{Name: "a second connection", Run: checkSharing},
		{Name: "escape: reader features", Run: checkControl},
		{Name: "a direct connection", Run: checkDirect},
		{Name: "attributes", Run: checkAttributes},
		{Name: "reader groups", Run: checkGroups},
		{Name: "watch", Run: checkWatch},
		{Name: "card removal and reinsertion", Waits: true, Run: checkRemoval},
	}
}

// skipped is a check that could not say either way, because the platform is
// entitled to refuse what it asked.
type skipped struct{ why string }

func (s *skipped) Error() string { return s.why }

func skip(format string, args ...any) error { return &skipped{fmt.Sprintf(format, args...)} }

// Summary counts how the checks went.
type Summary struct{ Passed, Failed, Skipped int }

// report writes to w, which remembers a failure to write for the caller to
// report: a check is not stopped by it.
type report struct {
	w   io.Writer
	sum Summary
}

func (r *report) printf(format string, args ...any) { _, _ = fmt.Fprintf(r.w, format, args...) }

func (r *report) line(status, name string, elapsed time.Duration, detail string) {
	r.printf("%-5s %-34s %8s  %s\n", status, name, round(elapsed), detail)
}

// Run runs every check and reports to w.
func Run(ctx context.Context, w io.Writer, e Env) Summary {
	return RunChecks(ctx, w, e, Checks())
}

// RunChecks is Run for the checks given.
func RunChecks(ctx context.Context, w io.Writer, e Env, checks []Check) Summary {
	r := &report{w: w}
	for _, c := range checks {
		r.run(ctx, c, &e)
	}
	r.printf("\n%d passed, %d failed, %d skipped\n", r.sum.Passed, r.sum.Failed, r.sum.Skipped)
	return r.sum
}

func (r *report) run(ctx context.Context, c Check, e *Env) {
	if c.Waits && e.RemovalWait <= 0 {
		r.sum.Skipped++
		r.line("SKIP", c.Name, 0, "run with --removal-wait 20s to try it")
		return
	}

	budget := cmp.Or(e.Timeout, defaultTimeout)
	if c.Waits {
		budget += e.RemovalWait + e.reinsertWait()
	}
	ctx, cancel := context.WithTimeoutCause(ctx, budget, fmt.Errorf("the check took longer than %s", budget))
	defer cancel()

	start := time.Now()
	detail, err := c.Run(ctx, e)
	elapsed := time.Since(start)

	switch s, isSkip := errors.AsType[*skipped](err); {
	case err == nil:
		r.sum.Passed++
		r.line("PASS", c.Name, elapsed, detail)
	case isSkip:
		r.sum.Skipped++
		r.line("SKIP", c.Name, elapsed, s.why)
	default:
		r.sum.Failed++
		if cause := context.Cause(ctx); cause != nil && errors.Is(err, context.DeadlineExceeded) {
			err = cause
		}
		r.line("FAIL", c.Name, elapsed, err.Error())
	}
}

func round(d time.Duration) time.Duration {
	switch {
	case d < time.Millisecond:
		return d.Round(time.Microsecond)
	case d < time.Second:
		return d.Round(100 * time.Microsecond)
	}
	return d.Round(10 * time.Millisecond)
}

func noop(_ *pcsc.Tx) (struct{}, error) { return struct{}{}, nil }

func status(tx *pcsc.Tx) (pcsc.Status, error) { return tx.Status() }

func closing(err *error, c *pcsc.Conn) { *err = errors.Join(*err, c.Close()) }

func wantError(want string, got error) error {
	return fmt.Errorf("want %s, got: %w", want, cmp.Or(got, errors.New("no error")))
}
