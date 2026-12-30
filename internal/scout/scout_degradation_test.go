package scout

import (
	"errors"
	"log/slog"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/cplieger/arrapi/v4/sonarr"
	"github.com/cplieger/go/core/slogx/capture"
	"github.com/cplieger/seadex-scout/internal/anilist"
	"github.com/cplieger/seadex-scout/internal/arrwalk"
	"github.com/cplieger/seadex-scout/internal/degradation"
	"github.com/cplieger/seadex-scout/internal/healthstate"
	"github.com/cplieger/seadex-scout/internal/library"
	"github.com/cplieger/seadex-scout/internal/mapping"
	"github.com/cplieger/seadex-scout/internal/match"
	"github.com/cplieger/seadex-scout/internal/seadex"
)

// twoRecordMappingCache returns a fresh mapping cache holding the Frieren
// record plus a second seasoned TV record (AniList 222 / TVDB 124), for the
// degradation tests that need a second comparable series.
func twoRecordMappingCache() mapping.Cache {
	return mapping.Cache{FetchedAt: time.Now(), Records: []mapping.Record{
		{AniListID: 154587, TvdbID: 123, SeasonTvdb: 1},
		{AniListID: 222, TvdbID: 124, SeasonTvdb: 1},
	}}
}

// secondSeaDexEntry returns a curated best-release entry for AniList 222, the
// mapping-side twin of twoRecordMappingCache's second record.
func secondSeaDexEntry() seadex.Entry {
	return seadex.Entry{
		AniListID: 222,
		Torrents: []seadex.Torrent{{
			ReleaseGroup: "SubsPlease",
			Tracker:      "Nyaa",
			InfoHash:     "def",
			URL:          "https://nyaa.si/view/2",
			IsBest:       true,
			Files:        []seadex.File{{Name: "Second Show S01E01 1080p.mkv", Length: 1}},
		}},
	}
}

