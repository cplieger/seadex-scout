package scout

import (
	"context"
	"errors"
	"log/slog"
	"slices"
	"testing"
	"time"

	"github.com/cplieger/arrapi/v4/sonarr"
	"github.com/cplieger/go/slogx/capture"
	"github.com/cplieger/seadex-scout/internal/anilist"
	"github.com/cplieger/seadex-scout/internal/arrwalk"
	"github.com/cplieger/seadex-scout/internal/degradation"
	"github.com/cplieger/seadex-scout/internal/healthstate"
	"github.com/cplieger/seadex-scout/internal/indexer"
	"github.com/cplieger/seadex-scout/internal/library"
	"github.com/cplieger/seadex-scout/internal/mapping"
	"github.com/cplieger/seadex-scout/internal/match"
	"github.com/cplieger/seadex-scout/internal/passes"
	"github.com/cplieger/seadex-scout/internal/seadex"
	"github.com/cplieger/seadex-scout/internal/store"
)

// TestCycleWalkFailureOfEveryArrStoresOnlyItsWalks pins the walk rule's
// gated arm: when every configured arr's walk fails the pass cannot
// establish its set, so it rebuilds no feed, saves only its walks and a
// degraded, uncompared finish, keeps the stored library, and closes healthy
// with reason walk-failed.
func TestCycleWalkFailureOfEveryArrStoresOnlyItsWalks(t *testing.T) {
	logger, recorder := capture.New()
	feed := &fakeFeed{}
	store := &fakeStore{st: State{
		Mapping: frierenMappingCache(),
		Library: library.Snapshot{Items: []library.Item{{Arr: library.ArrSonarr, ArrID: 7, Title: "Frieren", TvdbID: 123}}},
	}}
	s := newScout(&Deps{
		Logger:  logger,
		Store:   store,
		Library: arrwalk.NewWalker(&arrwalk.Config{Sonarr: onePass{&fakeSonarr{listErr: errors.New("sonarr down")}}, Logger: scoutTestLogger()}),
		Mapping: fakeMapping{},
		SeaDex:  &fakeSeaDex{entries: seadexFrierenEntry()},
		Feed:    feed,
	})

	if healthy := timerPass(t.Context(), s); !healthy {
		t.Fatal("Cycle healthy=false, want true: every arr's walk failing is degraded, not the app's fault")
	}
	if f := store.st.Finish; f == nil || f.Result != passes.ResultDegraded || f.Compared || !slices.Equal(f.Reasons, []string{"walk-failed"}) {
		t.Errorf("finish = %+v, want degraded, walk-failed, not compared", f)
	}
	if feed.calls != 0 {
		t.Errorf("feed Rebuild calls = %d, want 0 (a pass that cannot establish its set changes no feed row)", feed.calls)
	}
	if store.saves != 1 || !store.st.KeepInputs || store.st.Judgement != nil || store.st.Catalogue != nil {
		t.Errorf("saves = %d, KeepInputs %v, judgement %v, catalogue %v; want one save of no input and no copy (a pass that cannot establish its set stores only its walks)",
			store.saves, store.st.KeepInputs, store.st.Judgement != nil, store.st.Catalogue != nil)
	}
	if got := store.st.Arrs[library.ArrSonarr].Walk; got != healthstate.WalkFailed {
		t.Errorf("sonarr walk = %q, want %q", got, healthstate.WalkFailed)
	}
	if len(store.st.Library.Items) != 1 || store.st.Library.Items[0].Title != "Frieren" {
		t.Errorf("stored library = %+v, want it as it was", store.st.Library)
	}
	if n := recorder.CountLevel(slog.LevelWarn, "library walk failed; that arr's library stays as last read"); n != 1 {
		t.Errorf("walk-failure WARN count = %d, want 1", n)
	}
	if n := recorder.CountLevel(slog.LevelError, ""); n != 0 {
		t.Errorf("ERROR lines = %d, want 0 (a failed walk is WARN; the arr's problem is the ERROR)", n)
	}
	if reasons := degradedReasons(t, s); len(reasons) != 1 || reasons[0] != "walk-failed" {
		t.Errorf("degraded reasons = %v, want [walk-failed]", reasons)
	}
}

