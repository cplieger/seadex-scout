package grablog_test

import (
	"cmp"
	"context"
	"encoding/json"
	"log/slog"
	"maps"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/cplieger/arrapi/v4/radarr"
	"github.com/cplieger/arrapi/v4/sonarr"
	"github.com/cplieger/bolttable"
	"github.com/cplieger/go/callgate"
	"github.com/cplieger/go/masked"
	"github.com/cplieger/seadex-scout/internal/arrwalk"
	"github.com/cplieger/seadex-scout/internal/arrwatch"
	"github.com/cplieger/seadex-scout/internal/grablog"
	"github.com/cplieger/seadex-scout/internal/store"
	"github.com/cplieger/seadex-scout/internal/view"
)

func (f *fixture) feedItem(_ *bolttable.ReadTx, _ string, h *arrwatch.HistoryRecord) (string, error) {
	return f.feedItems[h.GUID], nil
}

// arrWire is one arr API an arr fake answers in: its recorded detection
// answers under testdata/wires/<name>, and its reads' shape. Sonarr 4 lists
// a download once per episode with sizeleft; Sonarr 5 once, with episodeIds
// and sizeLeft; Radarr names a movie.
type arrWire struct {
	name   string
	arr    string
	prefix string
}

var (
	sonarr4Wire = arrWire{name: "sonarr-v4", arr: "sonarr", prefix: "/api/v3"}
	sonarr5Wire = arrWire{name: "sonarr-v5", arr: "sonarr", prefix: "/api/v5"}
	radarrWire  = arrWire{name: "radarr", arr: "radarr", prefix: "/api/v3"}
	sonarrWires = []arrWire{sonarr4Wire, sonarr5Wire}
)

// download is one download the fake's queue lists.
type download struct {
	id       string
	state    string
	messages []string
	episodes []int
	size     int64
	left     int64
}

// entry is one record of the fake's history. event is the arr's token.
type entry struct {
	date     time.Time
	event    string
	download string
	guid     string
	title    string
	infoURL  string
	source   string
	message  string
	id       int
	item     int
	episode  int
}

// arrFake answers an arr client in its wire from a queue and a history the
// test sets, and records the date each history read asked from. A failure
// set for a read answers it in place of its body until cleared.
type arrFake struct {
	srv      *httptest.Server
	handler  http.Handler
	reads    func() arrwatch.Arr
	failures map[string]readFailure
	before   map[string]func()
	w        arrWire
	version  string
	queue    []download
	history  []entry
	episodes []view.Episode
	asked    []time.Time
	mu       sync.Mutex
}

// readFailure is an answer an arr read fails with: status, with the arr's
// JSON error body when message is set, after first runs.
type readFailure struct {
	first   func()
	message string
	status  int
}

// The reads a failure is set for, by the path under the wire's prefix.
const (
	queueRead    = "/queue/details"
	historyRead  = "/history/since"
	commandsRead = "/command"
)

func newArrFake(t *testing.T, w arrWire) *arrFake {
	t.Helper()
	api := readWire(t, w, "api.json")
	status := readWire(t, w, "system-status.json")
	var s struct{ Version string }
	if err := json.Unmarshal(status, &s); err != nil {
		t.Fatal(err)
	}
	a := &arrFake{w: w, version: s.Version, failures: map[string]readFailure{}, before: map[string]func(){}}
	a.handler = http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
		rw.Header().Set("X-Application-Version", a.version)
		rw.Header().Set("Content-Type", "application/json")
		if fail, ok := a.failure(strings.TrimPrefix(r.URL.Path, w.prefix)); ok {
			if fail.first != nil {
				fail.first()
			}
			rw.WriteHeader(fail.status)
			if fail.message != "" {
				_ = json.NewEncoder(rw).Encode(map[string]string{"message": fail.message})
			}
			return
		}
		if fn := a.takeBefore(strings.TrimPrefix(r.URL.Path, w.prefix)); fn != nil {
			fn()
		}
		switch r.URL.Path {
		case "/api":
			_, _ = rw.Write(api)
		case w.prefix + "/system/status":
			_, _ = rw.Write(status)
		case w.prefix + "/queue/details":
			_ = json.NewEncoder(rw).Encode(a.queueBody())
		case w.prefix + "/episode":
			_ = json.NewEncoder(rw).Encode(a.episodesBody())
		case w.prefix + "/history/since":
			since, err := time.Parse(time.RFC3339, r.URL.Query().Get("date"))
			if err != nil {
				http.Error(rw, "bad date", http.StatusBadRequest)
				return
			}
			_ = json.NewEncoder(rw).Encode(a.historyBody(since))
		case w.prefix + commandsRead:
			_, _ = rw.Write([]byte("[]"))
		default:
			http.NotFound(rw, r)
		}
	})
	a.srv = httptest.NewServer(a.handler)
	t.Cleanup(func() { a.srv.Close() })
	if w.arr == "radarr" {
		c, err := radarr.New(a.srv.URL, masked.NewSecret("test-key"), radarr.WithMaxAttempts(1))
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(c.Close)
		a.reads = func() arrwatch.Arr { return arrwatch.Radarr(c, testBinding(t)) }
	} else {
		c, err := sonarr.New(a.srv.URL, masked.NewSecret("test-key"), sonarr.WithMaxAttempts(1))
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(c.Close)
		a.reads = func() arrwatch.Arr { return arrwatch.Sonarr(c, testBinding(t)) }
	}
	return a
}

