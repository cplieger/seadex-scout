package indexer

import (
	"context"
	"io"
	"log/slog"
	"maps"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/cplieger/seadex-scout/internal/classify"
	"github.com/cplieger/seadex-scout/internal/release"
	"github.com/cplieger/seadex-scout/internal/seadex"
)

// TestMain replaces the two waits that are politeness toward others rather
// than logic: the pause between questions and the retry backoff. No test
// measures elapsed time, and none runs in parallel.
func TestMain(m *testing.M) {
	askWait = func(ctx context.Context, _ time.Duration) error { return ctx.Err() }
	upstreamBaseDelay = time.Millisecond
	os.Exit(m.Run())
}

// torznabItem is one search result with its tracker page.
func torznabItem(title, pageURL string) string {
	return `<item><title>` + title + `</title><guid>` + pageURL + `</guid><comments>` + pageURL + `</comments>` +
		`<enclosure url="http://prowlarr:9696/1/download?link=abc" length="1" type="application/x-bittorrent"/></item>`
}

// torznabBody wraps items in the Torznab RSS envelope.
func torznabBody(items ...string) string {
	return `<?xml version="1.0" encoding="UTF-8"?><rss version="2.0" xmlns:torznab="http://torznab.com/schemas/2015/feed"><channel>` +
		strings.Join(items, "") + `</channel></rss>`
}

// askedTracker is a Nyaa upstream that answers every query with reply and
// notes what was asked.
type askedTracker struct {
	reply   func(rw http.ResponseWriter, r *http.Request)
	queries []string
}

func (a *askedTracker) ServeHTTP(rw http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	a.queries = append(a.queries, strings.TrimSpace(q.Get("t")+" "+q.Get("q")+" "+q.Get("season")))
	a.reply(rw, r)
}

func replying(items ...string) func(http.ResponseWriter, *http.Request) {
	return func(rw http.ResponseWriter, r *http.Request) {
		rw.Header().Set("Content-Type", "application/rss+xml")
		_, _ = io.WriteString(rw, strings.ReplaceAll(torznabBody(items...), "http://prowlarr:9696", "http://"+r.Host))
	}
}

// askSetup is a writer over an empty feed that asks tracker, with its clock
// one day further at every pass of the returned function, which gives the
// stored feed.
func askSetup(t *testing.T, tracker *askedTracker) func(kind Pass, torrents ...seadex.Torrent) snapshot {
	t.Helper()
	srv := httptest.NewServer(tracker)
	t.Cleanup(srv.Close)
	path := filepath.Join(t.TempDir(), "feed.json")
	seedEmptyFeed(t, path)
	w := NewFeedWriter(&FeedWriterConfig{Path: path, NyaaTorznabURL: srv.URL}, nil, srv.Client())
	now := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	w.now = func() time.Time { return now }
	info := FeedInfo{Entry: func(int) EntryInfo {
		return EntryInfo{Title: "Show", TvdbID: routedTvdbID, Kind: KindSeries, Season: 1, SeasonKnown: true}
	}}
	return func(kind Pass, torrents ...seadex.Torrent) snapshot {
		t.Helper()
		if err := w.Rebuild(t.Context(), []seadex.Entry{{AniListID: 7, Torrents: torrents}}, info, kind); err != nil {
			t.Fatalf("Rebuild: %v", err)
		}
		now = now.Add(24 * time.Hour)
		return readSnapshotFile(t, path)
	}
}

// askTorrent is a two-episode pack on Nyaa page id whose names carry flags.
func askTorrent(id, flags string) seadex.Torrent {
	return seadex.Torrent{
		Tracker: "Nyaa", URL: "https://nyaa.si/view/" + id, InfoHash: strings.Repeat(id[:1], 40), ReleaseGroup: "G",
		Files: []seadex.File{{Length: 1 << 30, Name: "Show - S01E01" + flags + ".mkv"}, {Length: 1 << 30, Name: "Show - S01E02" + flags + ".mkv"}},
	}
}

