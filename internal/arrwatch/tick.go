package arrwatch

import (
	"context"
	"errors"
	"log/slog"
	"slices"
	"sync"
	"time"

	"github.com/cplieger/seadex-scout/internal/arrwalk"
	"github.com/cplieger/seadex-scout/internal/grablog"
	"github.com/cplieger/seadex-scout/internal/healthstate"
	"github.com/cplieger/seadex-scout/internal/store"
	"github.com/cplieger/seadex-scout/internal/view"
)

// opTick is a tick's write, made only when the watch's health changes.
var opTick = store.Op{Name: "arrwatch.tick"}

// Interval is the watch's tick.
const Interval = 60 * time.Second

// failedTicks is for how many ticks' time an arr has to go without an answer
// before its watch component turns Degraded: one slow answer or an arr's own
// restart never does.
const failedTicks = 8

// Sources are what a tick reads and writes through. Current reports whether
// the settings still have arr turned on, at tag. FeedItem is the feed's
// key of the release a download of arr is when the arr took it from the
// scout's own feed, "" otherwise. Changed is called after a tick that heard
// something new; nil is no one to tell. Recheck asks for an entry check of
// AniList ids and reports whether it was taken, and ReadTimes is when each of
// arr's stored items ids was last read; a nil Recheck asks for none.
type Sources struct {
	Grabs    *grablog.Log
	Copies   *view.Tables
	Health   *healthstate.Tables
	Current  func(r *store.ReadTx, arr, tag string) (bool, error)
	FeedItem func(r *store.ReadTx, arr string, d *grablog.Download) (string, error)
	Changed  func()
	Recheck  func(aniListIDs []int) bool

	ReadTimes func(r *store.ReadTx, arr string, ids []int) (map[int]time.Time, error)
	// Back, when set, hears that an arr answers that a full check could not read.
	Back func()
}

// Watch makes the arr watch's ticks over st.
type Watch struct {
	st  *store.Store
	now func() time.Time
	// episodes is each arr's episode ids as readEpisodes learned them, queues
	// the queue of each arr that answered its last tick, unknownTold the arrs
	// warnUnknown told of, asked each arr's checks asked for, by item, and tags those
	// of the settings these were learned under. answers is since when each arr has answered every
	// tick of this process. mu guards them.
	episodes    map[string]map[int]view.Episode
	queues      map[string]heardQueue
	unknownTold map[string]bool
	asked       map[string]map[int]ask
	tags        map[string]string
	answers     map[string]time.Time
	src         Sources
	mu          sync.Mutex
}

// New is the watch over st; now is the clock each tick's start is read from.
func New(st *store.Store, src Sources, now func() time.Time) *Watch {
	return &Watch{st: st, src: src, now: now, episodes: map[string]map[int]view.Episode{}, queues: map[string]heardQueue{}, unknownTold: map[string]bool{}, asked: map[string]map[int]ask{}, tags: map[string]string{}, answers: map[string]time.Time{}}
}

// Tick reads tg, the queue, then the week's history, calling beat
// after each call answers, and hands the grab log what it read, nothing after
// a failed read. start is the instant the tick
// started, before any call. A tick whose ctx ends during its reads changes
// nothing but what the first answer does, and what it read of an address the settings no longer have counts
// for nothing.
func (w *Watch) Tick(ctx context.Context, start time.Time, tg Target, beat func()) error {
	arr := tg.Name
	w.meet(tg)
	var failed error
	call := func(fn func() error) bool {
		failed = fn()
		beat()
		return failed == nil
	}
	var queue []grablog.QueueItem
	answered := call(func() (err error) { queue, err = tg.Arr.Queue(ctx); return err })
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := w.answer(ctx, tg, start, w.now(), answered); err != nil {
		return err
	}
	var history []grablog.HistoryRecord
	var ds []grablog.Download
	if answered {
		var err error
		if history, ds, err = w.readDownloads(ctx, start, tg, queue, call); err != nil {
			return err
		}
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if on, err := w.current(ctx, tg); err != nil || !on {
		w.heard(arr, heardQueue{}, nil)
		return err
	}
	if failed == nil {
		if err := errors.Join(w.join(ctx, arr, ds), w.tellImports(ctx, start, arr, history)); err != nil {
			return err
		}
	} else {
		ds = nil
	}
	w.heard(arr, heardQueue{at: start, items: queue}, ds)
	return w.observe(ctx, tg, start, answered, failed)
}

// readDownloads reads through call the rest of a tick from start of tg, whose queue came: the
// history of a week, what each download of both is, and of which episodes.
func (w *Watch) readDownloads(ctx context.Context, start time.Time, tg Target, queue []grablog.QueueItem, call func(func() error) bool) (history []grablog.HistoryRecord, ds []grablog.Download, err error) {
	if !call(func() (err error) { history, err = tg.Arr.History(ctx, start.Add(-grablog.Kept)); return err }) {
		return nil, nil, nil
	}
	w.warnUnknown(tg.Name, queue)
	ds = grablog.Downloads(start, history, queue)
	if er, sonarr := tg.Arr.(episodeReader); sonarr {
		err = w.readEpisodes(ctx, tg.Name, er, ds, call)
	}
	return history, ds, err
}

// meet forgets what the ids of an arr meant before the connections were saved:
// another server gives them to other titles.
func (w *Watch) meet(tg Target) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.tags[tg.Name] != tg.Tag {
		delete(w.episodes, tg.Name)
		delete(w.asked, tg.Name)
		delete(w.answers, tg.Name)
		w.tags[tg.Name] = tg.Tag
	}
}