// TestCycleEmptyWalkWarnsAtEveryPass pins the empty walk's one line: every
// full check whose arr lists no item logs one WARN, also once the streak has
// turned the arr Failing with library-walk-empty, and never an ERROR.
func TestCycleEmptyWalkWarnsAtEveryPass(t *testing.T) {
	logger, recorder := capture.New()
	store := &fakeStore{st: State{
		Mapping: frierenMappingCache(),
		Arrs: map[string]healthstate.ArrFacts{
			library.ArrSonarr: {Walk: healthstate.WalkEmpty, EmptyStreak: degradation.ReconcileEscalationThreshold - 1, Configured: true},
		},
	}}
	s := newScout(&Deps{
		Logger:  logger,
		Store:   store,
		Library: arrwalk.NewWalker(&arrwalk.Config{Sonarr: onePass{&fakeSonarr{}}, Logger: scoutTestLogger()}),
		Mapping: fakeMapping{},
		SeaDex:  &fakeSeaDex{entries: seadexFrierenEntry()},
	})

	if healthy := timerPass(t.Context(), s); !healthy {
		t.Fatal("Cycle healthy=false, want true: an empty walk is degraded")
	}
	want := healthstate.Verdict{State: healthstate.Failing, Reason: "walk_empty", Condition: degradation.LibraryWalkEmpty}
	if got := healthstate.Arr(new(store.st.Arrs[library.ArrSonarr])); got != want {
		t.Errorf("sonarr verdict = %+v, want %+v", got, want)
	}
	if n := recorder.CountLevel(slog.LevelWarn, "library walk listed no item"); n != 1 {
		t.Errorf("empty-walk WARN count = %d, want 1", n)
	}
	if n := recorder.CountLevel(slog.LevelError, ""); n != 0 {
		t.Errorf("ERROR lines = %d, want 0", n)
	}
}

// TestCycleSeaDexFailureFeedsFromTheStoredCatalogue: with SeaDex down the feed is
// built from the entries the copies are judged from, the stored ones, and before
// any were stored it is left as it is.
func TestCycleSeaDexFailureFeedsFromTheStoredCatalogue(t *testing.T) {
	for _, tc := range []struct {
		name   string
		stored []seadex.Entry
	}{
		{name: "a stored catalogue", stored: seadexFrierenEntry()},
		{name: "none stored yet"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			logger := scoutTestLogger()
			feed := &fakeFeed{}
			sonarr := &fakeSonarr{series: []sonarr.Series{{ID: 7, Title: "Frieren", IDs: sonarr.ExternalIDs{TVDB: 123}, Year: 2023}}}
			s := newScout(&Deps{
				Logger:  logger,
				Store:   &fakeStore{st: State{Mapping: frierenMappingCache(), StoredCatalogue: tc.stored}},
				Library: arrwalk.NewWalker(&arrwalk.Config{Sonarr: onePass{sonarr}, Logger: logger}),
				Mapping: fakeMapping{},
				SeaDex:  &fakeSeaDex{err: errors.New("seadex down")},
				Feed:    feed,
			})

			if healthy := timerPass(t.Context(), s); !healthy {
				t.Fatal("Cycle healthy=false, want true (a SeaDex failure is degraded, not unhealthy)")
			}
			if want := min(1, len(tc.stored)); feed.calls != want || feed.entries != len(tc.stored) {
				t.Errorf("the feed was built %d times, last from %d entries; want %d from %d", feed.calls, feed.entries, want, len(tc.stored))
			}
		})
	}
}

