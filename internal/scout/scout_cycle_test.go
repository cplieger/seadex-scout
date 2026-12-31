package scout

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"strconv"
	"testing"
	"time"

	"github.com/cplieger/arrapi/v4"
	"github.com/cplieger/arrapi/v4/sonarr"
	"github.com/cplieger/go/core/slogx/capture"
	"github.com/cplieger/go/httpclient/v2"
	"github.com/cplieger/seadex-scout/internal/anilist"
	"github.com/cplieger/seadex-scout/internal/arrwalk"
	"github.com/cplieger/seadex-scout/internal/callfail"
	"github.com/cplieger/seadex-scout/internal/degradation"
	"github.com/cplieger/seadex-scout/internal/healthstate"
	"github.com/cplieger/seadex-scout/internal/library"
	"github.com/cplieger/seadex-scout/internal/mapping"
	"github.com/cplieger/seadex-scout/internal/match"
	"github.com/cplieger/seadex-scout/internal/passes"
	"github.com/cplieger/seadex-scout/internal/seadex"
	"github.com/cplieger/seadex-scout/internal/seadexapi"
	"github.com/cplieger/seadex-scout/internal/view"
)

// Exact-message assertions use capture.Recorder.CountExact: a substring match
// would false-pass on a superstring message.

type degradedMatcherAniList struct{}

func (degradedMatcherAniList) Fetch(context.Context, int) (anilist.Media, error) {
	return anilist.Media{}, context.DeadlineExceeded
}

func (degradedMatcherAniList) FetchMany(context.Context, []int) (anilist.BatchResult, error) {
	return anilist.BatchResult{}, context.DeadlineExceeded
}

type notFoundAniList struct{}

func (notFoundAniList) Fetch(context.Context, int) (anilist.Media, error) {
	return anilist.Media{}, anilist.ErrNotFound
}

func (notFoundAniList) FetchMany(_ context.Context, ids []int) (anilist.BatchResult, error) {
	verdicts := make(map[int]anilist.Verdict, len(ids))
	for _, id := range ids {
		verdicts[id] = anilist.VerdictAbsent
	}
	return anilist.BatchResult{Media: map[int]anilist.Media{}, Verdicts: verdicts}, nil
}

// TestCycleMappingUnusableReportsNothing pins the unusable-map degrade
// branch: when the refresh is refused and no cached map exists, the cycle is
// degraded-but-healthy, saves only the refreshed library snapshot,
// and judges nothing, since an empty judgement would resolve every finding that
// is still true.
func TestCycleMappingUnusableReportsNothing(t *testing.T) {
	logger := scoutTestLogger()
	store := &fakeStore{}
	sonarr := &fakeSonarr{series: []sonarr.Series{{ID: 7, Title: "Frieren", IDs: sonarr.ExternalIDs{TVDB: 123}, Year: 2023}}}
	s := newScout(&Deps{
		Logger:  logger,
		Store:   store,
		Library: arrwalk.NewWalker(&arrwalk.Config{Sonarr: onePass{sonarr}, Logger: scoutTestLogger()}),
		Mapping: refusedReleaseMapLoader(t, scoutTestLogger()),
		SeaDex:  &fakeSeaDex{entries: []seadex.Entry{{AniListID: 154587}}},
	})

	if healthy := timerPass(t.Context(), s); !healthy {
		t.Fatal("Cycle healthy=false, want true when the map is unusable (degraded, not unhealthy)")
	}
	loaded := store.st
	if got := judgedFindings(store.st.Judgement); len(got) != 0 {
		t.Errorf("unusable-map cycle judged %v, want nothing (the gate runs no compare)", got)
	}
	// A pass that cannot establish its set writes no library row.
	if len(loaded.Library.Items) != 0 {
		t.Errorf("library snapshot = %+v, want the stored (empty) one kept", loaded.Library)
	}
}

// TestCycleSavePersistsSanitizedArrURL pins the persistence trust boundary: a
// full check saves the refreshed library snapshot through the real store, so
// a credentialed public_url-derived ArrURL never lands raw in it, while the
// rest of the item survives intact.
func TestCycleSavePersistsSanitizedArrURL(t *testing.T) {
	logger := scoutTestLogger()
	store := newStoreState(t)
	if err := store.Save(t.Context(), asLoaded(t, store, &State{Mapping: frierenMappingCache()})); err != nil {
		t.Fatalf("seed state: %v", err)
	}
	sonarr := &fakeSonarr{series: []sonarr.Series{{ID: 7, Title: "Frieren", TitleSlug: "frieren", IDs: sonarr.ExternalIDs{TVDB: 123}, Year: 2023}}}
	s := newScout(&Deps{
		Logger: logger,
		Store:  store,
		Library: arrwalk.NewWalker(&arrwalk.Config{
			Sonarr: onePass{sonarr}, Logger: logger, SonarrURL: "https://user:pass@sonarr.example",
		}),
		ConnectionsTag: storedConnections(t, store), FiltersTag: storedFilters(t, store),
		Mapping: fakeMapping{},
		SeaDex:  &fakeSeaDex{entries: seadexFrierenEntry()},
		Matcher: match.New(match.Config{AniList: notFoundAniList{}, Logger: logger}),
	})

	if healthy := timerPass(t.Context(), s); !healthy {
		t.Fatal("Cycle healthy=false, want true")
	}
	saved, err := store.Load(t.Context())
	if err != nil {
		t.Fatalf("Load after degraded cycle: %v", err)
	}
	if len(saved.Library.Items) != 1 {
		t.Fatalf("saved library items = %d, want 1", len(saved.Library.Items))
	}
	it := saved.Library.Items[0]
	if it.ArrURL != "https://sonarr.example/series/frieren" {
		t.Errorf("saved ArrURL = %q, want the credential stripped", it.ArrURL)
	}
	if it.Title != "Frieren" || it.Arr != library.ArrSonarr || it.ArrID != 7 {
		t.Errorf("saved item = %+v, want Title/Arr/ArrID untouched by sanitization", it)
	}
}

// TestAPassComparesTheConnectionsItsWalkWasBuiltFrom: a full check whose
// arr walk was built from the Connections part stored when it publishes
// publishes; one built from an older part, the save's reconfigure landing
// after the pass took its walk, publishes nothing and asks for a re-evaluate.
func TestAPassComparesTheConnectionsItsWalkWasBuiltFrom(t *testing.T) {
	for _, tc := range []struct {
		name        string
		savedBehind bool
	}{
		{name: "a walk built from the stored part publishes"},
		{name: "a walk built before a connections save is overtaken", savedBehind: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			logger := scoutTestLogger()
			store := newStoreState(t)
			if err := store.Save(t.Context(), asLoaded(t, store, &State{Mapping: frierenMappingCache()})); err != nil {
				t.Fatalf("seed state: %v", err)
			}
			built := storedConnections(t, store)
			if tc.savedBehind {
				saveConnections(t, store, "http://sonarr.example.net", "")
			}
			sonarr := &fakeSonarr{series: []sonarr.Series{{ID: 7, Title: "Frieren", TitleSlug: "frieren", IDs: sonarr.ExternalIDs{TVDB: 123}, Year: 2023}}}
			s := newScout(&Deps{
				Logger:         logger,
				Store:          store,
				Library:        arrwalk.NewWalker(&arrwalk.Config{Sonarr: onePass{sonarr}, Logger: logger}),
				ConnectionsTag: built, FiltersTag: storedFilters(t, store),
				Mapping: fakeMapping{},
				SeaDex:  &fakeSeaDex{entries: seadexFrierenEntry()},
				Matcher: match.New(match.Config{AniList: notFoundAniList{}, Logger: logger}),
			})
			rep := s.Run(t.Context(), passes.Request{Kind: passes.KindFull})
			if rep.Failed || rep.Reevaluate != tc.savedBehind {
				t.Errorf("the full check = %+v, want healthy with Reevaluate %t", rep, tc.savedBehind)
			}
			saved, err := store.Load(t.Context())
			if err != nil {
				t.Fatal(err)
			}
			if got, want := len(saved.Library.Items), map[bool]int{false: 1, true: 0}[tc.savedBehind]; got != want {
				t.Errorf("stored library items = %d, want %d", got, want)
			}
		})
	}
}

