package cli

import (
	"context"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"iter"
	"runtime"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/smartcard-go/pcsc"
	"github.com/smartcard-go/pcsc/cmd/pcsc/internal/exercise"
	"github.com/smartcard-go/pcsc/cmd/pcsc/internal/version"
)

type report struct {
	w   io.Writer
	err error
}

func (r *report) Write(p []byte) (int, error) {
	n, err := r.w.Write(p)
	if err != nil && r.err == nil {
		r.err = err
	}
	return n, err
}

func (r *report) finish(err error) error { return errors.Join(err, r.err) }

func (a *App) listCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "list",
		Short: "list the readers, and the card in each",
		Args:  cobra.NoArgs,
		RunE:  a.runList,
	}
}

func (a *App) sendCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "send COMMAND...",
		Short: "send commands to the card, in one transaction, and print its replies",
		Long: "Each COMMAND is hex, in which spaces are ignored. The commands go in order, " +
			"in a single transaction, and each reply is printed with the command that drew it.",
		Args: cobra.MinimumNArgs(1),
		RunE: a.runSend,
	}
}

func (a *App) watchCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "watch",
		Short: "print cards and readers as they come and go, until interrupted",
		Long: "Each line is an event, with the time it was seen: the readers already " +
			"holding a card first, then every change. --reader limits it to one reader.",
		Args: cobra.NoArgs,
		RunE: a.runWatch,
	}
}

func (a *App) checkCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "check",
		Short: "run the checks against the card, and say which held",
		Long: "The checks cover connecting, commands, protocols, sharing, the reader's own " +
			"features, and Watch. With --removal-wait, a last check waits for you to take " +
			"the card away and put it back. A check the platform may " +
			"refuse is skipped, not failed. The exit status is 1 if any check failed. This is the " +
			"command that runs when none is named.",
		Args: cobra.NoArgs,
		RunE: a.runCheck,
	}
	cmd.Flags().DurationVar(&a.removalWait, "removal-wait", 0, "wait up to duration at the end for you to remove the card and put it back; that check is skipped without it")
	return cmd
}

func (a *App) runList(cmd *cobra.Command, _ []string) (err error) {
	ctx := cmd.Context()
	out := &report{w: a.Out}
	defer func() { err = out.finish(err) }()

	readers, err := a.Readers(ctx)
	if errors.Is(err, pcsc.ErrNoReadersAvailable) {
		_, _ = fmt.Fprintln(out, "no readers attached")
		return nil
	}
	if err != nil {
		return err
	}
	for _, reader := range readers {
		_, _ = fmt.Fprintf(out, "%s: %s\n", reader, describe(ctx, reader))
	}
	return nil
}

func (a *App) runWatch(cmd *cobra.Command, _ []string) (err error) {
	ctx := cmd.Context()
	out := &report{w: a.Out}
	defer func() { err = out.finish(err) }()

	want := pcsc.Reader(a.reader)
	for ev, err := range a.Watch(ctx) {
		if err != nil {
			return err
		}
		if want == "" || ev.Reader == want {
			_, _ = fmt.Fprintf(out, "%s  %s\n", time.Now().Format("15:04:05.000"), ev)
		}
	}
	return ctx.Err() // an interrupt ends it
}

func (a *App) runSend(cmd *cobra.Command, args []string) (err error) {
	ctx := cmd.Context()
	commands, err := parseHex(args)
	if err != nil {
		return err
	}
	reader, err := a.AwaitCard(ctx)
	if err != nil {
		return err
	}
	out := &report{w: a.Out}
	defer func() { err = out.finish(err) }()
	_, _ = fmt.Fprintf(out, "%s\n", reader)

	conn, err := reader.Connect(ctx)
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, conn.Close()) }()

	return conn.Transact(ctx, func(tx *pcsc.Tx) error {
		for _, command := range commands {
			_, _ = fmt.Fprintf(out, ">> % X\n", command)
			reply, err := tx.Transmit(ctx, command)
			if err != nil {
				return err
			}
			_, _ = fmt.Fprintf(out, "<< % X\n", reply)
		}
		return nil
	})
}

