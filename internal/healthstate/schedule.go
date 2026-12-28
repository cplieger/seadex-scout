package healthstate

import (
	"time"

	"github.com/cplieger/seadex-scout/internal/store"
)

// ObserveSchedule writes what the scout's clocks run against, at a start and
// when the cadence changes: the process's start, the time by which the next
// pass must have finished and the last completed full check. How the last
// pass ended stays as it was.
func (*Tables) ObserveSchedule(tx *store.Tx, started, deadline, completedFull, now time.Time) error {
	id := ComponentID(KindScout, "")
	f, err := factsOf[ScoutFacts](tx.Read(), id)
	if err != nil {
		return err
	}
	f.Started, f.Deadline, f.LastCompletedFull = started, deadline, completedFull
	return observe(tx, id, &f, now)
}
