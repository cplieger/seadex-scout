package align

import (
	"slices"
	"testing"

	"github.com/cplieger/seadex-scout/internal/library"
	"github.com/cplieger/seadex-scout/internal/mapping"
	"github.com/cplieger/seadex-scout/internal/payload"
	"github.com/cplieger/seadex-scout/internal/release"
)

var (
	seasonOne   = mapping.Record{SeasonTvdb: 1, SeasonKind: mapping.SeasonPresent}
	seasonTwo   = mapping.Record{SeasonTvdb: 2, SeasonKind: mapping.SeasonPresent}
	specialsRec = mapping.Record{SeasonKind: mapping.SeasonPresent}
)

type heldFile struct {
	group                 string
	size                  int64
	first, last, absolute int // absolute is the first episode's
}

// seriesOf is a Sonarr series holding files on season.
func seriesOf(season int, files ...heldFile) *library.Item {
	item := &library.Item{
		Arr: library.ArrSonarr, HasFile: true, SeasonGroups: map[int][]string{},
		SeasonEpisodes: map[int]map[int]library.Episode{season: {}}, FileBytes: map[int]int64{},
	}
	listed := map[int]library.ListedEpisode{}
	for i, f := range files {
		for ep := f.first; ep <= f.last; ep++ {
			on := library.Episode{File: i + 1}
			if f.absolute > 0 {
				on.Absolute = f.absolute + ep - f.first
			}
			item.SeasonEpisodes[season][ep] = on
			listed[ep] = library.ListedEpisode{Group: f.group, HasFile: true}
		}
		item.FileBytes[i+1] = f.size
		if !slices.Contains(item.SeasonGroups[season], f.group) {
			item.SeasonGroups[season] = append(item.SeasonGroups[season], f.group)
		}
	}
	if season == specialSeason {
		item.Specials = listed
	} else {
		item.Listed = map[int]map[int]library.ListedEpisode{season: listed}
	}
	return item
}

// bestOfFour is a listing whose best release, by group g, has episodes 1 to 4 of
// season 1 in files of 100 to 103 bytes, and whose alt, by x, has 303 and 304.
func bestOfFour() *Listing {
	return &Listing{
		Best: []string{"g"}, Alt: []string{"x"}, BestSizes: sizeSet(100, 101, 102, 103),
		Sizes: sizeSet(100, 101, 102, 103, 303, 304), Downloads: [][]payload.EpisodeSpan{{{Season: 1, First: 1, Last: 4}}},
	}
}

func best(ep int) heldFile { return heldFile{group: "g", size: int64(99 + ep), first: ep, last: ep} }

func other(group string, size int64, ep int) heldFile {
	return heldFile{group: group, size: size, first: ep, last: ep}
}

