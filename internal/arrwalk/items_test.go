package arrwalk

import (
	"context"
	"errors"
	"io"
	"maps"
	"net"
	"net/http"
	"net/http/httptest"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/cplieger/arrapi/v4/radarr"
	"github.com/cplieger/arrapi/v4/sonarr"
	"github.com/cplieger/go/core/masked"
	"github.com/cplieger/seadex-scout/internal/library"
)

// The detection answers and wire shapes follow arrapi v3.2.0-dev.3's engines
// (sonarr/engine_sonarr_v4_api_v3.go, engine_sonarr_v5_api_v5.go,
// radarr/engine_radarr_api_v3.go) and the live versions its fixtures record.
const radarrVersion = "6.4.4.10685"

type arrAnswer struct {
	body   string
	status int
}

// arrFake is an httptest arr: it answers each "METHOD request-URI" in routes,
// every answer carrying X-Application-Version, 404 for an unrouted request,
// and records every request it receives.
type arrFake struct {
	routes  map[string]arrAnswer
	version string
	seen    []string
	mu      sync.Mutex
}

func (f *arrFake) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	key := r.Method + " " + r.URL.RequestURI()
	f.mu.Lock()
	f.seen = append(f.seen, key)
	a, ok := f.routes[key]
	f.mu.Unlock()
	if !ok {
		a = arrAnswer{status: http.StatusNotFound, body: `{"message":"NotFound"}`}
	}
	w.Header().Set("X-Application-Version", f.version)
	w.WriteHeader(a.status)
	_, _ = io.WriteString(w, a.body)
}

func (f *arrFake) requests() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.seen)
}

func (f *arrFake) wantOnlyGETs(t *testing.T) {
	t.Helper()
	for _, r := range f.requests() {
		if len(r) < 4 || r[:4] != "GET " {
			t.Errorf("the fake received %q; the reads send only GET", r)
		}
	}
}

func (f *arrFake) count(req string) int {
	n := 0
	for _, r := range f.requests() {
		if r == req {
			n++
		}
	}
	return n
}

func ok200(body string) arrAnswer { return arrAnswer{status: http.StatusOK, body: body} }

func sonarr4Fake(routes map[string]arrAnswer) *arrFake {
	all := map[string]arrAnswer{
		"GET /api":                  ok200(`{"current":"v3","deprecated":[]}`),
		"GET /api/v3/system/status": ok200(`{"appName":"Sonarr","version":"` + sonarr4Version + `"}`),
	}
	maps.Copy(all, routes)
	return &arrFake{routes: all, version: sonarr4Version}
}

func sonarr5Fake(routes map[string]arrAnswer) *arrFake {
	all := map[string]arrAnswer{
		"GET /api":                  ok200(`{"current":"v5","deprecated":["v3"]}`),
		"GET /api/v5/system/status": ok200(`{"appName":"Sonarr","version":"` + sonarr5Version + `"}`),
	}
	maps.Copy(all, routes)
	return &arrFake{routes: all, version: sonarr5Version}
}

func radarrFake(routes map[string]arrAnswer) *arrFake {
	all := map[string]arrAnswer{
		"GET /api":                  ok200(`{"current":"v3","deprecated":[]}`),
		"GET /api/v3/system/status": ok200(`{"appName":"Radarr","version":"` + radarrVersion + `"}`),
	}
	maps.Copy(all, routes)
	return &arrFake{routes: all, version: radarrVersion}
}

func serve(t *testing.T, h http.Handler) string {
	t.Helper()
	srv := httptest.NewServer(h)
	t.Cleanup(srv.Close)
	return srv.URL
}

func sonarrAt(t *testing.T, url string) SonarrClient {
	t.Helper()
	c, err := sonarr.New(url, masked.NewSecret("test-key"), sonarr.WithMaxAttempts(1))
	if err != nil {
		t.Fatalf("sonarr.New: %v", err)
	}
	t.Cleanup(c.Close)
	return FromSonarr(c, testBinding())
}

func radarrAt(t *testing.T, url string) RadarrClient {
	t.Helper()
	c, err := radarr.New(url, masked.NewSecret("test-key"), radarr.WithMaxAttempts(1))
	if err != nil {
		t.Fatalf("radarr.New: %v", err)
	}
	t.Cleanup(c.Close)
	return FromRadarr(c, testBinding())
}