// TestATrackerGivesFactsNeverWords: only the release whose file names are
// silent is asked for, its title takes the quality alone, and a found
// release is not asked for again.
func TestATrackerGivesFactsNeverWords(t *testing.T) {
	tracker := &askedTracker{reply: replying(
		torznabItem("[G] Another Name S03 (BD Remux 1080p)", "https://nyaa.si/view/11"),
		torznabItem("[H] Show S01 (WEB-DL 720p)", "https://nyaa.si/view/12"),
	)}
	pass := askSetup(t, tracker)
	silent, stated := askTorrent("11", ""), askTorrent("22", " [BD 1080p]")
	for i, kind := range []Pass{FullPass, QuickPass, FullPass} {
		snap := pass(kind, silent, stated)
		if got := journalItemForKey(t, snap.NyaaFeed, "nyaa:11").Title; got != "Show S01 1080p BluRay Remux [G]" {
			t.Errorf("pass %d: title = %q", i, got)
		}
		if want := (trackerAnswer{Quality: "1080p BluRay Remux", Asked: askTries}); snap.Answers["nyaa:11"] != want || len(snap.Answers) != 1 {
			t.Errorf("pass %d: answers = %+v, want only %+v", i, snap.Answers, want)
		}
	}
	if !slices.Equal(tracker.queries, []string{"tvsearch Show 1"}) {
		t.Errorf("queries = %q, want one", tracker.queries)
	}
	if snap := pass(FullPass, stated); len(snap.Answers) != 0 {
		t.Errorf("answers after SeaDex dropped the release = %+v, want none", snap.Answers)
	}
}

// TestAskingStopsAfterItsTries: a release the tracker does not list, or one
// whose query it garbles, is asked for askTries times; a tracker that is down
// costs no try. A quick pass asks nothing.
func TestAskingStopsAfterItsTries(t *testing.T) {
	for name, tc := range map[string]struct {
		reply func(http.ResponseWriter, *http.Request)
		asked int
	}{
		"not listed": {replying(torznabItem("[G] Show (BD 1080p)", "https://nyaa.si/view/999")), askTries},
		"garbled":    {func(rw http.ResponseWriter, _ *http.Request) { _, _ = io.WriteString(rw, "<html>") }, askTries},
		"down":       {func(rw http.ResponseWriter, _ *http.Request) { rw.WriteHeader(http.StatusUnauthorized) }, 0},
	} {
		t.Run(name, func(t *testing.T) {
			tracker := &askedTracker{reply: tc.reply}
			pass := askSetup(t, tracker)
			silent := askTorrent("11", "")
			pass(QuickPass, silent)
			if len(tracker.queries) != 0 {
				t.Errorf("a quick pass asked %q", tracker.queries)
			}
			var snap snapshot
			for range askTries + 1 {
				snap = pass(FullPass, silent)
			}
			if got := snap.Answers["nyaa:11"]; got.Asked != tc.asked || got.Quality != "" {
				t.Errorf("answer = %+v, want %d tries and no quality", got, tc.asked)
			}
			if got := journalItemForKey(t, snap.NyaaFeed, "nyaa:11").Title; got != "Show S01 [G]" {
				t.Errorf("title = %q, want it served without the flags", got)
			}
			if name == "not listed" && len(tracker.queries) != askTries {
				t.Errorf("%d queries, want %d", len(tracker.queries), askTries)
			}
		})
	}
}

// TestAskingIsBounded: one pass sends at most askQueries queries, and the
// releases asked least come first in the next.
func TestAskingIsBounded(t *testing.T) {
	tracker := &askedTracker{reply: replying()}
	srv := httptest.NewServer(tracker)
	t.Cleanup(srv.Close)
	a := asker{log: slog.New(slog.DiscardHandler), upstreams: wireUpstreams(srv.Client(), nil, UpstreamConfig{NyaaTorznabURL: srv.URL})}
	var qs []question
	for id := range askQueries + 5 {
		qs = append(qs, question{key: "nyaa:" + string(rune('a'+id)), scope: upstreamNyaa, alID: id + 1})
	}
	answers := map[string]trackerAnswer{}
	stats := a.ask(t.Context(), qs, answers, func(int) EntryInfo { return EntryInfo{Title: "Show"} })
	if stats.queries != askQueries || len(tracker.queries) != askQueries || len(answers) != askQueries || stats.open != len(qs) {
		t.Errorf("stats %+v with %d queries and %d tries, want %d of each and all open", stats, len(tracker.queries), len(answers), askQueries)
	}
}

