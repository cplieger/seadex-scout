package mapping

import (
	"encoding/json"
	"errors"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/cplieger/animap/mapread"
)

// version3Body is four series, the cache fourSeries holds, written as format
// version 3: a release a reader before mapread v0.6.0 refuses as another
// version.
func version3Body(t *testing.T) []byte {
	t.Helper()
	doc := entriesDocument(seriesEntries(4)...)
	doc.Version, doc.TVDB = 3, []mapread.SeriesOrders{}
	return encode(t, doc)
}

// TestLoader_refreshCache_retriesARefusalAnotherReaderSaved pins the rollout
// of a reader: a latest release refused by a reader that is not this one, or
// by one the state file does not name, is downloaded once more and loaded
// when this reader accepts it, so an update never keeps skipping a release an
// earlier build refused.
func TestLoader_refreshCache_retriesARefusalAnotherReaderSaved(t *testing.T) {
	const build = "v3.0.0-dev.137"
	current := (&mapread.Refresher[projection]{Limits: fetchLimits, BuildID: build}).Reader()
	older := current
	older.Version = 2
	otherBuild := current
	otherBuild.Build = "v3.0.0-dev.136"
	otherLimits := current
	otherLimits.Limits.MaxDocumentBytes = 1 << 20
	for name, by := range map[string]mapread.Reader{
		"no reader saved":   {},
		"an older format":   older,
		"another build":     otherBuild,
		"other read limits": otherLimits,
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			rel := newRelease(t, testTag, version3Body(t))
			l := rel.loader(WithBuild(build))
			prev := fourSeries()
			prev.RejectedRefreshes = 3
			prev.Refused = &mapread.Refused{Tag: testTag, Reason: "version", Reader: by}
			next, err := l.refreshCache(t.Context(), prev)
			if err != nil {
				t.Fatalf("refresh error = %v, want the version 3 release accepted", err)
			}
			if rel.downloads() != 1 || next.Tag != testTag || len(next.Records) != 4 || next.Refused != nil || next.RejectedRefreshes != 0 {
				t.Errorf("downloads %d, cache tag %q, %d records, refused %+v, streak %d, want one download, %s loaded, no refusal and no streak",
					rel.downloads(), next.Tag, len(next.Records), next.Refused, next.RejectedRefreshes, testTag)
			}
		})
	}
}

// TestLoader_refreshCache_loadsTheVersion3ReleaseAnEarlierBuildRefused pins
// the upgrade end to end: a cache as today's build persists it, with the
// latest release saved under refused_tag, which no longer decodes, so the
// release is downloaded once more. It is animap's own version 3 example
// (testdata/animap-v3.json, mapread v0.6.0-dev.1's testdata/example-v3.json),
// whose TVDB placements name episodes by id: the projection reads their
// seasons from the document's TVDB table.
func TestLoader_refreshCache_loadsTheVersion3ReleaseAnEarlierBuildRefused(t *testing.T) {
	body, err := os.ReadFile("testdata/animap-v3.json")
	if err != nil {
		t.Fatal(err)
	}
	const tag = "v2026.12.21"
	var prev Cache
	persisted := `{"fetched_at":"2026-12-20T00:00:00Z","tag":"v2026.12.14","refused_tag":"` + tag + `","rejected_refreshes":2,` +
		`"records":[{"season_kind":"present","anilist_id":300,"tvdb_id":500,"anidb_id":100,"season_tvdb":1}]}`
	if err := json.Unmarshal([]byte(persisted), &prev); err != nil {
		t.Fatal(err)
	}
	rel := newRelease(t, tag, body)
	next, err := rel.loader().refreshCache(t.Context(), &prev)
	if err != nil {
		t.Fatalf("refresh error = %v, want the version 3 release accepted", err)
	}
	if rel.downloads() != 1 || next.Tag != tag || next.Refused != nil || next.RejectedRefreshes != 0 {
		t.Errorf("downloads %d, tag %q, refused %+v, streak %d, want one download and %s loaded with no refusal or streak",
			rel.downloads(), next.Tag, next.Refused, next.RejectedRefreshes, tag)
	}
	idx := NewIndex(Source{Records: next.Records, Mappings: next.Mappings, AniListMappings: next.AniListMappings})
	rec, ok := idx.Lookup(300)
	if !ok || rec.TvdbID != 500 || rec.SeasonKind != SeasonPresent || rec.SeasonTvdb != 1 {
		t.Errorf("Lookup(300) = %+v %v, want TVDB 500 season 1, read from the TVDB table", rec, ok)
	}
	if got := next.Mappings[100].Seasons; !slices.Equal(got, []SeasonRange{{Season: 1, First: 1, Last: 3, Episode: 1}}) {
		t.Errorf("AniDB 100 seasons = %+v, want season 1 episodes 1 to 3", got)
	}
}

// TestLoader_refreshCache_keepsARefusalThisReaderSaved pins the other side: a
// latest release this reader refused costs one bodiless request and advances
// the streak, and the refusal stays as it was.
func TestLoader_refreshCache_keepsARefusalThisReaderSaved(t *testing.T) {
	rel := newRelease(t, testTag, version3Body(t))
	l := rel.loader(WithBuild("v3.0.0-dev.137"))
	prev := fourSeries()
	prev.RejectedRefreshes = 3
	prev.Refused = refusedBy(l, testTag)
	next, err := l.refreshCache(t.Context(), prev)
	if stale, ok := errors.AsType[*StaleMapError](err); !ok || !attrsContain(stale.LogAttrs(), "stale_reason", "refused body unchanged") {
		t.Fatalf("refresh error = %v, want the stale map with stale_reason \"refused body unchanged\"", err)
	}
	if got := rel.paths(); !slices.Equal(got, []string{"/" + DefaultRepo + "/releases/latest"}) {
		t.Errorf("requests = %v, want only the latest-release check", got)
	}
	if next.RejectedRefreshes != 4 || next.Refused != prev.Refused || next.Tag != "v2026.10.16" || len(next.Records) != 4 {
		t.Errorf("cache = streak %d, refused %+v, %d records on %q, want the stale cache, its refusal and the streak at 4",
			next.RejectedRefreshes, next.Refused, len(next.Records), next.Tag)
	}
}

