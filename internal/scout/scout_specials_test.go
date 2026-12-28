package scout

import (
	"context"
	"errors"
	"log/slog"
	"maps"
	"slices"
	"testing"
	"time"

	"github.com/cplieger/arrapi/v4/sonarr"
	"github.com/cplieger/seadex-scout/internal/arrwalk"
	"github.com/cplieger/seadex-scout/internal/audit"
	"github.com/cplieger/seadex-scout/internal/library"
	"github.com/cplieger/seadex-scout/internal/mapping"
	"github.com/cplieger/seadex-scout/internal/match"
	"github.com/cplieger/seadex-scout/internal/seadex"
	"github.com/cplieger/seadex-scout/internal/view"
)

type specialsSonarr struct {
	episodesErr error
	fakeSonarr
	special sonarr.Episode
}

func (f *specialsSonarr) Episodes(context.Context, int) ([]sonarr.Episode, error) {
	if f.episodesErr != nil {
		return nil, f.episodesErr
	}
	return []sonarr.Episode{f.special}, nil
}

type placedMapping struct{}

func (placedMapping) Load(_ context.Context, prev *mapping.Cache, _ []mapping.Record) (mapping.Cache, *mapping.Index, error) {
	return *prev, mapping.NewIndex(mapping.Source{Records: prev.Records, Mappings: prev.Mappings}), nil
}

const (
	placedOVAID     = 5
	placedOVAFileID = 90
)

func placedOVACache() mapping.Cache {
	return mapping.Cache{
		FetchedAt: time.Now(),
		Records: []mapping.Record{{
			AniListID: placedOVAID, AniDBID: 70, TvdbID: 500, SeasonKind: mapping.SeasonPresent,
		}},
		Mappings: map[int]mapping.Mapping{70: {Specials: []int{9}, SpecialsTvdb: 500}},
	}
}

func placedOVAEntry() seadex.Entry {
	return seadex.Entry{
		AniListID: placedOVAID,
		Torrents: []seadex.Torrent{{
			ReleaseGroup: "MTBB",
			Tracker:      "Nyaa",
			InfoHash:     "s09",
			URL:          "https://nyaa.si/view/9",
			IsBest:       true,
			Files:        []seadex.File{{Name: "Oz Show S00E09 1080p.mkv", Length: 1}},
		}},
	}
}

func placedOVASonarr() *specialsSonarr {
	return &specialsSonarr{
		series:  []sonarr.Series{{ID: 7, Title: "Oz Show", IDs: sonarr.ExternalIDs{TVDB: 500}, Year: 2020}},
		files:   map[int][]sonarr.EpisodeFile{7: {{ID: placedOVAFileID, Season: 0, ReleaseGroup: "oz"}}},
		special: sonarr.Episode{Season: 0, Number: 9, HasFile: true, FileID: placedOVAFileID},
	}
}

func placedOVADeps(logger *slog.Logger, fs *specialsSonarr, sea *fakeSeaDex, every int) *Deps {
	return &Deps{
		Logger:       logger,
		Store:        &fakeStore{st: State{Mapping: placedOVACache()}},
		Library:      arrwalk.NewWalker(&arrwalk.Config{Sonarr: onePass{fs}, Logger: scoutTestLogger()}),
		Mapping:      placedMapping{},
		SeaDex:       sea,
		Matcher:      match.New(match.Config{AniList: notFoundAniList{}, Logger: scoutTestLogger()}),
		PollInterval: pollIntervalForEvery(every),
	}
}

