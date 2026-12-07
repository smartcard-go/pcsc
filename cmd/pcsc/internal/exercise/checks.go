package exercise

import (
	"bytes"
	"cmp"
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/smartcard-go/pcsc"
)

// getFeatureRequest is the control code of the escape that asks a reader for
// its feature list (PC/SC part 10): entries of a tag, a length of 4 and a
// control code.
const getFeatureRequest = 3400

func transmit(ctx context.Context) func(*pcsc.Tx) ([]byte, error) {
	return func(tx *pcsc.Tx) ([]byte, error) { return tx.Transmit(ctx, command) }
}

func checkTalk(ctx context.Context, e *Env) (detail string, err error) {
	c, err := e.connect(ctx)
	if err != nil {
		return "", err
	}
	defer closing(&err, c)

	st, err := c.Do(ctx, status)
	switch {
	case err != nil:
		return "", err
	case len(st.ATR) == 0:
		return "", errors.New("the ATR is empty")
	case st.ATR[0] != 0x3B && st.ATR[0] != 0x3F:
		return "", fmt.Errorf("ATR %s does not begin with a TS byte, 3B or 3F", st.ATR)
	case st.Reader != e.Reader:
		return "", fmt.Errorf("status names reader %q, not %q", st.Reader, e.Reader)
	}
	reply, err := c.Do(ctx, transmit(ctx))
	switch {
	case err != nil:
		return "", fmt.Errorf("% X: %w", command, err)
	case len(reply) < 2:
		return "", fmt.Errorf("% X: reply of %d bytes has no status word", command, len(reply))
	}
	return fmt.Sprintf("%s ATR %s; % X -> %d bytes, % X", st.Protocol, st.ATR, command, len(reply), reply[len(reply)-2:]), nil
}

func checkProtocols(ctx context.Context, e *Env) (detail string, err error) {
	c, err := e.connect(ctx)
	if err != nil {
		return "", err
	}
	st, err := c.Do(ctx, status)
	if err := errors.Join(err, c.Close()); err != nil {
		return "", err
	}
	other := pcsc.T0
	switch st.Protocol {
	case pcsc.T0:
		other = pcsc.T1
	case pcsc.T1:
	default:
		return "", skip("the card agreed on %s, which this check does not know", st.Protocol)
	}

	only, err := e.connect(ctx, pcsc.WithProtocols(pcsc.Allow(st.Protocol)))
	if err != nil {
		return "", fmt.Errorf("%s alone: %w", st.Protocol, err)
	}
	got, err := only.Do(ctx, status)
	if err := errors.Join(err, only.Close()); err != nil {
		return "", err
	}
	if got.Protocol != st.Protocol {
		return "", fmt.Errorf("asked for %s alone and got %s", st.Protocol, got.Protocol)
	}

	c2, err := e.connect(ctx, pcsc.WithProtocols(pcsc.Allow(other)))
	switch {
	case err == nil:
		return fmt.Sprintf("%s alone works; the card speaks %s too", st.Protocol, other), c2.Close()
	case errors.Is(err, pcsc.ErrProtoMismatch), errors.Is(err, pcsc.ErrUnresponsiveCard), errors.Is(err, pcsc.ErrUnsupportedCard):
		// Drivers differ in how a card is refused a protocol it lacks: a
		// mismatch, or a card that does not answer a power-up for it.
		return fmt.Sprintf("%s alone works; %s alone is refused: %v", st.Protocol, other, codeName(err)), nil
	}
	return "", fmt.Errorf("%s alone: %w", other, err)
}

func codeName(err error) string {
	if e, ok := errors.AsType[*pcsc.Error](err); ok {
		return e.Code.Error() // the name, and the number to compare across readers
	}
	return err.Error()
}

