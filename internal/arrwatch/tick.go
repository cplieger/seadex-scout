package arrwatch

import (
	"context"
	"log/slog"
	"maps"
	"reflect"
	"slices"
	"time"

	"github.com/cplieger/arrapi/v4"
	"github.com/cplieger/bolttable"
	"github.com/cplieger/seadex-scout/internal/arrwalk"
	"github.com/cplieger/seadex-scout/internal/grablog"
	"github.com/cplieger/seadex-scout/internal/healthstate"
	"github.com/cplieger/seadex-scout/internal/store"
	"github.com/cplieger/seadex-scout/internal/view"
)

// OpTick is a tick's write.
var OpTick = store.Op{Name: "arrwatch.tick", Kind: store.KindObserve}

// Interval is the watch's tick.
const Interval = 60 * time.Second

// FailedTicks is how many failed ticks in a row turn an arr watch component
// Degraded: one slow answer or an arr's own restart never does.
const FailedTicks = 8

// Reads are one tick's reads of one arr, made after Start, the instant the
// tick started. Err is the read that failed, which ends the tick's reads.
// Episodes holds the season and number of each Sonarr episode id a grab
// names whose series two or more copies share.
type Reads struct {
	Start    time.Time
	Err      error
	Episodes map[int]view.Episode
	Queue    []QueueItem
	History  []HistoryRecord
}

// Watch makes the arr watch's ticks over st.
type Watch struct {
	st  *store.Store
	t   *Tables
	now func() time.Time
}

// New is the watch of t's tables in st; now is the clock each tick's start
// is read from.
func New(st *store.Store, t *Tables, now func() time.Time) *Watch {
	return &Watch{st: st, t: t, now: now}
}

// Tick reads arr through a, the queue, the history from the cursor, then
// the command list, calling beat after each call answers, and commits what
// it read in one Update, a failed read included. start is the instant the
// tick started, before any call. A tick whose ctx ends during its reads
// commits nothing.
func (w *Watch) Tick(ctx context.Context, start time.Time, arr string, a Arr, beat func()) error {
	var since time.Time
	err := w.st.View(ctx, func(r *bolttable.ReadTx) error {
		cur, err := w.t.cursor(r, arr)
		since = cur.since(start)
		return err
	})
	if err != nil {
		return err
	}
	rd := Reads{Start: start}
	if err := w.read(ctx, arr, a, since, &rd, beat); err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	return w.st.Write(ctx, OpTick, func(tx *store.Tx) error { return w.t.Commit(tx, arr, &rd) })
}

// read makes rd's calls until one fails. Its error is the store's; a
// failed call is rd.Err.
func (w *Watch) read(ctx context.Context, arr string, a Arr, since time.Time, rd *Reads, beat func()) error {
	call := func(fn func() error) bool {
		rd.Err = fn()
		beat()
		return rd.Err == nil
	}
	ok := call(func() (err error) { rd.Queue, err = a.Queue(ctx); return err }) &&
		call(func() (err error) { rd.History, err = a.History(ctx, since); return err }) &&
		call(func() error { return a.Commands(ctx) })
	er, episodes := a.(episodeReader)
	if !ok || !episodes {
		return nil
	}
	shared, err := w.sharedSeries(ctx, arr, rd.History)
	if err != nil {
		return err
	}
	for _, series := range shared {
		var eps map[int]view.Episode
		if !call(func() (err error) { eps, err = er.Episodes(ctx, series); return err }) {
			return nil
		}
		if rd.Episodes == nil {
			rd.Episodes = map[int]view.Episode{}
		}
		maps.Copy(rd.Episodes, eps)
	}
	return nil
}

// sharedSeries are the series a grab in history names that two or more
// copies share.
func (w *Watch) sharedSeries(ctx context.Context, arr string, history []HistoryRecord) ([]int, error) {
	var shared []int
	err := w.st.View(ctx, func(r *bolttable.ReadTx) error {
		for i := range history {
			h := &history[i]
			if h.Event != EventGrabbed || h.Item < 1 || slices.Contains(shared, h.Item) {
				continue
			}
			keys, err := w.t.src.Copies.ItemKeys(r, arr, uint64(h.Item))
			if err != nil {
				return err
			}
			if len(keys) > 1 {
				shared = append(shared, h.Item)
			}
		}
		return nil
	})
	return shared, err
}

