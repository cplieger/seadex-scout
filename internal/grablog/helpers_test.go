package grablog_test

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/cplieger/bolttable"
	"github.com/cplieger/seadex-scout/internal/arrwalk"
	"github.com/cplieger/seadex-scout/internal/arrwatch"
	"github.com/cplieger/seadex-scout/internal/grablog"
	"github.com/cplieger/seadex-scout/internal/healthstate"
	"github.com/cplieger/seadex-scout/internal/store"
	"github.com/cplieger/seadex-scout/internal/view"
)

// batchRow stands in for another arr table: declaring it, or not, changes
// the arr namespace's digest, so a reopen that flips it resets arr.
type batchRow struct {
	N int `json:"n"`
}

func (*batchRow) Canonicalize() {}

// fatalHelper is what a fixture needs of a *testing.T or a *rapid.T.
type fatalHelper interface {
	Helper()
	Fatal(args ...any)
	Fatalf(format string, args ...any)
}

// fixture is one store file holding the grab log, the view, the health
// tables and the arr watch's tables, reopened as the daemon does: store.Open, then the start
// transaction's RebuildOpen and G5. feedItems is the feed join the watch
// reads, by guid.
type fixture struct {
	tb        fatalHelper
	st        *store.Store
	g         *grablog.Tables
	copies    *view.Tables
	watch     *arrwatch.Tables
	health    *healthstate.Tables
	clock     func() time.Time
	advance   func(time.Duration) time.Time
	feedItems map[string]string
	// redact is the grab log's arr text rule; nil keeps the text as written.
	redact  arrwalk.Redact
	path    string
	flipped bool
}

// now is the clock the deltas below read: synctest's time.Now, or a
// generated run's fake clock.
var now = time.Now

func newFixture(tb fatalHelper, dir string) *fixture {
	tb.Helper()
	f := &fixture{tb: tb, path: filepath.Join(dir, "seadex-scout.db")}
	f.open()
	return f
}

func openFixture(t *testing.T) *fixture {
	t.Helper()
	f := newFixture(t, t.TempDir())
	t.Cleanup(f.close)
	return f
}

func (f *fixture) open() {
	f.tb.Helper()
	s, err := store.NewSchema()
	if err != nil {
		f.tb.Fatal(err)
	}
	clock := f.clock
	if clock == nil {
		clock = time.Now
	}
	redact := f.redact
	if redact == nil {
		redact = func(s string) string { return s }
	}
	if f.g, err = grablog.Declare(s, clock, redact); err != nil {
		f.tb.Fatalf("Declare: %v", err)
	}
	if f.copies, err = view.Declare(s, nil); err != nil {
		f.tb.Fatal(err)
	}
	if f.health, err = healthstate.Declare(s, func(*bolttable.ReadTx) (bool, error) { return false, nil }, func(s string) string { return s }); err != nil {
		f.tb.Fatal(err)
	}
	src := arrwatch.Sources{Grabs: f.g, Copies: f.copies, Health: f.health, FeedItem: f.feedItem, Redact: func(s string) string { return s }}
	if f.watch, err = arrwatch.Declare(s, src); err != nil {
		f.tb.Fatal(err)
	}
	if err := store.Retain(s, store.GrabsLog, store.Daily, f.g.Prune); err != nil {
		f.tb.Fatal(err)
	}
	if err := store.Retain(s, store.GrabsCursors, store.Daily, f.watch.TrimBackfill); err != nil {
		f.tb.Fatal(err)
	}
	if f.flipped {
		if _, err := store.Define[uint64, batchRow](s, store.GrabBatches, bolttable.Uint64Key{}, 1); err != nil {
			f.tb.Fatal(err)
		}
	}
	if f.st, err = store.Open(f.path, s, store.Options{Build: "test"}); err != nil {
		f.tb.Fatal(err)
	}
	err = f.st.Start(context.Background(), store.RestoreSteps{}, f.g.RebuildOpen, func(tx *store.Tx) error {
		_, err := f.g.Apply(tx, grablog.Interrupted{})
		return err
	})
	if err != nil {
		f.tb.Fatalf("start transaction: %v", err)
	}
}

// corruptTitle is the title of the records corrupt breaks.
const corruptTitle = "[Group] Corrupt"

