// Package arrwatch owns the arr watch: each enabled arr's queue, history
// and command list read every 60 seconds and applied to the grab log. It
// owns arr.watch and grabs.cursors, the history cursor, the first read's
// backfill summary and when a failing watch turns its component Degraded.
package arrwatch

import (
	"errors"
	"time"

	"github.com/cplieger/bolttable"
	"github.com/cplieger/seadex-scout/internal/arrwalk"
	"github.com/cplieger/seadex-scout/internal/grablog"
	"github.com/cplieger/seadex-scout/internal/healthstate"
	"github.com/cplieger/seadex-scout/internal/store"
	"github.com/cplieger/seadex-scout/internal/view"
)

// Sources are the slices a tick reads and writes through. FeedItem is the
// feed.items key of the release a grabbed history record of arr names when
// the arr took it from the scout's own feed, "" otherwise. Redact is the arr
// text rule the watch row's failure goes through; the grab log and the
// health tables apply their own to what they store.
type Sources struct {
	Grabs    *grablog.Tables
	Copies   *view.Tables
	Health   *healthstate.Tables
	FeedItem func(r *bolttable.ReadTx, arr string, h *HistoryRecord) (string, error)
	Redact   arrwalk.Redact
}

// Tables are the arr watch's tables, defined by Declare.
type Tables struct {
	watch   *bolttable.Table[[]byte, watchRow]
	cursors *bolttable.Table[[]byte, cursorRow]
	src     Sources
}

// Declare defines arr.watch and grabs.cursors on s.
func Declare(s *store.Schema, src Sources) (*Tables, error) {
	if src.Redact == nil {
		return nil, errors.New("arrwatch: nil arr text rule")
	}
	t := &Tables{src: src}
	var err error
	if t.watch, err = store.Define[[]byte, watchRow](s, store.ArrWatch, bolttable.BytesKey{}, 1); err != nil {
		return nil, err
	}
	if t.cursors, err = store.Define[[]byte, cursorRow](s, store.GrabsCursors, bolttable.BytesKey{}, 1); err != nil {
		return nil, err
	}
	return t, nil
}

// putWatch is arr.watch's one encoder.
func (t *Tables) putWatch(tx *store.Tx, arr string, r *watchRow) error {
	return t.watch.Put(tx.Tx, []byte(arr), r)
}

// putCursor is grabs.cursors' one encoder. Its callers read the row inside
// the same transaction and change only the fields they move, so a tick and
// TrimBackfill never undo each other.
func (t *Tables) putCursor(tx *store.Tx, arr string, r *cursorRow) error {
	return t.cursors.Put(tx.Tx, []byte(arr), r)
}

// cursor reads arr's grabs.cursors row; the zero row before its first read.
func (t *Tables) cursor(r *bolttable.ReadTx, arr string) (cursorRow, error) {
	row, _, err := t.cursors.Get(r, []byte(arr))
	return row, err
}

// Backfill is an arr's first-read summary: the read's start, and, when it
// created baseline records, their count, the write's time and seq, the
// oldest grabbed_at and the highest record id.
type Backfill struct {
	ReadAt time.Time
	At     time.Time
	Oldest time.Time
	Seq    uint64
	TopID  uint64
	Count  int
}

// Backfill reads arr's first-read summary; found is false until its first
// read.
func (t *Tables) Backfill(r *bolttable.ReadTx, arr string) (Backfill, bool, error) {
	row, err := t.cursor(r, arr)
	if err != nil || row.Backfill.ReadAt == 0 {
		return Backfill{}, false, err
	}
	return row.Backfill.summary(), true, nil
}

// Backfills calls fn with each arr's first-read summary, in arr order,
// until fn returns false.
func (t *Tables) Backfills(r *bolttable.ReadTx, fn func(arr string, b Backfill) (bool, error)) error {
	return t.cursors.Scan(r, bolttable.Range{}, func(arr []byte, row *cursorRow) (bool, error) {
		if row.Backfill.ReadAt == 0 {
			return true, nil
		}
		return fn(string(arr), row.Backfill.summary())
	})
}

func (b *backfillRow) summary() Backfill {
	return Backfill{
		ReadAt: timeOf(b.ReadAt), At: timeOf(b.At), Oldest: timeOf(b.Oldest), Seq: b.Seq, TopID: b.TopID, Count: b.Count,
	}
}

// TrimBackfill is grabs.cursors' retention function, registered after
// grablog's G12 prune: it empties each first-read summary to its read_at
// and a count of 0 once the log holds no record created at or before its
// at. The prune removes records oldest first, so by then every record the
// read created is gone; one that does not decode is never pruned and never
// holds the summary.
func (t *Tables) TrimBackfill(tx *store.Tx, _ time.Time) (more bool, err error) {
	r := tx.Read()
	trimmed := map[string]cursorRow{}
	err = t.cursors.Scan(r, bolttable.Range{}, func(arr []byte, row *cursorRow) (bool, error) {
		if row.Backfill.Count == 0 {
			return true, nil
		}
		left := false
		byErr := t.src.Grabs.ByTime(r, timeOf(row.Backfill.At), func(*grablog.Record) (bool, error) {
			left = true
			return false, nil
		})
		if byErr == nil && !left {
			next := *row
			next.Backfill = backfillRow{ReadAt: row.Backfill.ReadAt}
			trimmed[string(arr)] = next
		}
		return byErr == nil, byErr
	})
	for arr, row := range trimmed {
		if err != nil {
			break
		}
		err = t.putCursor(tx, arr, &row)
	}
	return false, err
}