func TestCycleKeepsAPlacedSpecialFindingWhileSeasonZeroIsUnread(t *testing.T) {
	fs := placedOVASonarr()
	deps := placedOVADeps(scoutTestLogger(), fs, &fakeSeaDex{entries: []seadex.Entry{placedOVAEntry()}}, 1)
	store := deps.Store.(*fakeStore)
	s := newScout(deps)
	var specials []int

	if healthy := timerPass(t.Context(), s); !healthy {
		t.Fatal("Cycle(season 0 read) healthy=false, want true")
	}
	specials = append(specials, store.st.Finish.Counts.Specials)
	if got := judgedFindings(store.st.Judgement); len(got) != 1 || got[placedOVAKey] == "" {
		t.Fatalf("Cycle(season 0 read) findings = %v, want the special's (the fixture must raise it first)", got)
	}

	fs.episodesErr = errors.New("episode list read failed")
	if healthy := timerPass(t.Context(), s); !healthy {
		t.Fatal("Cycle(season 0 read failed) healthy=false, want true")
	}
	specials = append(specials, store.st.Finish.Counts.Specials)
	if !keeps(store.st.Judgement, placedOVAKey) {
		t.Errorf("Cycle(season 0 read failed) kept %v, want the special's copy kept", keptOf(store.st.Judgement))
	}

	fs.episodesErr = nil
	fs.files = map[int][]sonarr.EpisodeFile{7: {{Season: 1, ReleaseGroup: "oz"}}}
	fs.special = sonarr.Episode{Season: 0, Number: 9}
	if healthy := timerPass(t.Context(), s); !healthy {
		t.Fatal("Cycle(no season-0 file) healthy=false, want true")
	}
	specials = append(specials, store.st.Finish.Counts.Specials)
	if keeps(store.st.Judgement, placedOVAKey) || len(judgedFindings(store.st.Judgement)) != 0 {
		t.Errorf("Cycle(no season-0 file) kept %v, findings %v, want neither: a series known to hold no season-0 file is evidence",
			keptOf(store.st.Judgement), judgedFindings(store.st.Judgement))
	}
	if want := []int{0, 1, 0}; !slices.Equal(specials, want) {
		t.Errorf("finish Counts.Specials over read, failed, no season-0 file = %v, want %v", specials, want)
	}
}

func TestCycleSizesAPlacedSpecialByItsDownloadOnly(t *testing.T) {
	deps := placedOVADeps(scoutTestLogger(), placedOVASonarr(), &fakeSeaDex{entries: []seadex.Entry{placedOVAEntry()}}, 1)
	store := deps.Store.(*fakeStore)
	if healthy := timerPass(t.Context(), newScout(deps)); !healthy {
		t.Fatal("Cycle healthy=false, want true")
	}
	c, ok := store.st.Judgement.Copies[placedOVAKey]
	if !ok || len(c.Judged.Offers) == 0 {
		t.Fatalf("judged copy = %+v, %v, want the special's copy with its offers", c, ok)
	}
	for _, o := range c.Judged.Offers {
		if o.Bytes != 1 {
			t.Errorf("offer %+v bytes = %d, want 1: the special's download size is known", o, o.Bytes)
		}
	}
	if c.Judged.Holds.BytesKnown {
		t.Errorf("holds = %+v, want no known size: the files a season-0 special replaces are unknown", c.Judged.Holds)
	}
}

func TestTickKeepsAPlacedSpecialFindingWhileSeasonZeroIsUnread(t *testing.T) {
	fs := placedOVASonarr()
	fs.episodesErr = errors.New("episode list read failed")
	sea := &fakeSeaDex{entries: []seadex.Entry{placedOVAEntry()}, windowEntries: []seadex.Entry{placedOVAEntry()}}
	deps := placedOVADeps(scoutTestLogger(), fs, sea, 96)
	store := deps.Store.(*fakeStore)
	s := newScout(deps)

	if healthy := timerPass(t.Context(), s); !healthy {
		t.Fatal("reconcile healthy=false, want true")
	}
	if !s.ready {
		t.Fatal("the full check did not publish, so the next pass would not be the tick")
	}

	if healthy := timerPass(t.Context(), s); !healthy {
		t.Fatal("tick healthy=false, want true")
	}
	if got := lastReport(t, s).Degraded; got != "" {
		t.Fatalf("Report.Degraded = %q, want a clean pass", got)
	}
	if !keeps(store.st.Judgement, placedOVAKey) {
		t.Errorf("tick(season 0 unread) kept %v, want the special's copy kept", keptOf(store.st.Judgement))
	}
}

