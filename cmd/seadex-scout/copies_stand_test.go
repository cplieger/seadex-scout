package main

import (
	"io"
	"maps"
	"net/http"
	"os"
	"reflect"
	"testing"
	"time"

	"github.com/cplieger/seadex-scout/internal/arrwalk"
	"github.com/cplieger/seadex-scout/internal/healthstate"
	"github.com/cplieger/seadex-scout/internal/library"
	"github.com/cplieger/seadex-scout/internal/passes"
	"github.com/cplieger/seadex-scout/internal/scout"
	"github.com/cplieger/seadex-scout/internal/settings"
	"github.com/cplieger/seadex-scout/internal/store/storetest"
	"github.com/cplieger/seadex-scout/internal/triage"
	"github.com/cplieger/seadex-scout/internal/view"
	"github.com/cplieger/seadex-scout/internal/wire"
)

// known is what stands of an arr no check can read.
type known struct {
	copies     map[view.Key]view.Copy
	dismissals map[view.Key]triage.Dismissal
}

func (p *passHarness) known(t harnessT, arr string) known {
	t.Helper()
	k := known{copies: copiesOf(p.copies(t), arr), dismissals: p.dismissals(t)}
	maps.DeleteFunc(k.dismissals, func(k view.Key, _ triage.Dismissal) bool { return k.Arr != arr })
	return k
}

// knownLibrary is a daemon whose first full check judged skipFixture's copies
// and whose owner dismissed one of each arr's.
func knownLibrary(t *testing.T) (p *passHarness, want map[string]known) {
	t.Helper()
	p = newPassHarness(t, newUpstreamFakes(t), harnessOptions{})
	f := skipFixture()
	copies := firstFullCheck(t, p, &f)
	owner := p.ownerSession(t, time.Now())
	for _, i := range []int{1, 3} {
		c := copies[f.copies[i].key()]
		decodeAnswer[wire.Dismissal](t, "PUT dismissal", p.dismiss(t, owner, f.copies[i].key(), c.ReleaseKey()), http.StatusOK)
	}
	want = map[string]known{}
	for _, arr := range []string{library.ArrSonarr, library.ArrRadarr} {
		want[arr] = p.known(t, arr)
		if k := want[arr]; len(k.copies) != 2 || len(k.dismissals) != 1 {
			t.Fatalf("%s = %d copies and %d dismissals, want 2 and 1", arr, len(k.copies), len(k.dismissals))
		}
	}
	return p, want
}

func (p *passHarness) wantKnown(t *testing.T, what, arr string, want known) {
	t.Helper()
	if got := p.known(t, arr); !reflect.DeepEqual(got, want) {
		t.Errorf("%s: %s has %d copies and %d dismissals, want its %d and %d from before, unchanged",
			what, arr, len(got.copies), len(got.dismissals), len(want.copies), len(want.dismissals))
	}
}

// TestCheckWithoutKeysKeepsWhatIsKnown: an arr that is turned on and whose API
// key cannot be read answers nothing, so a check deletes nothing of it, and the
// first check with the key reads it again.
func TestCheckWithoutKeysKeepsWhatIsKnown(t *testing.T) {
	t.Parallel()
	p, want := knownLibrary(t)
	p.close(t)
	away := p.deps.keyPath + ".away"
	if err := os.Rename(p.deps.keyPath, away); err != nil {
		t.Fatal(err)
	}
	p.compose(t, harnessOptions{})
	rep := p.run(t.Context(), passes.KindFull)
	noKey := arrwalk.ArrFailure{Code: arrwalk.FailureNotSent, Reason: "key_missing"}
	if skipped := []scout.SkippedArr{
		{Arr: library.ArrSonarr, Reason: scout.SkipWalkFailed, Failure: noKey},
		{Arr: library.ArrRadarr, Reason: scout.SkipWalkFailed, Failure: noKey},
	}; rep.Failed || !reflect.DeepEqual(rep.Skipped, skipped) {
		t.Errorf("the check without keys = %+v, want both arrs skipped for their missing key", rep)
	}
	for arr, k := range want {
		p.wantKnown(t, "after a check without keys", arr, k)
		if c, _ := p.component(t, healthstate.ComponentID(healthstate.KindArr, arr)); c.Verdict.State != healthstate.Failing {
			t.Errorf("%s without its key is %q, want failing", arr, c.Verdict.State)
		}
	}

	p.close(t)
	if err := os.Rename(away, p.deps.keyPath); err != nil {
		t.Fatal(err)
	}
	p.compose(t, harnessOptions{})
	ex := newPassExecutor(&p.c, passes.NewCadenceSource(passes.Scheduled(time.Hour), time.Time{}), nil)
	if got := passes.FirstPass(startFacts(t.Context(), p.c.db.db, &p.deps.schema, p.c.clock.Now(), ex.LastCompletedFull(), p.deps.open.Build)); got != passes.KindFull {
		t.Errorf("first pass once the key file is back = %q, want full", got)
	}
}

// TestRestoredCopiesStandUntilTheArrIsRead: a backup leaves the stored library
// out. While Sonarr answers no check after a restore, neither a save nor a
// re-evaluate takes the missing library for an empty Sonarr.
func TestRestoredCopiesStandUntilTheArrIsRead(t *testing.T) {
	t.Parallel()
	p, want := knownLibrary(t)
	backup := storetest.Backup(t, p.c.db.db)
	p.close(t)
	if code := runStoreCommand([]string{"restore", backup}, p.deps.dir, io.Discard, t.Output()); code != 0 {
		t.Fatalf("store restore exit = %d, want 0", code)
	}
	p.compose(t, harnessOptions{})
	p.up.failLists(0, http.StatusServiceUnavailable, 0)
	if rep := p.run(t.Context(), passes.KindFull); rep.Failed || len(rep.Skipped) != 1 {
		t.Fatalf("the check after the restore = %+v, want Sonarr alone skipped", rep)
	}
	p.wantKnown(t, "after the check", library.ArrSonarr, want[library.ArrSonarr])
	p.saveSettings(t, &settings.Filters{RequireDualAudio: true})
	p.wantKnown(t, "after a save", library.ArrSonarr, want[library.ArrSonarr])
	if rep := p.run(t.Context(), passes.KindReevaluate); rep.Failed {
		t.Errorf("the re-evaluate = %+v, want it published", rep)
	}
	p.wantKnown(t, "after a re-evaluate", library.ArrSonarr, want[library.ArrSonarr])
}
