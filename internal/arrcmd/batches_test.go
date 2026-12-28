package arrcmd_test

import (
	"context"
	"errors"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/cplieger/bolttable"
	"github.com/cplieger/seadex-scout/internal/arrcmd"
	"github.com/cplieger/seadex-scout/internal/arrwalk"
	"github.com/cplieger/seadex-scout/internal/grablog"
	"github.com/cplieger/seadex-scout/internal/store"
	"github.com/cplieger/seadex-scout/internal/view"
)

// fixture is one store file holding the grab log and the batches, reopened
// as the daemon does: store.Open, then the start transaction's closers in
// their order.
type fixture struct {
	t     *testing.T
	st    *store.Store
	g     *grablog.Tables
	b     *arrcmd.Tables
	clock time.Time
	// redact is the batches' arr text rule.
	redact arrwalk.Redact
	path   string
}

func openFixture(t *testing.T) *fixture {
	t.Helper()
	return openRedacting(t, func(s string) string { return s })
}

// openRedacting is openFixture with redact as the batches' arr text rule.
func openRedacting(t *testing.T, redact arrwalk.Redact) *fixture {
	t.Helper()
	f := &fixture{t: t, path: filepath.Join(t.TempDir(), "seadex-scout.db"), clock: time.Date(2026, 11, 9, 12, 0, 0, 0, time.UTC), redact: redact}
	f.open()
	t.Cleanup(f.close)
	return f
}

func (f *fixture) now() time.Time { return f.clock }

func (f *fixture) open() {
	f.t.Helper()
	s, err := store.NewSchema()
	if err != nil {
		f.t.Fatal(err)
	}
	if f.g, err = grablog.Declare(s, time.Now, func(s string) string { return s }); err != nil {
		f.t.Fatal(err)
	}
	if f.b, err = arrcmd.Declare(s, f.g, f.now, f.redact); err != nil {
		f.t.Fatalf("Declare: %v", err)
	}
	if f.st, err = store.Open(f.path, s, store.Options{Build: "test"}); err != nil {
		f.t.Fatal(err)
	}
	err = f.st.Start(context.Background(), store.RestoreSteps{}, f.b.CloseInterrupted, f.g.RebuildOpen, func(tx *store.Tx) error {
		_, err := f.g.Apply(tx, grablog.Interrupted{})
		return err
	})
	if err != nil {
		f.t.Fatalf("start transaction: %v", err)
	}
}

func (f *fixture) close() {
	if f.st != nil {
		_ = f.st.Close()
		f.st = nil
	}
}

func (f *fixture) restart() {
	f.t.Helper()
	f.close()
	f.open()
}

var opTest = store.Op{Name: "arrcmd.test", Kind: store.KindObserve}

func (f *fixture) write(fn func(tx *store.Tx) error) error {
	return f.st.Write(context.Background(), opTest, fn)
}

func (f *fixture) must(fn func(tx *store.Tx) error) {
	f.t.Helper()
	if err := f.write(fn); err != nil {
		f.t.Fatal(err)
	}
}

func (f *fixture) begin(cred arrcmd.Credential, copies ...view.Key) uint64 {
	f.t.Helper()
	var id uint64
	f.must(func(tx *store.Tx) (err error) { id, err = f.b.Begin(tx, cred, copies); return err })
	return id
}

func (f *fixture) setLine(id uint64, i int, l arrcmd.Line) {
	f.t.Helper()
	f.must(func(tx *store.Tx) error { return f.b.SetLine(tx, id, i, &l) })
}

func (f *fixture) batch(id uint64) (arrcmd.Batch, bool) {
	f.t.Helper()
	var b arrcmd.Batch
	var found bool
	err := f.st.View(context.Background(), func(r *bolttable.ReadTx) (err error) { b, found, err = f.b.Batch(r, id); return err })
	if err != nil {
		f.t.Fatal(err)
	}
	return b, found
}

// request records the batch's grab of k (G1), as the batch goroutine's grab
// does before it calls the arr.
func (f *fixture) request(k view.Key, batch uint64) uint64 {
	f.t.Helper()
	var id uint64
	f.must(func(tx *store.Tx) (err error) {
		id, err = f.g.Apply(tx, grablog.Request{Copy: k, GUID: "guid-" + k.Arr, Title: "t", Attempt: grablog.Attempt{BatchID: batch}})
		return err
	})
	return id
}

func (f *fixture) answer(id uint64, code string) {
	f.t.Helper()
	f.must(func(tx *store.Tx) error {
		_, err := f.g.Apply(tx, grablog.Answered{ID: id, Answer: grablog.Answer{Code: code}})
		return err
	})
}

