package arrwalk

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/cplieger/arrapi/v4/radarr"
	"github.com/cplieger/arrapi/v4/sonarr"
	"github.com/cplieger/go/callgate"
	"github.com/cplieger/go/core/masked"
	"github.com/cplieger/go/core/slogx/capture"
	"github.com/cplieger/go/httpclient/v2"
	"github.com/cplieger/seadex-scout/internal/library"
)

// losing answers 502 to the first lose of each request, as a proxy does whose server
// starts, but for those that ask which version the arr is and those that are kept.
type losing struct {
	next http.Handler
	seen map[string]int
	keep []string
	lose int
	mu   *sync.Mutex
}

func (l *losing) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	uri := r.URL.RequestURI()
	l.mu.Lock()
	l.seen[uri]++
	lost := l.seen[uri] <= l.lose && uri != "/api" && !strings.HasSuffix(uri, "/system/status") && !slices.Contains(l.keep, uri)
	l.mu.Unlock()
	if lost {
		w.WriteHeader(http.StatusBadGateway)
		return
	}
	l.next.ServeHTTP(w, r)
}

// lossyWalker reads both arrs through real clients on one gate each, whose calls it counts,
// and every answer but those to keep is lost lose times.
func lossyWalker(t *testing.T, lose int, keep ...string) (w *Walker, seen map[string]int, calls func() int) {
	t.Helper()
	var mu sync.Mutex
	son := &losing{lose: lose, keep: keep, mu: &mu, seen: map[string]int{}, next: sonarr4Fake(map[string]arrAnswer{
		"GET /api/v3/series":                 ok200("[" + series7V4 + "]"),
		"GET /api/v3/tag":                    ok200(`[{"id":1,"label":"anime"}]`),
		"GET /api/v3/series/7":               ok200(series7V4),
		"GET /api/v3/episodefile?seriesId=7": ok200(files7V4),
		"GET /api/v3/episode?seriesId=7":     ok200(episodes7V4),
	})}
	rad := &losing{lose: lose, keep: keep, mu: &mu, seen: son.seen, next: radarrFake(map[string]arrAnswer{
		"GET /api/v3/movie":    ok200("[" + movie41 + "]"),
		"GET /api/v3/movie/41": ok200(movie41),
		"GET /api/v3/movie/42": ok200(strings.Replace(movie41, `"id":41`, `"id":42`, 1)),
		"GET /api/v3/tag":      ok200("[]"),
	})}
	n := 0
	bind := func() *callgate.Binding {
		g, err := callgate.New(callgate.Config{Service: "arr", Classify: GateAnswer, Disables: &memDisables{}, Observer: callgate.Observer{
			Call: func(string, callgate.Class, string, time.Duration) { mu.Lock(); n++; mu.Unlock() },
		}})
		if err != nil {
			t.Fatal(err)
		}
		return g.Bind(context.Background(), masked.NewSecret("test-key"))
	}
	s, err := sonarr.New(serve(t, son), masked.NewSecret("test-key"), sonarr.WithMaxAttempts(1))
	if err != nil {
		t.Fatal(err)
	}
	r, err := radarr.New(serve(t, rad), masked.NewSecret("test-key"), radarr.WithMaxAttempts(1))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(s.Close)
	t.Cleanup(r.Close)
	return NewWalker(&Config{Sonarr: FromSonarr(s, bind()), Radarr: FromRadarr(r, bind()), Logger: discardLogger()}), son.seen, func() int { mu.Lock(); defer mu.Unlock(); return n }
}

