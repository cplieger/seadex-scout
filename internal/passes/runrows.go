package passes

import (
	"github.com/cplieger/seadex-scout/internal/arrwalk"
	"github.com/cplieger/seadex-scout/internal/store"
)

// runRow is one pass as runs keeps it. Reasons maps each reason code to its
// place, most severe first, so the set encodes in one form.
type runRow struct {
	Reasons      map[string]int     `json:"reasons,omitempty"`
	Skipped      map[string]skipRow `json:"skipped,omitempty"`
	Partial      map[string]int     `json:"partial,omitempty"`
	FeedTrackers map[string]int     `json:"feed_trackers,omitempty"`
	DurationsMS  map[string]int64   `json:"durations_ms,omitempty"`
	Kind         string             `json:"kind"`
	Trigger      string             `json:"trigger"`
	Phase        string             `json:"phase,omitempty"`
	Result       string             `json:"result,omitempty"`
	Class        string             `json:"class,omitempty"`
	CancelledBy  string             `json:"cancelled_by,omitempty"`
	Counts       countsRow          `json:"counts,omitzero"`
	Queued       store.Millis       `json:"queued"`
	Started      store.Millis       `json:"started,omitempty"`
	Finished     store.Millis       `json:"finished,omitempty"`
	FetchAt      store.Millis       `json:"fetch_at,omitempty"`
	Seq          uint64             `json:"seq,omitempty"`
	Step         int                `json:"step,omitempty"`
	Steps        int                `json:"steps,omitempty"`
	FeedNew      int                `json:"feed_new,omitempty"`
	FeedHeldAB   int                `json:"feed_held_ab,omitempty"`
	Compared     bool               `json:"compared,omitempty"`
	Baseline     bool               `json:"baseline,omitempty"`
}

func (*runRow) Canonicalize() {}

type countsRow struct {
	Judged   int `json:"judged,omitempty"`
	Changed  int `json:"changed,omitempty"`
	States   int `json:"states,omitempty"`
	Findings int `json:"findings,omitempty"`
	Items    int `json:"items,omitempty"`
	Specials int `json:"specials,omitempty"`
	Removed  int `json:"removed,omitempty"`
}

type skipRow struct {
	Reason  string     `json:"reason"`
	Failure failureRow `json:"failure,omitzero"`
}

// failureRow is an arrwalk.ArrFailure as the run row keeps it.
type failureRow struct {
	Code       string `json:"code,omitempty"`
	Reason     string `json:"reason,omitempty"`
	App        string `json:"app,omitempty"`
	Version    string `json:"version,omitempty"`
	Current    string `json:"current,omitempty"`
	Detail     string `json:"detail,omitempty"`
	Cause      string `json:"cause,omitempty"`
	Status     int    `json:"status,omitempty"`
	DeadlineMS int64  `json:"deadline_ms,omitempty"`
	Failed     int    `json:"failed,omitempty"`
	Kept       int    `json:"kept,omitempty"`
	Transient  bool   `json:"transient,omitempty"`
}

// failureRowOf is f as the run row keeps it, its arr text through redact.
func failureRowOf(failure *arrwalk.ArrFailure, redact arrwalk.Redact) failureRow {
	f := failure.Redacted(redact)
	return failureRow{
		Code: string(f.Code), Reason: f.Reason, App: f.App, Version: f.Version, Current: f.Current,
		Detail: f.Detail, Cause: f.Cause, Status: f.Status, DeadlineMS: f.DeadlineMS, Failed: f.Failed, Kept: f.Kept,
		Transient: f.Transient,
	}
}

func (r *failureRow) failure() arrwalk.ArrFailure {
	return arrwalk.ArrFailure{
		Code: arrwalk.FailureCode(r.Code), Reason: r.Reason, App: r.App, Version: r.Version, Current: r.Current,
		Detail: r.Detail, Cause: r.Cause, Status: r.Status, DeadlineMS: r.DeadlineMS, Failed: r.Failed, Kept: r.Kept,
		Transient: r.Transient,
	}
}

// latestRow is one runs_latest row: per kind its last finished run, and for
// the full check also its last completed one.
type latestRow struct {
	Run         uint64       `json:"run,omitempty"`
	At          store.Millis `json:"at,omitempty"`
	Completed   uint64       `json:"completed,omitempty"`
	CompletedAt store.Millis `json:"completed_at,omitempty"`
}

func (*latestRow) Canonicalize() {}