// closedURL is the URL of a port nothing listens on.
func closedURL(t *testing.T) string {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	url := "http://" + l.Addr().String()
	if err := l.Close(); err != nil {
		t.Fatalf("close: %v", err)
	}
	return url
}

const (
	series7V4 = `{"id":7,"title":"Code Geass","tvdbId":79525,"tmdbId":31724,"year":2006,"tags":[1],` +
		`"statistics":{"episodeFileCount":1}}`
	files7V4 = `[{"id":70,"seriesId":7,"seasonNumber":1,"releaseGroup":"PMR","size":1000,` +
		`"relativePath":"Code Geass - S01E01 [PMR].mkv","quality":{"revision":{"version":1}}}]`
	episodes7V4 = `[{"id":700,"seriesId":7,"seasonNumber":1,"episodeNumber":1,"hasFile":true,"episodeFileId":70,"tvdbId":307473},` +
		`{"id":701,"seriesId":7,"seasonNumber":1,"episodeNumber":2,"hasFile":false,"tvdbId":0}]`
	series9V5 = `{"id":9,"title":"Monogatari","tvdbId":102261,"seasonType":"dvd",` +
		`"seasonTypes":[{"name":"DVD Order","type":"dvd"},{"name":"Aired Order","type":"official"}],` +
		`"statistics":{"episodeFileCount":1}}`
	files9V5 = `[{"id":90,"seriesId":9,"seasonNumber":2,"releaseGroup":"Okay-Subs","size":2000}]`
	// One episode TheTVDB knows, one Sonarr has no TVDB id for, and a special.
	episodes9V5 = `[{"id":900,"seriesId":9,"seasonNumber":2,"episodeNumber":1,"hasFile":true,"episodeFileId":90,"tvdbId":4485123},` +
		`{"id":901,"seriesId":9,"seasonNumber":2,"episodeNumber":2,"hasFile":false,"tvdbId":0},` +
		`{"id":902,"seriesId":9,"seasonNumber":0,"episodeNumber":3,"hasFile":false,"tvdbId":4485999}]`
	movie41 = `{"id":41,"title":"Akira","tmdbId":149,"year":1988,"hasFile":true,` +
		`"movieFile":{"id":410,"releaseGroup":"Arid","size":5000,"relativePath":"Akira [Arid].mkv"}}`
)

func TestReadItemSonarrSeriesInAiredOrder(t *testing.T) {
	f := sonarr4Fake(map[string]arrAnswer{
		"GET /api/v3/series/7":               ok200(series7V4),
		"GET /api/v3/episodefile?seriesId=7": ok200(files7V4),
		"GET /api/v3/episode?seriesId=7":     ok200(episodes7V4),
	})
	w := NewWalker(&Config{Sonarr: sonarrAt(t, serve(t, f)), Logger: discardLogger()})

	item, found, err := w.ReadItem(t.Context(), ItemRef{Arr: library.ArrSonarr, ID: 7}, readDeadline)
	if err != nil || !found {
		t.Fatalf("ReadItem = (_, %t, %v), want the series found", found, err)
	}
	if item.Arr != library.ArrSonarr || item.ArrID != 7 || item.Title != "Code Geass" || item.TvdbID != 79525 {
		t.Errorf("identity = %s %d %q tvdb %d, want sonarr 7 \"Code Geass\" tvdb 79525", item.Arr, item.ArrID, item.Title, item.TvdbID)
	}
	if !item.HasFile || !slices.Equal(item.Groups, []string{"pmr"}) || !maps.Equal(item.FileBytes, map[int]int64{70: 1000}) {
		t.Errorf("files = has %t groups %v bytes %v, want the one PMR file of 1000 bytes", item.HasFile, item.Groups, item.FileBytes)
	}
	if n := f.count("GET /api/v3/episode?seriesId=7"); n != 1 {
		t.Errorf("episode list reads = %d, want 1, as the full walk reads", n)
	}
	want := map[int]map[int]int{1: {1: 307473, 2: 0}}
	if !maps.EqualFunc(item.EpisodeTVDB, want, maps.Equal) {
		t.Errorf("EpisodeTVDB = %v, want %v", item.EpisodeTVDB, want)
	}
	if item.Order != nil {
		t.Errorf("Order = %+v, want nil for the aired order", item.Order)
	}
	f.wantOnlyGETs(t)
}

