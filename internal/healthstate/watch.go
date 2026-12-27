package healthstate

import (
	"time"

	"github.com/cplieger/seadex-scout/internal/arrwalk"
	"github.com/cplieger/seadex-scout/internal/degradation"
	"github.com/cplieger/seadex-scout/internal/store"
)

// WriterArrWatch names the arr watch as the writer of a key use.
const WriterArrWatch = "arr-watch"

// ArrWatchFacts are an arr watch's facts: Failing is whether its reads have
// failed for as many ticks in a row as the watch tolerates.
type ArrWatchFacts struct {
	Failing bool
}

// ArrWatch is an arr watch component's rule. It is never Failing: the full
// check's walk is the authority over the arr, and fails on its own.
func ArrWatch(f ArrWatchFacts) Verdict {
	if f.Failing {
		return Verdict{State: Degraded, Reason: "watch_failed", Condition: degradation.ArrWatchFailing}
	}
	return Verdict{State: OK}
}

// ObserveArrWatch writes arr's watch component from f at now; failure is the
// failed read's class, nil after a good tick. A Degraded verdict's now is
// the first failed tick's start, which becomes the condition's since.
func (t *Tables) ObserveArrWatch(tx *store.Tx, arr string, f ArrWatchFacts, failure *arrwalk.ArrFailure, now time.Time) (Verdict, error) {
	v := ArrWatch(f)
	return v, t.observe(tx, ComponentID(KindArrWatch, arr), arr, v, failure, &observationRow{}, now)
}
