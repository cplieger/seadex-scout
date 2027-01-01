// Package degradation is the neutral home of the application-wide degradation
// policy: the cadence-named escalation thresholds, the streak transition rule,
// the vocabulary of lasting conditions, and the fractions the shrink and size
// guards trigger at.
package degradation

import "strings"

// TickEscalationThreshold is the TICK-cadence consecutive-degraded-cycle streak
// at which a persisted streak turns its component Failing. 8 passes
// is about 2h at the default 15m quick-check interval: long enough to ride out a
// transient upstream or arr oddity, short enough that a persistent fault alerts
// instead of degrading forever.
const TickEscalationThreshold = 8

// ReconcileEscalationThreshold is the same policy at the RECONCILE's daily
// cadence, for the streaks that advance only on a full pass.
const ReconcileEscalationThreshold = 2

// Condition names a lasting degraded condition. Its values are codes of GET /api/status and
// of seadex_scout_condition, so renaming one changes what shipped alert rules match.
type Condition string

// AttrCondition is the slog attribute key a Condition is logged under, as Logged.
const AttrCondition = "condition"

// Logged is c in the words of the log of version 2, which rules of its users read.
func (c Condition) Logged() string { return strings.ReplaceAll(string(c), "_", "-") }

// The lasting degraded conditions, one per streak that turns a component Failing.
const (
	SeaDexUnreachable           Condition = "seadex_unreachable"
	SeaDexWindowOversize        Condition = "seadex_window_oversize"
	SeaDexCatalogueFetchFailing Condition = "seadex_catalogue_fetch_failing"
	MappingStale                Condition = "mapping_stale"
	AniListLookupsFailing       Condition = "anilist_lookups_failing"
	LibraryWalkPartial          Condition = "library_walk_partial"
	LibraryWalkEmpty            Condition = "library_walk_empty"
)

// ArrWatchFailing is the arr watch's lasting condition. It only ever turns
// its component Degraded, so it sets no condition series.
const ArrWatchFailing Condition = "arr_watch_failing"

// Advance advances a persisted degradation streak in place on a degraded
// pass and resets it on any other.
func Advance(counter *int, degraded bool) {
	if !degraded {
		*counter = 0
		return
	}
	*counter++
}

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