func TestReadItemSonarrSeriesNotInAiredOrderReadsItsEpisodes(t *testing.T) {
	f := sonarr5Fake(map[string]arrAnswer{
		"GET /api/v5/series/9":               ok200(series9V5),
		"GET /api/v5/episodefile?seriesId=9": ok200(files9V5),
		"GET /api/v5/episode?seriesId=9":     ok200(episodes9V5),
	})
	w := NewWalker(&Config{Sonarr: sonarrAt(t, serve(t, f)), Logger: discardLogger()})

	item, found, err := w.ReadItem(t.Context(), ItemRef{Arr: library.ArrSonarr, ID: 9}, readDeadline)
	if err != nil || !found {
		t.Fatalf("ReadItem = (_, %t, %v), want the series found", found, err)
	}
	if item.Order == nil || item.Order.Type != "dvd" || item.Order.Name != "DVD Order" {
		t.Errorf("Order = %+v, want dvd \"DVD Order\"", item.Order)
	}
	want := map[int]map[int]int{2: {1: 4485123, 2: 0}, 0: {3: 4485999}}
	if !maps.EqualFunc(item.EpisodeTVDB, want, maps.Equal) {
		t.Errorf("EpisodeTVDB = %v, want %v", item.EpisodeTVDB, want)
	}
	if n := f.count("GET /api/v5/episode?seriesId=9"); n != 1 {
		t.Errorf("episode list reads = %d, want 1", n)
	}
	f.wantOnlyGETs(t)
}

func TestReadItemGoneIsArrapisFoundFlag(t *testing.T) {
	t.Run("sonarr", func(t *testing.T) {
		f := sonarr4Fake(map[string]arrAnswer{"GET /api/v3/series/7": {status: http.StatusNotFound, body: `{"message":"NotFound"}`}})
		w := NewWalker(&Config{Sonarr: sonarrAt(t, serve(t, f)), Logger: discardLogger()})
		_, found, err := w.ReadItem(t.Context(), ItemRef{Arr: library.ArrSonarr, ID: 7}, readDeadline)
		if err != nil || found {
			t.Fatalf("ReadItem = (_, %t, %v), want gone: found false, no error", found, err)
		}
		if n := f.count("GET /api/v3/series/7"); n != 1 {
			t.Errorf("by-id reads = %d, want 1", n)
		}
		if n := f.count("GET /api/v3/episodefile?seriesId=7"); n != 0 {
			t.Errorf("episode file reads = %d, want 0 for a gone series", n)
		}
	})
	t.Run("radarr", func(t *testing.T) {
		f := radarrFake(map[string]arrAnswer{"GET /api/v3/movie/41": {status: http.StatusNotFound, body: ""}})
		w := NewWalker(&Config{Radarr: radarrAt(t, serve(t, f)), Logger: discardLogger()})
		_, found, err := w.ReadItem(t.Context(), ItemRef{Arr: library.ArrRadarr, ID: 41}, readDeadline)
		if err != nil || found {
			t.Fatalf("ReadItem = (_, %t, %v), want gone: found false, no error", found, err)
		}
		if n := f.count("GET /api/v3/movie/41"); n != 1 {
			t.Errorf("by-id reads = %d, want 1", n)
		}
	})
}

func TestReadItemSeriesDeletedBetweenItsReadsIsAnError(t *testing.T) {
	f := sonarr4Fake(map[string]arrAnswer{
		"GET /api/v3/series/7":               ok200(series7V4),
		"GET /api/v3/episodefile?seriesId=7": {status: http.StatusNotFound, body: `{"message":"NotFound"}`},
	})
	w := NewWalker(&Config{Sonarr: sonarrAt(t, serve(t, f)), Logger: discardLogger()})
	_, _, err := w.ReadItem(t.Context(), ItemRef{Arr: library.ArrSonarr, ID: 7}, readDeadline)
	failure, ok := Classify(err)
	if !ok || failure.Code != FailureStatus || failure.Status != 404 {
		t.Errorf("Classify(ReadItem error %v) = (%+v, %t), want arr_status 404", err, failure, ok)
	}
}

