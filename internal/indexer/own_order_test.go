package indexer

import (
	"testing"
	"time"

	"github.com/cplieger/seadex-scout/internal/seadex"
	"github.com/cplieger/seadex-scout/internal/tagfilter"
)

// TestASeriesInItsOwnOrderIsLabeledByItsFiles: a release of a series Sonarr
// numbers in another order gets a number only when its file names use that
// order, and then exactly theirs.
func TestASeriesInItsOwnOrderIsLabeledByItsFiles(t *testing.T) {
	run := func(season, first, last int) (out []EpisodeNumber) {
		for ep := first; ep <= last; ep++ {
			out = append(out, EpisodeNumber{Season: season, Episode: ep})
		}
		return out
	}
	for name, tc := range map[string]struct {
		files []string
		own   []EpisodeNumber
		want  string
	}{
		"a season":                  {[]string{"Show - S03E01.mkv", "Show - S03E02.mkv"}, run(3, 1, 2), "Show S03E01-E02 [G]"},
		"one episode":               {[]string{"Show - S03E02.mkv"}, run(3, 1, 2), "Show S03E02 [G]"},
		"aired numbers":             {[]string{"Show - S01E13.mkv", "Show - S01E14.mkv"}, run(3, 1, 2), "Show [G]"},
		"a number that is unsure":   {[]string{"Show - S01E01.mkv", "Show - S01E02.mkv"}, run(1, 2, 2), "Show [G]"},
		"absolute numbers":          {[]string{"Show - 01.mkv", "Show - 02.mkv"}, run(1, 1, 2), "Show [G]"},
		"more than the entry":       {[]string{"Show - S01E01.mkv", "Show - S01E02.mkv", "Show - S01E03.mkv"}, run(1, 1, 2), "Show [G]"},
		"two seasons":               {[]string{"Show - S01E01.mkv", "Show - S02E01.mkv"}, append(run(1, 1, 1), run(2, 1, 1)...), "Show [G]"},
		"a special":                 {[]string{"Show - S00E01.mkv"}, run(0, 1, 1), "Show [G]"},
		"the order is not known":    {[]string{"Show - S01E01.mkv", "Show - S01E02.mkv"}, nil, "Show [G]"},
		"a missing episode between": {[]string{"Show - S01E01.mkv", "Show - S01E03.mkv"}, run(1, 1, 3), "Show [G]"},
		"a number on the folder":    {[]string{"Show S03E01/Show.3x04.mkv"}, run(3, 1, 4), "Show [G]"},
	} {
		t.Run(name, func(t *testing.T) {
			tor := seadex.Torrent{ReleaseGroup: "G"}
			for _, f := range tc.files {
				tor.Files = append(tor.Files, seadex.File{Length: 100, Name: f})
			}
			meta := EntryInfo{Title: "Show", TvdbID: 5, Kind: KindSeries, NonAiredOrder: true, Own: tc.own}
			if got, o := testCheck(t).rssTitle(&tor, &meta, true); o != titleOK || got != tc.want {
				t.Errorf("title = %q (%v), want %q", got, o, tc.want)
			}
		})
	}
}

// TestAStoredNumberLeavesWithItsOrder: an item numbered in the series' own
// order whose release left SeaDex leaves the feed once the series is back in
// the aired order, since nothing can write its title again.
func TestAStoredNumberLeavesWithItsOrder(t *testing.T) {
	now := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	for own, want := range map[bool]bool{true: false, false: true} {
		p := journalPass{
			w: newTestWriter("", "", false), ev: newEvidence(nil, tagfilter.Filter{}), check: testCheck(t), js: &journalStats{}, now: now,
			infoFor: func(int) EntryInfo { return EntryInfo{Kind: KindSeries} }, nonAired: func(int) bool { return false },
		}
		it := journalItem{Key: "nyaa:11", FirstSeen: now, TitlePolicy: titlePolicyVersion, NonFilm: true, OwnOrder: own}
		it.Title, it.GUID = "Show S03E01 [G]", "https://nyaa.si/view/11"
		if _, kept := p.carryItem(&it, upstreamNyaa); kept != want {
			t.Errorf("own order %v: kept %v, want %v", own, kept, want)
		}
	}
}
