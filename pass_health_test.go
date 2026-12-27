package main

import (
	"context"
	"maps"
	"net/http"
	"slices"
	"syscall"
	"testing"
	"time"

	"github.com/cplieger/bolttable"
	"github.com/cplieger/seadex-scout/internal/arrwalk"
	"github.com/cplieger/seadex-scout/internal/degradation"
	"github.com/cplieger/seadex-scout/internal/healthstate"
	"github.com/cplieger/seadex-scout/internal/passes"
	"github.com/cplieger/seadex-scout/internal/scout"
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
	ex := newPassExecutor(&p.c, cadence, nil)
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
	select {
	case <-ticket.Result():
	case <-time.After(time.Minute):
		t.Fatalf("the %s pass did not finish within a minute", kind)
	}
	var rec passes.Record
	var found bool
	err = p.c.db.db.View(t.Context(), func(r *bolttable.ReadTx) error {
		l, err := p.c.db.runs.Latest(r)
		if err != nil {
			return err
		}
		rec, found, err = p.c.db.runs.Run(r, l.FinishedRun)
		return err
	})
	if err != nil || !found || rec.Kind != kind || rec.At.IsZero() {
		t.Fatalf("the newest finished run = %+v, found %v, error %v; want the %s pass", rec, found, err, kind)
	}
	return rec
}

