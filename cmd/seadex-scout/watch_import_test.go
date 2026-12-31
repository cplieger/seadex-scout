package main

import (
	"errors"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/cplieger/seadex-scout/internal/arrwalk"
	"github.com/cplieger/seadex-scout/internal/healthstate"
	"github.com/cplieger/seadex-scout/internal/library"
	"github.com/cplieger/seadex-scout/internal/passes"
	"github.com/cplieger/seadex-scout/internal/settings"
	"github.com/cplieger/seadex-scout/internal/store"
	"github.com/cplieger/seadex-scout/internal/view"
)

// importHarness is a composed app after a full check that found two films of
// another group than SeaDex lists.
type importHarness struct {
	*passHarness
	up   *upstreamFakes
	lib  libraryFixture
	film view.Key
}

func newImportHarness(t *testing.T) *importHarness {
	t.Helper()
	h := &importHarness{up: newUpstreamFakes(t), lib: libraryFixture{entries: map[int]int64{1001: gib, 1002: gib}, copies: []fixtureCopy{
		{ID: 1001, Group: otherGroup, Size: gib}, {ID: 1002, Group: otherGroup, Size: gib},
	}}}
	h.passHarness = newPassHarness(t, h.up, harnessOptions{})
	h.runComposedExecutor(t)
	h.lib.serve(t, h.up, h.clock.now())
	h.up.setReads(fakeSonarr, nil)
	h.up.setReads(fakeRadarr, nil)
	submit(t, h.c.ex, passes.KindFull)
	h.film = h.lib.copies[0].key()
	if got := h.action(t, h.film); got != "better_release" {
		t.Fatalf("before the import the film's action is %q, want better_release", got)
	}
	return h
}

func (h *importHarness) action(t *testing.T, k view.Key) string {
	t.Helper()
	return h.copies(t)[k].Judged.Action
}

// importBest is Radarr importing the listed release of the first film now.
func (h *importHarness) importBest(t *testing.T) {
	t.Helper()
	h.lib.copies[0].Group = bestGroup
	h.lib.serve(t, h.up, h.clock.now())
	h.up.addHistory(fakeRadarr, fakeHistory{Date: h.clock.now(), Event: "downloadFolderImported", DownloadID: "dl-1", Title: "Movie 1001", ID: 1, Item: 1001})
}

// roundSettles makes one round of the watch and wants it to have the one
// film checked, which takes its finding away and leaves the other's.
func (h *importHarness) roundSettles(t *testing.T) {
	t.Helper()
	before := len(h.runRows(t))
	h.clock.advance(time.Minute)
	h.watchRound(t)
	runs := h.waitRuns(t, func(runs []passes.Record) bool { return len(runs) > before && !runs[len(runs)-1].At.IsZero() })
	if last := runs[len(runs)-1]; last.Kind != passes.KindEntry || last.Result != passes.ResultOK || len(runs) != before+1 {
		t.Errorf("after the import the runs end with %s %q (%d new), want one entry check", last.Kind, last.Result, len(runs)-before)
	}
	if got := h.action(t, h.film); got == "better_release" {
		t.Error("the finding stands after the import of the release it names")
	}
	if got := h.action(t, h.lib.copies[1].key()); got != "better_release" {
		t.Errorf("the other film's action = %q, want it untouched", got)
	}
}

func TestAnImportSettlesItsFindingAtTheNextRound(t *testing.T) {
	t.Parallel()
	h := newImportHarness(t)
	h.clock.advance(time.Minute)
	h.watchRound(t)
	h.importBest(t)
	h.roundSettles(t)
}

// TestAFullCheckThatCouldNotReadTheArrLosesNoImport: it ran after the import
// and ended, but it never saw the title.
func TestAFullCheckThatCouldNotReadTheArrLosesNoImport(t *testing.T) {
	t.Parallel()
	h := newImportHarness(t)
	h.clock.advance(time.Minute)
	h.importBest(t)
	h.clock.advance(time.Minute)
	h.up.failLists(0, 0, http.StatusInternalServerError)
	submit(t, h.c.ex, passes.KindFull)
	if got := h.action(t, h.film); got != "better_release" {
		t.Fatalf("after the full check without Radarr the action is %q, want the finding kept", got)
	}
	h.up.failLists(0, 0, 0)
	h.roundSettles(t)
}

