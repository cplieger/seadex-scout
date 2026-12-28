package grablog_test

import (
	"errors"
	"testing"
	"time"

	"github.com/cplieger/seadex-scout/internal/arrwalk"
	"github.com/cplieger/seadex-scout/internal/grablog"
	"github.com/cplieger/seadex-scout/internal/store"
	"github.com/cplieger/seadex-scout/internal/store/storetest"
	"github.com/cplieger/seadex-scout/internal/view"
)

var t0 = time.Date(2026, 11, 1, 12, 0, 0, 0, time.UTC)

var (
	sonarr1 = view.Key{Arr: "sonarr", AniListID: 1}
	sonarr2 = view.Key{Arr: "sonarr", AniListID: 2}
	radarr3 = view.Key{Arr: "radarr", AniListID: 3}
)

// The answers an attempt gets: accepted, refused, and an error the arr may
// have grabbed before.
var (
	accepted = grablog.Answer{Code: grablog.AnswerGrabbed}
	refusal  = grablog.Answer{Code: "release_unavailable"}
	doubt    = grablog.Answer{Code: "arr_refused", Failure: arrwalk.ArrFailure{
		Code: arrwalk.FailureStatus, Status: 503, Transient: true, MayHaveRun: true,
	}}
)

// fixture is the grab log over a store, at the time now.
type fixture struct {
	t   *testing.T
	st  *store.Store
	log *grablog.Log
	now time.Time
}

func newFixture(t *testing.T) *fixture {
	t.Helper()
	f := &fixture{t: t, st: storetest.Open(t), now: t0}
	f.restart(func(s string) string { return s })
	return f
}

// restart is the log of a new process over the same store, before any arr
// was heard.
func (f *fixture) restart(redact arrwalk.Redact) {
	f.log = grablog.New(redact, func() time.Time { return f.now })
}

func (f *fixture) request(k view.Key, guid string) (id uint64) {
	f.t.Helper()
	return f.requestAs(&grablog.Attempt{Copy: k, GUID: guid, Title: "[Group] Show - " + guid})
}

func (f *fixture) requestAs(a *grablog.Attempt) (id uint64) {
	f.t.Helper()
	storetest.Write(f.t, f.st, func(tx *store.Tx) (err error) {
		id, err = f.log.Request(tx, a)
		return err
	})
	return id
}

func (f *fixture) answer(id uint64, a grablog.Answer) {
	f.t.Helper()
	storetest.Write(f.t, f.st, func(tx *store.Tx) error { return f.log.Answer(tx, id, a) })
}

// hear is a tick of arr now.
func (f *fixture) hear(arr string, history []grablog.HistoryRecord, queue ...grablog.QueueItem) {
	f.log.Heard(arr, grablog.Downloads(f.now, history, queue))
}

func (f *fixture) read() (g *grablog.Grabs) {
	f.t.Helper()
	storetest.Read(f.t, f.st, func(r *store.ReadTx) (err error) {
		g, err = f.log.Read(r)
		return err
	})
	return g
}

// guard is the state Guard refuses a grab of k with, "" when it lets it.
func (f *fixture) guard(k view.Key) grablog.State {
	f.t.Helper()
	var err error
	storetest.Write(f.t, f.st, func(tx *store.Tx) error {
		err = f.log.Guard(tx.Read(), k)
		return nil
	})
	if p, ok := errors.AsType[*grablog.InProgressError](err); ok && errors.Is(err, grablog.ErrInProgress) {
		return p.State
	}
	if err != nil {
		f.t.Fatalf("Guard = %v, want an *InProgressError", err)
	}
	return ""
}

// want checks copy k's one grab: its state, whether it is in progress, and
// that Guard refuses exactly while it is.
func (f *fixture) want(k view.Key, state grablog.State, inProgress bool) grablog.Grab {
	f.t.Helper()
	of := f.read().OfCopy(k)
	if len(of) != 1 {
		f.t.Fatalf("copy %v has %d grabs, want 1: %+v", k, len(of), of)
	}
	if g := of[0]; g.State != state || g.InProgress != inProgress {
		f.t.Errorf("grab %s is %s, in progress %t; want %s, %t", g.ID, g.State, g.InProgress, state, inProgress)
	}
	refused := grablog.State("")
	if inProgress {
		refused = state
	}
	if got := f.guard(k); got != refused {
		f.t.Errorf("Guard refuses with %q, want %q", got, refused)
	}
	return of[0]
}

// grabbed is a grabbed record of download at at, its guid "g-" and the
// download's id.
func grabbed(id int, at time.Time, download string, episode int) grablog.HistoryRecord {
	return grablog.HistoryRecord{ID: id, Date: at, Event: grablog.EventGrabbed, DownloadID: download, GUID: "g-" + download, Item: 100, Episode: episode, Title: "release " + download}
}

func ended(id int, at time.Time, download string, event grablog.Event, episode int) grablog.HistoryRecord {
	return grablog.HistoryRecord{ID: id, Date: at, Event: event, DownloadID: download, Item: 100, Episode: episode, Message: "the arr's words"}
}

func queued(download, tracked string) grablog.QueueItem {
	return grablog.QueueItem{DownloadID: download, Tracked: tracked, Size: 1000, SizeLeft: 500, Item: 100, Title: "release " + download}
}

// episodes is record once for each episode from first to last, a
// millisecond apart.
func episodes(first, last int, record func(i int) grablog.HistoryRecord) []grablog.HistoryRecord {
	var out []grablog.HistoryRecord
	for i := first; i <= last; i++ {
		h := record(i)
		h.Date = h.Date.Add(time.Duration(i) * time.Millisecond)
		out = append(out, h)
	}
	return out
}