// TestOneBadShowDoesNotStopTheOthers: a tracker is given up after
// askFailures shows it fails on, not after the first.
func TestOneBadShowDoesNotStopTheOthers(t *testing.T) {
	good := replying(torznabItem("[G] Show (BD 1080p)", "https://nyaa.si/view/9"))
	for bad, want := range map[int]string{askFailures - 1: "1080p BluRay", askFailures: ""} {
		tracker := &askedTracker{}
		tracker.reply = func(rw http.ResponseWriter, r *http.Request) {
			if r.URL.Query().Get("q") == "Bad" {
				rw.WriteHeader(http.StatusBadRequest)
				return
			}
			good(rw, r)
		}
		srv := httptest.NewServer(tracker)
		t.Cleanup(srv.Close)
		a := asker{log: slog.New(slog.DiscardHandler), upstreams: wireUpstreams(srv.Client(), nil, UpstreamConfig{NyaaTorznabURL: srv.URL})}
		var qs []question
		for id := range bad {
			qs = append(qs, question{key: "nyaa:bad" + string(rune('a'+id)), scope: upstreamNyaa, alID: id + 1})
		}
		qs = append(qs, question{key: "nyaa:9", scope: upstreamNyaa, alID: 99})
		answers := map[string]trackerAnswer{}
		a.ask(t.Context(), qs, answers, func(id int) EntryInfo {
			if id == 99 {
				return EntryInfo{Title: "Show"}
			}
			return EntryInfo{Title: "Bad"}
		})
		if got := answers["nyaa:9"].Quality; got != want || answers["nyaa:bada"].Asked != 1 {
			t.Errorf("after %d bad shows: quality %q, answers %+v, want %q and a try for each bad one", bad, got, answers, want)
		}
	}
}

func TestAResultNamesARelease(t *testing.T) {
	const page, other = "https://nyaa.si/view/11", "https://nyaa.si/view/12"
	hash, otherHash := strings.Repeat("a", 40), strings.Repeat("b", 40)
	for name, tc := range map[string]struct {
		it   item
		want bool
	}{
		"its page":               {item{InfoURL: page}, true},
		"its page as the GUID":   {item{GUID: page, InfoHash: hash}, true},
		"its hash alone":         {item{InfoHash: hash}, true},
		"another page":           {item{InfoURL: other, InfoHash: hash}, false},
		"its page, another hash": {item{InfoURL: page, InfoHash: otherHash}, false},
		"two pages":              {item{InfoURL: page, GUID: other}, false},
		"nothing":                {item{Title: "Show"}, false},
	} {
		q := question{key: "nyaa:11", hash: hash}
		if got := q.names(&tc.it); got != tc.want {
			t.Errorf("%s: names = %v, want %v", name, got, tc.want)
		}
	}
	if q := (question{key: "nyaa:11"}); q.names(&item{}) {
		t.Error("a release without a hash was named by a result without one")
	}
}

func TestSearchNames(t *testing.T) {
	for title, want := range map[string][]string{
		"":                {},
		"Show":            {"Show"},
		" A (B) (2024) ":  {"A (B) (2024)", "A (B)", "A"},
		"A (B (C))":       {"A (B (C))", "A"},
		"(500) Days":      {"(500) Days"},
		"(Whole)":         {"(Whole)"},
		"Unbalanced B)":   {"Unbalanced B)"},
		"A (B) and more ": {"A (B) and more"},
	} {
		if got := searchNames(title); !slices.Equal(got, want) {
			t.Errorf("searchNames(%q) = %q, want %q", title, got, want)
		}
	}
}

// TestStoredAnswersAreSpelledAnew: text no pass writes never reaches a title.
func TestStoredAnswersAreSpelledAnew(t *testing.T) {
	got := validAnswers(map[string]trackerAnswer{
		"nyaa:1": {Quality: "Show S03 1080p BluRay by someone", Asked: 9},
		"nyaa:2": {Quality: "nonsense", Asked: 1},
		"nyaa:3": {Quality: "1080p"},
		"nyaa:4": {Quality: strings.Repeat("x", maxPersistedFieldBytes+1), Asked: 1},
	})
	want := map[string]trackerAnswer{"nyaa:1": {Quality: "1080p BluRay", Asked: askTries}, "nyaa:2": {Asked: 1}}
	if !maps.Equal(got, want) {
		t.Errorf("validAnswers = %+v, want %+v", got, want)
	}
}

// TestQualityTextReadsBack: every quality is read back as it was spelled.
func TestQualityTextReadsBack(t *testing.T) {
	for source := range sonarrSourceTokens {
		for _, remux := range []bool{false, true} {
			q := classify.Quality{Resolution: "1080p", Source: source, Remux: remux}
			if got := classify.TitleQuality([]string{qualityText(q)}); got != q {
				t.Errorf("%q reads as %+v, want %+v", qualityText(q), got, q)
			}
		}
	}
	if got := qualityText(classify.Quality{Source: release.SourceDVD}); got != "DVD" {
		t.Errorf("a DVD without a resolution is spelled %q", got)
	}
	if got := qualityText(classify.TitleQuality([]string{"[G] Show (BD 1080p)", "[G] Show (WEB-DL 1080p)"})); got != "" {
		t.Errorf("two sources are spelled %q, want nothing", got)
	}
}