func TestJudgeKeepsOnlyPlacedEntriesOnAnUnreadSeries(t *testing.T) {
	unread := library.Item{Arr: library.ArrSonarr, SeasonGroups: map[int][]string{0: {"oz"}}}
	read := unread
	read.Specials = map[int]library.ListedEpisode{9: {Group: "oz", HasFile: true}}
	failedRadarr := library.Item{Arr: library.ArrRadarr, Failed: true}
	matches := []match.Match{
		{Entry: seadex.Entry{AniListID: 1}, Item: &unread, Arr: library.ArrSonarr, Specials: []int{9}},
		{Entry: seadex.Entry{AniListID: 2}, Item: &unread, Arr: library.ArrSonarr},
		{Entry: seadex.Entry{AniListID: 3}, Item: &read, Arr: library.ArrSonarr, Specials: []int{9}},
		{Entry: seadex.Entry{AniListID: 4}, Specials: []int{9}},
		{Entry: seadex.Entry{AniListID: 7}, Item: &failedRadarr, Arr: library.ArrRadarr},
	}
	j := Judge(audit.New(audit.Config{}), &JudgeInputs{Result: &match.Result{Matches: matches, IncompleteIDs: map[int]struct{}{8: {}}}})
	got := keptOf(j)
	want := map[view.Key]struct{}{
		{Arr: library.ArrSonarr, AniListID: 1}: {},
		{Arr: library.ArrRadarr, AniListID: 7}: {},
		{AniListID: 8}:                         {},
	}
	if !maps.Equal(got, want) {
		t.Errorf("kept(failed radarr 7, incomplete 8, matches 1-4) = %v, want %v", got, want)
	}
}

func TestJudgeKeepsOnlyTheArrCopyWithoutEvidence(t *testing.T) {
	unreadSonarr := library.Item{Arr: library.ArrSonarr, SeasonGroups: map[int][]string{0: {"oz"}}}
	readSonarr := unreadSonarr
	readSonarr.Specials = map[int]library.ListedEpisode{9: {Group: "oz", HasFile: true}}
	filelessRadarr := library.Item{Arr: library.ArrRadarr}
	failedRadarr := library.Item{Arr: library.ArrRadarr, Failed: true}
	entry := seadex.Entry{AniListID: placedOVAID}
	cases := []struct {
		name    string
		want    string
		matches []match.Match
	}{
		{
			name: "sonarr_unread_radarr_fileless",
			matches: []match.Match{
				{Entry: entry, Item: &unreadSonarr, Arr: library.ArrSonarr, Specials: []int{9}},
				{Entry: entry, Item: &filelessRadarr, Arr: library.ArrRadarr, Specials: []int{9}},
			},
			want: library.ArrSonarr,
		},
		{
			name: "radarr_failed_sonarr_read",
			matches: []match.Match{
				{Entry: entry, Item: &readSonarr, Arr: library.ArrSonarr, Specials: []int{9}},
				{Entry: entry, Item: &failedRadarr, Arr: library.ArrRadarr, Specials: []int{9}},
			},
			want: library.ArrRadarr,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			j := Judge(audit.New(audit.Config{}), &JudgeInputs{Result: &match.Result{Matches: tc.matches}})
			want := map[view.Key]struct{}{{Arr: tc.want, AniListID: placedOVAID}: {}}
			if got := keptOf(j); !maps.Equal(got, want) {
				t.Errorf("kept = %v, want only %v", got, want)
			}
		})
	}
}

// TestCycleResolvesAFindingOnceTheCopyIsNotPlacedInSeriesOrder: a special's
// finding raised in aired order resolves once Sonarr numbers the series in
// Book order without the special's TVDB episode id, since a copy its order
// does not place is unattributed and raises nothing.
func TestCycleResolvesAFindingOnceTheCopyIsNotPlacedInSeriesOrder(t *testing.T) {
	fs := placedOVASonarr()
	deps := placedOVADeps(scoutTestLogger(), fs, &fakeSeaDex{entries: []seadex.Entry{placedOVAEntry()}}, 1)
	cache := placedOVACache()
	cache.Mappings[70] = mapping.Mapping{
		Specials: []int{9}, SpecialsTvdb: 500,
		Placements: []mapping.Placement{{Season: 0, Episode: 9, TVDBID: 7009}}, PlacementsTvdb: 500,
	}
	store := &fakeStore{st: State{Mapping: cache}}
	deps.Store = store
	s := newScout(deps)

	timerPass(t.Context(), s)
	if got := judgedFindings(store.st.Judgement); len(got) != 1 {
		t.Fatalf("Cycle(aired order) findings = %v, want 1 (the fixture must raise the finding first)", got)
	}

	fs.series[0].Order = sonarr.Order{Type: "alternate", Name: "Book Order"}
	timerPass(t.Context(), s)
	if got := judgedFindings(store.st.Judgement); len(got) != 0 {
		t.Errorf("Cycle(Book order, Sonarr lacking the id) findings = %v, want none", got)
	}
}

func (placedMapping) Index(_ context.Context, c *mapping.Cache) *mapping.Index { return cacheIndex(c) }

// placedOVAKey is the placed special's Sonarr copy.
var placedOVAKey = view.Key{Arr: library.ArrSonarr, AniListID: placedOVAID}