// TestAnotherRadarrErasesNothingBeforeAFullCheck: the address was changed to a
// Radarr without the film. An entry check finds it missing there, which says
// nothing of the film, and the timer owes a full check that will. A quick check
// in between lists nothing of that Radarr and changes nothing about it.
func TestAnotherRadarrErasesNothingBeforeAFullCheck(t *testing.T) {
	t.Parallel()
	h := newImportHarness(t)
	owner := h.ownerSession(t, time.Now())
	if w := h.dismiss(t, owner, h.film, h.copies(t)[h.film].Judged.ReleaseKey); w.Code != http.StatusOK {
		t.Fatalf("dismissing the finding = %d %s", w.Code, w.Body)
	}
	if h.c.fetch.fullCheckOwed(h.c.ex.LastFullFinished()) {
		t.Fatal("a full check is owed right after one")
	}
	h.clock.advance(time.Minute)
	h.saveSettings(t, &settings.Connections{
		Sonarr: settings.ArrConnection{Enabled: true, URL: settings.Address(h.up.sonarr.URL)},
		Radarr: settings.ArrConnection{Enabled: true, URL: settings.Address(strings.Replace(h.up.radarr.URL, "127.0.0.1", "localhost", 1))},
	})
	if !h.c.fetch.fullCheckOwed(h.c.ex.LastFullFinished()) {
		t.Error("no full check is owed after the address changed")
	}
	kept := h.lib
	h.lib.copies = h.lib.copies[1:]
	h.lib.serve(t, h.up, h.clock.now())
	h.lib = kept
	submit(t, h.c.ex, passes.KindQuick)
	if last := h.lastRun(t); last.Kind != passes.KindQuick || last.Result != passes.ResultOK {
		t.Fatalf("the quick check ended %s %q %v, want a quick check that is ok", last.Kind, last.Result, last.Reasons)
	}
	submitAny(t, h.c.ex, passes.Request{Kind: passes.KindEntry, Source: passes.SourceTimer, AniListIDs: []int{h.film.AniListID}})
	if _, ok := h.copies(t)[h.film]; !ok {
		t.Error("the entry check erased the film's copy")
	}
	if _, ok := h.dismissals(t)[h.film]; !ok {
		t.Error("the entry check erased the film's dismissal")
	}
}

// TestASaveSentAgainOwesNoOtherFullCheck: whoever lost the answer sends the save
// again, which only puts in force what is there, so the full check since then still counts.
func TestASaveSentAgainOwesNoOtherFullCheck(t *testing.T) {
	t.Parallel()
	h := newImportHarness(t)
	h.clock.advance(time.Minute)
	h.saveSettings(t, &settings.Connections{
		Sonarr: settings.ArrConnection{Enabled: true, URL: settings.Address(h.up.sonarr.URL)}, Radarr: settings.ArrConnection{Enabled: true, URL: settings.Address(h.up.radarr.URL), PublicURL: "https://radarr.example"},
	})
	h.clock.advance(time.Minute)
	submit(t, h.c.ex, passes.KindFull)
	h.clock.advance(time.Minute)
	if err := h.c.TakeOver(t.Context()); err != nil {
		t.Fatal(err)
	}
	if h.c.fetch.fullCheckOwed(h.c.ex.LastFullFinished()) {
		t.Error("another full check is owed")
	}
}

// TestATitleNeverReadWholeGoesWithItsArrsWord: Sonarr listed the series and never
// gave its episodes. Once it is deleted there, an entry check drops it.
func TestATitleNeverReadWholeGoesWithItsArrsWord(t *testing.T) {
	t.Parallel()
	p := newPassHarness(t, newUpstreamFakes(t), harnessOptions{})
	f := skipFixture()
	f.serve(t, p.up, p.clock.now())
	p.up.failEpisodes(http.StatusInternalServerError, 2)
	p.runComposedExecutor(t)
	submit(t, p.c.ex, passes.KindFull)
	if _, ok := p.libraryItems(t, library.ArrSonarr)[2]; !ok {
		t.Fatal("the series whose episodes failed is not stored")
	}
	f.copies = slices.Delete(f.copies, 1, 2)
	f.serve(t, p.up, p.clock.now())
	submitAny(t, p.c.ex, passes.Request{Kind: passes.KindEntry, Source: passes.SourceTimer, AniListIDs: []int{2}})
	if last := p.lastRun(t); last.Kind != passes.KindEntry || last.Result != passes.ResultOK {
		t.Errorf("the entry check ended %s %q %v, want an entry check that is ok", last.Kind, last.Result, last.Reasons)
	}
	if _, ok := p.libraryItems(t, library.ArrSonarr)[2]; ok {
		t.Error("the deleted series is still stored")
	}
}

