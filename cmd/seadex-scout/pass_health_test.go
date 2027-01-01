package main

import (
	"context"
	"log/slog"
	"maps"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/cplieger/go/core/slogx/capture"
	"github.com/cplieger/go/health/v2"
	"github.com/cplieger/seadex-scout/internal/arrwalk"
	"github.com/cplieger/seadex-scout/internal/degradation"
	"github.com/cplieger/seadex-scout/internal/healthstate"
	"github.com/cplieger/seadex-scout/internal/library"
	"github.com/cplieger/seadex-scout/internal/passes"
	"github.com/cplieger/seadex-scout/internal/scout"
	"github.com/cplieger/seadex-scout/internal/settings"
	"github.com/cplieger/seadex-scout/internal/store"
	"github.com/cplieger/seadex-scout/internal/view"
)

// runExecuted runs one pass of kind through an executor over p, as the
// daemon does, and returns its run row.
func (p *passHarness) runExecuted(t *testing.T, kind passes.Kind) passes.Record {
	t.Helper()
	return p.runExecutedOn(t, passes.NewCadenceSource(passes.Scheduled(time.Hour), time.Time{}), kind)
}

// runExecutedOn is runExecuted with an executor on cadence.
func (p *passHarness) runExecutedOn(t *testing.T, cadence *passes.CadenceSource, kind passes.Kind) passes.Record {
	t.Helper()
	ex := newPassExecutor(p.c, cadence, nil)
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan struct{})
	go func() {
		defer close(done)
		ex.Run(ctx)
	}()
	defer func() {
		cancel()
		ex.Close()
		<-done
	}()
	ticket, err := ex.Submit(passes.Request{Kind: kind, Source: passes.SourceUI})
	if err != nil {
		t.Fatalf("Submit(%s) = %v", kind, err)
	}
	answer(t, ticket)
	rec := p.runByID(t, p.latest(t).FinishedRun)
	if rec.Kind != kind || rec.At.IsZero() {
		t.Fatalf("the newest finished run = %+v, want the %s pass", rec, kind)
	}
	return rec
}

// condition reads component id's condition through healthstate, at the
// harness's time.
func (p *passHarness) condition(t *testing.T, id string) (c healthstate.Condition) {
	t.Helper()
	p.read(t, func(r *store.ReadTx) (err error) {
		c, _, err = p.c.schema.health.Condition(r, id, p.clock.now())
		return err
	})
	return c
}

// TestPublishStoresHealthAndTheFinish runs full checks over a Sonarr that
// lists a series and a Radarr that lists nothing (an empty list is
// Degraded, Failing as library-walk-empty at the second consecutive full
// check), with a restart between them so the streak can only come from the
// health rows. The log tells of radarr in
// the first run's own finish, and of the condition once the second has ended.
func TestPublishStoresHealthAndTheFinish(t *testing.T) {
	log := capture.Default(t)
	wantTold := func(msg capture.Message, run uint64) {
		t.Helper()
		for i, id := range log.AttrValuesExact(msg, "component") {
			if id == "arr:radarr" && log.AttrValuesExact(msg, "run_id")[i] == strconv.FormatUint(run, 10) {
				return
			}
		}
		t.Errorf("no %q line names arr:radarr and run %d: %v", msg, run, log.Messages())
	}
	up := newUpstreamFakes(t)
	p := newPassHarness(t, up, harnessOptions{})
	f := libraryFixture{entries: map[int]int64{1: gib}, copies: []fixtureCopy{{ID: 1, Group: bestGroup, Size: gib}}}
	f.serve(t, up, p.clock.now())

	run := p.runExecuted(t, passes.KindFull)
	if run.Result != passes.ResultDegraded || len(run.Skipped) != 1 || run.Skipped[0].Arr != "radarr" || run.Skipped[0].Reason != "walk_empty" {
		t.Errorf("first run = result %q, skipped %+v; want degraded with radarr skipped walk_empty", run.Result, run.Skipped)
	}
	want := map[string]healthstate.Verdict{
		"arr:sonarr": {State: healthstate.OK},
		"arr:radarr": {State: healthstate.Degraded, Reason: "walk_empty"},
		"seadex":     {State: healthstate.OK},
		"anilist":    {State: healthstate.OK},
		"mapping":    {State: healthstate.OK},
		"scout":      {State: healthstate.Degraded, Reason: "pass_degraded"},
	}
	for id, v := range want {
		t.Run("first "+id, func(t *testing.T) {
			if got := p.condition(t, id).Verdict; got != v {
				t.Errorf("%s = %+v, want %+v", id, got, v)
			}
		})
	}
	wantTold("component.health.degraded", run.ID)

	p.reopen(t, harnessOptions{})
	p.runExecuted(t, passes.KindFull)
	got := p.condition(t, "arr:radarr").Verdict
	if wantV := (healthstate.Verdict{State: healthstate.Failing, Reason: "walk_empty", Condition: degradation.LibraryWalkEmpty}); got != wantV {
		t.Errorf("radarr after the second empty list = %+v, want %+v", got, wantV)
	}
	p.c.tell(t.Context())
	if !log.HasAttr("condition.state.began", "code", "library_walk_empty") || !log.HasAttr("condition.state.began", "id", "radarr") {
		t.Errorf("no line tells of library_walk_empty for radarr: %v", log.Messages())
	}
	if got := p.condition(t, "arr:sonarr").Verdict.State; got != healthstate.OK {
		t.Errorf("sonarr = %q, want ok", got)
	}
}

