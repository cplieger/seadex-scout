package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"net/http"
	"net/http/httptest"
	"reflect"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/cplieger/go/core/errcode"
	"github.com/cplieger/go/httpwire"
	"github.com/cplieger/seadex-scout/internal/library"
	"github.com/cplieger/seadex-scout/internal/passes"
	"github.com/cplieger/seadex-scout/internal/status"
	"github.com/cplieger/seadex-scout/internal/store"
	"github.com/cplieger/seadex-scout/internal/view"
	"github.com/cplieger/seadex-scout/internal/wire"
)

// runComposedExecutor runs the composed executor, the one the pass routes
// queue on, until the test ends.
func (p *passHarness) runComposedExecutor(t harnessT) {
	t.Helper()
	ex := p.c.ex
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		defer close(done)
		ex.Run(ctx)
	}()
	t.Cleanup(func() {
		cancel()
		ex.Close()
		<-done
	})
}

func startBody(kind wire.StartKind) []byte { return fmt.Appendf(nil, `{"kind":%q}`, kind) }

// postPass is POST /api/passes {kind} as c.
func (p *passHarness) postPass(t harnessT, c credential, kind wire.StartKind) *httptest.ResponseRecorder {
	t.Helper()
	return p.call(t, c, http.MethodPost, "/api/passes", startBody(kind))
}

// startPass is POST /api/passes {kind} as c, answered 202.
func (p *passHarness) startPass(t harnessT, c credential, kind wire.StartKind) wire.PassStarted {
	t.Helper()
	return decodeStarted(t, "POST /api/passes "+string(kind), p.postPass(t, c, kind), http.StatusAccepted)
}

func recheckTarget(id int) string { return fmt.Sprintf("/api/entries/%d/recheck", id) }

// recheckEntry is POST /api/entries/{id}/recheck as c, answered 202.
func (p *passHarness) recheckEntry(t harnessT, c credential, id int) wire.PassStarted {
	t.Helper()
	return decodeStarted(t, "POST "+recheckTarget(id), p.call(t, c, http.MethodPost, recheckTarget(id), nil), http.StatusAccepted)
}

// callWithKey is call carrying an Idempotency-Key, which no row takes.
func (p *passHarness) callWithKey(t harnessT, c credential, method, target string, body []byte) *httptest.ResponseRecorder {
	t.Helper()
	r := p.request(t, c, method, target, body)
	r.Header.Set("Idempotency-Key", "click-1")
	return p.serveDaemon(t, r)
}

// decodeStarted decodes w, which must answer status with the pass's
// {pass_id, position} and no other field.
func decodeStarted(t harnessT, what string, w *httptest.ResponseRecorder, status int) wire.PassStarted {
	t.Helper()
	if w.Code != status {
		t.Fatalf("%s = %d %s, want %d", what, w.Code, w.Body, status)
	}
	var out wire.PassStarted
	dec := json.NewDecoder(bytes.NewReader(w.Body.Bytes()))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&out); err != nil || out.PassID == 0 {
		t.Fatalf("%s answered %s (%v), want a pass id", what, w.Body, err)
	}
	return out
}

// wantJobRunning fails t unless w is the bare 409 job_running: the error
// envelope's always-present members and nothing else, so no pass rides in
// it.
func wantJobRunning(t *testing.T, what string, w *httptest.ResponseRecorder) {
	t.Helper()
	wantRouteError(t, what, w, http.StatusConflict, wire.CodeJobRunning)
	var body map[string]json.RawMessage
	if err := json.Unmarshal(w.Body.Bytes(), &body); err != nil {
		t.Fatalf("%s answered %s: %v", what, w.Body, err)
	}
	bare := []string{"code", "message", "remediation", "request_id"}
	for k := range body {
		if !slices.Contains(bare, k) {
			t.Errorf("%s answered %s, which carries %s; want the bare refusal", what, w.Body, k)
		}
	}
}

// cancelPass is DELETE /api/passes/{id} as c.
func (p *passHarness) cancelPass(t harnessT, c credential, id uint64) *httptest.ResponseRecorder {
	t.Helper()
	return p.call(t, c, http.MethodPost, fmt.Sprintf("/api/passes/%d/cancel", id), nil)
}

