package healthstate

import (
	"time"

	"github.com/cplieger/seadex-scout/internal/arrwalk"
	"github.com/cplieger/seadex-scout/internal/degradation"
)

// WriterArrWatch names the arr watch as the writer of a key use.
const WriterArrWatch = "arr-watch"

// ArrWatchFacts are an arr watch's facts: Failing is whether its reads have
// failed for as many ticks in a row as the watch tolerates, FailingSince
// the first failed tick's start and Failure the last failed read's class.
// AnswersSince is the start of the tick that ended the last run that was Failing.
type ArrWatchFacts struct {
	AnswersSince time.Time           `json:"answers_since,omitzero"`
	FailingSince time.Time           `json:"failing_since,omitzero"`
	Failure      *arrwalk.ArrFailure `json:"failure,omitempty"`
	Failing      bool                `json:"failing,omitempty"`
}

// ArrWatch is an arr watch component's rule. It is never Failing: the full
// check's walk is the authority over the arr, and fails on its own.
func ArrWatch(f *ArrWatchFacts) Verdict {
	if f.Failing {
		return Verdict{State: Degraded, Reason: "watch_failed", Condition: degradation.ArrWatchFailing}
	}
	return Verdict{State: OK}
}
