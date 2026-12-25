package scout

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/cplieger/go/slogx/capture"
	"github.com/cplieger/seadex-scout/internal/indexer"
	"github.com/cplieger/seadex-scout/internal/mapping"
	"github.com/cplieger/seadex-scout/internal/seadex"
	"github.com/cplieger/seadex-scout/internal/tagfilter"
	"github.com/dlclark/regexp2/v2"
)

// catalogueIDs lists the AniList ids the held catalogue reads as.
func catalogueIDs(t *testing.T, c *catalogue) []int {
	t.Helper()
	entries, err := c.entries()
	if err != nil {
		t.Fatalf("catalogue entries: %v", err)
	}
	ids := make([]int, 0, len(entries))
	for i := range entries {
		ids = append(ids, entries[i].AniListID)
	}
	return ids
}

// TestCatalogueRoundTripsAndKeepsAWindowsEntry: the base reads back exactly as
// fetched, in AniList id order; a window's entry replaces the base entry of its
// id and adds a new one, and a later window that omits the id keeps it.
func TestCatalogueRoundTripsAndKeepsAWindowsEntry(t *testing.T) {
	base := []seadex.Entry{
		{AniListID: 30, Notes: "<b>&amp;</b>", Torrents: []seadex.Torrent{{
			Tracker: "Nyaa", URL: "https://nyaa.si/view/3", Tags: []string{},
			Files: []seadex.File{{Name: "Show \u2013 S01E01 [\u65e5\u672c].mkv", Length: 3}},
		}}},
		{AniListID: 10, Incomplete: true},
	}
	start := time.Date(2026, 12, 19, 1, 2, 3, 456789123, time.FixedZone("x", 3600))
	c, err := newCatalogue(base, start)
	if err != nil {
		t.Fatalf("newCatalogue: %v", err)
	}
	if want := time.Date(2026, 12, 19, 0, 2, 3, 456000000, time.UTC); !c.coverage.Equal(want) || c.coverage.Location() != time.UTC {
		t.Errorf("coverage = %v, want %v (UTC, milliseconds)", c.coverage, want)
	}
	got, err := c.entries()
	if err != nil {
		t.Fatalf("entries: %v", err)
	}
	if want := []seadex.Entry{base[1], base[0]}; !reflect.DeepEqual(got, want) {
		t.Errorf("entries = %#v, want the base unchanged in id order %#v", got, want)
	}

	c.accept([]seadex.Entry{{AniListID: 30, Notes: "edited"}, {AniListID: 20}})
	c.accept([]seadex.Entry{{AniListID: 20, Notes: "again"}})
	got, err = c.entries()
	if err != nil {
		t.Fatalf("entries: %v", err)
	}
	want := []seadex.Entry{base[1], {AniListID: 20, Notes: "again"}, {AniListID: 30, Notes: "edited"}}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("entries after two windows = %#v, want %#v", got, want)
	}
}

// TestCatalogueCovers pins the coverage boundary: a window cutoff at most
// coverageSkew before the fetch start reaches every change after it.
func TestCatalogueCovers(t *testing.T) {
	start := time.Date(2026, 12, 19, 12, 0, 0, 0, time.UTC)
	c, err := newCatalogue(nil, start)
	if err != nil {
		t.Fatalf("newCatalogue: %v", err)
	}
	if !c.covers(start.Add(-coverageSkew)) {
		t.Error("a cutoff exactly coverageSkew before the fetch start is not covered")
	}
	if c.covers(start.Add(-coverageSkew + time.Millisecond)) {
		t.Error("a cutoff a millisecond later is covered")
	}
}