func wantCancelled(t *testing.T, w *httptest.ResponseRecorder, id uint64, state wire.CancelState) {
	t.Helper()
	var out wire.PassCancelled
	if w.Code != http.StatusAccepted {
		t.Fatalf("cancel of %d = %d %s, want 202", id, w.Code, w.Body)
	}
	if err := json.Unmarshal(w.Body.Bytes(), &out); err != nil || out != (wire.PassCancelled{PassID: wire.PassID(id), State: state}) {
		t.Errorf("cancel of %d answered %s (%v), want pass %d %s", id, w.Body, err, id, state)
	}
}

// httpwire's own refusals, which no v3 code answers.
const (
	codeIdempotencyKeyUnsupported errcode.Code = "idempotency_key_unsupported"
	codeInvalidBody               errcode.Code = "invalid_body"
	codeInvalidPath               errcode.Code = "invalid_path"
)

func wantRouteError(t *testing.T, what string, w *httptest.ResponseRecorder, status int, code errcode.Code) {
	t.Helper()
	var env httpwire.Envelope
	if err := json.Unmarshal(w.Body.Bytes(), &env); err != nil || w.Code != status || env.Code != code {
		t.Errorf("%s = %d %s, want %d %s", what, w.Code, w.Body, status, code)
	}
}

// runRow reads run id, false when no row has it.
func (p *passHarness) runRow(t harnessT, id uint64) (passes.Record, bool) {
	t.Helper()
	var rec passes.Record
	var found bool
	err := p.c.db.db.View(t.Context(), func(r *store.ReadTx) (err error) {
		rec, found, err = p.deps.schema.runs.Run(r, id)
		return err
	})
	if err != nil {
		t.Fatalf("run %d: %v", id, err)
	}
	return rec, found
}

// awaitRun is run id once done says it is, polled until a minute passes.
func (p *passHarness) awaitRun(t harnessT, id uint64, what string, done func(*passes.Record) bool) passes.Record {
	t.Helper()
	deadline := time.Now().Add(time.Minute)
	for {
		rec, found := p.runRow(t, id)
		if found && done(&rec) {
			return rec
		}
		if time.Now().After(deadline) {
			t.Fatalf("run %d (%+v, found %v) was not %s within a minute", id, rec, found, what)
		}
		time.Sleep(5 * time.Millisecond)
	}
}

// awaitFinished is run id once it finished.
func (p *passHarness) awaitFinished(t harnessT, id uint64) passes.Record {
	t.Helper()
	return p.awaitRun(t, id, "finished", func(r *passes.Record) bool { return r.Result != "" })
}

// awaitReleased returns once no pass of the composed executor is in its
// pass function. A published pass's row reads finished inside its publish,
// before the scout returns: a test that runs the scout itself next, or reads
// a line the pass logs after its row, waits for this, not for the row.
func (p *passHarness) awaitReleased(t harnessT) {
	t.Helper()
	deadline := time.Now().Add(time.Minute)
	for p.executing.Load() != 0 {
		if time.Now().After(deadline) {
			t.Fatalf("the executor's pass did not return within a minute")
		}
		time.Sleep(5 * time.Millisecond)
	}
}

// heldPass starts a pass of kind through the route whose next request to
// fake parks; release answers it.
func (p *passHarness) heldPass(t *testing.T, c credential, kind wire.StartKind, fake string) (a wire.PassStarted, release func()) {
	t.Helper()
	reached, release := p.up.hold(fake)
	t.Cleanup(release)
	a = p.startPass(t, c, kind)
	select {
	case <-reached:
	case <-time.After(time.Minute):
		t.Fatalf("the %s pass %d did not call %s within a minute", kind, a.PassID, fake)
	}
	return a, release
}

// parkReturns keeps every pass the composed executor runs its current one
// after the pass function returns, until unpark: a cancelled run ends as soon
// as its upstream call sees the cancel, so a test that cancels it again
// needs the pass still held.
func (p *passHarness) parkReturns(t *testing.T) (unpark func()) {
	t.Helper()
	ch := make(chan struct{})
	p.parked.Store(&ch)
	var once sync.Once
	unpark = func() { once.Do(func() { p.parked.Store(nil); close(ch) }) }
	t.Cleanup(unpark)
	return unpark
}