// TestCycleUnusableMapSkipsFeedRebuild pins the unusable-map arm of the feed
// gate: a mapping load failure with no usable cached index (NOT a
// mapping.StaleMapError) must keep the previous feed, exactly like a failed
// SeaDex fetch - rebuilding would classify every entry as anime and silently
// drop all SeaDex movies from Radarr's RSS view.
func TestCycleUnusableMapSkipsFeedRebuild(t *testing.T) {
	logger := scoutTestLogger()
	feed := &fakeFeed{}
	sonarr := &fakeSonarr{series: []sonarr.Series{{ID: 7, Title: "Frieren", IDs: sonarr.ExternalIDs{TVDB: 123}, Year: 2023}}}
	s := newScout(&Deps{
		Logger:  logger,
		Store:   &fakeStore{},
		Library: arrwalk.NewWalker(&arrwalk.Config{Sonarr: onePass{sonarr}, Logger: logger}),
		// Empty state + unreachable mapping: the load fails with nothing stale to
		// fall back on, so the map is unusable (not a StaleMapError).
		Mapping: unreachableMapLoader(t, logger),
		SeaDex:  &fakeSeaDex{entries: seadexFrierenEntry()},
		Feed:    feed,
	})

	if healthy := timerPass(t.Context(), s); !healthy {
		t.Fatal("Cycle healthy=false, want true (an unusable map is degraded, not unhealthy)")
	}
	if feed.calls != 0 {
		t.Errorf("feed Rebuild calls = %d, want 0 (an unusable map keeps the previous feed)", feed.calls)
	}
}

// TestCycleFeedRebuildErrorIsNonFatal pins the feed-failure isolation: a
// Rebuild error is logged and the compare half of the cycle still completes
// (healthy, state baselined), so a broken feed write can never take down the
// monitoring half.
func TestCycleFeedRebuildErrorIsNonFatal(t *testing.T) {
	logger, recorder := capture.New()
	feed := &fakeFeed{err: errors.New("disk full")}
	store := &fakeStore{st: State{
		Mapping: frierenMappingCache(),
	}}
	sonarr := &fakeSonarr{
		series: []sonarr.Series{{ID: 7, Title: "Frieren", IDs: sonarr.ExternalIDs{TVDB: 123}, Year: 2023}},
		files: map[int][]sonarr.EpisodeFile{
			7: {{Season: 1, ReleaseGroup: "Erai-raws"}},
		},
	}
	s := newScout(&Deps{
		Logger:       logger,
		Store:        store,
		Library:      arrwalk.NewWalker(&arrwalk.Config{Sonarr: onePass{sonarr}, Logger: logger}),
		Mapping:      fakeMapping{},
		SeaDex:       &fakeSeaDex{entries: seadexFrierenEntry()},
		Matcher:      match.New(match.Config{AniList: notFoundAniList{}, Logger: logger}),
		AniListStats: aniStatsFn(anilist.NewClient(noNetworkClient(), "http://unused.invalid/gql", anilist.WithRate(1), anilist.WithLogger(logger))),
		Feed:         feed,
	})

	if healthy := timerPass(t.Context(), s); !healthy {
		t.Fatal("Cycle healthy=false, want true when only the feed rebuild fails")
	}
	if feed.calls != 1 {
		t.Errorf("feed Rebuild calls = %d, want 1", feed.calls)
	}
	if n := recorder.CountExact("indexer feed rebuild failed; keeping previous feed"); n != 1 {
		t.Errorf("feed-rebuild failure log count = %d, want exactly 1", n)
	}
	warns := recorder.CountLevel(slog.LevelWarn, "indexer feed rebuild failed; keeping previous feed")
	if warns != 1 {
		t.Errorf("feed-rebuild failure WARN count = %d, want exactly 1", warns)
	}
}

// probingFeed records what the FeedInfo Cycle hands to Rebuild reports for a
// movie record, a series record and an id absent from the index.
type probingFeed struct {
	got map[int]indexer.EntryInfo
}

