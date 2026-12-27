package compare

import (
	"testing"

	"github.com/cplieger/seadex-scout/internal/library"
	"github.com/cplieger/seadex-scout/internal/mapping"
	"github.com/cplieger/seadex-scout/internal/match"
	"github.com/cplieger/seadex-scout/internal/release"
	"github.com/cplieger/seadex-scout/internal/seadex"
)

// TestTheSameGroupsOtherReleaseIsAnUpgrade: files with the exact sizes of the
// group's alt are no best release, though the best one is by the same group, and
// files with the best one's sizes are, though SeaDex also lists a v2 of it.
func TestTheSameGroupsOtherReleaseIsAnUpgrade(t *testing.T) {
	pack := func(id string, best bool, version string, sizes ...int64) seadex.Torrent {
		tor := seadex.Torrent{Tracker: "Nyaa", URL: "https://nyaa.si/view/" + id, ReleaseGroup: "G", IsBest: best}
		for i, size := range sizes {
			tor.Files = append(tor.Files, seadex.File{Name: "Show - S01E0" + string(rune('1'+i)) + version + " (1080p) [G].mkv", Length: size})
		}
		return tor
	}
	entry := seadex.Entry{AniListID: 7, Torrents: []seadex.Torrent{
		pack("1", true, "", 1000, 1001), pack("2", true, "v2", 1100, 1101), pack("3", false, "", 500, 501),
	}}
	for name, tc := range map[string]struct {
		sizes     []int64
		status    Status
		matchedBy string
	}{
		"the alt":              {sizes: []int64{500, 501}, status: StatusBetter, matchedBy: "size"},
		"the best":             {sizes: []int64{1000, 1001}},
		"a file changed since": {sizes: []int64{500, 777}, status: StatusNewerRevision, matchedBy: "group"},
	} {
		t.Run(name, func(t *testing.T) {
			item := &library.Item{
				Arr: library.ArrSonarr, Title: "Show", HasFile: true, Groups: []string{"g"}, SeasonGroups: map[int][]string{1: {"g"}},
				SeasonRevisions: map[int]map[string]release.Revision{1: {"g": revOriginal}},
				SeasonEpisodes:  map[int]map[int]library.Episode{1: {1: {File: 1}, 2: {File: 2}}},
				FileBytes:       map[int]int64{1: tc.sizes[0], 2: tc.sizes[1]},
			}
			m := match.Match{Entry: entry, Item: item, Arr: library.ArrSonarr, Record: mapping.Record{AniListID: 7, SeasonTvdb: 1, SeasonKind: mapping.SeasonPresent}}
			findings := New(Config{}).Compare([]match.Match{m})
			if tc.status == "" {
				if len(findings) != 0 {
					t.Errorf("findings = %+v, want none", findings)
				}
				return
			}
			if len(findings) != 1 || findings[0].Status != tc.status || findings[0].MatchedBy != tc.matchedBy {
				t.Fatalf("findings = %+v, want one %q matched by %q", findings, tc.status, tc.matchedBy)
			}
			if tc.status == StatusBetter && findings[0].Tier != TierAlt {
				t.Errorf("tier = %q, want %q", findings[0].Tier, TierAlt)
			}
		})
	}
}