// heldFullCheck is heldPass of a full check.
func (p *passHarness) heldFullCheck(t *testing.T, c credential, fake string) (a wire.PassStarted, release func()) {
	t.Helper()
	return p.heldPass(t, c, wire.StartReconcile, fake)
}

// heldQuickCheck is heldPass of a quick check parked on its SeaDex read.
func (p *passHarness) heldQuickCheck(t *testing.T, c credential) (a wire.PassStarted, release func()) {
	t.Helper()
	return p.heldPass(t, c, wire.StartTick, fakeSeaDex)
}

// routeHarness is a daemon after its first full check over skipFixture,
// its executor running, with the owner's session.
func routeHarness(t *testing.T) (*passHarness, *libraryFixture, credential) {
	t.Helper()
	p := newPassHarness(t, newUpstreamFakes(t), harnessOptions{})
	f := skipFixture()
	f.serve(t, p.up, p.clock.now())
	p.runComposedExecutor(t)
	submit(t, p.c.ex, passes.KindFull)
	return p, &f, p.ownerSession(t, time.Now())
}

func TestPassStartRoute(t *testing.T) {
	t.Parallel()
	p, _, owner := routeHarness(t)
	a, release := p.heldQuickCheck(t, owner)
	if a.Position != 0 {
		t.Errorf("the first start = %+v, want position 0", a)
	}
	wantJobRunning(t, "a quick check while one runs", p.postPass(t, owner, wire.StartTick))
	b := p.startPass(t, owner, wire.StartReevaluate)
	if b.PassID == a.PassID || b.Position != 0 {
		t.Errorf("a re-evaluate while a quick check runs = %+v, want its own id at position 0", b)
	}
	wantJobRunning(t, "a re-evaluate while one waits", p.postPass(t, owner, wire.StartReevaluate))
	wantRouteError(t, "a re-evaluate with an Idempotency-Key while one waits",
		p.callWithKey(t, owner, http.MethodPost, "/api/passes", startBody(wire.StartReevaluate)), http.StatusBadRequest, codeIdempotencyKeyUnsupported)
	c := p.startPass(t, owner, wire.StartReconcile)
	if c.Position != 1 {
		t.Errorf("a full check queued behind the re-evaluate = %+v, want position 1", c)
	}
	wantJobRunning(t, "a quick check while a full check waits", p.postPass(t, owner, wire.StartTick))
	wantJobRunning(t, "a full check while one waits", p.postPass(t, owner, wire.StartReconcile))

	var h status.Status
	p.readAPI(t, owner, "/api/status", &h)
	if r := h.Work.Running; r == nil || r.ID != a.PassID || r.Kind != wire.PassTick || r.Phase == "" || r.Started.IsZero() {
		t.Errorf("GET /api/status work.running = %+v, want quick check %d with its phase and start", r, a.PassID)
	}
	wantQueued := []wire.QueuedPass{{Kind: wire.PassReevaluate, ID: b.PassID}, {Kind: wire.PassReconcile, ID: c.PassID}}
	if !slices.Equal(h.Work.Queued, wantQueued) {
		t.Errorf("GET /api/status work.queued = %+v, want %+v: a refused start queues nothing", h.Work.Queued, wantQueued)
	}
	if rec, found := p.runRow(t, uint64(b.PassID)); found {
		t.Errorf("the queued re-evaluate has run row %+v, want none until it starts", rec)
	}
	release()

	for _, s := range []struct {
		started wire.PassStarted
		kind    passes.Kind
	}{{a, passes.KindQuick}, {b, passes.KindReevaluate}, {c, passes.KindFull}} {
		if rec := p.awaitFinished(t, uint64(s.started.PassID)); rec.Kind != s.kind || rec.Trigger != passes.SourceUI || rec.Result != passes.ResultOK {
			t.Errorf("run %d = %s from %s, %s; want an ok %s from the UI", s.started.PassID, rec.Kind, rec.Trigger, rec.Result, s.kind)
		}
	}
	if rec, found := p.runRow(t, uint64(c.PassID)+1); found {
		t.Errorf("run %d = %+v, want none: a refused start writes no run row", c.PassID+1, rec)
	}

	t.Run("an unknown kind is an invalid body", func(t *testing.T) {
		for _, kind := range []string{"entry", "quick", ""} {
			w := p.call(t, owner, http.MethodPost, "/api/passes", fmt.Appendf(nil, `{"kind":%q}`, kind))
			wantRouteError(t, "POST /api/passes "+kind, w, http.StatusBadRequest, codeInvalidBody)
		}
	})
}

