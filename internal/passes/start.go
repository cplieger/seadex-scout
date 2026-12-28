package passes

import "time"

// StartFacts are what the first pass after a start depends on.
type StartFacts struct {
	Now           time.Time
	CompletedFull time.Time
	// NoCatalogue is set when the store holds no catalogue, as after a restore.
	NoCatalogue bool
	// BuildChanged is set when another build judged the copies.
	BuildChanged bool
}

// FirstPass is the first pass after a start: a full check when the store
// holds no catalogue or the last completed full check is older than
// FullCheckInterval, else a re-evaluate when the judgement build
// changed, else a quick check.
func FirstPass(f StartFacts) Kind {
	switch {
	case f.NoCatalogue, f.CompletedFull.IsZero(), f.Now.Sub(f.CompletedFull) > FullCheckInterval:
		return KindFull
	case f.BuildChanged:
		return KindReevaluate
	default:
		return KindQuick
	}
}