func (p *probingFeed) Catalogue(_ context.Context, _ []seadex.Entry, info indexer.FeedInfo) (*indexer.Publication, error) {
	p.got = map[int]indexer.EntryInfo{
		100: info.Entry(100),
		200: info.Entry(200),
		999: info.Entry(999),
	}
	return nil, nil
}

// Rebuild and RebuildIn are unreachable in this fake's tests (they all
// reconcile) but must exist to satisfy the seam; they record nothing so a
// misrouted dispatch shows up as an empty got map rather than a
// plausible-looking one.
func (*probingFeed) Rebuild(context.Context, []seadex.Entry, indexer.FeedInfo) (*indexer.Publication, error) {
	return nil, nil
}

func (*probingFeed) RebuildIn(context.Context, *store.ReadTx, []seadex.Entry, indexer.FeedInfo) (*indexer.Publication, error) {
	return nil, nil
}

// TestCycleFeedInfoClassifiesViaMappingIndex pins the per-show metadata closure
// Cycle hands the feed writer: Kind must be KindMovie for a TMDB-routed record,
// KindSeries for a TVDB-routed one, and KindUnknown for an unmapped id (which renders
// as the safe Anime default) - a wrong kind silently moves entries between Radarr's Movies
// (2000) and Sonarr's Anime (5070) RSS categories - and the TV record's
// mapped TVDB season must ride along for the season marker.
func TestCycleFeedInfoClassifiesViaMappingIndex(t *testing.T) {
	logger := scoutTestLogger()
	feed := &probingFeed{}
	// The persisted cache echoed by fakeMapping is exactly these two records,
	// so the index the info closure reads is fully controlled.
	store := &fakeStore{st: State{
		Mapping: mapping.Cache{FetchedAt: time.Now(), Records: []mapping.Record{
			{AniListID: 100, TmdbMovies: []int{900}},
			{AniListID: 200, TvdbID: 123, SeasonTvdb: 2},
		}},
	}}
	s := newScout(&Deps{
		Logger:  logger,
		Store:   store,
		Library: arrwalk.NewWalker(&arrwalk.Config{Sonarr: onePass{frierenSonarr()}, Logger: logger}),
		Mapping: fakeMapping{},
		SeaDex:  &fakeSeaDex{entries: seadexFrierenEntry()},
		Matcher: match.New(match.Config{AniList: notFoundAniList{}, Logger: logger}),
		Feed:    feed,
	})

	timerPass(t.Context(), s)
	if feed.got == nil {
		t.Fatal("feed Rebuild was not called")
	}
	for id, want := range map[int]indexer.MediaKind{100: indexer.KindMovie, 200: indexer.KindSeries, 999: indexer.KindUnknown} {
		if got := feed.got[id].Kind; got != want {
			t.Errorf("info(%d).Kind = %v, want %v", id, got, want)
		}
	}
	if got := feed.got[200]; got.Season != 2 || !got.SeasonKnown {
		t.Errorf("info(200) season = %d (known %v), want a resolved season 2 (the mapped season must reach the season marker)", got.Season, got.SeasonKnown)
	}
}

// cancellingFeed cancels the shared cycle context from inside Rebuild and
// then fails it, modelling a SIGTERM/redeploy landing while the feed rebuild
// is writing.
type cancellingFeed struct{ cancel context.CancelFunc }

func (c *cancellingFeed) Catalogue(context.Context, []seadex.Entry, indexer.FeedInfo) (*indexer.Publication, error) {
	c.cancel()
	return nil, context.Canceled
}

func (c *cancellingFeed) Rebuild(context.Context, []seadex.Entry, indexer.FeedInfo) (*indexer.Publication, error) {
	c.cancel()
	return nil, context.Canceled
}

func (c *cancellingFeed) RebuildIn(context.Context, *store.ReadTx, []seadex.Entry, indexer.FeedInfo) (*indexer.Publication, error) {
	c.cancel()
	return nil, context.Canceled
}