// TestALostAnswerIsAskedForAgain: one lost answer of each read costs a walk nothing, and
// no try runs below a gate's call. Three in a row fail the arr.
func TestALostAnswerIsAskedForAgain(t *testing.T) {
	refs := []ItemRef{{Arr: library.ArrSonarr, ID: 7}, {Arr: library.ArrRadarr, ID: 41}}
	t.Run("the walk of the library", func(t *testing.T) {
		w, seen, calls := lossyWalker(t, 1)
		snap, failures, err := w.WalkSides(t.Context(), nil)
		if err != nil || len(failures) != 0 || snap.Partial || len(snap.Items) != 2 {
			t.Fatalf("the walk = %d items, partial %t, %v, %v; want both titles whole", len(snap.Items), snap.Partial, failures, err)
		}
		// The files are read a third time beside the episodes that were lost.
		for read, want := range map[string]int{"/api/v3/series": 2, "/api/v3/episodefile?seriesId=7": 3, "/api/v3/episode?seriesId=7": 2, "/api/v3/movie": 2} {
			if seen[read] != want {
				t.Errorf("%s was asked for %d times, want %d", read, seen[read], want)
			}
		}
		// Sonarr: the version, its list, its tags and its episodes, whose two lists are lost
		// one after the other. Radarr: its list and its tags, lost for Sonarr already.
		if want := 1 + 2 + 2 + 3 + 2 + 1; calls() != want {
			t.Errorf("the gates heard %d calls, want %d", calls(), want)
		}
	})
	t.Run("the titles of one entry", func(t *testing.T) {
		w, seen, _ := lossyWalker(t, 1, "/api/v3/episodefile?seriesId=7", "/api/v3/episode?seriesId=7", "/api/v3/movie/42")
		for _, r := range w.WalkItems(t.Context(), append(slices.Clone(refs), ItemRef{Arr: library.ArrRadarr, ID: 42})) {
			if r.Err != nil || !r.Kept || !slices.Equal(r.Item.Groups, map[string][]string{"sonarr": {"pmr"}, "radarr": {"arid"}}[r.Ref.Arr]) {
				t.Errorf("%v = %+v, want it read", r.Ref, r)
			}
		}
		if seen["/api/v3/series/7"] != 2 || seen["/api/v3/movie/41"] != 2 || seen["/api/v3/movie/42"] != 1 {
			t.Errorf("asked %v, want the two lost titles twice", seen)
		}
	})
	t.Run("a title a person opens", func(t *testing.T) {
		// Its reads are one call, so what is lost begins it anew, as above.
		w, seen, _ := lossyWalker(t, 1, "/api/v3/episodefile?seriesId=7", "/api/v3/episode?seriesId=7")
		for _, ref := range refs {
			if _, found, err := w.ReadItem(t.Context(), ref, readDeadline); err != nil || !found {
				t.Errorf("%v = found %t, %v; want it read", ref, found, err)
			}
		}
		if seen["/api/v3/series/7"] != 2 || seen["/api/v3/movie/41"] != 2 {
			t.Errorf("asked %v, want each title twice", seen)
		}
	})
	t.Run("three lost in a row", func(t *testing.T) {
		w, seen, _ := lossyWalker(t, 3)
		if _, failures, err := w.WalkSides(t.Context(), nil); err != nil || len(failures) != 2 || seen["/api/v3/movie"] != 3 {
			t.Errorf("the walk failed %v, %v after %d tries, want both arrs failed after three", failures, err, seen["/api/v3/movie"])
		}
	})
}

// manySeries serves n series with a file and an episode each, and fault first.
func manySeries(t *testing.T, n int, fault func(w http.ResponseWriter, uri string) bool) (w *Walker, asked func(uri string) int) {
	t.Helper()
	routes, list := map[string]arrAnswer{"GET /api/v3/tag": ok200("[]")}, make([]string, n)
	for i := range list {
		id := strconv.Itoa(i + 1)
		list[i] = strings.Replace(series7V4, `"id":7,`, `"id":`+id+`,`, 1)
		routes["GET /api/v3/episodefile?seriesId="+id] = ok200(files7V4)
		routes["GET /api/v3/episode?seriesId="+id] = ok200(episodes7V4)
	}
	routes["GET /api/v3/series"] = ok200("[" + strings.Join(list, ",") + "]")
	next, seen := sonarr4Fake(routes), map[string]int{}
	var mu sync.Mutex
	url := serve(t, http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
		uri := r.URL.RequestURI()
		mu.Lock()
		seen[uri]++
		failed := strings.Contains(uri, "seriesId=") && fault(rw, uri)
		mu.Unlock()
		if !failed {
			next.ServeHTTP(rw, r)
		}
	}))
	c, err := sonarr.New(url, masked.NewSecret("test-key"), sonarr.WithMaxAttempts(1))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(c.Close)
	g, err := callgate.New(callgate.Config{Service: "arr", Classify: GateAnswer, Disables: &memDisables{}})
	if err != nil {
		t.Fatal(err)
	}
	return NewWalker(&Config{Sonarr: FromSonarr(c, g.Bind(context.Background(), masked.NewSecret("test-key"))), Logger: discardLogger()}),
		func(uri string) int { mu.Lock(); defer mu.Unlock(); return seen[uri] }
}