// TestComposedDeadlineBeforeAnyPass pins the composition's order: the reads
// compose builds answer bootstrap's deadline_at from the stored runs
// before the daemon runs any pass, so a read served from the listener's
// start carries it.
func TestComposedDeadlineBeforeAnyPass(t *testing.T) {
	t.Parallel()
	up := newUpstreamFakes(t)
	p := newPassHarness(t, up, harnessOptions{})
	f := libraryFixture{entries: map[int]int64{1: gib}, copies: []fixtureCopy{{ID: 1, Group: bestGroup, Size: gib}}}
	f.serve(t, up, p.clock.now())
	p.runExecuted(t, passes.KindFull)
	p.reopen(t, harnessOptions{})

	l := p.latest(t)
	if l.Finished.IsZero() {
		t.Fatal("no finished run is stored, want the full check")
	}
	if p.c.reads.Deadline == nil {
		t.Fatal("compose's reads have no deadline")
	}
	if got := p.c.reads.Deadline(&l); !got.After(l.Finished) {
		t.Errorf("deadline_at before any pass = %v, want after the stored finish %v", got, l.Finished)
	}
}

// TestFirstPassAfterAStart reopens a store after an executed full check and
// reads the start's choice of pass: a quick check on the same build, and a
// re-evaluate when the last publish was another build's, which fetches
// nothing. TestRestoreNotice has the full check after a restore.
func TestFirstPassAfterAStart(t *testing.T) {
	t.Parallel()
	up := newUpstreamFakes(t)
	p := newPassHarness(t, up, harnessOptions{})
	f := skipFixture()
	f.serve(t, up, p.clock.now())
	p.runExecuted(t, passes.KindFull)

	first := func(t *testing.T, o harnessOptions) passes.Kind {
		t.Helper()
		o.noSeed = true // a save of the connections since asks for a full check
		p.reopen(t, o)
		return p.c.firstPass(t.Context(), p.deps.open.Build).Kind
	}
	t.Run("same build", func(t *testing.T) {
		if got := first(t, harnessOptions{}); got != passes.KindQuick {
			t.Errorf("first pass = %q, want quick", got)
		}
	})
	t.Run("another build", func(t *testing.T) {
		if got := first(t, harnessOptions{build: "next"}); got != passes.KindReevaluate {
			t.Fatalf("first pass = %q, want reevaluate", got)
		}
		before := up.networkCalls()
		if rec := p.runExecuted(t, passes.KindReevaluate); rec.Result != passes.ResultOK {
			t.Errorf("re-evaluate = %q, want ok", rec.Result)
		}
		if n := up.networkCalls() - before; n != 0 {
			t.Errorf("the re-evaluate made %d upstream calls, want 0", n)
		}
	})
}

// latest reads the last runs that ended.
func (p *passHarness) latest(t *testing.T) (l passes.Latest) {
	t.Helper()
	p.read(t, func(r *store.ReadTx) (err error) {
		l, err = p.c.schema.runs.Latest(r)
		return err
	})
	return l
}