func (w *Watch) current(ctx context.Context, tg Target) (on bool, err error) {
	err = w.st.View(ctx, func(r *store.ReadTx) (err error) {
		on, err = w.src.Current(r, tg.Name, tg.Tag)
		return err
	})
	return on, err
}

// warnUnknown tells the log, once for arr in this process, that its queue
// lists a download at a step arrapi does not know, which reads as grabbed. A
// release the arr still holds back has no step and no download id.
func (w *Watch) warnUnknown(arr string, queue []grablog.QueueItem) {
	if !slices.ContainsFunc(queue, func(q grablog.QueueItem) bool { return q.DownloadID != "" && q.Tracked == "" }) {
		return
	}
	w.mu.Lock()
	told := w.unknownTold[arr]
	w.unknownTold[arr] = true
	w.mu.Unlock()
	if !told {
		slog.Warn("arr.queue.unknown", "arr", arr)
	}
}

// heard keeps what a tick read of arr, nothing with nil ds.
func (w *Watch) heard(arr string, queue heardQueue, ds []grablog.Download) {
	w.mu.Lock()
	if ds == nil {
		delete(w.queues, arr)
	} else {
		w.queues[arr] = queue
	}
	w.mu.Unlock()
	if w.src.Grabs.Heard(arr, ds) && w.src.Changed != nil {
		w.src.Changed()
	}
}

// failureOf is err's class, or prev when the arr's gate did not send the
// call: the failures that made the gate cool down stand until the arr is
// asked again.
func failureOf(err error, prev *arrwalk.ArrFailure) (arrwalk.ArrFailure, bool) {
	f, ok := arrwalk.Classify(err)
	if f.Code == arrwalk.FailureNotSent && prev != nil {
		return *prev, ok
	}
	return f, ok
}

// answer notes whether the arr of tg answers the tick from start, as its first call, over at the
// time at, tells. The first answer after a full check that the arr did not answer ends the fault of
// that check, or says that the arr was there all the time, whatever becomes of the other calls of the
// tick. The answer counts from at, since that check can fail while the tick waits for it.
func (w *Watch) answer(ctx context.Context, tg Target, start, at time.Time, good bool) error {
	arr := tg.Name
	since, first := w.since(arr, start, good), false
	if !good {
		return nil
	}
	if err := w.st.View(ctx, func(r *store.ReadTx) (err error) { first, err = w.src.Health.ArrUnheard(r, arr, at); return err }); err != nil || !first {
		return err
	}
	return w.st.Write(ctx, opTick, func(tx *store.Tx) error {
		if on, err := w.src.Current(tx.Read(), arr, tg.Tag); err != nil || !on {
			return err
		}
		if w.src.Back != nil {
			tx.AfterCommit(w.src.Back)
		}
		return w.src.Health.ArrHeard(tx, arr, since, at)
	})
}

// since is since when arr has answered each tick of this process, the one from start as good says.
func (w *Watch) since(arr string, start time.Time, good bool) time.Time {
	w.mu.Lock()
	defer w.mu.Unlock()
	if !good {
		delete(w.answers, arr)
	} else if _, before := w.answers[arr]; !before {
		w.answers[arr] = start
	}
	return w.answers[arr]
}

// turnOf is what a tick from start, whose first call was answered or not and which failed for err or
// was good for nil, makes of prev, with the line that tells it, if any.
func turnOf(arr string, prev *healthstate.ArrWatchFacts, start time.Time, answered bool, err error) (next healthstate.ArrWatchFacts, line func(*store.Tx), changed bool) {
	since := prev.AnswersSince
	if answered && prev.Away {
		since = start
	}
	if err == nil {
		if prev.Failure == nil {
			return *prev, nil, false
		}
		return healthstate.ArrWatchFacts{AnswersSince: since}, func(tx *store.Tx) { tx.Log().Info("arr.status.recovered", "arr", arr) }, true
	}
	f, ok := failureOf(err, prev.Failure)
	next = healthstate.ArrWatchFacts{AnswersSince: since, Failure: &f, FailingSince: prev.FailingSince, Away: !answered}
	if next.FailingSince.IsZero() {
		next.FailingSince = start
	}
	next.Failing = start.Sub(next.FailingSince) >= (failedTicks-1)*Interval
	if prev.Failure != nil && prev.Failure.SameClass(&f) {
		return next, nil, prev.Failing != next.Failing || prev.Away != next.Away
	}
	return next, func(tx *store.Tx) {
		tx.Log().Warn("arr.status.failed", append([]any{"arr", arr}, arrwalk.LogAttrs(f, ok)...)...)
	}, true
}

// observe writes arr's watch component when a tick from start, whose first call was answered or not
// and which failed for the reason err or was good for nil, changes it: a run of failures begins, its
// failure's class changes, it reaches failedTicks, arr answers the first call again or no more, or
// the run ends. Both ends of the run are tick start times, so how long a read takes never moves the
// boundary.
func (w *Watch) observe(ctx context.Context, tg Target, start time.Time, answered bool, err error) error {
	arr := tg.Name
	var prev healthstate.ArrWatchFacts
	known := false
	if verr := w.st.View(ctx, func(r *store.ReadTx) (err error) { prev, known, err = w.src.Health.ArrWatchFacts(r, arr); return err }); verr != nil {
		return verr
	}
	next, line, changed := turnOf(arr, &prev, start, answered, err)
	if known && !changed {
		return nil
	}
	return w.st.Write(ctx, opTick, func(tx *store.Tx) error {
		// A save since then deleted the health of an arr it turned off or moved.
		if on, err := w.src.Current(tx.Read(), arr, tg.Tag); err != nil || !on {
			return err
		}
		if line != nil {
			line(tx)
		}
		return w.src.Health.ObserveArrWatch(tx, arr, next, start)
	})
}
