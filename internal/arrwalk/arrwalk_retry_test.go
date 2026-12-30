package arrwalk

import (
	"context"
	"errors"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"slices"
	"testing"
	"testing/synctest"
	"time"

	"github.com/cplieger/arrapi/v4"
	"github.com/cplieger/arrapi/v4/radarr"
	"github.com/cplieger/arrapi/v4/sonarr"
	"github.com/cplieger/go/core/masked"
	"github.com/cplieger/go/core/slogx/capture"
)

const retryMsg = "library walk failed; retrying"

// pinError is the error the real Sonarr client's Pin returns from url on one
// attempt, so a failure carries the chain production classifies.
func pinError(t *testing.T, url string) error {
	t.Helper()
	c, err := sonarr.New(url, masked.NewSecret("test-key"), sonarr.WithMaxAttempts(1))
	if err != nil {
		t.Fatalf("sonarr.New: %v", err)
	}
	defer c.Close()
	if _, err := c.Pin(t.Context()); err != nil {
		return err
	}
	t.Fatalf("Pin(%s) answered, want an error", url)
	return nil
}

// refusedError is Pin's error against a port nothing listens on.
func refusedError(t *testing.T) error {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	addr := l.Addr().String()
	if err := l.Close(); err != nil {
		t.Fatalf("close: %v", err)
	}
	return pinError(t, "http://"+addr)
}

// statusError is Pin's error against a server answering code.
func statusError(t *testing.T, code int) error {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(code) }))
	defer srv.Close()
	return pinError(t, srv.URL)
}

// pinAnswer is one Pin's answer: err when set, else pass.
type pinAnswer struct {
	pass SonarrPass
	err  error
}

// scriptedSonarr answers the n-th Pin with pins[n], and with its last entry
// once the script ends, and records when each Pin came.
type scriptedSonarr struct {
	pins []pinAnswer
	at   []time.Time
}

func (s *scriptedSonarr) Pin(context.Context) (SonarrPass, error) {
	s.at = append(s.at, time.Now())
	a := s.pins[min(len(s.at), len(s.pins))-1]
	return a.pass, a.err
}

// scriptedRadarr fails the n-th Movies read with errs[n] while the script
// lasts, then answers as radarr.
type scriptedRadarr struct {
	*fakeRadarr
	errs []error
	at   []time.Time
}

func (r *scriptedRadarr) Movies(ctx context.Context) ([]radarr.Movie, error) {
	r.at = append(r.at, time.Now())
	if n := len(r.at); n <= len(r.errs) {
		return nil, r.errs[n-1]
	}
	return r.fakeRadarr.Movies(ctx)
}

func frierenPass(epErr error) *fakeSonarr {
	f := &fakeSonarr{
		series: []sonarr.Series{{ID: 1, Title: "Frieren", IDs: sonarr.ExternalIDs{TVDB: 424536}}},
		files:  map[int][]sonarr.EpisodeFile{1: {epFile(1, "Erai-raws")}},
	}
	if epErr != nil {
		f.epErr = map[int]error{1: epErr}
	}
	return f
}

// sixSeries is a pass of six kept series whose episode-file reads fail with
// errs in turn, from the second series on.
func sixSeries(errs ...error) *fakeSonarr {
	f := &fakeSonarr{files: map[int][]sonarr.EpisodeFile{}, epErr: map[int]error{}}
	for id := 1; id <= 6; id++ {
		f.series = append(f.series, sonarr.Series{ID: id, Title: "Show", IDs: sonarr.ExternalIDs{TVDB: 9000 + id}})
		f.files[id] = []sonarr.EpisodeFile{epFile(1, "Grp")}
	}
	for i, err := range errs {
		f.epErr[i+2] = err
	}
	return f
}

func movieRadarr(errs ...error) *scriptedRadarr {
	movie := radarr.Movie{ID: 10, Title: "Movie", HasFile: true, File: &radarr.MovieFile{ReleaseGroup: "Grp"}}
	return &scriptedRadarr{fakeRadarr: &fakeRadarr{movies: []radarr.Movie{movie}}, errs: errs}
}

