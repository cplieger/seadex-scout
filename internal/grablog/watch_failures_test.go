package grablog_test

import (
	"fmt"
	"log/slog"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/cplieger/bolttable"
	"github.com/cplieger/go/slogx/capture"
	"github.com/cplieger/seadex-scout/internal/arrwalk"
	"github.com/cplieger/seadex-scout/internal/arrwatch"
	"github.com/cplieger/seadex-scout/internal/degradation"
	"github.com/cplieger/seadex-scout/internal/grablog"
	"github.com/cplieger/seadex-scout/internal/healthstate"
	"github.com/cplieger/seadex-scout/internal/store"
)

var (
	sonarrWatch = healthstate.ComponentID(healthstate.KindArrWatch, "sonarr")
	radarrWatch = healthstate.ComponentID(healthstate.KindArrWatch, "radarr")
	credentials = healthstate.ComponentID(healthstate.KindCredentials, "")
)

// tickN makes a's tick n, at watchStart plus n ticks, the clock's time as
// it starts.
func (f *fixture) tickN(t *testing.T, a *arrFake, n int) time.Time {
	t.Helper()
	at := watchStart.Add(time.Duration(n) * arrwatch.Interval)
	f.advance(at.Sub(f.clock()))
	f.tickAt(t, a, at)
	return at
}

func (f *fixture) condition(t *testing.T, id string) healthstate.Condition {
	t.Helper()
	var c healthstate.Condition
	var found bool
	f.view(func(r *bolttable.ReadTx) (err error) { c, found, err = f.health.Condition(r, id); return err })
	if !found {
		t.Fatalf("component %s has no condition", id)
	}
	return c
}

func (f *fixture) episodes(t *testing.T, id string) []healthstate.Episode {
	t.Helper()
	var eps []healthstate.Episode
	f.view(func(r *bolttable.ReadTx) (err error) { eps, err = f.health.Episodes(r, id); return err })
	return eps
}

func wantHealth(t *testing.T, c *healthstate.Condition, want healthstate.State) {
	t.Helper()
	if c.Verdict.State != want {
		t.Fatalf("%s is %s (%+v), want %s", c.ID, c.Verdict.State, c.Verdict, want)
	}
}

// wantWatchFailing checks c is the arr watch's Degraded condition since
// failingSince with a failure of code.
func wantWatchFailing(t *testing.T, c *healthstate.Condition, failingSince time.Time, code arrwalk.FailureCode) {
	t.Helper()
	want := healthstate.Verdict{State: healthstate.Degraded, Reason: "watch_failed", Condition: degradation.ArrWatchFailing}
	if c.Verdict != want {
		t.Errorf("%s verdict = %+v, want %+v", c.ID, c.Verdict, want)
	}
	if !c.Since.Equal(failingSince) {
		t.Errorf("%s since = %s, want failing_since %s", c.ID, c.Since, failingSince)
	}
	if c.Failure.Code != code {
		t.Errorf("%s failure = %+v, want %s", c.ID, c.Failure, code)
	}
}