func TestAnEpisodeListFailureIsAnError(t *testing.T) {
	f := sonarr4Fake(map[string]arrAnswer{
		"GET /api/v3/series/7":               ok200(series7V4),
		"GET /api/v3/episodefile?seriesId=7": ok200(files7V4),
		"GET /api/v3/episode?seriesId=7":     {status: http.StatusInternalServerError, body: `{"message":"boom"}`},
	})
	w := NewWalker(&Config{Sonarr: sonarrAt(t, serve(t, f)), Logger: discardLogger()})
	ref := ItemRef{Arr: library.ArrSonarr, ID: 7}
	_, _, readErr := w.ReadItem(t.Context(), ref, readDeadline)
	for what, err := range map[string]error{"ReadItem": readErr, "WalkItems": w.WalkItems(t.Context(), []ItemRef{ref})[0].Err} {
		failure, ok := Classify(err)
		if !ok || failure.Code != FailureStatus || failure.Status != http.StatusInternalServerError {
			t.Errorf("Classify(%s error %v) = (%+v, %t), want arr_status 500", what, err, failure, ok)
		}
	}
}

func TestReadItemRadarrMovie(t *testing.T) {
	f := radarrFake(map[string]arrAnswer{"GET /api/v3/movie/41": ok200(movie41)})
	w := NewWalker(&Config{Radarr: radarrAt(t, serve(t, f)), Logger: discardLogger()})
	item, found, err := w.ReadItem(t.Context(), ItemRef{Arr: library.ArrRadarr, ID: 41}, readDeadline)
	if err != nil || !found {
		t.Fatalf("ReadItem = (_, %t, %v), want the movie found", found, err)
	}
	if item.Arr != library.ArrRadarr || item.ArrID != 41 || item.TmdbID != 149 || !item.HasFile ||
		!slices.Equal(item.Groups, []string{"arid"}) || !maps.Equal(item.FileBytes, map[int]int64{410: 5000}) {
		t.Errorf("item = %+v, want Radarr movie 41, tmdb 149, the one Arid file of 5000 bytes", item)
	}
	f.wantOnlyGETs(t)
}

func TestAFilmWithoutItsFileIsAnError(t *testing.T) {
	f := radarrFake(map[string]arrAnswer{"GET /api/v3/movie/41": ok200(`{"id":41,"title":"Akira","tmdbId":149,"year":1988,"hasFile":true}`)})
	w := NewWalker(&Config{Radarr: radarrAt(t, serve(t, f)), Logger: discardLogger()})
	ref := ItemRef{Arr: library.ArrRadarr, ID: 41}
	_, _, err := w.ReadItem(t.Context(), ref, readDeadline)
	walked := w.WalkItems(t.Context(), []ItemRef{ref})[0]
	for what, err := range map[string]error{"opened": err, "checked again": walked.Err} {
		if failure, ok := Classify(err); !ok || failure != (ArrFailure{Code: FailureBadAnswer}) {
			t.Errorf("%s: the error %v is %+v, want a bad answer as in the full walk", what, err, failure)
		}
	}
	if walked.Kept || walked.Item.ArrID != 0 {
		t.Errorf("checked again = %+v, want no item", walked)
	}
}

func TestReadItemUnreachableArrIsClassified(t *testing.T) {
	w := NewWalker(&Config{Sonarr: sonarrAt(t, closedURL(t)), Logger: discardLogger()})
	_, _, err := w.ReadItem(t.Context(), ItemRef{Arr: library.ArrSonarr, ID: 7}, readDeadline)
	failure, ok := Classify(err)
	if !ok || failure.Code != FailureUnreachable || failure.Cause != "refused" {
		t.Errorf("Classify(ReadItem error %v) = (%+v, %t), want arr_unreachable refused", err, failure, ok)
	}
}