// TestEveryArrWalkFailingIsDegraded runs a full check whose every configured
// arr's list fails: the
// run finishes degraded walk_failed and uncompared, the arrs read Failing,
// the scout reads Degraded, and the run puts the next deadline off, so an arr
// outage is never the app's own fault. It is no completed full check, so three
// days of it raise an alert.
func TestEveryArrWalkFailingIsDegraded(t *testing.T) {
	t.Parallel()
	up := newUpstreamFakes(t)
	p := newPassHarness(t, up, harnessOptions{})
	f := libraryFixture{entries: map[int]int64{1: gib}, copies: []fixtureCopy{{ID: 1, Group: bestGroup, Size: gib}}}
	f.serve(t, up, p.clock.now())
	up.failLists(0, http.StatusServiceUnavailable, http.StatusServiceUnavailable)

	run := p.runExecuted(t, passes.KindFull)
	if run.Result != passes.ResultDegraded || run.Compared || !slices.Equal(run.Reasons, []string{"walk_failed"}) || len(run.Skipped) != 2 {
		t.Errorf("run = result %q, compared %v, reasons %v, skipped %+v; want degraded, uncompared, walk_failed, both arrs skipped",
			run.Result, run.Compared, run.Reasons, run.Skipped)
	}
	for _, id := range []string{"arr:sonarr", "arr:radarr"} {
		if got := p.condition(t, id).Verdict; got.State != healthstate.Failing || got.Reason != "arr_unavailable" {
			t.Errorf("%s = %+v, want failing arr_unavailable", id, got)
		}
	}
	if got := p.condition(t, "scout").Verdict; got != (healthstate.Verdict{State: healthstate.Degraded, Reason: "pass_degraded"}) {
		t.Errorf("scout = %+v, want degraded pass_degraded", got)
	}
	if l := p.latest(t); !l.Full.Equal(run.At) || !l.CompletedFull.IsZero() {
		t.Errorf("the last full check ended %v and the last completed one %v, want this one's end, %v, and none", l.Full, l.CompletedFull, run.At)
	}
}

// TestAnArrThatAnswersAgainIsNoFaultAnyMore: after a start of the host Sonarr and Radarr come back
// one after the other. The fault of each ends with the round of the watch that hears it, though no
// check has read its library yet.
func TestAnArrThatAnswersAgainIsNoFaultAnyMore(t *testing.T) {
	t.Parallel()
	up := newUpstreamFakes(t)
	p := newPassHarness(t, up, harnessOptions{})
	f := libraryFixture{entries: map[int]int64{1: gib}, copies: []fixtureCopy{{ID: 1, Group: bestGroup, Size: gib}}}
	f.serve(t, up, p.clock.now())
	up.failLists(0, http.StatusServiceUnavailable, http.StatusServiceUnavailable)
	p.runExecuted(t, passes.KindFull)
	want := func(when string, sonarr, radarr float64) {
		t.Helper()
		page := p.scrape(t)
		for arr, value := range map[string]float64{"sonarr": sonarr, "radarr": radarr} {
			page.want(t, when, seriesCondition, map[string]string{"code": "arr_unavailable", "id": arr}, value)
			page.want(t, when, seriesCondition, map[string]string{"code": "walk_failed", "id": arr}, 0)
		}
	}
	want("after the check", 1, 1)
	up.goesAway("radarr")
	p.clock.advance(time.Minute)
	<-p.c.news // of the check
	p.watchRound(t)
	select { // and the log hears of it at once
	case <-p.c.news:
	default:
		t.Error("the loop that tells of the conditions sleeps on when Sonarr answers")
	}
	want("once Sonarr answers", 0, 1)
	for range 20 { // by then the gate keeps the checks away from Radarr for many minutes
		p.clock.advance(time.Minute)
		p.watchRound(t)
	}
	want("while Radarr is away", 0, 1)
	up.goesAway("")
	p.clock.advance(time.Minute)
	p.watchRound(t)
	want("once Radarr answers too", 0, 0)
	if got := p.condition(t, "arr:radarr").Verdict; got != (healthstate.Verdict{State: healthstate.Degraded, Reason: "arr_unavailable"}) {
		t.Errorf("radarr = %+v, want it degraded until a full check has read it", got)
	}
	up.failLists(0, 0, 0)
	p.clock.advance(time.Minute)
	p.runExecuted(t, passes.KindFull)
	if got := p.condition(t, "arr:sonarr").Verdict.State; got != healthstate.OK {
		t.Errorf("after a full check sonarr is %s, want it ok", got)
	}
}

