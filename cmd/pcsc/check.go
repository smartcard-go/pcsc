package main

import (
	"context"
	"errors"
	"fmt"
	"runtime"
	"time"

	"github.com/urfave/cli/v3"

	"github.com/smartcard-go/pcsc/cmd/pcsc/internal/exercise"
	"github.com/smartcard-go/pcsc/cmd/pcsc/internal/version"
)

func checkCommand() *cli.Command {
	return &cli.Command{
		Name:  "check",
		Usage: "run the checks against the card, and say which held",
		Description: "The checks cover connecting, commands, protocols, sharing, the reader's own " +
			"features, and Watch. With --removal-wait, a last check waits for you to take " +
			"the card away and put it back. A check the platform may " +
			"refuse is skipped, not failed. The exit status is 1 if any check failed. This is the " +
			"command that runs when none is named.",
		Flags: []cli.Flag{
			&cli.DurationFlag{
				Name:  "removal-wait",
				Usage: "wait up to `DURATION` at the end for you to remove the card and put it back; that check is skipped without it",
				Validator: func(d time.Duration) error {
					if d < 0 {
						return errors.New("must not be negative")
					}
					return nil
				},
			},
		},
		Action: check,
	}
}

// built says what made this report, for when it is pasted into an issue.
func built() string {
	return fmt.Sprintf("pcsc %s, %s %s/%s", version.Read(), runtime.Version(), runtime.GOOS, runtime.GOARCH)
}

func check(ctx context.Context, cmd *cli.Command) (err error) {
	if err := noArgs(cmd); err != nil {
		return err
	}
	out := newReport(cmd)
	defer func() { err = out.finish(err) }()

	reader, err := awaitCard(ctx, cmd)
	if err != nil {
		return err
	}
	env := exercise.Env{
		Reader:      reader,
		RemovalWait: cmd.Duration("removal-wait"),
		Say:         func(message string) { _, _ = fmt.Fprintf(out, "  >> %s\n", message) },
	}

	_, _ = fmt.Fprintln(out, built())
	_, _ = fmt.Fprintf(out, "checking %s\n", env.Reader)
	if env.RemovalWait > 0 {
		_, _ = fmt.Fprintf(out, "the last check waits up to %v for you to remove the card\n", env.RemovalWait)
	}
	_, _ = fmt.Fprintln(out)
	if sum := exercise.Run(ctx, out, env); sum.Failed > 0 {
		return cli.Exit(fmt.Sprintf("%d checks failed", sum.Failed), 1)
	}
	return nil
}
