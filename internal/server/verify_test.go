package server

import (
	"cmp"
	"context"
	"encoding/json"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"reflect"
	"slices"
	"strconv"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/cplieger/go/core/keylock"
	"github.com/cplieger/seadex-scout/internal/arrwalk"
	"github.com/cplieger/seadex-scout/internal/library"
	"github.com/cplieger/seadex-scout/internal/passes"
	"github.com/cplieger/seadex-scout/internal/scout"
	"github.com/cplieger/seadex-scout/internal/view"
	"github.com/cplieger/seadex-scout/internal/wire"
)

// heldVerifier answers each check once release closes, counting the calls.
type heldVerifier struct {
	started chan struct{}
	release chan struct{}
	answer  []scout.CopyCheck
	calls   int
	mu      sync.Mutex
}

func newHeldVerifier(answer ...scout.CopyCheck) *heldVerifier {
	return &heldVerifier{started: make(chan struct{}, 8), release: make(chan struct{}), answer: answer}
}

func (v *heldVerifier) VerifyEntry(ctx context.Context, _ int) ([]scout.CopyCheck, error) {
	v.mu.Lock()
	v.calls++
	v.mu.Unlock()
	v.started <- struct{}{}
	select {
	case <-v.release:
		return v.answer, nil
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

func (v *heldVerifier) counts() int {
	v.mu.Lock()
	defer v.mu.Unlock()
	return v.calls
}

// frierenItem is series 501 with a bidi override in its title, so the projected title is the sanitized one.
func frierenItem() library.Item {
	return library.Item{Arr: "sonarr", ArrID: 501, Title: "Frieren\u202e", Groups: []string{"Best"}, TvdbID: 424536, Year: 2023, HasFile: true}
}

func newVerifyFixture(t *testing.T, v EntryVerifier) *readsFixture {
	t.Helper()
	return newVerifyFixtureWith(t, v, &recordingPasses{})
}

// newVerifyFixtureWith is newVerifyFixture queueing on ex.
func newVerifyFixtureWith(t *testing.T, v EntryVerifier, ex Passes) *readsFixture {
	t.Helper()
	f := newReadsFixture(t)
	seedLibrary(t, f)
	deps := Deps{Reads: f.rd, Verifier: v, Passes: ex, EntryLocks: keylock.New(cmp.Compare[int])}
	f.srv = f.server(t, &Config{Log: slog.New(slog.DiscardHandler), Deps: deps})
	return f
}

func verifyPath(id int) string { return "/api/entries/" + strconv.Itoa(id) + "/verify" }

// postVerify serves the check of id as f.as on ctx and sends the
// answer on the returned channel.
func (f *readsFixture) postVerify(t *testing.T, ctx context.Context, id int) <-chan *httptest.ResponseRecorder {
	t.Helper()
	out := make(chan *httptest.ResponseRecorder, 1)
	r := unsafeRequest(http.MethodPost, verifyPath(id), "", "").WithContext(ctx)
	f.prepare(r)
	go func() {
		w := httptest.NewRecorder()
		secure(t, f.srv).ServeHTTP(w, r)
		out <- w
	}()
	return out
}

func wait[T any](t *testing.T, what string, c <-chan T) T {
	t.Helper()
	select {
	case v := <-c:
		return v
	case <-time.After(10 * time.Second):
		t.Fatalf("%s did not happen", what)
		var zero T
		return zero
	}
}

// decodeChecked is the 200 answer w to the check of id.
func (f *readsFixture) decodeChecked(t *testing.T, id int, w *httptest.ResponseRecorder) wire.EntryChecked {
	t.Helper()
	if w.Code != http.StatusOK {
		t.Fatalf("verify of %d = %d %s", id, w.Code, w.Body)
	}
	var out wire.EntryChecked
	if err := decodeStrict(w.Body.Bytes(), &out); err != nil {
		t.Fatal(err)
	}
	return out
}

// recordingPasses records every start and answers each with err.
type recordingPasses struct {
	err    error
	starts []passes.Request
	mu     sync.Mutex
}

func (p *recordingPasses) Start(req passes.Request) (passes.Started, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.starts = append(p.starts, req)
	return passes.Started{ID: uint64(len(p.starts))}, p.err
}

func (*recordingPasses) Cancel(context.Context, uint64) (bool, error) { return false, nil }

func (p *recordingPasses) started() []passes.Request {
	p.mu.Lock()
	defer p.mu.Unlock()
	return slices.Clone(p.starts)
}

func TestEntryVerifyQueuesTheRecheck(t *testing.T) {
	radarrKey := view.Key{Arr: "radarr", AniListID: frieren}
	timeout := arrwalk.ArrFailure{Code: arrwalk.FailureTimeout, DeadlineMS: 10_000}
	recheck := passes.Request{Kind: passes.KindEntry, Source: passes.SourceUI, AniListIDs: []int{frieren}}
	cases := []struct {
		name   string
		checks []scout.CopyCheck
		queues bool
	}{
		{name: "same queues nothing", checks: []scout.CopyCheck{{Answer: scout.CheckSame, Key: frierenKey}}},
		{name: "error queues nothing", checks: []scout.CopyCheck{{Answer: scout.CheckError, Key: radarrKey, Failure: timeout}}},
		{name: "updated queues the entry's re-check", checks: []scout.CopyCheck{{Answer: scout.CheckUpdated, Key: frierenKey, Item: frierenItem()}}, queues: true},
		{name: "gone queues the entry's re-check", checks: []scout.CopyCheck{{Answer: scout.CheckGone, Key: radarrKey}}, queues: true},
		{name: "two changed copies queue one re-check", checks: []scout.CopyCheck{
			{Answer: scout.CheckGone, Key: radarrKey}, {Answer: scout.CheckUpdated, Key: frierenKey, Item: frierenItem()},
		}, queues: true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			v := newHeldVerifier(tc.checks...)
			close(v.release)
			ex := &recordingPasses{}
			f := newVerifyFixtureWith(t, v, ex)
			got := f.decodeChecked(t, frieren, wait(t, "the answer", f.postVerify(t, t.Context(), frieren)))
			if len(got.Copies) != len(tc.checks) {
				t.Errorf("answers %+v, want %d", got.Copies, len(tc.checks))
			}
			var want []passes.Request
			if tc.queues {
				want = []passes.Request{recheck}
			}
			if starts := ex.started(); !reflect.DeepEqual(starts, want) {
				t.Errorf("starts %+v, want %+v", starts, want)
			}
		})
	}
	t.Run("a re-check already queued or a full check running answers 200 with the checks", func(t *testing.T) {
		v := newHeldVerifier(scout.CopyCheck{Answer: scout.CheckUpdated, Key: frierenKey, Item: frierenItem()})
		close(v.release)
		ex := &recordingPasses{err: passes.ErrJobRunning}
		f := newVerifyFixtureWith(t, v, ex)
		got := f.decodeChecked(t, frieren, wait(t, "the answer", f.postVerify(t, t.Context(), frieren)))
		if len(got.Copies) != 1 || got.Copies[0].Answer != wire.CheckUpdated {
			t.Errorf("answers %+v, want one updated", got.Copies)
		}
		if n := len(ex.started()); n != 1 {
			t.Errorf("starts = %d, want the one the executor refused", n)
		}
	})
}

func TestEntryVerifyJoinsNoCall(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		v := newHeldVerifier(scout.CopyCheck{Answer: scout.CheckSame, Key: frierenKey})
		f := newVerifyFixture(t, v)
		first := f.postVerify(t, t.Context(), frieren)
		wait(t, "the first check's start", v.started)
		second := f.postVerify(t, t.Context(), frieren)
		wait(t, "the second check's start", v.started)
		close(v.release)
		f.decodeChecked(t, frieren, wait(t, "the first answer", first))
		f.decodeChecked(t, frieren, wait(t, "the second answer", second))
		if calls := v.counts(); calls != 2 {
			t.Errorf("the verifier ran %d times for two calls, want 2", calls)
		}
	})
}