// watchAsks makes rounds of the daemon's own watch loop and tells how many full checks a
// round asked for, each run to its end.
func (h *importHarness) watchAsks(t *testing.T) func() int {
	t.Helper()
	loop := watchLoop(h.c, nil)
	return func() int {
		t.Helper()
		before, began := len(h.runRows(t)), h.clock.now()
		h.watchRound(t)
		loop.After(t.Context(), began)
		runs := h.waitRuns(t, func(runs []passes.Record) bool {
			w := h.c.ex.Work()
			return w.Running == nil && len(w.Queued) == 0 && !runs[len(runs)-1].At.IsZero()
		})
		for _, r := range runs[before:] {
			if r.Kind != passes.KindFull {
				t.Errorf("the round asked for a %s check, want full ones alone", r.Kind)
			}
		}
		return len(runs) - before
	}
}

// radarrGoes is a tick of the watch that finds Radarr away.
// The tests below fail its list with a 500: five answers of 503 pause its gate, which goes
// by the time of the machine and not by the test's.
func (h *importHarness) radarrGoes(t *testing.T) {
	t.Helper()
	h.write(t, func(tx *store.Tx) error {
		return h.c.schema.health.ObserveArrWatch(tx, "radarr", healthstate.ArrWatchFacts{
			Failure: &arrwalk.ArrFailure{Code: arrwalk.FailureUnreachable}, FailingSince: h.clock.now(),
		}, h.clock.now())
	})
}

// TestAnArrThatAnswersAgainGetsAFullCheckAtOnce: a library a full check could not read is
// read as soon as the watch hears its arr, not a day later, and an arr that comes and
// goes starts no check after another.
func TestAnArrThatAnswersAgainGetsAFullCheckAtOnce(t *testing.T) {
	t.Parallel()
	h := newImportHarness(t)
	round := h.watchAsks(t)
	want := func(when string, n int) {
		t.Helper()
		if got := round(); got != n {
			t.Errorf("%s: the round asked for %d full checks, want %d", when, got, n)
		}
	}
	h.clock.advance(time.Minute)
	want("after a full check that read Radarr", 0)

	h.up.failLists(0, 0, http.StatusInternalServerError)
	h.clock.advance(time.Minute)
	submit(t, h.c.ex, passes.KindFull)
	h.clock.advance(time.Minute)
	want("Radarr answers the watch after its first library that could not be read", 1)
	h.clock.advance(time.Minute)
	want("the second one could not be read either", 0)

	h.radarrGoes(t)
	h.clock.advance(time.Minute)
	want("Radarr went and is back within the quarter of an hour", 0)
	h.clock.advance(passes.MinInterval)
	want("the quarter of an hour is over", 1)

	h.radarrGoes(t)
	h.clock.advance(passes.MinInterval)
	h.up.goesAway(library.ArrRadarr)
	want("Radarr is still away", 0)
	h.up.goesAway("")

	h.up.failLists(0, 0, 0)
	h.clock.advance(passes.MinInterval)
	want("Radarr went, is back and can be read", 1)
	h.clock.advance(passes.MinInterval)
	want("after a full check that read it", 0)
}

// TestAnArrThatComesAndGoesAsksFourTimes: its list always fails while its queue misses a
// round now and then. Each full check fetches all of SeaDex, so it gets four until its
// library was read.
func TestAnArrThatComesAndGoesAsksFourTimes(t *testing.T) {
	t.Parallel()
	h := newImportHarness(t)
	round := h.watchAsks(t)
	asks := func(rounds int) (n int) {
		t.Helper()
		for range rounds {
			h.radarrGoes(t)
			h.clock.advance(passes.MinInterval)
			n += round()
		}
		return n
	}
	h.up.failLists(0, 0, http.StatusInternalServerError)
	h.clock.advance(time.Minute)
	submit(t, h.c.ex, passes.KindFull)
	if n := asks(7); n != maxBackAsks {
		t.Errorf("asked for %d full checks in seven returns, want %d", n, maxBackAsks)
	}
}

// TestALibraryThatWasReadEndsTheCount: the four asks of before say nothing of the next
// time Radarr goes.
func TestALibraryThatWasReadEndsTheCount(t *testing.T) {
	t.Parallel()
	h := newImportHarness(t)
	at := h.clock.now()
	asked := map[string]backAsks{library.ArrRadarr: {at: at, n: maxBackAsks}}
	h.c.askWhenBack(t.Context(), at, asked)
	if got := asked[library.ArrRadarr]; got != (backAsks{at: at}) {
		t.Errorf("after a full check that read Radarr the count is %+v, want none, and the time of the last ask", got)
	}
}

