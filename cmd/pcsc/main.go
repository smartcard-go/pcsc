// Command pcsc tries the PC/SC service against real hardware.
package main

import (
	"context"
	"os"
	"os/signal"

	"github.com/smartcard-go/pcsc/cmd/pcsc/internal/cli"
)

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	os.Exit(cli.Execute(ctx, os.Args[1:], os.Stdout, os.Stderr))
}