var (
	session = arrcmd.Credential{Kind: arrcmd.CredentialSession, ID: "session-1"}
	apiKey  = arrcmd.Credential{Kind: arrcmd.CredentialKey, ID: "key-7"}
	frieren = view.Key{Arr: "sonarr", AniListID: 154587}
	bebop   = view.Key{Arr: "sonarr", AniListID: 1}
	akira   = view.Key{Arr: "radarr", AniListID: 47}
	haruhi  = view.Key{Arr: "sonarr", AniListID: 849}
)

func TestBatchStates(t *testing.T) {
	want := []arrcmd.BatchState{"running", "done", "cancelled", "credential_ended", "interrupted"}
	if got := arrcmd.BatchStates(); !slices.Equal(got, want) {
		t.Errorf("BatchStates() = %v, want %v", got, want)
	}
	if slices.Contains(arrcmd.BatchStates(), "session_ended") {
		t.Error("a batch ends with its credential, a session or an API key: session_ended is not a state")
	}
}

func TestBegin(t *testing.T) {
	t.Run("a batch starts running with every copy queued", func(t *testing.T) {
		f := openFixture(t)
		id := f.begin(apiKey, frieren, akira)
		b, found := f.batch(id)
		if !found {
			t.Fatal("the batch is not stored")
		}
		if b.State != arrcmd.BatchRunning || !b.Started.Equal(f.clock) || !b.Ended.IsZero() || b.Credential != apiKey {
			t.Errorf("batch = %+v, want running since %v with no end, for %+v", b, f.clock, apiKey)
		}
		want := []arrcmd.Line{{Copy: frieren, State: arrcmd.LineQueued}, {Copy: akira, State: arrcmd.LineQueued}}
		if !linesEqual(b.Lines, want) {
			t.Errorf("lines = %+v, want %+v", b.Lines, want)
		}
	})

	t.Run("a second batch is refused while one runs, naming it", func(t *testing.T) {
		f := openFixture(t)
		first := f.begin(session, frieren)
		var second uint64
		err := f.write(func(tx *store.Tx) (err error) { second, err = f.b.Begin(tx, apiKey, []view.Key{akira}); return err })
		var running *arrcmd.RunningError
		if !errors.Is(err, arrcmd.ErrBatchRunning) || !errors.As(err, &running) || running.ID != first {
			t.Fatalf("second Begin = %d, %v; want a *RunningError naming batch %d", second, err, first)
		}
		if _, found := f.batch(first + 1); found {
			t.Error("the refused start wrote a batch")
		}
	})

	t.Run("a batch the restart closed lets the next start run", func(t *testing.T) {
		f := openFixture(t)
		first := f.begin(session, frieren)
		f.restart()
		second := f.begin(session, akira)
		if second == first {
			t.Errorf("the new batch reused id %d", first)
		}
		if b, _ := f.batch(second); b.State != arrcmd.BatchRunning {
			t.Errorf("new batch state = %s, want running", b.State)
		}
	})

	t.Run("a batch with no copy is refused", func(t *testing.T) {
		f := openFixture(t)
		if err := f.write(func(tx *store.Tx) error { _, err := f.b.Begin(tx, session, nil); return err }); err == nil {
			t.Error("Begin with no copy succeeded")
		}
	})
}

func TestSetLine(t *testing.T) {
	t.Run("a line's write keeps its copy and the other lines", func(t *testing.T) {
		f := openFixture(t)
		id := f.begin(session, frieren, akira)
		f.setLine(id, 1, arrcmd.Line{
			Copy: bebop, State: arrcmd.LineReview, Reason: arrcmd.ReasonArrRejected,
			Offered: arrcmd.Offered{Title: "[SubsPlease] Akira", Indexer: "seadex-scout (Nyaa)", Verdict: "rejected", Rejections: []string{"b", "a"}},
			OfferID: "0123456789abcdef0123456789abcdef", OfferIndex: 2,
		})
		b, _ := f.batch(id)
		want := []arrcmd.Line{{Copy: frieren, State: arrcmd.LineQueued}, {
			Copy: akira, State: arrcmd.LineReview, Reason: arrcmd.ReasonArrRejected,
			Offered: arrcmd.Offered{Title: "[SubsPlease] Akira", Indexer: "seadex-scout (Nyaa)", Verdict: "rejected", Rejections: []string{"a", "b"}},
			OfferID: "0123456789abcdef0123456789abcdef", OfferIndex: 2,
		}}
		if !linesEqual(b.Lines, want) {
			t.Errorf("lines = %+v, want %+v", b.Lines, want)
		}
	})

	t.Run("a line outside the batch is refused", func(t *testing.T) {
		f := openFixture(t)
		id := f.begin(session, frieren)
		for _, i := range []int{-1, 1} {
			if err := f.write(func(tx *store.Tx) error { return f.b.SetLine(tx, id, i, &arrcmd.Line{State: arrcmd.LineGrabbed}) }); err == nil {
				t.Errorf("SetLine(%d) on a one-copy batch succeeded", i)
			}
		}
	})

	t.Run("an ended or unknown batch takes no line", func(t *testing.T) {
		f := openFixture(t)
		id := f.begin(session, frieren)
		f.restart()
		for _, b := range []uint64{id, id + 1} {
			if err := f.write(func(tx *store.Tx) error { return f.b.SetLine(tx, b, 0, &arrcmd.Line{State: arrcmd.LineGrabbed}) }); err == nil {
				t.Errorf("SetLine on batch %d succeeded", b)
			}
		}
		if b, _ := f.batch(id); b.Lines[0].State == arrcmd.LineGrabbed {
			t.Error("the ended batch's line changed")
		}
	})
}

