# pcsc

[![ci](https://github.com/smartcard-go/pcsc/actions/workflows/ci.yaml/badge.svg)](https://github.com/smartcard-go/pcsc/actions/workflows/ci.yaml)
[![Go Reference](https://pkg.go.dev/badge/github.com/smartcard-go/pcsc.svg)](https://pkg.go.dev/github.com/smartcard-go/pcsc)
[![Release](https://img.shields.io/github/v/release/smartcard-go/pcsc)](https://github.com/smartcard-go/pcsc/releases/latest)

A cgo-free PC/SC binding for Go, for macOS, Linux and Windows.

```go
import "github.com/smartcard-go/pcsc"
```

It moves bytes between a program and a smart card, and knows nothing of what they
mean. The platform's own service is loaded with
[purego](https://github.com/ebitengine/purego). It needs Go 1.27, for generic
methods.

> **Status:** version 0. The API may still change before v1.

## Install the `pcsc` command

The `pcsc` command tries the library against your own reader and card; see
[below](#layout).

```
go install github.com/smartcard-go/pcsc/cmd/pcsc@latest
```

Each [release](https://github.com/smartcard-go/pcsc/releases) also has archives
for macOS, Linux and Windows, and `.deb` and `.rpm` packages. Each carries a
record of the workflow and commit that built it, which you can check:

```
gh attestation verify pcsc_Linux_x86_64.tar.gz --repo smartcard-go/pcsc
```

## Requirements

| | What it needs |
|---|---|
| macOS | Nothing: the PCSC framework ships with it. Its service runs only while a reader is attached, so with none you get `smart card service not running`. |
| Linux | `libpcsclite.so.1` (Debian and Ubuntu: `libpcsclite1`) and a running `pcscd`, with permission to use its socket. |
| Windows | Nothing: `winscard.dll` and the Smart Card service (`SCardSvr`) ship with it. |

amd64 and arm64 are bound. Other platforms build, and every call fails with
`ErrUnsupportedPlatform`.

## Use

### Send a command

```go
readers, err := pcsc.Readers()
if err != nil { … }

conn, err := readers[0].Connect(ctx)
if err != nil { … }
defer conn.Close() // reports what failed where no caller could be told

reply, err := conn.Do(ctx, func(tx *pcsc.Tx) ([]byte, error) {
	return tx.Transmit(ctx, []byte{0x00, 0xA4, 0x04, 0x00, 0x00}) // SELECT
})
```

A `Tx` exists only inside `Conn.Do`, so a command cannot be sent outside a
transaction, and other applications can use the card between calls of `Do`.

### Return what the work found

`Do` is a generic method, and returns whatever the work does:

```go
sw, err := conn.Do(ctx, func(tx *pcsc.Tx) (uint16, error) {
	reply, err := tx.Transmit(ctx, command)
	if err != nil {
		return 0, err
	}
	if len(reply) < 2 {
		return 0, fmt.Errorf("a reply of %d bytes has no status word", len(reply))
	}
	return binary.BigEndian.Uint16(reply[len(reply)-2:]), nil
})
```

### Set the card up again after a reset

A connection follows the reader, not the card. A card reset, removed or
replaced between transactions is connected to again before the next one
begins, and `Tx.Fresh` says so: whatever an earlier transaction left on the
card, such as a selected application, is gone, and the card may be a different
one. Telling cards apart cannot be done reliably, since identical cards share
an ATR, so a program that leaves state on a card sets it up again:

```go
reply, err := conn.Do(ctx, func(tx *pcsc.Tx) ([]byte, error) {
	if tx.Fresh() {
		if _, err := tx.Transmit(ctx, selectApplication); err != nil {
			return nil, err
		}
	}
	return tx.Transmit(ctx, command)
})
```

### Know what is safe to retry

```go
reply, err := conn.Do(ctx, work)
switch {
case errors.Is(err, pcsc.ErrNotBegun):
	// Nothing reached the card, such as when another application held it
	// past ctx: trying again is safe.
case errors.Is(err, pcsc.ErrRemovedCard):
	// The card went while the work ran, and what it had done is unknown.
case errors.Is(err, pcsc.ErrAbandoned):
	// A command outran the exchange timeout. The connection refuses work
	// until the card answers, which removing it forces.
}
```

### Connect with options

```go
conn, err := reader.Connect(ctx,
	pcsc.WithShareMode(pcsc.Exclusive),       // nobody else until Close
	pcsc.WithProtocols(pcsc.Allow(pcsc.T1)),  // T=1, or fail
	pcsc.WithExchangeTimeout(30*time.Second), // two minutes by default
	pcsc.WithLogger(slog.Default()),          // at debug level, without the bytes
)

_, err = conn.Do(ctx, work, pcsc.EndWith(pcsc.Reset)) // reset the card when done
```

### Talk to the reader

A direct connection reaches the reader whether or not it holds a card, for its
escapes:

```go
reader, err := reader.Connect(ctx, pcsc.WithShareMode(pcsc.Direct))
…
features, err := reader.Do(ctx, func(tx *pcsc.Tx) ([]byte, error) {
	return tx.Control(ctx, pcsc.CtlCode(3400), nil) // GET_FEATURE_REQUEST, PC/SC part 10
})
```

and any connection reads the driver's attributes:

```go
vendor, err := conn.Do(ctx, func(tx *pcsc.Tx) ([]byte, error) {
	return tx.Attribute(ctx, pcsc.VendorName) // text ends in a NUL
})
```

### Wait for a card

`Watch` reports the readers already holding a card first, then every change:

```go
for ev, err := range pcsc.Watch(ctx) {
	if err != nil { … }
	if ev.Present() {
		fmt.Println(ev) // Reader 0: card present, ATR 3BFD13…
		break
	}
}
```

### Test without a reader

Package [`pcsctest`](https://pkg.go.dev/github.com/smartcard-go/pcsc/pcsctest)
puts a PC/SC service in memory in place of the platform's for the rest of a
test: readers and cards that come and go, commands answered by a function, and
calls made to fail.

```go
func TestSelect(t *testing.T) {
	svc := pcsctest.Use(t)
	svc.AddReader("Reader 0", &pcsctest.Card{
		ATR:     "\x3B\x8F\x80\x01",
		Respond: func(command []byte) ([]byte, error) { return []byte{0x90, 0x00}, nil },
	})

	conn, err := pcsc.Reader("Reader 0").Connect(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()

	svc.FailNext(pcsctest.Transmit, pcsc.ErrCommError) // the next command fails
	_, err = conn.Do(t.Context(), func(tx *pcsc.Tx) ([]byte, error) {
		return tx.Transmit(t.Context(), []byte{0x00, 0xA4, 0x04, 0x00, 0x00})
	})
	if !errors.Is(err, pcsc.ErrCommError) {
		t.Errorf("Do = %v, want the communication error", err)
	}
}
```

It replaces the service for the whole test binary, so a test that uses it
cannot run in parallel.

## What to rely on

- **Transactions.** A `Conn` holds none between calls of `Do`, so other
  applications can use the card. `Do` waits for another application's
  transaction, bounded by `ctx`; every failure before the work runs wraps
  `ErrNotBegun`, so retrying is safe. A failure inside the work is never retried.
- **Resets and removal.** A connection follows the reader: after a reset,
  removal or replacement it connects again, and `Tx.Fresh` says so.
- **Cancellation.** A command cannot be interrupted. A context ending stops the
  wait and the card is used again once the command returns. An exchange timeout
  (`WithExchangeTimeout`, two minutes by default) abandons the
  connection (`ErrAbandoned`) until the exchange returns, which removing the card
  forces.
- **Errors.** A failed call is a `*pcsc.Error` that unwraps to a `Code`, for
  `errors.Is(err, pcsc.ErrRemovedCard)`. A removed card also matches
  `ErrNoSmartcard`, and an unknown reader `ErrReaderUnavailable`.
- **Forgetting `Close`.** A `Conn` collected without one is released, with a
  warning if a logger was given.
- **Secrets.** Response buffers are wiped before reuse, and logging never
  includes command or response bytes unless `WithPayloadLogging` asks for them.
- **Watching.** `Watch` waits on the service's own events; macOS has no
  reader-attach event, so there it lists readers again every 250 ms. It survives
  the service stopping, and a cancelled context ends it at once.
- **Logging.** `WithLogger(slog.Logger)` logs connections, transactions and every
  command, with its length and how long it took, at debug level.

## Troubleshooting

| You see | Usually |
|---|---|
| `smart card service not running` | macOS: no reader is attached. Linux: `pcscd` is not running, or its socket is not yours. Windows: `SCardSvr` is stopped. Also: a sandbox that cannot reach the service. |
| `no readers available` | None attached; on Linux, `pcscd` may lack the reader's driver. |
| `sharing violation` | Another application holds the card exclusively, such as a smart-card or GPG agent. |
| `no smart card in reader` | The reader is empty, or `Connect` raced a removal. |
| `protocol mismatch` | `WithProtocols` asked for one the card does not speak. |
| `ErrAbandoned` | An exchange timed out and the card has not answered; remove it, or wait. |

## Layout

```
*.go                          package pcsc, the whole public API
pcsctest                      a PC/SC service in memory, for testing code that uses pcsc
internal/scard                the platform bindings, generic over handle and DWORD width
internal/watch                reader-state tracking behind Watch
internal/scardtest            the service in memory, with the platform quirks this repository's tests need
cmd/pcsc                      a tool to try it against real hardware
cmd/pcsc/internal/...         code only that tool uses: the checks, its version
tools                         the code-generation and license tools, with a go.mod of their own
```

The API is one package at the root, imported as `github.com/smartcard-go/pcsc`:
no `pkg/` directory, and no sub-packages to assemble it from. What it needs but
does not offer lives under `internal/`. Code that belongs to one binary lives
under that binary's own `internal/`, so the library's packages hold nothing a
command alone needs. The binaries share the library's module, so that one tag
releases both and `go install` works, which Go refuses for a module that
reaches the library through a `replace`.

This repository is the PC/SC transport and nothing more. Code that knows what
the bytes mean, such as ISO 7816 commands or a card's applets, belongs in a
repository of its own in [smartcard-go](https://github.com/smartcard-go), built
on `pcsc` and tested with `pcsctest`, so that each releases on its own and a
program that needs only PC/SC takes on no card code.

The `pcsc` command runs `check` when no other is named:

```
go run ./cmd/pcsc                    # the checks (same as: check)
go run ./cmd/pcsc --removal-wait 20s # and the one where you pull the card
go run ./cmd/pcsc list               # readers, and the card in each
go run ./cmd/pcsc watch              # cards and readers as they come and go
go run ./cmd/pcsc send 00A4040000    # commands in hex, and the replies
```

`check` verifies what a fake cannot: that a transaction held by another process
keeps this one out, and that the protocol, reset and unpower values mean to the
driver what they mean here. With `--removal-wait 20s`, a last check waits on
`Watch` for you to remove the card (or unplug the token) and put it back, to see
an open connection and `Watch` survive it; without it, that check is skipped.

## Development

Enums (`Protocol`, `ShareMode`, `Disposition`, `Code`) are generated with
[enumer](https://github.com/dmarkham/enumer). It and the license tool are
`tool` dependencies of `tools/go.mod`, not of the library's `go.mod`, so that a
module using `pcsc` does not inherit them; run one with
`go tool -modfile=tools/go.mod <tool>`.

```
make generate   # go tool enumer
make vet        # go vet, for each platform bound
make test       # go test -race
make lint       # golangci-lint
make tidy       # go mod tidy, for the library and for the tools
make release    # tag the next version on main and push it; BUMP=minor to choose
```

A release is a tag: [svu](https://github.com/caarlos0/svu) picks the next
version, at least a patch above the last, and pushing the tag runs CI and then
GoReleaser, which publishes the archives and packages to the GitHub release.