func TestEntryVerifyAnswers(t *testing.T) {
	timeout := arrwalk.ArrFailure{Code: arrwalk.FailureTimeout, DeadlineMS: 10_000}
	v := newHeldVerifier(
		scout.CopyCheck{Answer: scout.CheckError, Key: view.Key{Arr: "radarr", AniListID: frieren}, Failure: timeout},
		scout.CopyCheck{Answer: scout.CheckUpdated, Key: frierenKey, Item: frierenItem()},
	)
	close(v.release)
	f := newVerifyFixture(t, v)
	got := f.decodeChecked(t, frieren, wait(t, "the answer", f.postVerify(t, t.Context(), frieren)))
	if len(got.Copies) != 2 {
		t.Fatalf("answers %+v, want two", got.Copies)
	}
	t.Run("an error carries its wire failure", func(t *testing.T) {
		c := got.Copies[0]
		want := wire.ArrFailure{Code: wire.ArrTimeout, Sentence: "No answer came in time.", DeadlineMS: 10_000}
		if c.Answer != wire.CheckError || c.Arr != wire.ArrRadarr || c.Failure == nil || *c.Failure != want {
			t.Errorf("error answer %+v, want radarr's arr_timeout of 10000 ms", c)
		}
	})
	t.Run("an update carries the item the arr returned", func(t *testing.T) {
		c := got.Copies[1]
		if c.Answer != wire.CheckUpdated || c.Arr != wire.ArrSonarr {
			t.Errorf("updated answer %+v, want sonarr updated", c)
		}
		if c.Item == nil || c.Item.ID != 501 || c.Item.Title != "Frieren " {
			t.Errorf("item %+v, want the arr's series 501, its title sanitized", c.Item)
		}
	})
	t.Run("an id the store holds nothing for answers 404 and runs no check", func(t *testing.T) {
		calls := v.counts()
		w := f.serve(t, unsafeRequest(http.MethodPost, verifyPath(424242), "", ""))
		if w.Code != http.StatusNotFound {
			t.Errorf("verify of an unknown id = %d %s, want 404", w.Code, w.Body)
		}
		if after := v.counts(); after != calls {
			t.Errorf("the verifier ran for an unknown id")
		}
	})
}