// TestCycleAniListDegradedComparesMajorityAndPreservesAffected pins the
// scoped AniList degradation contract (test a of mc-degradation-scoping): one
// transient lookup failure among N entries no longer suppresses the whole
// cycle's findings. The ID-resolved majority (which needs no lookup) compares
// and emits normally, and the cycle closes healthy and degraded with reason
// anilist-degraded. The carry-forward of the affected entry's own row is pinned
// by TestCycleReportCarriesForwardIncompleteEvidence.
func TestCycleAniListDegradedComparesMajority(t *testing.T) {
	logger, _ := capture.New()
	store := &fakeStore{st: State{
		Mapping: mapping.Cache{FetchedAt: time.Now(), Records: []mapping.Record{
			{AniListID: 154587, TvdbID: 123, SeasonTvdb: 1},
			// Id-less record (a split AniList<->arr mapping): the entry NEEDS
			// the AniList title lookup, which fails transiently this cycle.
			{AniListID: 222},
		}},
	}}
	sonarr := &fakeSonarr{
		series: []sonarr.Series{
			{ID: 7, Title: "Frieren", IDs: sonarr.ExternalIDs{TVDB: 123}, Year: 2023},
			{ID: 8, Title: "Idless Show", IDs: sonarr.ExternalIDs{TVDB: 124}, Year: 2024},
		},
		files: map[int][]sonarr.EpisodeFile{
			7: {{Season: 1, ReleaseGroup: "Erai-raws"}},
			8: {{Season: 1, ReleaseGroup: "Erai-raws"}},
		},
	}
	entries := append(seadexFrierenEntry(), seadex.Entry{
		AniListID: 222,
		Torrents: []seadex.Torrent{{
			ReleaseGroup: "SubsPlease",
			Tracker:      "Nyaa",
			InfoHash:     "def",
			URL:          "https://nyaa.si/view/2",
			IsBest:       true,
			Files:        []seadex.File{{Name: "Idless Show S01E01 1080p.mkv", Length: 1}},
		}},
	})
	s := newScout(&Deps{
		Logger:       logger,
		Store:        store,
		Library:      arrwalk.NewWalker(&arrwalk.Config{Sonarr: onePass{sonarr}, Logger: scoutTestLogger()}),
		Mapping:      fakeMapping{},
		SeaDex:       &fakeSeaDex{entries: entries},
		Matcher:      match.New(match.Config{AniList: degradedMatcherAniList{}, Logger: scoutTestLogger()}),
		AniListStats: aniStatsFn(anilist.NewClient(noNetworkClient(), "http://unused.invalid/gql", anilist.WithRate(1), anilist.WithLogger(scoutTestLogger()))),
	})

	if healthy := timerPass(t.Context(), s); !healthy {
		t.Fatal("Cycle healthy=false, want true when AniList is transiently degraded")
	}
	// The unaffected majority's finding (Frieren, resolved by ID with no
	// AniList lookup) must emit normally instead of being suppressed.
	if n := len(judgedFindings(store.st.Judgement)); n != 1 {
		t.Errorf("majority finding notification count = %d, want 1 (the compare must run on the unaffected entries)", n)
	}
	if reasons := degradedReasons(t, s); len(reasons) != 1 || reasons[0] != "anilist-degraded" {
		t.Errorf("degraded reasons = %v, want [anilist-degraded]", reasons)
	}
}

// TestCycleEmptySeaDexEntriesReportsNothing pins the anomalous empty-but-non-
// error SeaDex response path: a successful fetch with totalPages=1 and an empty
// items array must judge nothing, since an empty judgement would resolve every
// finding that is still true, while staying healthy.
func TestCycleEmptySeaDexEntriesReportsNothing(t *testing.T) {
	logger := scoutTestLogger()
	store := &fakeStore{st: State{
		Mapping: frierenMappingCache(),
	}}
	sonarr := &fakeSonarr{series: []sonarr.Series{{ID: 7, Title: "Frieren", IDs: sonarr.ExternalIDs{TVDB: 123}, Year: 2023}}}
	s := newScout(&Deps{
		Logger:       logger,
		Store:        store,
		Library:      arrwalk.NewWalker(&arrwalk.Config{Sonarr: onePass{sonarr}, Logger: logger}),
		Mapping:      fakeMapping{},
		SeaDex:       &fakeSeaDex{},
		Matcher:      match.New(match.Config{AniList: notFoundAniList{}, Logger: logger}),
		AniListStats: aniStatsFn(anilist.NewClient(noNetworkClient(), "http://unused.invalid/gql", anilist.WithRate(1), anilist.WithLogger(logger))),
	})

	if healthy := timerPass(t.Context(), s); !healthy {
		t.Fatal("Cycle healthy=false, want true when SeaDex returns an anomalous empty result")
	}
	loaded := store.st
	// A pass that cannot establish its set writes no library row.
	if len(loaded.Library.Items) != 0 {
		t.Errorf("library snapshot = %+v, want the stored (empty) one kept", loaded.Library)
	}
	if got := judgedFindings(store.st.Judgement); len(got) != 0 {
		t.Errorf("empty-SeaDex cycle judged %v, want nothing", got)
	}
}

// TestCyclePartialWalkComparesCleanSubset pins the
// per-item Partial-aware compare: a walk where one series' episode fetch
// failed (a Failed placeholder item) and one walked cleanly must still run the
// compare on the clean item (its finding is emitted) and close the cycle
// degraded with reason partial-walk. The failed item's own carry-forward is pinned by
// TestCycleReportCarriesForwardIncompleteEvidence.
func TestCyclePartialWalkComparesCleanSubset(t *testing.T) {
	logger, _ := capture.New()
	store := &fakeStore{st: State{
		Mapping: mapping.Cache{FetchedAt: time.Now(), Records: []mapping.Record{
			{AniListID: 154587, TvdbID: 123, SeasonTvdb: 1},
			{AniListID: 222, TvdbID: 124, SeasonTvdb: 1},
		}},
	}}
	sonarr := &flakySonarr{
		series: []sonarr.Series{
			{ID: 7, Title: "Frieren", IDs: sonarr.ExternalIDs{TVDB: 123}, Year: 2023},
			{ID: 8, Title: "Broken Series", IDs: sonarr.ExternalIDs{TVDB: 124}, Year: 2024},
		},
		files: map[int][]sonarr.EpisodeFile{
			7: {{Season: 1, ReleaseGroup: "Erai-raws"}},
		},
		failEpisodes: map[int]bool{8: true},
	}
	entries := append(seadexFrierenEntry(), seadex.Entry{
		AniListID: 222,
		Torrents: []seadex.Torrent{{
			ReleaseGroup: "SubsPlease",
			Tracker:      "Nyaa",
			InfoHash:     "def",
			URL:          "https://nyaa.si/view/2",
			IsBest:       true,
			Files:        []seadex.File{{Name: "Broken Series S01E01 1080p.mkv", Length: 1}},
		}},
	})
	s := newScout(&Deps{
		Logger:       logger,
		Store:        store,
		Library:      arrwalk.NewWalker(&arrwalk.Config{Sonarr: onePass{sonarr}, Logger: scoutTestLogger()}),
		Mapping:      fakeMapping{},
		SeaDex:       &fakeSeaDex{entries: entries},
		Matcher:      match.New(match.Config{AniList: notFoundAniList{}, Logger: scoutTestLogger()}),
		AniListStats: aniStatsFn(anilist.NewClient(noNetworkClient(), "http://unused.invalid/gql", anilist.WithRate(1), anilist.WithLogger(scoutTestLogger()))),
	})

	if healthy := timerPass(t.Context(), s); !healthy {
		t.Fatal("Cycle healthy=false, want true (a partial walk is degraded, not unhealthy)")
	}
	if n := len(judgedFindings(store.st.Judgement)); n != 1 {
		t.Errorf("clean item's finding notification count = %d, want 1 (the compare must run on the clean subset)", n)
	}
	if got := lastReport(t, s).Degraded; got == "" {
		t.Errorf("Report.Degraded is empty, want a degraded pass")
	}
	loaded := store.st
	failedPersisted := false
	for _, it := range loaded.Library.Items {
		if it.ArrID == 8 && it.Failed {
			failedPersisted = true
		}
	}
	if len(loaded.Library.Items) != 2 || !failedPersisted {
		t.Errorf("persisted library = %+v, want both items with the failed one marked", loaded.Library.Items)
	}
}

// TestCycleSeaDexFailureWarnsOncePerPass pins the failed SeaDex fetch's one
// line: a WARN carrying the persisted streak at every failed pass, also past
// the threshold, with no condition and no ERROR. A failed attempt is WARN at
// most; SeaDex turning Failing is its problem's line.
func TestCycleSeaDexFailureWarnsOncePerPass(t *testing.T) {
	tests := []struct {
		name        string
		priorStreak int
	}{
		{name: "below the threshold", priorStreak: degradation.ReconcileEscalationThreshold - 2},
		{name: "at the threshold", priorStreak: degradation.ReconcileEscalationThreshold - 1},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			logger, recorder := capture.New()
			store := &fakeStore{st: State{
				Mapping:        frierenMappingCache(),
				SeadexFailures: tc.priorStreak,
			}}
			sonarr := &fakeSonarr{series: []sonarr.Series{{ID: 7, Title: "Frieren", IDs: sonarr.ExternalIDs{TVDB: 123}, Year: 2023}}}
			s := newScout(&Deps{
				Logger:  logger,
				Store:   store,
				Library: arrwalk.NewWalker(&arrwalk.Config{Sonarr: onePass{sonarr}, Logger: scoutTestLogger()}),
				Mapping: fakeMapping{},
				SeaDex:  &fakeSeaDex{err: errors.New("seadex down")},
			})

			if healthy := timerPass(t.Context(), s); !healthy {
				t.Fatal("Cycle healthy=false, want true (a SeaDex outage is degraded, not unhealthy)")
			}
			if got := store.st.SeadexFailures; got != tc.priorStreak+1 {
				t.Errorf("persisted SeadexFailures = %d, want %d (the streak must increment and persist)", got, tc.priorStreak+1)
			}
			if n := recorder.CountLevel(slog.LevelWarn, "seadex fetch failed"); n != 1 {
				t.Errorf("seadex fetch failed WARN lines = %d, want 1", n)
			}
			if n := recorder.CountLevel(slog.LevelError, ""); n != 0 {
				t.Errorf("ERROR lines = %d, want 0 (a failed fetch is WARN at most)", n)
			}
			if got, ok := recorder.AttrValue("seadex fetch failed", "consecutive_seadex_failures"); !ok || got != strconv.Itoa(tc.priorStreak+1) {
				t.Errorf("consecutive_seadex_failures = %q (found=%t), want %d", got, ok, tc.priorStreak+1)
			}
			if got, ok := recorder.AttrValue("seadex fetch failed", "condition"); ok {
				t.Errorf("condition = %q, want none (the problem's line names the condition)", got)
			}
			if reasons := degradedReasons(t, s); len(reasons) != 1 || reasons[0] != "seadex-fetch-failed" {
				t.Errorf("degraded reasons = %v, want [seadex-fetch-failed]", reasons)
			}
		})
	}
}

