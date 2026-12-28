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

// TestASeasonPartlyAtBestIsARowOfItsOtherEpisodes: a season with one file of the best
// release and two of the alternative is a have_alt row naming those two, and
// have_best while no best release surely has both. One that cannot be had counts
// too, and the copy's action says so.
func TestASeasonPartlyAtBestIsARowOfItsOtherEpisodes(t *testing.T) {
	torrent := func(group string, best bool, size int64, names ...string) seadex.Torrent {
		tor := seadex.Torrent{Tracker: "Nyaa", URL: "https://nyaa.si/view/" + group, ReleaseGroup: group, IsBest: best}
		for i, name := range names {
			tor.Files = append(tor.Files, seadex.File{Name: name, Length: size + int64(i)})
		}
		return tor
	}
	x := library.ListedEpisode{Group: "x", HasFile: true}
	alt := torrent("X", false, 500, "Show - S01E01 [X].mkv", "Show - S01E02 [X].mkv", "Show - S01E03 [X].mkv")
	all := torrent("G", true, 1000, "Show - S01E01 [G].mkv", "Show - S01E02 [G].mkv", "Show - S01E03 [G].mkv")
	hidden := all
	hidden.Tracker, hidden.URL = "AB", "/torrents.php?id=1&torrentid=2"
	for name, tc := range map[string]struct {
		best   []seadex.Torrent
		want   Verdict
		pairs  []align.Pair
		groups []string
		bySize bool

		incomplete bool
	}{
		"the best release has them": {
			best: []seadex.Torrent{all},
			want: verdictAlt, bySize: true, pairs: []align.Pair{{Season: 1, Episode: 2}, {Season: 1, Episode: 3}}, groups: []string{"x"},
		},
		"it lacks the last one": {
			best: []seadex.Torrent{torrent("G", true, 1000, "Show - S01E01 [G].mkv", "Show - S01E02 [G].mkv")},
			want: VerdictBest, groups: []string{"g", "x"},
		},
		"the one that has them is on AnimeBytes, which is off": {
			best: []seadex.Torrent{hidden}, incomplete: true,
			want: verdictAlt, bySize: true, pairs: []align.Pair{{Season: 1, Episode: 2}, {Season: 1, Episode: 3}}, groups: []string{"x"},
		},
	} {
		t.Run(name, func(t *testing.T) {
			row := New(Config{}).assess(&match.Match{
				Entry: seadex.Entry{AniListID: 7, Incomplete: tc.incomplete, Torrents: append(tc.best, alt)},
				Item: &library.Item{
					Arr: library.ArrSonarr, Title: "Show", HasFile: true, SeasonGroups: map[int][]string{1: {"g", "x"}},
					SeasonEpisodes: map[int]map[int]library.Episode{1: {1: {File: 1}, 2: {File: 2}, 3: {File: 3}}},
					Listed:         map[int]map[int]library.ListedEpisode{1: {1: {Group: "g", HasFile: true}, 2: x, 3: x}},
					FileBytes:      map[int]int64{1: 1000, 2: 501, 3: 502},
				},
				Arr:    library.ArrSonarr,
				Record: mapping.Record{AniListID: 7, SeasonTvdb: 1, SeasonKind: mapping.SeasonPresent},
			})
			if row.Qualifier != "" {
				t.Errorf("qualifier %q, want none: the copy holds a part of a best", row.Qualifier)
			}
			if row.Verdict != tc.want || row.BySize != tc.bySize || !slices.Equal(row.Pairs, tc.pairs) || !slices.Equal(row.Groups, tc.groups) {
				t.Errorf("verdict %q of episodes %v from %v by size %v, want %q of %v from %v, %v", row.Verdict, row.Pairs, row.Groups, row.BySize, tc.want, tc.pairs, tc.groups, tc.bySize)
			}
		})
	}
}
