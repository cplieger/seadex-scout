package audit

import (
	"slices"
	"testing"

	"github.com/cplieger/seadex-scout/internal/align"
	"github.com/cplieger/seadex-scout/internal/library"
	"github.com/cplieger/seadex-scout/internal/mapping"
	"github.com/cplieger/seadex-scout/internal/match"
	"github.com/cplieger/seadex-scout/internal/seadex"
)

func placedOVAVerdicts(t *testing.T, torrents ...seadex.Torrent) []CopyVerdict {
	t.Helper()
	item := library.Item{
		Arr: library.ArrSonarr, ArrID: 1, Title: "Free!", TvdbID: 700, Groups: []string{"g", "oz"}, HasFile: true,
		SeasonGroups: map[int][]string{0: {"g", "oz"}, 1: {"g"}},
		Specials:     map[int]library.ListedEpisode{4: {Group: "oz", HasFile: true}, 15: {Group: "g", HasFile: true}, 16: {}},
	}
	snap := &library.Snapshot{Items: []library.Item{item}}
	rec := mapping.Record{AniListID: 5, TvdbID: 700, SeasonKind: mapping.SeasonPresent}
	idx := mapping.NewIndex(mapping.Source{Records: []mapping.Record{rec, {AniListID: 9, TvdbID: 700}}})
	if len(torrents) == 0 {
		torrents = []seadex.Torrent{{IsBest: true, ReleaseGroup: "G", Tracker: "Nyaa", URL: "https://nyaa.si/view/5"}}
	}
	entry := seadex.Entry{AniListID: 5, Torrents: torrents}
	matches := []match.Match{{Item: &snap.Items[0], Arr: library.ArrSonarr, Source: match.SourceID, Entry: entry, Record: rec, Specials: []int{15, 16}}}
	return New(Config{}).Verdicts(matches, snap, idx)
}

// placedVerdict is the matched copy's verdict among vs, and how many
// not_on_seadex verdicts sit beside it.
func placedVerdict(t *testing.T, vs []CopyVerdict) (placed CopyVerdict, uncovered int) {
	t.Helper()
	found := false
	for _, v := range vs {
		if v.Verdict == VerdictNotOnSeaDex {
			uncovered++
			continue
		}
		placed, found = v, true
	}
	if !found {
		t.Fatalf("Verdicts = %+v, want a verdict for AniList 5", vs)
	}
	return placed, uncovered
}

func TestAuditPlacedSpecialNamesItsEpisodes(t *testing.T) {
	v, uncovered := placedVerdict(t, placedOVAVerdicts(t))
	if v.Verdict != VerdictBest || v.Scope != align.ScopeEpisodes || !slices.Equal(v.Groups, []string{"g"}) {
		t.Errorf("verdict %q scope %v groups %v, want have_best on episodes from [g]", v.Verdict, v.Scope, v.Groups)
	}
	if want := []align.Pair{{Season: v.Season, Episode: 15}, {Season: v.Season, Episode: 16}}; !slices.Equal(v.Pairs, want) {
		t.Errorf("episodes = %v, want %v", v.Pairs, want)
	}
	if want := []align.Pair{{Season: v.Season, Episode: 15}}; !slices.Equal(v.Held.Episodes, want) {
		t.Errorf("episodes with a file = %v, want %v: episode 16 has none", v.Held.Episodes, want)
	}
	if uncovered != 1 {
		t.Errorf("not_on_seadex verdicts = %d, want 1: a special answers for its episodes, not for the series", uncovered)
	}
}

func TestAuditPlacedSpecialOnAnAltReadsAlt(t *testing.T) {
	v, _ := placedVerdict(t, placedOVAVerdicts(t,
		seadex.Torrent{IsBest: true, ReleaseGroup: "X", Tracker: "Nyaa", URL: "https://nyaa.si/view/6"},
		seadex.Torrent{ReleaseGroup: "G", Tracker: "Nyaa", URL: "https://nyaa.si/view/5"},
	))
	if v.Verdict != verdictAlt || v.Scope != align.ScopeEpisodes {
		t.Errorf("verdict %q scope %v, want have_alt on episodes", v.Verdict, v.Scope)
	}
}