// TestAnArrThatAnswersAndGivesNoLibraryIsToldAtOnce: the small questions of each minute get their
// answer and the list of the whole library takes too long, at three full checks in a row. The first
// look after the first check says so, with the cause, and it stands until a check has read the list.
func TestAnArrThatAnswersAndGivesNoLibraryIsToldAtOnce(t *testing.T) {
	t.Parallel()
	up := newUpstreamFakes(t)
	p := newPassHarness(t, up, harnessOptions{})
	f := libraryFixture{entries: map[int]int64{1: gib}, copies: []fixtureCopy{{ID: 1, Group: bestGroup, Size: gib}}}
	f.serve(t, up, p.clock.now())
	p.watchRound(t)
	p.clock.advance(time.Second)
	up.failLists(0, http.StatusGatewayTimeout, 0)
	ofSonarr := func() []health.Condition {
		wrong, _ := p.c.reads.Wrong(t.Context())
		return slices.DeleteFunc(wrong, func(c health.Condition) bool { return c.ID != "sonarr" })
	}
	var began time.Time
	for check := 1; check <= 3; check++ {
		p.runExecuted(t, passes.KindFull)
		for _, when := range []string{"right after", "a minute after"} {
			wrong := ofSonarr()
			if len(wrong) != 1 {
				t.Fatalf("%s check %d the conditions = %+v, want one", when, check, wrong)
			}
			c, want := wrong[0], "walk_failed"
			if check == 1 && when == "right after" {
				want = "arr_unavailable"
			}
			why, _ := c.Facts.Text("failure")
			if status, _ := c.Facts.Text("http_status"); c.Code != want || why != "arr_status" || status != "504" {
				t.Errorf("%s check %d the condition = %+v, want %s for the status 504", when, check, c, want)
			}
			if want == "walk_failed" {
				if began.IsZero() {
					began = c.Since
				}
				if !c.Since.Equal(began) {
					t.Errorf("%s check %d it stands since %v, want %v: nothing has ended", when, check, c.Since, began)
				}
			}
			p.clock.advance(time.Minute)
			p.watchRound(t)
		}
		p.clock.advance(15 * time.Minute)
		p.watchRound(t)
	}
	up.failLists(0, 0, 0)
	p.runExecuted(t, passes.KindFull)
	if wrong := ofSonarr(); len(wrong) != 0 {
		t.Errorf("once the list came the conditions = %+v, want none", wrong)
	}
}

// TestAnArrThatWasAwayIsNotToldAsPresent: a look that got no answer around the full check, or none
// before it, leaves open whether the arr was there, so the fault ends with the first answer.
func TestAnArrThatWasAwayIsNotToldAsPresent(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct{ before, after func(p *passHarness) }{
		"it was away after the check": {
			before: func(p *passHarness) { p.watchRound(t) },
			after: func(p *passHarness) {
				p.up.goesAway("sonarr")
				p.watchRound(t)
				p.up.goesAway("")
			},
		},
		"the app has looked before its restart alone": {
			before: func(p *passHarness) {
				p.watchRound(t)
				p.reopen(t, harnessOptions{})
			},
			after: func(*passHarness) {},
		},
	} {
		t.Run(name, func(t *testing.T) {
			p := newPassHarness(t, newUpstreamFakes(t), harnessOptions{})
			f := libraryFixture{entries: map[int]int64{1: gib}, copies: []fixtureCopy{{ID: 1, Group: bestGroup, Size: gib}}}
			f.serve(t, p.up, p.clock.now())
			tc.before(p)
			p.clock.advance(time.Second)
			p.up.failLists(0, http.StatusGatewayTimeout, 0)
			p.runExecuted(t, passes.KindFull)
			p.clock.advance(time.Minute)
			tc.after(p)
			p.clock.advance(time.Minute)
			p.watchRound(t)
			wrong, _ := p.c.reads.Wrong(t.Context())
			if i := slices.IndexFunc(wrong, func(c health.Condition) bool { return c.ID == "sonarr" }); i >= 0 {
				t.Errorf("once Sonarr answers the condition = %+v, want none", wrong[i])
			}
		})
	}
}

