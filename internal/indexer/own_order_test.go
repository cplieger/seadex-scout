package indexer

import (
	"testing"

	"github.com/cplieger/seadex-scout/internal/seadex"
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
		files      []string
		own, aired []EpisodeNumber
		want       string
	}{
		"the same numbers in both":  {[]string{"Show - S01E01.mkv", "Show - S01E02.mkv"}, run(1, 1, 2), run(1, 1, 2), "Show S01E01-E02 [G]"},
		"its own numbers":           {[]string{"Show - S03E01.mkv", "Show - S03E02.mkv"}, run(3, 1, 2), run(1, 13, 14), "Show S03E01-E02 [G]"},
		"one episode":               {[]string{"Show - S03E02.mkv"}, run(3, 1, 2), run(1, 13, 14), "Show S03E02 [G]"},
		"aired numbers":             {[]string{"Show - S01E13.mkv", "Show - S01E14.mkv"}, run(3, 1, 2), run(1, 13, 14), "Show [G]"},
		"numbers that fit both":     {[]string{"Show - S01E03.mkv"}, run(1, 1, 4), run(1, 3, 6), "Show [G]"},
		"absolute numbers":          {[]string{"Show - 01.mkv", "Show - 02.mkv"}, run(1, 1, 2), run(1, 1, 2), "Show [G]"},
		"more than the entry":       {[]string{"Show - S01E01.mkv", "Show - S01E02.mkv", "Show - S01E03.mkv"}, run(1, 1, 2), run(1, 1, 2), "Show [G]"},
		"two seasons":               {[]string{"Show - S01E01.mkv", "Show - S02E01.mkv"}, append(run(1, 1, 1), run(2, 1, 1)...), nil, "Show [G]"},
		"a special":                 {[]string{"Show - S00E01.mkv"}, run(0, 1, 1), run(0, 1, 1), "Show [G]"},
		"the order is not known":    {[]string{"Show - S01E01.mkv", "Show - S01E02.mkv"}, nil, nil, "Show [G]"},
		"a missing episode between": {[]string{"Show - S01E01.mkv", "Show - S01E03.mkv"}, run(1, 1, 3), run(1, 1, 3), "Show [G]"},
	} {
		t.Run(name, func(t *testing.T) {
			tor := seadex.Torrent{ReleaseGroup: "G"}
			for _, f := range tc.files {
				tor.Files = append(tor.Files, seadex.File{Length: 100, Name: f})
			}
			meta := EntryInfo{Title: "Show", TvdbID: 5, Kind: KindSeries, NonAiredOrder: true, Own: tc.own, Aired: tc.aired}
			if got, o := testCheck(t).rssTitle(&tor, &meta, true); o != titleOK || got != tc.want {
				t.Errorf("title = %q (%v), want %q", got, o, tc.want)
			}
		})
	}
}