// TestHandlePreCompareGateSeaDexStreakAdvancesBehindWinningMappingGate pins
// that gate precedence cannot hide an observed SeaDex outage: when an
// unusable mapping wins the pre-compare gate on the same pass the SeaDex
// fetch failed, the streak still advances to the threshold SeaDex turns
// Failing at, and the fetch still logs its WARN.
func TestHandlePreCompareGateSeaDexStreakAdvancesBehindWinningMappingGate(t *testing.T) {
	logger, recorder := capture.New()
	st := State{SeadexFailures: degradation.ReconcileEscalationThreshold - 1}
	store := &fakeStore{st: st}
	s := newScout(&Deps{
		Logger:  logger,
		Store:   store,
		Feed:    &fakeFeed{},
		Library: arrwalk.NewWalker(&arrwalk.Config{Sonarr: onePass{&fakeSonarr{}}, Logger: scoutTestLogger()}),
	})
	mapCache := mapping.Cache{}

	if handled, _ := s.handlePreCompareGate(t.Context(), &st, &mapCache, nil,
		cycleOutcomes{mapping: errors.New("mapping down"), seadex: errors.New("seadex down")}); !handled {
		t.Error("handlePreCompareGate = false, want true (the mapping gate closes the cycle)")
	}
	if store.st.SeadexFailures != degradation.ReconcileEscalationThreshold {
		t.Errorf("persisted SeadexFailures = %d, want %d (a winning gate must not freeze the streak)", store.st.SeadexFailures, degradation.ReconcileEscalationThreshold)
	}
	if n := recorder.CountLevel(slog.LevelWarn, "seadex fetch failed"); n != 1 {
		t.Errorf("seadex fetch failed WARN lines = %d, want 1 behind the mapping gate", n)
	}
	if got := healthstate.SeaDex(st.Observed.SeaDex); got.State != healthstate.Failing || got.Condition != degradation.SeaDexCatalogueFetchFailing {
		t.Errorf("SeaDex verdict = %+v, want Failing with seadex-catalogue-fetch-failing at the threshold", got)
	}
	if s.degraded != "mapping-unusable" {
		t.Errorf("degraded reason = %q, want mapping-unusable (the winning gate owns the pass's reason)", s.degraded)
	}
}

// TestCycleSuccessfulSeaDexFetchResetsFailureStreak pins the SeaDex failure
// streak's recovery rule: a cycle whose fetch succeeds resets the persisted
// consecutive-failure streak to zero (persisted by the cycle's closing save,
// no operator action), so a later outage starts a fresh streak instead of
// turning SeaDex Failing on its first failed fetch.
func TestCycleSuccessfulSeaDexFetchResetsFailureStreak(t *testing.T) {
	logger := scoutTestLogger()
	store := &fakeStore{st: State{
		Mapping:        frierenMappingCache(),
		SeadexFailures: 3,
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
	})

	if healthy := timerPass(t.Context(), s); !healthy {
		t.Fatal("Cycle healthy=false, want true on a successful cycle")
	}
	if store.st.SeadexFailures != 0 {
		t.Errorf("persisted SeadexFailures = %d, want 0 after a successful SeaDex fetch", store.st.SeadexFailures)
	}
}

// TestCycleZeroEntriesFetchResetsSeaDexFailureStreak pins the reset arm of
// the documented SeadexFailures contract ("resets to 0 on any successful
// fetch") for a successful-but-EMPTY fetch: zero entries is anomalous (the
// cycle degrades and skips the compare) but the fetch itself succeeded, so
// the persisted streak must end - the zero-entries degradedSave carries the
// reset, and a later real outage starts a fresh streak instead of turning
// SeaDex Failing early against a stale count.
func TestCycleZeroEntriesFetchResetsSeaDexFailureStreak(t *testing.T) {
	logger := scoutTestLogger()
	store := &fakeStore{st: State{
		Mapping:        frierenMappingCache(),
		SeadexFailures: 3,
	}}
	sonarr := &fakeSonarr{series: []sonarr.Series{{ID: 7, Title: "Frieren", IDs: sonarr.ExternalIDs{TVDB: 123}, Year: 2023}}}
	s := newScout(&Deps{
		Logger:  logger,
		Store:   store,
		Library: arrwalk.NewWalker(&arrwalk.Config{Sonarr: onePass{sonarr}, Logger: logger}),
		Mapping: fakeMapping{},
		SeaDex:  &fakeSeaDex{},
	})

	if healthy := timerPass(t.Context(), s); !healthy {
		t.Fatal("Cycle healthy=false, want true (a zero-entries fetch is degraded, not unhealthy)")
	}
	if store.st.SeadexFailures != 0 {
		t.Errorf("persisted SeadexFailures = %d, want 0 (a zero-entries fetch is still a successful fetch; the documented contract resets the streak)", store.st.SeadexFailures)
	}
}

// TestCycleSteadyStateReportsAndSaves pins the daemon's steady-state operating
// mode end to end: a completed cycle reports its whole finding set through
// Report (one summary line, one emitted row), closes clean, and persists the
// refreshed caches.
func TestCycleSteadyStateReportsAndSaves(t *testing.T) {
	logger, _ := capture.New()
	store := &fakeStore{st: State{Mapping: frierenMappingCache()}}
	sonarr := &fakeSonarr{
		series: []sonarr.Series{{ID: 7, Title: "Frieren", IDs: sonarr.ExternalIDs{TVDB: 123}, Year: 2023}},
		files: map[int][]sonarr.EpisodeFile{
			7: {{Season: 1, ReleaseGroup: "Erai-raws"}},
		},
	}
	s := newScout(&Deps{
		Logger:       logger,
		Store:        store,
		Library:      arrwalk.NewWalker(&arrwalk.Config{Sonarr: onePass{sonarr}, Logger: scoutTestLogger()}),
		Mapping:      fakeMapping{},
		SeaDex:       &fakeSeaDex{entries: seadexFrierenEntry()},
		Matcher:      match.New(match.Config{AniList: notFoundAniList{}, Logger: scoutTestLogger()}),
		AniListStats: aniStatsFn(anilist.NewClient(noNetworkClient(), "http://unused.invalid/gql", anilist.WithRate(1), anilist.WithLogger(scoutTestLogger()))),
	})

	if healthy := timerPass(t.Context(), s); !healthy {
		t.Fatal("Cycle healthy=false, want true on a successful steady-state cycle")
	}
	if n := len(judgedFindings(store.st.Judgement)); n != 1 {
		t.Errorf("new finding notification count = %d, want 1", n)
	}
	if got := lastReport(t, s).Degraded; got != "" {
		t.Errorf("Report.Degraded = %q, want a clean pass", got)
	}
	if got := store.st.Library.Items; len(got) != 1 || got[0].Title != "Frieren" {
		t.Errorf("persisted library = %+v, want the refreshed Frieren snapshot", got)
	}
}

// TestCycleCompletedCyclePersistsAniListMemo pins the AniList memo half of the
// cycle-completion save: the memo is what makes a cold rebuild a rare one-time
// event (a cold cycle costs ~9 batched requests against ~1704 unmemoized), so
// a completed cycle must persist the lookups it resolved. The entry with no
// mapping record is the one that consults AniList, and its definitive answer
// must be in the persisted memo afterwards.
func TestCycleCompletedCyclePersistsAniListMemo(t *testing.T) {
	logger := scoutTestLogger()
	store := &fakeStore{st: State{Mapping: frierenMappingCache()}}
	sonarr := &fakeSonarr{
		series: []sonarr.Series{{ID: 7, Title: "Frieren", IDs: sonarr.ExternalIDs{TVDB: 123}, Year: 2023}},
		files: map[int][]sonarr.EpisodeFile{
			7: {{Season: 1, ReleaseGroup: "Erai-raws"}},
		},
	}
	entries := append(seadexFrierenEntry(), seadex.Entry{AniListID: 999})
	s := newScout(&Deps{
		Logger:       logger,
		Store:        store,
		Library:      arrwalk.NewWalker(&arrwalk.Config{Sonarr: onePass{sonarr}, Logger: logger}),
		Mapping:      fakeMapping{},
		SeaDex:       &fakeSeaDex{entries: entries},
		Matcher:      match.New(match.Config{AniList: notFoundAniList{}, Logger: logger}),
		AniListStats: aniStatsFn(anilist.NewClient(noNetworkClient(), "http://unused.invalid/gql", anilist.WithRate(1), anilist.WithLogger(logger))),
	})

	if healthy := timerPass(t.Context(), s); !healthy {
		t.Fatal("Cycle healthy=false, want true on a successful steady-state cycle")
	}
	if _, ok := store.st.Memo.Entries[999]; !ok {
		t.Errorf("persisted memo = %+v, want the cycle's AniList lookup for 999 memoized (a lost memo forces a slow cold rebuild)", store.st.Memo.Entries)
	}
}