// TestCyclePartialWalkStreak pins the persisted partial-walk streak: each
// completed partial full check advances it, the arr is Degraded below the
// threshold and Failing with library-walk-partial at it, because a
// permanently failing series never self-heals. The scout writes no ERROR for
// it. A completed WHOLE walk resets the streak, so a recovered arr starts
// fresh on its next blip.
func TestCyclePartialWalkStreak(t *testing.T) {
	tests := []struct {
		name        string
		priorStreak int
		want        healthstate.Verdict
	}{
		{
			name: "below the threshold", priorStreak: degradation.ReconcileEscalationThreshold - 2,
			want: healthstate.Verdict{State: healthstate.Degraded, Reason: "walk_partial"},
		},
		{
			name: "at the threshold", priorStreak: degradation.ReconcileEscalationThreshold - 1,
			want: healthstate.Verdict{State: healthstate.Failing, Reason: "walk_partial", Condition: degradation.LibraryWalkPartial},
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			logger, recorder := capture.New()
			store := &fakeStore{st: State{
				Mapping: twoRecordMappingCache(),
				Arrs: map[string]healthstate.ArrFacts{
					library.ArrSonarr: {Walk: healthstate.WalkPartial, PartialStreak: tc.priorStreak, Configured: true},
				},
			}}
			sonarr := &flakySonarr{
				series: []sonarr.Series{
					{ID: 7, Title: "Frieren", IDs: sonarr.ExternalIDs{TVDB: 123}, Year: 2023},
					{ID: 8, Title: "Second Show", IDs: sonarr.ExternalIDs{TVDB: 124}, Year: 2024},
				},
				files: map[int][]sonarr.EpisodeFile{
					7: {{Season: 1, ReleaseGroup: "Erai-raws"}},
					8: {{Season: 1, ReleaseGroup: "Erai-raws"}},
				},
				failEpisodes: map[int]bool{8: true},
			}
			s := newScout(&Deps{
				Logger:       logger,
				Store:        store,
				Library:      arrwalk.NewWalker(&arrwalk.Config{Sonarr: onePass{sonarr}, Logger: scoutTestLogger()}),
				Mapping:      fakeMapping{},
				SeaDex:       &fakeSeaDex{entries: append(seadexFrierenEntry(), secondSeaDexEntry())},
				Matcher:      match.New(match.Config{AniList: notFoundAniList{}, Logger: scoutTestLogger()}),
				AniListStats: aniStatsFn(anilist.NewClient(noNetworkClient(), "http://unused.invalid/gql", anilist.WithRate(1), anilist.WithLogger(scoutTestLogger()))),
			})

			if healthy := timerPass(t.Context(), s); !healthy {
				t.Fatal("partial-walk cycle healthy=false, want true (a partial walk is degraded, not unhealthy)")
			}
			if got := store.st.Arrs[library.ArrSonarr].PartialStreak; got != tc.priorStreak+1 {
				t.Errorf("persisted sonarr PartialStreak = %d, want %d (the streak must advance and persist)", got, tc.priorStreak+1)
			}
			if got := healthstate.Arr(new(store.st.Arrs[library.ArrSonarr])); got != tc.want {
				t.Errorf("sonarr verdict = %+v, want %+v", got, tc.want)
			}
			if n := recorder.CountLevel(slog.LevelError, ""); n != 0 {
				t.Errorf("ERROR lines = %d, want 0 (a partial walk is WARN at most)", n)
			}
			if reasons := degradedReasons(t, s); len(reasons) != 1 || reasons[0] != "partial-walk" {
				t.Errorf("degraded reasons = %v, want [partial-walk]", reasons)
			}

			// A completed WHOLE walk ends the streak: the failing series
			// recovers, so the next blip starts counting from zero.
			sonarr.failEpisodes = nil
			if healthy := timerPass(t.Context(), s); !healthy {
				t.Fatal("recovered cycle healthy=false, want true on a complete walk")
			}
			if got := store.st.Arrs[library.ArrSonarr].PartialStreak; got != 0 {
				t.Errorf("persisted sonarr PartialStreak after a complete walk = %d, want 0 (a whole walk resets the streak)", got)
			}
			if got := lastReport(t, s).Degraded; got != "" {
				t.Errorf("Report.Degraded = %q, want a clean pass", got)
			}
		})
	}
}

// TestCycleSeaDexFailureSanitizesLoggedError pins the emit-boundary
// reduction on the SeaDex failure path: the client's error can embed raw
// upstream bytes (the keyset-cursor arms format rejected created/id values with
// %q, bounded only by the 48 MB page cap), so the seadex-fetch-failed WARN must
// render it bounded, single-line and rune-sanitized, or the 256 MiB process
// pays a multi-megabyte render every degraded cycle. The honest part of the
// message survives.
func TestCycleSeaDexFailureSanitizesLoggedError(t *testing.T) {
	logger, recorder := capture.New()
	hostile := "upstream said: " + strings.Repeat("A\u0007\u202e", 5000) + "\nrejected id"
	store := &fakeStore{st: State{
		Mapping: frierenMappingCache(),
	}}
	sonarr := &fakeSonarr{series: []sonarr.Series{{ID: 7, Title: "Frieren", IDs: sonarr.ExternalIDs{TVDB: 123}, Year: 2023}}}
	s := newScout(&Deps{
		Logger:  logger,
		Store:   store,
		Library: arrwalk.NewWalker(&arrwalk.Config{Sonarr: onePass{sonarr}, Logger: scoutTestLogger()}),
		Mapping: fakeMapping{},
		SeaDex:  &fakeSeaDex{err: errors.New(hostile)},
	})

	if healthy := timerPass(t.Context(), s); !healthy {
		t.Fatal("Cycle healthy=false, want true (a SeaDex outage is degraded, not unhealthy)")
	}
	sites := []struct {
		msgSub capture.Message
		what   string
	}{
		{msgSub: "seadex fetch failed", what: "the seadex-failure WARN"},
	}
	for _, site := range sites {
		got, ok := recorder.AttrValue(site.msgSub, attrError)
		if !ok {
			t.Errorf("%s carries no %q attr, want the sanitized upstream error", site.what, attrError)
			continue
		}
		if len(got) > maxLoggedErrorBytes+100 {
			t.Errorf("%s error value = %d bytes, want bounded near maxLoggedErrorBytes (%d)", site.what, len(got), maxLoggedErrorBytes)
		}
		if strings.ContainsAny(got, "\n\r\u0007") || strings.Contains(got, "\u202e") {
			t.Errorf("%s error value carries a control/bidi rune (prefix %q)", site.what, got[:min(len(got), 60)])
		}
		if !strings.HasPrefix(got, "upstream said: ") {
			t.Errorf("%s error value lost the honest message prefix (prefix %q)", site.what, got[:min(len(got), 60)])
		}
	}
}