// TestFaultsAmongManyReads: a series that a walk read stays read, and faults here and there
// lose none, however many there are. An arr that answers nothing more is left alone soon.
func TestFaultsAmongManyReads(t *testing.T) {
	away := func(w http.ResponseWriter) bool { w.WriteHeader(http.StatusServiceUnavailable); return true }
	t.Run("every 200th of 2,000", func(t *testing.T) {
		n, faults, lost := 0, 0, map[string]int{}
		w, asked := manySeries(t, 1000, func(w http.ResponseWriter, uri string) bool {
			if n++; n%200 != 0 {
				return false
			}
			lost[uri]++
			faults++
			return away(w)
		})
		snap, failures, err := w.WalkSides(t.Context(), nil)
		if err != nil || len(failures) != 0 || snap.Partial || len(snap.Items) != 1000 || faults < 10 {
			t.Fatalf("the walk = %d series, partial %t, %v, %v after %d faults; want all 1,000 whole", len(snap.Items), snap.Partial, failures, err, faults)
		}
		for i := range 1000 {
			if it := &snap.Items[i]; it.ArrID != i+1 || it.Listed == nil {
				t.Fatalf("item %d = series %d with the episodes %v, want it whole and in Sonarr's order", i, it.ArrID, it.Listed)
			}
			files, episodes := "/api/v3/episodefile?seriesId="+strconv.Itoa(i+1), "/api/v3/episode?seriesId="+strconv.Itoa(i+1)
			if f, e := asked(files), asked(episodes); f != 1+lost[files]+lost[episodes] || e != 1+lost[episodes] {
				t.Errorf("series %d: its lists were asked for %d and %d times after %d and %d faults", i+1, f, e, lost[files], lost[episodes])
			}
		}
	})
	t.Run("every second series loses each list once", func(t *testing.T) {
		lost := map[string]bool{}
		w, _ := manySeries(t, 40, func(w http.ResponseWriter, uri string) bool {
			id, _ := strconv.Atoi(uri[strings.LastIndex(uri, "=")+1:])
			if id%2 != 0 || lost[uri] {
				return false
			}
			lost[uri] = true
			return away(w)
		})
		snap, failures, err := w.WalkSides(t.Context(), nil)
		if err != nil || len(failures) != 0 || snap.Partial || len(snap.Items) != 40 || len(lost) != 40 {
			t.Errorf("the walk = %d series, partial %t, %v, %v after %d faults; want all 40 whole", len(snap.Items), snap.Partial, failures, err, len(lost))
		}
	})
	for _, list := range []string{"episodefile", "episode"} {
		t.Run("one "+list+" list fails each time", func(t *testing.T) {
			w, asked := manySeries(t, 20, func(w http.ResponseWriter, uri string) bool {
				return strings.HasSuffix(uri, "/"+list+"?seriesId=3") && away(w)
			})
			snap, failures, err := w.WalkSides(t.Context(), nil)
			if err != nil || len(failures) != 0 || !snap.Partial || len(snap.Items) != 20 || !snap.Items[2].Failed || len(snap.FetchFailures) != 1 {
				t.Errorf("the walk = %d series, partial %t, failures %v, %v, %v; want one placeholder", len(snap.Items), snap.Partial, snap.FetchFailures, failures, err)
			}
			if got := asked("/api/v3/" + list + "?seriesId=3"); got != 3 {
				t.Errorf("asked %d times for it, want 3", got)
			}
		})
	}
	for name, tc := range map[string]struct {
		only         string
		status, most int
	}{
		"none answers any more": {"", http.StatusServiceUnavailable, 3 * (maxFailuresInARow + episodeConcurrency)},
		"no episode list comes": {"/episode?", http.StatusServiceUnavailable, 2 * 3 * (maxFailuresInARow + episodeConcurrency)},
		"the key is refused":    {"", http.StatusUnauthorized, episodeConcurrency},
		"a limit":               {"", http.StatusTooManyRequests, episodeConcurrency},
	} {
		t.Run(name, func(t *testing.T) {
			var n atomic.Int64 // a read that the end of the walk cuts off is still counted by the server
			w, _ := manySeries(t, 300, func(w http.ResponseWriter, uri string) bool {
				n.Add(1)
				if !strings.Contains(uri, tc.only) {
					return false
				}
				w.WriteHeader(tc.status)
				return true
			})
			_, failures, err := w.WalkSides(t.Context(), nil)
			if reads := n.Load(); err != nil || len(failures) != 1 || reads > int64(tc.most) {
				t.Fatalf("the walk = %v, %v after %d reads; want Sonarr failed after %d at most", failures, err, reads, tc.most)
			}
			var budget *episodeBudgetError
			if errors.As(failures[0].Err, &budget) != (tc.status == http.StatusServiceUnavailable) {
				t.Errorf("Sonarr failed with %v", failures[0].Err)
			}
		})
	}
}