// TestUnstoredFinishesCarryTheirOutcome reads the run rows the executor
// writes for passes whose finish the publish did not store: a
// quick check whose probe fails finishes degraded probe_failed and
// uncompared, and a re-evaluate whose publish is refused finishes failed.
func TestUnstoredFinishesCarryTheirOutcome(t *testing.T) {
	t.Parallel()
	up := newUpstreamFakes(t)
	p := newPassHarness(t, up, harnessOptions{})
	f := libraryFixture{entries: map[int]int64{1: gib}, copies: []fixtureCopy{{ID: 1, Group: bestGroup, Size: gib}}}
	f.serve(t, up, p.clock.now())
	if run := p.runExecuted(t, passes.KindFull); !run.Compared {
		t.Fatalf("the first full check = %q, uncompared; want a publish", run.Result)
	}

	t.Run("a quick check whose probe fails", func(t *testing.T) {
		up.failLists(http.StatusServiceUnavailable, 0, 0)
		defer up.failLists(0, 0, 0)
		p.clock.advance(time.Minute)
		run := p.runExecuted(t, passes.KindQuick)
		if run.Result != passes.ResultDegraded || run.Compared || !slices.Equal(run.Reasons, []string{"probe_failed"}) {
			t.Errorf("run = result %q, compared %v, reasons %v; want degraded, uncompared, probe_failed", run.Result, run.Compared, run.Reasons)
		}
	})
	t.Run("a re-evaluate whose publish fails", func(t *testing.T) {
		p.armed.armOp(scout.OpPublish.Name, store.ErrFull)
		defer p.armed.disarm()
		if run := p.runExecuted(t, passes.KindReevaluate); run.Result != passes.ResultFailed || run.Compared {
			t.Errorf("run = result %q, compared %v; want failed, uncompared", run.Result, run.Compared)
		}
	})
}

// TestPartialWalkStoresItsUnreadSeries runs a full check in which one
// Sonarr series' episode fetch fails: the arr's
// observation names that series with the fetch's class, and the run row
// counts it.
func TestPartialWalkStoresItsUnreadSeries(t *testing.T) {
	t.Parallel()
	up := newUpstreamFakes(t)
	p := newPassHarness(t, up, harnessOptions{})
	f := libraryFixture{
		entries: map[int]int64{1: gib, 2: gib},
		copies:  []fixtureCopy{{ID: 1, Group: bestGroup, Size: gib}, {ID: 2, Group: bestGroup, Size: gib}},
	}
	f.serve(t, up, p.clock.now())
	up.failEpisodes(http.StatusInternalServerError, 2)

	run := p.runExecuted(t, passes.KindFull)
	if run.Partial["sonarr"] != 1 {
		t.Errorf("run partial = %v, want sonarr 1", run.Partial)
	}
	var facts healthstate.ArrFacts
	p.read(t, func(r *store.ReadTx) (err error) {
		facts, err = p.c.schema.health.ArrFacts(r, "sonarr")
		return err
	})
	if len(facts.Unread) != 1 || facts.Unread[0].ArrID != 2 || facts.Unread[0].Failure.Code != arrwalk.FailureStatus ||
		facts.Unread[0].Failure.Status != http.StatusInternalServerError || facts.UnreadMore != 0 || facts.Walk != healthstate.WalkPartial {
		t.Errorf("sonarr's facts = %+v, want partial with series 2 unread as arr_status 500", facts)
	}
}

// TestAFilmWithoutItsFilesDetailsKeepsItsCopy: Radarr says that a film has a file and sends
// nothing of it. The film is named as unread, the check is partial and its copy stands.
func TestAFilmWithoutItsFilesDetailsKeepsItsCopy(t *testing.T) {
	t.Parallel()
	up := newUpstreamFakes(t)
	p := newPassHarness(t, up, harnessOptions{})
	f := skipFixture()
	film := f.copies[slices.IndexFunc(f.copies, func(c fixtureCopy) bool { return c.arr() == library.ArrRadarr })]
	before := firstFullCheck(t, p, &f)[film.key()]
	file := film.file()
	up.setMovies(fakeMovie{Title: film.title(), ID: film.ID, TMDBID: film.ID * 10, File: &file, NoDetails: true})
	p.clock.advance(time.Hour)
	run := p.runExecuted(t, passes.KindFull)
	if want := passes.MissingTitle(library.ArrRadarr, film.ID); run.Result != passes.ResultDegraded || !slices.Contains(run.Missing, want) {
		t.Errorf("the check ended %s and lacks %v, want it degraded for %s", run.Result, run.Missing, want)
	}
	if got := p.copies(t)[film.key()]; got.Shape != view.ShapeKept || got.Judged.Verdict != before.Judged.Verdict || !slices.Equal(got.Judged.Holds.Groups, before.Judged.Holds.Groups) {
		t.Errorf("its copy = %+v, want the one of before kept", got)
	}
}