// checkDispositions ends a transaction with a reset, then an unpower, then closes
// with a reset: the card must be usable, and answer the same, after each.
func checkDispositions(ctx context.Context, e *Env) (detail string, err error) {
	c, err := e.connect(ctx)
	if err != nil {
		return "", err
	}
	defer closing(&err, c)

	before, err := c.Do(ctx, status)
	if err != nil {
		return "", err
	}
	var done []string
	for _, d := range []pcsc.Disposition{pcsc.Reset, pcsc.Unpower} {
		if _, err := c.Do(ctx, noop, pcsc.EndWith(d)); err != nil {
			if d == pcsc.Unpower {
				return strings.Join(done, ", "), skip("the driver refused an unpower: %v", err)
			}
			return "", err
		}
		after, err := c.Do(ctx, status)
		if err != nil {
			return "", fmt.Errorf("the card was not usable after %s: %w", d, err)
		}
		if before.ATR != after.ATR {
			return "", fmt.Errorf("the ATR was %s, after %s %s", before.ATR, d, after.ATR)
		}
		done = append(done, d.String())
	}

	closer, err := e.connect(ctx, pcsc.WithCloseDisposition(pcsc.Reset))
	if err != nil {
		return "", err
	}
	if _, err := closer.Do(ctx, status); err != nil {
		return "", errors.Join(err, closer.Close())
	}
	if err := closer.Close(); err != nil {
		return "", err
	}
	again, err := e.connect(ctx)
	if err != nil {
		return "", fmt.Errorf("the card was not usable after a close with reset: %w", err)
	}
	return "same ATR after " + strings.Join(done, ", ") + " and a close with reset", again.Close()
}

// checkSharing alternates commands over two connections, and asks for an
// exclusive one beside them.
func checkSharing(ctx context.Context, e *Env) (detail string, err error) {
	first, err := e.connect(ctx)
	if err != nil {
		return "", err
	}
	defer closing(&err, first)
	second, err := e.connect(ctx)
	if err != nil {
		return "", err
	}
	defer closing(&err, second)

	for _, c := range []*pcsc.Conn{first, second, first} {
		if _, err := c.Do(ctx, transmit(ctx)); err != nil {
			return "", err
		}
	}

	exclusive, err := e.connect(ctx, pcsc.WithShareMode(pcsc.Exclusive))
	switch {
	case errors.Is(err, pcsc.ErrSharingViolation):
		return "commands alternate on two connections; exclusive is refused: sharing violation", nil
	case err == nil:
		if err := exclusive.Close(); err != nil {
			return "", err
		}
		return "", skip("the platform let an exclusive connection in beside a shared one")
	}
	return "", skip("an exclusive connection was refused as %v", err)
}

func features(ctx context.Context, c *pcsc.Conn) (string, error) {
	out, err := c.Do(ctx, func(tx *pcsc.Tx) ([]byte, error) {
		return tx.Control(ctx, pcsc.CtlCode(getFeatureRequest), nil)
	})
	if err != nil {
		return "", err
	}
	if len(out)%6 != 0 {
		return "", fmt.Errorf("malformed feature list % X", out)
	}
	return fmt.Sprintf("%d reader features", len(out)/6), nil
}

func checkControl(ctx context.Context, e *Env) (detail string, err error) {
	c, err := e.connect(ctx)
	if err != nil {
		return "", err
	}
	defer closing(&err, c)

	detail, err = features(ctx, c)
	if err != nil {
		return "", skip("the driver does not allow it: %v", err)
	}
	return detail, nil
}

// checkDirect connects to the reader itself, with no protocol: escapes are what
// it is for, and a command is refused before it is sent.
func checkDirect(ctx context.Context, e *Env) (detail string, err error) {
	c, err := e.connect(ctx, pcsc.WithShareMode(pcsc.Direct))
	if err != nil {
		return "", skip("the platform refused a direct connection: %v", err)
	}
	defer closing(&err, c)

	if _, err := c.Do(ctx, transmit(ctx)); !errors.Is(err, pcsc.ErrDirect) {
		return "", wantError("ErrDirect for a command", err)
	}
	if _, err := features(ctx, c); err != nil {
		return "", skip("the driver does not allow an escape over a direct connection: %v", err)
	}
	return "a command is refused; an escape is answered", nil
}

