package passes

import (
	"time"

	"github.com/cplieger/go/health/v2"
)

// MinInterval is the shortest quick-check interval; Scheduled raises a shorter
// one to it.
const MinInterval = 15 * time.Minute

// FullCheckInterval is the age of the last completed full check at which the
// next one is due. A constant, not a setting.
const FullCheckInterval = 24 * time.Hour

const (
	// scheduledLeaseCycles is how many quick-check intervals of silence a
	// scheduled cadence tolerates before the deadline passes.
	scheduledLeaseCycles = 3

	// coldReconcileAllowance is the time a cold full check may take: the floor
	// of a scheduled deadline and the slack after a trigger-only daily full
	// check. It is a measured allowance.
	coldReconcileAllowance = 3 * time.Hour
)

// BeatLease is the executor loop's health lease: the daily full check, which
// the timer asks for every MinInterval on either cadence, plus the time a cold
// one may take. No cadence leaves a longer gap between finished passes.
var BeatLease = health.Lease{Interval: FullCheckInterval, Cycles: 1, Timeout: coldReconcileAllowance, Attempts: 1}

// Cadence is how quick checks are scheduled: on an interval (Scheduled) or only
// when triggered by `poll` or the UI (TriggerOnly). The zero value is
// TriggerOnly. Both cadences get the daily full check.
type Cadence struct {
	interval time.Duration
}

// Scheduled is a cadence with a quick check every interval, raised to
// MinInterval when shorter.
func Scheduled(interval time.Duration) Cadence {
	return Cadence{interval: max(interval, MinInterval)}
}

// TriggerOnly is a cadence whose quick checks come only from `poll` or the UI.
func TriggerOnly() Cadence {
	return Cadence{}
}

// Interval reports the quick-check interval, and false for TriggerOnly.
func (c Cadence) Interval() (time.Duration, bool) {
	return c.interval, c.interval > 0
}

// GuaranteedInterval is the longest gap between the passes a cadence whose
// quick-check interval is quick guarantees: that interval, raised to
// MinInterval, or FullCheckInterval when quick checks run less often than
// daily or only on request (quick zero or negative, as for TriggerOnly).
func GuaranteedInterval(quick time.Duration) time.Duration {
	if quick <= 0 {
		return FullCheckInterval
	}
	return min(Scheduled(quick).interval, FullCheckInterval)
}

// deadline is the time by which the next guaranteed pass must have finished:
// the last finished full check plus FullCheckInterval plus
// coldReconcileAllowance, which a triggered quick check does not move because
// nothing guarantees the next one. On a Scheduled cadence it is the earlier of
// that and the last finished pass of any kind plus three intervals, never less
// than coldReconcileAllowance.
func deadline(c Cadence, lastFinished, lastFullFinished time.Time) time.Time {
	full := lastFullFinished.Add(FullCheckInterval + coldReconcileAllowance)
	interval, ok := c.Interval()
	if !ok {
		return full
	}
	quick := lastFinished.Add(health.Lease{
		Interval: interval,
		Cycles:   scheduledLeaseCycles,
		Floor:    coldReconcileAllowance,
	}.Duration())
	if full.Before(quick) {
		return full
	}
	return quick
}

// retryWaits are the waits after a full check that was not whole, by how many before it were
// not either: four short ones for an upstream that is away for a moment, then longer ones,
// since each check fetches all of SeaDex, and then FullCheckInterval as ever.
var retryWaits = []time.Duration{MinInterval, MinInterval, MinInterval, MinInterval, time.Hour, 4 * time.Hour}

// FullCheckDue reports whether a full check is due at now, given when the last
// one ended and how many ended failed or degraded since the last whole or Known one; a zero lastFull
// (none yet) is due.
func FullCheckDue(lastFull, now time.Time, failed int) bool {
	wait := FullCheckInterval
	if failed > 0 && failed <= len(retryWaits) {
		wait = retryWaits[failed-1]
	}
	return lastFull.IsZero() || now.Sub(lastFull) >= wait
}
