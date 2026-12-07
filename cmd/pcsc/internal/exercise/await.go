package exercise

import (
	"context"
	"errors"
	"iter"

	"github.com/smartcard-go/pcsc"
)

// ErrNoCard is the events ending with no card present.
var ErrNoCard = errors.New("no card arrived")

// AwaitCard is the first reader with a card present, taken from events, which
// is what pcsc.Watch gives: the readers already holding one are reported
// first, so a card that is there is found at once and one that is not is
// waited for.
func AwaitCard(ctx context.Context, events iter.Seq2[pcsc.Event, error], want pcsc.Reader) (pcsc.Reader, error) {
	for ev, err := range events {
		switch {
		case err != nil:
			return "", err
		case ev.Present() && (want == "" || ev.Reader == want):
			return ev.Reader, nil
		}
	}
	if err := ctx.Err(); err != nil {
		return "", err
	}
	return "", ErrNoCard
}
