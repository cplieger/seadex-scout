package align

import (
	"testing"

	"github.com/cplieger/seadex-scout/internal/library"
	"github.com/cplieger/seadex-scout/internal/mapping"
	"github.com/cplieger/seadex-scout/internal/release"
)

func sizeSet(sizes ...int64) map[int64]bool {
	set := make(map[int64]bool)
	for _, s := range sizes {
		set[s] = true
	}
	return set
}

// heldSeason is a series whose season 1 holds one file of each size, by group.
func heldSeason(groups []string, sizes ...int64) *library.Item {
	item := &library.Item{
		Arr: library.ArrSonarr, HasFile: true, Groups: groups, SeasonGroups: map[int][]string{1: groups},
		SeasonEpisodes: map[int]map[int]library.Episode{1: {}}, FileBytes: map[int]int64{},
	}
	for i, size := range sizes {
		item.SeasonEpisodes[1][i+1] = library.Episode{File: i + 1}
		item.FileBytes[i+1] = size
	}
	return item
}

// TestFileSizesTellTheHeldRelease: with every file's exact size on SeaDex's
// list, the sizes tell which release is held, whatever the groups say; one file
// they do not name leaves it to the groups. The listing is group g's best release
// (100, 200, an extra of 9) and its older one (110, 210), and x's alt (300).
func TestFileSizesTellTheHeldRelease(t *testing.T) {
	listing := func() *Listing {
		return &Listing{
			Best: []string{"g"}, Alt: []string{"x"}, BestRevisions: map[string]release.Revision{"g": {Version: 2}},
			BestSizes: sizeSet(100, 200, 9), BestEpisodes: [][]int64{nil, {100, 200}}, Sizes: sizeSet(100, 200, 9, 110, 210, 300),
		}
	}
	for name, tc := range map[string]struct {
		groups  []string
		sizes   []int64
		want    Standing
		outcome Outcome
		bySize  bool
	}{
		"the best release":                        {groups: []string{"g"}, sizes: []int64{100, 200}, want: StandingBest, outcome: OutcomeAligned, bySize: true},
		"the best release under no group":         {groups: []string{release.NoGroup}, sizes: []int64{100, 200}, want: StandingBest, outcome: OutcomeAligned, bySize: true},
		"the same group's other release":          {groups: []string{"g"}, sizes: []int64{110, 210}, want: StandingAlt, outcome: OutcomeDiverged, bySize: true},
		"two alts of two groups":                  {groups: []string{"g", "x"}, sizes: []int64{110, 300}, want: StandingAlt, outcome: OutcomeDiverged, bySize: true},
		"all of the best and what it has not":     {groups: []string{"g", "x"}, sizes: []int64{100, 200, 300}, want: StandingBest, outcome: OutcomeAligned, bySize: true},
		"a part of the best beside an alt":        {groups: []string{"g", "x"}, sizes: []int64{100, 210}, want: StandingBest, outcome: OutcomeAligned},
		"a file of another size":                  {groups: []string{"g"}, sizes: []int64{100, 201}, want: StandingBest, outcome: OutcomeAligned},
		"a file of an unknown size":               {groups: []string{"x"}, sizes: []int64{100, 0}, want: StandingAlt, outcome: OutcomeDiverged},
		"no file named, a group SeaDex lists not": {groups: []string{"y"}, sizes: []int64{1, 2}, want: StandingUnlisted, outcome: OutcomeDiverged},
	} {
		t.Run(name, func(t *testing.T) {
			item := heldSeason(tc.groups, tc.sizes...)
			for scope, rec := range map[string]*mapping.Record{
				"season": {SeasonTvdb: 1, SeasonKind: mapping.SeasonPresent}, "whole series": {SeasonKind: mapping.SeasonAbsent},
			} {
				d := Decide(item, &Entry{Record: rec}, listing())
				if d.Standing != tc.want || d.Outcome != tc.outcome || d.BySize != tc.bySize {
					t.Errorf("%s: standing %v, outcome %v, by size %v, want %v, %v, %v", scope, d.Standing, d.Outcome, d.BySize, tc.want, tc.outcome, tc.bySize)
				}
			}
		})
	}
}