// TestWalkWithRetriesReadsAFailedSideAgain pins the retry: a side that fails on
// a refused connection, a retryable status, an episode-file fan-out whose
// lasting failures alone would let it publish, or a Sonarr that answered as
// another version is read again after 15s, 30s, 1m, 2m and 4m, a schedule both
// sides share; a credential or path refusal is not read again.
func TestWalkWithRetriesReadsAFailedSideAgain(t *testing.T) {
	refused := refusedError(t)
	unavailable := statusError(t, http.StatusServiceUnavailable)
	unauthorized := statusError(t, http.StatusUnauthorized)
	notFound := statusError(t, http.StatusNotFound)
	changed := &arrapi.ServerChangedError{From: "4.0.20.3014", To: "5.0.0.2701"}
	boom := errors.New("episode file read failed")
	ok := pinAnswer{pass: frierenPass(nil)}
	cases := []struct {
		name    string
		sonarr  []pinAnswer
		radarr  []error
		wantErr bool
		waits   []string
		arrs    []string
		// pins and radarrAt are when each Pin and each Radarr read came,
		// from the walk's start.
		pins     []time.Duration
		radarrAt []time.Duration
	}{
		{
			name:   "sonarr refuses twice",
			sonarr: []pinAnswer{{err: refused}, {err: refused}, ok},
			waits:  []string{"15s", "30s"}, arrs: []string{ArrSonarr, ArrSonarr},
			pins: []time.Duration{0, 15 * time.Second, 45 * time.Second},
		},
		{
			name:   "radarr refuses after sonarr reads",
			sonarr: []pinAnswer{ok}, radarr: []error{refused, refused},
			waits: []string{"15s", "30s"}, arrs: []string{ArrRadarr, ArrRadarr},
			pins: []time.Duration{0}, radarrAt: []time.Duration{0, 15 * time.Second, 45 * time.Second},
		},
		{
			name:   "both sides share one schedule",
			sonarr: []pinAnswer{{err: refused}, ok}, radarr: []error{refused, refused},
			waits: []string{"15s", "30s", "1m0s"}, arrs: []string{ArrSonarr, ArrRadarr, ArrRadarr},
			pins: []time.Duration{0, 15 * time.Second}, radarrAt: []time.Duration{15 * time.Second, 45 * time.Second, 105 * time.Second},
		},
		{
			name:   "a retryable status",
			sonarr: []pinAnswer{{err: unavailable}, ok},
			waits:  []string{"15s"}, arrs: []string{ArrSonarr},
			pins: []time.Duration{0, 15 * time.Second},
		},
		{
			name:    "refused through every wait",
			sonarr:  []pinAnswer{{err: refused}},
			wantErr: true,
			waits:   []string{"15s", "30s", "1m0s", "2m0s", "4m0s"},
			arrs:    []string{ArrSonarr, ArrSonarr, ArrSonarr, ArrSonarr, ArrSonarr},
			pins:    []time.Duration{0, 15 * time.Second, 45 * time.Second, 105 * time.Second, 225 * time.Second, 465 * time.Second},
		},
		{
			name:    "a refused key",
			sonarr:  []pinAnswer{{err: unauthorized}, ok},
			wantErr: true, pins: []time.Duration{0},
		},
		{
			name:    "a missing path",
			sonarr:  []pinAnswer{{err: notFound}, ok},
			wantErr: true, pins: []time.Duration{0},
		},
		{
			name:   "episode reads refused during the walk",
			sonarr: []pinAnswer{{pass: frierenPass(refused)}, ok},
			waits:  []string{"15s"}, arrs: []string{ArrSonarr},
			pins: []time.Duration{0, 15 * time.Second},
		},
		{
			name:   "the failure budget trips on refused episode reads",
			sonarr: []pinAnswer{{pass: sixSeries(refused, refused, refused, refused, refused)}, ok},
			waits:  []string{"15s"}, arrs: []string{ArrSonarr},
			pins: []time.Duration{0, 15 * time.Second},
		},
		{
			name:   "the lasting reads alone would let the walk publish",
			sonarr: []pinAnswer{{pass: sixSeries(notFound, refused, refused, refused, refused)}, ok},
			waits:  []string{"15s"}, arrs: []string{ArrSonarr},
			pins: []time.Duration{0, 15 * time.Second},
		},
		{
			name:    "the lasting reads alone stop the walk",
			sonarr:  []pinAnswer{{pass: sixSeries(notFound, notFound, notFound, notFound, notFound)}, ok},
			wantErr: true, pins: []time.Duration{0},
		},
		{
			name: "another sonarr version as the failure budget trips",
			sonarr: []pinAnswer{
				{pass: lateVersionChange{fakeSonarr: sixSeries(boom, boom, boom, boom, boom), late: 1, started: make(chan struct{})}}, ok,
			},
			waits: []string{"15s"}, arrs: []string{ArrSonarr},
			pins: []time.Duration{0, 15 * time.Second},
		},
		{
			name:    "an episode read refused for another reason",
			sonarr:  []pinAnswer{{pass: frierenPass(notFound)}, ok},
			wantErr: true, pins: []time.Duration{0},
		},
		{
			name:   "another sonarr version during the walk",
			sonarr: []pinAnswer{{pass: frierenPass(changed)}, ok},
			waits:  []string{"15s"}, arrs: []string{ArrSonarr},
			pins: []time.Duration{0, 15 * time.Second},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				logger, recorder := capture.New()
				son := &scriptedSonarr{pins: tc.sonarr}
				cfg := &Config{Sonarr: son, Logger: logger}
				var rad *scriptedRadarr
				if tc.radarr != nil {
					rad = movieRadarr(tc.radarr...)
					cfg.Radarr = rad
				}
				start := time.Now()

				snap, _, err := NewWalker(cfg).WalkWithRetries(t.Context())

				if (err != nil) != tc.wantErr {
					t.Fatalf("WalkWithRetries error = %v, want error %t", err, tc.wantErr)
				}
				wantItems := 1
				if cfg.Radarr != nil {
					wantItems = 2
				}
				if !tc.wantErr && len(snap.Items) != wantItems {
					t.Errorf("items = %d, want %d", len(snap.Items), wantItems)
				}
				if slices.ContainsFunc(snap.Items, func(it Item) bool { return it.Failed }) {
					t.Errorf("items %+v, want none a failed placeholder", snap.Items)
				}
				if got := since(start, son.at); !slices.Equal(got, tc.pins) {
					t.Errorf("Pins came at %v, want %v", got, tc.pins)
				}
				if rad != nil {
					if got := since(start, rad.at); !slices.Equal(got, tc.radarrAt) {
						t.Errorf("Radarr reads came at %v, want %v", got, tc.radarrAt)
					}
				}
				if got := recorder.AttrValuesExact(retryMsg, "retry_in"); !slices.Equal(got, tc.waits) {
					t.Errorf("%q retry_in = %v, want %v", retryMsg, got, tc.waits)
				}
				if got := recorder.AttrValuesExact(retryMsg, "arr"); !slices.Equal(got, tc.arrs) {
					t.Errorf("%q arr = %v, want %v", retryMsg, got, tc.arrs)
				}
				if got := recorder.AttrValuesExact(retryMsg, "error"); len(got) != len(tc.waits) || slices.Contains(got, "") {
					t.Errorf("%q error = %q, want one per retry, none empty", retryMsg, got)
				}
				if got := recorder.AttrValuesExact(retryMsg, "cause"); len(got) != len(tc.waits) || slices.Contains(got, "") {
					t.Errorf("%q cause = %q, want one per retry, none empty", retryMsg, got)
				}
				if n := recorder.CountLevel(slog.LevelWarn, retryMsg); n != len(tc.waits) {
					t.Errorf("%q WARN lines = %d, want %d", retryMsg, n, len(tc.waits))
				}
			})
		})
	}
}