// corrupt closes the file, breaks the JSON of every record titled
// corruptTitle so that it no longer decodes, and reopens the file through
// the start transaction.
func (f *fixture) corrupt() {
	f.tb.Helper()
	f.close()
	data, err := os.ReadFile(f.path)
	if err != nil {
		f.tb.Fatal(err)
	}
	marker := []byte(`"title":"` + corruptTitle)
	n := 0
	for off := 0; ; n++ {
		i := bytes.Index(data[off:], marker)
		if i < 0 {
			break
		}
		data[off+i+len(`"title":`)] = '!'
		off += i + len(marker)
	}
	if n == 0 {
		f.tb.Fatalf("the file holds no record titled %q", corruptTitle)
	}
	if err := os.WriteFile(f.path, data, 0o600); err != nil {
		f.tb.Fatal(err)
	}
	f.open()
}

func (f *fixture) close() {
	if f.st != nil {
		_ = f.st.Close()
		f.st = nil
	}
}

// restart closes and reopens the file; resetArr also resets the arr
// namespace, as a format change does.
func (f *fixture) restart(resetArr bool) {
	f.tb.Helper()
	f.close()
	if resetArr {
		f.flipped = !f.flipped
	}
	f.open()
	if resetArr && len(f.st.OpenReport().Reset) == 0 {
		f.tb.Fatal("the reopen reset no namespace")
	}
}

var opTick = store.Op{Name: "grablog.test", Kind: store.KindObserve}

// tick applies ds in one transaction, as the watch's tick does, and returns
// the id each G1 created.
func (f *fixture) tick(ds ...grablog.Delta) []uint64 {
	f.tb.Helper()
	var ids []uint64
	err := f.st.Write(context.Background(), opTick, func(tx *store.Tx) error {
		ids = ids[:0]
		for _, d := range ds {
			id, err := f.g.Apply(tx, d)
			if err != nil {
				return err
			}
			ids = append(ids, id)
		}
		return nil
	})
	if err != nil {
		f.tb.Fatalf("apply %T: %v", ds, err)
	}
	return ids
}

func (f *fixture) apply(d grablog.Delta) uint64 { f.tb.Helper(); return f.tick(d)[0] }

func (f *fixture) view(fn func(r *bolttable.ReadTx) error) {
	f.tb.Helper()
	if err := f.st.View(context.Background(), fn); err != nil {
		f.tb.Fatal(err)
	}
}

// readErr is the error of reading record id by id.
func (f *fixture) readErr(id uint64) error {
	f.tb.Helper()
	return f.st.View(context.Background(), func(r *bolttable.ReadTx) error {
		_, _, err := f.g.Record(r, id)
		return err
	})
}

// lookup reads record id; found is false when the log does not hold it.
func (f *fixture) lookup(id uint64) (grablog.Record, bool) {
	f.tb.Helper()
	var rec grablog.Record
	var found bool
	f.view(func(r *bolttable.ReadTx) (err error) { rec, found, err = f.g.Record(r, id); return err })
	return rec, found
}

func (f *fixture) rec(id uint64) grablog.Record {
	f.tb.Helper()
	var rec grablog.Record
	var found bool
	f.view(func(r *bolttable.ReadTx) (err error) { rec, found, err = f.g.Record(r, id); return err })
	if !found {
		f.tb.Fatalf("record %d is not in the log", id)
	}
	return rec
}

func (f *fixture) state(id uint64) grablog.State {
	f.tb.Helper()
	rec := f.rec(id)
	return grablog.StateOf(&rec)
}

func (f *fixture) guard(k view.Key) error {
	f.tb.Helper()
	var gerr error
	f.view(func(r *bolttable.ReadTx) error { gerr = f.g.Guard(r, k); return nil })
	return gerr
}

func (f *fixture) current(k view.Key) (grablog.Record, bool) {
	f.tb.Helper()
	var rec grablog.Record
	var found bool
	f.view(func(r *bolttable.ReadTx) (err error) { rec, found, err = f.g.Current(r, k); return err })
	return rec, found
}

func (f *fixture) currentForItem(item, arr string) (grablog.Record, bool) {
	f.tb.Helper()
	var rec grablog.Record
	var found bool
	f.view(func(r *bolttable.ReadTx) (err error) { rec, found, err = f.g.CurrentForItem(r, item, arr); return err })
	return rec, found
}

// itemRecords is the ids ByItem lists for feed item item in arr.
func (f *fixture) itemRecords(item, arr string) []uint64 {
	f.tb.Helper()
	var out []uint64
	f.view(func(r *bolttable.ReadTx) error {
		return f.g.ByItem(r, item, arr, func(rec *grablog.Record) (bool, error) { out = append(out, rec.ID); return true, nil })
	})
	return out
}

