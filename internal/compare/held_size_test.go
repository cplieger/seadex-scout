package compare

import (
	"testing"

	"github.com/cplieger/seadex-scout/internal/library"
	"github.com/cplieger/seadex-scout/internal/mapping"
	"github.com/cplieger/seadex-scout/internal/match"
	"github.com/cplieger/seadex-scout/internal/release"
	"github.com/cplieger/seadex-scout/internal/seadex"
	"github.com/cplieger/seadex-scout/internal/tagfilter"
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

// TestABestTheFiltersLeaveOutIsNoAlternative: a held best release that the tag
// policy drops is told by its group, as its sizes are no alt's.
func TestABestTheFiltersLeaveOutIsNoAlternative(t *testing.T) {
	film := func(id string, best bool, tag string, size int64) seadex.Torrent {
		return seadex.Torrent{
			Tracker: "Nyaa", URL: "https://nyaa.si/view/" + id, ReleaseGroup: "G", IsBest: best, Tags: []string{tag},
			Files: []seadex.File{{Name: "Film (1080p) [G].mkv", Length: size}},
		}
	}
	m := match.Match{
		Entry:  seadex.Entry{AniListID: 7, Torrents: []seadex.Torrent{film("1", true, "", 1000), film("2", true, "Broken", 900), film("3", false, "", 500)}},
		Item:   &library.Item{Arr: library.ArrRadarr, Title: "Film", HasFile: true, Groups: []string{"g"}, FileBytes: map[int]int64{1: 900}},
		Arr:    library.ArrRadarr,
		Record: mapping.Record{AniListID: 7},
	}
	c := New(Config{TagFilter: tagfilter.New(map[string][]tagfilter.Surface{"broken": {tagfilter.SurfaceFindings}})})
	if got := c.Compare([]match.Match{m}); len(got) != 0 {
		t.Errorf("findings = %+v, want none", got)
	}
}

// TestAnOlderFileBesideAWholeBestReleaseIsReported: SeaDex can list the best in
// one torrent an episode, so all of one of them says nothing about the others,
// also when that one is on AnimeBytes and the switch is off.
func TestAnOlderFileBesideAWholeBestReleaseIsReported(t *testing.T) {
	for tracker, url := range map[string]string{"Nyaa": "https://nyaa.si/view/1", "AB": "https://animebytes.tv/torrents.php?id=1&torrentid=1"} {
		t.Run(tracker, func(t *testing.T) {
			single := func(tracker, url string, best bool, name string, size int64) seadex.Torrent {
				return seadex.Torrent{Tracker: tracker, URL: url, ReleaseGroup: "G", IsBest: best, Files: []seadex.File{{Name: name, Length: size}}}
			}
			m := match.Match{
				Entry: seadex.Entry{AniListID: 7, Torrents: []seadex.Torrent{
					single(tracker, url, true, "Show - S01E01 (1080p) [G].mkv", 1000),
					single("Nyaa", "https://nyaa.si/view/2", true, "Show - S01E02v2 (1080p) [G].mkv", 1100),
					single("Nyaa", "https://nyaa.si/view/3", false, "Show - S01E02 (1080p) [G].mkv", 1050),
				}},
				Item: &library.Item{
					Arr: library.ArrSonarr, Title: "Show", HasFile: true, Groups: []string{"g"}, SeasonGroups: map[int][]string{1: {"g"}},
					SeasonRevisions: map[int]map[string]release.Revision{1: {"g": revOriginal}},
					SeasonEpisodes:  map[int]map[int]library.Episode{1: {1: {File: 1}, 2: {File: 2}}}, FileBytes: map[int]int64{1: 1000, 2: 1050},
				},
				Arr:    library.ArrSonarr,
				Record: mapping.Record{AniListID: 7, SeasonTvdb: 1, SeasonKind: mapping.SeasonPresent},
			}
			got := New(Config{}).Compare([]match.Match{m})
			if len(got) != 1 || got[0].Status != StatusNewerRevision || got[0].MatchedBy != "group" || len(got[0].Links) != 1 || got[0].Links[0].URL != "https://nyaa.si/view/2" {
				t.Errorf("findings = %+v, want one newer revision told by the group, with the one link that can be had", got)
			}
		})
	}
}