// TestLoadStateCorruptFileStartsCold pins loadState's fallback: a failing
// state load (the corrupt-file decode error the state suite pins on the real
// adapter) must log the failure and start from an empty state instead of
// crashing the cycle or carrying poisoned data forward.
func TestLoadStateCorruptFileStartsCold(t *testing.T) {
	logger := scoutTestLogger()
	s := newScout(&Deps{Logger: logger, Store: &fakeStore{loadErr: errors.New("store: read: unexpected end of input")}})

	st, _ := s.loadState(t.Context())

	if len(st.Library.Items) != 0 || len(st.Mapping.Records) != 0 || len(st.Memo.Entries) != 0 {
		t.Errorf("loadState on corrupt file = %+v, want empty state", st)
	}
}

// cancellingSonarr cancels the shared cycle context from inside the walk and
// then fails it, modelling a SIGTERM/redeploy landing mid-walk.
type cancellingSonarr struct{ cancel context.CancelFunc }

func (c *cancellingSonarr) Series(context.Context) ([]sonarr.Series, error) {
	c.cancel()
	return nil, context.Canceled
}

func (*cancellingSonarr) EpisodeFiles(context.Context, int) ([]sonarr.EpisodeFile, error) {
	return nil, nil
}

func (*cancellingSonarr) Episodes(context.Context, int) ([]sonarr.Episode, error) {
	return nil, nil
}

func (*cancellingSonarr) Tags(context.Context) ([]arrapi.Tag, error) {
	return nil, nil
}

// TestCycleShutdownDuringWalkWarnsNotErrors pins the redeploy contract for
// the walk phase: a cycle cancelled mid-walk must log the shutdown WARN,
// never the "library walk failed" line, which would report an arr fault
// on a routine redeploy - and it is HEALTHY, the same "a redeploy
// is not an ingest fault" verdict every later interruption arm applies, so a
// `poll` SIGTERMed mid-walk exits 0 like one SIGTERMed mid-match and the
// daemon's health marker is not flipped by a routine stop.
func TestCycleShutdownDuringWalkWarnsNotErrors(t *testing.T) {
	logger, recorder := capture.New()
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	store := &fakeStore{}
	s := newScout(&Deps{
		Logger:  logger,
		Store:   store,
		Library: arrwalk.NewWalker(&arrwalk.Config{Sonarr: onePass{&cancellingSonarr{cancel: cancel}}, Logger: scoutTestLogger()}),
	})

	if healthy := timerPass(ctx, s); !healthy {
		t.Fatal("Cycle healthy=false, want true (a shutdown mid-walk is a redeploy, not an ingest fault)")
	}
	if n := recorder.CountExact("cycle interrupted by shutdown during library walk"); n != 1 {
		t.Errorf("shutdown WARN count = %d, want 1", n)
	}
	if n := recorder.CountExact("library walk failed; that arr's library stays as last read"); n != 0 {
		t.Errorf("walk-failure line logged %d times on a shutdown, want 0", n)
	}
	if got := lastReport(t, s).Degraded; got != "" {
		t.Errorf("Report.Degraded = %q, want none: an interrupted pass did not complete", got)
	}
	if store.saves != 0 {
		t.Errorf("state saves = %d, want 0 (a walk interrupted before the list adds no order id)", store.saves)
	}
}

// ctxCancellingAniList cancels the shared cycle context on its first use and
// returns context.Canceled, modelling a SIGTERM landing while the matcher is
// running its AniList lookups.
type ctxCancellingAniList struct{ cancel context.CancelFunc }

func (c *ctxCancellingAniList) Fetch(context.Context, int) (anilist.Media, error) {
	c.cancel()
	return anilist.Media{}, context.Canceled
}

func (c *ctxCancellingAniList) FetchMany(context.Context, []int) (anilist.BatchResult, error) {
	c.cancel()
	return anilist.BatchResult{}, context.Canceled
}

// TestCycleShutdownDuringMatchingWarnsShutdownNotAniList pins the mid-matching
// shutdown line: when the degradation is caused by the cycle context
// being cancelled (a redeploy), the cycle must keep the whole-cycle skip (the
// truncated match set has nothing safe to compare) and log "cycle interrupted
// by shutdown during matching" - never the anilist-degraded reason, which
// would blame a healthy upstream and count an interrupted cycle as completed -
// stay healthy, and preserve prior findings.
func TestCycleShutdownDuringMatchingWarnsShutdownNotAniList(t *testing.T) {
	logger, recorder := capture.New()
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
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
		Matcher: match.New(match.Config{AniList: &ctxCancellingAniList{cancel: cancel}, Logger: scoutTestLogger()}),
	})

	if healthy := timerPass(ctx, s); !healthy {
		t.Fatal("Cycle healthy=false, want true (a shutdown mid-matching is not an arr failure)")
	}
	if n := recorder.CountExact("cycle interrupted by shutdown during matching"); n != 1 {
		t.Errorf("shutdown WARN count = %d, want 1", n)
	}
	if got := lastReport(t, s).Degraded; got != "" {
		t.Errorf("Report.Degraded = %q, want none: an interrupted pass did not complete", got)
	}
	if store.saves != 0 {
		t.Errorf("saves = %d, want 0 (a cancelled pass stores nothing it fetched)", store.saves)
	}
}

// cancellingSeaDex cancels the shared cycle context from inside the fetch and
// then fails it, modelling a SIGTERM/redeploy landing while the SeaDex fetch
// is in flight.
type cancellingSeaDex struct{ cancel context.CancelFunc }

func (c *cancellingSeaDex) FetchEntries(context.Context, seadexapi.Options) ([]seadex.Entry, error) {
	c.cancel()
	return nil, context.Canceled
}

// CountWindow is unreachable here: every test using this fake reconciles, and
// only a tick probes. It cancels and fails the same way so a misrouted
// dispatch surfaces as the fetch failure the test already asserts rather than
// as a silent success.
func (c *cancellingSeaDex) CountWindow(context.Context, time.Time) (int, error) {
	c.cancel()
	return 0, context.Canceled
}

// cancellingEmptySeaDex cancels the shared cycle context from inside the fetch
// and then returns a nil-error EMPTY snapshot: the one pre-compare arm whose
// mapping AND fetch errors are both nil, so handleUpstreamGate's shutdown
// pre-emption (which requires one of them to be non-nil) cannot cover it.
type cancellingEmptySeaDex struct{ cancel context.CancelFunc }

func (c *cancellingEmptySeaDex) FetchEntries(context.Context, seadexapi.Options) ([]seadex.Entry, error) {
	c.cancel()
	return nil, nil
}

func (c *cancellingEmptySeaDex) CountWindow(context.Context, time.Time) (int, error) {
	c.cancel()
	return 0, nil
}

// TestCycleShutdownDuringZeroEntryFetchReportsNoReason pins the
// zero-entries arm's shutdown rule: a cancellation landing after a nil-error
// empty fetch sets no degraded reason, because the pass did not complete. The zero-entries WARN
// itself stays, like the shrink WARN.
func TestCycleShutdownDuringZeroEntryFetchReportsNoReason(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	logger, recorder := capture.New()
	store := &fakeStore{st: State{Mapping: frierenMappingCache()}}
	sonarr := &fakeSonarr{series: []sonarr.Series{{ID: 7, Title: "Frieren", IDs: sonarr.ExternalIDs{TVDB: 123}, Year: 2023}}}
	s := newScout(&Deps{
		Logger:  logger,
		Store:   store,
		Library: arrwalk.NewWalker(&arrwalk.Config{Sonarr: onePass{sonarr}, Logger: scoutTestLogger()}),
		Mapping: fakeMapping{},
		SeaDex:  &cancellingEmptySeaDex{cancel: cancel},
	})

	if healthy := timerPass(ctx, s); !healthy {
		t.Fatal("Cycle healthy=false, want true (a shutdown is not an ingest failure)")
	}
	if n := recorder.CountExact("seadex returned zero entries; skipping comparison, copies kept as stored"); n != 1 {
		t.Errorf("zero-entries WARN count = %d, want 1 (the outage evidence stays)", n)
	}
	// No feed is wired here, so the line must say the arrs are being served
	// nothing rather than a kept snapshot: an inverted boolean sends an operator
	// looking for a stale feed on an alert-only deployment.
	if kept, ok := recordAttr(recorder, "seadex returned zero entries; skipping comparison, copies kept as stored", "feed_kept"); !ok || kept != "false" {
		t.Errorf("zero-entries WARN feed_kept = %q (found=%t), want \"false\"", kept, ok)
	}
	if got := lastReport(t, s).Degraded; got != "" {
		t.Errorf("Report.Degraded = %q, want none: an interrupted pass did not complete", got)
	}
}

