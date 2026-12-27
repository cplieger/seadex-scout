package main

import (
	"bufio"
	"context"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/cplieger/seadex-scout/internal/settings"
	"github.com/cplieger/seadex-scout/internal/telemetry"
	"github.com/cplieger/seadex-scout/internal/wire"
)

// unreadFeed is a daemon composed in a synctest bubble with both arrs
// enabled and the Nyaa feed over the in-memory Prowlarr, whose expected
// callers the owner records through the routes, and whose request sink
// runs until the test ends.
type unreadFeed struct {
	p    *passHarness
	keys map[wire.Arr]wire.FeedKeyCreated
}

// newUnreadFeed creates a feed key per arr in arrs and saves each arr as an
// expected caller reading directly with its own key.
func newUnreadFeed(t *testing.T, arrs ...wire.Arr) *unreadFeed {
	t.Helper()
	// Port 1 refuses at once, so the start's arr reports never wait.
	o := harnessOptions{inBubble: true, seed: []settings.Part{
		&settings.Connections{
			Sonarr: settings.Arr{Enabled: true, URL: "http://127.0.0.1:1"},
			Radarr: settings.Arr{Enabled: true, URL: "http://127.0.0.1:1"},
		},
		&settings.Indexer{NyaaTorznabURL: "http://" + memoryProwlarr + "/1/api"},
	}}
	f := &unreadFeed{p: openPassHarness(t, t.TempDir(), newMemoryFakes(t), o), keys: map[wire.Arr]wire.FeedKeyCreated{}}
	owner := f.owner(t)
	var callers []wire.ExpectedCaller
	for _, arr := range arrs {
		w := f.p.call(t, owner, http.MethodPost, "/api/v1/feed/keys", nameBody(strings.ToUpper(string(arr[:1]))+string(arr[1:])))
		k := decodeAnswer[wire.FeedKeyCreated](t, "create "+string(arr)+"'s key", w, http.StatusCreated)
		f.keys[arr] = k
		callers = append(callers, wire.ExpectedCaller{Arr: arr, Route: settings.RouteDirect, KeyID: wire.FeedKeyRef(k.ID)})
	}
	before := f.p.getPart(t, owner, settings.PartIndexer)
	x := indexerSave(before.Indexer)
	x.ExpectedCallers = callers
	w := f.p.putVersioned(t, owner, "/api/v1/settings/indexer", uint64(before.Version), partBody(t, settings.PartIndexer, x))
	decodeAnswer[wire.SettingsSaved](t, "save the expected callers", w, http.StatusOK)

	ctx, stop := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		defer close(done)
		if err := f.p.c.indexer.sink.Run(ctx, func() {}); err != nil {
			t.Errorf("sink run: %v", err)
		}
	}()
	t.Cleanup(func() { stop(); <-done })
	return f
}

// owner is a fresh session of the owner's, which outlives no idle timeout.
func (f *unreadFeed) owner(t *testing.T) credential {
	t.Helper()
	return f.p.ownerSession(t, time.Now())
}

// read sends one RSS read in the shape of the arr's indexer test with its
// key and the arr's categories, then waits past the next observation.
func (f *unreadFeed) read(t *testing.T, arr wire.Arr) {
	t.Helper()
	cat := "5000,5070"
	if arr == wire.ArrRadarr {
		cat = "2000"
	}
	w := httptest.NewRecorder()
	r := httptest.NewRequestWithContext(t.Context(), http.MethodGet,
		"http://192.0.2.10:9118/nyaa/api?t=search&cat="+cat+"&extended=1&offset=0&limit=100&apikey="+f.keys[arr].Key, nil)
	f.p.c.server.Handler().ServeHTTP(w, r)
	if w.Code != http.StatusOK {
		t.Fatalf("%s's read = %d %s, want 200", arr, w.Code, w.Body)
	}
	f.settle()
}

// settle waits past the next flush and observation.
func (f *unreadFeed) settle() {
	time.Sleep(time.Minute + 2*telemetry.FlushInterval)
	synctest.Wait()
}

// listener is the indexer listener's component and each expected caller's
// state.
func (f *unreadFeed) listener(t *testing.T) (wire.Component, map[wire.Arr]string) {
	t.Helper()
	var d wire.HealthDetail
	f.p.readAPI(t, f.owner(t), "/api/v1/health/indexer", &d)
	states := map[wire.Arr]string{}
	if d.Indexer != nil {
		for _, c := range d.Indexer.Callers {
			states[c.Arr] = c.State
		}
	}
	return d.Component, states
}

