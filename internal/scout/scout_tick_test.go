package scout

import (
	"context"
	"errors"
	"log/slog"
	"slices"
	"strconv"
	"sync"
	"testing"
	"time"

	"github.com/cplieger/arrapi/v4/sonarr"
	"github.com/cplieger/go/core/slogx/capture"
	"github.com/cplieger/seadex-scout/internal/arrwalk"
	"github.com/cplieger/seadex-scout/internal/degradation"
	"github.com/cplieger/seadex-scout/internal/healthstate"
	"github.com/cplieger/seadex-scout/internal/library"
	"github.com/cplieger/seadex-scout/internal/mapping"
	"github.com/cplieger/seadex-scout/internal/match"
	"github.com/cplieger/seadex-scout/internal/passes"
	"github.com/cplieger/seadex-scout/internal/seadex"
	"github.com/cplieger/seadex-scout/internal/seadexapi"
	"github.com/cplieger/seadex-scout/internal/store/storetest"
	"github.com/cplieger/seadex-scout/internal/view"
)

// pollIntervalForEvery is the Deps.PollInterval at which the daemon's timer
// runs a full check every `every` passes. Tests state that ratio rather than a
// duration, so a tick test cannot silently become a full-check test.
func pollIntervalForEvery(every int) time.Duration {
	return passes.FullCheckInterval / time.Duration(every)
}

// timerPass runs the pass the daemon's timer submits next at s's poll
// interval: a full check every FullCheckInterval of passes, a quick check
// between them, and a full check every pass when no interval is set.
func timerPass(ctx context.Context, s *Scout) bool {
	every := 1
	if s.pollInterval > 0 {
		every = max(1, int(passes.FullCheckInterval/s.pollInterval))
	}
	n, _ := timerPasses.LoadOrStore(s, new(int))
	ran := n.(*int)
	kind := passes.KindQuick
	if *ran%every == 0 {
		kind = passes.KindFull
	}
	*ran++
	rep := s.Run(ctx, passes.Request{Kind: kind})
	lastReports.Store(s, rep)
	return !rep.Failed
}

// lastReports holds each Scout's last timerPass report.
var lastReports sync.Map

// lastReport is the report of s's last timerPass, the record of its
// degraded reason and skipped arrs.
func lastReport(t *testing.T, s *Scout) Report {
	t.Helper()
	rep, ok := lastReports.Load(s)
	if !ok {
		t.Fatal("no timerPass ran on this scout")
	}
	return rep.(Report)
}

// timerPasses counts the passes timerPass ran on each Scout.
var timerPasses sync.Map

// oversizeLatchAtDefaultCadence is how many CONSECUTIVE wedged ticks turn SeaDex Failing at
// the default 15-minute cadence the tick tests run at (every=96): the
// frozen-fast-path tolerance is two hours, which that cadence spans in eight
// ticks. Stated as a literal rather than read back from latchTicks, because a
// test that derives its expectation from the conversion it is checking agrees
// with every conversion - including one that pins the floor whatever the
// interval, or one that fails only after a span no deployment survives.
const oversizeLatchAtDefaultCadence = 8

// tickDeps assembles the cycle dependencies the tick tests share: a healthy
// one-series arr walk (so the FIRST iteration's reconcile populates the cached
// library snapshot every later tick compares against), a fresh in-memory
// mapping cache, and a definitive-not-found AniList so no match is ever
// transiently incomplete.
//
// feed is the seam individual tests substitute; a nil feed means no Torznab
// feed is configured.
func tickDeps(logger *slog.Logger, sea *fakeSeaDex, feed FeedWriter, every int) (*Deps, *fakeStore) {
	store := &fakeStore{st: State{Mapping: frierenMappingCache()}, keepCatalogue: true}
	sonarr := &fakeSonarr{series: []sonarr.Series{{ID: 7, Title: "Frieren", IDs: sonarr.ExternalIDs{TVDB: 123}, Year: 2023}}}
	return &Deps{
		Logger:       logger,
		Store:        store,
		Library:      arrwalk.NewWalker(&arrwalk.Config{Sonarr: onePass{sonarr}, Logger: scoutTestLogger()}),
		Mapping:      fakeMapping{},
		SeaDex:       sea,
		Matcher:      match.New(match.Config{AniList: notFoundAniList{}, Logger: scoutTestLogger()}),
		Feed:         feed,
		PollInterval: pollIntervalForEvery(every),
	}, store
}

// newTickScout is tickDeps assembled into a Scout.
func newTickScout(logger *slog.Logger, sea *fakeSeaDex, feed FeedWriter, every int) (*Scout, *fakeStore) {
	deps, store := tickDeps(logger, sea, feed, every)
	return newScout(deps), store
}

// windowEntry is a SeaDex entry for a window: a curated Nyaa release under an
// AniList id nothing in the test library maps to, so it drives the tick's
// plumbing without producing a finding of its own.
func windowEntry(alID, viewID int) seadex.Entry {
	return seadex.Entry{
		AniListID: alID,
		Torrents: []seadex.Torrent{{
			ReleaseGroup: "SubsPlease",
			Tracker:      "Nyaa",
			InfoHash:     "hash" + strconv.Itoa(viewID),
			URL:          "https://nyaa.si/view/" + strconv.Itoa(viewID),
			IsBest:       true,
			Files:        []seadex.File{{Name: "Show S01E01 1080p.mkv", Length: 1}},
		}},
	}
}

// countWindowModes counts how many FetchEntries calls asked for each mode, so a
// test can say "the reconcile fetched, the tick did not" without indexing into
// the call log.
func countWindowModes(sea *fakeSeaDex) (full, window int) {
	for _, mode := range sea.fetchModes() {
		if mode == seadexapi.FetchWindow {
			window++
			continue
		}
		full++
	}
	return full, window
}

// TestTickEmptyWindowSkipsFetch pins the cheap path, which is the common one:
// the probe said nothing changed, so the tick stops there. It must not fetch
// (that would spend a real page's bytes to learn what the ~88-byte probe already
// said), it is healthy (an empty window is a SUCCESSFUL tick - the marker
// attests the loop is alive, not that anything changed), and it advances the
// empty-run diagnostic.
func TestTickEmptyWindowSkipsFetch(t *testing.T) {
	logger, _ := capture.New()
	sea := &fakeSeaDex{
		entries: seadexFrierenEntry(),
		// A populated window that must never be fetched: were the tick to fetch
		// anyway, the feed and report assertions below would change.
		windowEntries: []seadex.Entry{windowEntry(1001, 501)},
		countFn:       func(context.Context, time.Time) (int, error) { return 0, nil },
	}
	feed := &fakeFeed{}
	s, store := newTickScout(logger, sea, feed, 96)

	if healthy := timerPass(t.Context(), s); !healthy {
		t.Fatal("reconcile healthy=false, want true")
	}
	savesAfterReconcile := store.saves

	if healthy := timerPass(t.Context(), s); !healthy {
		t.Fatal("tick healthy=false, want true (an empty window is a successful tick)")
	}

	if _, window := countWindowModes(sea); window != 0 {
		t.Errorf("window fetches = %d, want 0 (the probe already answered)", window)
	}
	if s.oversizeRun != 0 {
		t.Errorf("oversizeRun = %d, want 0", s.oversizeRun)
	}
	if feed.advanceCalls != 0 {
		t.Errorf("Advance calls = %d, want 0 (nothing changed)", feed.advanceCalls)
	}
	if store.saves != savesAfterReconcile {
		t.Errorf("saves = %d, want the reconcile's %d (an empty tick learned nothing to persist)",
			store.saves, savesAfterReconcile)
	}
	if got := lastReport(t, s).Degraded; got != "" {
		t.Errorf("Report.Degraded = %q, want a clean pass", got)
	}
}