// TestASeasonPartlyAtBestIsJudgedOnItsOtherFiles: a season stops being at best when
// a best release has the episodes of every file that is from none, and the
// decision is then about those episodes and files alone.
func TestASeasonPartlyAtBestIsJudgedOnItsOtherFiles(t *testing.T) {
	absolute := func(spans ...payload.EpisodeSpan) *Listing {
		l := bestOfFour()
		l.Downloads = [][]payload.EpisodeSpan{spans}
		return l
	}
	for name, tc := range map[string]struct {
		item     *library.Item
		entry    Entry
		listing  *Listing
		episodes []int
		groups   []string
		standing Standing
		bySize   bool
	}{
		"an alt told by its sizes": {
			item: seriesOf(1, best(1), best(2), other("x", 303, 3), other("x", 304, 4)), entry: Entry{Record: &seasonOne}, listing: bestOfFour(),
			episodes: []int{3, 4}, groups: []string{"x"}, standing: StandingAlt, bySize: true,
		},
		"an alt by the best release's own group": {
			item: seriesOf(1, best(1), best(2), other("g", 303, 3), other("g", 304, 4)), entry: Entry{Record: &seasonOne}, listing: bestOfFour(),
			episodes: []int{3, 4}, groups: []string{"g"}, standing: StandingAlt, bySize: true,
		},
		"an alt told by its size under no group": {
			item: seriesOf(1, best(1), other(release.NoGroup, 303, 2)), entry: Entry{Record: &seasonOne}, listing: bestOfFour(),
			episodes: []int{2}, groups: []string{release.NoGroup}, standing: StandingAlt, bySize: true,
		},
		"an alt told by its group": {
			item: seriesOf(1, best(1), other("x", 777, 2)), entry: Entry{Record: &seasonOne}, listing: bestOfFour(),
			episodes: []int{2}, groups: []string{"x"}, standing: StandingAlt,
		},
		"an alt beside a group SeaDex does not list": {
			item: seriesOf(1, best(1), other("x", 303, 2), other("z", 778, 3)), entry: Entry{Record: &seasonOne}, listing: bestOfFour(),
			episodes: []int{2, 3}, groups: []string{"x", "z"}, standing: StandingUnlisted,
		},
		"files of two groups SeaDex does not list": {
			item: seriesOf(1, best(1), other("z", 777, 2), other("y", 778, 3)), entry: Entry{Record: &seasonOne}, listing: bestOfFour(),
			episodes: []int{2, 3}, groups: []string{"y", "z"}, standing: StandingUnlisted,
		},
		"a best release's file under no group is at best": {
			item: seriesOf(1, best(1), other(release.NoGroup, 101, 2), other("x", 303, 3)), entry: Entry{Record: &seasonOne}, listing: bestOfFour(),
			episodes: []int{3}, groups: []string{"x"}, standing: StandingAlt, bySize: true,
		},
		"a file of two episodes": {
			item: seriesOf(1, best(1), heldFile{group: "x", size: 303, first: 2, last: 3}), entry: Entry{Record: &seasonOne}, listing: bestOfFour(),
			episodes: []int{2, 3}, groups: []string{"x"}, standing: StandingAlt, bySize: true,
		},
		"a best release numbered through the series": {
			item:     seriesOf(2, heldFile{group: "g", size: 100, first: 1, last: 1, absolute: 14}, heldFile{group: "x", size: 303, first: 2, last: 2, absolute: 15}),
			entry:    Entry{Record: &seasonTwo},
			listing:  absolute(payload.EpisodeSpan{Season: payload.AbsoluteSeason, First: 14, Last: 14}, payload.EpisodeSpan{Season: payload.AbsoluteSeason, First: 15, Last: 15}),
			episodes: []int{2}, groups: []string{"x"}, standing: StandingAlt, bySize: true,
		},
		"one season numbered through": {
			item:  seriesOf(1, heldFile{group: "g", size: 100, first: 1, last: 1, absolute: 1}, heldFile{group: "x", size: 303, first: 2, last: 2, absolute: 2}),
			entry: Entry{Record: &seasonOne}, listing: absolute(payload.EpisodeSpan{Season: payload.AbsoluteSeason, First: 1, Last: 2}),
			episodes: []int{2}, groups: []string{"x"}, standing: StandingAlt, bySize: true,
		},
		"placed specials": {
			item: seriesOf(0, best(1), other("x", 303, 2), other("y", 5, 9)), entry: Entry{Record: &specialsRec, Specials: []int{1, 2}},
			listing:  absolute(payload.EpisodeSpan{Season: 0, First: 1, Last: 1}, payload.EpisodeSpan{Season: 0, First: 2, Last: 2}),
			episodes: []int{2}, groups: []string{"x"}, standing: StandingAlt, bySize: true,
		},
		"placed episodes of a season": {
			item: seriesOf(1, best(1), other("x", 303, 2), other("y", 5, 3)), entry: Entry{Record: &seasonOne, Episodes: []int{1, 2}}, listing: bestOfFour(),
			episodes: []int{2}, groups: []string{"x"}, standing: StandingAlt, bySize: true,
		},
	} {
		t.Run(name, func(t *testing.T) {
			d := Decide(tc.item, &tc.entry, tc.listing)
			if d.Standing != tc.standing || d.Outcome != OutcomeDiverged || d.BySize != tc.bySize || !d.PartlyBest {
				t.Errorf("standing %v, outcome %v, by size %v, partly best %v, want %v, %v, %v and partly best",
					d.Standing, d.Outcome, d.BySize, d.PartlyBest, tc.standing, OutcomeDiverged, tc.bySize)
			}
			if d.Kind != ScopeEpisodes || d.Season != tc.entry.Record.SeasonTvdb || !slices.Equal(Numbers(&d), tc.episodes) || !slices.Equal(d.Groups, tc.groups) || len(d.MissingPairs) != 0 {
				t.Errorf("%v %d, episodes %v, groups %v, missing %v, want episodes %v of season %d by %v",
					d.Kind, d.Season, Numbers(&d), d.Groups, d.MissingPairs, tc.episodes, tc.entry.Record.SeasonTvdb, tc.groups)
			}
		})
	}
}