// TestRunRowCounts runs a full check that changes a copy's verdict over a
// configured feed: its run row counts the
// copy written, the state changed and the feed pass.
func TestRunRowCounts(t *testing.T) {
	t.Parallel()
	up := newUpstreamFakes(t)
	p := newPassHarness(t, up, harnessOptions{feed: true})
	f := libraryFixture{entries: map[int]int64{1: gib, 2: gib}, copies: []fixtureCopy{{ID: 1, Group: bestGroup, Size: gib}, {ID: 2, Group: bestGroup, Size: gib}}}
	// Series 2 also holds a season-0 file no episode names, so the walk
	// cannot tie its specials.
	serve := func() {
		f.serve(t, up, p.clock.now())
		s1, s2 := f.copies[0], f.copies[1]
		special := fakeFile{Path: "Series 2 - S00E01 [Best].mkv", Group: bestGroup, Season: 0, Size: gib}
		up.setSeries(
			fakeSeries{Title: s1.title(), Files: []fakeFile{s1.file()}, ID: s1.ID, TVDBID: s1.ID * 100},
			fakeSeries{Title: s2.title(), Files: []fakeFile{s2.file(), special}, ID: s2.ID, TVDBID: s2.ID * 100},
		)
	}
	serve()
	p.runExecuted(t, passes.KindFull)

	f.copies[0].Group = "other"
	f.entries[3] = gib
	p.clock.advance(time.Hour)
	serve()
	run := p.runExecuted(t, passes.KindFull)
	if c := run.Counts; c.Judged != 2 || c.Changed != 1 || c.States != 1 || c.Items != 2 || c.Specials != 1 {
		t.Errorf("counts = %+v, want 2 judged, 1 copy changed, 1 state changed, 2 items, 1 series with unread specials", c)
	}
	// The first pass baselined entries 1 and 2, so the Nyaa feed serves only
	// entry 3's release, new this pass; AnimeBytes is not configured.
	want := passes.FeedCounts{PerTracker: map[string]int{"nyaa": 1, "ab": 0}, New: 1}
	if fc := run.Feed; !maps.Equal(fc.PerTracker, want.PerTracker) || fc.New != want.New || fc.HeldAB != want.HeldAB {
		t.Errorf("feed counts = %+v, want %+v", fc, want)
	}
}

// cutShort opens a store whose last three full checks the end of the process cut short, the
// newest one minute ago, and runs the timer over it as a start does.
func cutShort(t *testing.T) (p *passHarness) {
	t.Helper()
	p, o := newCadenceHarness(t, 60)
	(&libraryFixture{entries: map[int]int64{1: gib}}).serve(t, p.up, time.Now())
	time.Sleep(10 * time.Minute) // the settings are older than these checks: a save since would ask for one
	p.write(t, func(tx *store.Tx) error {
		for i := range 3 {
			at := time.Now().Add(time.Duration(2*i-5) * time.Minute)
			if err := p.deps.schema.runs.Begin(tx, &passes.Record{ID: uint64(i + 1), Kind: passes.KindFull, Trigger: passes.SourceTimer, Queued: at, Started: at}); err != nil {
				return err
			}
			if err := p.deps.schema.runs.CloseInterrupted(tx); err != nil {
				return err
			}
		}
		return nil
	})
	o.noSeed = true
	p.reopen(t, o)
	first := p.c.firstPass(t.Context(), p.deps.open.Build).Kind
	if first != passes.KindQuick {
		t.Fatalf("the first pass is a %s check, want a quick one", first)
	}
	p.runLoops(t, first)
	return p
}

// ranSince are the kind and the starter of each run after the first n.
func (p *passHarness) ranSince(t *testing.T, n int) (out []string) {
	t.Helper()
	for _, r := range p.runRows(t)[n:] {
		out = append(out, string(r.Kind)+" by "+string(r.Trigger))
	}
	return out
}

// TestARestartLoopWaitsBeforeTheNextFullCheck: after three full checks that were cut short the
// timer begins none before 15 minutes after the last one did, and none beside one that
// somebody ran meanwhile.
func TestARestartLoopWaitsBeforeTheNextFullCheck(t *testing.T) {
	t.Run("nobody runs one", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			rec := capture.Default(t)
			p := cutShort(t)
			minutes(13, func(m int) {
				if ran := p.ranSince(t, 3); !slices.Equal(ran, []string{"quick by timer"}) {
					t.Fatalf("%v began %d minutes after the start, want the start's quick check alone", ran, m)
				}
			})
			minutes(2, func(int) {})
			if ran := p.ranSince(t, 3); !slices.Equal(ran, []string{"quick by timer", "full by timer"}) {
				t.Errorf("15 minutes after the last check began %v had run, want the full one too", ran)
			}
			if n := rec.CountLevel(slog.LevelWarn, "scan.full_check.postponed"); n != 1 {
				t.Errorf("the wait was said %d times, want once", n)
			}
		})
	})
	t.Run("somebody runs one", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			p := cutShort(t)
			minutes(9, func(int) {})
			ticket, err := p.c.ex.Submit(passes.Request{Kind: passes.KindFull, Source: passes.SourceUI})
			if err != nil {
				t.Fatal(err)
			}
			answer(t, ticket)
			minutes(10, func(int) {})
			if ran := p.ranSince(t, 3); !slices.Equal(ran, []string{"quick by timer", "full by ui"}) {
				t.Errorf("%v ran, want the person's full check alone", ran)
			}
		})
	})
}