func TestReadItemWithoutAReaderForTheArr(t *testing.T) {
	cases := []struct {
		cfg  *Config
		name string
		ref  ItemRef
	}{
		{name: "sonarr not configured", cfg: &Config{}, ref: ItemRef{Arr: library.ArrSonarr, ID: 1}},
		{name: "radarr not configured", cfg: &Config{}, ref: ItemRef{Arr: library.ArrRadarr, ID: 1}},
		{name: "a sonarr client with no by-id reads", cfg: &Config{Sonarr: onePass{&fakeSonarr{}}}, ref: ItemRef{Arr: library.ArrSonarr, ID: 1}},
		{name: "a radarr client with no by-id reads", cfg: &Config{Radarr: &fakeRadarr{}}, ref: ItemRef{Arr: library.ArrRadarr, ID: 1}},
		{name: "an unknown arr", cfg: &Config{}, ref: ItemRef{Arr: "lidarr", ID: 1}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			w := NewWalker(tc.cfg)
			if _, _, err := w.ReadItem(t.Context(), tc.ref, readDeadline); !errors.Is(err, errNoItemReader) {
				t.Errorf("ReadItem error = %v, want ErrNoItemReader", err)
			}
			got := w.WalkItems(t.Context(), []ItemRef{tc.ref})
			if len(got) != 1 || !errors.Is(got[0].Err, errNoItemReader) {
				t.Errorf("WalkItems = %+v, want one read failing with ErrNoItemReader", got)
			}
		})
	}
}

// TestAnArrWithoutAKeyFailsItsWalk: it is turned on, so it counts among the
// arrs a walk covers and its walk fails, beside one that is read.
func TestAnArrWithoutAKeyFailsItsWalk(t *testing.T) {
	w := NewWalker(&Config{Radarr: &fakeRadarr{movies: []radarr.Movie{{ID: 1, Title: "Film"}}}, Keyless: []string{library.ArrSonarr}})
	if got := w.EnabledArrs(); !slices.Equal(got, []string{library.ArrSonarr, library.ArrRadarr}) {
		t.Errorf("EnabledArrs = %v, want both", got)
	}
	snap, failures, err := w.WalkSides(t.Context(), nil)
	if err != nil || len(snap.Items) != 1 || len(failures) != 1 || failures[0].Arr != library.ArrSonarr {
		t.Fatalf("WalkSides = %d items, failures %+v, %v, want the film and Sonarr failed", len(snap.Items), failures, err)
	}
	ref := ItemRef{Arr: library.ArrSonarr, ID: 1}
	_, _, readErr := w.ReadItem(t.Context(), ref, readDeadline)
	for what, err := range map[string]error{"the walk": failures[0].Err, "ReadItem": readErr, "WalkItems": w.WalkItems(t.Context(), []ItemRef{ref})[0].Err} {
		if got, ok := Classify(err); !ok || got != (ArrFailure{Code: FailureNotSent, Reason: "key_missing"}) {
			t.Errorf("%s fails with %+v (%t), want arr_not_sent key_missing", what, got, ok)
		}
	}
}

// itemsFakes serve both arrs' full lists and by-id reads, so a single-item walk
// can be compared with the full walk over the same answers.
func itemsFakes() (son, rad *arrFake) {
	son = sonarr4Fake(map[string]arrAnswer{
		"GET /api/v3/series": ok200(`[` + series7V4 + `,` +
			`{"id":8,"title":"Excluded","tvdbId":8,"tags":[2],"statistics":{"episodeFileCount":0}},` +
			`{"id":10,"title":"Broken","tvdbId":10,"tags":[1],"statistics":{"episodeFileCount":1}}]`),
		"GET /api/v3/series/7":                ok200(series7V4),
		"GET /api/v3/episodefile?seriesId=7":  ok200(files7V4),
		"GET /api/v3/episode?seriesId=7":      ok200(episodes7V4),
		"GET /api/v3/series/8":                ok200(`{"id":8,"title":"Excluded","tvdbId":8,"tags":[2],"statistics":{"episodeFileCount":0}}`),
		"GET /api/v3/series/10":               ok200(`{"id":10,"title":"Broken","tvdbId":10,"tags":[1],"statistics":{"episodeFileCount":1}}`),
		"GET /api/v3/episodefile?seriesId=10": {status: http.StatusBadRequest, body: `{"message":"bad series"}`},
		"GET /api/v3/tag":                     ok200(`[{"id":1,"label":"anime"},{"id":2,"label":"skip"}]`),
	})
	rad = radarrFake(map[string]arrAnswer{
		"GET /api/v3/movie":    ok200(`[` + movie41 + `]`),
		"GET /api/v3/movie/41": ok200(movie41),
		"GET /api/v3/tag":      ok200(`[{"id":1,"label":"anime"}]`),
	})
	return son, rad
}

