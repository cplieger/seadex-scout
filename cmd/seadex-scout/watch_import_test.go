package main

import (
	"net/http"
	"testing"
	"time"

	"github.com/cplieger/seadex-scout/internal/passes"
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
	return string(h.copies(t)[k].Judged.Action)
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