// slowPass answers each read of a series after wait with a fault that can pass.
type slowPass struct {
	*fakeSonarr
	wait  time.Duration
	asked int
}

func (p *slowPass) PinItems(context.Context) (SonarrItemPass, error) { return p, nil }

func (p *slowPass) SeriesByID(ctx context.Context, _ int) (s sonarr.Series, found bool, err error) {
	p.asked++
	select {
	case <-ctx.Done():
		return s, false, ctx.Err()
	case <-time.After(p.wait):
		return s, false, httpclient.NewStatusError(http.StatusBadGateway, 0)
	}
}

// TestAPersonsReadEndsInTime: all tries together have the time a person waits.
func TestAPersonsReadEndsInTime(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		p := &slowPass{fakeSonarr: &fakeSonarr{}, wait: 4 * time.Second}
		w := NewWalker(&Config{Sonarr: slowClient{onePass{p}, p}, Logger: discardLogger()})
		began := time.Now()
		_, _, err := w.ReadItem(t.Context(), ItemRef{Arr: library.ArrSonarr, ID: 7}, 10*time.Second)
		if took := time.Since(began).Round(100 * time.Millisecond); took != 10*time.Second || p.asked != 3 || !errors.Is(err, context.DeadlineExceeded) {
			t.Errorf("the read ended after %v and %d tries with %v, want 10 seconds, three and the time-out", took, p.asked, err)
		}
	})
}

type slowClient struct {
	onePass
	sonarrItemClient
}

// TestListsThatContradictEachOtherAreAskedForAgain: an import between the reads of a series'
// two lists leaves an episode on a file the file list does not have. Both are read again,
// and after the third time they are taken as they are, with a line for it.
func TestListsThatContradictEachOtherAreAskedForAgain(t *testing.T) {
	const unplaced = "sonarr episode list marks a file it does not place; this series' upgrade sizes are unknown"
	routes := map[string]arrAnswer{
		"GET /api/v3/series": ok200("[" + series7V4 + "]"), "GET /api/v3/tag": ok200("[]"), "GET /api/v3/series/7": ok200(series7V4),
		"GET /api/v3/episodefile?seriesId=7": ok200(files7V4), "GET /api/v3/episode?seriesId=7": ok200(episodes7V4),
	}
	before := maps.Clone(routes)
	before["GET /api/v3/episodefile?seriesId=7"] = ok200("[]")
	reads := map[string]func(w *Walker) (library.Item, error){
		"the walk of the library": func(w *Walker) (library.Item, error) {
			snap, err := w.Walk(t.Context())
			return snap.Items[0], err
		},
		"the titles of one entry": func(w *Walker) (library.Item, error) {
			r := w.WalkItems(t.Context(), []ItemRef{{Arr: library.ArrSonarr, ID: 7}})[0]
			return r.Item, r.Err
		},
		"a title a person opens": func(w *Walker) (library.Item, error) {
			it, found, err := w.ReadItem(t.Context(), ItemRef{Arr: library.ArrSonarr, ID: 7}, readDeadline)
			if !found {
				t.Error("the title is not found")
			}
			return it, err
		},
	}
	for name, read := range reads {
		for torn, whole := range map[int]bool{1: true, 2: true, 3: false} {
			t.Run(fmt.Sprintf("%s, %d times", name, torn), func(t *testing.T) {
				old, now, asked := sonarr4Fake(before), sonarr4Fake(routes), 0
				client, err := sonarr.New(serve(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					if strings.Contains(r.URL.Path, "episodefile") {
						asked++
					}
					if asked <= torn {
						old.ServeHTTP(w, r)
						return
					}
					now.ServeHTTP(w, r)
				})), masked.NewSecret("test-key"), sonarr.WithMaxAttempts(1))
				if err != nil {
					t.Fatal(err)
				}
				t.Cleanup(client.Close)
				logger, rec := capture.New()
				it, err := read(NewWalker(&Config{Sonarr: FromSonarr(client, testBinding()), Logger: logger}))
				if err != nil || it.HasFile != whole || (rec.CountExact(unplaced) == 0) != whole || asked != min(torn+1, 3) {
					t.Errorf("the item = %+v, %v after %d reads and %d lines; want its file: %t after %d", it, err, asked, rec.CountExact(unplaced), whole, min(torn+1, 3))
				}
			})
		}
	}
}