// Commit applies rd, a tick of arr, inside tx. A good tick applies G6 for each grabbed record the cursor admits in ascending id,
// G7 for each end, G8 for each listed download, G9 and G10, then moves the
// cursor, writes the first read's backfill summary and the watch row, and
// turns the arr watch component OK. A failed tick writes nothing to the grab
// log (G11), only the watch row's failing run and the component. It re-reads
// the rows it moves inside tx.
func (t *Tables) Commit(tx *store.Tx, arr string, rd *Reads) error {
	row, _, err := t.watch.Get(tx.Read(), []byte(arr))
	if err != nil {
		return err
	}
	if rd.Err != nil {
		next, ferr := t.failed(tx, arr, rd, &row)
		if ferr != nil || next == row {
			return ferr
		}
		return t.putWatch(tx, arr, &next)
	}
	cur, moved, err := t.answered(tx, arr, rd, row.FailingSince != 0)
	if err != nil {
		return err
	}
	if moved {
		if err := t.putCursor(tx, arr, &cur); err != nil {
			return err
		}
	}
	return t.putWatch(tx, arr, &watchRow{ReadAt: store.MillisOf(rd.Start)})
}

// answered applies rd, a good tick of arr, to the grab log and the
// component, and answers the moved cursor (moved false when it did not);
// wasFailing is whether the ticks before it failed.
func (t *Tables) answered(tx *store.Tx, arr string, rd *Reads, wasFailing bool) (cur cursorRow, moved bool, err error) {
	r := tx.Read()
	if cur, err = t.cursor(r, arr); err != nil {
		return cursorRow{}, false, err
	}
	before := cur
	before.OverlapIDs = slices.Clone(cur.OverlapIDs)
	first := cur.Backfill.ReadAt == 0
	apply, renumbered := cur.admit(rd.History)
	if renumbered {
		tx.Line(slog.LevelWarn, "arr history renumbered", "arr", arr)
	}
	ds, err := t.plan(r, arr, rd, apply, first)
	if err != nil {
		return cursorRow{}, false, err
	}
	created, err := t.applyAll(tx, ds)
	if err != nil {
		return cursorRow{}, false, err
	}
	if first {
		if cur.Backfill, err = t.backfill(r, rd.Start, created); err != nil {
			return cursorRow{}, false, err
		}
	}
	if wasFailing {
		tx.Line(slog.LevelInfo, "arr status reads answer again", "arr", arr)
	}
	if _, err = t.src.Health.ObserveArrWatch(tx, arr, healthstate.ArrWatchFacts{}, nil, rd.Start); err != nil {
		return cursorRow{}, false, err
	}
	return cur, !reflect.DeepEqual(cur, before), nil
}

// applyAll applies ds in order and answers the ids of the records they
// created.
func (t *Tables) applyAll(tx *store.Tx, ds []grablog.Delta) ([]uint64, error) {
	var created []uint64
	for _, d := range ds {
		id, err := t.src.Grabs.Apply(tx, d)
		if err != nil {
			return nil, err
		}
		if id != 0 {
			created = append(created, id)
		}
	}
	return created, nil
}

// failed answers arr's watch row after rd's failed tick, given row before
// it: the run's failing_since and the failure's class, logged when it
// changes. It observes the arr watch component,
// Degraded from the failed tick that starts (FailedTicks-1) ticks after
// failing_since, both tick start times, so how long a read takes never
// moves the boundary.
func (t *Tables) failed(tx *store.Tx, arr string, rd *Reads, row *watchRow) (watchRow, error) {
	next := *row
	f, ok := arrwalk.Classify(rd.Err)
	if next.FailingSince == 0 {
		next.FailingSince = store.MillisOf(rd.Start)
	}
	if class := failureRowOf(&f, t.src.Redact); class != next.Failure {
		next.Failure = class
		tx.Line(slog.LevelWarn, "arr status reads failing", append([]any{"arr", arr}, arrwalk.LogAttrs(f, ok)...)...)
	}
	since := timeOf(next.FailingSince)
	failing := rd.Start.Sub(since) >= (FailedTicks-1)*Interval
	at := rd.Start
	if failing {
		at = since
	}
	_, err := t.src.Health.ObserveArrWatch(tx, arr, healthstate.ArrWatchFacts{Failing: failing}, &f, at)
	return next, err
}

