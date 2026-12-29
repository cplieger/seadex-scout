package align_test

import (
	"testing"

	"github.com/cplieger/seadex-scout/internal/align"
	"github.com/cplieger/seadex-scout/internal/library"
	"github.com/cplieger/seadex-scout/internal/mapping"
)

// TestMonitoredReadsWhatTheCopyCovers: a title switched off covers nothing
// watched, and of one switched on only the copy's own part counts.
func TestMonitoredReadsWhatTheCopyCovers(t *testing.T) {
	const unread = "unread"
	season := func(n int) align.Entry {
		return align.Entry{Record: &mapping.Record{TvdbID: 1, SeasonKind: mapping.SeasonPresent, SeasonTvdb: n}}
	}
	part := season(2)
	part.Episodes = []int{1}
	specials := func(eps ...int) align.Entry { return align.Entry{Record: &mappedZeroOVA, Specials: eps} }
	whole := align.Entry{Record: &mapping.Record{TvdbID: 1, SeasonKind: mapping.SeasonAbsent}}
	siblings := whole
	siblings.SiblingSeasons = []int{1, 3}
	ranged := whole
	ranged.Seasons = []mapping.SeasonRange{{Season: 2}}
	noID := season(1)
	noID.Placements = []mapping.Placement{{Season: 1, Episode: 1}}

	series := func(sw *library.Monitored) library.Item {
		it := specialsItem()
		it.Listed = map[int]map[int]library.ListedEpisode{1: {1: {}}, 2: {1: {}, 2: {}}}
		it.Monitored = sw
		return it
	}
	film := func(sw *library.Monitored) library.Item {
		return library.Item{Arr: library.ArrRadarr, HasFile: true, Groups: []string{"a"}, Monitored: sw}
	}
	reordered := series(&library.Monitored{Title: true, Seasons: []int{1}})
	reordered.Order, reordered.EpisodeTVDB = &library.Order{Type: "dvd"}, map[int]map[int]int{1: {1: 10}}
	withheld := series(&library.Monitored{Title: true, Seasons: []int{1}, Episodes: map[int][]int{}})
	withheld.AniListIDs = []int{99}
	excluded := season(2)
	excluded.AniListID = 7

	firstOnly := &library.Monitored{Title: true, Seasons: []int{1}, Episodes: map[int][]int{1: {1}}}
	oneSpecial := &library.Monitored{Title: true, Seasons: []int{1}, Episodes: map[int][]int{0: {9}, 1: {1}}}
	for _, tc := range []struct {
		name  string
		item  library.Item
		entry align.Entry
		want  string
	}{
		{"a film that is on", film(&library.Monitored{Title: true}), align.Entry{Record: &mapping.Record{}}, "true"},
		{"a film that is off", film(&library.Monitored{}), align.Entry{Record: &mapping.Record{}}, "false"},
		{"a film whose switch was not read", film(nil), align.Entry{Record: &mapping.Record{}}, unread},
		{"a season that is on", series(firstOnly), season(1), "true"},
		{"a season that is off beside one that is on", series(firstOnly), season(2), "false"},
		{"a season that is off with one episode on", series(&library.Monitored{Title: true, Episodes: map[int][]int{2: {2}}}), season(2), "true"},
		{"a season that is on in a series that is off", series(&library.Monitored{Seasons: []int{1}, Episodes: map[int][]int{1: {1}}}), season(1), "false"},
		{"a season whose episode list was not read", series(&library.Monitored{Title: true, Seasons: []int{1}}), season(1), "true"},
		{"a season that is off, its episode list not read", series(&library.Monitored{Title: true, Seasons: []int{1}}), season(2), unread},
		{"a special the map names and nobody holds, beside another that is on", series(&library.Monitored{Title: true, Episodes: map[int][]int{0: {20}}}), specials(30), "false"},
		{"a part of a season whose own episode is off", series(&library.Monitored{Title: true, Seasons: []int{2}, Episodes: map[int][]int{2: {2}}}), part, "false"},
		{"specials of which one is on", series(oneSpecial), specials(9, 10), "true"},
		{"specials of which none is on", series(oneSpecial), specials(10, 11), "false"},
		{"a special on no known episode, with one special on", series(oneSpecial), specials(), "true"},
		{"a special on no known episode, with every special off", series(firstOnly), specials(), "false"},
		{"a whole series with one season on", series(firstOnly), whole, "true"},
		{"a whole series with only its specials on", series(&library.Monitored{Title: true, Seasons: []int{0}, Episodes: map[int][]int{}}), whole, "false"},
		{"a whole series whose only season on has its own entry", series(firstOnly), siblings, "false"},
		{"a series entry whose own seasons are off", series(firstOnly), ranged, "false"},
		{"a series whose switches were not read", series(nil), whole, unread},
		{"an entry its series' order does not place", reordered, noID, "true"},
		{"a withheld season that is off", withheld, excluded, "false"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			d := align.Decide(&tc.item, &tc.entry, &align.Listing{Best: []string{"a"}})
			got := unread
			if m := align.Monitored(&tc.item, &tc.entry, &d); m != nil {
				got = map[bool]string{true: "true", false: "false"}[*m]
			}
			if got != tc.want {
				t.Errorf("monitored = %s, want %s (judged as %v)", got, tc.want, d.Kind)
			}
		})
	}
}