// TestTickOversizeWindowSkipsFetchAndLatches pins a window too large to fetch
// in one request: the tick must not fetch a prefix of it, because the walk sorts
// on `created` so page 1 holds the OLDEST records, precisely not what a freshness
// pass wants. Each oversize tick logs one WARN; at the latch SeaDex turns
// Failing with seadex-window-oversize, because while the condition holds the
// fast path is FROZEN (no new RSS item, no new finding) with only the daily
// reconcile still working.
func TestTickOversizeWindowSkipsFetchAndLatches(t *testing.T) {
	logger, recorder := capture.New()
	sea := &fakeSeaDex{
		entries:       seadexFrierenEntry(),
		windowEntries: []seadex.Entry{windowEntry(1001, 501)},
		countFn: func(context.Context, time.Time) (int, error) {
			return seadexapi.MaxWindowEntries, nil
		},
	}
	feed := &fakeFeed{}
	// A 15-minute cadence (the default), where the frozen-fast-path tolerance
	// derives to 8 ticks - well inside one reconcile period, so the whole run
	// below is ticks.
	s, _ := newTickScout(logger, sea, feed, 96)
	if healthy := timerPass(t.Context(), s); !healthy {
		t.Fatal("reconcile healthy=false, want true")
	}

	latch := oversizeLatchAtDefaultCadence
	const warnMsg = "SeaDex change window too large to fetch; deferring to the reconcile"
	for i := 1; i <= latch; i++ {
		if healthy := timerPass(t.Context(), s); !healthy {
			t.Fatalf("oversize tick %d healthy=false, want true (it is degraded, not unhealthy)", i)
		}
		if s.oversizeRun != i {
			t.Errorf("after %d oversize ticks oversizeRun = %d, want %d", i, s.oversizeRun, i)
		}
		if got := recorder.CountExact(warnMsg); got != i {
			t.Errorf("after %d oversize ticks WARN count = %d, want %d", i, got, i)
		}
		if got := recorder.CountLevel(slog.LevelError, ""); got != 0 {
			t.Errorf("after %d oversize ticks ERROR count = %d, want 0", i, got)
		}
		want := healthstate.Verdict{State: healthstate.Degraded, Reason: "window_oversize"}
		if i >= latch {
			want = healthstate.Verdict{State: healthstate.Failing, Reason: "window_oversize", Condition: degradation.SeaDexWindowOversize}
		}
		if got := healthstate.SeaDex(new(s.SeaDexLatches(healthstate.SeaDexFacts{}))); got != want {
			t.Errorf("after %d oversize ticks SeaDex verdict = %+v, want %+v", i, got, want)
		}
	}
	if _, window := countWindowModes(sea); window != 0 {
		t.Errorf("window fetches = %d, want 0 (an oversized window defers to the reconcile, it does not fetch a prefix)", window)
	}
	if feed.advanceCalls != 0 {
		t.Errorf("Advance calls = %d, want 0", feed.advanceCalls)
	}
}

// TestTickOversizeBoundIsInclusive pins the boundary of the oversize test,
// which is the one place an off-by-one silently changes behaviour: a window of
// exactly MaxWindowEntries is still ONE request, but the count is what the
// upstream reports for the FILTER, and the walk needs a short terminal chunk to
// know it is done - so a window at the bound would take a second request. The
// bound is therefore inclusive, and one below it fetches.
func TestTickOversizeBoundIsInclusive(t *testing.T) {
	tests := map[string]struct {
		count      int
		wantFetch  bool
		wantWarned bool
	}{
		"one below the bound fetches": {seadexapi.MaxWindowEntries - 1, true, false},
		"exactly the bound defers":    {seadexapi.MaxWindowEntries, false, true},
		"above the bound defers":      {seadexapi.MaxWindowEntries + 1, false, true},
	}
	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			logger, recorder := capture.New()
			sea := &fakeSeaDex{
				entries:       seadexFrierenEntry(),
				windowEntries: []seadex.Entry{windowEntry(1001, 501)},
				countFn: func(context.Context, time.Time) (int, error) {
					return tc.count, nil
				},
			}
			s, _ := newTickScout(logger, sea, nil, 96)
			if healthy := timerPass(t.Context(), s); !healthy {
				t.Fatal("reconcile healthy=false, want true")
			}
			if healthy := timerPass(t.Context(), s); !healthy {
				t.Fatal("tick healthy=false, want true")
			}

			_, window := countWindowModes(sea)
			if gotFetch := window > 0; gotFetch != tc.wantFetch {
				t.Errorf("window fetched = %v, want %v for a reported count of %d", gotFetch, tc.wantFetch, tc.count)
			}
			gotWarn := recorder.Contains("SeaDex change window too large to fetch")
			if gotWarn != tc.wantWarned {
				t.Errorf("oversize warning present = %v, want %v", gotWarn, tc.wantWarned)
			}
		})
	}
}

// TestTickProductiveResetsTheOversizeRun pins the reset. The wedge counter
// measures a CONSECUTIVE run, so a productive tick has to clear it - otherwise a
// single long spell of oversized windows would latch its diagnostic permanently,
// and the next genuine wedge would be indistinguishable from the noise it left
// behind.
//
// The counter is driven to just under its latch first, so the assertion is about
// the reset and not about a counter that never moved.
func TestTickProductiveResetsTheOversizeRun(t *testing.T) {
	logger := scoutTestLogger()
	sea := &fakeSeaDex{
		entries:       seadexFrierenEntry(),
		windowEntries: []seadex.Entry{windowEntry(1001, 501)},
	}
	s, _ := newTickScout(logger, sea, &fakeFeed{}, 96)
	if healthy := timerPass(t.Context(), s); !healthy {
		t.Fatal("reconcile healthy=false, want true")
	}
	// The counter is latched against a wall-clock tolerance converted at this
	// loop's interval, so prime from the derived value rather than a literal
	// count.
	s.oversizeRun = s.latchTicks() - 1

	if healthy := timerPass(t.Context(), s); !healthy {
		t.Fatal("productive tick healthy=false, want true")
	}

	if s.oversizeRun != 0 {
		t.Errorf("oversizeRun = %d, want 0 after a productive tick", s.oversizeRun)
	}
	if _, window := countWindowModes(sea); window != 1 {
		t.Errorf("window fetches = %d, want 1 (the tick was productive)", window)
	}
}

