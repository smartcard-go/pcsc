// Package cli implements the pcsc command-line interface on Cobra with
// explicit dependency injection and no mutable package globals.
package cli

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"iter"
	"os"
	"time"

	"github.com/spf13/cobra"

	"github.com/smartcard-go/pcsc"
	"github.com/smartcard-go/pcsc/cmd/pcsc/internal/exercise"
	"github.com/smartcard-go/pcsc/cmd/pcsc/internal/version"
)

// ExitError carries a process exit status separate from the error message.
type ExitError struct {
	Code int
	Err  error
}

func (e *ExitError) Error() string { return e.Err.Error() }
func (e *ExitError) Unwrap() error { return e.Err }

// App holds the dependencies and parsed global flags for one CLI invocation.
type App struct {
	Out io.Writer
	Err io.Writer

	// Hooks default to package pcsc when nil; tests inject fakes directly.
	Watch     func(context.Context) iter.Seq2[pcsc.Event, error]
	AwaitCard func(context.Context) (pcsc.Reader, error)
	Readers   func(context.Context) ([]pcsc.Reader, error)
	Getenv    func(string) string

	reader      string
	wait        time.Duration
	removalWait time.Duration
}

// Execute runs the pcsc CLI and returns the process exit code.
func Execute(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	app := &App{Out: stdout, Err: stderr}
	cmd := app.NewRootCmd()
	cmd.SetArgs(args)

	err := cmd.ExecuteContext(ctx)
	switch {
	case err == nil:
		return 0
	case errors.Is(err, context.Canceled):
		return 130 // interrupted: not a failure worth a message
	}
	_, _ = fmt.Fprintln(stderr, err)
	if exitErr, ok := errors.AsType[*ExitError](err); ok {
		return exitErr.Code
	}
	return 1
}

// NewRootCmd constructs the root Cobra command and its subcommands.
func (a *App) NewRootCmd() *cobra.Command {
	a.Out = cmp.Or(a.Out, io.Discard)
	a.Err = cmp.Or(a.Err, io.Discard)
	if a.Getenv == nil {
		a.Getenv = os.Getenv
	}
	if a.Watch == nil {
		a.Watch = pcsc.Watch
	}
	if a.Readers == nil {
		a.Readers = pcsc.ReadersContext
	}
	if a.AwaitCard == nil {
		a.AwaitCard = a.waitForCard
	}
	a.reader = a.Getenv("PCSC_READER")

	root := &cobra.Command{
		Use:           "pcsc",
		Short:         "try the PC/SC service against real hardware",
		Version:       version.Read().Long(),
		SilenceUsage:  true,
		SilenceErrors: true,
		Args:          cobra.NoArgs,
		PersistentPreRunE: func(*cobra.Command, []string) error {
			if a.wait < 0 {
				return errors.New("--wait: must not be negative")
			}
			return nil
		},
		RunE: a.runCheck,
	}
	root.SetOut(a.Out)
	root.SetErr(a.Err)
	root.SetVersionTemplate("pcsc version {{.Version}}\n")

	root.PersistentFlags().StringVarP(&a.reader, "reader", "r", a.reader, "use the card in this named reader")
	root.PersistentFlags().DurationVar(&a.wait, "wait", 0, "give up waiting for a card after duration; zero waits until one arrives")
	root.Flags().DurationVar(&a.removalWait, "removal-wait", 0, "wait up to duration at the end for you to remove the card and put it back")

	root.AddCommand(
		a.listCmd(),
		a.sendCmd(),
		a.watchCmd(),
		a.checkCmd(),
	)
	return root
}

func (a *App) waitForCard(ctx context.Context) (pcsc.Reader, error) {
	want := pcsc.Reader(a.reader)
	if a.wait > 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, a.wait)
		defer cancel()
	}

	hint := time.AfterFunc(time.Second, func() { waiting(a.Err, want) })
	defer hint.Stop()

	reader, err := exercise.AwaitCard(ctx, noting(a.Watch(ctx), a.Err), want)
	if errors.Is(err, context.DeadlineExceeded) {
		return "", fmt.Errorf("no card within %s", a.wait)
	}
	return reader, err
}