// backfill is the first read's summary over created, the baseline records
// its G6c made: their count, their newest state_at, their seq, the oldest
// grabbed_at and the highest id.
func (t *Tables) backfill(r *bolttable.ReadTx, start time.Time, created []uint64) (backfillRow, error) {
	b := backfillRow{ReadAt: store.MillisOf(start)}
	for _, id := range created {
		rec, _, err := t.src.Grabs.Record(r, id)
		if err != nil {
			return backfillRow{}, err
		}
		b.Count++
		b.At, b.Seq, b.TopID = max(b.At, store.MillisOf(rec.StateAt)), rec.Seq, max(b.TopID, id)
		if g := store.MillisOf(rec.GrabbedAt); b.Oldest == 0 || g < b.Oldest {
			b.Oldest = g
		}
	}
	return b, nil
}

// plan turns rd into the tick's deltas in the Events table's order.
func (t *Tables) plan(r *bolttable.ReadTx, arr string, rd *Reads, apply []HistoryRecord, first bool) ([]grablog.Delta, error) {
	var grabs, ends []grablog.Delta
	for i := range apply {
		h := &apply[i]
		end := grablog.HistoryEnd{Date: h.Date, Arr: arr, DownloadID: h.DownloadID, Message: h.Message, Episode: h.Episode, FirstRead: first}
		switch h.Event {
		case EventGrabbed:
			g, err := t.historyGrab(r, arr, rd, h)
			if err != nil {
				return nil, err
			}
			g.FirstRead = first
			grabs = append(grabs, g)
		case EventImported:
			end.End = grablog.EndImported
			ends = append(ends, end)
		case EventFailed:
			end.End = grablog.EndFailed
			ends = append(ends, end)
		case EventIgnored:
			end.End = grablog.EndIgnored
			ends = append(ends, end)
		}
	}
	out := slices.Concat(grabs, ends)
	listed := []string{}
	for i := range rd.Queue {
		q := &rd.Queue[i]
		if q.DownloadID == "" {
			continue
		}
		out = append(out, grablog.Listed{
			Arr: arr, DownloadID: q.DownloadID, Tracked: q.Tracked, Messages: q.Messages, Size: q.Size, SizeLeft: q.SizeLeft, FirstRead: first,
		})
		listed = append(listed, q.DownloadID)
	}
	return append(out,
		grablog.QueueRead{Start: rd.Start, Arr: arr, Listed: listed, FirstRead: first},
		grablog.Window{Start: rd.Start, Arr: arr},
	), nil
}

// originOf is what made the arr grab, as G6a reads it.
func originOf(s arrapi.ReleaseSource) grablog.Origin {
	switch s {
	case "":
		return grablog.OriginUnknown
	case arrapi.SourceInteractiveSearch:
		return grablog.OriginInteractive
	default:
	}
	return grablog.OriginAutomatic
}

// historyGrab is the grab log's G6 for h, joined to its copy.
func (t *Tables) historyGrab(r *bolttable.ReadTx, arr string, rd *Reads, h *HistoryRecord) (grablog.HistoryGrab, error) {
	g := grablog.HistoryGrab{
		Date: h.Date, TickStart: rd.Start, Arr: arr, GUID: h.GUID, DownloadID: h.DownloadID, Title: h.Title,
		Indexer: h.Indexer, Origin: originOf(h.Source), Episode: h.Episode, ItemID: h.Item,
	}
	var err error
	if g.FeedItem, err = t.src.FeedItem(r, arr, h); err != nil {
		return g, err
	}
	k, c, found, err := t.copyOf(r, arr, h, g.FeedItem, rd.Episodes)
	if err != nil || !found {
		return g, err
	}
	g.Copy = k
	for _, rel := range c.Judged.Releases {
		if g.FeedItem != "" && rel.Item == g.FeedItem {
			g.Release, g.Tier = rel.Release, c.Judged.Tier
			break
		}
	}
	return g, nil
}
