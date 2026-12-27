package main

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"testing"
	"time"

	"github.com/cplieger/animap/mapread"
	"github.com/cplieger/seadex-scout/internal/passes"
	"github.com/cplieger/seadex-scout/internal/seadex"
	"github.com/cplieger/seadex-scout/internal/settings"
	"github.com/cplieger/seadex-scout/internal/wire"
)

// The facts library: series 1 holds its best, series 2 an unlisted group's
// release, series 3 two unlisted groups' episodes of its two-episode entry,
// series 4 a release of an entry Sonarr's AniList ids exclude, and movie
// factsMovie a release of no SeaDex entry. factsNewEntry is SeaDex's entry
// no copy holds, listed after the first publish.
const (
	factsMovie    = 1001
	factsNewEntry = 5
)

// serveFactsLibrary points up at the facts library, with factsNewEntry
// listed when withNew is set.
func serveFactsLibrary(t harnessT, up *upstreamFakes, updated time.Time, withNew bool) {
	t.Helper()
	ids := []int{1, 2, 3, 4}
	if withNew {
		ids = append(ids, factsNewEntry)
	}
	entries := make([]seadex.Entry, 0, len(ids))
	for _, id := range ids {
		entries = append(entries, fixtureEntry(id, gib))
	}
	up.setCatalogue(updated, entries...)
	doc := fixtureDocument(append(slices.DeleteFunc(slices.Clone(ids), func(id int) bool { return id == 3 }), factsMovie))
	doc.Anime = append(doc.Anime, mapread.Anime{
		AniDBID: 3, TVDBID: 300, Last: mapread.Last{Regular: 2},
		Episodes: []mapread.Run{{Kind: mapread.Regular, Start: 1, End: 2}},
	})
	doc.Entries = append(doc.Entries, mapread.Entry{AniListID: 3, Parts: []mapread.Part{{AniDBID: 3, Kind: mapread.Regular}}})
	slices.SortFunc(doc.Anime, func(a, b mapread.Anime) int { return a.AniDBID - b.AniDBID })
	slices.SortFunc(doc.Entries, func(a, b mapread.Entry) int { return a.AniListID - b.AniListID })
	up.setMapping(t, doc)

	up.serveSonarrV5()
	held := func(id int, group string) fakeSeries {
		c := fixtureCopy{ID: id, Group: group, Size: gib}
		return fakeSeries{Title: c.title(), Files: []fakeFile{c.file()}, ID: id, TVDBID: id * 100}
	}
	excluded := held(4, bestGroup)
	excluded.AniListIDs = []int{998}
	up.setSeries(held(1, bestGroup), held(2, otherGroup), fakeSeries{
		Title: "Series 3", ID: 3, TVDBID: 300, Files: []fakeFile{
			{Path: "Series 3 - 01 [A].mkv", Group: "A", Season: 1, Episodes: []int{1}, Size: gib / 2},
			{Path: "Series 3 - 02 [B].mkv", Group: "B", Season: 1, Episodes: []int{2}, Size: gib / 2},
		},
	}, excluded)
	movie := fixtureCopy{ID: factsMovie, Group: otherGroup, Size: gib}
	file := movie.file()
	up.setMovies(fakeMovie{File: &file, Title: movie.title(), ID: factsMovie, TMDBID: factsMovie * 10})
}

// readAPI GETs target below the gate as c and decodes its 200 answer.
func (p *passHarness) readAPI(t *testing.T, c credential, target string, v any) {
	t.Helper()
	w := p.call(t, c, http.MethodGet, target, nil)
	if w.Code != http.StatusOK {
		t.Fatalf("GET %s = %d %s", target, w.Code, w.Body)
	}
	if err := json.Unmarshal(w.Body.Bytes(), v); err != nil {
		t.Fatalf("GET %s: %v", target, err)
	}
}

// passRows are the pass rows of GET /api/v1/activity, every page, newest first.
func (p *passHarness) passRows(t *testing.T, c credential) []wire.RunRow {
	t.Helper()
	var rows []wire.RunRow
	for target := "/api/v1/activity"; target != ""; {
		var page wire.Activity
		p.readAPI(t, c, target, &page)
		for _, r := range page.Items {
			if r.Kind == wire.ActivityPass && r.Run != nil {
				rows = append(rows, *r.Run)
			}
		}
		target = ""
		if page.NextCursor != "" {
			target = "/api/v1/activity?cursor=" + url.QueryEscape(page.NextCursor)
		}
	}
	return rows
}