// testBinding is a binding of a key on a fresh arr gate, each watch read's
// call; the fake arr is reached around its Wrap. Each tick reads on a fresh
// gate, so a failed tick is the read's own answer here and never the gate's
// cooling or key ladder, which the composition root's tests cover.
func testBinding(t *testing.T) *callgate.Binding {
	t.Helper()
	g, err := callgate.New(callgate.Config{Service: "sonarr", Classify: arrwalk.GateAnswer, Disables: noDisables{}, Logger: slog.New(slog.DiscardHandler)})
	if err != nil {
		t.Fatal(err)
	}
	return g.Bind(t.Context(), masked.NewSecret("test-key"))
}

// noDisables is a callgate.DisableStore that keeps no record.
type noDisables struct{}

func (noDisables) Disables(context.Context, string) ([]callgate.Record, error) { return nil, nil }

func (noDisables) PutDisable(context.Context, string, callgate.Record) error { return nil }

func (noDisables) DeleteDisable(context.Context, string, string) error { return nil }

func (noDisables) Hash(context.Context, masked.Secret) (string, error) { return "fingerprint", nil }

func (noDisables) Verify(context.Context, string, masked.Secret) (bool, error) { return false, nil }

// fail answers read with f until clear.
func (a *arrFake) fail(read string, f readFailure) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.failures[read] = f
}

func (a *arrFake) clear() {
	a.mu.Lock()
	defer a.mu.Unlock()
	clear(a.failures)
}

func (a *arrFake) failure(path string) (readFailure, bool) {
	a.mu.Lock()
	defer a.mu.Unlock()
	f, ok := a.failures[path]
	return f, ok
}

// onRead runs fn once, before the next answer to read.
func (a *arrFake) onRead(read string, fn func()) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.before[read] = fn
}

func (a *arrFake) takeBefore(path string) func() {
	a.mu.Lock()
	defer a.mu.Unlock()
	fn := a.before[path]
	delete(a.before, path)
	return fn
}

// historyReads is how many history reads the fake answered.
func (a *arrFake) historyReads() int {
	a.mu.Lock()
	defer a.mu.Unlock()
	return len(a.asked)
}

// down closes the fake's port, so every call is refused until up.
func (a *arrFake) down() { a.srv.Close() }

// up listens again on the port down closed.
func (a *arrFake) up(t *testing.T) {
	t.Helper()
	l, err := net.Listen("tcp", a.srv.Listener.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	a.srv = httptest.NewUnstartedServer(a.handler)
	a.srv.Listener = l
	a.srv.Start()
}

func readWire(t *testing.T, w arrWire, file string) []byte {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("testdata", "wires", w.name, file))
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func (a *arrFake) set(queue []download, history ...entry) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.queue, a.history = queue, history
}

func (a *arrFake) add(history ...entry) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.history = append(a.history, history...)
}

func (a *arrFake) list(queue ...download) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.queue = queue
}

func (a *arrFake) lastAsked() time.Time {
	a.mu.Lock()
	defer a.mu.Unlock()
	if len(a.asked) == 0 {
		return time.Time{}
	}
	return a.asked[len(a.asked)-1]
}

func (a *arrFake) queueBody() []map[string]any {
	a.mu.Lock()
	defer a.mu.Unlock()
	out := []map[string]any{}
	for _, q := range a.queue {
		row := map[string]any{
			"title": "release " + q.id, "downloadId": q.id, "downloadClient": "qBittorrent", "trackedDownloadState": q.state,
			"size": q.size, "statusMessages": []map[string]any{{"title": "release " + q.id, "messages": q.messages}},
		}
		switch a.w {
		case radarrWire:
			row["movieId"], row["sizeleft"] = movieItem, q.left
			out = append(out, row)
		case sonarr5Wire:
			row["seriesId"], row["episodeIds"], row["sizeLeft"] = seriesItem, q.episodes, q.left
			out = append(out, row)
		default:
			for _, ep := range q.episodes {
				perEpisode := map[string]any{"seriesId": seriesItem, "episodeId": ep, "sizeleft": q.left}
				maps.Copy(perEpisode, row)
				out = append(out, perEpisode)
			}
		}
	}
	return out
}

// episodesBody lists the series' episodes; episode id i+1 is a.episodes[i].
func (a *arrFake) episodesBody() []map[string]any {
	a.mu.Lock()
	defer a.mu.Unlock()
	out := []map[string]any{}
	for i, ep := range a.episodes {
		out = append(out, map[string]any{
			"id": i + 1, "seriesId": seriesItem, "seasonNumber": ep.Season, "episodeNumber": ep.Episode, "title": "Episode", "airDate": "2026-01-01",
		})
	}
	return out
}