// testWatchComponent drives the arr watch's component and its Credentials
// half through failing reads of the arr fakes on the fake clock.
func testWatchComponent(t *testing.T) {
	t.Run("the 8th failed tick in a row turns it Degraded", func(t *testing.T) {
		f, a := watchFixture(t, sonarr4Wire, watchStart)
		a.fail(queueRead, readFailure{status: http.StatusServiceUnavailable, first: func() { f.advance(10 * time.Second) }})
		failingSince := f.tickN(t, a, 1)
		a.clear()
		a.down()
		for n := 2; n <= 7; n++ {
			f.tickN(t, a, n)
			c := f.condition(t, sonarrWatch)
			wantHealth(t, &c, healthstate.OK)
		}
		f.tickN(t, a, 8)
		c := f.condition(t, sonarrWatch)
		wantWatchFailing(t, &c, failingSince, arrwalk.FailureUnreachable)
		if c.Failure.Cause != "refused" {
			t.Errorf("failure cause = %q, want refused", c.Failure.Cause)
		}
		eps := f.episodes(t, sonarrWatch)
		if len(eps) != 1 || !eps[0].Started.Equal(failingSince) || !eps[0].Ended.IsZero() || eps[0].Failure.Code != arrwalk.FailureUnreachable {
			t.Fatalf("episodes = %+v, want one open since %s with arr_unreachable", eps, failingSince)
		}
		f.view(func(r *bolttable.ReadTx) error {
			if _, found, err := f.health.Condition(r, healthstate.ComponentID(healthstate.KindArr, "sonarr")); found || err != nil {
				t.Errorf("the watch wrote Sonarr's own component (found %v, %v)", found, err)
			}
			return nil
		})

		a.up(t)
		good := f.tickN(t, a, 9)
		c = f.condition(t, sonarrWatch)
		wantHealth(t, &c, healthstate.OK)
		if eps := f.episodes(t, sonarrWatch); len(eps) != 1 || !eps[0].Ended.Equal(good) {
			t.Errorf("episodes = %+v, want the one ended at the good tick %s", eps, good)
		}
	})

	t.Run("a new message of one class rewrites nothing, a 401 rewrites it once", func(t *testing.T) {
		f, a := watchFixture(t, sonarr4Wire, watchStart)
		var failingSince time.Time
		for n := 1; n <= 8; n++ {
			a.fail(queueRead, readFailure{status: http.StatusInternalServerError, message: fmt.Sprintf("database is locked (%d)", n)})
			if at := f.tickN(t, a, n); n == 1 {
				failingSince = at
			}
		}
		eighth := f.condition(t, sonarrWatch)
		wantWatchFailing(t, &eighth, failingSince, arrwalk.FailureStatus)
		for n := 9; n <= 10; n++ {
			a.fail(queueRead, readFailure{status: http.StatusInternalServerError, message: fmt.Sprintf("database is locked (%d)", n)})
			f.tickN(t, a, n)
			if c := f.condition(t, sonarrWatch); c != eighth {
				t.Errorf("tick %d rewrote the condition to %+v, want %+v", n, c, eighth)
			}
		}
		a.fail(queueRead, readFailure{status: http.StatusUnauthorized, message: "unauthorized"})
		f.tickN(t, a, 11)
		rejected := f.condition(t, sonarrWatch)
		wantWatchFailing(t, &rejected, failingSince, arrwalk.FailureUnauthorized)
		a.fail(queueRead, readFailure{status: http.StatusUnauthorized, message: "unauthorized again"})
		f.tickN(t, a, 12)
		if c := f.condition(t, sonarrWatch); c != rejected {
			t.Errorf("a second 401 rewrote the condition to %+v, want %+v", c, rejected)
		}
	})

	t.Run("a 401 writes no key verdict", func(t *testing.T) {
		f, a := watchFixture(t, sonarr4Wire, watchStart)
		a.fail(queueRead, readFailure{status: http.StatusUnauthorized})
		f.tickN(t, a, 1)
		var found bool
		f.view(func(r *bolttable.ReadTx) (err error) { _, found, err = f.health.Condition(r, credentials); return err })
		if found {
			t.Error("a refused tick wrote the credentials component, want the arr's gate alone to judge the key")
		}
	})

	t.Run("a restart keeps failing_since", func(t *testing.T) {
		f, a := watchFixture(t, sonarr4Wire, watchStart)
		a.down()
		failingSince := f.tickN(t, a, 1)
		for n := 2; n <= 5; n++ {
			f.tickN(t, a, n)
		}
		f.restart(false)
		for n := 6; n <= 7; n++ {
			f.tickN(t, a, n)
			c := f.condition(t, sonarrWatch)
			wantHealth(t, &c, healthstate.OK)
		}
		f.tickN(t, a, 8)
		c := f.condition(t, sonarrWatch)
		wantWatchFailing(t, &c, failingSince, arrwalk.FailureUnreachable)
	})

	t.Run("each arr's watch and walk fail apart", func(t *testing.T) {
		f, s := watchFixture(t, sonarr4Wire, watchStart)
		r := newArrFake(t, radarrWire)
		f.tickAt(t, r, watchStart)
		walk := arrwalk.ArrFailure{Code: arrwalk.FailureUnreachable, Cause: "timeout"}
		err := f.st.Write(t.Context(), opTick, func(tx *store.Tx) error {
			_, err := f.health.ObserveArr(tx, "sonarr", healthstate.ArrFacts{Configured: true, Walk: healthstate.WalkFailed}, &walk, watchStart)
			return err
		})
		if err != nil {
			t.Fatal(err)
		}
		walkCond := f.condition(t, healthstate.ComponentID(healthstate.KindArr, "sonarr"))
		s.down()
		r.down()
		var failingSince time.Time
		for n := 1; n <= 8; n++ {
			if at := f.tickN(t, s, n); n == 1 {
				failingSince = at
			}
			f.tickAt(t, r, f.clock())
		}
		for _, id := range []string{sonarrWatch, radarrWatch} {
			c := f.condition(t, id)
			wantWatchFailing(t, &c, failingSince, arrwalk.FailureUnreachable)
			if eps := f.episodes(t, id); len(eps) != 1 || !eps[0].Ended.IsZero() {
				t.Errorf("%s episodes = %+v, want one open", id, eps)
			}
		}
		if c := f.condition(t, walkCond.ID); c != walkCond {
			t.Errorf("the watch changed Sonarr's own condition to %+v, want %+v", c, walkCond)
		}
		if eps := f.episodes(t, walkCond.ID); len(eps) != 1 || eps[0].Reason != "walk_failed" {
			t.Errorf("Sonarr's own episodes = %+v, want its walk's one", eps)
		}
	})

	t.Run("a failed read logs its class and none of the arr's words", func(t *testing.T) {
		rec := capture.Default(t)
		f, a := watchFixture(t, sonarr4Wire, watchStart)
		const sentinel = "s3ntinel-7f3a"
		a.fail(queueRead, readFailure{status: http.StatusInternalServerError, message: "upstream https://tracker.example/" + sentinel + " failed"})
		f.tickN(t, a, 1)
		var logged bool
		for _, r := range rec.Records() {
			attrs := map[string]slog.Value{}
			text := r.Message
			r.Attrs(func(at slog.Attr) bool {
				attrs[at.Key] = at.Value
				text += " " + at.Value.String()
				return true
			})
			if strings.Contains(text, sentinel) || strings.Contains(text, "https://") {
				t.Errorf("a log line holds the arr's words: %q", text)
			}
			if r.Message == "arr status reads failing" {
				logged = true
				if attrs["arr"].String() != "sonarr" || attrs["class"].String() != string(arrwalk.FailureStatus) || attrs["status"].Int64() != http.StatusInternalServerError {
					t.Errorf("failing line attributes = %v, want arr sonarr, class arr_status, status 500", attrs)
				}
			}
		}
		if !logged {
			t.Error("no line says the arr's status reads are failing")
		}
	})

	t.Run("each read's failure fails the tick", func(t *testing.T) {
		for _, read := range []string{queueRead, historyRead, commandsRead} {
			t.Run(strings.TrimPrefix(read, "/"), func(t *testing.T) {
				f, a := watchFixture(t, sonarr4Wire, watchStart)
				a.fail(read, readFailure{status: http.StatusBadGateway})
				a.set([]download{{id: "F1", state: "downloading", episodes: []int{1}}}, grabbed(1, watchStart.Add(30*time.Second), "F1", 1))
				var failingSince time.Time
				for n := 1; n <= 8; n++ {
					if at := f.tickN(t, a, n); n == 1 {
						failingSince = at
					}
				}
				c := f.condition(t, sonarrWatch)
				wantWatchFailing(t, &c, failingSince, arrwalk.FailureStatus)
				if recs := f.byDownload("F1"); len(recs) != 0 {
					t.Errorf("failed ticks wrote records %+v, want none (G11)", recs)
				}
			})
		}
	})
}