// libraryCopies are every copy GET /api/v1/library answers, hidden ones
// included, every page.
func (p *passHarness) libraryCopies(t harnessT, c credential) []wire.LibraryCopy {
	t.Helper()
	var out []wire.LibraryCopy
	for _, query := range []string{"limit=200", "limit=200&hidden=1"} {
		for target := "/api/v1/library?" + query; target != ""; {
			page := decodeAnswer[wire.Library](t, "GET "+target, p.call(t, c, http.MethodGet, target, nil), http.StatusOK)
			out = append(out, page.Items...)
			target = ""
			if page.NextCursor != "" {
				target = "/api/v1/library?" + query + "&cursor=" + url.QueryEscape(page.NextCursor)
			}
		}
	}
	return out
}

func runRowOf(rows []wire.RunRow, id uint64) (wire.RunRow, bool) {
	i := slices.IndexFunc(rows, func(r wire.RunRow) bool { return r.ID == wire.PassID(id) })
	if i < 0 {
		return wire.RunRow{}, false
	}
	return rows[i], true
}

// copyByEntry indexes the library's copies by AniList id and arr.
func copyByEntry(copies []wire.LibraryCopy) map[string]wire.Copy {
	out := map[string]wire.Copy{}
	for _, lc := range copies {
		c := lc.Copy
		out[fmt.Sprintf("%d %s", c.ALID, c.Arr)] = c
	}
	return out
}

func component(h *wire.Health, id string) (wire.Component, bool) {
	i := slices.IndexFunc(h.Components, func(c wire.Component) bool { return c.ID == id })
	if i < 0 {
		return wire.Component{}, false
	}
	return h.Components[i], true
}