// TestCycleShutdownDuringSeaDexFetchWarnsShutdownNotSeaDex pins the
// pre-compare shutdown line: when the cycle context is cancelled while
// the SeaDex fetch is in flight (a redeploy), the cycle must log the shutdown
// interruption instead of "seadex fetch failed" (which would blame a healthy
// upstream), stay healthy, and preserve prior findings.
func TestCycleShutdownDuringSeaDexFetchWarnsShutdownNotSeaDex(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()

	logger, recorder := capture.New()
	store := &fakeStore{st: State{
		Mapping: seasonlessMappingCache(),
	}}
	sonarr := &fakeSonarr{series: []sonarr.Series{{ID: 7, Title: "Frieren", IDs: sonarr.ExternalIDs{TVDB: 123}, Year: 2023}}}
	s := newScout(&Deps{
		Logger:  logger,
		Store:   store,
		Library: arrwalk.NewWalker(&arrwalk.Config{Sonarr: onePass{sonarr}, Logger: scoutTestLogger()}),
		Mapping: fakeMapping{},
		SeaDex:  &cancellingSeaDex{cancel: cancel},
	})

	if healthy := timerPass(ctx, s); !healthy {
		t.Fatal("Cycle healthy=false, want true (a shutdown during the SeaDex fetch is not an arr failure)")
	}
	if n := recorder.CountExact("cycle interrupted by shutdown before comparison; findings not re-reported this cycle"); n != 1 {
		t.Errorf("shutdown WARN count = %d, want 1", n)
	}
	if n := recorder.CountExact("seadex fetch failed; skipping comparison, copies kept as stored"); n != 0 {
		t.Errorf("shutdown misattributed to a SeaDex outage %d times, want 0", n)
	}
	if got := lastReport(t, s).Degraded; got != "" {
		t.Errorf("Report.Degraded = %q, want none: an interrupted pass did not complete", got)
	}
	if store.saves != 0 {
		t.Errorf("saves = %d, want 0 (a cancelled pass stores nothing it fetched)", store.saves)
	}
}

// TestCycleCancelledSeaDexFetchLeavesFailureStreakUntouched pins the
// no-evidence arm of the SeadexFailures contract: a fetch that failed because
// the cycle context was cancelled (a redeploy SIGTERM mid-fetch) is evidence
// of neither an outage nor a recovery, so the persisted streak must survive
// the shutdown's degradedSave untouched - incrementing would let routine
// redeploys walk a healthy deployment up to the Failing threshold, and
// resetting would mask a real ongoing outage across a redeploy.
func TestCycleCancelledSeaDexFetchLeavesFailureStreakUntouched(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	logger := scoutTestLogger()
	store := &fakeStore{st: State{
		Mapping:        seasonlessMappingCache(),
		SeadexFailures: 5,
	}}
	sonarr := &fakeSonarr{series: []sonarr.Series{{ID: 7, Title: "Frieren", IDs: sonarr.ExternalIDs{TVDB: 123}, Year: 2023}}}
	s := newScout(&Deps{
		Logger:  logger,
		Store:   store,
		Library: arrwalk.NewWalker(&arrwalk.Config{Sonarr: onePass{sonarr}, Logger: logger}),
		Mapping: fakeMapping{},
		SeaDex:  &cancellingSeaDex{cancel: cancel},
	})

	if healthy := timerPass(ctx, s); !healthy {
		t.Fatal("Cycle healthy=false, want true (a shutdown during the SeaDex fetch is not an arr failure)")
	}
	if store.st.SeadexFailures != 5 {
		t.Errorf("persisted SeadexFailures = %d, want the seeded 5 untouched (a cancelled fetch is evidence of neither an outage nor a recovery)", store.st.SeadexFailures)
	}
}

// TestCycleStaleMapStillComparesAndRebuildsFeed pins the stale-but-usable map
// arm: a mapping refresh failure that falls back to the cached records (a
// *mapping.StaleMapError) is degraded-but-comparable, so the cycle must still
// rebuild the Torznab feed AND run the compare (emitting findings), and the
// "mapping degraded" WARN must carry the structured stale_reason attribute
// (StaleMapError.LogAttrs), so the degradation class is readable without
// parsing the message.
func TestCycleStaleMapStillComparesAndRebuildsFeed(t *testing.T) {
	logger, recorder := capture.New()
	feed := &fakeFeed{}
	store := &fakeStore{st: State{
		// Records present but fetched beyond the 1h refresh window, with the
		// mapping URL unreachable: Load returns the cached index wrapped in a
		// *mapping.StaleMapError.
		Mapping: mapping.Cache{FetchedAt: time.Now().Add(-2 * time.Hour), Records: []mapping.Record{{AniListID: 154587, TvdbID: 123, SeasonTvdb: 1}}},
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
		Library:      arrwalk.NewWalker(&arrwalk.Config{Sonarr: onePass{sonarr}, Logger: scoutTestLogger()}),
		Mapping:      unreachableMapLoader(t, scoutTestLogger()),
		SeaDex:       &fakeSeaDex{entries: seadexFrierenEntry()},
		Matcher:      match.New(match.Config{AniList: notFoundAniList{}, Logger: scoutTestLogger()}),
		AniListStats: aniStatsFn(anilist.NewClient(noNetworkClient(), "http://unused.invalid/gql", anilist.WithRate(1), anilist.WithLogger(scoutTestLogger()))),
		Feed:         feed,
	})

	if healthy := timerPass(t.Context(), s); !healthy {
		t.Fatal("Cycle healthy=false, want true (a stale-but-usable map is degraded, not unhealthy)")
	}
	if feed.calls != 1 {
		t.Errorf("feed Rebuild calls = %d, want 1 (a stale-but-usable map still rebuilds the feed)", feed.calls)
	}
	if n := len(judgedFindings(store.st.Judgement)); n != 1 {
		t.Errorf("finding notification count = %d, want 1", n)
	}
	if reasons := degradedReasons(t, s); len(reasons) != 1 || reasons[0] != "mapping-stale" {
		t.Errorf("degraded reasons = %v, want [mapping-stale]", reasons)
	}
	if _, ok := recordAttr(recorder, "mapping degraded", "stale_reason"); !ok {
		t.Error("\"mapping degraded\" WARN carries no stale_reason attribute; StaleMapError.LogAttrs was not appended")
	}
}

// TestSaveGenuineFailureLogsOnce pins save's fault contract on a cancelled
// context whose detached retry also fails: one "publish not stored" line for
// the two attempts (the live-context single-attempt case is
// TestSaveGenuineFailureOnLiveContextIsNotRetried's).
func TestSaveGenuineFailureLogsOnce(t *testing.T) {
	logger, recorder := capture.New()
	store := &fakeStore{saveErr: errors.New("disk full")}
	s := newScout(&Deps{Logger: logger, Store: store})
	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	s.save(ctx, &State{SeadexFailures: 1})

	if store.saves != 0 {
		t.Errorf("saves = %d, want 0 (every attempt failed)", store.saves)
	}
	if n := recorder.CountLevel(slog.LevelWarn, "publish not stored"); n != 1 {
		t.Errorf("\"publish not stored\" WARN count = %d, want exactly 1 (the failed detached retry must not double-log)", n)
	}
}

// TestLoadMappingWarnsOncePerRefusedRefresh pins the degraded mapping's one
// line: a refused refresh logs "mapping degraded" at WARN with its
// stale_reason, with no condition and no ERROR, and still returns the stale
// cache.
func TestLoadMappingWarnsOncePerRefusedRefresh(t *testing.T) {
	client, src := animapRelease(t, http.StatusNotFound, nil)
	logger, recorder := capture.New()
	st := State{Mapping: mapping.Cache{
		FetchedAt: time.Now().Add(-2 * time.Hour),
		Records:   []mapping.Record{{AniListID: 1, TvdbID: 100}, {AniListID: 2, TvdbID: 200}},
	}}
	s := newScout(&Deps{
		Logger:  logger,
		Mapping: mapping.NewLoader(client, src, mapping.WithRefresh(time.Hour), mapping.WithLogger(scoutTestLogger())),
	})

	mapCache, _, mapErr := s.loadMapping(t.Context(), &st)
	if mapErr == nil {
		t.Error("loadMapping with a refused refresh returned nil error, want *StaleMapError")
	}
	if len(mapCache.Records) != 2 {
		t.Errorf("loadMapping kept %d records, want the 2 stale records", len(mapCache.Records))
	}
	if n := recorder.CountLevel(slog.LevelWarn, "mapping degraded"); n != 1 {
		t.Errorf("mapping degraded WARN lines = %d, want 1", n)
	}
	if n := recorder.CountLevel(slog.LevelError, ""); n != 0 {
		t.Errorf("ERROR lines = %d, want 0 (a refused refresh is WARN at most)", n)
	}
	if _, ok := recorder.AttrValue("mapping degraded", "stale_reason"); !ok {
		t.Errorf("mapping degraded carries no stale_reason: %v", recorder.Messages())
	}
	if got, ok := recorder.AttrValue("mapping degraded", "condition"); ok {
		t.Errorf("condition = %q, want none (the problem's line names the condition)", got)
	}
}

// degradedReasons is the degraded reason of s's last timerPass, none for a
// clean or interrupted pass.
func degradedReasons(t *testing.T, s *Scout) []string {
	t.Helper()
	if r := lastReport(t, s).Degraded; r != "" {
		return []string{r}
	}
	return nil
}

