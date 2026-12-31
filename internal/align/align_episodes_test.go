package align_test

import (
	"slices"
	"testing"

	"github.com/cplieger/seadex-scout/internal/align"
	"github.com/cplieger/seadex-scout/internal/library"
	"github.com/cplieger/seadex-scout/internal/mapping"
	"github.com/cplieger/seadex-scout/internal/release"
)

func specialsItem() library.Item {
	return library.Item{
		Arr:          library.ArrSonarr,
		SeasonGroups: map[int][]string{0: {"mtbb", "oz"}, 1: {"subsplease"}},
		Specials: map[int]library.ListedEpisode{
			4:  {Group: "oz", HasFile: true},
			9:  {Group: "mtbb", HasFile: true},
			10: {Group: "mtbb", HasFile: true},
			11: {},
		},
	}
}

var mappedZeroOVA = mapping.Record{TvdbID: 1, SeasonKind: mapping.SeasonPresent}

func TestDecideEpisodesJudgesOnlyThePlacedFiles(t *testing.T) {
	item := specialsItem()
	for _, tc := range []struct {
		name     string
		listing  align.Listing
		standing align.Standing
	}{
		{"its own group is best", align.Listing{Best: []string{"mtbb"}}, align.StandingBest},
		{"another work's group is not its best", align.Listing{Best: []string{"oz"}, Alt: []string{"mtbb"}}, align.StandingAlt},
		{"a group nobody lists", align.Listing{Best: []string{"subsplease"}}, align.StandingUnlisted},
	} {
		t.Run(tc.name, func(t *testing.T) {
			d := align.Decide(&item, &align.Entry{Record: &mappedZeroOVA, Specials: []int{9, 10}}, &tc.listing)
			if d.Kind != align.ScopeEpisodes || d.Standing != tc.standing {
				t.Errorf("Decide(S00E09-E10, %+v) = %v/%v, want episodes/%v", tc.listing, d.Kind, d.Standing, tc.standing)
			}
			if !slices.Equal(d.Groups, []string{"mtbb"}) || d.Approx || d.Season != 0 {
				t.Errorf("Decide(S00E09-E10) = groups %v approx %v season %d, want [mtbb], exact, season 0", d.Groups, d.Approx, d.Season)
			}
			if !slices.Equal(align.Numbers(&d), []int{9, 10}) || len(d.MissingPairs) != 0 {
				t.Errorf("Decide(S00E09-E10) episodes = %v missing %v, want [9 10] and none", align.Numbers(&d), d.MissingPairs)
			}
		})
	}
}

func TestDecideEpisodesJudgesTheHeldParts(t *testing.T) {
	item := specialsItem()
	d := align.Decide(&item, &align.Entry{Record: &mappedZeroOVA, Specials: []int{10, 11}}, &align.Listing{Best: []string{"mtbb"}})
	if d.Kind != align.ScopeEpisodes || d.Standing != align.StandingBest {
		t.Errorf("Decide(S00E10-E11, E11 empty) = %v/%v, want episodes/best on the held part", d.Kind, d.Standing)
	}
	if !slices.Equal(d.MissingPairs, []align.Pair{{Season: 0, Episode: 11}}) {
		t.Errorf("Decide(S00E10-E11) missing = %v, want [11]", d.MissingPairs)
	}
	none := align.Decide(&item, &align.Entry{Record: &mappedZeroOVA, Specials: []int{11}}, &align.Listing{Best: []string{"mtbb"}})
	if none.Kind != align.ScopeEpisodes || none.Standing != align.StandingNoFile || none.Approx || len(none.Groups) != 0 {
		t.Errorf("Decide(S00E11, empty) = %v/%v approx %v groups %v, want an exact episodes no_file", none.Kind, none.Standing, none.Approx, none.Groups)
	}
}

func TestDecideEpisodesFallsBackToOffered(t *testing.T) {
	unread := specialsItem()
	unread.Specials = nil
	listed := specialsItem()
	for _, tc := range []struct {
		name     string
		item     library.Item
		specials []int
	}{
		{"episodes never read", unread, []int{9}},
		{"a placed episode Sonarr does not list", listed, []int{9, 96}},
		{"no placement", listed, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			d := align.Decide(&tc.item, &align.Entry{Record: &mappedZeroOVA, Specials: tc.specials}, &align.Listing{Best: []string{"mtbb"}})
			if d.Kind != align.ScopeOffered || d.Standing != align.StandingUnverified || !d.Approx || align.Numbers(&d) != nil {
				t.Errorf("Decide(%v) = %v/%v approx %v episodes %v, want the offered bucket, unverified and approximate",
					tc.specials, d.Kind, d.Standing, d.Approx, align.Numbers(&d))
			}
		})
	}
}

func TestDecideEpisodesNeverOverridesTheArrOrASeason(t *testing.T) {
	film := library.Item{Arr: library.ArrRadarr, Groups: []string{"oz"}, HasFile: true}
	if d := align.Decide(&film, &align.Entry{Record: &mappedZeroOVA, Specials: []int{9}}, &align.Listing{Best: []string{"oz"}}); d.Kind != align.ScopeMovie {
		t.Errorf("Decide(Radarr film, placed) kind = %v, want movie", d.Kind)
	}
	item := specialsItem()
	season := mapping.Record{TvdbID: 1, SeasonKind: mapping.SeasonPresent, SeasonTvdb: 1}
	if d := align.Decide(&item, &align.Entry{Record: &season, Specials: []int{9}}, &align.Listing{Best: []string{"subsplease"}}); d.Kind != align.ScopeSeason || align.Numbers(&d) != nil {
		t.Errorf("Decide(season 1, placed) = %v episodes %v, want season and no episodes", d.Kind, align.Numbers(&d))
	}
}

