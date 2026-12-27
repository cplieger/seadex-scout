package main

import (
	"errors"
	"maps"
	"net/http"
	"reflect"
	"slices"
	"testing"
	"time"

	"github.com/cplieger/bolttable"
	"github.com/cplieger/go/callgate"
	"github.com/cplieger/go/scheduler/trigger"
	"github.com/cplieger/go/slogx/capture"
	"github.com/cplieger/seadex-scout/internal/gates"
	"github.com/cplieger/seadex-scout/internal/healthstate"
	"github.com/cplieger/seadex-scout/internal/library"
	"github.com/cplieger/seadex-scout/internal/passes"
	"github.com/cplieger/seadex-scout/internal/scout"
	"github.com/cplieger/seadex-scout/internal/settings"
	"github.com/cplieger/seadex-scout/internal/store"
	"github.com/cplieger/seadex-scout/internal/view"
	"github.com/cplieger/seadex-scout/internal/wire"
)

// TestASaveDuringAPassPublishesNothing commits a save while a full check
// fetches: the check's publish writes only its finish, skipped with
// settings-changed, and the re-evaluate the executor queues after it judges
// the stored inputs under the saved part without an upstream call. A check
// no save overtook publishes and queues nothing.
func TestASaveDuringAPassPublishesNothing(t *testing.T) {
	t.Run("a filters save", func(t *testing.T) {
		up := newUpstreamFakes(t)
		p := newPassHarness(t, up, harnessOptions{feed: true})
		f := skipFixture()
		first := firstFullCheck(t, p, &f)
		unlisted := []view.Key{{Arr: library.ArrSonarr, AniListID: 2}, {Arr: library.ArrRadarr, AniListID: 1002}}
		for _, k := range unlisted {
			if got := first[k].Judged.Action; got != string(wire.ActionBetterRelease) {
				t.Fatalf("%v before the save = %q, want %s", k, got, wire.ActionBetterRelease)
			}
		}
		p.clock.advance(time.Hour)
		f.serve(t, up, p.clock.now())

		var saved settings.Saved
		s := p.saveDuringFullCheck(t, fakeSonarr, func() { saved = p.saveSettings(t, &settings.Filters{RequireDualAudio: true}) })
		wantSkippedForTheSave(t, p, &s)
		got := p.copies(t)
		for _, k := range unlisted {
			if c := got[k]; c.Judged.Action != string(wire.ActionNoneFiltered) || c.Judged.Finding != "" {
				t.Errorf("%v after the re-evaluate = %q finding %q; want %s with no finding, as the saved filter judges it", k, c.Judged.Action, c.Judged.Finding, wire.ActionNoneFiltered)
			}
		}
		if v := p.viewMeta(t).Parts[string(settings.PartFilters)]; v != saved.Version {
			t.Errorf("view_meta names filters version %d, want the saved %d", v, saved.Version)
		}
	})

	t.Run("an override save", func(t *testing.T) {
		up := newUpstreamFakes(t)
		p := newPassHarness(t, up, harnessOptions{feed: true})
		f := skipFixture()
		first := firstFullCheck(t, p, &f)
		moved := view.Key{Arr: library.ArrRadarr, AniListID: 1001}
		if _, ok := first[moved]; !ok {
			t.Fatalf("the first full check judged no copy %v", moved)
		}
		p.clock.advance(time.Hour)
		f.serve(t, up, p.clock.now())

		s := p.saveDuringFullCheck(t, fakeSonarr, func() { p.saveOverride(t, moved.AniListID, movieOverride(moved.AniListID, movedTMDB(moved.AniListID))) })
		wantSkippedForTheSave(t, p, &s)
		got := p.copies(t)
		if c, ok := got[moved]; ok {
			t.Errorf("%v after the re-evaluate = %+v, want none: the override routes its entry to a movie no arr lists", moved, c.Judged)
		}
		delete(first, moved)
		if !maps.Equal(keySet(got), keySet(first)) {
			t.Errorf("copies after the re-evaluate = %v, want every other copy of the first check %v", keySet(got), keySet(first))
		}
	})

	t.Run("a connections save turning radarr off", func(t *testing.T) {
		up := newUpstreamFakes(t)
		p := newPassHarness(t, up, harnessOptions{feed: true})
		f := skipFixture()
		first := firstFullCheck(t, p, &f)
		if len(copiesOf(first, library.ArrRadarr)) == 0 {
			t.Fatal("the first full check judged no radarr copy")
		}
		p.clock.advance(time.Hour)
		f.serve(t, up, p.clock.now())

		s := p.saveDuringFullCheck(t, fakeRadarr, func() {
			p.saveSettings(t, &settings.Connections{
				Sonarr: settings.Arr{Enabled: true, URL: up.sonarr.URL},
				Radarr: settings.Arr{URL: up.radarr.URL},
			})
		})
		wantSkippedForTheSave(t, p, &s)
		if n := up.networkCalls() - s.calls; n != 0 {
			t.Errorf("the re-evaluate made %d upstream calls, want none", n)
		}
		got := p.copies(t)
		if radarr := copiesOf(got, library.ArrRadarr); len(radarr) != 0 {
			t.Errorf("radarr copies after the re-evaluate = %v, want none", radarr)
		}
		if sonarr := copiesOf(got, library.ArrSonarr); !maps.EqualFunc(sonarr, copiesOf(first, library.ArrSonarr), sameJudgement) {
			t.Errorf("sonarr copies after the re-evaluate = %v, want the first check's %v", sonarr, copiesOf(first, library.ArrSonarr))
		}
		radarr := healthstate.ComponentID(healthstate.KindArr, library.ArrRadarr)
		if _, open := p.openEpisode(t, radarr); open {
			t.Error("radarr has an open problem episode, want none for a disabled arr")
		}
		err := p.c.db.db.View(t.Context(), func(r *bolttable.ReadTx) error {
			facts, err := p.c.db.health.ArrFacts(r, library.ArrRadarr)
			if err == nil && facts.Configured {
				t.Errorf("radarr's walk facts = %+v, want not configured: the skipped check writes back no walk", facts)
			}
			return err
		})
		if err != nil {
			t.Fatal(err)
		}
	})

	t.Run("no save", func(t *testing.T) {
		up := newUpstreamFakes(t)
		p := newPassHarness(t, up, harnessOptions{feed: true})
		f := skipFixture()
		firstFullCheck(t, p, &f)
		p.clock.advance(time.Hour)
		f.serve(t, up, p.clock.now())
		ex := p.liveExecutor(t)
		submit(t, ex, passes.KindFull)
		run := p.lastRun(t)
		if run.Kind != passes.KindFull || (run.Result != passes.ResultOK && run.Result != passes.ResultDegraded) || !run.Compared ||
			slices.Contains(run.Reasons, passes.ReasonSettingsChanged) {
			t.Errorf("the full check = %s %q %v compared %t, want a full check that published and compared", run.Kind, run.Result, run.Reasons, run.Compared)
		}
		if w := ex.Work(); w.Running != nil || len(w.Queued) != 0 {
			t.Errorf("the executor's work once the check answered = %+v, want nothing running or queued", w)
		}
	})
}