// TestATickTakesNoFeedFromAWindowThatIsNotWhole: an entry the window counted and did not
// deliver may be the one that takes a release away, so the feed stays as it is until a
// later window comes whole. What did come is judged and stored, or a save of the filters
// would judge it again from the entry of before.
func TestATickTakesNoFeedFromAWindowThatIsNotWhole(t *testing.T) {
	logger, rec := capture.New()
	sea := &fakeSeaDex{entries: seadexFrierenEntry(), windowEntries: []seadex.Entry{windowEntry(1001, 501)}, windowErr: seadexapi.ErrNotWhole}
	feed := &fakeFeed{}
	s, st := newTickScout(logger, sea, feed, 96)
	st.keepCatalogue = true
	if !timerPass(t.Context(), s) {
		t.Fatal("reconcile healthy=false, want true")
	}
	before, saves := len(st.st.StoredCatalogue), st.saves
	if !timerPass(t.Context(), s) {
		t.Fatal("tick healthy=false, want true")
	}
	if after := len(st.st.StoredCatalogue); feed.advanceCalls != 0 || before == 0 || after != before+1 {
		t.Errorf("the feed was built %d times and the list went from %d to %d entries, want no feed and the one entry that came", feed.advanceCalls, before, after)
	}
	if st.saves != saves+1 || st.st.Judgement == nil {
		t.Errorf("%d saves, judged %v; want what came judged and stored", st.saves-saves, st.st.Judgement)
	}
	if n := rec.CountExact("SeaDex's changes did not come whole in one answer; the feed stays as it is"); n != 1 {
		t.Errorf("warned %d times, want once", n)
	}
}

// TestATickLeavesTheFeedOfAnOldListAlone: a stored list that ends before the window
// begins, an hour of skew included, has missed changes nobody will send again. What came is
// stored and judged, and the feed waits for a full check. A window that reaches it moves
// the end of the list on.
func TestATickLeavesTheFeedOfAnOldListAlone(t *testing.T) {
	const line = "the stored SeaDex list is older than the quick check's window reaches; the feed stays as it is until a full check"
	for name, tc := range map[string]struct {
		age   time.Duration
		built int
	}{
		"46 hours, within the window": {46 * time.Hour, 2},
		"47 and a half, in the skew":  {47*time.Hour + 30*time.Minute, 0},
		"a week":                      {7 * 24 * time.Hour, 0},
	} {
		t.Run(name, func(t *testing.T) {
			logger, rec := capture.New()
			sea := &fakeSeaDex{entries: seadexFrierenEntry(), windowEntries: []seadex.Entry{windowEntry(1001, 501)}}
			feed := &fakeFeed{}
			s, st := newTickScout(logger, sea, feed, 96)
			st.keepCatalogue = true
			timerPass(t.Context(), s)
			if time.Since(st.st.CoveredAt) > time.Hour {
				t.Fatalf("the list is complete until %v after a full check, want now", st.st.CoveredAt)
			}
			old := time.Now().Add(-tc.age)
			st.st.CoveredAt = old
			before := len(st.st.StoredCatalogue)
			for range 2 {
				if !timerPass(t.Context(), s) {
					t.Fatal("tick healthy=false, want true")
				}
			}
			if feed.advanceCalls != tc.built {
				t.Errorf("two quick checks built the feed %d times, want %d", feed.advanceCalls, tc.built)
			}
			if n := rec.CountLevel(slog.LevelWarn, line); n != 2-tc.built {
				t.Errorf("%d warnings, want %d", n, 2-tc.built)
			}
			if moved := st.st.CoveredAt.After(old); moved != (tc.built > 0) {
				t.Errorf("the list is complete until %v, want that moved: %t", st.st.CoveredAt, tc.built > 0)
			}
			if after := len(st.st.StoredCatalogue); after != before+1 {
				t.Errorf("the list went from %d to %d entries, want the one that came", before, after)
			}
		})
	}
}

// TestTickAdvancesTheFeedAndNeverRebuilds pins the feed dispatch in both
// directions, because an inverted dispatch is silent: a full check builds the
// feed with the title harvest, and a tick rebuilds it with none over the stored
// catalogue with the window's entries in place, never over the window alone,
// which would prune every row the window does not name.
func TestTickAdvancesTheFeedAndNeverRebuilds(t *testing.T) {
	logger := scoutTestLogger()
	window := []seadex.Entry{windowEntry(1001, 501), windowEntry(1002, 502)}
	sea := &fakeSeaDex{entries: seadexFrierenEntry(), windowEntries: window}
	feed := &fakeFeed{}
	s, _ := newTickScout(logger, sea, feed, 96)

	if healthy := timerPass(t.Context(), s); !healthy {
		t.Fatal("reconcile healthy=false, want true")
	}
	if feed.calls != 1 {
		t.Errorf("Rebuild calls after the reconcile = %d, want 1", feed.calls)
	}
	if feed.advanceCalls != 0 {
		t.Errorf("Advance calls after the reconcile = %d, want 0 (a full pass rebuilds)", feed.advanceCalls)
	}

	if healthy := timerPass(t.Context(), s); !healthy {
		t.Fatal("tick healthy=false, want true")
	}
	if feed.calls != 1 {
		t.Errorf("Rebuild calls after the tick = %d, want the reconcile's 1 (a window must never rebuild the curation index)", feed.calls)
	}
	if feed.advanceCalls != 1 {
		t.Errorf("Advance calls after the tick = %d, want 1", feed.advanceCalls)
	}
	want := slices.Sorted(slices.Values([]int{seadexFrierenEntry()[0].AniListID, 1001, 1002}))
	if got := feed.advanceWindows; len(got) != 1 || !slices.Equal(got[0], want) {
		t.Errorf("Advance entries = %v, want [%v] (the stored catalogue with the window folded in)", got, want)
	}
}

// TestTickFeedAdvanceFailureKeepsTheTickHealthy pins the feed's blast radius: it
// is arr-independent and its own concern, so a failed Advance keeps the last
// good feed, warns, and leaves the tick healthy and still reporting - the same
// contract rebuildFeed has on the full pass.
func TestTickFeedAdvanceFailureKeepsTheTickHealthy(t *testing.T) {
	logger, recorder := capture.New()
	sea := &fakeSeaDex{
		entries:       seadexFrierenEntry(),
		windowEntries: []seadex.Entry{windowEntry(1001, 501)},
	}
	feed := &fakeFeed{advanceErr: errors.New("advance boom")}
	s, _ := newTickScout(logger, sea, feed, 96)

	if healthy := timerPass(t.Context(), s); !healthy {
		t.Fatal("reconcile healthy=false, want true")
	}
	if healthy := timerPass(t.Context(), s); !healthy {
		t.Fatal("tick healthy=false, want true (a feed failure must not fail the tick)")
	}
	if !recorder.Contains("indexer feed advance failed; keeping previous feed") {
		t.Errorf("feed advance failure not warned; messages: %v", recorder.Messages())
	}
	if got := lastReport(t, s).Degraded; got != "" {
		t.Errorf("Report.Degraded = %q, want a clean pass", got)
	}
}