// TestAFullCheckThatWasNotWholeIsTriedAgain: the waits after one that could not read the map
// grow until they are a day, the restart after each of them does not start them anew, and a
// whole check does.
func TestAFullCheckThatWasNotWholeIsTriedAgain(t *testing.T) {
	t.Parallel()
	up := newUpstreamFakes(t)
	p := newPassHarness(t, up, harnessOptions{})
	f := skipFixture()
	firstFullCheck(t, p, &f)
	p.clock.advance(24 * time.Hour)
	up.failMapping(http.StatusForbidden)
	due := p.dueAfter(t)
	const quarter = 15 * time.Minute
	for n, wait := range []time.Duration{quarter, time.Hour, 4 * time.Hour, 24 * time.Hour, 24 * time.Hour} {
		if run := p.runExecuted(t, passes.KindFull); run.Result != passes.ResultDegraded {
			t.Fatalf("the check without the map ended %s, want degraded", run.Result)
		}
		p.reopen(t, harnessOptions{noSeed: true})
		due("failed check "+strconv.Itoa(n+1), wait)
	}
	up.failMapping(0)
	if run := p.runExecuted(t, passes.KindFull); run.Result != passes.ResultOK {
		t.Fatalf("the check with the map back ended %s %v, want ok", run.Result, run.Reasons)
	}
	p.reopen(t, harnessOptions{noSeed: true})
	due("a whole check", 24*time.Hour)
	up.failMapping(http.StatusForbidden)
	p.runExecuted(t, passes.KindFull)
	p.reopen(t, harnessOptions{noSeed: true})
	due("the first failed one after it", quarter)
}

func (h *passHarness) isDue() bool { due, _ := h.c.fullDue(true, false); return due }

// dueAfter checks that the next full check is due after a wait and not before.
func (h *passHarness) dueAfter(t *testing.T) func(what string, wait time.Duration) {
	t.Helper()
	return func(what string, wait time.Duration) {
		t.Helper()
		h.clock.advance(wait - time.Minute)
		if h.isDue() {
			t.Errorf("%s: the next full check is due before %v", what, wait)
		}
		h.clock.advance(time.Minute)
		if !h.isDue() {
			t.Errorf("%s: no full check is due after %v", what, wait)
		}
	}
}

// TestASeriesNeverReadAsksForOneRepeat: a series that Sonarr never gives is tried once more
// soon and then daily, also by a container that restarts all the time. SeaDex away beside it
// is read again once a quick check reaches it.
func TestASeriesNeverReadAsksForOneRepeat(t *testing.T) {
	t.Parallel()
	up := newUpstreamFakes(t)
	p := newPassHarness(t, up, harnessOptions{})
	f := skipFixture()
	firstFullCheck(t, p, &f)
	up.failEpisodes(http.StatusInternalServerError, 2)
	due := p.dueAfter(t)
	check := func(what string, wait time.Duration) {
		t.Helper()
		if run := p.runExecuted(t, passes.KindFull); run.Result != passes.ResultDegraded {
			t.Fatalf("%s: the check ended %s, want degraded", what, run.Result)
		}
		p.reopen(t, harnessOptions{noSeed: true})
		if first := p.c.firstPass(t.Context(), p.deps.open.Build).Kind; first != passes.KindQuick {
			t.Errorf("%s: a start right after it begins with a %s check, want a quick one", what, first)
		}
		due(what, wait)
	}
	const quarter, day = 15 * time.Minute, 24 * time.Hour
	check("the series fails", quarter)
	check("the same series fails", day)
	up.failLists(http.StatusForbidden, 0, 0)
	check("SeaDex is away beside it", day)
	p.runExecuted(t, passes.KindFull)
	quick := func(what string, want bool) {
		t.Helper()
		p.clock.advance(quarter)
		p.runExecuted(t, passes.KindQuick)
		if p.isDue() != want {
			t.Errorf("%s: a full check is due %t, want %t", what, !want, want)
		}
	}
	quick("a quick check finds SeaDex away", false)
	up.failLists(0, 0, 0)
	quick("a quick check reaches SeaDex", true)
	check("SeaDex is back", day)
}