// An error answer must carry its failure, so one whose code has no wire class
// fails the route rather than sending a copy the client refuses.
func TestEntryVerifyErrorWithNoWireClass(t *testing.T) {
	v := newHeldVerifier(scout.CopyCheck{
		Answer: scout.CheckError, Key: frierenKey, Failure: arrwalk.ArrFailure{Code: arrwalk.FailureOutcomeUnknown},
	})
	close(v.release)
	f := newVerifyFixture(t, v)
	w := wait(t, "the answer", f.postVerify(t, t.Context(), frieren))
	if w.Code != http.StatusInternalServerError {
		t.Fatalf("verify = %d %s, want 500", w.Code, w.Body)
	}
	if env := decodeEnvelope(t, w.Body); env.Code != wire.CodeInternal {
		t.Errorf("envelope code %s, want internal_error", env.Code)
	}
}

func TestEntryVerifyAnswersCarryTheirCaseFields(t *testing.T) {
	radarrKey := view.Key{Arr: "radarr", AniListID: frieren}
	timeout := arrwalk.ArrFailure{Code: arrwalk.FailureTimeout, DeadlineMS: 10_000}
	cases := []struct {
		name  string
		check scout.CopyCheck
		has   []string
		lacks []string
	}{{
		name:  "an update carries the arr's item and nothing about a write",
		check: scout.CopyCheck{Answer: scout.CheckUpdated, Key: frierenKey, Item: frierenItem()},
		has:   []string{"item"}, lacks: []string{"stored", "reason", "seq", "copy", "failure"},
	}, {
		name:  "a gone answer carries nothing about a write",
		check: scout.CopyCheck{Answer: scout.CheckGone, Key: radarrKey},
		lacks: []string{"stored", "reason", "seq", "copy", "item", "failure"},
	}, {
		name:  "an error carries its failure",
		check: scout.CopyCheck{Answer: scout.CheckError, Key: radarrKey, Failure: timeout},
		has:   []string{"failure"}, lacks: []string{"stored", "reason", "seq", "copy", "item"},
	}, {
		name:  "a same answer carries only its arr",
		check: scout.CopyCheck{Answer: scout.CheckSame, Key: radarrKey},
		lacks: []string{"stored", "reason", "seq", "copy", "item", "failure"},
	}}
	checks := make([]scout.CopyCheck, 0, len(cases))
	for _, c := range cases {
		checks = append(checks, c.check)
	}
	v := newHeldVerifier(checks...)
	close(v.release)
	f := newVerifyFixture(t, v)
	w := wait(t, "the answer", f.postVerify(t, t.Context(), frieren))
	f.decodeChecked(t, frieren, w)
	var raw struct {
		Copies []map[string]json.RawMessage `json:"copies"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &raw); err != nil {
		t.Fatal(err)
	}
	if len(raw.Copies) != len(cases) {
		t.Fatalf("answers %s, want %d", w.Body, len(cases))
	}
	for i, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got := raw.Copies[i]
			for _, k := range c.has {
				if _, ok := got[k]; !ok {
					t.Errorf("answer lacks %q: %v", k, got)
				}
			}
			for _, k := range c.lacks {
				if _, ok := got[k]; ok {
					t.Errorf("answer carries %q: %v", k, got)
				}
			}
		})
	}
}
