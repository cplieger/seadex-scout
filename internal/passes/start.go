package passes

import "time"

// StartFacts are what the first pass after a start depends on.
type StartFacts struct {
	Now           time.Time
	CompletedFull time.Time
	// Rebuilt is set when the open reset a derived namespace or found a restore Start has not closed.
	Rebuilt bool
	// BuildChanged is set when view_meta names another judgement build.
	BuildChanged bool
}

// FirstPass is the first pass after a start: a full check when a
// derived namespace was rebuilt or the last completed full check is older
// than FullCheckInterval, else a re-evaluate when the judgement build
// changed, else a quick check.
func FirstPass(f StartFacts) Kind {
	switch {
	case f.Rebuilt, f.CompletedFull.IsZero(), f.Now.Sub(f.CompletedFull) > FullCheckInterval:
		return KindFull
	case f.BuildChanged:
		return KindReevaluate
	default:
		return KindQuick
	}
}