func TestCloseInterrupted(t *testing.T) {
	offer := "fedcba9876543210fedcba9876543210"

	t.Run("a running batch ends interrupted, keeping what each copy reached", func(t *testing.T) {
		f := openFixture(t)
		older := f.begin(session, haruhi)
		f.request(haruhi, older)
		f.restart()

		id := f.begin(session, frieren, bebop, akira, haruhi)
		f.setLine(id, 0, arrcmd.Line{State: arrcmd.LineGrabbed, Offered: arrcmd.Offered{Title: "Frieren"}, OfferID: offer, OfferIndex: 1})
		f.setLine(id, 1, arrcmd.Line{State: arrcmd.LineSearching, OfferID: offer, OfferIndex: 3})
		requested := f.request(bebop, id)
		f.clock = f.clock.Add(time.Hour)
		f.restart()

		b, _ := f.batch(id)
		if b.State != arrcmd.BatchInterrupted || !b.Ended.Equal(f.clock) {
			t.Errorf("batch = %s ended %v, want interrupted at %v", b.State, b.Ended, f.clock)
		}
		want := []arrcmd.Line{
			{Copy: frieren, State: arrcmd.LineGrabbed, Offered: arrcmd.Offered{Title: "Frieren"}, OfferID: offer, OfferIndex: 1},
			{Copy: bebop, State: arrcmd.LineReview, Reason: arrcmd.ReasonGrabAnswer, Code: grablog.AnswerInterrupted, OfferID: offer, OfferIndex: 3},
			{Copy: akira, State: arrcmd.LineReview, Reason: arrcmd.ReasonInterrupted},
			{Copy: haruhi, State: arrcmd.LineReview, Reason: arrcmd.ReasonInterrupted},
		}
		if !linesEqual(b.Lines, want) {
			t.Errorf("lines =\n%+v\nwant\n%+v", b.Lines, want)
		}
		var rec grablog.Record
		_ = f.st.View(context.Background(), func(r *bolttable.ReadTx) (err error) { rec, _, err = f.g.Record(r, requested); return err })
		if s := grablog.StateOf(&rec); s != grablog.Unconfirmed {
			t.Errorf("the requested copy's record is %s, want unconfirmed", s)
		}
	})

	t.Run("an answered grab gives its line the answer", func(t *testing.T) {
		f := openFixture(t)
		id := f.begin(session, frieren, bebop)
		f.setLine(id, 0, arrcmd.Line{State: arrcmd.LineSearching})
		f.answer(f.request(frieren, id), grablog.AnswerGrabbed)
		f.setLine(id, 1, arrcmd.Line{State: arrcmd.LineSearching})
		f.answer(f.request(bebop, id), "release_unavailable")
		f.restart()
		b, _ := f.batch(id)
		want := []arrcmd.Line{
			{Copy: frieren, State: arrcmd.LineGrabbed},
			{Copy: bebop, State: arrcmd.LineReview, Reason: arrcmd.ReasonGrabAnswer, Code: "release_unavailable"},
		}
		if !linesEqual(b.Lines, want) {
			t.Errorf("lines = %+v, want %+v", b.Lines, want)
		}
	})

	t.Run("the interrupted row decodes with every field the running row carried", func(t *testing.T) {
		f := openFixture(t)
		id := f.begin(apiKey, frieren, akira)
		f.setLine(id, 0, arrcmd.Line{
			State: arrcmd.LineReview, Reason: arrcmd.ReasonNotReturned,
			Offered: arrcmd.Offered{Title: "x", Indexer: "i", Verdict: "approved"}, OfferID: offer, OfferIndex: 4,
		})
		started := f.clock
		f.clock = f.clock.Add(time.Minute)
		f.restart()
		b, found := f.batch(id)
		if !found {
			t.Fatal("the batch is gone")
		}
		if b.ID != id || b.Credential != apiKey || !b.Started.Equal(started) {
			t.Errorf("batch = %+v, want id %d for %+v since %v", b, id, apiKey, started)
		}
		if l := b.Lines[0]; l.OfferID != offer || l.OfferIndex != 4 || l.Offered.Title != "x" || l.Reason != arrcmd.ReasonNotReturned {
			t.Errorf("line 0 = %+v, want its offer, display fields and reason kept", l)
		}
	})

	t.Run("an ended batch is left as it is", func(t *testing.T) {
		f := openFixture(t)
		id := f.begin(session, frieren)
		f.restart()
		ended, _ := f.batch(id)
		f.clock = f.clock.Add(time.Hour)
		f.restart()
		if b, _ := f.batch(id); !b.Ended.Equal(ended.Ended) || !linesEqual(b.Lines, ended.Lines) {
			t.Errorf("a second restart rewrote the ended batch: %+v, was %+v", b, ended)
		}
	})
}

