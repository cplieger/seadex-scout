package match

import (
	"slices"
	"testing"

	"github.com/cplieger/seadex-scout/internal/library"
	"github.com/cplieger/seadex-scout/internal/mapping"
	"github.com/cplieger/seadex-scout/internal/seadex"
)

// Monogatari 15689 lands on aired S0E3-6, which Book order lists as S4E1-4
// (TheTVDB episode ids 4450835 to 4450838).
const monogatariTvdb = 102261

var monogatariSpecial = mapping.Record{
	AniListID: 15689, AniDBID: 9000, TvdbID: monogatariTvdb, SeasonKind: mapping.SeasonPresent,
}

var monogatariPlacements = []mapping.Placement{
	{Season: 0, Episode: 3, TVDBID: 4450835},
	{Season: 0, Episode: 4, TVDBID: 4450836},
	{Season: 0, Episode: 5, TVDBID: 4450837},
	{Season: 0, Episode: 6, TVDBID: 4450838},
}

func orderIndex() *mapping.Index {
	return mapping.NewIndex(mapping.Source{
		Records: []mapping.Record{monogatariSpecial},
		Mappings: map[int]mapping.Mapping{monogatariSpecial.AniDBID: {
			Specials: []int{3, 4, 5, 6}, SpecialsTvdb: monogatariTvdb, SpecialsEpisodes: 4,
			Placements: monogatariPlacements, PlacementsTvdb: monogatariTvdb,
		}},
	})
}

// bookSeries is Monogatari in Book order holding a file on Book S4E1-4,
// with Sonarr's TVDB episode ids, or with them all 0 before a refresh.
func bookSeries(sonarrHasIDs bool) library.Item {
	ids := map[int]int{}
	listed := map[int]library.ListedEpisode{}
	for ep := 1; ep <= 4; ep++ {
		ids[ep] = 0
		if sonarrHasIDs {
			ids[ep] = 4450834 + ep
		}
		listed[ep] = library.ListedEpisode{Group: "mtbb", HasFile: true}
	}
	return library.Item{
		Arr: library.ArrSonarr, ArrID: 2189, TvdbID: monogatariTvdb, HasFile: true,
		Order:        &library.Order{Type: "alternate", Name: "Book Order"},
		EpisodeTVDB:  map[int]map[int]int{0: {1: 0}, 4: ids},
		Listed:       map[int]map[int]library.ListedEpisode{4: listed},
		SeasonGroups: map[int][]string{4: {"mtbb"}},
	}
}

// TestMatchSpecialsOffReadsTheTranslatedPairs pins specials-are-season-zero
// for a series in another order: an aired special Book order files in a
// regular season is no special, and a copy that does not translate falls back
// to animap's aired placement, the only one known.
func TestMatchSpecialsOffReadsTheTranslatedPairs(t *testing.T) {
	unread := bookSeries(true)
	unread.EpisodeTVDB, unread.Listed = nil, nil
	for _, tc := range []struct {
		name       string
		item       library.Item
		wantHidden bool
	}{
		{name: "translated to Book S4", item: bookSeries(true), wantHidden: false},
		{name: "not translated, Sonarr lacking the ids", item: bookSeries(false), wantHidden: true},
		{name: "its episode list not read", item: unread, wantHidden: false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			snap := &library.Snapshot{Items: []library.Item{tc.item}}
			res := New(Config{AniList: &countingAniList{}, ExcludeSpecials: true}).Match(t.Context(), []seadex.Entry{{AniListID: 15689}}, snap, orderIndex(), Memo{})
			reason, hidden := hiddenReason(&res, 15689, library.ArrSonarr)
			if hidden != tc.wantHidden || hidden && reason != HiddenSpecialsOff {
				t.Errorf("hidden = %v (%q), want hidden for specials off: %v", hidden, reason, tc.wantHidden)
			}
		})
	}
}

// TestAFilmIsJudgedInTheSeriesThatHoldsItInAnotherOrder: animap places the film on a
// season-0 episode by its TVDB id alone, and Book order has it in season 4. Both
// copies are judged, the film in Radarr too.
func TestAFilmIsJudgedInTheSeriesThatHoldsItInAnotherOrder(t *testing.T) {
	rec := monogatariSpecial
	rec.TmdbMovies = []int{600}
	idx := mapping.NewIndex(mapping.Source{
		Records: []mapping.Record{rec},
		Mappings: map[int]mapping.Mapping{rec.AniDBID: {
			Placements: monogatariPlacements[:1], PlacementsTvdb: monogatariTvdb,
		}},
	})
	snap := &library.Snapshot{Items: []library.Item{
		bookSeries(true), {Arr: library.ArrRadarr, ArrID: 6, TmdbID: 600, HasFile: true, Groups: []string{"mtbb"}},
	}}
	res := New(Config{AniList: &countingAniList{}}).Match(t.Context(), []seadex.Entry{{AniListID: rec.AniListID}}, snap, idx, Memo{})
	if len(res.Matches) != 2 || len(res.Hidden) != 0 {
		t.Errorf("matches %+v, hidden %+v, want both copies", res.Matches, res.Hidden)
	}
}

// TestMatchCarriesThePlacements pins that a match carries animap's aired
// placements on its series, which Decide translates.
func TestMatchCarriesThePlacements(t *testing.T) {
	snap := &library.Snapshot{Items: []library.Item{bookSeries(true)}}
	res := New(Config{AniList: &countingAniList{}}).Match(t.Context(), []seadex.Entry{{AniListID: 15689}}, snap, orderIndex(), Memo{})
	if len(res.Matches) != 1 {
		t.Fatalf("Matches = %+v, want the Sonarr copy", res.Matches)
	}
	m := &res.Matches[0]
	if !slices.Equal(m.Placements, monogatariPlacements) {
		t.Errorf("Placements = %v, want %v", m.Placements, monogatariPlacements)
	}
	if got := m.AlignEntry().Placements; !slices.Equal(got, monogatariPlacements) {
		t.Errorf("AlignEntry().Placements = %v, want %v", got, monogatariPlacements)
	}
	if m.Special() {
		t.Error("Special() = true, want false: Book order files the entry in season 4")
	}
}