func TestAuditPlacedCopyMatchDoesNotJudgeStillCovers(t *testing.T) {
	film := mapping.Record{AniListID: 1, AniDBID: 70, TvdbID: 500, TmdbMovies: []int{42}, SeasonKind: mapping.SeasonPresent}
	// A second AniList entry for the same film catalogues it in Radarr.
	sameFilm := mapping.Record{AniListID: 2, TmdbMovies: []int{42}}
	held := library.ListedEpisode{Group: "mtbb", HasFile: true}
	for _, tc := range []struct {
		name          string
		records       []mapping.Record
		wantArr       string
		wantVerdict   Verdict
		onSpecial     library.ListedEpisode
		wantScope     align.ScopeKind
		filmHolds     bool
		wantUncovered bool
	}{
		{"a film whose special holds the file", []mapping.Record{film}, library.ArrSonarr, VerdictBest, held, align.ScopeEpisodes, false, true},
		{"a film neither copy holds", []mapping.Record{film, sameFilm}, library.ArrRadarr, VerdictNoFile, library.ListedEpisode{}, align.ScopeMovie, false, true},
		{"a film only Radarr holds", []mapping.Record{film}, library.ArrRadarr, VerdictBest, library.ListedEpisode{}, align.ScopeMovie, true, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			radarr := library.Item{Arr: library.ArrRadarr, ArrID: 3, Title: "Film", TmdbID: 42}
			if tc.filmHolds {
				radarr.HasFile, radarr.Groups = true, []string{"mtbb"}
			}
			snap := &library.Snapshot{Items: []library.Item{radarr, {
				Arr: library.ArrSonarr, ArrID: 7, Title: "Series", TvdbID: 500, Groups: []string{"oz"}, HasFile: true,
				SeasonGroups: map[int][]string{0: {"oz"}},
				Specials:     map[int]library.ListedEpisode{4: {Group: "oz", HasFile: true}, 9: tc.onSpecial},
			}}}
			idx := mapping.NewIndex(mapping.Source{Records: tc.records, Mappings: map[int]mapping.Mapping{70: {Specials: []int{9}, SpecialsTvdb: 500}}})
			entry := seadex.Entry{AniListID: 1, Torrents: []seadex.Torrent{
				{IsBest: true, ReleaseGroup: "MTBB", Tracker: "Nyaa", URL: "https://nyaa.si/view/1"},
			}}
			res := match.New(match.Config{}).Match(t.Context(), []seadex.Entry{entry}, snap, idx, match.Memo{})
			var compared []CopyVerdict
			seriesUncovered := false
			for _, v := range New(Config{}).Verdicts(res.Matches, snap, idx) {
				switch {
				case v.Verdict != VerdictNotOnSeaDex:
					compared = append(compared, v)
				case v.Item.Arr == library.ArrRadarr:
					t.Errorf("Verdicts(%s) lists the Radarr film as not_on_seadex, want it covered by entry 1", tc.name)
				default:
					seriesUncovered = true
				}
			}
			if len(compared) != 1 || compared[0].Item.Arr != tc.wantArr || compared[0].Verdict != tc.wantVerdict || compared[0].Scope != tc.wantScope {
				t.Errorf("Verdicts(%s) compared = %+v, want one %s %q on scope %v", tc.name, compared, tc.wantArr, tc.wantVerdict, tc.wantScope)
			}
			if seriesUncovered != tc.wantUncovered {
				t.Errorf("Verdicts(%s) lists the series as not_on_seadex = %v, want %v: a placed special never covers its series", tc.name, seriesUncovered, tc.wantUncovered)
			}
		})
	}
}

func TestAuditFilmPlacedOnNoSeasonLeavesItsParentSeriesUncovered(t *testing.T) {
	film := mapping.Record{AniListID: 1, AniDBID: 110, TvdbID: 900, TmdbMovies: []int{91}, SeasonKind: mapping.SeasonAbsent}
	series := mapping.Record{AniListID: 9, AniDBID: 111, TvdbID: 900, SeasonKind: mapping.SeasonPresent, SeasonTvdb: 1}
	snap := &library.Snapshot{Items: []library.Item{
		{Arr: library.ArrRadarr, ArrID: 3, Title: "Film", TmdbID: 91, HasFile: true, Groups: []string{"mtbb"}},
		{Arr: library.ArrSonarr, ArrID: 7, Title: "Parent", TvdbID: 900, Groups: []string{"oz"}, HasFile: true, SeasonGroups: map[int][]string{1: {"oz"}, 2: {"oz"}}},
	}}
	idx := mapping.NewIndex(mapping.Source{Records: []mapping.Record{film, series}})
	entry := seadex.Entry{AniListID: 1, Torrents: []seadex.Torrent{{IsBest: true, ReleaseGroup: "MTBB", Tracker: "Nyaa", URL: "https://nyaa.si/view/1"}}}
	res := match.New(match.Config{}).Match(t.Context(), []seadex.Entry{entry}, snap, idx, match.Memo{})
	var compared, uncovered []string
	for _, v := range New(Config{}).Verdicts(res.Matches, snap, idx) {
		if v.Verdict == VerdictNotOnSeaDex {
			uncovered = append(uncovered, v.Item.Arr)
		} else {
			compared = append(compared, v.Item.Arr+" "+string(v.Verdict))
		}
	}
	if want := []string{library.ArrRadarr + " " + string(VerdictBest)}; !slices.Equal(compared, want) {
		t.Errorf("Verdicts compared = %v, want %v", compared, want)
	}
	if want := []string{library.ArrSonarr}; !slices.Equal(uncovered, want) {
		t.Errorf("Verdicts not_on_seadex = %v, want %v: the film covers none of its parent series", uncovered, want)
	}
}
