package arrwatch_test

import (
	"cmp"
	"context"
	"encoding/json"
	"log/slog"
	"maps"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/cplieger/arrapi/v4/radarr"
	"github.com/cplieger/arrapi/v4/sonarr"
	"github.com/cplieger/go/callgate"
	"github.com/cplieger/go/core/masked"
	"github.com/cplieger/seadex-scout/internal/arrwalk"
	"github.com/cplieger/seadex-scout/internal/arrwatch"
	"github.com/cplieger/seadex-scout/internal/view"
)

// arrWire is one arr API a fake answers in. Sonarr 4 lists a download once
// for each episode, with sizeleft; Sonarr 5 once, with episodeIds and
// sizeLeft; Radarr names a movie.
type arrWire struct{ arr, app, version, api string }

var (
	sonarr4Wire = arrWire{arr: "sonarr", app: "Sonarr", version: "4.0.20.3014", api: "v3"}
	sonarr5Wire = arrWire{arr: "sonarr", app: "Sonarr", version: "5.0.0.2941", api: "v5"}
	radarrWire  = arrWire{arr: "radarr", app: "Radarr", version: "6.4.4.10685", api: "v3"}
)

const (
	seriesItem = 100
	movieItem  = 300
)

// The reads a failure is set for, by the path under the wire's prefix.
const (
	queueRead    = "/queue/details"
	historyRead  = "/history/since"
	seriesRead   = "/history/series"
	movieRead    = "/history/movie"
	episodesRead = "/episode"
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
	message  string
	id       int
	episode  int
	// item is the film a Radarr record names, movieItem when 0.
	item int
}

func grabbed(id int, date time.Time, download string, episode int) entry {
	return entry{id: id, date: date, event: "grabbed", download: download, episode: episode}
}

func imported(id int, date time.Time, download string, episode int) entry {
	return entry{id: id, date: date, event: "downloadFolderImported", download: download, episode: episode}
}

// readFailure is an answer an arr read fails with: status, with the arr's
// JSON error body when message is set.
type readFailure struct {
	message string
	status  int
}

// arrFake answers an arr client in its wire from a queue and a history the
// test sets, and counts its reads by path. on is the watch's reads of it
// through a gate's binding, client those through a fresh gate, so a failed
// tick is the read's own answer and never the gate's cooling.
type arrFake struct {
	srv      *httptest.Server
	on       func(*callgate.Binding) arrwatch.Arr
	failures map[string]readFailure
	read     map[string]int
	asked    time.Time
	w        arrWire
	queue    []download
	history  []entry
	episodes []view.Episode
	mu       sync.Mutex
}

func newArrFake(t *testing.T, w arrWire) *arrFake {
	t.Helper()
	a := &arrFake{w: w, failures: map[string]readFailure{}, read: map[string]int{}}
	a.srv = httptest.NewServer(a)
	t.Cleanup(a.srv.Close)
	if w == radarrWire {
		c, err := radarr.New(a.srv.URL, masked.NewSecret("test-key"), radarr.WithMaxAttempts(1))
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(c.Close)
		a.on = func(b *callgate.Binding) arrwatch.Arr { return arrwatch.Radarr(c, b) }
	} else {
		c, err := sonarr.New(a.srv.URL, masked.NewSecret("test-key"), sonarr.WithMaxAttempts(1))
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(c.Close)
		a.on = func(b *callgate.Binding) arrwatch.Arr { return arrwatch.Sonarr(c, b) }
	}
	return a
}

func (a *arrFake) client(t *testing.T) arrwatch.Arr { return a.on(testBinding(t)) }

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

func (a *arrFake) ServeHTTP(rw http.ResponseWriter, r *http.Request) {
	a.mu.Lock()
	defer a.mu.Unlock()
	rw.Header().Set("X-Application-Version", a.w.version)
	rw.Header().Set("Content-Type", "application/json")
	path := strings.TrimPrefix(r.URL.Path, "/api/"+a.w.api)
	a.read[path]++
	if fail, ok := a.failures[path]; ok {
		rw.WriteHeader(fail.status)
		if fail.message != "" {
			_ = json.NewEncoder(rw).Encode(map[string]string{"message": fail.message})
		}
		return
	}
	var body any
	switch path {
	case "/api":
		body = map[string]any{"current": a.w.api, "deprecated": []string{}}
	case "/system/status":
		body = map[string]any{"appName": a.w.app, "version": a.w.version}
	case queueRead:
		body = a.queueBody()
	case episodesRead:
		body = a.episodesBody()
	case seriesRead, movieRead:
		body = a.historyBody(time.Time{})
	case historyRead:
		since, err := time.Parse(time.RFC3339, r.URL.Query().Get("date"))
		if err != nil {
			http.Error(rw, "bad date", http.StatusBadRequest)
			return
		}
		a.asked = since
		body = a.historyBody(since)
	default:
		http.NotFound(rw, r)
		return
	}
	_ = json.NewEncoder(rw).Encode(body)
}

func (a *arrFake) set(queue []download, history ...entry) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.queue, a.history = queue, history
}

func (a *arrFake) fail(read string, f readFailure) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.failures[read] = f
}

func (a *arrFake) mend() {
	a.mu.Lock()
	defer a.mu.Unlock()
	clear(a.failures)
}

// reads is how many times path was asked for.
func (a *arrFake) reads(path string) int {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.read[path]
}

func (a *arrFake) queueBody() []map[string]any {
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
	out := []map[string]any{}
	for i, ep := range a.episodes {
		out = append(out, map[string]any{
			"id": i + 1, "seriesId": seriesItem, "seasonNumber": ep.Season, "episodeNumber": ep.Episode, "title": "Episode", "airDate": "2026-01-01",
		})
	}
	return out
}

func (a *arrFake) historyBody(since time.Time) []map[string]any {
	kept := slices.DeleteFunc(slices.Clone(a.history), func(e entry) bool { return e.date.Before(since) })
	slices.SortStableFunc(kept, func(x, y entry) int { return x.date.Compare(y.date) })
	out := []map[string]any{}
	for _, e := range kept {
		data := map[string]string{}
		if e.event == "grabbed" {
			data = map[string]string{"guid": "guid-" + e.download, "indexer": "seadex-scout (Nyaa)", "nzbInfoUrl": "https://nyaa.si/view/" + e.download, "releaseSource": "Rss"}
		}
		if e.message != "" {
			data["message"] = e.message
		}
		row := map[string]any{"id": e.id, "date": e.date, "eventType": e.event, "downloadId": e.download, "sourceTitle": "release " + e.download, "data": data}
		if a.w == radarrWire {
			row["movieId"] = cmp.Or(e.item, movieItem)
		} else {
			row["seriesId"], row["episodeId"] = seriesItem, e.episode
		}
		out = append(out, row)
	}
	return out
}