func TestPassStartQueueFull(t *testing.T) {
	t.Parallel()
	p, _, owner := routeHarness(t)
	_, release := p.heldQuickCheck(t, owner)
	for i := range passes.QueueCapacity {
		if _, err := p.c.ex.Submit(passes.Request{Kind: passes.KindQuick, Source: passes.SourceTimer}); err != nil {
			t.Fatalf("timer request %d: %v", i, err)
		}
	}
	rows := len(p.runRows(t))
	wantRouteError(t, "POST /api/passes on a full queue", p.postPass(t, owner, wire.StartReevaluate),
		http.StatusServiceUnavailable, wire.CodeQueueFull)
	wantRouteError(t, "POST /api/entries/1/recheck on a full queue", p.call(t, owner, http.MethodPost, recheckTarget(1), nil),
		http.StatusServiceUnavailable, wire.CodeQueueFull)
	if got := p.runRows(t)[rows:]; len(got) != 0 {
		t.Errorf("the refused starts left run rows %+v, want none: a refused request never became a pass", got)
	}
	release()
}

func TestPassCancelRoute(t *testing.T) {
	t.Parallel()
	p, _, owner := routeHarness(t)

	t.Run("a queued pass is dropped and never runs", func(t *testing.T) {
		a, release := p.heldQuickCheck(t, owner)
		b := p.startPass(t, owner, wire.StartReconcile)
		wantCancelled(t, p.cancelPass(t, owner, uint64(b.PassID)), uint64(b.PassID), wire.CancelDropped)
		if rec, _ := p.runRow(t, uint64(b.PassID)); rec.Result != passes.ResultCancelled || !rec.Started.IsZero() || rec.CancelledBy != harnessOwner {
			t.Errorf("the dropped pass's row = %s, started %v, cancelled by %q; want cancelled by %s at the cancel, never started",
				rec.Result, rec.Started, rec.CancelledBy, harnessOwner)
		}
		wantRouteError(t, "a repeat cancel of the dropped pass", p.cancelPass(t, owner, uint64(b.PassID)), http.StatusNotFound, wire.CodePassNotFound)
		release()
		p.awaitFinished(t, uint64(a.PassID))
	})

	t.Run("a running pass stops and publishes nothing", func(t *testing.T) {
		before := p.copies(t)
		unpark := p.parkReturns(t)
		a, release := p.heldFullCheck(t, owner, fakeSonarr)
		wantCancelled(t, p.cancelPass(t, owner, uint64(a.PassID)), uint64(a.PassID), wire.CancelStopping)
		wantCancelled(t, p.cancelPass(t, owner, uint64(a.PassID)), uint64(a.PassID), wire.CancelStopping)
		reached := p.c.ex.Work().Running
		release()
		unpark()
		rec := p.awaitFinished(t, uint64(a.PassID))
		if rec.Result != passes.ResultCancelled || reached == nil || rec.Phase != reached.Phase || rec.Step != reached.Step ||
			rec.Started.IsZero() || rec.CancelledBy != harnessOwner {
			t.Errorf("the stopped pass finished %s at %q step %+v, started %v, cancelled by %q; want cancelled by %s at the phase and step it reached (%+v)",
				rec.Result, rec.Phase, rec.Step, rec.Started, rec.CancelledBy, harnessOwner, reached)
		}
		if after := p.copies(t); !reflect.DeepEqual(after, before) {
			t.Errorf("the stopped pass changed the copies:\n got %+v\nwant %+v", after, before)
		}
		p.awaitReleased(t)
		wantRouteError(t, "a cancel of the stopped pass", p.cancelPass(t, owner, uint64(a.PassID)), http.StatusNotFound, wire.CodePassNotFound)
	})

	t.Run("an id no pass has is not found", func(t *testing.T) {
		wantRouteError(t, "DELETE /api/passes/99999", p.cancelPass(t, owner, 99999), http.StatusNotFound, wire.CodePassNotFound)
		wantRouteError(t, "DELETE /api/passes/0", p.cancelPass(t, owner, 0), http.StatusNotFound, codeInvalidPath)
	})
}