// checkAttributes reads what a driver may or may not answer. The ATR it does
// answer must agree with what Status says.
func checkAttributes(ctx context.Context, e *Env) (detail string, err error) {
	c, err := e.connect(ctx)
	if err != nil {
		return "", err
	}
	defer closing(&err, c)

	read := func(a pcsc.Attribute) ([]byte, error) {
		return c.Do(ctx, func(tx *pcsc.Tx) ([]byte, error) { return tx.Attribute(ctx, a) })
	}
	st, err := c.Do(ctx, status)
	if err != nil {
		return "", err
	}
	vendor, vendorErr := read(pcsc.VendorName)
	atr, atrErr := read(pcsc.ATRString)
	if vendorErr != nil && atrErr != nil {
		return "", skip("the driver answers neither the vendor name nor the ATR: %v", vendorErr)
	}

	var parts []string
	if vendorErr == nil {
		parts = append(parts, fmt.Sprintf("vendor %q", bytes.TrimRight(vendor, "\x00")))
	}
	if atrErr == nil {
		if string(atr) != string(st.ATR) {
			return "", fmt.Errorf("the ATR attribute is %s, but Status says %s", pcsc.ATR(atr), st.ATR)
		}
		parts = append(parts, "the ATR attribute agrees with Status")
	}
	return strings.Join(parts, "; "), nil
}

func checkGroups(_ context.Context, e *Env) (detail string, err error) {
	groups, err := pcsc.ReaderGroups()
	if err != nil {
		return "", skip("the service lists no reader groups: %v", err)
	}
	var holding, others []string
	for _, g := range groups {
		readers, err := pcsc.ReadersIn(g)
		if errors.Is(err, pcsc.ErrNoReadersAvailable) {
			continue
		}
		if err != nil {
			return "", fmt.Errorf("readers in %q: %w", g, err)
		}
		if slices.Contains(readers, e.Reader) {
			holding = append(holding, g)
		} else {
			others = append(others, g)
		}
	}
	if len(holding) == 0 {
		return "", skip("none of the groups %q holds %s", groups, e.Reader)
	}
	detail = "in " + strings.Join(holding, ", ")
	if len(others) > 0 {
		detail += "; not in " + strings.Join(others, ", ")
	}
	return detail, nil
}

// checkWatch wants the card that is there reported, and the watch to end at once
// when cancelled, where a wait that cannot be canceled would end it late.
func checkWatch(ctx context.Context, e *Env) (string, error) {
	found, cancelFound := context.WithTimeout(ctx, 3*time.Second)
	defer cancelFound()
	start := time.Now()
	var reported string
	for ev, err := range pcsc.Watch(found) {
		if err != nil {
			return "", err
		}
		if ev.Reader == e.Reader && ev.Present() {
			reported = fmt.Sprintf("card present after %v", round(time.Since(start)))
			break
		}
	}
	if reported == "" {
		return "", fmt.Errorf("no event for a card present in %s within 3s", e.Reader)
	}

	const limit = 250 * time.Millisecond
	wctx, cancel := context.WithCancel(ctx)
	defer cancel()
	type end struct {
		at  time.Time
		err error
	}
	ended := make(chan end, 1)
	go func() {
		var last error
		for _, err := range pcsc.Watch(wctx) {
			last = err
		}
		ended <- end{time.Now(), last}
	}()
	time.Sleep(400 * time.Millisecond) // a wait is under way
	cancelled := time.Now()
	cancel()
	select {
	case end := <-ended:
		if end.err != nil {
			return "", fmt.Errorf("the watch failed: %w", end.err)
		}
		lag := end.at.Sub(cancelled)
		if lag > limit {
			return "", fmt.Errorf("ended %v after the context did, want under %v", lag, limit)
		}
		return fmt.Sprintf("%s; ended %v after cancel", reported, lag.Round(10*time.Microsecond)), nil
	case <-time.After(5 * time.Second):
		return "", errors.New("still running 5s after its context ended")
	}
}

