package main

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"maps"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/cplieger/go/callgate"
	"github.com/cplieger/go/core/masked"
	"github.com/cplieger/go/core/slogx/capture"
	"github.com/cplieger/go/scheduler/v3/trigger"
	"github.com/cplieger/seadex-scout/internal/gates"
	"github.com/cplieger/seadex-scout/internal/healthstate"
	"github.com/cplieger/seadex-scout/internal/library"
	"github.com/cplieger/seadex-scout/internal/passes"
	"github.com/cplieger/seadex-scout/internal/settings"
	"github.com/cplieger/seadex-scout/internal/store"
	"github.com/cplieger/seadex-scout/internal/view"
	"github.com/cplieger/seadex-scout/internal/wire"
)

// TestASaveDuringAPassPublishesNothing commits a save while a full check
// fetches: the check's publish writes only its finish, skipped with
// settings_changed, and the re-evaluate the executor queues after it judges
// the stored inputs under the saved part without an upstream call. A check
// no save overtook publishes and queues nothing.
func TestASaveDuringAPassPublishesNothing(t *testing.T) {
	t.Parallel()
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

		s := p.saveDuringFullCheck(t, fakeSonarr, func() { p.saveSettings(t, &settings.Filters{RequireDualAudio: true}) })
		wantSkippedForTheSave(t, p, &s)
		got := p.copies(t)
		for _, k := range unlisted {
			if c := got[k]; c.Judged.Action != string(wire.ActionNoneFiltered) || c.Judged.Finding != "" {
				t.Errorf("%v after the re-evaluate = %q finding %q; want %s with no finding, as the saved filter judges it", k, c.Judged.Action, c.Judged.Finding, wire.ActionNoneFiltered)
			}
		}
		if got, want := p.viewMeta(t).Filters, p.c.fetch.applied.filtersTag; got != want {
			t.Errorf("view_meta names the filters %q, want the saved %q", got, want)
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
				Sonarr: settings.ArrConnection{Enabled: true, URL: settings.Address(up.sonarr.URL)},
				Radarr: settings.ArrConnection{URL: settings.Address(up.radarr.URL)},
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
		if c, found := p.component(t, radarr); found {
			t.Errorf("radarr's health = %+v, want none: the skipped check writes back no walk", c)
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

// overtaken is a full check a save overtook: the check's run row, the pass
// inputs stored after the save, and the upstream calls counted once it answered.
type overtaken struct {
	full   passes.Record
	inputs string
	calls  int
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
	s.inputs = p.rows(t, inputTables...)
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
// settings_changed, judged nothing, and that nothing since the save wrote a
// pass input: the check dropped what it fetched, and the re-evaluate after
// it keeps the stored inputs.
func wantSkippedForTheSave(t *testing.T, p *passHarness, s *overtaken) {
	t.Helper()
	if r := s.full; r.Result != passes.ResultSkipped || !slices.Equal(r.Reasons, []string{passes.ReasonSettingsChanged}) || r.Compared || r.Counts.Judged != 0 {
		t.Errorf("the overtaken full check = %q %v compared %t judged %d, want skipped [%s] that judged nothing",
			r.Result, r.Reasons, r.Compared, r.Counts.Judged, passes.ReasonSettingsChanged)
	}
	if d := lineDiff(s.inputs, p.rows(t, inputTables...)); d != "" {
		t.Errorf("a write after the save changed a pass input, want the fetched inputs dropped: %s", d)
	}
}

// TestDisablingAnArrDropsItsCopies turns Radarr off with no pass running:
// the save's own re-judge drops Radarr's copies at once, and a full check
// whose every walk then fails brings none back and keeps Sonarr's.
func TestDisablingAnArrDropsItsCopies(t *testing.T) {
	t.Parallel()
	up := newUpstreamFakes(t)
	p := newPassHarness(t, up, harnessOptions{feed: true})
	f := skipFixture()
	first := firstFullCheck(t, p, &f)
	if len(copiesOf(first, library.ArrRadarr)) == 0 {
		t.Fatal("the first full check judged no radarr copy")
	}
	p.saveSettings(t, &settings.Connections{
		Sonarr: settings.ArrConnection{Enabled: true, URL: settings.Address(up.sonarr.URL)},
		Radarr: settings.ArrConnection{URL: settings.Address(up.radarr.URL)},
	})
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
	t.Parallel()
	up := newUpstreamFakes(t)
	p := newPassHarness(t, up, harnessOptions{feed: true})
	f := skipFixture()
	first := firstFullCheck(t, p, &f)
	radarr := keySet(copiesOf(first, library.ArrRadarr))
	stored := slices.Sorted(maps.Keys(p.libraryItems(t, library.ArrRadarr)))
	if len(radarr) == 0 || len(stored) == 0 {
		t.Fatalf("the first full check left radarr copies %v and library %v, want both", radarr, stored)
	}
	turn := func(on bool) {
		t.Helper()
		p.saveSettings(t, &settings.Connections{
			Sonarr: settings.ArrConnection{Enabled: true, URL: settings.Address(up.sonarr.URL)},
			Radarr: settings.ArrConnection{Enabled: on, URL: settings.Address(up.radarr.URL)},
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
		before := p.rows(t, "catalogue")
		if rep := p.c.scout.Run(t.Context(), pass); rep.Failed || rep.Degraded != "" {
			t.Fatalf("the %s pass = %+v, want a clean pass", pass.Kind, rep)
		}
		if p.rows(t, "catalogue") == before {
			t.Fatalf("the %s pass stored no catalogue entry, want it to publish the entry SeaDex changed", pass.Kind)
		}
		if got := slices.Sorted(maps.Keys(p.libraryItems(t, library.ArrRadarr))); !slices.Equal(got, stored) {
			t.Errorf("radarr's library after the %s pass = %v, want the stored %v", pass.Kind, got, stored)
		}
		turn(true)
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

// TestDisablingAnArrEndsItsProblem turns Radarr off while its walk is
// failing: the save itself deletes Radarr's health row, which ends the
// problem, and the next pass walks Radarr no more.
func TestDisablingAnArrEndsItsProblem(t *testing.T) {
	t.Parallel()
	up := newUpstreamFakes(t)
	p := newPassHarness(t, up, harnessOptions{})
	f := skipFixture()
	f.serve(t, up, p.clock.now())
	up.failLists(0, 0, http.StatusServiceUnavailable)
	p.run(t.Context(), passes.KindFull)
	radarr := healthstate.ComponentID(healthstate.KindArr, library.ArrRadarr)
	if c, _ := p.component(t, radarr); c.Verdict.State != healthstate.Failing {
		t.Fatalf("radarr's health after its failed walk = %+v, want failing", c)
	}

	rev := p.rev(t)
	p.saveSettings(t, &settings.Connections{
		Sonarr: settings.ArrConnection{Enabled: true, URL: settings.Address(up.sonarr.URL)},
		Radarr: settings.ArrConnection{URL: settings.Address(up.radarr.URL)},
	})
	if got := p.rev(t); got != rev+1 {
		t.Fatalf("the save made %d writes, want one", got-rev)
	}
	if c, found := p.component(t, radarr); found {
		t.Errorf("radarr's health after the save = %+v, want none", c)
	}

	if rep := p.run(t.Context(), passes.KindFull); rep.Failed || rep.Degraded != "" {
		t.Errorf("the pass after the save = %+v, want a clean one that walks radarr no longer", rep)
	}
	if c, _ := p.component(t, radarr); c.Verdict.State != healthstate.NotConfigured {
		t.Errorf("radarr's health after the next pass = %+v, want not configured", c)
	}
}

// TestChecksSaveSwapsTheCadence: a Checks save moves the timer's cadence
// at once, to trigger-only or to the saved interval.
func TestChecksSaveSwapsTheCadence(t *testing.T) {
	t.Parallel()
	p := newPassHarness(t, newUpstreamFakes(t), harnessOptions{})
	if got, want := p.c.cadence.Load(), passes.Scheduled(15*time.Minute); got != want {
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

// TestASectionThatNoLongerReadsStaysInForce: one that
// stops decoding after its save changes nothing at the save of another. A save that moves an arr to
// a new path moves its gate's destinations there and keeps the gate's
// running hold.
func TestASectionThatNoLongerReadsStaysInForce(t *testing.T) {
	t.Parallel()
	up := newUpstreamFakes(t)
	p := newPassHarness(t, up, harnessOptions{})
	p.saveSettings(t, &settings.Checks{TriggerOnly: true})
	p.saveSettings(t, &settings.Connections{
		Sonarr: settings.ArrConnection{Enabled: true, URL: settings.Address(up.sonarr.URL)},
		Radarr: settings.ArrConnection{URL: settings.Address(up.radarr.URL)},
	})
	p.breakSection(t, settings.SectionSonarr)
	p.saveSettings(t, &settings.Filters{ArrTagsExclude: []settings.ArrTag{"4k"}})
	if got := p.c.fetch.arrs.walker.EnabledArrs(); !slices.Equal(got, []string{library.ArrSonarr}) {
		t.Errorf("the arrs walked after a Filters save beside the broken section = %v, want the committed [sonarr]", got)
	}
	if got := p.c.cadence.Load(); got != passes.TriggerOnly() {
		t.Errorf("the cadence after a Filters save = %v, want the committed trigger-only", got)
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
	held := p.c.fetch.gates.State(gates.Sonarr)
	if held.Until.IsZero() {
		t.Fatalf("sonarr's gate after a 429 = %+v, want a hold", held)
	}
	p.saveSettings(t, &settings.Connections{Sonarr: settings.ArrConnection{Enabled: true, URL: settings.Address(up.sonarr.URL + "/sonarr")}})
	if got := p.c.fetch.gates.State(gates.Sonarr); !got.Until.Equal(held.Until) {
		t.Errorf("sonarr's gate after a save to a new path = %+v, want the hold until %v kept", got, held.Until)
	}
	rt := p.c.fetch.gates.Gate(gates.Sonarr).Wrap(http.DefaultTransport)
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

// TestABrokenSectionFailsTheCheck: while the app runs, a section that no longer reads
// counts as it was, for a check and for the pages. After a restart nobody knows it: the
// start names it, and a full check fails, asks no app for its library and changes nothing
// that is stored.
func TestABrokenSectionFailsTheCheck(t *testing.T) {
	for part, says := range map[string]string{
		settings.SectionSonarr:  "every check fails until they are saved again",
		settings.SectionFilters: "every check fails until they are saved again",
		settings.SectionIndexer: "every check fails and the Torznab feed is not served until they are saved again",
	} {
		t.Run(part, func(t *testing.T) {
			up := newUpstreamFakes(t)
			p := newPassHarness(t, up, harnessOptions{feed: true})
			f := skipFixture()
			firstFullCheck(t, p, &f)
			if part == settings.SectionFilters {
				p.saveSettings(t, &settings.Filters{ArrTagsExclude: []settings.ArrTag{"4k"}})
			}
			p.breakSection(t, part)
			p.clock.advance(time.Hour)
			f.serve(t, up, p.clock.now())
			if run := p.runExecuted(t, passes.KindFull); run.Result != passes.ResultOK {
				t.Errorf("the full check while the values from before are known = %q %v, want it to go by them", run.Result, run.Reasons)
			}
			if w := p.call(t, p.ownerSession(t, time.Now()), http.MethodGet, "/api/library", nil); w.Code != http.StatusOK {
				t.Errorf("the library beside the section that no longer reads = %d %s", w.Code, w.Body)
			}
			rec := capture.Default(t)
			p.reopen(t, harnessOptions{feed: true, noSeed: true})
			if got, _ := rec.AttrValueExact("settings.section.unread", "section"); got != part || !rec.HasAttr("settings.section.unread", "detail", says) {
				t.Errorf("the start's ERROR names the section %q, want %s and %q: %v", got, part, says, rec.Records())
			}
			p.clock.advance(time.Hour)
			f.serve(t, up, p.clock.now())
			kept := append([]string{"copies", "feed_items", "feed_owners", "feed_offers", "alerts"}, inputTables...)
			before, lists := p.rows(t, kept...), up.fakeCalls(fakeSonarr)+up.fakeCalls(fakeRadarr)
			if run := p.runExecuted(t, passes.KindFull); run.Result != passes.ResultFailed {
				t.Errorf("the full check = %q %v, want failed", run.Result, run.Reasons)
			}
			if n := up.fakeCalls(fakeSonarr) + up.fakeCalls(fakeRadarr) - lists; n != 0 {
				t.Errorf("the full check made %d calls to Sonarr and Radarr, want none", n)
			}
			if d := lineDiff(before, p.rows(t, kept...)); d != "" {
				t.Errorf("the full check changed %s", d)
			}
		})
	}
}

// TestACorrectedAddressForgetsTheRefusal: what answered at the old address
// turned the key off. At the new address the same key is sent again.
func TestACorrectedAddressForgetsTheRefusal(t *testing.T) {
	t.Parallel()
	up := newUpstreamFakes(t)
	p := newPassHarness(t, up, harnessOptions{})
	owner := p.ownerSession(t, time.Now())
	f := skipFixture()
	firstFullCheck(t, p, &f)
	p.startWithSonarrsKeyOff(t)
	p.saveSettings(t, &settings.Connections{
		Sonarr: settings.ArrConnection{Enabled: true, URL: settings.Address(strings.Replace(up.sonarr.URL, "127.0.0.1", "localhost", 1))},
		Radarr: settings.ArrConnection{Enabled: true, URL: settings.Address(up.radarr.URL)},
	})
	if v := p.keyVerdict(t, owner, settings.SecretSonarrAPIKey); v.Verdict != wire.KeyAccepted {
		t.Errorf("Sonarr's key at the corrected address = %+v, want accepted", v)
	}
}

// storeOff stores that gate turned key off, as the third refusal in a row does. The waits
// between those are longer than a test.
func (p *passHarness) storeOff(t *testing.T, gate string, key masked.Secret) {
	t.Helper()
	sum := sha256.Sum256([]byte(key.Reveal()))
	p.write(t, func(tx *store.Tx) error {
		_, err := tx.Exec("insert into gate_disables (gate, fingerprint, reason, status, at) values (?, ?, ?, 401, ?)",
			gate, hex.EncodeToString(sum[:]), callgate.DisableRepeated, store.MillisOf(p.clock.now()))
		return err
	})
}

// startWithSonarrsKeyOff starts p again after Sonarr refused its key three times in a row.
func (p *passHarness) startWithSonarrsKeyOff(t *testing.T) {
	t.Helper()
	p.storeOff(t, gates.Sonarr, harnessKeys.outbound()[settings.SecretSonarrAPIKey].Value)
	p.reopen(t, harnessOptions{noSeed: true})
	if got := p.c.fetch.gates.State(gates.Sonarr); got.Code != callgate.StateCredentialDisabled {
		t.Fatalf("Sonarr's gate after the start = %+v, want the key off", got)
	}
}

// TestACrashAfterACorrectedAddressForgetsTheRefusal: the save is on the disk, and the
// process ends before it is in force. The next start sends the key to the new address.
func TestACrashAfterACorrectedAddressForgetsTheRefusal(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		gate   string
		key    func() masked.Secret
		moved  func(up *upstreamFakes) any
		second bool
	}{
		"an arr": {gates.Sonarr, func() masked.Secret { return harnessKeys.outbound()[settings.SecretSonarrAPIKey].Value }, func(up *upstreamFakes) any {
			return &settings.Connections{
				Sonarr: settings.ArrConnection{Enabled: true, URL: settings.Address(up.sonarr.URL + "/sonarr")},
				Radarr: settings.ArrConnection{Enabled: true, URL: settings.Address(up.radarr.URL)},
			}
		}, false},
		"a tracker": {gates.ProwlarrNyaa, func() masked.Secret { return harnessKeys.outbound()[settings.SecretProwlarrKey].Value }, func(up *upstreamFakes) any {
			return &settings.Indexer{NyaaTorznabURL: settings.TorznabAddress(up.prowlarr.URL + "/7/api")}
		}, false},
		"an arr that stays": {gates.Sonarr, func() masked.Secret { return harnessKeys.outbound()[settings.SecretSonarrAPIKey].Value }, func(up *upstreamFakes) any {
			return &settings.Connections{Sonarr: settings.ArrConnection{Enabled: true, URL: settings.Address(up.sonarr.URL)}}
		}, true},
	} {
		t.Run(name, func(t *testing.T) {
			up := newUpstreamFakes(t)
			p := newPassHarness(t, up, harnessOptions{feed: true})
			p.storeOff(t, tc.gate, tc.key())
			if _, err := p.commitSettings(t.Context(), tc.moved(up)); err != nil {
				t.Fatal(err)
			}
			p.reopen(t, harnessOptions{feed: true, noSeed: true})
			at, err := p.c.fetch.gates.DisabledAt(t.Context(), tc.gate, tc.key())
			if err != nil || at.IsZero() == tc.second {
				t.Errorf("the key's disable record after the start = %v, %v; want it kept: %t", at, err, tc.second)
			}
		})
	}
}

// TestANewKeyIsRedactedBeforeItIsSent: when the new clients are made, the log and the
// answers already know the key as a secret.
func TestANewKeyIsRedactedBeforeItIsSent(t *testing.T) {
	t.Parallel()
	const fresh = "a-made-up-new-sonarr-key"
	up := newUpstreamFakes(t)
	p := newPassHarness(t, up, harnessOptions{})
	asked := 0
	p.c.fetch.now = func() time.Time {
		asked++
		if got := p.c.secrets.text("Sonarr said " + fresh); strings.Contains(got, fresh) {
			t.Errorf("while the clients are made the new key still reads %q", got)
		}
		return p.clock.now()
	}
	p.saveSettings(t, &settings.Connections{
		Sonarr: settings.ArrConnection{Enabled: true, URL: settings.Address(up.sonarr.URL)},
		Radarr: settings.ArrConnection{Enabled: true, URL: settings.Address(up.radarr.URL)},
	}, string(settings.SecretSonarrAPIKey), fresh)
	if asked == 0 {
		t.Fatal("nothing asked the clock while the save was taken over, so nothing was looked at")
	}
}

// TestKeepDaysDecideWhatGoes: a finished check goes by the setting. One that is out of its
// range or cannot be read deletes nothing, and the start says so. Another field that is wrong
// keeps nothing from going.
func TestKeepDaysDecideWhatGoes(t *testing.T) {
	const day = 24 * time.Hour
	for name, tc := range map[string]struct {
		body   string
		left   int
		unread bool
	}{
		"seven days":     {`{"quick_interval_minutes":15,"keep_days":7,"trigger_only":false}`, 1, false},
		"three years":    {`{"quick_interval_minutes":15,"keep_days":1096,"trigger_only":false}`, 3, false},
		"the first 90":   {`{}`, 2, false},
		"no days":        {`{"keep_days":0}`, 3, true},
		"no interval":    {`{"quick_interval_minutes":0}`, 2, true},
		"no form at all": {`[1]`, 3, true},
	} {
		t.Run(name, func(t *testing.T) {
			p := newPassHarness(t, newUpstreamFakes(t), harnessOptions{})
			p.saveSettings(t, &settings.Checks{QuickIntervalMinutes: 30})
			now := p.clock.now()
			p.write(t, func(tx *store.Tx) error {
				_, err := tx.Exec("update settings_sections set body = ? where name = ?", tc.body, settings.SectionChecks)
				for i, age := range []time.Duration{day, 30 * day, 400 * day} {
					rec := passes.Record{ID: uint64(i + 1), Kind: passes.KindQuick, Trigger: passes.SourceTimer, Queued: now.Add(-age), Started: now.Add(-age)}
					rec.At, rec.Result = now.Add(-age), passes.ResultOK
					_, ferr := p.deps.schema.runs.Finish(tx, &rec)
					err = errors.Join(err, ferr)
				}
				return err
			})
			p.c.db.db.RunCare(t.Context(), now, func() {})
			if got := len(p.runRows(t)); got != tc.left {
				t.Errorf("%d finished checks left, want %d", got, tc.left)
			}
			rec := capture.Default(t)
			p.reopen(t, harnessOptions{noSeed: true})
			if n := rec.Count("settings.section.unread"); (n == 1) != tc.unread || tc.unread && !rec.HasAttr("settings.section.unread", "detail", "the default schedule applies and a keep_days that cannot be read deletes nothing until they are saved again") {
				t.Errorf("the start said %d times that the section is unreadable, want it said: %t", n, tc.unread)
			}
			if got := p.c.cadence.Load(); tc.unread && got != passes.Scheduled(15*time.Minute) {
				t.Errorf("the cadence beside an unreadable section = %v, want the default", got)
			}
		})
	}
}

// TestAShorterHistoryWaitsADay: for a day after a save of fewer days nothing goes, so
// whoever has mistyped the number sets it right.
func TestAShorterHistoryWaitsADay(t *testing.T) {
	t.Parallel()
	p := newPassHarness(t, newUpstreamFakes(t), harnessOptions{})
	c := p.ownerSession(t, time.Now())
	now := p.clock.now()
	p.write(t, func(tx *store.Tx) error {
		rec := passes.Record{ID: 1, Kind: passes.KindQuick, Trigger: passes.SourceTimer, Started: now.AddDate(0, 0, -30)}
		rec.At, rec.Result = rec.Started, passes.ResultOK
		_, err := p.deps.schema.runs.Finish(tx, &rec)
		return err
	})
	is := section[settings.Checks](t, p, c, settings.SectionChecks)
	if w := p.putSection(t, c, settings.SectionChecks, is.Tag, settings.Checks{QuickIntervalMinutes: 15, KeepDays: 7}); w.Code != http.StatusOK {
		t.Fatalf("the save = %d %s", w.Code, w.Body)
	}
	care := func() int {
		p.c.db.db.RunCare(t.Context(), now, func() {})
		return len(p.runRows(t))
	}
	if n := care(); n != 1 {
		t.Errorf("%d checks left right after the save, want the one of 30 days ago", n)
	}
	p.write(t, func(tx *store.Tx) error {
		_, err := tx.Exec("update settingsapi_shorter set saved_at = ?", time.Now().Add(-25*time.Hour).UnixMilli())
		return err
	})
	if n := care(); n != 0 {
		t.Errorf("%d checks left a day later, want none", n)
	}
}

// TestASaveThatIsTakenBackLeavesNothing: the judging after the save fails, so the save is
// taken back whole, and nobody hears of one.
func TestASaveThatIsTakenBackLeavesNothing(t *testing.T) {
	up := newUpstreamFakes(t)
	p := newPassHarness(t, up, harnessOptions{})
	f := skipFixture()
	firstFullCheck(t, p, &f)
	p.clock.advance(time.Minute)
	c := p.ownerSession(t, time.Now())
	before := section[settings.Filters](t, p, c, settings.SectionFilters)
	p.write(t, func(tx *store.Tx) error {
		_, err := tx.Exec("create trigger made_up before update on copies begin select raise(abort, 'made up'); end")
		return err
	})
	rec := capture.Default(t)
	next := wholeFilters(&settings.Filters{Ignore: settings.Ignored{2}, ArrTagsExclude: []settings.ArrTag{"4k"}, ExcludeRemux: true, RequireDualAudio: true})
	save := func() int { return p.putSection(t, c, settings.SectionFilters, before.Tag, next).Code }
	if code := save(); code != http.StatusInternalServerError {
		t.Fatalf("the save = %d, want it to fail with the judging", code)
	}
	if n := rec.CountExact("settings.section.saved"); n != 0 {
		t.Errorf("the save that was taken back is in the log %d times", n)
	}
	owed := p.c.fetch.fullAskedAt().After(p.clock.now().Add(-time.Second))
	if got := section[settings.Filters](t, p, c, settings.SectionFilters); got.Tag != before.Tag || owed || len(p.c.fetch.arrs.tags.exclude) != 0 {
		t.Errorf("after it the section is %+v, a full check owed %t, the tags %v; want all as before", got, owed, p.c.fetch.arrs.tags.exclude)
	}
	p.write(t, func(tx *store.Tx) error { _, err := tx.Exec("drop trigger made_up"); return err })
	if code := save(); code != http.StatusOK || rec.CountExact("settings.section.saved") != 1 {
		t.Errorf("the same save then = %d and %d lines, want 200 and one", code, rec.CountExact("settings.section.saved"))
	}
}