// condition reads component id's condition through healthstate.
func (p *passHarness) condition(t *testing.T, id string) healthstate.Condition {
	t.Helper()
	var c healthstate.Condition
	err := p.c.db.db.View(t.Context(), func(r *bolttable.ReadTx) error {
		var err error
		c, _, err = p.c.db.health.Condition(r, id)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	return c
}

// openEpisode reads component id's open problem episode.
func (p *passHarness) openEpisode(t *testing.T, id string) (healthstate.Episode, bool) {
	t.Helper()
	var e healthstate.Episode
	var found bool
	err := p.c.db.db.View(t.Context(), func(r *bolttable.ReadTx) error {
		var err error
		e, found, err = p.c.db.health.OpenEpisode(r, id)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	return e, found
}

// TestPublishStoresHealthAndTheFinish runs full checks over a Sonarr that
// lists a series and a Radarr that lists nothing (an empty list is
// Degraded, Failing as library-walk-empty at the second consecutive full
// check), with a restart between them so the streak can only come from the
// health rows.
func TestPublishStoresHealthAndTheFinish(t *testing.T) {
	up := newUpstreamFakes(t)
	p := newPassHarness(t, up, harnessOptions{})
	f := libraryFixture{entries: map[int]int64{1: gib}, copies: []fixtureCopy{{ID: 1, Group: bestGroup, Size: gib}}}
	f.serve(t, up, p.clock.now())

	run := p.runExecuted(t, passes.KindFull)
	if run.Result != passes.ResultDegraded || len(run.Skipped) != 1 || run.Skipped[0].Arr != "radarr" || run.Skipped[0].Reason != "walk-empty" {
		t.Errorf("first run = result %q, skipped %+v; want degraded with radarr skipped walk-empty", run.Result, run.Skipped)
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
	ep, open := p.openEpisode(t, "arr:radarr")
	if !open || ep.Seq != run.Seq {
		t.Errorf("radarr's open episode = %+v (open %v), want one stamped in the run's finish transaction, seq %d", ep, open, run.Seq)
	}

	p.reopen(t, harnessOptions{})
	second := p.runExecuted(t, passes.KindFull)
	got := p.condition(t, "arr:radarr").Verdict
	if wantV := (healthstate.Verdict{State: healthstate.Failing, Reason: "walk_empty", Condition: degradation.LibraryWalkEmpty}); got != wantV {
		t.Errorf("radarr after the second empty list = %+v, want %+v", got, wantV)
	}
	worse, open := p.openEpisode(t, "arr:radarr")
	if !open || worse.ID != ep.ID || worse.Worst != healthstate.Failing || worse.Seq != second.Seq {
		t.Errorf("radarr's episode = %+v (open %v), want episode %d worsened to failing at seq %d", worse, open, ep.ID, second.Seq)
	}
	if got := p.condition(t, "arr:sonarr").Verdict.State; got != healthstate.OK {
		t.Errorf("sonarr = %q, want ok", got)
	}
}

// TestComposedDeadlineBeforeAnyPass pins the composition's order: the reads
// compose builds answer bootstrap's deadline_at from the stored runs_latest
// before the daemon runs any pass, so a read served from the listener's
// start carries it.
func TestComposedDeadlineBeforeAnyPass(t *testing.T) {
	up := newUpstreamFakes(t)
	p := newPassHarness(t, up, harnessOptions{})
	f := libraryFixture{entries: map[int]int64{1: gib}, copies: []fixtureCopy{{ID: 1, Group: bestGroup, Size: gib}}}
	f.serve(t, up, p.clock.now())
	p.runExecuted(t, passes.KindFull)
	p.reopen(t, harnessOptions{})

	var l passes.Latest
	err := p.c.db.db.View(t.Context(), func(r *bolttable.ReadTx) error {
		var err error
		l, err = p.c.db.runs.Latest(r)
		return err
	})
	if err != nil || l.Finished.IsZero() {
		t.Fatalf("runs_latest = %+v, %v; want the stored full check", l, err)
	}
	if p.c.reads.Deadline == nil {
		t.Fatal("compose's reads have no deadline")
	}
	if got := p.c.reads.Deadline(&l); !got.After(l.Finished) {
		t.Errorf("deadline_at before any pass = %v, want after the stored finish %v", got, l.Finished)
	}
}

// TestFirstPassAfterAStart reopens a store after an executed full check and
// reads the start's choice of pass: a quick check on the same build, a
// re-evaluate when view_meta names another build, which fetches nothing, and
// a full check when the open reset a derived namespace.
func TestFirstPassAfterAStart(t *testing.T) {
	up := newUpstreamFakes(t)
	p := newPassHarness(t, up, harnessOptions{testTables: true})
	f := libraryFixture{entries: map[int]int64{1: gib}, copies: []fixtureCopy{{ID: 1, Group: bestGroup, Size: gib}}}
	f.serve(t, up, p.clock.now())
	p.runExecuted(t, passes.KindFull)

	first := func(t *testing.T, o harnessOptions) passes.Kind {
		t.Helper()
		p.reopen(t, o)
		ex := newPassExecutor(&p.c, passes.NewCadenceSource(passes.Scheduled(time.Hour), time.Time{}), nil)
		return passes.FirstPass(startFacts(t.Context(), &p.c.db, p.c.clock.Now(), ex.LastCompletedFull(), p.deps.open.Build))
	}
	t.Run("same build", func(t *testing.T) {
		if got := first(t, harnessOptions{testTables: true}); got != passes.KindQuick {
			t.Errorf("first pass = %q, want quick", got)
		}
	})
	t.Run("another build", func(t *testing.T) {
		if got := first(t, harnessOptions{testTables: true, build: "next"}); got != passes.KindReevaluate {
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
	t.Run("a derived reset", func(t *testing.T) {
		if got := first(t, harnessOptions{testTables: true, build: "next", derivedVersion: 2}); got != passes.KindFull {
			t.Errorf("first pass = %q, want full", got)
		}
	})
}

// latest reads runs_latest.
func (p *passHarness) latest(t *testing.T) passes.Latest {
	t.Helper()
	var l passes.Latest
	err := p.c.db.db.View(t.Context(), func(r *bolttable.ReadTx) error {
		var err error
		l, err = p.c.db.runs.Latest(r)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	return l
}

// TestEveryArrWalkFailingIsDegraded runs a full check whose every configured
// arr's list fails: the
// run finishes degraded walk-failed and uncompared, the arrs read Failing,
// the scout reads Degraded, and the run counts as a completed full check, so
// an arr outage is never the app's own fault.
func TestEveryArrWalkFailingIsDegraded(t *testing.T) {
	up := newUpstreamFakes(t)
	p := newPassHarness(t, up, harnessOptions{})
	f := libraryFixture{entries: map[int]int64{1: gib}, copies: []fixtureCopy{{ID: 1, Group: bestGroup, Size: gib}}}
	f.serve(t, up, p.clock.now())
	up.failLists(0, http.StatusServiceUnavailable, http.StatusServiceUnavailable)

	run := p.runExecuted(t, passes.KindFull)
	if run.Result != passes.ResultDegraded || run.Compared || !slices.Equal(run.Reasons, []string{"walk-failed"}) || len(run.Skipped) != 2 {
		t.Errorf("run = result %q, compared %v, reasons %v, skipped %+v; want degraded, uncompared, walk-failed, both arrs skipped",
			run.Result, run.Compared, run.Reasons, run.Skipped)
	}
	for _, id := range []string{"arr:sonarr", "arr:radarr"} {
		if got := p.condition(t, id).Verdict; got.State != healthstate.Failing || got.Reason != "walk_failed" {
			t.Errorf("%s = %+v, want failing walk_failed", id, got)
		}
	}
	if got := p.condition(t, "scout").Verdict; got != (healthstate.Verdict{State: healthstate.Degraded, Reason: "pass_degraded"}) {
		t.Errorf("scout = %+v, want degraded pass_degraded", got)
	}
	if l := p.latest(t); l.CompletedFullRun != run.ID {
		t.Errorf("runs_latest's completed full check = run %d, want this run %d", l.CompletedFullRun, run.ID)
	}
}

// TestUnstoredFinishesCarryTheirOutcome reads the run rows the executor
// writes for passes whose finish the publish did not store: a
// quick check whose probe fails finishes degraded probe-failed and
// uncompared, and a re-evaluate whose publish cannot commit is left started,
// for the next start to close as interrupted.
func TestUnstoredFinishesCarryTheirOutcome(t *testing.T) {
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
		p.clock.advance(time.Hour)
		run := p.runExecuted(t, passes.KindQuick)
		if run.Result != passes.ResultDegraded || run.Compared || !slices.Equal(run.Reasons, []string{"probe-failed"}) {
			t.Errorf("run = result %q, compared %v, reasons %v; want degraded, uncompared, probe-failed", run.Result, run.Compared, run.Reasons)
		}
	})
	t.Run("a re-evaluate whose publish fails", func(t *testing.T) {
		p.armed.armOp(scout.OpPublish.Name, syscall.ENOSPC)
		defer p.armed.disarm()
		if out := submit(t, p.liveExecutor(t), passes.KindReevaluate); out.OK {
			t.Errorf("the re-evaluate whose publish failed answered %+v, want not ok", out)
		}
		if run := p.lastRun(t); run.Kind != passes.KindReevaluate || !run.At.IsZero() {
			t.Errorf("newest run = %s, result %q at %v; want the re-evaluate left started: the store stops at the failed commit", run.Kind, run.Result, run.At)
		}
	})
}

// TestPartialWalkStoresItsUnreadSeries runs a full check in which one
// Sonarr series' episode fetch fails: the arr's
// observation names that series with the fetch's class, and the run row
// counts it.
func TestPartialWalkStoresItsUnreadSeries(t *testing.T) {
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
	err := p.c.db.db.View(t.Context(), func(r *bolttable.ReadTx) error {
		var err error
		facts, err = p.c.db.health.ArrFacts(r, "sonarr")
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(facts.Unread) != 1 || facts.Unread[0].ArrID != 2 || facts.Unread[0].Failure.Code != arrwalk.FailureStatus ||
		facts.Unread[0].Failure.Status != http.StatusInternalServerError || facts.UnreadMore != 0 || facts.Walk != healthstate.WalkPartial {
		t.Errorf("sonarr's facts = %+v, want partial with series 2 unread as arr_status 500", facts)
	}
}

// TestRunRowCounts runs a full check that changes a copy's verdict over a
// configured feed: its run row counts the
// copy written, the state changed and the feed pass.
func TestRunRowCounts(t *testing.T) {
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