// TestTickResolvesTheFindingOfACopyTheSpecialsSwitchHides pins the hidden half
// of the tick's deletion authority. With specials off the matcher leaves out a
// Sonarr copy on season 0, so the entry has no in-library match; the tick that
// carries it must still judge the copy hidden, or its finding outlives the
// switch until the next full check.
func TestTickResolvesTheFindingOfACopyTheSpecialsSwitchHides(t *testing.T) {
	const haikyuOVA = 107351
	logger := scoutTestLogger()
	sea := &fakeSeaDex{
		entries:       append(seadexFrierenEntry(), windowEntry(haikyuOVA, 601)),
		windowEntries: []seadex.Entry{windowEntry(haikyuOVA, 601)},
	}
	deps, store := tickDeps(logger, sea, nil, 96)
	store.st.Mapping.Records = append(store.st.Mapping.Records,
		mapping.Record{AniListID: haikyuOVA, AniDBID: 8500, TvdbID: 278157, SeasonKind: mapping.SeasonPresent})
	store.st.Mapping.Mappings = map[int]mapping.Mapping{8500: {Specials: []int{5}, SpecialsTvdb: 278157, SpecialsEpisodes: 1}}
	deps.Library = arrwalk.NewWalker(&arrwalk.Config{Sonarr: onePass{&fakeSonarr{series: []sonarr.Series{
		{ID: 7, Title: "Frieren", IDs: sonarr.ExternalIDs{TVDB: 123}, Year: 2023},
		{ID: 8, Title: "HAIKYU!!", IDs: sonarr.ExternalIDs{TVDB: 278157}, Year: 2014},
	}}}, Logger: scoutTestLogger()})
	store.st.Policy.Filters.ExcludeSpecials = true
	s := newScout(deps)
	if healthy := timerPass(t.Context(), s); !healthy {
		t.Fatal("reconcile healthy=false, want true")
	}

	if healthy := timerPass(t.Context(), s); !healthy {
		t.Fatal("tick healthy=false, want true")
	}
	if c := store.st.Judgement.Copies[view.Key{Arr: library.ArrSonarr, AniListID: haikyuOVA}]; c.Shape != view.ShapeHidden {
		t.Fatalf("the tick judged the season-0 copy %+v, want it hidden by the specials switch", c)
	}
}

// TestTickInterruptedDuringMatchingPublishesNothingAndPersists pins the tick's
// post-match shutdown outcome. match.Matcher.Match returns early on a cancelled
// context, so the set it hands back is TRUNCATED: publishing it would judge
// entries the tick never finished evaluating. No degraded reason either, since
// an interrupted pass did not complete, and no save: a cancelled pass stores
// nothing it fetched.
func TestTickInterruptedDuringMatchingPublishesNothing(t *testing.T) {
	logger, recorder := capture.New()
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	// The window carries an id nothing in the test library maps to, so the matcher
	// takes the AniList title fallback - the seam the cancellation lands in. The
	// reconcile's own entry is id-mapped and never reaches it.
	sea := &fakeSeaDex{
		entries:       seadexFrierenEntry(),
		windowEntries: []seadex.Entry{windowEntry(1003, 503)},
	}
	deps, store := tickDeps(logger, sea, nil, 96)
	deps.Matcher = match.New(match.Config{AniList: &ctxCancellingAniList{cancel: cancel}, Logger: scoutTestLogger()})
	// An accepted mapping refresh on every load, so "did the interrupted tick
	// persist what it learned" is observable at all: with an unchanged-release loader
	// saveTick's own skip fires and the assertion could not tell a declined save
	// from a vacuous one.
	deps.Mapping = &refreshingMapping{}
	s := newScout(deps)

	if healthy := timerPass(ctx, s); !healthy {
		t.Fatal("reconcile healthy=false, want true")
	}
	savesAfterSeed := store.saves

	if healthy := timerPass(ctx, s); !healthy {
		t.Fatal("tick healthy=false, want true (a shutdown mid-matching is not an ingest fault)")
	}

	if n := recorder.CountExact("tick interrupted by shutdown before comparison"); n != 1 {
		t.Errorf("shutdown WARN count = %d, want 1", n)
	}
	if got := lastReport(t, s).Degraded; got != "" {
		t.Errorf("Report.Degraded = %q, want none: an interrupted pass did not complete", got)
	}
	if store.saves != savesAfterSeed {
		t.Errorf("saves = %d, want %d: a cancelled pass stores nothing it fetched", store.saves, savesAfterSeed)
	}
	// The one thing a tick must never write, on this exit as on every other.
	if items := store.st.Library.Items; len(items) != 1 || items[0].Title != "Frieren" {
		t.Errorf("library snapshot after the interrupted tick = %+v, want the reconcile's single Frieren item", items)
	}
}

// TestTickNeverWritesTheLibrarySnapshot pins saveTick's one prohibition. A tick
// performs no arr walk, so it HAS no library snapshot - writing one would
// overwrite the reconcile's with an empty or stale copy, and every later tick
// compares against exactly that cached snapshot. The failure would be
// invisible: the tick stays healthy and simply stops finding anything.
//
// What a tick legitimately learned - the refreshed mapping cache and the AniList
// memo - must still be persisted, or a restart pays for a cold rebuild.
func TestTickNeverWritesTheLibrarySnapshot(t *testing.T) {
	logger := scoutTestLogger()
	sea := &fakeSeaDex{
		entries:       seadexFrierenEntry(),
		windowEntries: []seadex.Entry{windowEntry(1001, 501)},
	}
	s, store := newTickScout(logger, sea, nil, 96)

	if healthy := timerPass(t.Context(), s); !healthy {
		t.Fatal("reconcile healthy=false, want true")
	}
	if n := len(store.st.Library.Items); n != 1 {
		t.Errorf("library items after the reconcile = %d, want 1 (the walk's snapshot)", n)
	}
	savesAfterReconcile := store.saves

	if healthy := timerPass(t.Context(), s); !healthy {
		t.Fatal("tick healthy=false, want true")
	}

	if store.saves != savesAfterReconcile+1 {
		t.Errorf("saves = %d, want %d (a productive tick persists the mapping cache and memo)",
			store.saves, savesAfterReconcile+1)
	}
	items := store.st.Library.Items
	if len(items) != 1 || items[0].Title != "Frieren" {
		t.Errorf("library snapshot after the tick = %+v, want the reconcile's single Frieren item", items)
	}
	if len(store.st.Mapping.Records) != 1 {
		t.Errorf("persisted mapping records = %d, want the refreshed cache's 1", len(store.st.Mapping.Records))
	}
}

