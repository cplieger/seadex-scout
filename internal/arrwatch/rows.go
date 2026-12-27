package arrwatch

import (
	"slices"

	"github.com/cplieger/seadex-scout/internal/arrwalk"
	"github.com/cplieger/seadex-scout/internal/store"
)

// watchRow is one arr's arr.watch row. FailingSince is the start time of
// the first failed tick of the current run, and Failure the class of the
// newest failed tick's first failed read; both are cleared at the next good
// tick.
type watchRow struct {
	Failure      failureRow   `json:"failure,omitzero"`
	ReadAt       store.Millis `json:"read_at,omitempty"`
	FailingSince store.Millis `json:"failing_since,omitempty"`
}

func (*watchRow) Canonicalize() {}

// cursorRow is one arr's grabs.cursors row: the history cursor and the
// first read's backfill summary, whose presence marks that read as done.
type cursorRow struct {
	OverlapIDs  []int        `json:"overlap_ids,omitempty"`
	Backfill    backfillRow  `json:"backfill,omitzero"`
	HistoryDate store.Millis `json:"history_date,omitempty"`
	HistoryID   int          `json:"history_id,omitempty"`
}

// Canonicalize sorts OverlapIDs, a set the read checks membership in.
func (r *cursorRow) Canonicalize() {
	if len(r.OverlapIDs) == 0 {
		r.OverlapIDs = nil
		return
	}
	r.OverlapIDs = slices.Compact(slices.Sorted(slices.Values(r.OverlapIDs)))
}

// backfillRow is the first read's summary. A read that created no baseline
// record keeps only ReadAt and a Count of 0.
type backfillRow struct {
	ReadAt store.Millis `json:"read_at"`
	At     store.Millis `json:"at,omitempty"`
	Oldest store.Millis `json:"oldest,omitempty"`
	Seq    uint64       `json:"seq,omitempty"`
	TopID  uint64       `json:"top_id,omitempty"`
	Count  int          `json:"count"`
}

// failureRow is an arrwalk.ArrFailure's class as the store keeps it: every
// field but its detail, the arr's message, which changes with no change of
// class; the app and version strings, also the arr's words, are kept through
// the arr text rule (failureRowOf). Its own tags keep a field rename in
// arrwalk from changing stored bytes.
type failureRow struct {
	Code       string `json:"code,omitempty"`
	Reason     string `json:"reason,omitempty"`
	App        string `json:"app,omitempty"`
	Version    string `json:"version,omitempty"`
	Current    string `json:"current,omitempty"`
	Cause      string `json:"cause,omitempty"`
	Status     int    `json:"status,omitempty"`
	DeadlineMS int64  `json:"deadline_ms,omitempty"`
	Failed     int    `json:"failed,omitempty"`
	Kept       int    `json:"kept,omitempty"`
	Transient  bool   `json:"transient,omitempty"`
}

// failureRowOf is f's class as the store keeps it, its arr text through
// redact.
func failureRowOf(failure *arrwalk.ArrFailure, redact arrwalk.Redact) failureRow {
	f := failure.Redacted(redact)
	return failureRow{
		Code: string(f.Code), Reason: f.Reason, App: f.App, Version: f.Version, Current: f.Current,
		Cause: f.Cause, Status: f.Status, DeadlineMS: f.DeadlineMS, Failed: f.Failed, Kept: f.Kept, Transient: f.Transient,
	}
}