// TestCatalogueFollowsTheFetches drives the one writer of the catalogue: a full
// fetch holds it, a tick's window updates it, a failed full fetch keeps all of
// it, and the next full fetch replaces base and overlay (confirming a deletion).
func TestCatalogueFollowsTheFetches(t *testing.T) {
	sea := &fakeSeaDex{entries: seadexFrierenEntry(), windowEntries: []seadex.Entry{windowEntry(1001, 501)}}
	s, _ := newTickScout(scoutTestLogger(), sea, &fakeFeed{}, nil, 96)
	ctx := t.Context()

	s.reconcile(ctx)
	if s.cat == nil || !slices.Equal(catalogueIDs(t, s.cat), []int{frierenAniListID}) {
		t.Fatal("the reconcile's full fetch is not held as the catalogue")
	}
	s.ready = true
	s.tick(ctx)
	held := s.cat
	if want := []int{1001, frierenAniListID}; !slices.Equal(catalogueIDs(t, held), want) {
		t.Fatalf("catalogue after the tick = %v, want %v", catalogueIDs(t, held), want)
	}

	sea.err = errors.New("seadex down")
	s.reconcile(ctx)
	if s.cat != held || !slices.Equal(catalogueIDs(t, s.cat), []int{1001, frierenAniListID}) {
		t.Error("a failed full fetch replaced the catalogue; it must keep the base, the overlay and the coverage")
	}

	sea.err = nil
	s.reconcile(ctx)
	if got := catalogueIDs(t, s.cat); !slices.Equal(got, []int{frierenAniListID}) {
		t.Errorf("catalogue after the next full fetch = %v, want the fetch alone (the window's entry is gone from SeaDex)", got)
	}
}

// TestCatalogueIsHeldWhateverTheFeedPassDoes: the catalogue's lifecycle does not
// hang on the feed: a full fetch is held when the mapping is unusable (no feed
// pass runs) and when the feed pass fails.
func TestCatalogueIsHeldWhateverTheFeedPassDoes(t *testing.T) {
	t.Run("unusable mapping", func(t *testing.T) {
		deps, _ := tickDeps(scoutTestLogger(), &fakeSeaDex{entries: seadexFrierenEntry()}, &fakeFeed{}, nil, 96)
		deps.Mapping = failingMapping{}
		s := New(deps)
		s.reconcile(t.Context())
		if s.cat == nil {
			t.Error("no catalogue held after a full fetch whose mapping was unusable")
		}
	})
	t.Run("failed feed pass", func(t *testing.T) {
		feed := &fakeFeed{err: errors.New("persist failed")}
		s, _ := newTickScout(scoutTestLogger(), &fakeSeaDex{entries: seadexFrierenEntry()}, feed, nil, 96)
		s.reconcile(t.Context())
		if feed.calls != 1 || s.cat == nil {
			t.Errorf("full passes %d, catalogue held %v; want 1 and held", feed.calls, s.cat != nil)
		}
	})
}

// failingMapping is a MappingSource whose load fails, so the mapping is
// unusable.
type failingMapping struct{}

func (failingMapping) Load(_ context.Context, prev *mapping.Cache) (mapping.Cache, *mapping.Index, error) {
	return *prev, nil, errors.New("mapping down")
}

// TestNoCatalogueIsHeldWithoutQuickChecks: external mode and a poll interval
// that makes every pass a reconcile run no tick, and a scout without a feed has
// no feed pass, so none of them holds a catalogue.
func TestNoCatalogueIsHeldWithoutQuickChecks(t *testing.T) {
	deps, _ := tickDeps(scoutTestLogger(), &fakeSeaDex{entries: seadexFrierenEntry()}, &fakeFeed{}, nil, 96)
	deps.PollInterval = 0
	external := New(deps)
	external.reconcile(t.Context())
	if external.cat != nil {
		t.Error("external mode holds a catalogue")
	}
	daily, _ := newTickScout(scoutTestLogger(), &fakeSeaDex{entries: seadexFrierenEntry()}, &fakeFeed{}, nil, 1)
	if every := daily.reconcileEvery(); every != 1 {
		t.Fatalf("reconcileEvery = %d, want 1 (every pass a reconcile)", every)
	}
	daily.reconcile(t.Context())
	if daily.cat != nil {
		t.Errorf("a scout that reconciles every pass (poll interval %v) holds a catalogue no tick reads", daily.pollInterval)
	}
	noFeed, _ := newTickScout(scoutTestLogger(), &fakeSeaDex{entries: seadexFrierenEntry()}, nil, nil, 96)
	noFeed.reconcile(t.Context())
	if noFeed.cat != nil {
		t.Error("a scout with no feed holds a catalogue")
	}
}