// TestTickUpstreamFailuresAreHealthyAndReportNothing pins both failure arms
// together: a tick that could not establish what changed judges nothing, and says
// so with its degraded reason. Neither failure fails the pass: only the
// library ingest can. The two
// STATE wedge counters must not move, because they measure what the upstream
// contains, not whether it answered; the unreachability streak does.
func TestTickUpstreamFailuresAreHealthyAndReportNothing(t *testing.T) {
	boom := errors.New("upstream boom")
	tests := map[string]struct {
		sea      func() *fakeSeaDex
		wantWarn string
		wantPrbs int
		wantFtch int
	}{
		"the probe fails": {
			sea: func() *fakeSeaDex {
				return &fakeSeaDex{
					entries: seadexFrierenEntry(),
					countFn: func(context.Context, time.Time) (int, error) { return 0, boom },
				}
			},
			wantWarn: "change probe failed; skipping tick",
			wantPrbs: 1,
			wantFtch: 0,
		},
		"the window fetch fails": {
			sea: func() *fakeSeaDex {
				return &fakeSeaDex{
					entries:   seadexFrierenEntry(),
					windowErr: boom,
					countFn:   func(context.Context, time.Time) (int, error) { return 3, nil },
				}
			},
			wantWarn: "change window fetch failed; skipping tick",
			wantPrbs: 1,
			wantFtch: 1,
		},
	}
	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			logger, recorder := capture.New()
			sea := tc.sea()
			feed := &fakeFeed{}
			s, store := newTickScout(logger, sea, feed, 96)

			if healthy := timerPass(t.Context(), s); !healthy {
				t.Fatal("reconcile healthy=false, want true")
			}
			store.st.Judgement, store.st.Judge = nil, nil

			if healthy := timerPass(t.Context(), s); !healthy {
				t.Fatal("tick healthy=false, want true (an upstream failure is degraded, not unhealthy)")
			}

			if !recorder.Contains(tc.wantWarn) {
				t.Errorf("warning %q not logged; messages: %v", tc.wantWarn, recorder.Messages())
			}
			if got := len(sea.countSince); got != tc.wantPrbs {
				t.Errorf("probes = %d, want %d", got, tc.wantPrbs)
			}
			if _, window := countWindowModes(sea); window != tc.wantFtch {
				t.Errorf("window fetches = %d, want %d", window, tc.wantFtch)
			}
			if store.st.Judgement != nil {
				t.Errorf("the failed tick published a judgement %+v, want none: it compared nothing", store.st.Judgement)
			}
			if feed.advanceCalls != 0 {
				t.Errorf("Advance calls = %d, want 0 (nothing was fetched)", feed.advanceCalls)
			}
			if s.oversizeRun != 0 {
				t.Errorf("wedge counter = oversize %d, want 0 (it measures upstream state, not reachability)",
					s.oversizeRun)
			}
			if s.unreachableRun != 1 {
				t.Errorf("unreachableRun = %d, want 1 (the fast path's own SeaDex-unreachable streak, which the reconcile-only SeadexFailures cannot see)",
					s.unreachableRun)
			}
			if got := lastReport(t, s).Degraded; got == "" {
				t.Errorf("Report.Degraded is empty, want a degraded pass")
			}
		})
	}
}

// TestTickUnreachableWarnsAtEveryTick pins the unreachable quick check's one
// line: every tick whose probe fails logs one WARN with its streak, also at
// and past the latch, and never an ERROR; at the latch SeaDex turns Failing
// with seadex-unreachable, which its problem's line logs.
func TestTickUnreachableWarnsAtEveryTick(t *testing.T) {
	logger, recorder := capture.New()
	sea := &fakeSeaDex{
		entries: seadexFrierenEntry(),
		countFn: func(context.Context, time.Time) (int, error) { return 0, errors.New("upstream boom") },
	}
	s, _ := newTickScout(logger, sea, &fakeFeed{}, 96)
	if healthy := timerPass(t.Context(), s); !healthy {
		t.Fatal("reconcile healthy=false, want true")
	}
	const warnMsg = "change probe failed; skipping tick"
	latch := oversizeLatchAtDefaultCadence
	for i := 1; i <= latch+1; i++ {
		if healthy := timerPass(t.Context(), s); !healthy {
			t.Fatalf("unreachable tick %d healthy=false, want true", i)
		}
		if got := recorder.CountExact(warnMsg); got != i {
			t.Errorf("after %d unreachable ticks WARN count = %d, want %d", i, got, i)
		}
		if got := recorder.CountLevel(slog.LevelError, ""); got != 0 {
			t.Errorf("after %d unreachable ticks ERROR count = %d, want 0", i, got)
		}
		want := healthstate.Verdict{State: healthstate.Degraded, Reason: "unreachable"}
		if i >= latch {
			want = healthstate.Verdict{State: healthstate.Failing, Reason: "unreachable", Condition: degradation.SeaDexUnreachable}
		}
		if got := healthstate.SeaDex(new(s.SeaDexLatches(healthstate.SeaDexFacts{}))); got != want {
			t.Errorf("after %d unreachable ticks SeaDex verdict = %+v, want %+v", i, got, want)
		}
	}
	if got := recorder.AttrValuesExact(warnMsg, "consecutive_unreachable_ticks"); len(got) != latch+1 || got[latch] != strconv.Itoa(latch+1) {
		t.Errorf("consecutive_unreachable_ticks = %v, want 1 to %d", got, latch+1)
	}
}

// TestTickWindowIsWiderThanTheInterval pins the window's own contract, which is
// what makes a missed tick recoverable at all: the tick asks for changeWindow of
// history, not one interval's worth. A window narrowed to the interval would
// lose every change that landed during a restart, a skipped iteration, or a
// clock nudge - silently, since each later tick would still look perfectly
// successful.
func TestTickWindowIsWiderThanTheInterval(t *testing.T) {
	logger := scoutTestLogger()
	sea := &fakeSeaDex{
		entries: seadexFrierenEntry(),
		countFn: func(context.Context, time.Time) (int, error) { return 0, nil },
	}
	s, _ := newTickScout(logger, sea, nil, 96)
	if healthy := timerPass(t.Context(), s); !healthy {
		t.Fatal("reconcile healthy=false, want true")
	}

	before := time.Now()
	if healthy := timerPass(t.Context(), s); !healthy {
		t.Fatal("tick healthy=false, want true")
	}
	if len(sea.countSince) != 1 {
		t.Fatalf("probes = %d, want 1", len(sea.countSince))
	}
	age := before.Sub(sea.countSince[0])
	if age < changeWindow-time.Minute || age > changeWindow+time.Minute {
		t.Errorf("probe since = %v before now, want ~%v (changeWindow)", age, changeWindow)
	}
	if changeWindow <= s.pollInterval {
		t.Errorf("changeWindow %v is not wider than the poll interval %v; a missed tick would be unrecoverable",
			changeWindow, s.pollInterval)
	}
}

// TestEveryTickExitReportsItsOutcome is one table over every way a tick can
// end: each exit a healthy or merely degraded tick takes reports its degraded
// reason, which the executor's pass finished line carries. Two of these exits
// are measured-normal rather than faults: the upstream had 154 consecutive
// empty windows in 90 days.
func TestEveryTickExitReportsItsOutcome(t *testing.T) {
	boom := errors.New("upstream boom")
	tests := map[string]struct {
		sea  func() *fakeSeaDex
		want string
	}{
		"an empty window completes": {
			sea: func() *fakeSeaDex {
				return &fakeSeaDex{
					entries: seadexFrierenEntry(),
					countFn: func(context.Context, time.Time) (int, error) { return 0, nil },
				}
			},
			want: "",
		},
		"a productive window completes": {
			sea: func() *fakeSeaDex {
				return &fakeSeaDex{
					entries:       seadexFrierenEntry(),
					windowEntries: []seadex.Entry{windowEntry(1001, 501)},
				}
			},
			want: "",
		},
		"a failed probe degrades": {
			sea: func() *fakeSeaDex {
				return &fakeSeaDex{
					entries: seadexFrierenEntry(),
					countFn: func(context.Context, time.Time) (int, error) { return 0, boom },
				}
			},
			want: "probe-failed",
		},
		"a failed window fetch degrades": {
			sea: func() *fakeSeaDex {
				return &fakeSeaDex{
					entries:   seadexFrierenEntry(),
					windowErr: boom,
					countFn:   func(context.Context, time.Time) (int, error) { return 3, nil },
				}
			},
			want: "window-fetch-failed",
		},
		"an oversized window degrades": {
			sea: func() *fakeSeaDex {
				return &fakeSeaDex{
					entries: seadexFrierenEntry(),
					countFn: func(context.Context, time.Time) (int, error) {
						return seadexapi.MaxWindowEntries, nil
					},
				}
			},
			want: "window-oversize",
		},
	}
	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			deps, _ := tickDeps(scoutTestLogger(), tc.sea(), &fakeFeed{}, 96)
			s := newScout(deps)

			if healthy := timerPass(t.Context(), s); !healthy {
				t.Fatal("reconcile healthy=false, want true")
			}
			if !s.ready {
				t.Fatal("the full check did not publish, so the next pass would not be a tick")
			}

			if healthy := timerPass(t.Context(), s); !healthy {
				t.Fatal("tick healthy=false, want true (no tick exit fails the pass: only the arr walk can)")
			}
			if got := lastReport(t, s).Degraded; got != tc.want {
				t.Errorf("tick Report.Degraded = %q, want %q", got, tc.want)
			}
		})
	}
}