// overtaken is a full check a save overtook: the check's run row, the
// revision after the save, and the upstream calls counted once it answered.
type overtaken struct {
	full  passes.Record
	rev   uint64
	calls int
}

// saveDuringFullCheck runs a full check on a live executor, runs save
// while the check's request to the fake held is parked, and returns once
// the re-evaluate the check's answer queued has finished.
func (p *passHarness) saveDuringFullCheck(t *testing.T, held string, save func()) overtaken {
	t.Helper()
	ex := p.liveExecutor(t)
	reached, release := p.up.hold(held)
	t.Cleanup(release)
	answered := make(chan trigger.Result, 1)
	go func() { answered <- submit(t, ex, passes.KindFull) }()
	within(t, reached, "the full check did not call "+held+" within a minute")
	var s overtaken
	save()
	s.rev = p.rev(t)
	release()
	if out := <-answered; !out.OK {
		t.Errorf("the overtaken full check answered %+v, want OK", out)
	}
	s.calls = p.up.networkCalls()
	runs := p.waitRuns(t, func(runs []passes.Record) bool {
		last := runs[len(runs)-1]
		return last.Kind == passes.KindReevaluate && !last.At.IsZero()
	})
	for _, r := range slices.Backward(runs) {
		if r.Kind == passes.KindFull {
			s.full = r
			return s
		}
	}
	t.Fatalf("no run row of the overtaken full check in %+v", runs)
	return s
}