// TestCycleShutdownDuringFeedRebuildStaysSilent pins the shutdown arm of
// rebuildFeed's failure log: a Rebuild that failed because the cycle context
// was cancelled mid-write (a redeploy) must NOT emit the "indexer feed
// rebuild failed" WARN - that would misattribute a routine shutdown to a feed
// fault (the same contract every other shutdown arm in this suite pins). The
// cycle then closes via the shutdown-during-matching WARN, healthy, with
// prior findings preserved.
func TestCycleShutdownDuringFeedRebuildStaysSilent(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	logger, recorder := capture.New()
	feed := &cancellingFeed{cancel: cancel}
	store := &fakeStore{st: State{
		Mapping: seasonlessMappingCache(),
	}}
	sonarr := &fakeSonarr{series: []sonarr.Series{{ID: 7, Title: "Frieren", IDs: sonarr.ExternalIDs{TVDB: 123}, Year: 2023}}}
	s := newScout(&Deps{
		Logger:  logger,
		Store:   store,
		Library: arrwalk.NewWalker(&arrwalk.Config{Sonarr: onePass{sonarr}, Logger: scoutTestLogger()}),
		Mapping: fakeMapping{},
		SeaDex:  &fakeSeaDex{entries: []seadex.Entry{{AniListID: 999}}},
		Matcher: match.New(match.Config{AniList: degradedMatcherAniList{}, Logger: scoutTestLogger()}),
		Feed:    feed,
	})

	if healthy := timerPass(ctx, s); !healthy {
		t.Fatal("Cycle healthy=false, want true (a shutdown mid-feed-rebuild is not an ingest failure)")
	}
	if n := recorder.CountExact("indexer feed rebuild failed; keeping previous feed"); n != 0 {
		t.Errorf("feed-failure WARN fired %d times during a shutdown, want 0 (a cancelled rebuild is the shutdown, not a feed fault)", n)
	}
	if n := recorder.CountExact("cycle interrupted by shutdown during matching"); n != 1 {
		t.Errorf("shutdown WARN count = %d, want 1", n)
	}
}

// TestCycleUnusableMapWithSeaDexOutageWarnsFeedKept pins the mapping-unusable
// arm's feed-outage contract: with a feed configured, a cycle whose map is
// unusable AND whose SeaDex fetch failed silently kept the previous feed - the
// SeaDex WARN must still fire so the double outage does not read as
// mapping-only, while the unusable-map gate's own WARN, degraded reason and
// no-rebuild behavior are unchanged.
func TestCycleUnusableMapWithSeaDexOutageWarnsFeedKept(t *testing.T) {
	tests := []struct {
		name     string
		seadex   *fakeSeaDex
		stored   State
		wantWarn string
	}{
		{
			name:     "seadex fetch fails",
			seadex:   &fakeSeaDex{err: errors.New("seadex down")},
			wantWarn: "seadex fetch failed; skipping comparison, copies kept as stored",
		},
		{
			// A stored catalogue would re-judge the copies, but the unusable map
			// stops the pass before any comparison.
			name:   "seadex fetch fails with a stored catalogue",
			seadex: &fakeSeaDex{err: errors.New("seadex down")},
			stored: State{
				StoredCatalogue:   []seadex.Entry{{AniListID: 999}},
				StoredCatalogueAt: time.Date(2026, 11, 1, 0, 0, 0, 0, time.UTC),
			},
			wantWarn: "seadex fetch failed; skipping comparison, copies kept as stored",
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			logger, recorder := capture.New()
			feed, stored := &fakeFeed{}, tc.stored
			stored.Policy.Switches.Nyaa = true
			sonarr := &fakeSonarr{series: []sonarr.Series{{ID: 7, Title: "Frieren", IDs: sonarr.ExternalIDs{TVDB: 123}, Year: 2023}}}
			s := newScout(&Deps{
				Logger:  logger,
				Store:   &fakeStore{st: stored},
				Library: arrwalk.NewWalker(&arrwalk.Config{Sonarr: onePass{sonarr}, Logger: scoutTestLogger()}),
				// No mapping cache + unreachable mapping: the load fails with
				// nothing stale to fall back on, so the map is unusable.
				Mapping: unreachableMapLoader(t, scoutTestLogger()),
				SeaDex:  tc.seadex,
				Feed:    feed,
			})

			if healthy := timerPass(t.Context(), s); !healthy {
				t.Fatal("Cycle healthy=false, want true (an unusable map is degraded, not unhealthy)")
			}
			if feed.calls != 0 {
				t.Errorf("feed Rebuild calls = %d, want 0 (nothing to rebuild from)", feed.calls)
			}
			if n := recorder.CountExact(tc.wantWarn); n != 1 {
				t.Errorf("%q count = %d, want 1 (a mapping + SeaDex double outage must not read as mapping-only)", tc.wantWarn, n)
			}
			if n := recorder.CountExact("mapping unusable; skipping comparison, copies kept as stored"); n != 1 {
				t.Errorf("unusable-map WARN count = %d, want 1", n)
			}
			// Same signal the SeaDex-outage line carries: with a feed wired, the
			// arrs keep being served the PREVIOUS curation through the outage, and
			// this attribute is the only place the line says so.
			if kept, ok := recordAttr(recorder, "mapping unusable; skipping comparison, copies kept as stored", "feed_kept"); !ok || kept != "true" {
				t.Errorf("unusable-map WARN feed_kept = %q (found=%t), want \"true\"", kept, ok)
			}
			if reasons := degradedReasons(t, s); len(reasons) != 1 || reasons[0] != "mapping-unusable" {
				t.Errorf("degraded reasons = %v, want [mapping-unusable]", reasons)
			}
		})
	}
}