// TestASeasonInDoubtStaysAtBest: with one file that may be from a best release, or
// whose episodes no best release surely has, a season holding a best group's file
// is at best.
func TestASeasonInDoubtStaysAtBest(t *testing.T) {
	with := func(change func(*library.Item, *Listing)) (*library.Item, *Listing) {
		item, listing := seriesOf(1, best(1), best(2), other("x", 303, 3), other("x", 304, 4)), bestOfFour()
		change(item, listing)
		return item, listing
	}
	for name, change := range map[string]func(*library.Item, *Listing){
		"the best release lacks the last episode": func(_ *library.Item, l *Listing) { l.Downloads[0][0].Last = 3 },
		"the best release starts later":           func(_ *library.Item, l *Listing) { l.Downloads[0][0].First = 4 },
		"no best release states its episodes":     func(_ *library.Item, l *Listing) { l.Downloads[0] = nil },
		"the best release names another season":   func(_ *library.Item, l *Listing) { l.Downloads[0][0].Season = 2 },
		"no one best release has all of them": func(_ *library.Item, l *Listing) {
			l.Downloads = [][]payload.EpisodeSpan{{{Season: 1, First: 1, Last: 3}}, {{Season: 1, First: 4, Last: 4}}}
		},
		"a file that also holds a special": func(it *library.Item, _ *Listing) {
			it.SeasonEpisodes[0] = map[int]library.Episode{1: {File: 4}}
		},
		"files of the best group in sizes SeaDex does not list": func(it *library.Item, _ *Listing) {
			it.Listed[1][3], it.Listed[1][4] = library.ListedEpisode{Group: "g", HasFile: true}, library.ListedEpisode{Group: "g", HasFile: true}
			it.FileBytes[3], it.FileBytes[4] = 777, 778
		},
		"a file of unknown size": func(it *library.Item, _ *Listing) { it.FileBytes[4] = 0 },
		"a file of unknown group": func(it *library.Item, _ *Listing) {
			it.Listed[1][4], it.FileBytes[4] = library.ListedEpisode{Group: release.NoGroup, HasFile: true}, 777
		},
		"a best release of unknown group": func(it *library.Item, l *Listing) {
			l.Best, it.FileBytes[4] = append(l.Best, release.NoGroup), 777
		},
		"Sonarr's listing is unknown": func(it *library.Item, _ *Listing) { it.Listed = nil },
		"an episode in two files":     func(it *library.Item, _ *Listing) { it.FileBytes[9] = 102 },
	} {
		t.Run(name, func(t *testing.T) {
			item, listing := with(change)
			d := Decide(item, &Entry{Record: &seasonOne}, listing)
			if d.Standing != StandingBest || d.Outcome != OutcomeAligned || d.Kind != ScopeSeason || d.PartlyBest || Numbers(&d) != nil {
				t.Errorf("standing %v, outcome %v, %v, partly best %v, episodes %v, want the season at best", d.Standing, d.Outcome, d.Kind, d.PartlyBest, Numbers(&d))
			}
		})
	}
}

// TestAnAbsoluteNumberInDoubtPlacesNothing: a number through the series places a
// best release's file only when one episode carries it and the season has no
// episode of that number itself, as "- 13" can also be episode 13 of season 2.
func TestAnAbsoluteNumberInDoubtPlacesNothing(t *testing.T) {
	for name, change := range map[string]func(*library.Item){
		"two episodes carry it": func(it *library.Item) {
			it.SeasonEpisodes[3], it.FileBytes[9] = map[int]library.Episode{1: {File: 9, Absolute: 15}}, 5
		},
		"the season has an episode of that number": func(it *library.Item) { it.Listed[2][15] = library.ListedEpisode{} },
	} {
		t.Run(name, func(t *testing.T) {
			item := seriesOf(2, heldFile{group: "g", size: 100, first: 1, last: 1, absolute: 14}, heldFile{group: "x", size: 303, first: 2, last: 2, absolute: 15})
			change(item)
			listing := bestOfFour()
			listing.Downloads = [][]payload.EpisodeSpan{{{Season: payload.AbsoluteSeason, First: 14, Last: 15}}}
			if d := Decide(item, &Entry{Record: &seasonTwo}, listing); d.Standing != StandingBest || d.PartlyBest {
				t.Errorf("standing %v, partly best %v, want the season at best", d.Standing, d.PartlyBest)
			}
		})
	}
}

