// Package again sends a read once more when its failure can pass by itself.
package again

import (
	"context"
	"errors"
	"log/slog"
	"time"

	"github.com/cplieger/go/callgate"
	"github.com/cplieger/go/httpclient/v2"
)

// tries is how often Read sends at most.
const tries = 3

// Pause is the wait before the second try, about twice as long before the third. The tests
// shorten it.
var Pause = time.Second

// Read answers what read does, which is one call at a gate each time: a gate allows no
// repeat below it. A gate that refuses a call ends it, and the failure from before that is
// the answer, since it says more. Never give it a write. what names the read in the log.
func Read[T any](ctx context.Context, log *slog.Logger, what string, read func(context.Context) (T, error)) (T, error) {
	var sent error
	v, err := httpclient.Do(ctx, func(ctx context.Context) (T, error) {
		v, err := read(ctx)
		if !refused(err) {
			sent = err
		}
		return v, err
	},
		httpclient.WithLogger(log), httpclient.WithMaxAttempts(tries), httpclient.WithBaseDelay(Pause), httpclient.WithLabel(what),
		httpclient.WithExhaustedLevel(slog.LevelDebug)) // each caller has a line of its own
	if sent != nil && refused(err) {
		return v, sent
	}
	return v, err
}

func refused(err error) bool {
	_, is := errors.AsType[*callgate.RefusedError](err)
	return is
}