// TestCycleDegradedEarlyReturnsReportTheirGate pins the degraded reason:
// every degraded-but-healthy gate (unusable map, failed SeaDex fetch, empty
// SeaDex result) reports the reason naming the gate, which the executor's
// pass finished line carries.
// The scoped AniList degradation's own arm of this contract is pinned by
// TestCycleAniListDegradedComparesMajority.
func TestCycleDegradedEarlyReturnsReportTheirGate(t *testing.T) {
	sonarrOK := func() *fakeSonarr {
		return &fakeSonarr{series: []sonarr.Series{{ID: 7, Title: "Frieren", IDs: sonarr.ExternalIDs{TVDB: 123}, Year: 2023}}}
	}
	tests := []struct {
		deps       func(t *testing.T, logger *slog.Logger) *Deps
		name       string
		wantReason string
	}{
		{
			name:       "mapping unusable",
			wantReason: "mapping-unusable",
			deps: func(t *testing.T, logger *slog.Logger) *Deps {
				t.Helper()
				return &Deps{
					Store:   &fakeStore{},
					Library: arrwalk.NewWalker(&arrwalk.Config{Sonarr: onePass{sonarrOK()}, Logger: scoutTestLogger()}),
					Mapping: refusedReleaseMapLoader(t, scoutTestLogger()),
					SeaDex:  &fakeSeaDex{entries: []seadex.Entry{{AniListID: 154587}}},
					Logger:  logger,
				}
			},
		},
		{
			name:       "seadex fetch failed",
			wantReason: "seadex-fetch-failed",
			deps: func(t *testing.T, logger *slog.Logger) *Deps {
				t.Helper()
				return &Deps{
					Store:   &fakeStore{st: State{Mapping: seasonlessMappingCache()}},
					Library: arrwalk.NewWalker(&arrwalk.Config{Sonarr: onePass{sonarrOK()}, Logger: scoutTestLogger()}),
					Mapping: fakeMapping{},
					SeaDex:  &fakeSeaDex{err: errors.New("seadex down")},
					Logger:  logger,
				}
			},
		},
		{
			name:       "seadex zero entries",
			wantReason: "seadex-zero-entries",
			deps: func(t *testing.T, logger *slog.Logger) *Deps {
				t.Helper()
				return &Deps{
					Store:   &fakeStore{st: State{Mapping: seasonlessMappingCache()}},
					Library: arrwalk.NewWalker(&arrwalk.Config{Sonarr: onePass{sonarrOK()}, Logger: scoutTestLogger()}),
					Mapping: fakeMapping{},
					SeaDex:  &fakeSeaDex{},
					Logger:  logger,
				}
			},
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			logger, _ := capture.New()
			s := newScout(tc.deps(t, logger))

			if healthy := timerPass(t.Context(), s); !healthy {
				t.Fatal("Cycle healthy=false, want true (a degraded upstream is not an ingest failure)")
			}
			if reasons := degradedReasons(t, s); len(reasons) != 1 || reasons[0] != tc.wantReason {
				t.Errorf("degraded reasons = %v, want [%s]", reasons, tc.wantReason)
			}
		})
	}
}

// titledAniList answers every lookup with the id-less show's own title, year
// and format, so a healthy cycle can MATCH that entry through the title
// fallback and produce a finding for it - the row the degraded cycle then has
// something to carry forward.
type titledAniList struct{}

func (titledAniList) Fetch(context.Context, int) (anilist.Media, error) {
	return idlessShowMedia(), nil
}

func (titledAniList) FetchMany(_ context.Context, ids []int) (anilist.BatchResult, error) {
	media := make(map[int]anilist.Media, len(ids))
	verdicts := make(map[int]anilist.Verdict, len(ids))
	for _, id := range ids {
		media[id] = idlessShowMedia()
		verdicts[id] = anilist.VerdictFound
	}
	return anilist.BatchResult{Media: media, Verdicts: verdicts}, nil
}

func idlessShowMedia() anilist.Media {
	return anilist.Media{Format: "TV", Titles: []string{"Idless Show"}, Year: 2024}
}

// TestCycleReportCarriesForwardIncompleteEvidence pins the one argument
// finishCompletedCycle computes beyond the findings themselves: the preserve set is
// the UNION of the failed-walk item ids and the AniList-incomplete lookup ids, so
// neither degradation can mask the other's carry-forward. Asserted end to end,
// because the union only matters through its effect: ONE series' episode fetch
// fails (a Failed placeholder, partial walk) and a DIFFERENT id-less entry's
// AniList lookup fails transiently, and the publish must keep both affected
// copies beside the unaffected majority's judged finding.
func TestCycleReportCarriesForwardIncompleteEvidence(t *testing.T) {
	logger, _ := capture.New()
	store := &fakeStore{st: State{
		Mapping: mapping.Cache{FetchedAt: time.Now(), Records: []mapping.Record{
			{AniListID: 154587, TvdbID: 123, SeasonTvdb: 1},
			{AniListID: 222, TvdbID: 124, SeasonTvdb: 1},
			// Id-less record (a split AniList<->arr mapping): the entry NEEDS
			// the AniList title lookup on every cycle whose memo is cold.
			{AniListID: 333},
		}},
	}}
	sonarr := &flakySonarr{
		series: []sonarr.Series{
			{ID: 7, Title: "Frieren", IDs: sonarr.ExternalIDs{TVDB: 123}, Year: 2023},
			{ID: 8, Title: "Broken Series", IDs: sonarr.ExternalIDs{TVDB: 124}, Year: 2024},
			{ID: 9, Title: "Idless Show", IDs: sonarr.ExternalIDs{TVDB: 125}, Year: 2024},
		},
		files: map[int][]sonarr.EpisodeFile{
			7: {{Season: 1, ReleaseGroup: "Erai-raws"}},
			8: {{Season: 1, ReleaseGroup: "Erai-raws"}},
			9: {{Season: 1, ReleaseGroup: "Erai-raws"}},
		},
	}
	entries := append(seadexFrierenEntry(),
		seadex.Entry{
			AniListID: 222,
			Torrents: []seadex.Torrent{{
				ReleaseGroup: "SubsPlease",
				Tracker:      "Nyaa",
				InfoHash:     "def",
				URL:          "https://nyaa.si/view/2",
				IsBest:       true,
				Files:        []seadex.File{{Name: "Broken Series S01E01 1080p.mkv", Length: 1}},
			}},
		},
		seadex.Entry{
			AniListID: 333,
			Torrents: []seadex.Torrent{{
				ReleaseGroup: "SubsPlease",
				Tracker:      "Nyaa",
				InfoHash:     "ghi",
				URL:          "https://nyaa.si/view/3",
				IsBest:       true,
				Files:        []seadex.File{{Name: "Idless Show S01E01 1080p.mkv", Length: 1}},
			}},
		})
	scout := func(anilistClient match.AniListClient) *Scout {
		return newScout(&Deps{
			Logger:  logger,
			Store:   store,
			Library: arrwalk.NewWalker(&arrwalk.Config{Sonarr: onePass{sonarr}, Logger: scoutTestLogger()}),
			Mapping: fakeMapping{},
			SeaDex:  &fakeSeaDex{entries: entries},
			Matcher: match.New(match.Config{AniList: anilistClient, Logger: scoutTestLogger()}),
		})
	}

	// Cycle one: everything walks and resolves, so all three rows report.
	first := scout(titledAniList{})
	if healthy := timerPass(t.Context(), first); !healthy {
		t.Fatal("healthy cycle returned healthy=false, want true")
	}
	if got := lastReport(t, first).Degraded; got != "" {
		t.Errorf("healthy cycle Report.Degraded = %q, want a clean pass", got)
	}
	if n := len(judgedFindings(store.st.Judgement)); n != 3 {
		t.Fatalf("healthy cycle emitted %d rows, want 3 (the fixture must report all three before anything can be carried forward)", n)
	}

	// Cycle two: series 8's episode fetch fails (partial walk) and entry 333's
	// AniList lookup fails transiently. The memo entry cycle one wrote is
	// cleared, so the lookup is genuinely attempted again.
	sonarr.failEpisodes = map[int]bool{8: true}
	store.st.Memo = match.Memo{}
	second := scout(degradedMatcherAniList{})
	if healthy := timerPass(t.Context(), second); !healthy {
		t.Fatal("Cycle healthy=false, want true (partial walk + transient AniList degradation is degraded, not unhealthy)")
	}

	j := store.st.Judgement
	for _, k := range []view.Key{{Arr: library.ArrSonarr, AniListID: 222}, {Arr: library.ArrSonarr, AniListID: 333}} {
		if !keeps(j, k) {
			t.Errorf("the degraded cycle keeps %v, want %v kept (the failed-walk item AND the incomplete lookup)", keptOf(j), k)
		}
	}
	if majority := (view.Key{Arr: library.ArrSonarr, AniListID: 154587}); keeps(j, majority) || judgedFindings(j)[majority] == "" {
		t.Errorf("the degraded cycle judged the majority %v as %v, want its finding judged afresh", majority, judgedFindings(j))
	}
	if reasons := degradedReasons(t, second); len(reasons) != 1 || reasons[0] != "partial-walk" {
		t.Errorf("degraded reasons = %v, want [partial-walk] (the switch's first arm wins the combined degradation)", reasons)
	}
}

// cancellingMappingTransport cancels the shared cycle context from inside the
// mapping loader's refresh request and fails it, modelling a SIGTERM/redeploy
// landing while the mapping refresh's request is in flight.
type cancellingMappingTransport struct{ cancel context.CancelFunc }

func (c cancellingMappingTransport) RoundTrip(*http.Request) (*http.Response, error) {
	c.cancel()
	return nil, context.Canceled
}

