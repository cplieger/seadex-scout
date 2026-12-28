package main

import (
	"testing"
	"time"

	"github.com/cplieger/seadex-scout/internal/passes"
)

// TestAnImportSettlesItsFindingWithinAMinute: Radarr imports the release
// SeaDex lists, and the next round of the watch has that one entry checked,
// which takes the finding away.
func TestAnImportSettlesItsFindingWithinAMinute(t *testing.T) {
	up := newUpstreamFakes(t)
	p := newPassHarness(t, up, harnessOptions{})
	p.runComposedExecutor(t)
	f := libraryFixture{entries: map[int]int64{1001: gib, 1002: gib}, copies: []fixtureCopy{
		{ID: 1001, Group: otherGroup, Size: gib}, {ID: 1002, Group: otherGroup, Size: gib},
	}}
	f.serve(t, up, p.clock.now())
	up.setReads(fakeSonarr, nil)
	up.setReads(fakeRadarr, nil)
	submit(t, p.c.ex, passes.KindFull)
	film := f.copies[0].key()
	if got := p.copies(t)[film].Judged.Action; got != "better_release" {
		t.Fatalf("before the import the film's action is %q, want better_release", got)
	}
	p.clock.advance(time.Minute)
	p.watchRound(t)
	before := len(p.runRows(t))

	f.copies[0].Group = bestGroup
	f.serve(t, up, p.clock.now())
	up.addHistory(fakeRadarr, fakeHistory{Date: p.clock.now(), Event: "downloadFolderImported", DownloadID: "dl-1", Title: "Movie 1001", ID: 1, Item: 1001})
	p.clock.advance(time.Minute)
	p.watchRound(t)
	runs := p.waitRuns(t, func(runs []passes.Record) bool { return len(runs) > before && !runs[len(runs)-1].At.IsZero() })
	if last := runs[len(runs)-1]; last.Kind != passes.KindEntry || last.Result != passes.ResultOK || len(runs) != before+1 {
		t.Errorf("after the import the runs end with %s %q (%d new), want one entry check", last.Kind, last.Result, len(runs)-before)
	}
	after := p.copies(t)
	if got := after[film].Judged.Action; got == "better_release" {
		t.Error("the finding stands after the import of the release it names")
	}
	if got := after[f.copies[1].key()].Judged.Action; got != "better_release" {
		t.Errorf("the other film's action = %q, want it untouched", got)
	}
}
