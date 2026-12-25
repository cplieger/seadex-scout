// Package degradation holds the rules by which a list that came back too small,
// or a file that grows too large, is not taken at its word.
package degradation

// ShrunkWalkAcceptThreshold is how often in a row a library may list less than
// half of what it had before the smaller list is believed.
const ShrunkWalkAcceptThreshold = 6

// shrinkGuardFactor is the shrink guards' trigger fraction: a refresh retaining
// fewer than 1/shrinkGuardFactor of the prior entries - below half at 2 - is
// read as a suspicious truncation rather than a real change, so the prior data
// is kept.
const shrinkGuardFactor = 2

// Shrunk reports whether a refreshed population of count entries is a suspicious
// truncation of a prior population of prevCount. The candidate is multiplied
// rather than prevCount divided, so an odd prevCount never rounds in the guard's
// favour.
func Shrunk(count, prevCount int) bool {
	return count*shrinkGuardFactor < prevCount
}

// sizeWarnNumerator / sizeWarnDenominator are the pre-cliff warning fraction
// (80%) a persisted-file byte cap warns at: crossing such a cap refuses every
// subsequent write with no self-heal (the offending input never shrinks on its
// own), so the writer warns while there is still headroom to act.
const (
	sizeWarnNumerator   = 8
	sizeWarnDenominator = 10
)

// ApproachingLimit reports whether a payload of size bytes has reached the
// pre-cliff warning fraction of limit.
//
// The comparison is INCLUSIVE: the fraction is where the warning STARTS, so a
// payload landing exactly on it warns. The limit is divided before it is
// multiplied, so the threshold truncates DOWN - 13421768 for a 16 MiB limit,
// not the 13421772 the other operation order gives.
func ApproachingLimit(size, limit int64) bool {
	return size >= limit/sizeWarnDenominator*sizeWarnNumerator
}