func (a *App) runCheck(cmd *cobra.Command, _ []string) (err error) {
	if a.removalWait < 0 {
		return errors.New("--removal-wait: must not be negative")
	}
	ctx := cmd.Context()
	out := &report{w: a.Out}
	defer func() { err = out.finish(err) }()

	reader, err := a.AwaitCard(ctx)
	if err != nil {
		return err
	}
	env := exercise.Env{
		Reader:      reader,
		RemovalWait: a.removalWait,
		Say:         func(message string) { _, _ = fmt.Fprintf(out, "  >> %s\n", message) },
	}

	_, _ = fmt.Fprintln(out, built())
	_, _ = fmt.Fprintf(out, "checking %s\n", env.Reader)
	if env.RemovalWait > 0 {
		_, _ = fmt.Fprintf(out, "the last check waits up to %v for you to remove the card\n", env.RemovalWait)
	}
	_, _ = fmt.Fprintln(out)
	if sum := exercise.Run(ctx, out, env); sum.Failed > 0 {
		return &ExitError{Code: 1, Err: fmt.Errorf("%d checks failed", sum.Failed)}
	}
	return nil
}

// built says what made this report, for when it is pasted into an issue.
func built() string {
	return fmt.Sprintf("pcsc %s, %s %s/%s", version.Read(), runtime.Version(), runtime.GOOS, runtime.GOARCH)
}

func explain(err error) string {
	var words string
	switch {
	case errors.Is(err, pcsc.ErrNoSmartcard):
		return "no card"
	case errors.Is(err, pcsc.ErrUnresponsiveCard):
		words = "a card is in the reader but does not answer: it may be the wrong way round, have dirty contacts, or be one the reader cannot power"
	case errors.Is(err, pcsc.ErrUnpoweredCard):
		words = "a card is in the reader but is not powered"
	case errors.Is(err, pcsc.ErrUnsupportedCard):
		words = "a card this reader cannot use"
	case errors.Is(err, pcsc.ErrSharingViolation):
		words = "another application holds the card exclusively"
	case errors.Is(err, pcsc.ErrSecurityViolation):
		words = "the service refused access: on Linux polkit allows only a local, active session by default"
	default:
		return err.Error()
	}
	if e, ok := errors.AsType[*pcsc.Error](err); ok {
		return fmt.Sprintf("%s (%s)", words, e.Code)
	}
	return words
}

func describe(ctx context.Context, reader pcsc.Reader) (what string) {
	conn, err := reader.Connect(ctx)
	if err != nil {
		return explain(err)
	}
	defer func() {
		if err := conn.Close(); err != nil {
			what += " (closing it failed: " + err.Error() + ")"
		}
	}()

	st, err := conn.Do(ctx, func(tx *pcsc.Tx) (pcsc.Status, error) { return tx.Status() })
	if err != nil {
		return explain(err)
	}
	return fmt.Sprintf("%s ATR %s", st.Protocol, st.ATR)
}

// noting passes events on, and says aloud the ones that explain a long wait for a
// card: one that is there but does not answer, or a reader the service cannot
// read.
func noting(events iter.Seq2[pcsc.Event, error], w io.Writer) iter.Seq2[pcsc.Event, error] {
	return func(yield func(pcsc.Event, error) bool) {
		for ev, err := range events {
			if err == nil && (ev.State == pcsc.CardUnresponsive || ev.State == pcsc.CardUnavailable) {
				_, _ = fmt.Fprintln(w, ev)
			}
			if !yield(ev, err) {
				return
			}
		}
	}
}

func waiting(w io.Writer, want pcsc.Reader) {
	if want == "" {
		_, _ = fmt.Fprintln(w, "waiting for a card; interrupt to stop")
		return
	}
	_, _ = fmt.Fprintf(w, "waiting for a card in %s; interrupt to stop\n", want)
}

func parseHex(items []string) ([][]byte, error) {
	var commands [][]byte
	for _, item := range items {
		item = strings.Join(strings.Fields(item), "")
		if item == "" {
			continue
		}
		command, err := hex.DecodeString(item)
		if err != nil {
			return nil, fmt.Errorf("%q: %w", item, err)
		}
		commands = append(commands, command)
	}
	return commands, nil
}