func since(start time.Time, at []time.Time) []time.Duration {
	out := make([]time.Duration, 0, len(at))
	for _, t := range at {
		out = append(out, t.Sub(start))
	}
	return out
}

// TestWalkReadsEachSideOnce pins that Walk, the one-read form the report and an
// outside scheduler's pass take, never reads a refused side again.
func TestWalkReadsEachSideOnce(t *testing.T) {
	logger, recorder := capture.New()
	son := &scriptedSonarr{pins: []pinAnswer{{err: refusedError(t)}, {pass: frierenPass(nil)}}}

	_, _, err := NewWalker(&Config{Sonarr: son, Logger: logger}).Walk(t.Context())

	if err == nil {
		t.Fatal("Walk error = nil, want the refusal")
	}
	if len(son.at) != 1 {
		t.Errorf("Pins = %d, want 1", len(son.at))
	}
	if n := recorder.CountExact(retryMsg); n != 0 {
		t.Errorf("%q lines = %d, want 0", retryMsg, n)
	}
}

// TestARetriedWalkKeepsTheOrdersItsListsShowed pins that a read again cannot
// drop a non-aired order an earlier list of the walk showed: the feed must not
// label that series by its aired order while the walk failed after the list,
// and a clean later list that shows the series aired does not release it in
// the same walk.
func TestARetriedWalkKeepsTheOrdersItsListsShowed(t *testing.T) {
	refused := refusedError(t)
	dvd := &fakeSonarr{
		series:    []sonarr.Series{{ID: 1, Title: "Frieren", IDs: sonarr.ExternalIDs{TVDB: 77}, Order: sonarr.Order{Type: "dvd", Name: "DVD Order"}}},
		epErr:     map[int]error{1: refused},
		rawOrders: true,
	}
	for _, tc := range []struct {
		name      string
		after     pinAnswer
		wantErr   bool
		wantAired []int
	}{
		{name: "the later reads fail", after: pinAnswer{err: refused}, wantErr: true},
		{name: "a later list shows the series aired", after: pinAnswer{pass: frierenPassWithTVDB(77)}, wantAired: []int{77}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				son := &scriptedSonarr{pins: []pinAnswer{{pass: dvd}, tc.after}}

				_, orders, err := NewWalker(&Config{Sonarr: son, Logger: discardLogger()}).WalkWithRetries(t.Context())

				if (err != nil) != tc.wantErr {
					t.Fatalf("WalkWithRetries error = %v, want error %t", err, tc.wantErr)
				}
				if !slices.Equal(orders.NonAired, []int{77}) {
					t.Errorf("orders.NonAired = %v, want [77]", orders.NonAired)
				}
				if !slices.Equal(orders.Aired, tc.wantAired) {
					t.Errorf("orders.Aired = %v, want %v", orders.Aired, tc.wantAired)
				}
				if got := orders.Released(nil); !slices.Equal(got, []int{77}) {
					t.Errorf("orders.Released(nil) = %v, want [77]", got)
				}
			})
		})
	}
}