// TestAPartOfASeasonIsJudgedByItsOwnEpisodesAlone: an entry on episodes 3 and 4 of a
// season another entry has the rest of, one of them at best. A number without a season can be the entry's own count, and a
// file that reaches into another entry's episodes is no upgrade of this one.
func TestAPartOfASeasonIsJudgedByItsOwnEpisodesAlone(t *testing.T) {
	const through = payload.AbsoluteSeason
	for name, tc := range map[string]struct {
		spans  payload.EpisodeSpan
		last   heldFile
		partly bool
	}{
		"numbered with their season":   {spans: payload.EpisodeSpan{Season: 1, First: 3, Last: 4}, last: other("x", 304, 4), partly: true},
		"numbered without a season":    {spans: payload.EpisodeSpan{Season: through, First: 3, Last: 4}, last: other("x", 304, 4)},
		"a file reaching past its end": {spans: payload.EpisodeSpan{Season: 1, First: 3, Last: 5}, last: heldFile{group: "x", size: 304, first: 4, last: 5, absolute: 4}},
	} {
		t.Run(name, func(t *testing.T) {
			tc.last.absolute = 4
			item := seriesOf(1, best(1), best(2), heldFile{group: "g", size: 102, first: 3, last: 3, absolute: 3}, tc.last)
			item.Listed[1][5] = library.ListedEpisode{Group: "x", HasFile: true}
			listing := bestOfFour()
			listing.Downloads = [][]payload.EpisodeSpan{{tc.spans}}
			d := Decide(item, &Entry{Record: &seasonOne, Episodes: []int{3, 4}, SiblingSeasons: []int{1}}, listing)
			if d.PartlyBest != tc.partly || (d.Standing == StandingBest) == tc.partly {
				t.Errorf("partly best %v, standing %v, want partly best %v", d.PartlyBest, d.Standing, tc.partly)
			}
		})
	}
}

// TestASpecialIsPlacedByItsSeasonAlone: a number without a season names no special,
// also where one carries that number through the series.
func TestASpecialIsPlacedByItsSeasonAlone(t *testing.T) {
	item, listing := seriesOf(0, best(1), heldFile{group: "x", size: 303, first: 2, last: 2, absolute: 2}), bestOfFour()
	listing.Downloads[0][0].Season = payload.AbsoluteSeason
	if d := Decide(item, &Entry{Record: &specialsRec, Specials: []int{1, 2}}, listing); d.PartlyBest {
		t.Errorf("partly best on episodes %v, want the specials at best", Numbers(&d))
	}
}

// TestASeasonSharedByTwoEntriesStaysAtBest: the files from none of this entry's best
// releases can be the other entry's best.
func TestASeasonSharedByTwoEntriesStaysAtBest(t *testing.T) {
	item := seriesOf(1, best(1), other("x", 303, 2))
	for name, tc := range map[string]struct {
		siblings []int
		partly   bool
	}{"shared": {siblings: []int{1}}, "another season shared": {siblings: []int{2}, partly: true}} {
		t.Run(name, func(t *testing.T) {
			if d := Decide(item, &Entry{Record: &seasonOne, SiblingSeasons: tc.siblings}, bestOfFour()); d.PartlyBest != tc.partly {
				t.Errorf("partly best %v, standing %v, want partly best %v", d.PartlyBest, d.Standing, tc.partly)
			}
		})
	}
}