// TestTickWithNoCatalogueLeavesTheFeed: until a full fetch is held, a tick
// leaves the feed as it is, with a populated window and an empty one, and still
// completes; the quiet one re-states the finding set once.
func TestTickWithNoCatalogueLeavesTheFeed(t *testing.T) {
	for _, count := range []int{0, 1} {
		logger, recorder := capture.New()
		sea := &fakeSeaDex{entries: seadexFrierenEntry()}
		if count > 0 {
			sea.windowEntries = []seadex.Entry{windowEntry(1001, 501)}
		}
		feed := &fakeFeed{}
		s, _ := newTickScout(logger, sea, feed, nil, 96)
		s.ready = true
		s.tick(t.Context())
		if feed.calls != 0 || feed.quickCalls != 0 {
			t.Errorf("count %d: full passes %d, quick passes %d; want none", count, feed.calls, feed.quickCalls)
		}
		if n := recorder.CountExact("tick complete"); n != 1 {
			t.Errorf("count %d: 'tick complete' = %d, want 1", count, n)
		}
		if n := recorder.CountExact("findings reported"); count == 0 && n != 1 {
			t.Errorf("quiet tick: 'findings reported' = %d, want 1", n)
		}
	}
}

// TestTickOnAStaleCatalogueLeavesTheFeedAndWarns pins the coverage rule at its
// boundary: 47 hours after the full fetch the window still reaches every change
// after it and the quick pass runs; a millisecond later the tick leaves the
// feed as it is and WARNs, with a populated window and an empty one.
func TestTickOnAStaleCatalogueLeavesTheFeedAndWarns(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		const warn = "held seadex catalogue is older than the quick check's window reaches; feed left as it is until a full pass succeeds"
		for _, tc := range []struct {
			count int
			after time.Duration
			runs  bool
		}{
			{1, 47 * time.Hour, true},
			{1, 47*time.Hour + time.Millisecond, false},
			{0, 47 * time.Hour, true},
			{0, 47*time.Hour + time.Millisecond, false},
		} {
			logger, recorder := capture.New()
			sea := &fakeSeaDex{entries: seadexFrierenEntry()}
			if tc.count > 0 {
				sea.windowEntries = []seadex.Entry{windowEntry(1001, 501)}
			}
			feed := &fakeFeed{}
			s, _ := newTickScout(logger, sea, feed, nil, 96)
			if !s.Cycle(t.Context()) || s.cat == nil {
				t.Fatalf("count %d: the reconcile did not hold a catalogue", tc.count)
			}
			time.Sleep(tc.after)
			s.Cycle(t.Context())
			if ran := feed.quickCalls == 1; ran != tc.runs {
				t.Errorf("count %d, %v after the fetch: quick pass ran %v, want %v", tc.count, tc.after, ran, tc.runs)
			}
			if warned := recorder.CountExact(warn) == 1; warned == tc.runs {
				t.Errorf("count %d, %v after the fetch: coverage WARN %v, want %v", tc.count, tc.after, warned, !tc.runs)
			}
			if n := recorder.CountExact("tick complete"); n != 1 {
				t.Errorf("count %d, %v after the fetch: 'tick complete' = %d, want 1", tc.count, tc.after, n)
			}
		}
	})
}

// oneScopeTorrent is a curated Nyaa release with one file.
func oneScopeTorrent(view int, hash string, tags ...string) seadex.Torrent {
	return seadex.Torrent{
		Tracker: "Nyaa", URL: "https://nyaa.si/view/" + strconv.Itoa(view), InfoHash: hash,
		ReleaseGroup: "G", IsBest: true, Tags: tags,
		Files: []seadex.File{{Name: "Show " + strconv.Itoa(view) + " - S01E01 (1080p) [G].mkv", Length: 1}},
	}
}

// startRegexpClock starts regexp2's match-timeout clock outside any synctest
// bubble: the first timed match starts the clock's goroutine, and one started
// inside a bubble outlives it, which synctest reports as a deadlock. The long
// timeout keeps that goroutine running through the test; every timed match in
// the bubble extends it.
func startRegexpClock(t *testing.T) {
	t.Helper()
	re := regexp2.MustCompile("x", regexp2.None)
	re.MatchTimeout = time.Minute
	if _, err := re.MatchString("x"); err != nil {
		t.Fatalf("start the regexp2 clock: %v", err)
	}
}

