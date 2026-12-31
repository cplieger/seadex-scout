// Package shutdown is the app's one vocabulary for deciding whether a
// terminal error IS this context's shutdown, so every terminal boundary
// classifies the same condition as a routine-shutdown WARN rather than the
// level=ERROR fault the cycle-error alert fires on.
//
// It is a leaf on purpose.
package shutdown

import (
	"context"
	"errors"
)

// Is reports whether err is the observable form of THIS context's cancellation,
// so a terminal boundary can classify it as a routine shutdown (WARN) instead of
// a fault (the level=ERROR cycle-error alert).
func Is(ctx context.Context, err error) bool {
	if ctx.Err() == nil || err == nil {
		return false
	}
	return errors.Is(err, ctx.Err()) || errors.Is(err, context.Cause(ctx))
}