func (f *fixture) progress(id uint64) (int, bool) {
	f.tb.Helper()
	var pct int
	var found bool
	f.view(func(r *bolttable.ReadTx) (err error) { pct, found, err = f.g.Progress(r, id); return err })
	return pct, found
}

func (f *fixture) copyRecords(k view.Key) []grablog.Record {
	f.tb.Helper()
	var out []grablog.Record
	f.view(func(r *bolttable.ReadTx) error {
		return f.g.ByCopy(r, k, func(rec *grablog.Record) (bool, error) { out = append(out, *rec); return true, nil })
	})
	return out
}

// newest is copy k's newest record; it fails when k has none.
func (f *fixture) newest(k view.Key) grablog.Record {
	f.tb.Helper()
	recs := f.copyRecords(k)
	if len(recs) == 0 {
		f.tb.Fatalf("copy %v has no record", k)
	}
	return recs[0]
}

func (f *fixture) all() []grablog.Record {
	f.tb.Helper()
	var out []grablog.Record
	f.view(func(r *bolttable.ReadTx) error {
		return f.g.BySeq(r, &bolttable.Range{}, func(rec *grablog.Record) (bool, error) { out = append(out, *rec); return true, nil })
	})
	return out
}

func (f *fixture) drift() []string {
	f.tb.Helper()
	var d []string
	f.view(func(r *bolttable.ReadTx) (err error) { d, err = f.g.OpenDrift(r); return err })
	return d
}

func (f *fixture) prune(now time.Time) bool {
	f.tb.Helper()
	var more bool
	err := f.st.Write(context.Background(), store.OpCarePrune, func(tx *store.Tx) (err error) {
		more, err = f.g.Prune(tx, now)
		return err
	})
	if err != nil {
		f.tb.Fatal(err)
	}
	return more
}

// care runs the daily care at now: grablog's G12 prune, then the arr
// watch's backfill trim, as the daemon registers them.
func (f *fixture) care(now time.Time) {
	f.tb.Helper()
	f.st.RunCare(context.Background(), store.Daily, now, func() {})
}

func guardState(err error) grablog.State {
	if ip, ok := errors.AsType[*grablog.InProgressError](err); ok {
		return ip.State
	}
	return ""
}

var (
	sonarr1 = view.Key{Arr: "sonarr", AniListID: 1}
	sonarr2 = view.Key{Arr: "sonarr", AniListID: 2}
	radarr3 = view.Key{Arr: "radarr", AniListID: 3}
)

const seriesItem = 100

func request(k view.Key, guid string) grablog.Request {
	return grablog.Request{Copy: k, ItemID: seriesItem, GUID: guid, Title: "[Group] Show - " + guid, Indexer: "seadex-scout (Nyaa)"}
}

func accepted(id uint64) grablog.Answered {
	return grablog.Answered{ID: id, Answer: grablog.Answer{Code: grablog.AnswerGrabbed}}
}

func refused(id uint64) grablog.Answered {
	return grablog.Answered{ID: id, Answer: grablog.Answer{Code: "release_unavailable"}}
}

// doubt is a temporary arr_status that may have reached the arr.
func doubt(id uint64) grablog.Answered {
	return grablog.Answered{ID: id, Answer: grablog.Answer{Code: "arr_refused", Failure: arrwalk.ArrFailure{
		Code: arrwalk.FailureStatus, Status: 503, Transient: true, MayHaveRun: true,
	}}}
}

// grab is a grabbed history record of k's arr dated now, read by a tick
// that started now.
func grab(k view.Key, guid, download string, episode int) grablog.HistoryGrab {
	now := now()
	return grablog.HistoryGrab{
		Date: now, TickStart: now, Copy: k, Arr: k.Arr, GUID: guid, DownloadID: download,
		Episode: episode, ItemID: seriesItem, Title: "[Group] Show - " + guid,
	}
}

func imported(arr, download string, episode int) grablog.HistoryEnd {
	return grablog.HistoryEnd{Date: now(), Arr: arr, DownloadID: download, End: grablog.EndImported, Episode: episode}
}

func listed(arr, download, tracked string) grablog.Listed {
	return grablog.Listed{Arr: arr, DownloadID: download, Tracked: tracked, Size: 1000, SizeLeft: 500}
}

func queue(arr string, ids ...string) grablog.QueueRead {
	return grablog.QueueRead{Start: now(), Arr: arr, Listed: ids}
}

func window(arr string) grablog.Window { return grablog.Window{Start: now(), Arr: arr} }