// checkRemoval takes the card away and brings it back while a connection stays
// open, which is how a long-running program meets a token being unplugged: Watch
// must notice, the connection must fail the way a caller can act on, and the
// same connection must work again. A person does the moving, and Watch says
// they have; doing nothing skips the check.
func checkRemoval(ctx context.Context, e *Env) (detail string, err error) {
	c, err := e.connect(ctx)
	if err != nil {
		return "", err
	}
	defer closing(&err, c)

	watching, stop := context.WithCancel(ctx)
	defer stop()
	events := make(chan pcsc.Event, 8)
	watchErr := make(chan error, 1)
	go func() {
		for ev, err := range pcsc.Watch(watching) {
			if err != nil {
				watchErr <- err
				return
			}
			if ev.Reader == e.Reader {
				events <- ev
			}
		}
		close(events)
	}()
	next := func(present bool, wait time.Duration) (bool, error) {
		timeout := time.After(wait)
		for {
			select {
			case ev, ok := <-events:
				if !ok {
					return false, ctx.Err()
				}
				if ev.Present() == present {
					return true, nil
				}
			case err := <-watchErr:
				return false, err
			case <-timeout:
				return false, nil
			case <-ctx.Done():
				return false, ctx.Err()
			}
		}
	}

	if seen, err := next(true, 10*time.Second); err != nil || !seen {
		return "", cmp.Or(err, fmt.Errorf("watch did not report a card present in %s", e.Reader))
	}

	e.sayf("remove the card, or unplug the token: waiting up to %v, and doing nothing skips this", e.RemovalWait)
	switch seen, err := next(false, e.RemovalWait); {
	case err != nil:
		return "", fmt.Errorf("on removal: %w", err)
	case !seen:
		return "", skip("nothing was removed within %v", e.RemovalWait)
	}
	_, err = c.Do(ctx, transmit(ctx))
	if !isGone(err) {
		return "", fmt.Errorf("the open connection after removal: %w", wantError("a failure for a missing card or reader", err))
	}
	removed := codeName(err)

	e.sayf("put it back, or plug the token in: waiting up to %v", e.reinsertWait())
	switch seen, err := next(true, e.reinsertWait()); {
	case err != nil:
		return "", fmt.Errorf("on reinsertion: %w", err)
	case !seen:
		return "", fmt.Errorf("the card was not put back within %v", e.reinsertWait())
	}

	fresh, err := recovered(ctx, c)
	if err != nil {
		return "", fmt.Errorf("the open connection after reinsertion: %w", err)
	}
	if !fresh {
		return "", errors.New("the first transaction after reinsertion was not fresh")
	}
	return fmt.Sprintf("watch saw both; the open connection said %q, then recovered fresh", removed), nil
}

var goneCodes = []pcsc.Code{
	pcsc.ErrRemovedCard, pcsc.ErrResetCard, pcsc.ErrNoSmartcard, pcsc.ErrUnpoweredCard,
	pcsc.ErrUnresponsiveCard, pcsc.ErrReaderUnavailable, pcsc.ErrUnknownReader, pcsc.ErrNotReady,
}

func isGone(err error) bool {
	return slices.ContainsFunc(goneCodes, func(c pcsc.Code) bool { return errors.Is(err, c) })
}

// recovered is whether the open connection's first transaction is fresh once its card
// is back, retrying while the platform is still bringing it up.
func recovered(ctx context.Context, c *pcsc.Conn) (fresh bool, err error) {
	for deadline := time.Now().Add(5 * time.Second); ; time.Sleep(100 * time.Millisecond) {
		fresh, err = c.Do(ctx, func(tx *pcsc.Tx) (bool, error) { return tx.Fresh(), nil })
		if err == nil {
			return fresh, nil
		}
		if time.Now().After(deadline) || ctx.Err() != nil {
			return false, err
		}
	}
}