// TestTickWritesWhatAFullPassOverItsCatalogueWrites is the one-scope
// equivalence, bounded to what it drives: the real scout tick over a held
// catalogue and a whole window writes the same feed.json as a reference
// quick pass over independently written merged rows, from the same prior
// snapshot at the same clock. The window warns an identity that only entries
// the window did not change link to the journaled item, which the item's own
// identity does not name: the whole catalogue's closure retracts it.
func TestTickWritesWhatAFullPassOverItsCatalogueWrites(t *testing.T) {
	startRegexpClock(t)
	synctest.Test(t, func(t *testing.T) {
		hash := func(c byte) string { return strings.Repeat(string(c), 40) }
		frieren := seadexFrierenEntry()[0]
		// A lists the journaled key nyaa:301 under hash 5; B lists another key,
		// nyaa:309, under the same hash; the window's C lists nyaa:309 again
		// under hash 1, tagged broken.
		a := seadex.Entry{AniListID: 101, Torrents: []seadex.Torrent{oneScopeTorrent(301, hash('5'))}}
		b := seadex.Entry{AniListID: 102, Torrents: []seadex.Torrent{oneScopeTorrent(309, hash('5'))}}
		c := seadex.Entry{AniListID: 103, Torrents: []seadex.Torrent{oneScopeTorrent(309, hash('1'), "broken")}}
		e := seadex.Entry{AniListID: 105, Torrents: []seadex.Torrent{oneScopeTorrent(305, hash('e'))}}
		emptied := seadex.Entry{AniListID: 105}

		dir := t.TempDir()
		path := filepath.Join(dir, "feed.json")
		tags := tagfilter.New(map[string][]tagfilter.Surface{"broken": {tagfilter.SurfaceFeed}})
		writer := indexer.NewFeedWriter(&indexer.FeedWriterConfig{
			Path: path, TagFilter: tags, NyaaTorznabURL: "http://prowlarr/1/api",
		}, nil, nil)
		sea := &fakeSeaDex{entries: []seadex.Entry{frieren}}
		s, store := newTickScout(scoutTestLogger(), sea, writer, nil, 96)
		store.st.Mapping.Records = append(store.st.Mapping.Records,
			mapping.Record{AniListID: 101, TvdbID: 501, SeasonTvdb: 1},
			mapping.Record{AniListID: 102, TvdbID: 502, SeasonTvdb: 1},
			mapping.Record{AniListID: 103, TvdbID: 503, SeasonTvdb: 1},
			mapping.Record{AniListID: 105, TvdbID: 505, SeasonTvdb: 1})

		// The reconcile baselines the fresh feed with what SeaDex lists.
		if !s.Cycle(t.Context()) {
			t.Fatal("reconcile unhealthy")
		}
		time.Sleep(15 * time.Minute)
		sea.windowEntries = []seadex.Entry{a, b, e}
		s.Cycle(t.Context())
		first := readTickFeed(t, path)
		if !slices.Contains(first.keys(), "nyaa:301") || !slices.Contains(first.keys(), "nyaa:305") {
			t.Fatalf("feed after the first tick = %v, want nyaa:301 and nyaa:305 journaled (the fixture's premise)", first.keys())
		}
		prior, err := os.ReadFile(path)
		if err != nil {
			t.Fatalf("read prior snapshot: %v", err)
		}

		time.Sleep(15 * time.Minute)
		sea.windowEntries = []seadex.Entry{c, emptied}
		s.Cycle(t.Context())
		got, err := os.ReadFile(path)
		if err != nil {
			t.Fatalf("read tick snapshot: %v", err)
		}

		refPath := filepath.Join(dir, "reference.json")
		if err := os.WriteFile(refPath, prior, 0o600); err != nil {
			t.Fatalf("seed reference: %v", err)
		}
		st := store.st
		idx := mapping.NewIndex(mapping.Source{Records: st.Mapping.Records})
		reference := indexer.NewFeedWriter(&indexer.FeedWriterConfig{
			Path: refPath, TagFilter: tags, NyaaTorznabURL: "http://prowlarr/1/api",
		}, nil, nil)
		merged := []seadex.Entry{a, b, c, emptied, frieren}
		if err := reference.Rebuild(t.Context(), merged, feedInfo(idx, &st.Library, st.NonAiredOrderTvdbIDs, st.Memo), indexer.QuickPass); err != nil {
			t.Fatalf("reference pass: %v", err)
		}
		want, err := os.ReadFile(refPath)
		if err != nil {
			t.Fatalf("read reference snapshot: %v", err)
		}
		if string(got) != string(want) {
			t.Errorf("the tick's feed.json differs from the reference pass's:\ntick      %s\nreference %s", got, want)
		}

		after := readTickFeed(t, path)
		if slices.Contains(after.keys(), "nyaa:301") {
			t.Errorf("feed = %v, want nyaa:301 retracted through the unchanged entries' closure", after.keys())
		}
		if !slices.Contains(after.keys(), "nyaa:305") {
			t.Errorf("feed = %v, want the de-curated nyaa:305 kept on its stored render", after.keys())
		}
		for _, owner := range []string{"103", "105"} {
			if _, present := after.Owners[owner]; present {
				t.Errorf("owners hold %s, want no member for an entry with no kept release", owner)
			}
		}
		if slices.Contains(after.keys(), "nyaa:1") || !after.Published["nyaa:1"] {
			t.Errorf("frieren's release: journaled %v, published %v; want baselined (published, never journaled)",
				slices.Contains(after.keys(), "nyaa:1"), after.Published["nyaa:1"])
		}
	})
}