// TestCycleRetriesReconcileUntilReadyThenGivesUp pins the readiness gate and its
// bounded retry. A tick judges against the library a full check's walk read, so
// while no full check has published in this process the loop RETRIES the
// reconcile instead of ticking, and a tick that does run publishes nothing. The retry is bounded because a full catalogue fetch
// plus a full arr walk every 15 minutes against a community-run upstream is the
// traffic this design exists to remove.
func TestCycleRetriesReconcileUntilReadyThenGivesUp(t *testing.T) {
	logger := scoutTestLogger()
	// A SeaDex fetch failure gates the reconcile before it can report: healthy,
	// degraded, and no finding set established.
	sea := &fakeSeaDex{
		err:           errors.New("seadex boom"),
		entries:       seadexFrierenEntry(),
		windowEntries: []seadex.Entry{windowEntry(1001, 501)},
	}
	// An every wide enough that the retries are visibly OUT of cadence (only
	// iteration 0 is due), and narrow enough that the test can then walk to the
	// next scheduled reconcile.
	const every = reconcileRetryLatch + 4
	s, store := newTickScout(logger, sea, &fakeFeed{}, every)

	for i := 1; i <= reconcileRetryLatch; i++ {
		if healthy := timerPass(t.Context(), s); !healthy {
			t.Fatalf("iteration %d healthy=false, want true (a gated upstream is degraded, not unhealthy)", i)
		}
		if s.ready {
			t.Fatalf("ready=true after %d gated reconciles, want false (none of them reported a finding set)", i)
		}
		if full, _ := countWindowModes(sea); full != i {
			t.Errorf("after %d iterations full fetches = %d, want %d (a reconcile that established nothing must be retried, not deferred a day)", i, full, i)
		}
	}

	// The budget is spent: the loop stops retrying out of cadence and ticks
	// instead, and that tick publishes nothing.
	savesBefore := store.saves
	if healthy := timerPass(t.Context(), s); !healthy {
		t.Fatal("post-budget iteration healthy=false, want true")
	}
	if full, _ := countWindowModes(sea); full != reconcileRetryLatch {
		t.Errorf("full fetches = %d, want %d (the retry must be bounded: an unbounded one runs a full pass every interval)", full, reconcileRetryLatch)
	}
	if _, window := countWindowModes(sea); window != 0 {
		t.Errorf("window fetches = %d, want 0 (a tick with no established finding set must not compare, let alone publish)", window)
	}
	if probes := len(sea.countSince); probes != 0 {
		t.Errorf("probes = %d, want 0 (a tick before the first reconcile reads nothing)", probes)
	}
	if store.saves != savesBefore {
		t.Errorf("saves = %d, want the pre-tick %d (a tick before the first full check publishes nothing)", store.saves, savesBefore)
	}
	if got := lastReport(t, s).Degraded; got != "awaiting-first-reconcile" {
		t.Errorf("tick Report.Degraded = %q, want awaiting-first-reconcile", got)
	}

	// A reconcile that DOES report flips the gate. It arrives on the normal
	// cadence rather than immediately, which is the bound's whole point.
	sea.err = nil
	for range every {
		if s.ready {
			break
		}
		if healthy := timerPass(t.Context(), s); !healthy {
			t.Fatal("recovering iteration healthy=false, want true")
		}
	}
	if !s.ready {
		t.Fatalf("ready=false after %d further iterations, want true (the scheduled reconcile must still run and open the gate)", every)
	}
}

// TestCycleReadyGateOpensOnlyOnAReconcileThatReported pins which reconcile exit
// counts as readiness: only the one that reached the compare and reported a
// whole-catalogue finding set. A gated exit returns healthy and leaves the set
// empty, so treating it as ready is exactly the false all-clear the gate exists
// to prevent.
func TestCycleReadyGateOpensOnlyOnAReconcileThatReported(t *testing.T) {
	logger := scoutTestLogger()
	sea := &fakeSeaDex{entries: seadexFrierenEntry(), windowEntries: []seadex.Entry{windowEntry(1001, 501)}}
	s, _ := newTickScout(logger, sea, nil, 96)
	if s.ready {
		t.Fatal("ready=true before any cycle ran, want false")
	}
	if healthy := timerPass(t.Context(), s); !healthy {
		t.Fatal("reconcile healthy=false, want true")
	}
	if !s.ready {
		t.Error("ready=false after a completed reconcile, want true (its Report established the whole-catalogue set)")
	}
	if s.reconcileRetries != 0 {
		t.Errorf("reconcileRetries = %d, want 0 (a reconcile that reported spends no retry budget)", s.reconcileRetries)
	}
}

// TestReconcilePrunesTheMemoAndTickDoesNot pins which pass may garbage-collect the
// AniList memo. Pruning keeps an expired entry only while SeaDex still lists its
// AniList id, so the judgement is sound only against a WHOLE catalogue: a tick sees
// a 48-hour window and would delete nearly every expired entry, including the
// positives the Torznab feed's stale-title tier reads, downgrading those items' RSS
// titles and sending a movie to Sonarr instead of Radarr. It also guards the failure
// an explicit call introduces: a caller forgetting to ask for it.
func TestReconcilePrunesTheMemoAndTickDoesNot(t *testing.T) {
	logger := scoutTestLogger()
	sea := &fakeSeaDex{
		entries:       seadexFrierenEntry(),
		windowEntries: []seadex.Entry{windowEntry(1001, 501)},
	}
	deps, store := tickDeps(logger, sea, nil, 96)
	// An expired entry for an id NEITHER the catalogue nor the window carries:
	// dead cache data, and the reconcile must collect it.
	const deadID = 424242
	store.st.Memo = match.Memo{Entries: map[int]match.MemoEntry{
		deadID: {NotFound: true, Expiry: time.Now().Add(-time.Hour)},
	}}
	s := newScout(deps)

	if healthy := timerPass(t.Context(), s); !healthy {
		t.Fatal("reconcile healthy=false, want true")
	}
	if _, kept := store.st.Memo.Entries[deadID]; kept {
		t.Error("the reconcile left a dead memo entry behind; nothing else collects it, so it would persist forever")
	}

	// Re-seed and run a TICK: its window cannot speak for the catalogue, so the
	// same entry must survive even though it is expired and unlisted.
	store.st.Memo = match.Memo{Entries: map[int]match.MemoEntry{
		deadID: {NotFound: true, Expiry: time.Now().Add(-time.Hour)},
	}}
	if healthy := timerPass(t.Context(), s); !healthy {
		t.Fatal("tick healthy=false, want true")
	}
	if _, kept := store.st.Memo.Entries[deadID]; !kept {
		t.Error("a tick pruned the memo; a 48-hour window has no standing to decide an id it never fetched is no longer curated")
	}
}

