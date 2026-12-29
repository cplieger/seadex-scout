package indexer

import (
	"testing"

	"github.com/cplieger/seadex-scout/internal/seadex"
)

// TestALabelTakesThePlaceOfTheEpisode: in a name made from a file's, the new place
// stands where the episode stood, and no other mark is left to say another.
func TestALabelTakesThePlaceOfTheEpisode(t *testing.T) {
	season := func(n int) EntryInfo { return EntryInfo{TvdbID: routedTvdbID, Season: n, SeasonKnown: true} }
	for name, tc := range map[string]struct {
		want  string
		files []string
		info  EntryInfo
	}{
		"Ep and a version":            {files: []string{"[E]_El_Hazard_Ep01v2_(1F).mkv", "[E]_El_Hazard_Ep02v2_(2F).mkv"}, info: season(1), want: "[E]_El_Hazard S01 [v2] (1F)"},
		"a bare number":               {files: []string{"[G] Show 01 - A [BD].mkv", "[G] Show 02 - B [BD].mkv"}, info: season(1), want: "[G] Show S01 - A [BD]"},
		"a season of its own":         {files: []string{"[G] Show S2 - 01 [BD].mkv", "[G] Show S2 - 02 [BD].mkv"}, info: season(2), want: "[G] Show S02 [BD]"},
		"the show's number before it": {files: []string{"Show - 001 - S01E01 [G].mkv", "Show - 002 - S01E02 [G].mkv"}, info: season(1), want: "Show - S01 [G]"},
		"the mark in brackets":        {files: []string{"Show - 01 (S01E01) [G].mkv", "Show - 02 (S01E02) [G].mkv"}, info: season(1), want: "Show (S01) [G]"},
		"the number behind it":        {files: []string{"Show S01E01 - 01.mkv", "Show S01E02 - 02.mkv"}, info: season(1), want: "Show S01"},
		"a cross":                     {files: []string{"Show - 1x01 - A.mkv", "Show - 1x02 - B.mkv"}, info: season(1), want: "Show - S01 - A"},
		"no place":                    {files: []string{"[G] Show 2nd Season 01 [BD].mkv", "[G] Show 2nd Season 02 [BD].mkv"}, info: EntryInfo{}, want: "[G] Show [BD]"},
		"a number of the title's own": {files: []string{"[G] Patlabor 2 (BD).mkv"}, info: season(1), want: "[G] Patlabor 2 (BD)"},
		"bare numbers twice":          {files: []string{"Show 22 [G].mkv", "Show Trouble 22 [G].mkv"}, info: season(1), want: "Show 22 [G]"},
	} {
		t.Run(name, func(t *testing.T) {
			var tor seadex.Torrent
			for _, f := range tc.files {
				tor.Files = append(tor.Files, seadex.File{Name: f, Length: 1 << 30})
			}
			if got := derivedTitle(&tor, &tc.info, true); got != tc.want {
				t.Errorf("title = %q, want %q", got, tc.want)
			}
		})
	}
}