// TestMonitoringFacts drives the scenario behind each monitoring fact and
// reads it from the wire field that carries it, through the gated UI routes served below the gate. The facts
// read from /metrics, /healthz and the log are in
// tests/functional/monitoring_facts_test.go.
func TestMonitoringFacts(t *testing.T) {
	keys := harnessKeys
	keys.feedKey = "test-key"
	o := harnessOptions{feed: true, keys: &keys, expectedCallers: []settings.ExpectedCaller{
		{Arr: "sonarr", Route: settings.RouteDirect, EnvKey: true},
		{Arr: "radarr", Route: settings.RouteDirect, EnvKey: true},
	}}
	up := newUpstreamFakes(t)
	p := newPassHarness(t, up, o)
	owner := p.ownerSession(t, time.Now())
	serveFactsLibrary(t, up, p.clock.now(), false)
	first := p.runExecuted(t, passes.KindFull)
	fulls := []passes.Record{first}
	full := func() passes.Record {
		p.clock.advance(time.Hour)
		rec := p.runExecuted(t, passes.KindFull)
		fulls = append(fulls, rec)
		return rec
	}
	library := p.libraryCopies(t, owner)
	copies := copyByEntry(library)

	t.Run("the last check and the deadline it sets", func(t *testing.T) {
		var b wire.Bootstrap
		p.readAPI(t, owner, "/api/v1/bootstrap", &b)
		if b.DeadlineAt == nil || b.DeadlineAt.Before(first.At.Add(3*time.Hour)) {
			t.Errorf("deadline_at = %v, want at least 3 hours after the check that finished at %v", b.DeadlineAt, first.At)
		}
		rows := p.passRows(t, owner)
		if len(rows) == 0 || rows[0].ID != wire.PassID(first.ID) || !rows[0].Finished.Equal(first.At) {
			t.Errorf("newest pass row = %+v, want run %d finished at %v", rows, first.ID, first.At)
		}
	})

	t.Run("the last full check's time and outcome", func(t *testing.T) {
		row, ok := runRowOf(p.passRows(t, owner), first.ID)
		if !ok || row.Kind != wire.PassReconcile || row.Outcome != wire.RunOK || !row.Finished.Equal(first.At) {
			t.Errorf("the full check's row = %+v (found %v), want a reconcile, ok, finished at %v", row, ok, first.At)
		}
	})

	t.Run("the verdict counts, withheld and not_on_seadex included", func(t *testing.T) {
		want := map[string]wire.Verdict{
			"1 sonarr":                           wire.VerdictHaveBest,
			"2 sonarr":                           wire.VerdictHaveUnlisted,
			"4 sonarr":                           wire.VerdictWithheld,
			fmt.Sprintf("%d radarr", factsMovie): wire.VerdictNotOnSeaDex,
		}
		for k, v := range want {
			if got := copies[k].Verdict; got != v {
				t.Errorf("copy %s verdict = %q, want %q", k, got, v)
			}
		}
		if len(library) != 5 {
			t.Errorf("the library answers %d copies, want the fixture's 5", len(library))
		}
	})

	t.Run("the upgrades and their count", func(t *testing.T) {
		var got []string
		for k, c := range copies {
			if c.Action == wire.ActionBetterRelease || c.Action == wire.ActionNewerRevision {
				got = append(got, k)
			}
		}
		if !slices.Equal(got, []string{"2 sonarr"}) {
			t.Errorf("copies with an upgrade = %v, want [2 sonarr]", got)
		}
	})

	t.Run("the copies to check by hand", func(t *testing.T) {
		var got []string
		for k, c := range copies {
			if c.Action == wire.ActionMixedGroupManual || c.Action == wire.ActionUnverifiable {
				got = append(got, k)
			}
		}
		if !slices.Equal(got, []string{"3 sonarr"}) {
			t.Errorf("copies to check by hand = %v, want [3 sonarr]", got)
		}
	})

	t.Run("an upgrade's state_since survives a restart", func(t *testing.T) {
		since := copies["2 sonarr"].StateSince
		p.reopen(t, o)
		full()
		got := copyByEntry(p.libraryCopies(t, owner))["2 sonarr"]
		if got.Action != wire.ActionBetterRelease || since.IsZero() || !got.StateSince.Equal(since) {
			t.Errorf("after a restart and a full check: action %q, state_since %v; want better_release since %v", got.Action, got.StateSince, since)
		}
	})

	t.Run("a failed library read: its problem and the skip", func(t *testing.T) {
		up.failSonarrList(http.StatusInternalServerError, "database is locked")
		run := full()
		up.failSonarrList(0, "")
		var h wire.Health
		p.readAPI(t, owner, "/api/v1/health", &h)
		c, ok := component(&h, "arr:sonarr")
		if !ok || c.State != wire.HealthFailing || c.Reason != "walk_failed" || c.Episode == nil || c.Failure == nil {
			t.Fatalf("sonarr's component = %+v (found %v), want failing walk_failed with its open episode and failure", c, ok)
		}
		var d wire.HealthDetail
		p.readAPI(t, owner, "/api/v1/health/arr:sonarr", &d)
		if !slices.ContainsFunc(d.Episodes, func(e wire.ProblemEpisode) bool { return e.ID == c.Episode.ID && e.Ended == nil }) {
			t.Errorf("sonarr's episodes = %+v, want the open episode %d", d.Episodes, c.Episode.ID)
		}
		var a wire.Activity
		p.readAPI(t, owner, "/api/v1/activity", &a)
		if !slices.ContainsFunc(a.Items, func(r wire.ActivityRow) bool {
			return r.Kind == wire.ActivityProblem && r.Problem != nil && r.Problem.ID == c.Episode.ID
		}) {
			t.Errorf("the activity log does not list sonarr's problem episode %d", c.Episode.ID)
		}
		row, _ := runRowOf(p.passRows(t, owner), run.ID)
		if !slices.ContainsFunc(row.Skipped, func(s wire.SkippedArr) bool {
			return s.Arr == wire.ArrSonarr && s.Reason == "walk-failed" && s.Failure != nil
		}) {
			t.Errorf("the pass's row skipped %+v, want sonarr skipped walk-failed with its failure", row.Skipped)
		}
	})

	t.Run("an upstream outage, Degraded then Failing", func(t *testing.T) {
		up.failLists(http.StatusInternalServerError, 0, 0)
		defer up.failLists(0, 0, 0)
		var h wire.Health
		full()
		p.readAPI(t, owner, "/api/v1/health", &h)
		if c, _ := component(&h, "seadex"); c.State != wire.HealthDegraded {
			t.Errorf("after one failed catalogue fetch, seadex = %+v, want degraded", c)
		}
		full()
		p.readAPI(t, owner, "/api/v1/health", &h)
		if c, _ := component(&h, "seadex"); c.State != wire.HealthFailing || c.Condition != "seadex-catalogue-fetch-failing" || c.Episode == nil {
			t.Errorf("after two failed catalogue fetches, seadex = %+v, want failing seadex-catalogue-fetch-failing with its episode", c)
		}
	})

	t.Run("the degraded checks with their reasons", func(t *testing.T) {
		rows := p.passRows(t, owner)
		for _, rec := range fulls[2:] {
			row, ok := runRowOf(rows, rec.ID)
			if !ok || row.Outcome != wire.RunDegraded || len(row.Reasons) == 0 {
				t.Errorf("run %d's row = %+v (found %v), want degraded with its reasons", rec.ID, row, ok)
			}
		}
	})

	t.Run("each full check's duration", func(t *testing.T) {
		rows := p.passRows(t, owner)
		for _, rec := range fulls {
			row, ok := runRowOf(rows, rec.ID)
			if !ok || row.Kind != wire.PassReconcile || row.Started == nil || row.Finished == nil ||
				!row.Started.Equal(rec.Started) || !row.Finished.Equal(rec.At) || row.Finished.Before(*row.Started) {
				t.Errorf("run %d's row = %+v (found %v), want a reconcile started %v and finished %v", rec.ID, row, ok, rec.Started, rec.At)
			}
		}
	})

	t.Run("each full check's phase durations", func(t *testing.T) {
		rows := p.passRows(t, owner)
		order := passes.PipelineFull.Phases()
		for _, rec := range fulls {
			row, ok := runRowOf(rows, rec.ID)
			if !ok || len(row.PhaseDurations) == 0 || row.PhaseDurations[0].Phase != wire.PhaseStarted {
				t.Errorf("run %d's phase durations = %+v (found %v), want the full check's, from started on", rec.ID, row.PhaseDurations, ok)
				continue
			}
			var want []wire.PhaseDuration
			for _, d := range rec.PhaseDurations() {
				want = append(want, wire.PhaseDuration{Phase: wire.PassPhase(d.Phase), DurationMS: wire.Millis(d.Duration.Milliseconds())})
			}
			if !slices.Equal(row.PhaseDurations, want) {
				t.Errorf("run %d's phase durations = %+v, want the run's own %+v", rec.ID, row.PhaseDurations, want)
			}
			last, sum := -1, wire.Millis(0)
			for _, d := range row.PhaseDurations {
				i := slices.Index(order, passes.Phase(d.Phase))
				if i <= last || d.DurationMS < 0 {
					t.Errorf("run %d's phase %s at %d after %d, %d ms: want the full check's phases in their order", rec.ID, d.Phase, i, last, d.DurationMS)
				}
				last, sum = i, sum+d.DurationMS
			}
			if span := wire.Millis(rec.At.Sub(rec.Started).Milliseconds()); sum > span {
				t.Errorf("run %d's phases sum to %d ms, more than its %d ms", rec.ID, sum, span)
			}
		}
	})

	t.Run("the releases the feed serves and its generation", func(t *testing.T) {
		var before wire.Feed
		p.readAPI(t, owner, "/api/v1/feed", &before)
		serveFactsLibrary(t, up, p.clock.now().Add(time.Hour), true)
		full()
		var f wire.Feed
		p.readAPI(t, owner, "/api/v1/feed", &f)
		var r wire.Releases
		p.readAPI(t, owner, "/api/v1/releases", &r)
		var served wire.Count
		for _, s := range f.Scopes {
			served += s.Served
		}
		if f.Generation <= before.Generation || served == 0 || r.Total != int64(served) {
			t.Errorf("feed generation %d (was %d), %d served; releases total %d; want a newer generation serving what /api/v1/releases lists", f.Generation, before.Generation, served, r.Total)
		}
		if !slices.ContainsFunc(r.Items, func(i wire.ReleaseItem) bool { return i.ALID == factsNewEntry }) {
			t.Errorf("releases %+v, want the new entry %d's release", r.Items, factsNewEntry)
		}
	})

	t.Run("AnimeBytes not set up", func(t *testing.T) {
		var f wire.Feed
		p.readAPI(t, owner, "/api/v1/feed", &f)
		want := []wire.FeedScope{{Scope: "nyaa", Configured: true}, {Scope: "ab"}}
		for _, w := range want {
			i := slices.IndexFunc(f.Scopes, func(s wire.FeedScope) bool { return s.Scope == w.Scope })
			if i < 0 || f.Scopes[i].Configured != w.Configured {
				t.Errorf("feed scopes = %+v, want %s configured %v", f.Scopes, w.Scope, w.Configured)
			}
		}
	})

	t.Run("each expected caller's last read, a search included", func(t *testing.T) {
		torznab := func(target string) time.Time {
			t.Helper()
			at := p.clock.now()
			w := httptest.NewRecorder()
			p.c.server.Handler().ServeHTTP(w, httptest.NewRequest(http.MethodGet, "http://192.0.2.10:9118"+target, nil))
			if w.Code != http.StatusOK {
				t.Fatalf("GET %s = %d %s", target, w.Code, w.Body)
			}
			return at
		}
		// The sink observes at most once a minute, so every read is buffered
		// before it runs and its first flush observes them together. Sonarr's
		// second read, 10 minutes after its first, proves its RSS sync.
		torznab(sonarrIndexerTest)
		p.clock.advance(10 * time.Minute)
		tvAt := torznab(sonarrIndexerTest)
		moviesAt := torznab("/nyaa/api?t=movie&q=Movie&cat=2000&apikey=test-key")
		ctx, stop := context.WithCancel(t.Context())
		done := make(chan struct{})
		go func() {
			defer close(done)
			if err := p.c.indexer.sink.Run(ctx, func() {}); err != nil {
				t.Errorf("sink run: %v", err)
			}
		}()
		defer func() { stop(); <-done }()

		read := func(d *wire.IndexerDetail, arr wire.Arr) *time.Time {
			i := slices.IndexFunc(d.Callers, func(c wire.IndexerCaller) bool { return c.Arr == arr })
			if i < 0 {
				return nil
			}
			return d.Callers[i].LastRead
		}
		var d wire.HealthDetail
		for deadline := time.Now().Add(15 * time.Second); ; time.Sleep(200 * time.Millisecond) {
			p.readAPI(t, owner, "/api/v1/health/indexer", &d)
			if d.Indexer != nil && read(d.Indexer, wire.ArrSonarr) != nil && read(d.Indexer, wire.ArrRadarr) != nil {
				break
			}
			if time.Now().After(deadline) {
				t.Fatalf("the expected callers have no last reads within 15 s: %+v", d.Indexer)
			}
		}
		for _, c := range []struct {
			arr   wire.Arr
			at    time.Time
			state string
		}{{wire.ArrSonarr, tvAt, "ok"}, {wire.ArrRadarr, moviesAt, "read_once"}} {
			if got := read(d.Indexer, c.arr); !got.Equal(c.at.Truncate(time.Millisecond)) {
				t.Errorf("%s's last read = %v, want its request's time %v", c.arr, got, c.at)
			}
			i := slices.IndexFunc(d.Indexer.Callers, func(e wire.IndexerCaller) bool { return e.Arr == c.arr })
			if got := d.Indexer.Callers[i].State; got != c.state {
				t.Errorf("%s's expectation is %q, want %q", c.arr, got, c.state)
			}
		}
		for _, class := range []string{"tv", "movies"} {
			if !slices.ContainsFunc(d.Indexer.Pairs, func(pr wire.IndexerPair) bool { return pr.Class == class && !pr.LastRead.IsZero() }) {
				t.Errorf("pairs = %+v, want the %s pair with its last read", d.Indexer.Pairs, class)
			}
		}
	})
}