func TestWalkItemsReadsEachRefAsTheFullWalkDoes(t *testing.T) {
	son, rad := itemsFakes()
	w := NewWalker(&Config{
		Sonarr: sonarrAt(t, serve(t, son)), Radarr: radarrAt(t, serve(t, rad)),
		SonarrURL: "http://sonarr.lan", RadarrURL: "http://radarr.lan",
		ExcludeTags: []string{"skip"}, Logger: discardLogger(),
	})
	refs := []ItemRef{
		{Arr: library.ArrSonarr, ID: 7},
		{Arr: library.ArrSonarr, ID: 8},
		{Arr: library.ArrSonarr, ID: 404},
		{Arr: library.ArrSonarr, ID: 10},
		{Arr: library.ArrRadarr, ID: 41},
	}
	got := w.WalkItems(t.Context(), refs)
	if len(got) != len(refs) {
		t.Fatalf("WalkItems returned %d reads, want one per ref (%d)", len(got), len(refs))
	}
	for i, r := range got {
		if r.Ref != refs[i] {
			t.Errorf("read %d names %+v, want %+v in ref order", i, r.Ref, refs[i])
		}
	}
	t.Run("kept", func(t *testing.T) {
		if got[0].Err != nil || !got[0].Found || !got[0].Kept {
			t.Errorf("series 7 = %+v, want found and kept", got[0])
		}
		if got[4].Err != nil || !got[4].Found || !got[4].Kept {
			t.Errorf("movie 41 = %+v, want found and kept", got[4])
		}
	})
	t.Run("excluded by arr_tags", func(t *testing.T) {
		if got[1].Err != nil || !got[1].Found || got[1].Kept {
			t.Errorf("series 8 = %+v, want found and not kept", got[1])
		}
	})
	t.Run("gone", func(t *testing.T) {
		if got[2].Err != nil || got[2].Found || got[2].Kept {
			t.Errorf("series 404 = %+v, want not found, no error", got[2])
		}
		if n := son.count("GET /api/v3/series/404"); n != 1 {
			t.Errorf("by-id reads of series 404 = %d, want 1", n)
		}
	})
	t.Run("failed read", func(t *testing.T) {
		failure, ok := Classify(got[3].Err)
		if !ok || failure.Code != FailureStatus || failure.Status != 400 || got[3].Kept {
			t.Errorf("series 10 = %+v (class %+v), want an arr_status 400 error and no item", got[3], failure)
		}
	})
	t.Run("same item as the full walk", func(t *testing.T) {
		snap, err := w.Walk(t.Context())
		if err != nil {
			t.Fatalf("Walk: %v", err)
		}
		full := map[string]library.Item{}
		for _, it := range snap.Items {
			full[it.Key()] = it
		}
		for _, i := range []int{0, 4} {
			want, ok := full[got[i].Item.Key()]
			if !ok {
				t.Fatalf("the full walk has no %s", got[i].Item.Key())
			}
			if !sameWalkItem(&got[i].Item, &want) {
				t.Errorf("single-item walk of %s = %+v, want the full walk's %+v", want.Key(), got[i].Item, want)
			}
		}
	})
	son.wantOnlyGETs(t)
	rad.wantOnlyGETs(t)
}

// sameWalkItem reports whether a single-item walk filled every field the
// full walk did.
func sameWalkItem(a, b *library.Item) bool {
	return reflect.DeepEqual(*a, *b)
}

