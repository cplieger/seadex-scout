package healthstate

import (
	"time"

	"github.com/cplieger/seadex-scout/internal/arrwalk"
	"github.com/cplieger/seadex-scout/internal/degradation"
)

// ArrWatchFacts are an arr watch's facts: Failing is whether its reads have
// failed for as many ticks in a row as the watch tolerates, FailingSince
// the first failed tick's start and Failure the last failed read's class.
// Away is that the arr did not answer the first call of that tick either, and AnswersSince the start
// of the first tick that it answered after one that it did not, zero for never.
type ArrWatchFacts struct {
	AnswersSince time.Time           `json:"answers_since,omitzero"`
	FailingSince time.Time           `json:"failing_since,omitzero"`
	Failure      *arrwalk.ArrFailure `json:"failure,omitempty"`
	Failing      bool                `json:"failing,omitempty"`
	Away         bool                `json:"away,omitempty"`
}

// ArrWatch is an arr watch component's rule. It is never Failing: the full
// check's walk is the authority over the arr, and fails on its own.
func ArrWatch(f *ArrWatchFacts) Verdict {
	if f.Failing {
		return Verdict{State: Degraded, Reason: "watch_failed", Condition: degradation.ArrWatchFailing}
	}
	return Verdict{State: OK}
}