// testCorruptOnWatch plants two undecodable Sonarr records, a download in
// progress and a web UI attempt awaiting its history grab, and drives the
// watch over them: one bad record never stops the others.
func testCorruptOnWatch(t *testing.T) {
	rec := capture.Default(t)
	f, a := watchFixture(t, sonarr4Wire, watchStart)
	const attemptGUID = "https://nyaa.si/view/A1"
	attempt := f.apply(corruptRequest(sonarr1, attemptGUID))
	f.apply(accepted(attempt))
	at := watchStart.Add(30 * time.Second)
	bad := grabbed(1, at, "X1", 1)
	bad.title = corruptTitle
	a.set([]download{{id: "X1", state: "downloading", episodes: []int{1}}, {id: "X2", state: "downloading", episodes: []int{2}}},
		bad, grabbed(2, at, "X2", 2))
	f.tickN(t, a, 1)
	download := f.only(t, "X1").ID
	f.corrupt()

	a.add(
		entry{id: 3, date: at.Add(time.Minute), event: "grabbed", download: "X1", guid: "https://nyaa.si/view/other", episode: 1},
		entry{id: 4, date: at.Add(time.Minute), event: "grabbed", download: "X9", guid: attemptGUID, episode: 1, source: "InteractiveSearch"},
		importedEntry(5, at.Add(time.Minute), "X2", 2),
	)
	a.list()
	f.tickN(t, a, 2)
	f.tickN(t, a, 3)

	if recs := f.byDownload("X1"); len(recs) != 0 {
		t.Errorf("a history grab of the corrupt download's id wrote %+v, want no record", recs)
	}
	if recs := f.byDownload("X9"); len(recs) != 0 {
		t.Errorf("a history grab of the corrupt attempt's guid wrote %+v, want no record", recs)
	}
	ended := f.only(t, "X2")
	wantRecordState(t, &ended, grablog.Imported)
	named := map[uint64]int{}
	for _, r := range rec.Records() {
		if r.Message != corruptLine {
			continue
		}
		r.Attrs(func(at slog.Attr) bool {
			if at.Key == "record" {
				named[at.Value.Uint64()]++
			}
			return true
		})
	}
	if len(named) != 2 || named[download] != 1 || named[attempt] != 1 {
		t.Errorf("%q lines by record over a restart and two ticks = %v, want one each for %d and %d", corruptLine, named, download, attempt)
	}
}
