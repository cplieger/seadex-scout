package arrwatch

import (
	"slices"
	"time"

	"github.com/cplieger/seadex-scout/internal/store"
)

// Overlap is how far before the newest applied date each history read asks
// again: a record that commits after a later id (PostgreSQL takes the id
// before the commit) is still read while it is within it.
const Overlap = 10 * time.Minute

// FirstReadSpan is how much history the first read asks for.
const FirstReadSpan = 90 * 24 * time.Hour

func timeOf(m store.Millis) time.Time {
	if m == 0 {
		return time.Time{}
	}
	return m.Time()
}

// since is the date the read of a tick that started at start asks from:
// Overlap before the newest applied date, else FirstReadSpan before the
// first read's start while no read has returned a record.
func (r *cursorRow) since(start time.Time) time.Time {
	switch {
	case r.HistoryDate != 0:
		return timeOf(r.HistoryDate).Add(-Overlap)
	case r.Backfill.ReadAt != 0:
		return timeOf(r.Backfill.ReadAt).Add(-FirstReadSpan)
	}
	return start.Add(-FirstReadSpan)
}

// admit returns the records of read to apply, in ascending id, and moves
// the cursor past them. A record dated more than Overlap after the cursor's
// date with an id at or below its id means the arr's history was
// renumbered (renumbered true): every record dated after the cursor's date
// is then new, and the cursor is set from them alone.
func (r *cursorRow) admit(read []HistoryRecord) (apply []HistoryRecord, renumbered bool) {
	date := timeOf(r.HistoryDate)
	renumbered = r.renumberedBy(read)
	seen := map[int]bool{}
	if !renumbered {
		for _, id := range r.OverlapIDs {
			seen[id] = true
		}
	}
	var kept []HistoryRecord // applied by this read or an earlier one
	for i := range read {
		h := &read[i]
		if renumbered && !h.Date.After(date) {
			continue
		}
		if !seen[h.ID] {
			apply = append(apply, *h)
		}
		kept = append(kept, *h)
	}
	slices.SortStableFunc(apply, func(a, b HistoryRecord) int { return a.ID - b.ID })
	if renumbered {
		r.HistoryID = 0
	}
	for i := range apply {
		r.HistoryID = max(r.HistoryID, apply[i].ID)
		if m := store.MillisOf(apply[i].Date); m > r.HistoryDate {
			r.HistoryDate = m
		}
	}
	r.keepOverlap(kept)
	return apply, renumbered
}

func (r *cursorRow) renumberedBy(read []HistoryRecord) bool {
	if r.HistoryDate == 0 {
		return false
	}
	after := timeOf(r.HistoryDate).Add(Overlap)
	for i := range read {
		if read[i].Date.After(after) && read[i].ID <= r.HistoryID {
			return true
		}
	}
	return false
}

// keepOverlap sets overlap_ids to the ids of kept dated inside the overlap
// before the cursor's date.
func (r *cursorRow) keepOverlap(kept []HistoryRecord) {
	from := timeOf(r.HistoryDate).Add(-Overlap)
	r.OverlapIDs = nil
	for i := range kept {
		if !kept[i].Date.Before(from) {
			r.OverlapIDs = append(r.OverlapIDs, kept[i].ID)
		}
	}
	r.Canonicalize()
}