// TestCycleTagFilterEmptiedSideClosesDegraded pins the pass's verdict
// for a side arr_tags filtering emptied: the walk succeeded, so the cycle stays
// HEALTHY (a config typo must not restart-loop the container), but it finishes
// degraded with reason walk-empty AND the arr in its skipped arrs, since a
// reason that does not say which arr leaves an operator with nothing to fix.
func TestCycleTagFilterEmptiedSideClosesDegraded(t *testing.T) {
	newScout := func(logger *slog.Logger, sonarr *fakeSonarr, include []string) *Scout {
		return newScout(&Deps{
			Logger: logger,
			Store: &fakeStore{st: State{
				Mapping: twoRecordMappingCache(),
			}},
			Library: arrwalk.NewWalker(&arrwalk.Config{
				Sonarr: onePass{sonarr}, IncludeTags: include, Logger: scoutTestLogger(),
			}),
			Mapping:      fakeMapping{},
			SeaDex:       &fakeSeaDex{entries: seadexFrierenEntry()},
			Matcher:      match.New(match.Config{AniList: notFoundAniList{}, Logger: scoutTestLogger()}),
			AniListStats: aniStatsFn(anilist.NewClient(noNetworkClient(), "http://unused.invalid/gql", anilist.WithRate(1), anilist.WithLogger(scoutTestLogger()))),
		})
	}
	// Sonarr lists a series but carries no tags at all, so the configured
	// include label resolves to nothing and the side contributes zero items.
	sonarr := func() *fakeSonarr {
		return &fakeSonarr{
			series: []sonarr.Series{{ID: 7, Title: "Frieren", IDs: sonarr.ExternalIDs{TVDB: 123}, Year: 2023}},
			files:  map[int][]sonarr.EpisodeFile{7: {{Season: 1, ReleaseGroup: "Erai-raws"}}},
		}
	}

	filtered := newScout(scoutTestLogger(), sonarr(), []string{"anime"})
	if healthy := timerPass(t.Context(), filtered); !healthy {
		t.Fatal("emptied-side cycle healthy=false, want true (the walk succeeded; a dead filter must not restart-loop the container)")
	}
	// A list the filter empties is a list with no items: the arr is skipped,
	// so a tag change can never delete its library.
	if reasons := degradedReasons(t, filtered); len(reasons) != 1 || reasons[0] != "walk-empty" {
		t.Errorf("degraded reasons = %v, want [walk-empty]", reasons)
	}
	// Only Sonarr is enabled here, so Radarr must not appear.
	if got := skippedNames(lastReport(t, filtered).Skipped); !slices.Equal(got, []string{library.ArrSonarr}) {
		t.Errorf("skipped arrs = %q, want [%s]", got, library.ArrSonarr)
	}

	clean := newScout(scoutTestLogger(), sonarr(), nil)
	if healthy := timerPass(t.Context(), clean); !healthy {
		t.Fatal("unfiltered cycle healthy=false, want true")
	}
	if got := lastReport(t, clean).Degraded; got != "" {
		t.Errorf("unfiltered Report.Degraded = %q, want a clean pass (no filter, nothing emptied)", got)
	}
}