// TestAnAltWithoutAGroupLeavesTheOtherFileUnverified: the file is surely from no best
// release, and it may be that alt.
func TestAnAltWithoutAGroupLeavesTheOtherFileUnverified(t *testing.T) {
	listing := bestOfFour()
	listing.Alt = []string{release.NoGroup}
	d := Decide(seriesOf(1, best(1), other("z", 777, 2)), &Entry{Record: &seasonOne}, listing)
	if !d.PartlyBest || d.Standing != StandingUnverified || !slices.Equal(Numbers(&d), []int{2}) {
		t.Errorf("partly best %v, standing %v, episodes %v, want episode 2 unverified", d.PartlyBest, d.Standing, Numbers(&d))
	}
}

// TestTheUpgradeNamesTheReleasesThatHaveIt: among three releases, the places of the
// two that have the episode to upgrade.
func TestTheUpgradeNamesTheReleasesThatHaveIt(t *testing.T) {
	listing := bestOfFour()
	listing.Downloads = [][]payload.EpisodeSpan{{{Season: 1, First: 2, Last: 2}}, {{Season: 1, First: 1, Last: 1}}, {{Season: 1, First: 1, Last: 4}}}
	if d := Decide(seriesOf(1, best(1), other("x", 303, 2)), &Entry{Record: &seasonOne}, listing); !slices.Equal(d.From, []int{0, 2}) {
		t.Errorf("from %v, want 0 and 2", d.From)
	}
}

// TestAnOlderRevisionBesideAnotherGroupStaysTheRevisions: a best group held only at an
// older revision is already reported, so its season is not judged by its other files.
func TestAnOlderRevisionBesideAnotherGroupStaysTheRevisions(t *testing.T) {
	item, listing := seriesOf(1, other("g", 777, 1), other("x", 303, 2)), bestOfFour()
	item.SeasonRevisions = map[int]map[string]release.Revision{1: {"g": release.ParseRevision("Show - S01E01 [G].mkv", false)}}
	listing.BestRevisions = map[string]release.Revision{"g": release.ArrRevision(2, false)}
	if d := Decide(item, &Entry{Record: &seasonOne}, listing); d.Standing != StandingBestSuperseded || d.Kind != ScopeSeason || d.PartlyBest {
		t.Errorf("standing %v, %v, partly best %v, want the season's older revision", d.Standing, d.Kind, d.PartlyBest)
	}
}

// TestAWholeSeriesIsNotJudgedByItsOtherFiles: a series compared as a whole keeps the
// verdict of its seasons.
func TestAWholeSeriesIsNotJudgedByItsOtherFiles(t *testing.T) {
	item := seriesOf(1, best(1), other("x", 303, 2))
	if d := Decide(item, &Entry{Record: &mapping.Record{SeasonKind: mapping.SeasonAbsent}}, bestOfFour()); d.Standing != StandingBest || d.Kind != ScopeWholeSeries || d.PartlyBest {
		t.Errorf("standing %v, %v, partly best %v, want the series at best", d.Standing, d.Kind, d.PartlyBest)
	}
}

// TestADecisionOwnsItsGroups: the snapshot is shared, so a decision's groups may not
// be the item's own.
func TestADecisionOwnsItsGroups(t *testing.T) {
	item := seriesOf(1, best(1))
	d := Decide(item, &Entry{Record: &seasonOne}, bestOfFour())
	d.Groups[0] = "changed"
	if got := item.SeasonGroups[1][0]; got != "g" {
		t.Errorf("the item's group is %q after a change to the decision's, want g", got)
	}
}

// TestAMissingPartIsStillNamed: a placed episode with no file stays named beside
// those that could be better.
func TestAMissingPartIsStillNamed(t *testing.T) {
	item, listing := seriesOf(0, best(1), other("x", 303, 2)), bestOfFour()
	item.Specials[3], listing.Downloads[0][0].Season = library.ListedEpisode{}, 0
	d := Decide(item, &Entry{Record: &specialsRec, Specials: []int{1, 2, 3}}, listing)
	if !d.PartlyBest || !slices.Equal(Numbers(&d), []int{2}) || !slices.Equal(d.MissingPairs, []Pair{{Season: 0, Episode: 3}}) {
		t.Errorf("partly best %v, episodes %v, missing %v, want episode 2 and 3 missing", d.PartlyBest, Numbers(&d), d.MissingPairs)
	}
}
