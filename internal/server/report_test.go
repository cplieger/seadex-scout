package server

import (
	"net/http"
	"net/url"
	"reflect"
	"strconv"
	"strings"
	"testing"

	"github.com/cplieger/seadex-scout/internal/mapping"
	"github.com/cplieger/seadex-scout/internal/store"
	"github.com/cplieger/seadex-scout/internal/view"
	"github.com/cplieger/seadex-scout/internal/wire"
)

// TestEntryReportURL: the link opens animap's own form with the entry's address and what
// the map says of it, and with nothing else, so no title and no file name leaves the app.
func TestEntryReportURL(t *testing.T) {
	const tag = "2026-11-07"
	season := func(n, first, last int) (ps []mapping.Placement) {
		for e := first; e <= last; e++ {
			ps = append(ps, mapping.Placement{Season: n, Episode: e})
		}
		return ps
	}
	rec := mapping.Record{AniListID: frieren, TvdbID: 424536, AniDBID: 17617, SeasonKind: mapping.SeasonPresent, SeasonTvdb: 1}
	for name, tc := range map[string]struct {
		cache mapping.Cache
		wrong string
	}{
		"before a map is stored": {},
		"the map does not have the entry": {
			mapping.Cache{Tag: tag, Records: []mapping.Record{{AniListID: 1, TvdbID: 2}}}, "animap says: nothing about this entry.\n\n",
		},
		"a season": {
			mapping.Cache{Tag: tag, Records: []mapping.Record{rec}}, "animap says: TheTVDB 424536, season 1.\n\n",
		},
		"its episodes": {
			mapping.Cache{Tag: tag, Records: []mapping.Record{rec}, Mappings: map[int]mapping.Mapping{
				17617: {PlacementsTvdb: 424536, Placements: append(season(0, 4, 4), season(1, 1, 13)...)},
			}},
			"animap says: TheTVDB 424536, season 0, episode 4; season 1, episodes 1 to 13.\n\n",
		},
		"a series without its episodes, and films": {
			mapping.Cache{Tag: tag, Records: []mapping.Record{{AniListID: frieren, TvdbID: 5, SeasonKind: mapping.SeasonAbsent, TmdbMovies: []int{7, 8}}}},
			"animap says: TheTVDB 5, but not where each episode is. TMDB film 7, 8.\n\n",
		},
		"no place": {
			mapping.Cache{Tag: tag, Records: []mapping.Record{{AniListID: frieren, AniDBID: 3}}}, "animap says: no place at TheTVDB or TMDB.\n\n",
		},
	} {
		t.Run(name, func(t *testing.T) {
			f := newReadsFixture(t)
			f.write(t, func(tx *store.Tx) error {
				if err := f.rd.Inputs.ReplaceMappingCache(tx, &tc.cache); err != nil {
					return err
				}
				c := &view.Copy{Shape: view.ShapeJudged, Title: "Frieren", Item: 9, Judged: view.Judged{Verdict: "have_best", Action: "none_at_best", MatchedBy: "title"}}
				_, err := f.rd.View.Put(tx, view.Key{Arr: "radarr", AniListID: frieren}, c, view.PutOptions{Now: readsT0})
				return err
			})
			var e wire.Entry
			if w := f.get(t, "/api/entries/"+strconv.Itoa(frieren), &e); w.Code != http.StatusOK {
				t.Fatalf("the entry = %d %s", w.Code, w.Body)
			}
			u, err := url.Parse(e.ReportURL)
			if err != nil || u.Scheme != "https" || u.Host != "github.com" || u.Path != "/cplieger/animap/issues/new" {
				t.Fatalf("report_url = %q, %v; want animap's new-issue form", e.ReportURL, err)
			}
			want := url.Values{"template": {"mapping.yml"}, "anime": {"https://anilist.co/anime/154587"}}
			if tc.wrong != "" {
				want.Set("wrong", tc.wrong)
			}
			if got := u.Query(); !reflect.DeepEqual(got, want) {
				t.Errorf("report_url fills in %v, want %v", got, want)
			}
		})
	}
}

// TestALongReportStaysALink: an entry with many broken runs names the first ones, so
// the link stays below the 8,000 characters GitHub takes.
func TestALongReportStaysALink(t *testing.T) {
	var ps []mapping.Placement
	for i := range 500 {
		ps = append(ps, mapping.Placement{Season: 1 + i/100, Episode: 1 + 2*(i%100)})
	}
	says := recordSays(&mapping.Record{TvdbID: 81797}, &mapping.Mapping{PlacementsTvdb: 81797, Placements: ps})
	if u := reportURL(21, says); len(u) > 8000 || !strings.HasSuffix(says, "; and more.") {
		t.Errorf("a link of %d characters that ends in %q", len(u), says[max(0, len(says)-40):])
	}
}