func TestDecideEpisodesFoldsRevisionsPerGroup(t *testing.T) {
	v1 := release.ArrRevision(1, false)
	v2 := release.ArrRevision(2, false)
	item := library.Item{Arr: library.ArrSonarr, SeasonGroups: map[int][]string{0: {"mtbb"}}, Specials: map[int]library.ListedEpisode{
		1: {Group: "mtbb", Revision: v1, HasFile: true},
		2: {Group: "mtbb", Revision: v1, HasFile: true},
	}}
	listing := align.Listing{Best: []string{"mtbb"}, BestRevisions: map[string]release.Revision{"mtbb": v2}}
	if d := align.Decide(&item, &align.Entry{Record: &mappedZeroOVA, Specials: []int{1, 2}}, &listing); d.Standing != align.StandingBestSuperseded {
		t.Errorf("Decide(both parts v1, SeaDex v2) = %v, want superseded", d.Standing)
	}
	item.Specials[2] = library.ListedEpisode{Group: "mtbb", Revision: v2, HasFile: true}
	if d := align.Decide(&item, &align.Entry{Record: &mappedZeroOVA, Specials: []int{1, 2}}, &listing); d.Standing != align.StandingBest {
		t.Errorf("Decide(one part v2, SeaDex v2) = %v, want best", d.Standing)
	}
}

func TestClaimsCoverageIgnoresAPlacedSpecial(t *testing.T) {
	item := specialsItem()
	if align.ClaimsCoverage(&item, &mappedZeroOVA) {
		t.Error("ClaimsCoverage(a season-0 OVA on a Sonarr series) = true, want false")
	}
}

// filmsItem lists season 1 as seven films, two held: E1 on mtbb, E2 on oz.
func filmsItem() library.Item {
	listed := map[int]library.ListedEpisode{1: {Group: "mtbb", HasFile: true}, 2: {Group: "oz", HasFile: true}}
	for ep := 3; ep <= 7; ep++ {
		listed[ep] = library.ListedEpisode{}
	}
	return library.Item{
		Arr: library.ArrSonarr, SeasonGroups: map[int][]string{1: {"mtbb", "oz"}},
		Listed: map[int]map[int]library.ListedEpisode{1: listed},
	}
}

var seasonOneFilm = mapping.Record{TmdbMovies: []int{1}, TvdbID: 1, SeasonKind: mapping.SeasonPresent, SeasonTvdb: 1}

// An entry placed on some of a positive season's listed episodes is judged
// on those files only, its season stamped on the decision.
func TestDecideEpisodesOnAPartOfAPositiveSeason(t *testing.T) {
	item := filmsItem()
	d := align.Decide(&item, &align.Entry{Record: &seasonOneFilm, Episodes: []int{1}}, &align.Listing{Best: []string{"mtbb"}})
	if d.Kind != align.ScopeEpisodes || d.Standing != align.StandingBest || d.Season != 1 || d.Approx {
		t.Errorf("Decide(S01E01 of seven) = %v/%v season %d approx %v, want exact episodes/best on season 1", d.Kind, d.Standing, d.Season, d.Approx)
	}
	if !slices.Equal(d.Groups, []string{"mtbb"}) || !slices.Equal(align.Numbers(&d), []int{1}) {
		t.Errorf("Decide(S01E01 of seven) groups %v episodes %v, want [mtbb] and [1]: the other film's oz is not this entry's", d.Groups, align.Numbers(&d))
	}
	missing := align.Decide(&item, &align.Entry{Record: &seasonOneFilm, Episodes: []int{3}}, &align.Listing{Best: []string{"mtbb"}})
	if missing.Kind != align.ScopeEpisodes || missing.Standing != align.StandingNoFile || !slices.Equal(missing.MissingPairs, []align.Pair{{Season: 1, Episode: 3}}) {
		t.Errorf("Decide(S01E03, empty) = %v/%v missing %v, want episodes no_file missing [3]", missing.Kind, missing.Standing, missing.MissingPairs)
	}
}

// Without evidence that the placed episodes are a part of the season, the
// season scope stays: an equal set, an unknown listing, a placed episode
// Sonarr does not list, or no placement.
func TestDecideEpisodesOnAPositiveSeasonFallsBackToTheSeason(t *testing.T) {
	unknown := filmsItem()
	unknown.Listed = nil
	otherSeason := filmsItem()
	otherSeason.Listed = map[int]map[int]library.ListedEpisode{2: otherSeason.Listed[1]}
	all := []int{1, 2, 3, 4, 5, 6, 7}
	for _, tc := range []struct {
		name     string
		item     library.Item
		episodes []int
	}{
		{"every listed episode", filmsItem(), all},
		{"the season's listing unknown", unknown, []int{1}},
		{"only another season listed", otherSeason, []int{1}},
		{"a placed episode Sonarr does not list", filmsItem(), []int{1, 8}},
		{"no placement", filmsItem(), nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			d := align.Decide(&tc.item, &align.Entry{Record: &seasonOneFilm, Episodes: tc.episodes}, &align.Listing{Best: []string{"mtbb"}})
			if d.Kind != align.ScopeSeason || d.Season != 1 || align.Numbers(&d) != nil || !slices.Equal(d.Groups, []string{"mtbb", "oz"}) {
				t.Errorf("Decide(%v) = %v season %d episodes %v groups %v, want the whole season 1", tc.episodes, d.Kind, d.Season, align.Numbers(&d), d.Groups)
			}
		})
	}
}