// TestAnArrThatCameBackDuringTheCheckIsRead: Radarr failed in two full checks and came
// back while the second one was still at work, which is before that one's end.
func TestAnArrThatCameBackDuringTheCheckIsRead(t *testing.T) {
	t.Parallel()
	h := newImportHarness(t)
	round := h.watchAsks(t)
	h.up.failLists(0, 0, http.StatusInternalServerError)
	for range 2 {
		h.clock.advance(time.Hour)
		submit(t, h.c.ex, passes.KindFull)
	}
	last := h.runRows(t)
	check := &last[len(last)-1]
	h.write(t, func(tx *store.Tx) error {
		// The check of the harness ends in the moment it began, so give it a length.
		if _, err := tx.Exec("update runs set started_at = started_at - 60000 where id = ?", check.ID); err != nil {
			return err
		}
		return h.c.schema.health.ObserveArrWatch(tx, "radarr", healthstate.ArrWatchFacts{AnswersSince: check.At.Add(-30 * time.Second)}, h.clock.now())
	})
	h.up.failLists(0, 0, 0)
	h.clock.advance(time.Minute)
	if n := round(); n != 1 {
		t.Errorf("the round after the check asked for %d full checks, want 1", n)
	}
}

// TestAQuickCheckThatRanAFullOneCountsAsOne: the first check after a restart is a
// quick one that walks the library in its place. When Radarr was still starting then,
// the next full check comes as soon as it answers.
func TestAQuickCheckThatRanAFullOneCountsAsOne(t *testing.T) {
	t.Parallel()
	h := newImportHarness(t)
	h.reopen(t, harnessOptions{})
	h.runComposedExecutor(t)
	h.clock.advance(time.Hour)
	h.up.failLists(0, 0, http.StatusInternalServerError)
	submit(t, h.c.ex, passes.KindQuick)
	runs := h.runRows(t)
	if last := runs[len(runs)-1]; last.Kind != passes.KindFull || !slices.Equal(unreadArrs(&last), []string{"radarr"}) {
		t.Fatalf("the first check after the restart is recorded as %s with %v skipped, want a full one that could not read Radarr", last.Kind, last.Skipped)
	}
	h.clock.advance(time.Minute)
	h.up.failLists(0, 0, 0)
	if n := h.watchAsks(t)(); n != 1 {
		t.Errorf("the round asked for %d full checks once Radarr answers, want 1", n)
	}
}

// TestASaveOfAnotherAddressForgetsTheOldFailure: how long the old server has been away
// says nothing of the server the settings name now.
func TestASaveOfAnotherAddressForgetsTheOldFailure(t *testing.T) {
	t.Parallel()
	p := newPassHarness(t, newUpstreamFakes(t), harnessOptions{})
	health, now := p.c.schema.health, p.clock.now()
	p.write(t, func(tx *store.Tx) (err error) {
		for _, arr := range []string{library.ArrSonarr, library.ArrRadarr} {
			err = errors.Join(err, health.ObserveArrWatch(tx, arr, healthstate.ArrWatchFacts{
				Failure: &arrwalk.ArrFailure{Code: arrwalk.FailureUnreachable}, FailingSince: now.Add(-2 * time.Hour), Failing: true,
			}, now))
		}
		return err
	})
	conn := p.c.inForce.connections
	conn.Sonarr.URL = settings.Address(strings.Replace(string(conn.Sonarr.URL), "127.0.0.1", "localhost", 1))
	p.saveSettings(t, &conn)
	p.read(t, func(r *store.ReadTx) error {
		if f, known, err := health.ArrWatchFacts(r, library.ArrSonarr); known || err != nil {
			t.Errorf("Sonarr at its new address = %+v, %v; want nothing known", f, err)
		}
		if f, known, err := health.ArrWatchFacts(r, library.ArrRadarr); !known || !f.Failing || err != nil {
			t.Errorf("Radarr, whose address stayed = %+v (known %t), %v; want it failing", f, known, err)
		}
		return nil
	})
}

// submitAny runs req to its end, whatever it is.
func submitAny(t *testing.T, ex *passes.Executor, req passes.Request) {
	t.Helper()
	ticket, err := ex.Submit(req)
	if err != nil {
		t.Fatal(err)
	}
	<-ticket.Result()
}
