package payload

import (
	"fmt"
	"strings"
	"testing"
)

// TestAPackNamesItsEpisodes: how a file spells its episode, and when a number
// that can be the title's own is one: only in a folder whose files count up in it.
func TestAPackNamesItsEpisodes(t *testing.T) {
	for name, tc := range map[string]struct {
		files []string
		want  string
	}{
		"Ep and a version":              {[]string{"[E]_El_Hazard_Ep07v2_(1F).mkv", "[E]_El_Hazard_Ep08_(2F).mkv"}, "7 8"},
		"a bare number that counts up":  {[]string{"Paranoia Agent 08 - A [G].mkv", "Paranoia Agent 09v2 - B [G].mkv"}, "8 9"},
		"behind an underscore":          {[]string{"[EG]Victory_BD_26_(1080p).mkv", "[EG]Victory_BD_27_(1080p).mkv"}, "26 27"},
		"bare numbers twice":            {[]string{"To LOVE-Ru 21 [A].mkv", "To LOVE-Ru 22 [A].mkv", "To LOVE-Ru Trouble 22 [A].mkv"}, "? ? ?"},
		"a bare number beside episodes": {[]string{"Show - 01 [A].mkv", "Show - 02 [A].mkv", "Show - Loop 03 [A].mkv", "Show - Loop 04 [A].mkv"}, "1 2 ? ?"},
		"one count for each folder":     {[]string{"One/Show 01.mkv", "One/Show 02.mkv", "Two/Show 01.mkv", "Two/Show 02.mkv"}, "1 2 1 2"},
		"one bare number in a folder":   {[]string{"One/Show 01.mkv", "Two/Show 02.mkv"}, "? ?"},
		"a film's own number":           {[]string{"[G] Patlabor 2 (BD).mkv"}, "?"},
		"a film's own three digits":     {[]string{"[G] Mob Psycho 100 (BD).mkv"}, "?"},
		"a title behind the number":     {[]string{"Show - 05 The Title [G].mkv"}, "5"},
		"the show's number before it":   {[]string{"Show - 001 - S01E01 [G].mkv"}, "S1:1"},
		"the number behind it":          {[]string{"Show S02E05 - 05 [G].mkv"}, "S2:5"},
		"the season's in brackets":      {[]string{"Show - 04 (S01E04) [G].mkv"}, "S1:4"},
		"a season on its own":           {[]string{"Show S2 - 05 [G].mkv"}, "S2:5"},
		"a season in words":             {[]string{"Show 2nd Season - 05v2 [G].mkv"}, "S2:5"},
		"a number of season or show":    {[]string{"Show 2nd Season 37v2 [G].mkv", "Show 2nd Season 38 [G].mkv"}, "37 38"},
		"a cross":                       {[]string{"Show - 1x05 - Title [G].mkv"}, "S1:5"},
		"small letters":                 {[]string{"Show.s02e05.1080p-G.mkv"}, "S2:5"},
		"apart":                         {[]string{"Show - S02.E05 - Title.mkv"}, "S2:5"},
		"without its E":                 {[]string{"Show.S0105.1080p-G.mkv"}, "S1:5"},
		"two in one file":               {[]string{"Show - 10+11 [G].mkv"}, "10-11"},
		"a decimal":                     {[]string{"Show - 12.5 [G].mkv", "Show - S01E12.5 [G].mkv"}, "? ?"},
		"episode 0":                     {[]string{"Show - S01E00 [G].mkv"}, "S1:none"},
		"a backwards range":             {[]string{"Show - S01E09-E03 [G].mkv", "Show - S01E09-03 [G].mkv"}, "S1:none S1:none"},
		"two that are no range":         {[]string{"Show - S01E01E03 [G].mkv"}, "S1:none"},
		"an extra's own number":         {[]string{"Show - OVA2 [G].mkv", "Show - SP01 [G].mkv"}, "? ?"},
	} {
		t.Run(name, func(t *testing.T) {
			var got []string
			for _, f := range EpisodesOf(filesNamed(tc.files...)).Files() {
				s := "none"
				if f.SpanOK {
					if s = fmt.Sprint(f.Span.First); f.Span.Last != f.Span.First {
						s += fmt.Sprintf("-%d", f.Span.Last)
					}
				}
				switch {
				case !f.Owned:
					s = "?"
				case f.Seasoned:
					s = fmt.Sprintf("S%d:%s", f.Season, s)
				}
				got = append(got, s)
			}
			if s := strings.Join(got, " "); s != tc.want {
				t.Errorf("%q read %q, want %q", tc.files, s, tc.want)
			}
		})
	}
}