// TestWarnCatalogueLinkQuality pins the catalogue-wide tracker-link diagnostics the
// orchestrator owns: a torrent whose URL the publisher refuses - omitted/empty, a
// foreign host under a trusted tracker label, or a tracker this build does not know -
// is counted into ONE aggregate WARN, so a tracker host migration or schema drift
// that strips every release link shows as one line, while the unknown-tracker
// subset gets its own line naming the remedy only a seadex-scout release can apply.
// A usable canonical-host URL must count in neither.
func TestWarnCatalogueLinkQuality(t *testing.T) {
	entries := []seadex.Entry{
		{AniListID: 1, Torrents: []seadex.Torrent{
			{Tracker: "Nyaa", URL: "https://evil.example/view/1"},
			{Tracker: "SomeRandomTracker", URL: "https://example.com/x"},
			{Tracker: "Nyaa", URL: ""},
		}},
		{AniListID: 2, Torrents: []seadex.Torrent{
			{Tracker: "Nyaa", URL: "https://nyaa.si/view/123"},
		}},
	}

	logger, recorder := capture.New()
	newScout(&Deps{Logger: logger}).warnCatalogueLinkQuality(entries)

	const (
		aggregate = "seadex torrent URLs unusable; affected findings and feed items carry no release link"
		unknown   = "seadex trackers unknown to this build; add them to seadex-scout's tracker table to publish their links"
	)
	for _, tc := range []struct {
		msg       string
		wantCount int64
	}{
		{aggregate, 3},
		{unknown, 1},
	} {
		if got := recorder.CountExact(tc.msg); got != 1 {
			t.Errorf("%q logged %d times, want 1 aggregate line", tc.msg, got)
			continue
		}
		var count, entryCount int64
		for _, r := range recorder.Records() {
			if r.Message != tc.msg {
				continue
			}
			r.Attrs(func(a slog.Attr) bool {
				switch a.Key {
				case "count":
					count = a.Value.Int64()
				case "entries":
					entryCount = a.Value.Int64()
				}
				return true
			})
		}
		if count != tc.wantCount || entryCount != 2 {
			t.Errorf("%q carries count=%d entries=%d, want count=%d entries=2",
				tc.msg, count, entryCount, tc.wantCount)
		}
	}
}

// TestWarnCatalogueLinkQualitySilentWhenEveryLinkPublishes pins the OFF state
// of both link-quality lines: a catalogue whose every torrent publishes, and the
// empty catalogue a failed fetch returns, must emit neither, so neither warns on
// a clean cycle or blames the links for an upstream outage.
func TestWarnCatalogueLinkQualitySilentWhenEveryLinkPublishes(t *testing.T) {
	for name, entries := range map[string][]seadex.Entry{
		"clean": {{AniListID: 1, Torrents: []seadex.Torrent{
			{Tracker: "Nyaa", URL: "https://nyaa.si/view/1"},
			{Tracker: "AB", URL: "/torrents.php?id=1&torrentid=2"},
		}}},
		"failed fetch returns no entries": nil,
	} {
		t.Run(name, func(t *testing.T) {
			logger, recorder := capture.New()
			newScout(&Deps{Logger: logger}).warnCatalogueLinkQuality(entries)
			for _, msg := range []string{
				"seadex torrent URLs unusable; affected findings and feed items carry no release link",
				"seadex trackers unknown to this build; add them to seadex-scout's tracker table to publish their links",
			} {
				if got := recorder.CountExact(msg); got != 0 {
					t.Errorf("logged %q %d times, want 0", msg, got)
				}
			}
		})
	}
}