func TestWalkItemsTagReadFailureFailsEveryRefOfThatArr(t *testing.T) {
	son, rad := itemsFakes()
	son.routes["GET /api/v3/tag"] = arrAnswer{status: http.StatusForbidden, body: `{"message":"no"}`}
	w := NewWalker(&Config{
		Sonarr: sonarrAt(t, serve(t, son)), Radarr: radarrAt(t, serve(t, rad)),
		ExcludeTags: []string{"skip"}, Logger: discardLogger(),
	})
	got := w.WalkItems(t.Context(), []ItemRef{{Arr: library.ArrSonarr, ID: 7}, {Arr: library.ArrRadarr, ID: 41}})
	failure, ok := Classify(got[0].Err)
	if !ok || failure.Code != FailureUnauthorized || failure.Status != 403 || got[0].Kept {
		t.Errorf("series 7 = %+v (class %+v), want the tag read's arr_unauthorized 403", got[0], failure)
	}
	if got[1].Err != nil || !got[1].Kept {
		t.Errorf("movie 41 = %+v, want kept: Radarr's tags read", got[1])
	}
}

func TestWalkItemsCancelledStopsReading(t *testing.T) {
	son, _ := itemsFakes()
	w := NewWalker(&Config{Sonarr: sonarrAt(t, serve(t, son)), Logger: discardLogger()})
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	got := w.WalkItems(ctx, []ItemRef{{Arr: library.ArrSonarr, ID: 7}, {Arr: library.ArrSonarr, ID: 8}})
	for _, r := range got {
		if _, ok := Classify(r.Err); ok || r.Err == nil || r.Kept {
			t.Errorf("read %+v, want a cancel error that classifies as no failure", r)
		}
	}
	if n := son.count("GET /api/v3/series/7") + son.count("GET /api/v3/series/8"); n != 0 {
		t.Errorf("by-id reads after the cancel = %d, want 0", n)
	}
}

func TestWalkKeepsEachEpisodesTVDBID(t *testing.T) {
	cases := []struct {
		want     map[int]map[int]int
		name     string
		episodes []sonarr.Episode
	}{
		{
			name: "every listed episode with its id, 0 when Sonarr has none",
			episodes: []sonarr.Episode{
				{Season: 1, Number: 1, TVDBID: 307473, FileID: 70, HasFile: true},
				{Season: 1, Number: 2},
				{Season: 0, Number: 1, TVDBID: 999},
			},
			want: map[int]map[int]int{1: {1: 307473, 2: 0}, 0: {1: 999}},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			f := &fakeSonarr{
				series:   []sonarr.Series{{ID: 7, Title: "Code Geass", IDs: sonarr.ExternalIDs{TVDB: 79525}}},
				files:    map[int][]sonarr.EpisodeFile{7: {{ID: 70, Season: 1, ReleaseGroup: "PMR"}}},
				episodes: map[int][]sonarr.Episode{7: tc.episodes},
			}
			w := NewWalker(&Config{Sonarr: onePass{f}, Logger: discardLogger()})
			snap, err := w.Walk(t.Context())
			if err != nil || len(snap.Items) != 1 {
				t.Fatalf("Walk = (%d items, %v), want one item", len(snap.Items), err)
			}
			if got := snap.Items[0].EpisodeTVDB; !maps.EqualFunc(got, tc.want, maps.Equal) {
				t.Errorf("EpisodeTVDB = %v, want %v", got, tc.want)
			}
		})
	}
}

// TestClassifyDetailHoldsNoKey drives a 403 and a 500 through the real arrapi
// client: Detail is the arr's own message, and an arr echoing the API key in it
// must not hand the key to Detail, which the wire and the log carry.
func TestClassifyDetailHoldsNoKey(t *testing.T) {
	for _, status := range []int{http.StatusForbidden, http.StatusInternalServerError} {
		f := sonarr4Fake(map[string]arrAnswer{
			"GET /api/v3/series/7": {status: status, body: `{"message":"key test-key is not allowed here"}`},
		})
		w := NewWalker(&Config{Sonarr: sonarrAt(t, serve(t, f)), Logger: discardLogger()})
		_, _, err := w.ReadItem(t.Context(), ItemRef{Arr: library.ArrSonarr, ID: 7}, readDeadline)
		got, ok := Classify(err)
		if !ok || got.Status != status || got.Detail == "" {
			t.Fatalf("Classify(%v) = %+v, %v; want status %d with the arr's message", err, got, ok, status)
		}
		if strings.Contains(got.Detail, "test-key") {
			t.Errorf("status %d: Detail = %q holds the API key", status, got.Detail)
		}
	}
}
