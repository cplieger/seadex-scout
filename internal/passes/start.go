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
	// Whole is set when the store holds what that check read: all of SeaDex and the
	// library of each arr that is on now, at the address it has now.
	Whole bool
	// CutShort is when the older of the last two full checks began, zero unless the end
	// of the process cut both short.
	CutShort time.Time
}

// FirstPass is the first pass after a start: a full check, unless the last completed one
// is younger than MinInterval and the store holds what it read, so that a container that
// restarts in a loop does not fetch all of SeaDex each time. Then it is a quick check, or a
// re-evaluate when another build judged the copies.
func FirstPass(f StartFacts) Kind {
	switch {
	case f.NoCatalogue, f.CompletedFull.IsZero(), f.Now.Sub(f.CompletedFull) >= MinInterval:
		return KindFull
	case f.BuildChanged:
		return KindReevaluate
	case !f.Whole:
		return KindFull
	default:
		return KindQuick
	}
}

// HoldOff is how long the first pass waits after a start: a full check that two ends of the
// process in a row cut short, both begun within MinInterval, begins again no sooner than
// MinInterval after the older one, so that a container that restarts in a loop does not
// fetch all of SeaDex each time.
func HoldOff(f StartFacts) time.Duration {
	if f.CutShort.IsZero() || FirstPass(f) != KindFull {
		return 0
	}
	return max(0, f.CutShort.Add(MinInterval).Sub(f.Now))
}
