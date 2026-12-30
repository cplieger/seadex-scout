package main

import (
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
	h := newImportHarness(t)
	h.clock.advance(time.Minute)
	h.watchRound(t)
	h.importBest(t)
	h.roundSettles(t)
}

// TestAFullCheckThatCouldNotReadTheArrLosesNoImport: it ran after the import
// and ended, but it never saw the title.
func TestAFullCheckThatCouldNotReadTheArrLosesNoImport(t *testing.T) {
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
		Sonarr: settings.Arr{Enabled: true, URL: h.up.sonarr.URL},
		Radarr: settings.Arr{Enabled: true, URL: strings.Replace(h.up.radarr.URL, "127.0.0.1", "localhost", 1)},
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
// again, which changes nothing, so the full check since then still counts.
func TestASaveSentAgainOwesNoOtherFullCheck(t *testing.T) {
	h := newImportHarness(t)
	h.clock.advance(time.Minute)
	save := h.settingsSave(t, &settings.Connections{
		Sonarr: settings.Arr{Enabled: true, URL: h.up.sonarr.URL}, Radarr: settings.Arr{Enabled: true, URL: h.up.radarr.URL, PublicURL: "https://radarr.example"},
	}, settings.SecretEdit{})
	save.Against.Attempt = "made-up-attempt"
	for _, when := range []string{"the save", "the same save again"} {
		if _, err := h.c.SaveSettings(t.Context(), save); err != nil {
			t.Fatalf("%s: %v", when, err)
		}
		if when == "the save" {
			h.clock.advance(time.Minute)
			submit(t, h.c.ex, passes.KindFull)
			h.clock.advance(time.Minute)
		}
	}
	if h.c.fetch.fullCheckOwed(h.c.ex.LastFullFinished()) {
		t.Error("another full check is owed")
	}
}

// TestATitleNeverReadWholeGoesWithItsArrsWord: Sonarr listed the series and never
// gave its episodes. Once it is deleted there, an entry check drops it.
func TestATitleNeverReadWholeGoesWithItsArrsWord(t *testing.T) {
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

// TestAnArrThatAnswersAgainGetsAFullCheckEarly: the next full check comes once the
// watch has heard Radarr again since the one that could not read it, and not a day
// later. When that one cannot read it either, another waits for the next return.
func TestAnArrThatAnswersAgainGetsAFullCheckEarly(t *testing.T) {
	h := newImportHarness(t)
	want := func(when string, want bool) {
		t.Helper()
		if got := h.c.fullDue(t.Context(), h.clock.now()); got != want {
			t.Errorf("%s: a full check is due = %t, want %t", when, got, want)
		}
	}
	later := func(lists int, down bool) {
		t.Helper()
		h.clock.advance(5 * time.Minute)
		h.up.failLists(0, 0, lists)
		if !down {
			h.watchRound(t)
			return
		}
		h.write(t, func(tx *store.Tx) error {
			return h.c.schema.health.ObserveArrWatch(tx, "radarr", healthstate.ArrWatchFacts{
				Failure: &arrwalk.ArrFailure{Code: arrwalk.FailureUnreachable}, FailingSince: h.clock.now(), Failing: down,
			}, h.clock.now())
		})
	}
	full := func() {
		t.Helper()
		h.clock.advance(5 * time.Minute)
		submit(t, h.c.ex, passes.KindFull)
	}
	h.watchRound(t)
	want("after a full check that read Radarr", false)

	h.up.failLists(0, 0, http.StatusServiceUnavailable)
	full()
	want("right after one that could not, before the watch has looked", false)
	later(http.StatusServiceUnavailable, false)
	want("once the watch still hears it", true)
	full()
	later(http.StatusServiceUnavailable, false)
	want("after a second one that could not read it", false)

	later(http.StatusServiceUnavailable, true)
	want("while it is down", false)
	full()
	want("after a full check while it is down", false)
	later(0, false)
	want("once it is back", true)
	full()
	want("after a full check that read it", false)
}

// TestAQuickCheckThatRanAFullOneCountsAsOne: the first check after a restart is a
// quick one that walks the library in its place. When Radarr was still starting then,
// the next full check comes as soon as it answers.
func TestAQuickCheckThatRanAFullOneCountsAsOne(t *testing.T) {
	h := newImportHarness(t)
	h.reopen(t, harnessOptions{})
	h.runComposedExecutor(t)
	h.clock.advance(time.Hour)
	h.up.failLists(0, 0, http.StatusServiceUnavailable)
	submit(t, h.c.ex, passes.KindQuick)
	runs := h.runRows(t)
	if last := runs[len(runs)-1]; last.Kind != passes.KindFull || !slices.Equal(unreadArrs(&last), []string{"radarr"}) {
		t.Fatalf("the first check after the restart is recorded as %s with %v skipped, want a full one that could not read Radarr", last.Kind, last.Skipped)
	}
	h.clock.advance(5 * time.Minute)
	h.up.failLists(0, 0, 0)
	h.watchRound(t)
	if !h.c.fullDue(t.Context(), h.clock.now()) {
		t.Error("no full check is due once Radarr answers")
	}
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