// TestCycleShutdownDuringMappingLoadWarnsShutdownNotMapping pins the mapping arm
// of the misattribution contract: when the cycle context is cancelled while
// the mapping refresh is in flight (a redeploy), the cycle must log the shutdown
// interruption instead of "mapping degraded" (which would blame a healthy
// upstream), stay healthy, report no degraded reason, and preserve findings.
func TestCycleShutdownDuringMappingLoadWarnsShutdownNotMapping(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	logger, recorder := capture.New()
	store := &fakeStore{st: State{
		// Records fetched beyond the 1h refresh window force a refresh
		// attempt, whose transport cancels the cycle context mid-flight.
		Mapping: mapping.Cache{FetchedAt: time.Now().Add(-2 * time.Hour), Records: []mapping.Record{{AniListID: 111, TvdbID: 123}}},
	}}
	sonarr := &fakeSonarr{series: []sonarr.Series{{ID: 7, Title: "Frieren", IDs: sonarr.ExternalIDs{TVDB: 123}, Year: 2023}}}
	s := newScout(&Deps{
		Logger:  logger,
		Store:   store,
		Library: arrwalk.NewWalker(&arrwalk.Config{Sonarr: onePass{sonarr}, Logger: scoutTestLogger()}),
		Mapping: mapping.NewLoader(&http.Client{Transport: cancellingMappingTransport{cancel: cancel}}, noSource, mapping.WithRefresh(time.Hour), mapping.WithLogger(scoutTestLogger())),
		SeaDex:  &fakeSeaDex{entries: []seadex.Entry{{AniListID: 999}}},
	})

	if healthy := timerPass(ctx, s); !healthy {
		t.Fatal("Cycle healthy=false, want true (a shutdown during the mapping load is not an arr failure)")
	}
	if n := recorder.CountExact("mapping degraded"); n != 0 {
		t.Errorf("'mapping degraded' fired %d times during a shutdown, want 0 (a cancelled load is the shutdown, not a mapping fault)", n)
	}
	if n := recorder.CountExact("mapping unusable; skipping comparison, copies kept as stored"); n != 0 {
		t.Errorf("shutdown misattributed to an unusable map %d times, want 0", n)
	}
	if n := recorder.CountExact("cycle interrupted by shutdown before comparison; findings not re-reported this cycle"); n != 1 {
		t.Errorf("shutdown WARN count = %d, want 1", n)
	}
	if got := lastReport(t, s).Degraded; got != "" {
		t.Errorf("Report.Degraded = %q, want none: an interrupted pass did not complete", got)
	}
}

// TestCycleAniListDegradedStreakTurnsFailing pins the AniList streak: a
// persistent AniList degradation (result.Degraded on consecutive completed
// full checks) persists its streak and turns AniList Failing with
// anilist-lookups-failing at the shared threshold, so a permanently broken
// egress to graphql.anilist.co does not stay degraded forever. The scout
// writes no ERROR for it at either side of the threshold.
func TestCycleAniListDegradedStreakTurnsFailing(t *testing.T) {
	build := func(store *fakeStore) (*Scout, *capture.Recorder) {
		logger, recorder := capture.New()
		sonarr := &fakeSonarr{
			series: []sonarr.Series{{ID: 8, Title: "Idless Show", IDs: sonarr.ExternalIDs{TVDB: 124}, Year: 2024}},
			files:  map[int][]sonarr.EpisodeFile{8: {{Season: 1, ReleaseGroup: "Erai-raws"}}},
		}
		entries := []seadex.Entry{{
			AniListID: 222,
			Torrents: []seadex.Torrent{{
				ReleaseGroup: "SubsPlease", Tracker: "Nyaa", InfoHash: "def",
				URL: "https://nyaa.si/view/2", IsBest: true,
				Files: []seadex.File{{Name: "Idless Show S01E01 1080p.mkv", Length: 1}},
			}},
		}}
		return newScout(&Deps{
			Logger:       logger,
			Store:        store,
			Library:      arrwalk.NewWalker(&arrwalk.Config{Sonarr: onePass{sonarr}, Logger: scoutTestLogger()}),
			Mapping:      fakeMapping{},
			SeaDex:       &fakeSeaDex{entries: entries},
			Matcher:      match.New(match.Config{AniList: degradedMatcherAniList{}, Logger: scoutTestLogger()}),
			AniListStats: aniStatsFn(anilist.NewClient(noNetworkClient(), "http://unused.invalid/gql", anilist.WithRate(1), anilist.WithLogger(scoutTestLogger()))),
		}), recorder
	}

	// One cycle below the threshold: the streak advances, AniList is Degraded.
	store := &fakeStore{st: State{
		AniListDegraded: degradation.ReconcileEscalationThreshold - 2,
		Mapping:         mapping.Cache{FetchedAt: time.Now(), Records: []mapping.Record{{AniListID: 222}}},
	}}
	s, recorder := build(store)
	if healthy := timerPass(t.Context(), s); !healthy {
		t.Fatal("Cycle healthy=false, want true (degraded, not failed)")
	}
	if got := store.st.AniListDegraded; got != degradation.ReconcileEscalationThreshold-1 {
		t.Errorf("persisted streak = %d, want %d", got, degradation.ReconcileEscalationThreshold-1)
	}
	if got := healthstate.AniList(store.st.Observed.AniList); got.State != healthstate.Degraded {
		t.Errorf("AniList verdict below the threshold = %+v, want Degraded", got)
	}
	if n := recorder.CountLevel(slog.LevelError, ""); n != 0 {
		t.Errorf("ERROR lines below the threshold = %d, want 0", n)
	}

	// The threshold cycle: AniList turns Failing and the reason is unchanged.
	s, recorder = build(store)
	if healthy := timerPass(t.Context(), s); !healthy {
		t.Fatal("threshold Cycle healthy=false, want true")
	}
	if got := store.st.AniListDegraded; got != degradation.ReconcileEscalationThreshold {
		t.Errorf("persisted streak = %d, want %d", got, degradation.ReconcileEscalationThreshold)
	}
	if got := healthstate.AniList(store.st.Observed.AniList); got.State != healthstate.Failing || got.Condition != degradation.AniListLookupsFailing {
		t.Errorf("AniList verdict at the threshold = %+v, want Failing with anilist-lookups-failing", got)
	}
	if n := recorder.CountLevel(slog.LevelError, ""); n != 0 {
		t.Errorf("ERROR lines at the threshold = %d, want 0 (the problem's line is it)", n)
	}
	if got := lastReport(t, s).Degraded; got == "" {
		t.Errorf("Report.Degraded is empty, want a degraded pass")
	}
}

// TestCycleUndegradedCycleResetsAniListDegradedStreak pins the AniList
// degradation streak's recovery rule (documented on
// degradation.ReconcileEscalationThreshold: "the first undegraded completed cycle
// resets the streak"): a completed cycle whose matching needed no degraded
// lookups must reset the persisted streak to zero, exactly like its
// shrunk-walk and SeaDex-failure siblings, so a later transient blip starts
// a fresh streak instead of turning Failing early against a stale count.
func TestCycleUndegradedCycleResetsAniListDegradedStreak(t *testing.T) {
	logger := scoutTestLogger()
	store := &fakeStore{st: State{
		Mapping:         frierenMappingCache(),
		AniListDegraded: 5,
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
	})

	if healthy := timerPass(t.Context(), s); !healthy {
		t.Fatal("Cycle healthy=false, want true on an undegraded completed cycle")
	}
	if store.st.AniListDegraded != 0 {
		t.Errorf("persisted AniListDegraded = %d, want 0 after an undegraded completed cycle (the streak's documented recovery rule)", store.st.AniListDegraded)
	}
}

// TestCycleAniListDegradedWinsMappingStale pins the untested
// pair of completionReason's precedence order (partial walk, then AniList
// degradation, then a stale map): a cycle that is BOTH AniList-degraded and
// running on a stale-but-usable map must close with reason anilist-degraded,
// never mapping-stale, and store the POST-update streak (1 on the first
// degraded cycle).
func TestCycleAniListDegradedWinsMappingStale(t *testing.T) {
	logger := scoutTestLogger()
	store := &fakeStore{st: State{
		// Records present but fetched beyond the 1h refresh window, with the
		// mapping URL unreachable: the map loads stale-but-usable (a
		// *mapping.StaleMapError), while the unmapped SeaDex entry's needed
		// AniList lookup fails transiently in the same cycle.
		Mapping: mapping.Cache{FetchedAt: time.Now().Add(-2 * time.Hour), Records: []mapping.Record{{AniListID: 111, TvdbID: 123}}},
	}}
	sonarr := &fakeSonarr{series: []sonarr.Series{{ID: 7, Title: "Frieren", IDs: sonarr.ExternalIDs{TVDB: 123}, Year: 2023}}}
	s := newScout(&Deps{
		Logger:  logger,
		Store:   store,
		Library: arrwalk.NewWalker(&arrwalk.Config{Sonarr: onePass{sonarr}, Logger: scoutTestLogger()}),
		Mapping: unreachableMapLoader(t, scoutTestLogger()),
		SeaDex:  &fakeSeaDex{entries: []seadex.Entry{{AniListID: 999}}},
		Matcher: match.New(match.Config{AniList: degradedMatcherAniList{}, Logger: scoutTestLogger()}),
	})

	if healthy := timerPass(t.Context(), s); !healthy {
		t.Fatal("Cycle healthy=false, want true (stale map + AniList degradation is degraded, not unhealthy)")
	}
	if reasons := degradedReasons(t, s); len(reasons) != 1 || reasons[0] != "anilist-degraded" {
		t.Errorf("degraded reasons = %v, want [anilist-degraded] (the AniList arm outranks mapping-stale)", reasons)
	}
	if got := store.st.AniListDegraded; got != 1 {
		t.Errorf("persisted AniListDegraded = %d, want 1 (the post-update streak)", got)
	}
}

