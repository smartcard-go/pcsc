package main

import (
	"context"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"iter"
	"strings"
	"time"

	"github.com/urfave/cli/v3"

	"github.com/smartcard-go/pcsc"
	"github.com/smartcard-go/pcsc/cmd/pcsc/internal/exercise"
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

func newReport(cmd *cli.Command) *report { return &report{w: cmd.Root().Writer} }

func listCommand() *cli.Command {
	return &cli.Command{
		Name:   "list",
		Usage:  "list the readers, and the card in each",
		Action: list,
	}
}

func sendCommand() *cli.Command {
	return &cli.Command{
		Name:      "send",
		Usage:     "send commands to the card, in one transaction, and print its replies",
		ArgsUsage: "COMMAND...",
		Description: "Each COMMAND is hex, in which spaces are ignored. The commands go in order, " +
			"in a single transaction, and each reply is printed with the command that drew it.",
		Arguments: []cli.Argument{&cli.StringArgs{Name: "command", Min: 1, Max: -1}},
		Action:    send,
	}
}

func watchCommand() *cli.Command {
	return &cli.Command{
		Name:  "watch",
		Usage: "print cards and readers as they come and go, until interrupted",
		Description: "Each line is an event, with the time it was seen: the readers already " +
			"holding a card first, then every change. --reader limits it to one reader.",
		Action: watch,
	}
}

// noArgs refuses a word the command does not take. It matters most for check,
// which runs when no command is named, so that a mistyped one is not taken for
// an argument to it.
func noArgs(cmd *cli.Command) error {
	if args := cmd.Args(); args.Present() {
		return fmt.Errorf("%s: unexpected argument %q; run with --help for the commands", cmd.Name, args.First())
	}
	return nil
}

func list(ctx context.Context, cmd *cli.Command) (err error) {
	if err := noArgs(cmd); err != nil {
		return err
	}
	out := newReport(cmd)
	defer func() { err = out.finish(err) }()

	readers, err := pcsc.Readers()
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

// watchEvents is pcsc.Watch, a variable so that the tests, which must never
// reach a real service, can replace it.
var watchEvents = pcsc.Watch

func watch(ctx context.Context, cmd *cli.Command) (err error) {
	if err := noArgs(cmd); err != nil {
		return err
	}
	out := newReport(cmd)
	defer func() { err = out.finish(err) }()

	want := pcsc.Reader(cmd.String("reader"))
	for ev, err := range watchEvents(ctx) {
		if err != nil {
			return err
		}
		if want == "" || ev.Reader == want {
			_, _ = fmt.Fprintf(out, "%s  %s\n", time.Now().Format("15:04:05.000"), ev)
		}
	}
	return ctx.Err() // an interrupt ends it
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

func send(ctx context.Context, cmd *cli.Command) (err error) {
	commands, err := parseHex(cmd.StringArgs("command"))
	if err != nil {
		return err
	}
	reader, err := awaitCard(ctx, cmd)
	if err != nil {
		return err
	}
	out := newReport(cmd)
	defer func() { err = out.finish(err) }()
	_, _ = fmt.Fprintf(out, "%s\n", reader)

	conn, err := reader.Connect(ctx)
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, conn.Close()) }()

	_, err = conn.Do(ctx, func(tx *pcsc.Tx) (struct{}, error) {
		for _, command := range commands {
			_, _ = fmt.Fprintf(out, ">> % X\n", command)
			reply, err := tx.Transmit(ctx, command)
			if err != nil {
				return struct{}{}, err
			}
			_, _ = fmt.Fprintf(out, "<< % X\n", reply)
		}
		return struct{}{}, nil
	})
	return err
}

// awaitCard is a variable so that the tests, which must never reach a real
// service, can replace it.
var awaitCard = waitForCard

func waitForCard(ctx context.Context, cmd *cli.Command) (pcsc.Reader, error) {
	want := pcsc.Reader(cmd.String("reader"))
	if d := cmd.Duration("wait"); d > 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, d)
		defer cancel()
	}

	hint := time.AfterFunc(time.Second, func() { waiting(cmd.Root().ErrWriter, want) })
	defer hint.Stop()

	reader, err := exercise.AwaitCard(ctx, noting(pcsc.Watch(ctx), cmd.Root().ErrWriter), want)
	if errors.Is(err, context.DeadlineExceeded) {
		return "", fmt.Errorf("no card within %s", cmd.Duration("wait"))
	}
	return reader, err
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
