package main

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/cplieger/seadex-scout/internal/passes"
	"github.com/cplieger/seadex-scout/internal/view"
	"github.com/cplieger/seadex-scout/internal/wire"
)

// verifyHarness is a first full check over series 1 and movie 1001, each
// holding otherGroup's release against SeaDex's bestGroup best, with the
// owner's session for the check's route.
type verifyHarness struct {
	*passHarness
	owner credential
	f     libraryFixture
}

func newVerifyHarness(t *testing.T) *verifyHarness {
	t.Helper()
	p := newPassHarness(t, newUpstreamFakes(t), harnessOptions{})
	f := libraryFixture{
		copies:  []fixtureCopy{{ID: 1, Group: otherGroup, Size: gib}, {ID: 1001, Group: otherGroup, Size: gib}},
		entries: map[int]int64{1: gib, 1001: gib},
	}
	f.serve(t, p.up, p.clock.now())
	p.runComposedExecutor(t)
	submit(t, p.c.ex, passes.KindFull)
	return &verifyHarness{passHarness: p, owner: p.ownerSession(t, time.Now()), f: f}
}

// verify is POST /api/entries/{id}/verify as the owner.
func (h *verifyHarness) verify(t *testing.T, id int) *httptest.ResponseRecorder {
	t.Helper()
	return h.call(t, h.owner, http.MethodPost, fmt.Sprintf("/api/entries/%d/verify", id), nil)
}

// checked is the one answer of id's check, which must answer 200.
func (h *verifyHarness) checked(t *testing.T, id int) wire.CopyChecked {
	t.Helper()
	got := decodeAnswer[wire.EntryChecked](t, "verify", h.verify(t, id), http.StatusOK)
	if len(got.Copies) != 1 {
		t.Fatalf("verify %d answered %+v, want one copy", id, got.Copies)
	}
	return got.Copies[0]
}

// rechecks are the entry re-checks queued on the composed executor.
func (h *verifyHarness) rechecks() []passes.Queued {
	var out []passes.Queued
	for _, q := range h.c.ex.Work().Queued {
		if q.Kind == passes.KindEntry {
			out = append(out, q)
		}
	}
	return out
}

// oneRecheck is the one queued entry re-check.
func (h *verifyHarness) oneRecheck(t *testing.T) passes.Queued {
	t.Helper()
	q := h.rechecks()
	if len(q) != 1 {
		t.Fatalf("queued re-checks %+v, want one", q)
	}
	return q[0]
}