func (a *arrFake) historyBody(since time.Time) []map[string]any {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.asked = append(a.asked, since)
	kept := slices.DeleteFunc(slices.Clone(a.history), func(e entry) bool { return e.date.Before(since) })
	slices.SortStableFunc(kept, func(x, y entry) int { return x.date.Compare(y.date) })
	out := []map[string]any{}
	for _, e := range kept {
		data := map[string]string{}
		if e.event == "grabbed" {
			data = map[string]string{"guid": e.guid, "indexer": "seadex-scout (Nyaa)", "nzbInfoUrl": e.infoURL, "releaseSource": cmp.Or(e.source, "Rss")}
		}
		if e.message != "" {
			data["message"] = e.message
		}
		row := map[string]any{
			"id": e.id, "date": e.date, "eventType": e.event, "downloadId": e.download, "sourceTitle": cmp.Or(e.title, "release "+e.download), "data": data,
		}
		if a.w == radarrWire {
			row["movieId"] = cmp.Or(e.item, movieItem)
		} else {
			row["seriesId"], row["episodeId"] = cmp.Or(e.item, seriesItem), e.episode
		}
		out = append(out, row)
	}
	return out
}

const movieItem = 300

// startWatch is a fixture on a fake clock that starts at at, before the
// arr's first read, and an arr fake of w.
func startWatch(t *testing.T, w arrWire, at time.Time) (*fixture, *arrFake) {
	t.Helper()
	f := &fixture{tb: t, path: filepath.Join(t.TempDir(), "seadex-scout.db"), feedItems: map[string]string{}}
	var mu sync.Mutex
	clock := at
	f.clock = func() time.Time { mu.Lock(); defer mu.Unlock(); return clock }
	f.advance = func(d time.Duration) time.Time { mu.Lock(); defer mu.Unlock(); clock = clock.Add(d); return clock }
	f.open()
	t.Cleanup(f.close)
	return f, newArrFake(t, w)
}

// watchFixture is startWatch with the arr's first read already made over
// an empty history, so the ticks after it are ordinary ticks.
func watchFixture(t *testing.T, w arrWire, at time.Time) (*fixture, *arrFake) {
	t.Helper()
	f, a := startWatch(t, w, at)
	f.tickAt(t, a, at)
	return f, a
}

// tickAt makes one watch tick of a at start, the clock's time.
func (f *fixture) tickAt(t *testing.T, a *arrFake, start time.Time) {
	t.Helper()
	if err := arrwatch.New(f.st, f.watch, f.clock).Tick(t.Context(), start, a.w.arr, a.reads(), func() {}); err != nil {
		t.Fatalf("tick at %s: %v", start, err)
	}
}

// watchTick advances the clock by d and ticks a.
func (f *fixture) watchTick(t *testing.T, a *arrFake, d time.Duration) time.Time {
	t.Helper()
	at := f.advance(d)
	f.tickAt(t, a, at)
	return at
}

// byDownload is the records holding download id, oldest first.
func (f *fixture) byDownload(id string) []grablog.Record {
	f.tb.Helper()
	var out []grablog.Record
	for _, rec := range f.all() {
		if rec.DownloadID == id {
			out = append(out, rec)
		}
	}
	slices.SortFunc(out, func(x, y grablog.Record) int { return cmp.Compare(x.ID, y.ID) })
	return out
}

// only is the one record holding download id.
func (f *fixture) only(t *testing.T, id string) grablog.Record {
	t.Helper()
	recs := f.byDownload(id)
	if len(recs) != 1 {
		t.Fatalf("download %s has %d records, want 1: %+v", id, len(recs), recs)
	}
	return recs[0]
}

func (f *fixture) backfill(t *testing.T, arr string) (arrwatch.Backfill, bool) {
	t.Helper()
	var b arrwatch.Backfill
	var found bool
	f.view(func(r *bolttable.ReadTx) (err error) { b, found, err = f.watch.Backfill(r, arr); return err })
	return b, found
}

// putCopy writes copy k of item into the view.
func (f *fixture) putCopy(t *testing.T, k view.Key, item int, j view.Judged) {
	t.Helper()
	err := f.st.Write(t.Context(), opTick, func(tx *store.Tx) error {
		_, err := f.copies.Put(tx, k, &view.Copy{Shape: view.ShapeJudged, Title: "Show", Item: item, Judged: j}, view.PutOptions{Now: f.clock()})
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
}

// grabbed is a grabbed history record of download for episode, read by the
// arr's own RSS.
func grabbed(id int, date time.Time, download string, episode int) entry {
	return entry{id: id, date: date, event: "grabbed", download: download, guid: "https://nyaa.si/view/" + download, episode: episode}
}

func importedEntry(id int, date time.Time, download string, episode int) entry {
	return entry{id: id, date: date, event: "downloadFolderImported", download: download, episode: episode}
}

func wantRecordState(t *testing.T, rec *grablog.Record, want grablog.State) {
	t.Helper()
	if got := grablog.StateOf(rec); got != want {
		t.Errorf("record %d is %s, want %s", rec.ID, got, want)
	}
}