// TestReconcileStartedIsDebug pins the start line of a full check at DEBUG
// whatever its outcome: the run's pass finished line is the record a reader
// follows, and an INFO start line would double every full check.
func TestReconcileStartedIsDebug(t *testing.T) {
	for name, tc := range map[string]struct {
		sea *fakeSeaDex
	}{
		"a clean reconcile":           {&fakeSeaDex{entries: seadexFrierenEntry()}},
		"a reconcile gated upstream":  {&fakeSeaDex{err: errors.New("seadex down"), entries: seadexFrierenEntry()}},
		"a reconcile with no entries": {&fakeSeaDex{}},
	} {
		t.Run(name, func(t *testing.T) {
			logger, recorder := capture.New()
			s, _ := newTickScout(logger, tc.sea, nil, 96)

			if healthy := timerPass(t.Context(), s); !healthy {
				t.Fatal("reconcile healthy=false, want true (an upstream gate is degraded, not unhealthy)")
			}
			if n := recorder.CountLevel(slog.LevelDebug, "reconcile started"); n != 1 {
				t.Errorf("'reconcile started' at DEBUG = %d, want 1", n)
			}
			if n := recorder.CountExact("reconcile started"); n != 1 {
				t.Errorf("'reconcile started' count = %d, want 1, at DEBUG only", n)
			}
		})
	}
}

// TestTheScoutWritesNoCompletionLine pins that the executor's pass
// finished line is the only completion line, so a full check or a quick
// check, clean or degraded, writes none of v2's loop lines, and its degraded
// reason reaches pass finished through the report.
func TestTheScoutWritesNoCompletionLine(t *testing.T) {
	for name, tc := range map[string]struct {
		sea    *fakeSeaDex
		passes int
		want   string
	}{
		"a clean full check":    {&fakeSeaDex{entries: seadexFrierenEntry()}, 1, ""},
		"a degraded full check": {&fakeSeaDex{err: errors.New("seadex down"), entries: seadexFrierenEntry()}, 1, reasonSeaDexFetchFailed},
		"an empty full check":   {&fakeSeaDex{}, 1, "seadex-zero-entries"},
		"a clean quick check":   {&fakeSeaDex{entries: seadexFrierenEntry()}, 2, ""},
	} {
		t.Run(name, func(t *testing.T) {
			logger, recorder := capture.New()
			s, _ := newTickScout(logger, tc.sea, nil, 96)
			for range tc.passes {
				if !timerPass(t.Context(), s) {
					t.Fatal("pass healthy=false, want true")
				}
			}
			for _, msg := range []string{"cycle complete", "cycle degraded", "tick complete", "tick degraded"} {
				if n := recorder.CountExact(msg); n != 0 {
					t.Errorf("%q lines = %d, want 0", msg, n)
				}
			}
			if got := lastReport(t, s).Degraded; got != tc.want {
				t.Errorf("Report.Degraded = %q, want %q", got, tc.want)
			}
		})
	}
}

// rejectingAfterFirstMapping loads successfully once - the startup reconcile
// that establishes the library snapshot and the finding set - and then refuses
// every later refresh with a plain error, no index, and the refused tag
// recorded, which is what the loader does once the persisted cache stops being
// usable. unreachableMapLoader cannot drive this: it fails from the first
// call, so no reconcile ever opens the ready gate and the loop never reaches a
// tick.
type rejectingAfterFirstMapping struct{ calls int }

func (m *rejectingAfterFirstMapping) Load(_ context.Context, prev *mapping.Cache, _ []mapping.Record) (mapping.Cache, *mapping.Index, error) {
	m.calls++
	if m.calls == 1 {
		return *prev, mapping.NewIndex(mapping.Source{Records: prev.Records}), nil
	}
	c := *prev
	c.RefusedTag, c.RefusedReason = "v2026.10.17", "refresh failed"
	return c, nil, errors.New("mapping refresh refused: indexes to no usable records")
}

// TestTickWithAnUnusableMapSkipsComparisonAndKeepsEveryRow pins three contracts
// that are all silent when they break. With no usable mapping index nothing can be
// matched, so comparing anyway would judge every entry the window carried as
// unmatched and resolve findings still true.
// The pass reports reason mapping-unusable, so its pass finished line says
// why it compared nothing. And the refused tag the mapping block shows must
// still be persisted, with the mapping observation the age rule reads.
func TestTickWithAnUnusableMapSkipsComparisonAndKeepsEveryRow(t *testing.T) {
	logger, recorder := capture.New()
	sea := &fakeSeaDex{
		entries:       seadexFrierenEntry(),
		windowEntries: seadexFrierenEntry(),
	}
	deps, store := tickDeps(logger, sea, nil, 96)
	deps.Mapping = &rejectingAfterFirstMapping{}
	s := newScout(deps)

	if healthy := timerPass(t.Context(), s); !healthy {
		t.Fatal("reconcile healthy=false, want true")
	}
	savesAfterSeed := store.saves
	store.st.Judgement, store.st.Judge = nil, nil

	if healthy := timerPass(t.Context(), s); !healthy {
		t.Fatal("tick healthy=false, want true (a restart cannot fix a mapping outage)")
	}

	if got := lastReport(t, s).Degraded; got != "mapping-unusable" {
		t.Errorf("tick Report.Degraded = %q, want mapping-unusable", got)
	}
	if n := recorder.CountExact("mapping unusable; skipping tick comparison"); n != 1 {
		t.Errorf("'mapping unusable; skipping tick comparison' emitted %d times, want 1", n)
	}
	if store.st.Judgement != nil {
		t.Errorf("the gated tick published a judgement %+v, want none (an unmatched window must not resolve a finding)", store.st.Judgement)
	}
	if store.saves != savesAfterSeed+1 {
		t.Errorf("saves = %d, want %d: a gated tick must still persist the refused tag and the mapping observation", store.saves, savesAfterSeed+1)
	}
	if got := store.st.Mapping.RefusedTag; got != "v2026.10.17" {
		t.Errorf("persisted RefusedTag = %q, want v2026.10.17", got)
	}
}

// unchangedReleaseMapping is a mapping loader that behaves like the REAL one on an
// unchanged release: same records, same tag, fresh FetchedAt (mapping.go's
// reuseCachedRecords does exactly this). The default fake returns prev untouched,
// which is not what production looks like on the ticks that find the release
// unchanged - and a test built on it cannot see a comparison that wrongly
// includes the timestamp.
type unchangedReleaseMapping struct{}

func (unchangedReleaseMapping) Load(_ context.Context, prev *mapping.Cache, _ []mapping.Record) (mapping.Cache, *mapping.Index, error) {
	c := *prev
	c.FetchedAt = time.Now()
	return c, mapping.NewIndex(mapping.Source{Records: prev.Records}), nil
}

// refreshingMapping is a mapping loader that reports a NEW release tag on
// every call, i.e. an accepted mapping refresh rather than an unchanged one.
// It is the real trigger for the write the skip below must not suppress.
type refreshingMapping struct{ calls int }