// TestCycleAniListFailsWhenPartialWalkWinsTheReason pins that the AniList
// streak advances on EVERY completed AniList-degraded full check, INCLUDING
// one whose degraded reason the partial-walk arm wins - otherwise a sustained
// AniList outage beside a persistent partial walk would never turn AniList
// Failing. The reason stays partial-walk (the switch's first arm).
func TestCycleAniListFailsWhenPartialWalkWinsTheReason(t *testing.T) {
	logger, recorder := capture.New()
	store := &fakeStore{st: State{
		Mapping: mapping.Cache{FetchedAt: time.Now(), Records: []mapping.Record{
			{AniListID: 154587, TvdbID: 123, SeasonTvdb: 1},
			// Id-less record: the entry NEEDS the AniList title lookup, which
			// fails transiently this cycle, so result.Degraded is true.
			{AniListID: 333},
		}},
		AniListDegraded: degradation.ReconcileEscalationThreshold - 1,
	}}
	sonarr := &flakySonarr{
		series: []sonarr.Series{
			{ID: 7, Title: "Frieren", IDs: sonarr.ExternalIDs{TVDB: 123}, Year: 2023},
			{ID: 8, Title: "Broken Series", IDs: sonarr.ExternalIDs{TVDB: 124}, Year: 2024},
		},
		files: map[int][]sonarr.EpisodeFile{
			7: {{Season: 1, ReleaseGroup: "Erai-raws"}},
		},
		failEpisodes: map[int]bool{8: true},
	}
	s := newScout(&Deps{
		Logger:  logger,
		Store:   store,
		Library: arrwalk.NewWalker(&arrwalk.Config{Sonarr: onePass{sonarr}, Logger: scoutTestLogger()}),
		Mapping: fakeMapping{},
		SeaDex:  &fakeSeaDex{entries: []seadex.Entry{{AniListID: 333}}},
		Matcher: match.New(match.Config{AniList: degradedMatcherAniList{}, Logger: scoutTestLogger()}),
	})

	if healthy := timerPass(t.Context(), s); !healthy {
		t.Fatal("Cycle healthy=false, want true (partial walk + AniList degradation is degraded, not unhealthy)")
	}
	if reasons := degradedReasons(t, s); len(reasons) != 1 || reasons[0] != "partial-walk" {
		t.Errorf("degraded reasons = %v, want [partial-walk] (the switch's first arm wins the reason)", reasons)
	}
	if got := healthstate.AniList(store.st.Observed.AniList); got.State != healthstate.Failing || got.Condition != degradation.AniListLookupsFailing {
		t.Errorf("AniList verdict = %+v, want Failing with anilist-lookups-failing", got)
	}
	if n := recorder.CountLevel(slog.LevelError, ""); n != 0 {
		t.Errorf("ERROR lines = %d, want 0", n)
	}
	if got := store.st.AniListDegraded; got != degradation.ReconcileEscalationThreshold {
		t.Errorf("persisted AniListDegraded = %d, want %d (the streak must advance and persist under the combined degradation)", got, degradation.ReconcileEscalationThreshold)
	}
}

// TestLoadMappingOneFailureIsDegraded pins the facts loadMapping gives the
// mapping rule: one refused or failed refresh reads Degraded whatever the
// kept map's age, and a trigger-only cadence counts in full-check intervals.
// Every row logs one WARN.
func TestLoadMappingOneFailureIsDegraded(t *testing.T) {
	pass := 15 * time.Minute
	for name, tc := range map[string]struct {
		status   int
		age      time.Duration
		poll     time.Duration
		interval time.Duration
	}{
		"404 one hour old":             {http.StatusNotFound, time.Hour, pass, pass},
		"404 three hours old":          {http.StatusNotFound, 3 * time.Hour, pass, pass},
		"500 one hour old":             {http.StatusInternalServerError, time.Hour, pass, pass},
		"500 three hours old":          {http.StatusInternalServerError, 3 * time.Hour, pass, pass},
		"500 three hours trigger-only": {http.StatusInternalServerError, 3 * time.Hour, 0, passes.FullCheckInterval},
		"500 three hours every 48h":    {http.StatusInternalServerError, 3 * time.Hour, 48 * time.Hour, passes.FullCheckInterval},
	} {
		t.Run(name, func(t *testing.T) {
			client, src := animapRelease(t, tc.status, nil)
			logger, recorder := capture.New()
			now := time.Now()
			st := State{Mapping: mapping.Cache{
				FetchedAt: now.Add(-tc.age),
				Records:   []mapping.Record{{AniListID: 1, TvdbID: 100}},
			}}
			s := newScout(&Deps{
				Logger:       logger,
				PollInterval: tc.poll,
				Mapping:      mapping.NewLoader(client, src, mapping.WithRefresh(time.Hour), mapping.WithLogger(scoutTestLogger())),
			})

			if _, _, mapErr := s.loadMapping(t.Context(), &st); mapErr == nil {
				t.Error("loadMapping with a failed refresh returned nil error, want the degraded stale map")
			}
			if n := recorder.CountLevel(slog.LevelWarn, "mapping degraded"); n != 1 {
				t.Errorf("mapping degraded WARN lines = %d, want 1", n)
			}
			if n := recorder.CountLevel(slog.LevelError, ""); n != 0 {
				t.Errorf("ERROR lines = %d, want 0", n)
			}
			f := *st.Observed.Mapping
			if f.PassInterval != tc.interval {
				t.Errorf("PassInterval = %v, want %v", f.PassInterval, tc.interval)
			}
			f.RunStart = now // as the publish of a first failed load stores it
			if got, _ := healthstate.Mapping(&f, now); got.State != healthstate.Degraded || got.Reason != "mapping_stale" {
				t.Errorf("mapping verdict = %+v, want Degraded, reason mapping_stale", got)
			}
		})
	}
}

// TestLoadMappingCountsDailyRefreshesOnALongInterval: with quick checks
// every 48 hours the refresh still runs at each daily full check, so a
// failed run escalates after 8 days, not 8 quick intervals.
func TestLoadMappingCountsDailyRefreshesOnALongInterval(t *testing.T) {
	client, src := animapRelease(t, http.StatusInternalServerError, nil)
	now := time.Now()
	st := State{Mapping: mapping.Cache{
		FetchedAt: now.Add(-9 * 24 * time.Hour),
		Records:   []mapping.Record{{AniListID: 1, TvdbID: 100}},
	}}
	s := newScout(&Deps{
		Logger:       scoutTestLogger(),
		PollInterval: 48 * time.Hour,
		Mapping:      mapping.NewLoader(client, src, mapping.WithRefresh(time.Hour), mapping.WithLogger(scoutTestLogger())),
	})
	if _, _, mapErr := s.loadMapping(t.Context(), &st); mapErr == nil {
		t.Fatal("loadMapping with a failed refresh returned nil error, want the degraded stale map")
	}
	f := *st.Observed.Mapping
	f.RunStart = now.Add(-8*24*time.Hour - time.Minute)
	want := healthstate.Verdict{State: healthstate.Failing, Reason: "mapping_stale", Condition: degradation.MappingStale}
	if got, _ := healthstate.Mapping(&f, now); got != want {
		t.Errorf("mapping verdict 8 days and a minute into the failed run = %+v, want %+v", got, want)
	}
}

// TestSeaDexFactsMarkAFailedFetch pins that a pass's SeaDex facts say whether
// its catalogue fetch failed and why, beside the streak.
func TestSeaDexFactsMarkAFailedFetch(t *testing.T) {
	s := newScout(&Deps{Logger: scoutTestLogger(), Store: &fakeStore{}, Feed: &fakeFeed{}})
	for name, err := range map[string]error{"a fetched catalogue": nil, "a failed fetch": fmt.Errorf("seadex: %w", context.DeadlineExceeded)} {
		var st State
		s.recordSeaDexFetch(t.Context(), &st, cycleOutcomes{seadex: err}, true)
		if got := st.Observed.SeaDex; got == nil || got.LastFailed != (err != nil) || got.Call != callfail.Of(err) {
			t.Errorf("%s: SeaDex facts = %+v, want LastFailed %t with why", name, got, err != nil)
		}
	}
}

// TestSeaDexFactsTellTheLastFailedCall: a quick check that cannot reach SeaDex says why
// in place of an older failure, and once SeaDex answers again nothing is left of it.
func TestSeaDexFactsTellTheLastFailedCall(t *testing.T) {
	s := newScout(&Deps{Logger: scoutTestLogger(), Store: &fakeStore{}, Feed: &fakeFeed{}})
	older := callfail.Of(httpclient.NewStatusError(503, 0))
	s.unreachableRun, s.unreachableCall = 1, callfail.Of(context.DeadlineExceeded)
	stored := s.SeaDexLatches(healthstate.SeaDexFacts{LastFailed: true, CatalogueFailures: 1, Call: older})
	if stored.Call != s.unreachableCall {
		t.Errorf("while unreachable the facts tell %+v, want %+v", stored.Call, s.unreachableCall)
	}
	s.resetUnreachable()
	stored.LastFailed, stored.CatalogueFailures = false, 0
	if got := s.SeaDexLatches(stored); got.Call != (callfail.Failure{}) {
		t.Errorf("once SeaDex answers the facts tell %+v, want nothing", got.Call)
	}
}
