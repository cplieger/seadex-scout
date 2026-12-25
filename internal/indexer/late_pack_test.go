package indexer

import (
	"fmt"
	"testing"

	"github.com/cplieger/seadex-scout/internal/seadex"
)

// TestAPackStartingLateIsLabeledWithItsEpisodes: a second cour is offered as
// its episodes when files and map agree, and as its season when they do not.
func TestAPackStartingLateIsLabeledWithItsEpisodes(t *testing.T) {
	numbered := func(format string, first, last int) []string {
		var names []string
		for ep := first; ep <= last; ep++ {
			names = append(names, fmt.Sprintf(format, ep))
		}
		return names
	}
	const spy, lulu = "SPY.x.FAMILY.S01E%02d.1080p.BluRay.REMUX.AVC.FLAC.2.0-NAN0.mkv", "[Lulu] Aldnoah Zero - %02d [BD 1080p Hi10 FLAC].mkv"
	for name, tc := range map[string]struct {
		files               []string
		season, first, last int
		want                string
	}{
		"a second cour":                       {numbered(spy, 13, 25), 1, 13, 25, "S01E13-E25"},
		"beside a special":                    {append(numbered(spy, 13, 25), "SPY.x.FAMILY.S00E01.1080p.BluRay-NAN0.mkv"), 1, 13, 25, "S01E13-E25"},
		"absolute numbers of season 1":        {numbered(lulu, 13, 24), 1, 13, 24, "S01E13-E24"},
		"one volume":                          {numbered(lulu, 4, 5), 1, 1, 12, "S01E04-E05"},
		"absolute numbers from the run's own": {numbered(lulu, 25, 36), 2, 25, 36, "S02E25-E36"},
		"the whole season":                    {numbered(spy, 1, 25), 1, 13, 25, "S01"},
		"a first cour":                        {numbered(spy, 1, 12), 1, 1, 12, "S01"},
		"numbers local to the cour":           {numbered(lulu, 1, 12), 1, 13, 24, "S01"},
		"absolute numbers of a later season":  {numbered(lulu, 13, 24), 2, 1, 24, "S02"},
		"outside the map's run":               {numbered(lulu, 64, 88), 4, 1, 25, "S04"},
		"the map silent":                      {numbered(spy, 13, 25), 1, 0, 0, "S01"},
		"an episode missing":                  {append(numbered(spy, 13, 15), numbered(spy, 17, 25)...), 1, 13, 25, "S01"},
		"beside a specials folder":            {append(numbered(spy, 13, 14), "Specials S00E15-E16/Show - 15.mkv", "Specials S00E15-E16/Show - 16.mkv"), 1, 13, 16, "S01E13-E14"},
		"numbers that fit both ways":          {numbered(lulu, 13, 14), 1, 13, 26, "S01"},
		"two numberings":                      {append(numbered("Show.S02E%02d.1080p.BluRay-G.mkv", 13, 24), numbered(lulu, 25, 26)...), 2, 13, 26, "S02"},
		"two episodes in one name":            {[]string{"Show.S01E13.S01E14.1080p.BluRay-G.mkv", "Show.S01E15.1080p.BluRay-G.mkv", "Show.S01E16.1080p.BluRay-G.mkv"}, 1, 13, 16, "S01"},
		"another season's files":              {numbered(spy, 13, 25), 2, 13, 25, "S02"},
	} {
		t.Run(name, func(t *testing.T) {
			tor := seadex.Torrent{ReleaseGroup: "Grp"}
			for _, n := range tc.files {
				tor.Files = append(tor.Files, seadex.File{Length: 100, Name: n})
			}
			meta := EntryInfo{Title: "Show", TvdbID: 5, Kind: KindSeries, Season: tc.season, SeasonKnown: true, SeasonFirst: tc.first, SeasonLast: tc.last}
			w, ok := wantedPlacement(&tor, &meta)
			if got := renderToken(w); !ok || got != tc.want {
				t.Errorf("label = %q (%v), want %q", got, ok, tc.want)
			}
			for show, m := range map[string]EntryInfo{"headed": meta, "derived": func() EntryInfo { m := meta; m.Title = ""; return m }()} {
				if show == "derived" && name == "two episodes in one name" {
					continue // one token is left standing, and the check refuses it
				}
				c := newTitleCheck(t.Context(), passReadBudget)
				title, o := c.rssTitle(&tor, &m, true)
				if o != titleOK {
					t.Errorf("%s title %q was not approved (%v)", show, synthesizeTitle(&tor, &m), o)
				}
				if r := c.read(title); !r.readsPlainly(w) {
					t.Errorf("%s title %q does not read as %s on both lines", show, title, tc.want)
				}
			}
		})
	}
}