func (r *refreshingMapping) Load(_ context.Context, prev *mapping.Cache, _ []mapping.Record) (mapping.Cache, *mapping.Index, error) {
	r.calls++
	c := *prev
	c.Tag = "v2026.10." + strconv.Itoa(10+r.calls)
	return c, mapping.NewIndex(mapping.Source{Records: prev.Records}), nil
}

// TestProductiveTickRecordsNothingWhenNothingChanged pins the tick's save over
// the real store: a tick stores its window's entries, so it always saves once
// it fetched one, but a tick whose window, mapping release and memo are
// unchanged changes nothing a page shows. The loader
// returns the cached map with a fresh FetchedAt, which the store does not
// keep, so that alone changes no row.
func TestProductiveTickRecordsNothingWhenNothingChanged(t *testing.T) {
	for name, tc := range map[string]struct {
		mapping     MappingSource
		wantChanges bool
	}{
		// The window carries the mapped Frieren entry, so it matches by id and
		// needs no AniList lookup: the tick learns nothing storable.
		"an unchanged release and no renewal records nothing": {unchangedReleaseMapping{}, false},
		"an accepted mapping refresh records a change":        {&refreshingMapping{}, true},
	} {
		t.Run(name, func(t *testing.T) {
			sea := &fakeSeaDex{
				entries:       seadexFrierenEntry(),
				windowEntries: seadexFrierenEntry(),
			}
			deps, _ := tickDeps(scoutTestLogger(), sea, nil, 96)
			store := newStoreState(t)
			if err := store.Save(t.Context(), asLoaded(t, store, &State{Mapping: frierenMappingCache()})); err != nil {
				t.Fatalf("seed: %v", err)
			}
			deps.Store, deps.Mapping, deps.ConnectionsTag, deps.FiltersTag = store, tc.mapping, storedConnections(t, store), storedFilters(t, store)
			s := newScout(deps)

			if healthy := timerPass(t.Context(), s); !healthy {
				t.Fatal("reconcile healthy=false, want true")
			}
			afterReconcile := storetest.Rev(t, store.db)

			if healthy := timerPass(t.Context(), s); !healthy {
				t.Fatal("tick healthy=false, want true")
			}
			if _, window := countWindowModes(sea); window != 1 {
				t.Errorf("window fetches = %d, want 1 (the tick must have done its work)", window)
			}
			got := storetest.Rev(t, store.db) > afterReconcile
			if got != tc.wantChanges {
				t.Errorf("tick recorded a change = %v, want %v (rev %d after the reconcile's %d)",
					got, tc.wantChanges, storetest.Rev(t, store.db), afterReconcile)
			}
		})
	}
}

// cancelledLoad is a StoreState whose Loads run under a cancelled context
// once failLoads is set, as a Load a shutdown cut short does.
type cancelledLoad struct {
	*StoreState
	failLoads bool
}

func (c *cancelledLoad) Load(ctx context.Context) (State, error) {
	if c.failLoads {
		cctx, cancel := context.WithCancel(ctx)
		cancel()
		ctx = cctx
	}
	return c.StoreState.Load(ctx)
}

func TestTickAfterAFailedLoadLeavesTheStoredInputs(t *testing.T) {
	sea := &fakeSeaDex{entries: seadexFrierenEntry(), windowEntries: []seadex.Entry{windowEntry(1001, 501)}}
	deps, _ := tickDeps(scoutTestLogger(), sea, nil, 96)
	real := newStoreState(t)
	if err := real.Save(t.Context(), asLoaded(t, real, &State{Mapping: frierenMappingCache()})); err != nil {
		t.Fatalf("seed: %v", err)
	}
	store := &cancelledLoad{StoreState: real}
	deps.Store, deps.ConnectionsTag, deps.FiltersTag = store, storedConnections(t, real), storedFilters(t, real)
	s := newScout(deps)
	if healthy := timerPass(t.Context(), s); !healthy {
		t.Fatal("reconcile healthy=false, want true")
	}
	if items := libraryRows(t, real); len(items) != 1 {
		t.Fatalf("stored library after the reconcile = %+v, want the walk's one item", items)
	}
	before := storetest.Rev(t, real.db)

	store.failLoads = true
	timerPass(t.Context(), s)
	if _, window := countWindowModes(sea); window != 1 {
		t.Fatalf("window fetches = %d, want 1 (the tick must reach its save)", window)
	}
	if after := storetest.Rev(t, real.db); after != before {
		t.Errorf("the tick after a failed Load changed the store: rev %d, want %d", after, before)
	}
	if items := libraryRows(t, real); len(items) != 1 || items[0].Title != "Frieren" {
		t.Errorf("stored library after the tick = %+v, want the reconcile's Frieren item", items)
	}
}

// TestMappingWorthPersisting pins the tick's write skip: a changed release
// tag, a changed record count or a moved refused tag or reason is worth a write
// (otherwise a tick that accepted a new release re-downloads it every cycle
// until the reconcile), while a bumped FetchedAt alone is the unchanged-release
// case and is not.
func TestMappingWorthPersisting(t *testing.T) {
	base := func() mapping.Cache {
		return mapping.Cache{
			FetchedAt: time.Date(2026, 9, 1, 0, 0, 0, 0, time.UTC),
			Tag:       "v2026.10.16",
			Records:   []mapping.Record{{AniListID: 1, TvdbID: 100}},
			Mappings:  map[int]mapping.Mapping{7: {Specials: []int{2}, SpecialsTvdb: 100, SpecialsEpisodes: 1}},
		}
	}
	tests := []struct {
		mutate func(c *mapping.Cache)
		name   string
		want   bool
	}{
		{name: "unchanged", mutate: func(*mapping.Cache) {}, want: false},
		{name: "only_fetched_at_moved", mutate: func(c *mapping.Cache) { c.FetchedAt = time.Now() }, want: false},
		{name: "read_by_another_build", mutate: func(c *mapping.Cache) { c.Build = "v3.0.0-dev.2" }, want: true},
		{name: "tag_changed", mutate: func(c *mapping.Cache) { c.Tag = "v2026.10.17" }, want: true},
		{name: "record_count_changed", mutate: func(c *mapping.Cache) { c.Records = append(c.Records, mapping.Record{AniListID: 2}) }, want: true},
		{name: "refused_tag_moved", mutate: func(c *mapping.Cache) { c.RefusedTag = "v2026.10.17" }, want: true},
		{name: "refused_reason_moved", mutate: func(c *mapping.Cache) { c.RefusedReason = "refresh failed" }, want: true},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			prev, next := base(), base()
			tc.mutate(&next)
			if got := mappingWorthPersisting(&prev, &next); got != tc.want {
				t.Errorf("mappingWorthPersisting(%s) = %v, want %v", tc.name, got, tc.want)
			}
		})
	}
}

func (*rejectingAfterFirstMapping) Index(_ context.Context, c *mapping.Cache) *mapping.Index {
	return cacheIndex(c)
}

func (unchangedReleaseMapping) Index(_ context.Context, c *mapping.Cache) *mapping.Index {
	return cacheIndex(c)
}

func (*refreshingMapping) Index(_ context.Context, c *mapping.Cache) *mapping.Index {
	return cacheIndex(c)
}