func frierenPassWithTVDB(tvdb int) *fakeSonarr {
	f := frierenPass(nil)
	f.series[0].IDs.TVDB = tvdb
	return f
}

// TestWalkWithRetriesStopsWaitingAtShutdown pins that the wait before a read
// again ends with the context and returns the failure it waited on.
func TestWalkWithRetriesStopsWaitingAtShutdown(t *testing.T) {
	refused := refusedError(t)
	synctest.Test(t, func(t *testing.T) {
		son := &scriptedSonarr{pins: []pinAnswer{{err: refused}}}
		ctx, cancel := context.WithCancel(t.Context())
		start := time.Now()
		done := make(chan error)
		go func() {
			_, _, err := NewWalker(&Config{Sonarr: son, Logger: discardLogger()}).WalkWithRetries(ctx)
			done <- err
		}()
		synctest.Wait()
		cancel()

		if err := <-done; WalkErrArr(err) != ArrSonarr {
			t.Errorf("WalkWithRetries error = %v, want the Sonarr refusal", err)
		}
		if got := time.Since(start); got != 0 {
			t.Errorf("the walk waited %s after the shutdown, want 0", got)
		}
		if len(son.at) != 1 {
			t.Errorf("Pins = %d, want 1", len(son.at))
		}
	})
}