func TestPrune(t *testing.T) {
	day := 24 * time.Hour
	now := time.Date(2026, 11, 9, 12, 0, 0, 0, time.UTC)

	t.Run("an ended batch is kept 7 days, a running one always", func(t *testing.T) {
		f := openFixture(t)
		var kept, gone uint64
		f.must(func(tx *store.Tx) (err error) {
			if gone, err = f.b.SeedEnded(tx, now.Add(-8*day), now.Add(-7*day)); err != nil {
				return err
			}
			kept, err = f.b.SeedEnded(tx, now.Add(-8*day), now.Add(-7*day+time.Millisecond))
			return err
		})
		f.clock = now.Add(-30 * day)
		running := f.begin(session, frieren)
		var more bool
		f.must(func(tx *store.Tx) (err error) { more, err = f.b.Prune(tx, now); return err })
		if more {
			t.Error("Prune reported more after deleting one batch")
		}
		if _, found := f.batch(gone); found {
			t.Error("a batch ended 7 days ago is kept")
		}
		if _, found := f.batch(kept); !found {
			t.Error("a batch ended under 7 days ago is gone")
		}
		if _, found := f.batch(running); !found {
			t.Error("a running batch is gone")
		}
	})

	t.Run("one call deletes at most 1,000 batches", func(t *testing.T) {
		f := openFixture(t)
		f.must(func(tx *store.Tx) error {
			for range 1001 {
				if _, err := f.b.SeedEnded(tx, now.Add(-9*day), now.Add(-8*day)); err != nil {
					return err
				}
			}
			return nil
		})
		for i, want := range []bool{true, false} {
			var more bool
			f.must(func(tx *store.Tx) (err error) { more, err = f.b.Prune(tx, now); return err })
			if more != want {
				t.Errorf("call %d: more = %v, want %v", i+1, more, want)
			}
		}
		for id := uint64(1); id <= 1001; id++ {
			if _, found := f.batch(id); found {
				t.Fatalf("batch %d survived two prunes", id)
			}
		}
	})
}

func linesEqual(a, b []arrcmd.Line) bool { return reflect.DeepEqual(a, b) }

// TestABatchWriteMeetsTheRuleHeldNow: a line whose rejection quoted a value
// the rule did not hold yet is redacted by the batch's next write, which
// carries it, once the rule holds that value.
func TestABatchWriteMeetsTheRuleHeldNow(t *testing.T) {
	const secret = "sentinel-passkey-a41d"
	held := ""
	f := openRedacting(t, func(s string) string {
		if held == "" {
			return s
		}
		return strings.ReplaceAll(s, held, "[redacted]")
	})
	id := f.begin(session, akira, bebop)
	f.setLine(id, 0, arrcmd.Line{State: arrcmd.LineReview, Reason: arrcmd.ReasonArrRejected, Offered: arrcmd.Offered{Rejections: []string{"refused " + secret}}})
	held = secret
	f.setLine(id, 1, arrcmd.Line{State: arrcmd.LineGrabbed})
	b, _ := f.batch(id)
	if got := b.Lines[0].Offered.Rejections; !slices.Equal(got, []string{"refused [redacted]"}) {
		t.Errorf("the carried line's rejections = %q, want them through the rule held at the write", got)
	}
}
