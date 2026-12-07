// Command pcsc tries the PC/SC service against real hardware.
package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/signal"
	"time"

	"github.com/urfave/cli/v3"

	"github.com/smartcard-go/pcsc/cmd/pcsc/internal/version"
)

func main() { os.Exit(run()) }

func run() int {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()

	err := newApp().Run(ctx, os.Args)
	switch {
	case err == nil:
		return 0
	case errors.Is(err, context.Canceled):
		return 130 // interrupted: not a failure worth a message
	}
	_, _ = fmt.Fprintln(os.Stderr, err)
	if coder, ok := errors.AsType[cli.ExitCoder](err); ok {
		return coder.ExitCode()
	}
	return 1
}

func newApp() *cli.Command {
	return &cli.Command{
		Name:                  "pcsc",
		Usage:                 "try the PC/SC service against real hardware",
		Version:               version.Read().Long(),
		DefaultCommand:        "check",
		EnableShellCompletion: true,
		Suggest:               true,
		ExitErrHandler:        func(context.Context, *cli.Command, error) {},
		Flags: []cli.Flag{
			&cli.StringFlag{
				Name:    "reader",
				Aliases: []string{"r"},
				Usage:   "use the card in this `NAME`d reader",
				Sources: cli.EnvVars("PCSC_READER"),
			},
			&cli.DurationFlag{
				Name:  "wait",
				Usage: "give up waiting for a card after `DURATION`; zero waits until one arrives",
				Validator: func(d time.Duration) error {
					if d < 0 {
						return errors.New("must not be negative")
					}
					return nil
				},
			},
		},
		Commands: []*cli.Command{
			listCommand(), sendCommand(), watchCommand(), checkCommand(),
		},
	}
}