func TestEntryVerifyRoute(t *testing.T) {
	t.Parallel()
	series, movie := view.Key{Arr: "sonarr", AniListID: 1}, view.Key{Arr: "radarr", AniListID: 1001}
	t.Run("an unchanged copy answers same, commits nothing and queues nothing", func(t *testing.T) {
		t.Parallel()
		h := newVerifyHarness(t)
		_, release := h.heldQuickCheck(t, h.owner)
		before := h.copies(t)[series]
		if got := h.checked(t, 1); got.Answer != wire.CheckSame || got.Arr != wire.ArrSonarr {
			t.Errorf("answer %+v, want sonarr same", got)
		}
		if after := h.copies(t)[series]; after.Version != before.Version {
			t.Errorf("same rewrote the copy: version %d, was %d", after.Version, before.Version)
		}
		if q := h.rechecks(); len(q) != 0 {
			t.Errorf("queued re-checks %+v, want none", q)
		}
		release()
		h.awaitReleased(t)
	})
	t.Run("changed files answer updated with the item, commit nothing, and queue the re-check that re-judges the copy", func(t *testing.T) {
		t.Parallel()
		h := newVerifyHarness(t)
		_, release := h.heldQuickCheck(t, h.owner)
		before := h.copies(t)[series]
		h.up.setLibrary([]fixtureCopy{{ID: 1, Group: bestGroup, Size: gib}, h.f.copies[1]})
		got := h.checked(t, 1)
		if got.Answer != wire.CheckUpdated || got.Item == nil || got.Item.ID != 1 || len(got.Item.Groups) != 1 || !strings.EqualFold(got.Item.Groups[0], bestGroup) {
			t.Fatalf("answer %+v (item %+v), want updated with series 1 holding %s", got, got.Item, bestGroup)
		}
		if c := h.copies(t)[series]; c.Version != before.Version {
			t.Errorf("the open check rewrote the copy: version %d, was %d", c.Version, before.Version)
		}
		q := h.oneRecheck(t)
		release()
		h.awaitFinished(t, q.ID)
		h.awaitReleased(t)
		if c := h.copies(t)[series]; c.Judged.Verdict != string(wire.VerdictHaveBest) {
			t.Errorf("the re-checked copy's verdict = %q, want have_best", c.Judged.Verdict)
		}
	})
	t.Run("an item the arr no longer has answers gone, and the re-check deletes the copy and its dismissal", func(t *testing.T) {
		t.Parallel()
		h := newVerifyHarness(t)
		c := h.copies(t)[movie]
		if w := h.dismiss(t, h.owner, movie, c.ReleaseKey()); w.Code != http.StatusOK {
			t.Fatalf("dismiss = %d %s", w.Code, w.Body)
		}
		_, release := h.heldQuickCheck(t, h.owner)
		h.up.setMovies()
		if got := h.checked(t, 1001); got.Answer != wire.CheckGone || got.Arr != wire.ArrRadarr {
			t.Errorf("answer %+v, want radarr gone", got)
		}
		entry := decodeAnswer[wire.Entry](t, "entry", h.call(t, h.owner, http.MethodGet, "/api/entries/1001", nil), http.StatusOK)
		if len(entry.Copies) != 1 || len(entry.Dismissals) != 1 {
			t.Errorf("entry after the open check holds copies %+v and dismissals %+v, want both kept", entry.Copies, entry.Dismissals)
		}
		q := h.oneRecheck(t)
		release()
		h.awaitFinished(t, q.ID)
		h.awaitReleased(t)
		entry = decodeAnswer[wire.Entry](t, "entry", h.call(t, h.owner, http.MethodGet, "/api/entries/1001", nil), http.StatusOK)
		if len(entry.Copies) != 0 || len(entry.Dismissals) != 0 {
			t.Errorf("entry after the re-check holds copies %+v and dismissals %+v, want none", entry.Copies, entry.Dismissals)
		}
	})
	t.Run("a second open while that re-check is queued queues none and reads the arr again", func(t *testing.T) {
		t.Parallel()
		h := newVerifyHarness(t)
		_, release := h.heldQuickCheck(t, h.owner)
		h.up.setLibrary([]fixtureCopy{{ID: 1, Group: bestGroup, Size: gib}, h.f.copies[1]})
		h.checked(t, 1)
		q := h.oneRecheck(t)
		calls := h.up.networkCalls()
		if got := h.checked(t, 1); got.Answer != wire.CheckUpdated {
			t.Errorf("the second open answered %+v, want updated", got)
		}
		if h.up.networkCalls() == calls {
			t.Error("the second open did not read the arr again")
		}
		if again := h.oneRecheck(t); again != q {
			t.Errorf("queued re-check %+v, want the first one %+v", again, q)
		}
		release()
		h.awaitFinished(t, q.ID)
		h.awaitReleased(t)
	})
	t.Run("an open during a full check answers 200 and queues nothing", func(t *testing.T) {
		t.Parallel()
		h := newVerifyHarness(t)
		a, release := h.heldFullCheck(t, h.owner, fakeSonarr)
		h.up.setMovies()
		if got := h.checked(t, 1001); got.Answer != wire.CheckGone {
			t.Errorf("answer %+v, want gone", got)
		}
		if w := h.c.ex.Work(); len(w.Queued) != 0 {
			t.Errorf("queued %+v, want nothing", w.Queued)
		}
		release()
		h.awaitFinished(t, uint64(a.PassID))
		h.awaitReleased(t)
	})
	t.Run("a file list answering 404 is an error that queues nothing, and Check again answers gone", func(t *testing.T) {
		t.Parallel()
		h := newVerifyHarness(t)
		_, release := h.heldQuickCheck(t, h.owner)
		h.up.failEpisodes(http.StatusNotFound, 1)
		got := h.checked(t, 1)
		want := wire.ArrFailure{Code: wire.ArrStatus, Status: http.StatusNotFound, Detail: "sonarr fake episode failure"}
		if got.Answer != wire.CheckError || got.Failure == nil || got.Failure.Code != want.Code || got.Failure.Status != want.Status || got.Failure.Transient {
			t.Errorf("answer %+v (failure %+v), want error arr_status 404, not transient", got, got.Failure)
		}
		if q := h.rechecks(); len(q) != 0 {
			t.Errorf("an error answer queued %+v", q)
		}
		h.up.setSeries()
		h.up.failEpisodes(0, 1)
		if again := h.checked(t, 1); again.Answer != wire.CheckGone {
			t.Errorf("Check again answered %+v, want gone", again)
		}
		release()
		h.awaitReleased(t)
	})
	t.Run("an arr that refuses the connection is an error with its cause that queues nothing", func(t *testing.T) {
		t.Parallel()
		h := newVerifyHarness(t)
		refusePort(t, h.up.radarr)
		got := h.checked(t, 1001)
		if got.Answer != wire.CheckError || got.Failure == nil || *got.Failure != (wire.ArrFailure{Code: wire.ArrUnreachable, Cause: wire.CauseRefused, Sentence: "Nothing answers at the server's address and port."}) {
			t.Errorf("answer %+v (failure %+v), want error arr_unreachable refused", got, got.Failure)
		}
		if w := h.c.ex.Work(); len(w.Queued) != 0 || w.Running != nil {
			t.Errorf("work %+v, want nothing queued or running", w)
		}
		if _, ok := h.copies(t)[movie]; !ok {
			t.Error("an unreachable arr's answer deleted the copy")
		}
	})
	t.Run("a film whose file Radarr does not send is an error, and the stored one stays judged", func(t *testing.T) {
		t.Parallel()
		h := newVerifyHarness(t)
		before := h.copies(t)[movie]
		movies := slices.Clone(h.up.movies)
		movies[0].NoDetails = true
		h.up.setMovies(movies...)
		got := h.checked(t, 1001)
		if got.Answer != wire.CheckError || got.Failure == nil || got.Failure.Code != wire.ArrBadAnswer {
			t.Errorf("answer %+v (failure %+v), want error arr_bad_answer", got, got.Failure)
		}
		if q := h.rechecks(); len(q) != 0 {
			t.Errorf("an error answer queued %+v", q)
		}
		submitAny(t, h.c.ex, passes.Request{Kind: passes.KindEntry, AniListIDs: []int{1001}, Source: passes.SourceUI})
		run := h.lastRun(t)
		if run.Result != passes.ResultDegraded || !slices.Equal(run.Reasons, []string{"item_read_failed"}) {
			t.Errorf("the re-check ended %s %v, want degraded, item_read_failed", run.Result, run.Reasons)
		}
		if after := h.copies(t)[movie]; after.Shape != before.Shape || !reflect.DeepEqual(after.Judged, before.Judged) {
			t.Errorf("the re-check left the copy\n%+v\nwant it judged as before\n%+v", after, before)
		}
	})
	t.Run("an open while the arr's gate holds sends nothing and answers arr_not_sent upstream_held with its end", func(t *testing.T) {
		t.Parallel()
		h := newVerifyHarness(t)
		h.up.limitSonarr(120)
		if got := h.checked(t, 1); got.Answer != wire.CheckError {
			t.Fatalf("the open Sonarr limited answered %+v, want error", got)
		}
		sent := h.up.fakeCalls(fakeSonarr)
		before := time.Now()
		w := h.verify(t, 1)
		if w.Code != http.StatusOK {
			t.Fatalf("verify = %d %s", w.Code, w.Body)
		}
		var answer struct {
			Copies []struct {
				Answer  string `json:"answer"`
				Failure struct {
					Code   string    `json:"code"`
					Reason string    `json:"reason"`
					Until  time.Time `json:"until"`
				} `json:"failure"`
			} `json:"copies"`
		}
		if err := json.Unmarshal(w.Body.Bytes(), &answer); err != nil {
			t.Fatal(err)
		}
		if len(answer.Copies) != 1 {
			t.Fatalf("answer %s, want one copy", w.Body)
		}
		got := answer.Copies[0]
		if got.Answer != string(wire.CheckError) || got.Failure.Code != "arr_not_sent" || got.Failure.Reason != "upstream_held" {
			t.Errorf("answer %s, want error arr_not_sent upstream_held", w.Body)
		}
		if end := got.Failure.Until; end.Before(before.Add(110*time.Second)) || end.After(time.Now().Add(121*time.Second)) {
			t.Errorf("until = %v, want about 120s after the 429", end)
		}
		if n := h.up.fakeCalls(fakeSonarr); n != sent {
			t.Errorf("the held open sent Sonarr %d requests, want none", n-sent)
		}
	})
	t.Run("the arrs see only reads", func(t *testing.T) {
		t.Parallel()
		h := newVerifyHarness(t)
		h.up.setLibrary([]fixtureCopy{{ID: 1, Group: bestGroup, Size: gib}})
		h.checked(t, 1)
		h.checked(t, 1001)
		h.awaitReleased(t)
		if n := h.up.writeCalls(); n != 0 {
			t.Errorf("the fakes answered %d requests other than a GET", n)
		}
	})
	t.Run("an id the store holds nothing for answers 404", func(t *testing.T) {
		t.Parallel()
		h := newVerifyHarness(t)
		if w := h.verify(t, 4242); w.Code != http.StatusNotFound {
			t.Errorf("verify of an unknown id = %d %s, want 404", w.Code, w.Body)
		}
	})
}
