package audit

import (
	"slices"
	"testing"

	"github.com/cplieger/seadex-scout/internal/library"
	"github.com/cplieger/seadex-scout/internal/mapping"
	"github.com/cplieger/seadex-scout/internal/match"
	"github.com/cplieger/seadex-scout/internal/seadex"
)

// TestASeasonPartlyAtBestIsARowOfItsOtherEpisodes: a season with one file of the best
// release and two of the alternative is a have_alt row naming those two, and
// have_best while the best release does not surely have both.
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
	for name, tc := range map[string]struct {
		best     seadex.Torrent
		want     Verdict
		cell     string
		episodes []int
		groups   []string
	}{
		"the best release has them": {
			best: torrent("G", true, 1000, "Show - S01E01 [G].mkv", "Show - S01E02 [G].mkv", "Show - S01E03 [G].mkv"),
			want: verdictAlt, cell: "S01E02-E03 (by file size)", episodes: []int{2, 3}, groups: []string{"x"},
		},
		"it lacks the last one": {
			best: torrent("G", true, 1000, "Show - S01E01 [G].mkv", "Show - S01E02 [G].mkv"),
			want: VerdictBest, cell: "S1", groups: []string{"g", "x"},
		},
	} {
		t.Run(name, func(t *testing.T) {
			row := New(Config{}).assess(&match.Match{
				Entry: seadex.Entry{AniListID: 7, Torrents: []seadex.Torrent{tc.best, alt}},
				Item: &library.Item{
					Arr: library.ArrSonarr, Title: "Show", HasFile: true, SeasonGroups: map[int][]string{1: {"g", "x"}},
					SeasonEpisodes: map[int]map[int]library.Episode{1: {1: {File: 1}, 2: {File: 2}, 3: {File: 3}}},
					Listed:         map[int]map[int]library.ListedEpisode{1: {1: {Group: "g", HasFile: true}, 2: x, 3: x}},
					FileBytes:      map[int]int64{1: 1000, 2: 501, 3: 502},
				},
				Arr:    library.ArrSonarr,
				Record: mapping.Record{AniListID: 7, SeasonTvdb: 1, SeasonKind: mapping.SeasonPresent},
			})
			if row.Verdict != tc.want || !slices.Equal(row.Episodes, tc.episodes) || !slices.Equal(row.CurrentGroups, tc.groups) {
				t.Errorf("verdict %q of episodes %v from %v, want %q of %v from %v", row.Verdict, row.Episodes, row.CurrentGroups, tc.want, tc.episodes, tc.groups)
			}
			if got := scopeCell(&row); got != tc.cell {
				t.Errorf("scope cell %q, want %q", got, tc.cell)
			}
		})
	}
}