// TestSeaDexFailureLogCarriesFeedKept pins the feed_kept attribute on the
// SeaDex-outage log line: it is the only signal telling an operator whether
// the arrs are still being served the PREVIOUS Torznab curation feed through
// the outage, so an inverted or dropped boolean sends them triaging an
// alert-only deployment as if a feed were stale (or the reverse) with nothing
// else in the line to contradict it.
func TestSeaDexFailureLogCarriesFeedKept(t *testing.T) {
	tests := []struct {
		name     string
		want     string
		switches indexer.Switches
	}{
		{name: "feed configured", switches: indexer.Switches{Nyaa: true}, want: "true"},
		{name: "alert-only deployment", want: "false"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			logger, recorder := capture.New()
			sonarr := &fakeSonarr{series: []sonarr.Series{{ID: 7, Title: "Frieren", IDs: sonarr.ExternalIDs{TVDB: 123}, Year: 2023}}}
			s := newScout(&Deps{
				Logger:  logger,
				Store:   &fakeStore{st: State{Mapping: frierenMappingCache(), Policy: Policy{Switches: tc.switches}}},
				Library: arrwalk.NewWalker(&arrwalk.Config{Sonarr: onePass{sonarr}, Logger: scoutTestLogger()}),
				Mapping: fakeMapping{},
				SeaDex:  &fakeSeaDex{err: errors.New("seadex down")},
			})

			if healthy := timerPass(t.Context(), s); !healthy {
				t.Fatal("Cycle healthy=false, want true (a SeaDex outage is degraded, not unhealthy)")
			}
			got, ok := recordAttr(recorder, "seadex fetch failed; skipping comparison, copies kept as stored", "feed_kept")
			if !ok || got != tc.want {
				t.Errorf("seadex-failure feed_kept = %q (found=%t), want %q", got, ok, tc.want)
			}
		})
	}
}

func frierenSonarr() *fakeSonarr {
	return &fakeSonarr{
		series: []sonarr.Series{{ID: 7, Title: "Frieren", IDs: sonarr.ExternalIDs{TVDB: 123}, Year: 2023}},
		files:  map[int][]sonarr.EpisodeFile{7: {{Season: 1, ReleaseGroup: "Erai-raws"}}},
	}
}