// TestLoader_refreshCache_savesTheReaderWithARefusal pins what a refusal
// records: the tag, its reason and the reader that judged it, this build's;
// another build's refusal of the same release, judged again and refused
// again, is replaced by this reader's.
func TestLoader_refreshCache_savesTheReaderWithARefusal(t *testing.T) {
	rel := newRelease(t, testTag, entriesBody(t, entry{AniList: 9, Type: "tv", TVDB: 900}))
	l := rel.loader(WithBuild("v3.0.0-dev.137"))
	for name, saved := range map[string]*mapread.Refused{
		"a first refusal":         nil,
		"another build's refusal": {Tag: testTag, Reason: "build", Reader: mapread.Reader{Build: "v3.0.0-dev.136"}},
	} {
		t.Run(name, func(t *testing.T) {
			prev := fourSeries()
			prev.Refused = saved
			next, err := l.refreshCache(t.Context(), prev)
			if stale, ok := errors.AsType[*StaleMapError](err); !ok || !attrsContain(stale.LogAttrs(), "stale_reason", "refresh validation failed") {
				t.Fatalf("refresh error = %v, want the acceptance guard's refusal", err)
			}
			want := mapread.Refused{Tag: testTag, Reason: "build", Reader: l.refresher.Reader()}
			if next.Refused == nil || *next.Refused != want || next.RejectedRefreshes != 1 {
				t.Errorf("refused %+v, streak %d, want %+v and a streak of 1", next.Refused, next.RejectedRefreshes, want)
			}
		})
	}
	if got := rel.downloads(); got != 2 {
		t.Errorf("downloads = %d, want 2: each refusal judged the release", got)
	}
}

// TestLoader_refreshCache_noCacheRefusalNamesItsGuard pins the first boot's
// error: with no usable cache, a release an acceptance guard refuses fails the
// load with the guard's own words.
func TestLoader_refreshCache_noCacheRefusalNamesItsGuard(t *testing.T) {
	rel := newRelease(t, testTag, entriesBody(t, entry{AniList: 1, Type: "tv"}))
	_, err := rel.loader().refreshCache(t.Context(), &Cache{})
	if _, stale := errors.AsType[*StaleMapError](err); err == nil || stale || !strings.Contains(err.Error(), "route coverage 0/1 is below minimum 1") {
		t.Errorf("refresh error = %v, want the no-cache error naming the route coverage floor", err)
	}
}

// TestRadarrRouteIsTheOneFilmTheEntryIs pins the Radarr route on mapread's
// film routes: the TMDB movies of the entry's one film, and none when the
// episodes are two films or, outside a MOVIE, when one states no film.
func TestRadarrRouteIsTheOneFilmTheEntryIs(t *testing.T) {
	film := func(ids ...int) mapread.FilmRoute { return mapread.FilmRoute{TMDBMovies: ids} }
	for name, tc := range map[string]struct {
		typ    string
		routes mapread.Routes
		want   []int
	}{
		"one film":                                 {"OVA", mapread.Routes{Films: []mapread.FilmRoute{film(42)}}, []int{42}},
		"one film under two TMDB ids":              {"MOVIE", mapread.Routes{Films: []mapread.FilmRoute{film(42, 43)}}, []int{42, 43}},
		"a movie listed whole and as its parts":    {"MOVIE", mapread.Routes{Films: []mapread.FilmRoute{film(42)}, NoFilm: 5}, []int{42}},
		"an OVA with an episode stating no film":   {"OVA", mapread.Routes{Films: []mapread.FilmRoute{film(42)}, NoFilm: 1}, nil},
		"an entry of no type with such an episode": {"", mapread.Routes{Films: []mapread.FilmRoute{film(42)}, NoFilm: 1}, nil},
		"a movie of two films":                     {"MOVIE", mapread.Routes{Films: []mapread.FilmRoute{film(42), film(43)}, NoFilm: 1}, nil},
		"a movie of no film":                       {"MOVIE", mapread.Routes{NoFilm: 2}, nil},
	} {
		if got := radarrRoute(tc.typ, tc.routes); !slices.Equal(got, tc.want) {
			t.Errorf("radarrRoute(%s) = %v, want %v", name, got, tc.want)
		}
	}
}

// TestNewLoaderJudgesWithThisBuild pins the reader a loader judges with:
// mapread's format version, the download limits and the WithBuild name.
func TestNewLoaderJudgesWithThisBuild(t *testing.T) {
	r := NewLoader(nil, mapread.Source{Repo: DefaultRepo}, WithBuild("v3.0.0-dev.137"), WithRefresh(time.Hour)).refresher.Reader()
	if r.Build != "v3.0.0-dev.137" || r.Version != mapread.Version || r.Limits.MaxDocumentBytes != maxMapBytes {
		t.Errorf("reader = %+v, want build v3.0.0-dev.137, format version %d and the %d-byte download cap", r, mapread.Version, maxMapBytes)
	}
}