func (f *unreadFeed) want(t *testing.T, when string, state wire.HealthState, reason string, callers map[wire.Arr]string) {
	t.Helper()
	c, got := f.listener(t)
	if c.State != state || c.Reason != reason {
		t.Errorf("%s: the indexer listener is %s %q, want %s %q", when, c.State, c.Reason, state, reason)
	}
	for arr, s := range callers {
		if got[arr] != s {
			t.Errorf("%s: %s's expectation is %q, want %q", when, arr, got[arr], s)
		}
	}
}

// feedProblems lists each feed series of /metrics at 1 as
// "condition caller", sorted.
func (f *unreadFeed) feedProblems(t *testing.T) []string {
	t.Helper()
	w := httptest.NewRecorder()
	f.p.c.metrics.Handler().ServeHTTP(w, httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/metrics", nil))
	var out []string
	sc := bufio.NewScanner(w.Body)
	for sc.Scan() {
		line := sc.Text()
		if !strings.HasPrefix(line, "seadex_scout_problem_active{") || !strings.Contains(line, `class="feed"`) || !strings.HasSuffix(line, "} 1") {
			continue
		}
		out = append(out, labelOf(line, "condition")+" "+labelOf(line, "caller"))
	}
	slices.Sort(out)
	return out
}

func labelOf(line, name string) string {
	_, rest, ok := strings.Cut(line, name+`="`)
	if !ok {
		return ""
	}
	v, _, _ := strings.Cut(rest, `"`)
	return v
}

func (f *unreadFeed) wantProblems(t *testing.T, when string, want ...string) {
	t.Helper()
	if got := f.feedProblems(t); !slices.Equal(got, want) {
		t.Errorf("%s: feed series at 1 = %v, want %v", when, got, want)
	}
}

// TestFeedNobodyReads is the Go half of the flow "a feed nobody reads",
// through the routes and the composed sink: expected callers wait a day,
// then go Failing with their problem_active series at 1; a read in the
// shape of an indexer test leaves its caller Failing as read once, a second
// read 15 minutes later turns it OK.
func TestFeedNobodyReads(t *testing.T) {
	t.Run("Sonarr and Radarr never read, then Sonarr reads twice", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			f := newUnreadFeed(t, wire.ArrSonarr, wire.ArrRadarr)
			recorded := time.Now()
			f.settle()
			f.want(t, "a minute after setup", wire.HealthUnknown, "", map[wire.Arr]string{wire.ArrSonarr: "waiting", wire.ArrRadarr: "waiting"})
			f.wantProblems(t, "a minute after setup")

			time.Sleep(time.Until(recorded.Add(24 * time.Hour)))
			f.settle()
			f.want(t, "24 hours after setup", wire.HealthFailing, "caller_not_read", map[wire.Arr]string{wire.ArrSonarr: "not_read", wire.ArrRadarr: "not_read"})
			f.wantProblems(t, "24 hours after setup", "caller_not_read Radarr/movies", "caller_not_read Sonarr/tv")

			f.read(t, wire.ArrSonarr)
			f.want(t, "after Sonarr's indexer test", wire.HealthFailing, "caller_not_read", map[wire.Arr]string{wire.ArrSonarr: "read_once_only", wire.ArrRadarr: "not_read"})
			f.wantProblems(t, "after Sonarr's indexer test", "caller_not_read Radarr/movies", "caller_read_once Sonarr/tv")

			time.Sleep(15 * time.Minute)
			f.read(t, wire.ArrSonarr)
			f.want(t, "after Sonarr's second read", wire.HealthFailing, "caller_not_read", map[wire.Arr]string{wire.ArrSonarr: "ok", wire.ArrRadarr: "not_read"})
			f.wantProblems(t, "after Sonarr's second read", "caller_not_read Radarr/movies")
		})
	})

	t.Run("Sonarr reads once in the first hour and never again", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			f := newUnreadFeed(t, wire.ArrSonarr)
			recorded := time.Now()
			time.Sleep(30 * time.Minute)
			f.read(t, wire.ArrSonarr)
			f.want(t, "after the one read", wire.HealthUnknown, "", map[wire.Arr]string{wire.ArrSonarr: "read_once"})
			f.wantProblems(t, "after the one read")

			time.Sleep(time.Until(recorded.Add(24 * time.Hour)))
			f.settle()
			f.want(t, "24 hours after setup", wire.HealthFailing, "caller_read_once", map[wire.Arr]string{wire.ArrSonarr: "read_once_only"})
			f.wantProblems(t, "24 hours after setup", "caller_read_once Sonarr/tv")
		})
	})
}