// TestASecondStartReadsNothingAnew starts the daemon twice within 15 minutes and counts what
// the second start asks. It asks SeaDex for what changed and Sonarr for no list, also after a
// full check that could not read everything, whose repeat has a time of its own. Once a save
// changed what only a full check reads, it reads all of it again.
func TestASecondStartReadsNothingAnew(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		before func(p *passHarness)
		after  func(t *testing.T, p *passHarness)
		build  string
		first  passes.Kind
		lists  int
	}{
		"a whole check": {first: passes.KindQuick},
		"another build": {build: "next", before: func(p *passHarness) { p.up.failLists(0, 0, http.StatusInternalServerError) }, first: passes.KindReevaluate},
		"one series could not be read": {
			before: func(p *passHarness) { p.up.failEpisodes(http.StatusInternalServerError, 2) },
			after:  func(_ *testing.T, p *passHarness) { p.up.failEpisodes(0, 2) }, first: passes.KindQuick,
		},
		"another arr tag counts since": {
			after: func(t *testing.T, p *passHarness) {
				p.clock.advance(time.Minute)
				p.saveSettings(t, &settings.Filters{ArrTagsExclude: []settings.ArrTag{"4k"}})
				if !p.c.fetch.fullAskedAt().After(p.clock.now().Add(-time.Second)) {
					t.Error("without a restart the next check is no full one")
				}
			}, first: passes.KindFull, lists: 1,
		},
		"another filter since": {
			after: func(t *testing.T, p *passHarness) {
				p.clock.advance(time.Minute)
				p.saveSettings(t, &settings.Filters{Ignore: settings.Ignored{77}})
				if p.c.fetch.fullAskedAt().After(p.clock.now().Add(-time.Second)) {
					t.Error("an ignored entry owes a full check")
				}
			}, first: passes.KindQuick,
		},
		"SeaDex did not answer it": {
			before: func(p *passHarness) { p.up.failLists(http.StatusForbidden, 0, 0) }, first: passes.KindQuick,
		},
		"Radarr did not answer it": {
			before: func(p *passHarness) { p.up.failLists(0, 0, http.StatusInternalServerError) }, first: passes.KindQuick,
		},
		"Sonarr has another address since": {
			after: func(t *testing.T, p *passHarness) {
				p.clock.advance(time.Minute)
				p.saveSettings(t, &settings.Connections{
					Sonarr: settings.ArrConnection{Enabled: true, URL: settings.Address(strings.Replace(p.up.sonarr.URL, "127.0.0.1", "localhost", 1))},
					Radarr: settings.ArrConnection{Enabled: true, URL: settings.Address(p.up.radarr.URL)},
				})
			}, first: passes.KindFull, lists: 1,
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			up := newUpstreamFakes(t)
			p := newPassHarness(t, up, harnessOptions{})
			f := skipFixture()
			firstFullCheck(t, p, &f)
			p.clock.advance(time.Hour)
			if tc.before != nil {
				tc.before(p)
			}
			p.runExecuted(t, passes.KindFull)
			up.failLists(0, 0, 0)
			if tc.after != nil {
				tc.after(t, p)
			}

			p.clock.advance(5 * time.Minute)
			p.reopen(t, harnessOptions{noSeed: true, build: tc.build})
			first := p.c.firstPass(t.Context(), p.deps.open.Build).Kind
			sonarr, seadex := up.fakeCalls(fakeSonarr), up.fakeCalls(fakeSeaDex)
			run := p.runExecuted(t, first)
			if first != tc.first || run.Kind != tc.first || run.Result != passes.ResultOK {
				t.Errorf("the second start began with a %s check, which ran as %s and ended %s %v; want %s, ok", first, run.Kind, run.Result, run.Reasons, tc.first)
			}
			sonarr, seadex = up.fakeCalls(fakeSonarr)-sonarr, up.fakeCalls(fakeSeaDex)-seadex
			if (sonarr > 0) != (tc.lists > 0) || (seadex == 0) != (tc.first == passes.KindReevaluate) || seadex > 2 {
				t.Errorf("it asked Sonarr %d and SeaDex %d times, want Sonarr's library read: %t, and SeaDex once or twice unless it only judges again", sonarr, seadex, tc.lists > 0)
			}
		})
	}
}
