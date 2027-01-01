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
// nothing, and what it read of an address the settings no longer have counts
// for nothing.
func (w *Watch) Tick(ctx context.Context, start time.Time, tg Target, beat func()) error {
	arr, a := tg.Name, tg.Arr
	w.meet(tg)
	var failed error
	call := func(fn func() error) bool {
		failed = fn()
		beat()
		return failed == nil
	}
	var queue []grablog.QueueItem
	var history []grablog.HistoryRecord
	var ds []grablog.Download
	ok := call(func() (err error) { queue, err = a.Queue(ctx); return err }) &&
		call(func() (err error) { history, err = a.History(ctx, start.Add(-grablog.Kept)); return err })
	if ok {
		w.warnUnknown(arr, queue)
		ds = grablog.Downloads(start, history, queue)
		if er, sonarr := a.(episodeReader); sonarr {
			if err := w.readEpisodes(ctx, arr, er, ds, call); err != nil {
				return err
			}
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
	return w.observe(ctx, tg, start, failed)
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

// answered notes that arr has answered the tick from start or not, and answers since when it has
// answered each.
func (w *Watch) answered(arr string, start time.Time, good bool) (since time.Time) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if !good {
		delete(w.answers, arr)
	} else if _, before := w.answers[arr]; !before {
		w.answers[arr] = start
	}
	return w.answers[arr]
}

// before is what the store has of arr's watch, if anything, and whether a good tick from start
// is the first after a full check that arr did not answer.
func (w *Watch) before(ctx context.Context, arr string, start time.Time, good bool) (prev healthstate.ArrWatchFacts, known, first bool, err error) {
	err = w.st.View(ctx, func(r *store.ReadTx) (err error) {
		if prev, known, err = w.src.Health.ArrWatchFacts(r, arr); err == nil && good {
			first, err = w.src.Health.ArrUnheard(r, arr, start)
		}
		return err
	})
	return prev, known, first, err
}

// turnOf is what a tick from start, failed for err or good for nil, makes of prev, with the line
// that tells it, if any.
func turnOf(arr string, prev *healthstate.ArrWatchFacts, start time.Time, err error) (next healthstate.ArrWatchFacts, line func(*store.Tx), changed bool) {
	if err == nil {
		if prev.Failure == nil {
			return *prev, nil, false
		}
		return healthstate.ArrWatchFacts{AnswersSince: start}, func(tx *store.Tx) { tx.Log().Info("arr.status.recovered", "arr", arr) }, true
	}
	f, ok := failureOf(err, prev.Failure)
	next = healthstate.ArrWatchFacts{Failure: &f, FailingSince: prev.FailingSince}
	if next.FailingSince.IsZero() {
		next.FailingSince = start
	}
	next.Failing = start.Sub(next.FailingSince) >= (failedTicks-1)*Interval
	if prev.Failure != nil && prev.Failure.SameClass(&f) {
		return next, nil, prev.Failing != next.Failing
	}
	return next, func(tx *store.Tx) {
		tx.Log().Warn("arr.status.failed", append([]any{"arr", arr}, arrwalk.LogAttrs(f, ok)...)...)
	}, true
}

// observe writes arr's watch component when a tick from start, failed for
// the reason err or good for nil, changes it: a run of failures begins, its
// failure's class changes, it reaches failedTicks, or it ends. Both ends of
// the run are tick start times, so how long a read takes never moves the
// boundary. A good tick also ends the fault of a full check that arr did not answer, or says that
// arr was there all the time.
func (w *Watch) observe(ctx context.Context, tg Target, start time.Time, err error) error {
	arr := tg.Name
	since := w.answered(arr, start, err == nil)
	prev, known, first, verr := w.before(ctx, arr, start, err == nil)
	if verr != nil {
		return verr
	}
	next, line, changed := turnOf(arr, &prev, start, err)
	if known && !changed && !first {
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
		if err := w.src.Health.ObserveArrWatch(tx, arr, next, start); err != nil || !first {
			return err
		}
		if w.src.Back != nil {
			tx.AfterCommit(w.src.Back)
		}
		return w.src.Health.ArrHeard(tx, arr, since, start)
	})
}
