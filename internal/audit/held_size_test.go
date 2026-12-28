package audit

import (
	"testing"

	"github.com/cplieger/seadex-scout/internal/library"
	"github.com/cplieger/seadex-scout/internal/mapping"
	"github.com/cplieger/seadex-scout/internal/match"
	"github.com/cplieger/seadex-scout/internal/seadex"
	"github.com/cplieger/seadex-scout/internal/tagfilter"
)

// TestTheReportTellsTheHeldReleaseByItsSizes: files with the exact size of the
// group's alternative are that, though its best release is by the same group. A
// best the report's tags exclude is no evidence, so its missing sizes stop
// nothing and its known ones make no alternative.
func TestTheReportTellsTheHeldReleaseByItsSizes(t *testing.T) {
	torrent := func(id string, best bool, tag string, sizes ...int64) seadex.Torrent {
		tor := seadex.Torrent{Tracker: "Nyaa", URL: "https://nyaa.si/view/" + id, ReleaseGroup: "G", IsBest: best}
		if tag != "" {
			tor.Tags = []string{tag}
		}
		for _, size := range sizes {
			tor.Files = append(tor.Files, seadex.File{Name: "Film (1080p) [G].mkv", Length: size})
		}
		return tor
	}
	a := New(Config{TagFilter: tagfilter.New(map[string][]tagfilter.Surface{"broken": {tagfilter.SurfaceReport}})})
	for name, tc := range map[string]struct {
		want     Verdict
		excluded seadex.Torrent
		held     int64
		bySize   bool
	}{
		"the alternative": {held: 500, excluded: torrent("3", true, "Broken"), want: verdictAlt, bySize: true},
		"the best":        {held: 1000, excluded: torrent("3", true, "Broken"), want: VerdictBest, bySize: true},
		"the excluded":    {held: 700, excluded: torrent("3", true, "Broken", 700), want: VerdictBest},
	} {
		t.Run(name, func(t *testing.T) {
			row := a.assess(&match.Match{
				Entry:  seadex.Entry{AniListID: 7, Torrents: []seadex.Torrent{torrent("1", true, "", 1000), torrent("2", false, "", 500), tc.excluded}},
				Item:   &library.Item{Arr: library.ArrRadarr, Title: "Film", HasFile: true, Groups: []string{"g"}, FileBytes: map[int]int64{4: tc.held}},
				Arr:    library.ArrRadarr,
				Record: mapping.Record{AniListID: 7},
			})
			if row.Verdict != tc.want || row.BySize != tc.bySize {
				t.Errorf("verdict %q, by size %v, want %q, %v", row.Verdict, row.BySize, tc.want, tc.bySize)
			}
		})
	}
}