// TestAQuietTickAgesAnItemOutThroughTheRealWriter: a tick whose probe reports
// an empty window fetches nothing and still runs the quick pass through the
// real feed writer, so an item past its 14 days in the feed leaves it during
// a quiet SeaDex stretch, though SeaDex still lists its release. A reconcile
// every third cycle keeps the held catalogue within the window's reach.
func TestAQuietTickAgesAnItemOutThroughTheRealWriter(t *testing.T) {
	startRegexpClock(t)
	synctest.Test(t, func(t *testing.T) {
		path := filepath.Join(t.TempDir(), "feed.json")
		writer := indexer.NewFeedWriter(&indexer.FeedWriterConfig{Path: path, NyaaTorznabURL: "http://prowlarr/1/api"}, nil, nil)
		sea := &fakeSeaDex{entries: seadexFrierenEntry()}
		s, store := newTickScout(scoutTestLogger(), sea, writer, nil, 3)
		store.st.Mapping.Records = append(store.st.Mapping.Records, mapping.Record{AniListID: 105, TvdbID: 505, SeasonTvdb: 1})
		listed := seadex.Entry{AniListID: 105, Torrents: []seadex.Torrent{oneScopeTorrent(305, strings.Repeat("e", 40))}}
		// Cycle 0, the reconcile, baselines the fresh feed with what SeaDex lists.
		if !s.Cycle(t.Context()) {
			t.Fatal("reconcile unhealthy")
		}
		time.Sleep(15 * time.Minute)
		sea.windowEntries = []seadex.Entry{listed}
		s.Cycle(t.Context())
		if journaled := readTickFeed(t, path); !slices.Contains(journaled.keys(), "nyaa:305") {
			t.Fatalf("feed after the window tick = %v, want nyaa:305 journaled (the fixture's premise)", journaled.keys())
		}
		sea.entries = append(sea.entries, listed)
		sea.countFn = func(context.Context, time.Time) (int, error) { return 0, nil }
		// Cycle 2, a quiet tick on a catalogue the window no longer reaches, then
		// cycle 3, the reconcile, half an hour before the item's 14 days end.
		time.Sleep(14*24*time.Hour - 45*time.Minute)
		s.Cycle(t.Context())
		s.Cycle(t.Context())
		if kept := readTickFeed(t, path); !slices.Contains(kept.keys(), "nyaa:305") {
			t.Fatalf("feed after the reconcile = %v, want nyaa:305 kept within its 14 days (the fixture's premise)", kept.keys())
		}
		// Cycle 4, a quiet tick past the 14 days.
		time.Sleep(time.Hour)
		if !s.Cycle(t.Context()) {
			t.Fatal("quiet tick unhealthy")
		}
		if _, window := countWindowModes(sea); window != 1 {
			t.Errorf("window fetches = %d, want 1 (the quiet ticks fetch none)", window)
		}
		if after := readTickFeed(t, path); slices.Contains(after.keys(), "nyaa:305") {
			t.Errorf("feed after the quiet tick = %v, want nyaa:305 aged out", after.keys())
		}
	})
}

// tickFeed is the part of feed.json the equivalence test reads.
type tickFeed struct {
	Owners    map[string]any  `json:"owners"`
	Published map[string]bool `json:"published"`
	NyaaFeed  []struct {
		Key string `json:"Key"`
	} `json:"nyaa_feed"`
}

func (f *tickFeed) keys() []string {
	keys := make([]string, 0, len(f.NyaaFeed))
	for _, it := range f.NyaaFeed {
		keys = append(keys, it.Key)
	}
	return keys
}

func readTickFeed(t *testing.T, path string) tickFeed {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read feed snapshot: %v", err)
	}
	var f tickFeed
	if err := json.Unmarshal(data, &f); err != nil {
		t.Fatalf("decode feed snapshot: %v", err)
	}
	return f
}