func TestEntryRecheckRoute(t *testing.T) {
	t.Parallel()
	p, f, owner := routeHarness(t)

	t.Run("an id the store holds nothing for is not found", func(t *testing.T) {
		w := p.call(t, owner, http.MethodPost, recheckTarget(999999), nil)
		wantRouteError(t, "POST /api/entries/999999/recheck", w, http.StatusNotFound, wire.CodeNotFound)
	})

	t.Run("the re-check judges only its entry's copies", func(t *testing.T) {
		before := p.copies(t)
		f.entries[1], f.entries[2] = 2*gib, 2*gib
		p.clock.advance(time.Hour)
		f.serve(t, p.up, p.clock.now())
		s := p.recheckEntry(t, owner, 1)
		rec := p.awaitFinished(t, uint64(s.PassID))
		if rec.Kind != passes.KindEntry || rec.Trigger != passes.SourceUI || rec.Result != passes.ResultOK || rec.Counts.Judged != 1 {
			t.Errorf("the re-check's run = %s from %s, %s, %d judged; want an ok entry pass from the UI judging one copy", rec.Kind, rec.Trigger, rec.Result, rec.Counts.Judged)
		}
		after := p.copies(t)
		if !maps.Equal(keySet(after), keySet(before)) {
			t.Fatalf("the re-check moved the copy set from %v to %v", keySet(before), keySet(after))
		}
		mine := view.Key{Arr: library.ArrSonarr, AniListID: 1}
		for k, c := range after {
			switch {
			case k == mine && c.Version <= before[k].Version:
				t.Errorf("%v after its re-check has version %d, want above %d", k, c.Version, before[k].Version)
			case k != mine && !reflect.DeepEqual(c, before[k]):
				t.Errorf("%v, outside the re-check, moved:\n got %+v\nwant %+v", k, c, before[k])
			}
		}
	})

	t.Run("a second click while queued is refused and queues nothing", func(t *testing.T) {
		_, release := p.heldQuickCheck(t, owner)
		first := p.recheckEntry(t, owner, 2)
		wantJobRunning(t, "a second click", p.call(t, owner, http.MethodPost, recheckTarget(2), nil))
		wantRouteError(t, "a second click with an Idempotency-Key", p.callWithKey(t, owner, http.MethodPost, recheckTarget(2), nil),
			http.StatusBadRequest, codeIdempotencyKeyUnsupported)
		other := p.recheckEntry(t, owner, 1001)
		if other.PassID == first.PassID || other.Position != first.Position+1 {
			t.Errorf("a re-check of another entry = %+v, want its own pass behind %+v", other, first)
		}
		if got := len(p.c.ex.Work().Queued); got != 2 {
			t.Errorf("%d requests queued, want the two re-checks", got)
		}
		release()
		p.awaitFinished(t, uint64(other.PassID))
		p.awaitReleased(t)
	})

	t.Run("a re-check while a full check runs is refused", func(t *testing.T) {
		a, release := p.heldFullCheck(t, owner, fakeSonarr)
		wantJobRunning(t, "a re-check while a full check runs", p.call(t, owner, http.MethodPost, recheckTarget(2), nil))
		if got := p.c.ex.Work().Queued; len(got) != 0 {
			t.Errorf("queued %+v, want nothing", got)
		}
		release()
		p.awaitFinished(t, uint64(a.PassID))
		p.awaitReleased(t)
	})

	t.Run("the re-check waits for its entry's lock", func(t *testing.T) {
		unlock, err := p.c.entryLocks.Lock(t.Context(), 1)
		if err != nil {
			t.Fatal(err)
		}
		held := make(chan *httptest.ResponseRecorder, 1)
		r := p.request(t, owner, http.MethodPost, recheckTarget(1), nil)
		go func() { held <- p.serveDaemon(t, r) }()
		other := p.recheckEntry(t, owner, 2)
		p.awaitFinished(t, uint64(other.PassID))
		select {
		case w := <-held:
			t.Fatalf("the re-check of 1 answered %d %s while its lock was held", w.Code, w.Body)
		default:
		}
		unlock()
		select {
		case w := <-held:
			p.awaitFinished(t, uint64(decodeStarted(t, "the re-check of 1", w, http.StatusAccepted).PassID))
		case <-time.After(time.Minute):
			t.Fatal("the re-check of 1 did not answer within a minute of its lock's release")
		}
	})
}