// waitRuns polls the run rows until done holds of them, for at most a
// minute.
func (p *passHarness) waitRuns(t *testing.T, done func([]passes.Record) bool) []passes.Record {
	t.Helper()
	deadline := time.Now().Add(time.Minute)
	for {
		runs := p.runRows(t)
		if len(runs) > 0 && done(runs) {
			return runs
		}
		if time.Now().After(deadline) {
			t.Fatalf("the run rows did not settle within a minute: %+v", runs)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// wantSkippedForTheSave checks that s's full check finished skipped with
// settings-changed, judged nothing, and that nothing since the save wrote a
// pass input: the check dropped what it fetched, and the re-evaluate after
// it keeps the stored inputs.
func wantSkippedForTheSave(t *testing.T, p *passHarness, s *overtaken) {
	t.Helper()
	if r := s.full; r.Result != passes.ResultSkipped || !slices.Equal(r.Reasons, []string{passes.ReasonSettingsChanged}) || r.Compared || r.Counts.Judged != 0 {
		t.Errorf("the overtaken full check = %q %v compared %t judged %d, want skipped [%s] that judged nothing",
			r.Result, r.Reasons, r.Compared, r.Counts.Judged, passes.ReasonSettingsChanged)
	}
	for _, change := range p.changesSince(t, s.rev) {
		for _, sub := range change {
			if sub[0] >= store.Catalogue.Prefix && sub[0] <= store.SeadexTags.Prefix {
				t.Errorf("a write after the save put pass input subject %x, want the fetched inputs dropped", sub)
			}
		}
	}
}

// TestDisablingAnArrDropsItsCopies turns Radarr off with no pass running:
// the save's own re-judge drops Radarr's copies at once, and a full check
// whose every walk then fails brings none back and keeps Sonarr's.
func TestDisablingAnArrDropsItsCopies(t *testing.T) {
	up := newUpstreamFakes(t)
	p := newPassHarness(t, up, harnessOptions{feed: true})
	f := skipFixture()
	first := firstFullCheck(t, p, &f)
	if len(copiesOf(first, library.ArrRadarr)) == 0 {
		t.Fatal("the first full check judged no radarr copy")
	}
	saved := p.saveSettings(t, &settings.Connections{
		Sonarr: settings.Arr{Enabled: true, URL: up.sonarr.URL},
		Radarr: settings.Arr{URL: up.radarr.URL},
	})
	if !saved.Rejudges {
		t.Error("a save that turns radarr off did not re-judge")
	}
	sonarr := copiesOf(first, library.ArrSonarr)
	check := func(what string) {
		t.Helper()
		got := p.copies(t)
		if radarr := copiesOf(got, library.ArrRadarr); len(radarr) != 0 {
			t.Errorf("radarr copies %s = %v, want none", what, radarr)
		}
		if s := copiesOf(got, library.ArrSonarr); !maps.EqualFunc(s, sonarr, sameJudgement) {
			t.Errorf("sonarr copies %s = %v, want the first check's %v", what, s, sonarr)
		}
	}
	check("after the save")

	p.clock.advance(time.Hour)
	f.serve(t, up, p.clock.now())
	up.failLists(0, http.StatusServiceUnavailable, 0)
	p.runExecuted(t, passes.KindFull)
	check("after a full check whose every walk failed")
}

// TestATurnedOffArrKeepsItsLibraryUntilAFullCheckWalks turns Radarr off
// before a quick check and before an entry re-check, each of which
// publishes: neither deletes Radarr's stored library, so turning Radarr
// back on brings its copies back through the save's re-judge. A full check
// that walks Sonarr then deletes Radarr's library.
func TestATurnedOffArrKeepsItsLibraryUntilAFullCheckWalks(t *testing.T) {
	up := newUpstreamFakes(t)
	p := newPassHarness(t, up, harnessOptions{feed: true})
	f := skipFixture()
	first := firstFullCheck(t, p, &f)
	radarr := keySet(copiesOf(first, library.ArrRadarr))
	stored := slices.Sorted(maps.Keys(p.libraryItems(t, library.ArrRadarr)))
	if len(radarr) == 0 || len(stored) == 0 {
		t.Fatalf("the first full check left radarr copies %v and library %v, want both", radarr, stored)
	}
	turn := func(on bool) settings.Saved {
		t.Helper()
		return p.saveSettings(t, &settings.Connections{
			Sonarr: settings.Arr{Enabled: true, URL: up.sonarr.URL},
			Radarr: settings.Arr{Enabled: on, URL: up.radarr.URL},
		})
	}
	for _, pass := range []passes.Request{
		{Kind: passes.KindQuick},
		{Kind: passes.KindEntry, AniListIDs: []int{1}},
	} {
		turn(false)
		f.entries[1] += gib
		p.clock.advance(time.Hour)
		f.serve(t, up, p.clock.now())
		rev := p.rev(t)
		if rep := p.c.report(t.Context(), pass); rep.Failed || rep.Degraded != "" {
			t.Fatalf("the %s pass = %+v, want a clean pass", pass.Kind, rep)
		}
		if !wroteSubject(p.changesSince(t, rev), store.Catalogue.Prefix) {
			t.Fatalf("the %s pass stored no catalogue entry, want it to publish the entry SeaDex changed", pass.Kind)
		}
		if got := slices.Sorted(maps.Keys(p.libraryItems(t, library.ArrRadarr))); !slices.Equal(got, stored) {
			t.Errorf("radarr's library after the %s pass = %v, want the stored %v", pass.Kind, got, stored)
		}
		if saved := turn(true); !saved.Rejudges {
			t.Errorf("turning radarr back on after the %s pass did not re-judge", pass.Kind)
		}
		if got := keySet(copiesOf(p.copies(t), library.ArrRadarr)); !maps.Equal(got, radarr) {
			t.Errorf("radarr copies once it is back on after the %s pass = %v, want %v", pass.Kind, got, radarr)
		}
	}

	turn(false)
	p.clock.advance(time.Hour)
	f.serve(t, up, p.clock.now())
	if run := p.runExecuted(t, passes.KindFull); run.Result != passes.ResultOK {
		t.Fatalf("the full check = %s %v, want ok", run.Result, run.Reasons)
	}
	if got := p.libraryItems(t, library.ArrRadarr); len(got) != 0 {
		t.Errorf("radarr's library after a full check that walked sonarr = %v, want none", slices.Sorted(maps.Keys(got)))
	}
}

// wroteSubject reports whether any change of changes put a subject of the
// table prefix names.
func wroteSubject(changes [][]bolttable.Subject, prefix byte) bool {
	for _, change := range changes {
		if slices.ContainsFunc(change, func(sub bolttable.Subject) bool { return sub[0] == prefix }) {
			return true
		}
	}
	return false
}

// TestDisablingAnArrEndsItsProblem turns Radarr off while its walk is
// failing: the save's own revision deletes the arr's health rows and ends
// its open problem episode, and the next pass walks Radarr no more.
func TestDisablingAnArrEndsItsProblem(t *testing.T) {
	up := newUpstreamFakes(t)
	p := newPassHarness(t, up, harnessOptions{})
	f := skipFixture()
	f.serve(t, up, p.clock.now())
	up.failLists(0, 0, http.StatusServiceUnavailable)
	p.run(t.Context(), passes.KindFull)
	health := p.c.db.health
	radarr := healthstate.ComponentID(healthstate.KindArr, library.ArrRadarr)
	var open healthstate.Episode
	err := p.c.db.db.View(t.Context(), func(r *bolttable.ReadTx) error {
		var found bool
		var err error
		if open, found, err = health.OpenEpisode(r, radarr); err == nil && !found {
			t.Fatal("radarr's failed walk opened no problem episode")
		}
		return err
	})
	if err != nil {
		t.Fatal(err)
	}

	rev := p.rev(t)
	p.saveSettings(t, &settings.Connections{
		Sonarr: settings.Arr{Enabled: true, URL: up.sonarr.URL},
		Radarr: settings.Arr{URL: up.radarr.URL},
	})
	changes := p.changesSince(t, rev)
	if len(changes) != 1 {
		t.Fatalf("the save committed %d revisions, want one", len(changes))
	}
	var wrote []byte
	for _, sub := range changes[0] {
		wrote = append(wrote, sub[0])
	}
	for _, want := range []store.TableSpec{store.Settings, store.Conditions, store.Problems} {
		if !slices.Contains(wrote, want.Prefix) {
			t.Errorf("the save's revision wrote no %s.%s row, want the part, the deleted condition and the ended episode in one", want.Namespace.Name, want.Name)
		}
	}
	err = p.c.db.db.View(t.Context(), func(r *bolttable.ReadTx) error {
		if _, found, err := health.Condition(r, radarr); err != nil || found {
			t.Errorf("radarr's condition after the save: found %t, %v; want none", found, err)
		}
		if _, found, err := health.OpenEpisode(r, radarr); err != nil || found {
			t.Errorf("radarr's open episode after the save: found %t, %v; want none", found, err)
		}
		eps, err := health.Episodes(r, radarr)
		if err != nil {
			return err
		}
		i := slices.IndexFunc(eps, func(e healthstate.Episode) bool { return e.ID == open.ID })
		if i < 0 || eps[i].Ended.IsZero() {
			t.Errorf("radarr's episode %d after the save = %+v, want it ended", open.ID, eps)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}

	rep := p.run(t.Context(), passes.KindFull)
	if slices.ContainsFunc(rep.Skipped, func(s scout.SkippedArr) bool { return s.Arr == library.ArrRadarr }) {
		t.Errorf("the pass after the save skipped radarr (%+v), want radarr no longer walked", rep.Skipped)
	}
	err = p.c.db.db.View(t.Context(), func(r *bolttable.ReadTx) error {
		if _, found, err := health.OpenEpisode(r, radarr); err != nil || found {
			t.Errorf("radarr's open episode after the next pass: found %t, %v; want none", found, err)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}

// TestChecksSaveSwapsTheCadence: a Checks save moves the timer's cadence
// at once, to trigger-only or to the saved interval.
func TestChecksSaveSwapsTheCadence(t *testing.T) {
	p := newPassHarness(t, newUpstreamFakes(t), harnessOptions{})
	if got, want := p.c.cadence.Load(), passes.Scheduled(settings.DefaultQuickInterval); got != want {
		t.Fatalf("the cadence before any Checks save = %v, want the default %v", got, want)
	}
	p.saveSettings(t, &settings.Checks{TriggerOnly: true})
	if got := p.c.cadence.Load(); got != passes.TriggerOnly() {
		t.Errorf("the cadence after a trigger-only save = %v, want trigger-only", got)
	}
	p.saveSettings(t, &settings.Checks{QuickIntervalMinutes: 60})
	if got, want := p.c.cadence.Load(), passes.Scheduled(time.Hour); got != want {
		t.Errorf("the cadence after a 60-minute save = %v, want %v", got, want)
	}
}

// TestSavesReconfigureFromTheCommittedPart: the fetch configuration and
// the cadence move only with what a save committed. A Connections row that
// stops decoding after its save changes neither, and a part applied out of
// commit order is ignored. A save that moves an arr to a new path moves its
// gate's destinations there and keeps the gate's running hold.
func TestSavesReconfigureFromTheCommittedPart(t *testing.T) {
	up := newUpstreamFakes(t)
	p := newPassHarness(t, up, harnessOptions{})
	p.saveSettings(t, &settings.Checks{TriggerOnly: true})
	conn := p.saveSettings(t, &settings.Connections{
		Sonarr: settings.Arr{Enabled: true, URL: up.sonarr.URL},
		Radarr: settings.Arr{URL: up.radarr.URL},
	})
	corruptLiveRow(t, p.deps.path, `"connections":{`)
	p.saveSettings(t, &settings.Filters{ArrTagsExclude: []string{"4k"}})
	if got := p.c.fetch.arrs.walker.EnabledArrs(); !slices.Equal(got, []string{library.ArrSonarr}) {
		t.Errorf("the arrs walked after a Filters save beside the corrupt Connections row = %v, want the committed [sonarr]", got)
	}
	if got := p.c.cadence.Load(); got != passes.TriggerOnly() {
		t.Errorf("the cadence after a Filters save = %v, want the committed trigger-only", got)
	}

	p.c.fetch.committed(&settings.Connections{
		Sonarr: settings.Arr{Enabled: true, URL: up.sonarr.URL},
		Radarr: settings.Arr{Enabled: true, URL: up.radarr.URL},
	}, conn.Version-1, nil)
	if got := p.c.fetch.arrs.walker.EnabledArrs(); !slices.Equal(got, []string{library.ArrSonarr}) {
		t.Errorf("the arrs walked after an older Connections version applied late = %v, want the newer [sonarr]", got)
	}

	t.Run("a save to a new path keeps the hold", func(t *testing.T) {
		testNewPathKeepsTheHold(t)
	})
}

// testNewPathKeepsTheHold holds Sonarr's gate with a 429 and saves Sonarr at
// a new path: an attempt there meets the hold, one at the old path is
// refused before it is sent.
func testNewPathKeepsTheHold(t *testing.T) {
	up := newUpstreamFakes(t)
	p := newPassHarness(t, up, harnessOptions{})
	up.limitSonarr(120)
	if _, failures, err := p.c.fetch.arrs.walker.WalkSides(t.Context(), nil); err != nil || len(failures) != 1 {
		t.Fatalf("a walk over a 429 = %v, %v; want sonarr's side failed", failures, err)
	}
	held := p.c.gates.State(gates.Sonarr)
	if held.Until.IsZero() {
		t.Fatalf("sonarr's gate after a 429 = %+v, want a hold", held)
	}
	p.saveSettings(t, &settings.Connections{Sonarr: settings.Arr{Enabled: true, URL: up.sonarr.URL + "/sonarr"}})
	if got := p.c.gates.State(gates.Sonarr); !got.Until.Equal(held.Until) {
		t.Errorf("sonarr's gate after a save to a new path = %+v, want the hold until %v kept", got, held.Until)
	}
	rt := p.c.gates.Gate(gates.Sonarr).Wrap(http.DefaultTransport)
	for path, want := range map[string]error{"/sonarr/api/v3/series": callgate.ErrHeld, "/api/v3/series": callgate.ErrDestinationRefused} {
		req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, up.sonarr.URL+path, http.NoBody)
		if err != nil {
			t.Fatal(err)
		}
		resp, err := rt.RoundTrip(req)
		if err == nil {
			_ = resp.Body.Close()
		}
		if !errors.Is(err, want) {
			t.Errorf("an attempt at %s after the save = %v, want %v", path, err, want)
		}
	}
}

// TestCorruptConnectionsSkipsEveryArr restarts over a Connections row that
// no longer decodes: boot succeeds, and a full check skips both arrs, the
// way an arr whose walk fails is skipped, keeping their copies, the feed
// and their walk facts, instead of reading them as turned off.
func TestCorruptConnectionsSkipsEveryArr(t *testing.T) {
	up := newUpstreamFakes(t)
	p := newPassHarness(t, up, harnessOptions{feed: true})
	f := skipFixture()
	stored := firstFullCheck(t, p, &f)
	corruptLiveRow(t, p.deps.path, `"connections":{`)

	p.close(t)
	rec := capture.Default(t)
	p.reopen(t, harnessOptions{feed: true, noSeed: true})
	if got, ok := rec.AttrValueExact("settings part unreadable; every arr is skipped and keeps its last library until it is restored", "table"); !ok || got != "user.settings" {
		t.Errorf("start ERROR names table %q (logged %t), want user.settings", got, ok)
	}
	p.clock.advance(time.Hour)
	f.serve(t, up, p.clock.now())
	rev := p.rev(t)
	run := p.runExecuted(t, passes.KindFull)
	if run.Result != passes.ResultDegraded || !slices.Equal(run.Reasons, []string{string(scout.SkipSettingsUnreadable)}) || len(run.Skipped) != 2 {
		t.Errorf("the full check over the corrupt Connections row = %q %v skipping %+v, want degraded settings-unreadable skipping both arrs", run.Result, run.Reasons, run.Skipped)
	}
	wantOnlyRunAndHealthRows(t, p, rev, "the full check over the corrupt Connections row")
	if got := p.copies(t); !maps.EqualFunc(got, stored, func(a, b view.Copy) bool { return reflect.DeepEqual(a, b) }) {
		t.Errorf("copies after the full check = %v, want the last publish's %v", got, stored)
	}
	err := p.c.db.db.View(t.Context(), func(r *bolttable.ReadTx) error {
		for _, arr := range []string{library.ArrRadarr, library.ArrSonarr} {
			facts, err := p.c.db.health.ArrFacts(r, arr)
			if err != nil {
				return err
			}
			if !facts.Configured || facts.Walk != healthstate.WalkComplete {
				t.Errorf("%s's walk facts = %+v, want the last full check's: configured, complete", arr, facts)
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if got := healthstate.StoreFactsOf(p.c.db.db.Reader()).Corrupt; !slices.Equal(got, []string{"user.settings"}) {
		t.Errorf("the store component's corrupt tables = %v, want [user.settings]", got)
	}
}

// TestCorruptFiltersWalksNoArr restarts over a Filters row that no longer
// decodes: a full check closes before its walk, so no arr is asked for its
// list while the walk's settings are unread.
func TestCorruptFiltersWalksNoArr(t *testing.T) {
	up := newUpstreamFakes(t)
	p := newPassHarness(t, up, harnessOptions{})
	f := skipFixture()
	firstFullCheck(t, p, &f)
	p.saveSettings(t, &settings.Filters{ArrTagsExclude: []string{"4k"}})
	corruptLiveRow(t, p.deps.path, `"arr_tags_exclude":["4k"]`)
	p.reopen(t, harnessOptions{noSeed: true})
	p.clock.advance(time.Hour)
	f.serve(t, up, p.clock.now())
	calls := up.networkCalls()
	p.runExecuted(t, passes.KindFull)
	if n := up.networkCalls() - calls; n != 0 {
		t.Errorf("the full check over the corrupt Filters row made %d upstream calls, want none", n)
	}
}

// findingsOf is the finding identity of each copy in copies that holds one.
func findingsOf(copies map[view.Key]view.Copy) map[view.Key]string {
	out := map[view.Key]string{}
	for k, c := range copies {
		if c.Judged.Finding != "" {
			out[k] = c.Judged.Finding
		}
	}
	return out
}
