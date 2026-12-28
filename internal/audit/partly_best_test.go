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
// have_best while no best release that can be had surely has both. It lists no best
// release without them.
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
	unlinked, hidden := all, all
	unlinked.URL = ""
	hidden.Tracker, hidden.URL = "AB", "/torrents.php?id=1&torrentid=2"
	for name, tc := range map[string]struct {
		best     []seadex.Torrent
		want     Verdict
		cell     string
		episodes []int
		groups   []string
		linked   []string
	}{
		"the best release has them": {
			best: []seadex.Torrent{all},
			want: verdictAlt, cell: "S01E02-E03 (by file size)", episodes: []int{2, 3}, groups: []string{"x"}, linked: []string{"G"},
		},
		"another best release has only the first": {
			best: []seadex.Torrent{torrent("H", true, 2000, "Show - S01E01 [H].mkv"), all},
			want: verdictAlt, cell: "S01E02-E03 (by file size)", episodes: []int{2, 3}, groups: []string{"x"}, linked: []string{"G"},
		},
		"the one that has them has no link": {
			best: []seadex.Torrent{torrent("H", true, 2000, "Show - S01E01 [H].mkv"), unlinked},
			want: VerdictBest, cell: "S1", groups: []string{"g", "x"}, linked: []string{"H", "G"},
		},
		"the one that has them is on AnimeBytes, which is off": {
			best: []seadex.Torrent{torrent("H", true, 2000, "Show - S01E01 [H].mkv"), hidden},
			want: VerdictBest, cell: "S1", groups: []string{"g", "x"}, linked: []string{"H"},
		},
		"it lacks the last one": {
			best: []seadex.Torrent{torrent("G", true, 1000, "Show - S01E01 [G].mkv", "Show - S01E02 [G].mkv")},
			want: VerdictBest, cell: "S1", groups: []string{"g", "x"}, linked: []string{"G"},
		},
	} {
		t.Run(name, func(t *testing.T) {
			row := New(Config{}).assess(&match.Match{
				Entry: seadex.Entry{AniListID: 7, Torrents: append(tc.best, alt)},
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
			if got := displayBestGroups(row.Releases); !slices.Equal(got, tc.linked) {
				t.Errorf("best releases of %v, want %v", got, tc.linked)
			}
		})
	}
}