// TestAFilmIsToldByItsSize: a movie's one file decides as a season's do.
func TestAFilmIsToldByItsSize(t *testing.T) {
	listing := &Listing{Best: []string{"g"}, BestSizes: sizeSet(100), BestEpisodes: [][]int64{{100}}, Sizes: sizeSet(100, 110)}
	for size, want := range map[int64]Standing{100: StandingBest, 110: StandingAlt} {
		item := &library.Item{Arr: library.ArrRadarr, HasFile: true, Groups: []string{"g"}, FileBytes: map[int]int64{7: size}}
		if d := Decide(item, &Entry{Record: &mapping.Record{}}, listing); d.Standing != want || !d.BySize {
			t.Errorf("a film of %d bytes: standing %v, by size %v, want %v by size", size, d.Standing, d.BySize, want)
		}
	}
}

// TestAFileOnNoEpisodeLeavesTheUnitToTheGroups: a file Sonarr ties to no episode
// may be the season's too, so the others' sizes prove nothing about it.
func TestAFileOnNoEpisodeLeavesTheUnitToTheGroups(t *testing.T) {
	item := heldSeason([]string{"g"}, 110, 210)
	item.FileBytes[9] = 777
	listing := &Listing{Best: []string{"g"}, BestSizes: sizeSet(100, 200), Sizes: sizeSet(100, 200, 110, 210)}
	if d := Decide(item, &Entry{Record: &mapping.Record{SeasonTvdb: 1, SeasonKind: mapping.SeasonPresent}}, listing); d.Standing != StandingBest || d.BySize {
		t.Errorf("standing %v, by size %v, want best by the group", d.Standing, d.BySize)
	}
}

// TestAWholeSeriesIsToldBySizeOnlyAsAWhole: with every season told by its sizes
// one alt makes the series an alt; one season they do not tell leaves all of it,
// revisions too, to the groups.
func TestAWholeSeriesIsToldBySizeOnlyAsAWhole(t *testing.T) {
	v1, v2 := release.Revision{Version: 1}, release.ParseTitleRevision("Show [v2]")
	listing := &Listing{
		Best: []string{"g", "k"}, BestRevisions: map[string]release.Revision{"g": v2, "k": v2},
		BestSizes: sizeSet(100, 200), Sizes: sizeSet(100, 200, 110),
	}
	for name, tc := range map[string]struct {
		first, second int64
		want          Standing
		bySize        bool
	}{
		"two bests":             {first: 100, second: 200, want: StandingBest, bySize: true},
		"a best and an alt":     {first: 110, second: 200, want: StandingAlt, bySize: true},
		"a best and an unknown": {first: 777, second: 200, want: StandingBest},
		"an alt and an unknown": {first: 110, second: 777, want: StandingBest},
	} {
		t.Run(name, func(t *testing.T) {
			item := heldSeason([]string{"g"}, tc.first)
			item.SeasonGroups[2] = []string{"k"}
			item.SeasonEpisodes[2] = map[int]library.Episode{1: {File: 5}}
			item.FileBytes[5] = tc.second
			item.SeasonRevisions = map[int]map[string]release.Revision{1: {"g": v1}, 2: {"k": v2}}
			d := Decide(item, &Entry{Record: &mapping.Record{SeasonKind: mapping.SeasonAbsent}}, listing)
			if d.Standing != tc.want || d.BySize != tc.bySize {
				t.Errorf("standing %v, by size %v, want %v, %v", d.Standing, d.BySize, tc.want, tc.bySize)
			}
		})
	}
}

// TestABestFileOfNoSizeProvesNoAlt: a best release's file whose size SeaDex does
// not give could be the held one.
func TestABestFileOfNoSizeProvesNoAlt(t *testing.T) {
	listing := &Listing{Best: []string{"g"}, BestSizes: sizeSet(0, 200), Sizes: sizeSet(0, 200, 110)}
	if d := Decide(heldSeason([]string{"g"}, 110), &Entry{Record: &mapping.Record{SeasonTvdb: 1, SeasonKind: mapping.SeasonPresent}}, listing); d.Standing != StandingBest || d.BySize {
		t.Errorf("standing %v, by size %v, want best by the group", d.Standing, d.BySize)
	}
}
