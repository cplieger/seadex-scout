package animapreport_test

import (
	"net/url"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/cplieger/seadex-scout/internal/animapreport"
	"github.com/cplieger/seadex-scout/internal/mapping"
	"github.com/cplieger/seadex-scout/internal/wire"
	"pgregory.net/rapid"
)

// TestNoUpstreamTextReachesALink draws arbitrary text, the shape of entry
// titles, group names and SeaDex notes, into every string the builder takes,
// and finds none of it in any link unless it is a code or tag the form admits.
func TestNoUpstreamTextReachesALink(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		text := rapid.StringMatching(`[\PC\s]{3,40}`)
		draws := map[string]string{
			"verdict": text.Draw(t, "verdict"), "withheld": text.Draw(t, "withheld"), "cause": text.Draw(t, "cause"),
			"matched": text.Draw(t, "matched"), "arr": text.Draw(t, "arr"), "release": text.Draw(t, "release"),
			"version": text.Draw(t, "version"),
		}
		c := animapreport.Copy{
			AniListID:  rapid.IntRange(1, 1<<31-1).Draw(t, "al"),
			Verdict:    wire.Verdict(draws["verdict"]),
			Withheld:   wire.FeedWithheld(draws["withheld"]),
			PlaceCause: wire.PlaceCause(draws["cause"]),
			MatchedBy:  wire.MatchedBy(draws["matched"]),
			Arr:        wire.Arr(draws["arr"]),
			Release:    draws["release"],
			Record: &mapping.Record{
				AniListID: 1, AniDBID: rapid.IntRange(-5, 1<<20).Draw(t, "anidb"),
				TvdbID: rapid.IntRange(-5, 1<<20).Draw(t, "tvdb"), SeasonTvdb: rapid.IntRange(0, 30).Draw(t, "season"),
				SeasonKind: rapid.SampledFrom([]mapping.SeasonKind{"", mapping.SeasonPresent, mapping.SeasonAbsent}).Draw(t, "kind"),
			},
		}
		r := animapreport.New(version).For(&c)
		for _, l := range r.Links {
			for _, why := range checkLink(l.URL, c.AniListID, l.Kind) {
				t.Fatalf("%s link: %s", l.Kind, why)
			}
			q, _ := url.Parse(l.URL)
			values := q.Query()
			for name, d := range draws {
				admitted := slices.Contains(verdictCodes, d) || slices.Contains(withheldCodes, d) ||
					d == "sonarr" || d == "radarr" || tagForm.MatchString(d)
				for key, vs := range values {
					if key != "title" && strings.Contains(vs[0], d) && !admitted {
						t.Fatalf("%s link: drawn %s %q is in %s=%q", l.Kind, name, d, key, vs[0])
					}
				}
				if strings.Contains(values.Get("title"), d) && !strings.Contains("Report: "+animapreport.Label(l.Kind)+" · AniList "+strconv.Itoa(c.AniListID), d) {
					t.Fatalf("%s link: drawn %s %q is in the title", l.Kind, name, d)
				}
			}
		}
	})
}
