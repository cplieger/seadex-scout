package store_test

import (
	"context"
	"errors"
	"log/slog"
	"path/filepath"
	"slices"
	"sync/atomic"
	"testing"
	"time"

	"github.com/cplieger/bolttable"
	"github.com/cplieger/go/slogx/capture"
	"github.com/cplieger/seadex-scout/internal/store"
)

var opLinesBatch = store.Op{Name: "test.lines", Kind: store.KindObserve, Batch: true}

// lineHook hands every record to its recorder after on, when set, saw it.
// on is set before the writes it watches start.
type lineHook struct {
	*capture.Recorder
	on func(slog.Record)
}

func (h *lineHook) Handle(ctx context.Context, r slog.Record) error {
	if h.on != nil {
		h.on(r)
	}
	return h.Recorder.Handle(ctx, r)
}

func hookDefault(t *testing.T) *lineHook {
	t.Helper()
	_, rec := capture.New()
	h := &lineHook{Recorder: rec}
	capture.SwapDefault(t, slog.New(h))
	return h
}

func messagesSince(rec *capture.Recorder, mark int) []string {
	return rec.Messages()[mark:]
}

// TestChangeLinesFollowCommit pins the write helper: a line queued on
// a transaction is written once, after the commit, and never for a write
// the store does not hold.
func TestChangeLinesFollowCommit(t *testing.T) {
	for _, op := range []store.Op{testOp, opLinesBatch} {
		t.Run("a committed "+op.Name+" writes its lines once after its commit", func(t *testing.T) {
			h := hookDefault(t)
			p := newPolicySchema(t, 1, 1, false)
			st := p.open(t, filepath.Join(t.TempDir(), "s.db"))
			defer closeStore(t, st)

			var callbacks atomic.Bool
			var committed, afterCallbacks []bool
			h.on = func(r slog.Record) {
				if r.Message != "change line" {
					return
				}
				var found bool
				err := st.View(t.Context(), func(r *bolttable.ReadTx) error {
					var err error
					_, found, err = p.derived.Get(r, 1)
					return err
				})
				committed = append(committed, found && err == nil)
				afterCallbacks = append(afterCallbacks, callbacks.Load())
			}
			err := st.Write(t.Context(), op, func(tx *store.Tx) error {
				tx.Line(slog.LevelInfo, "change line", "n", 1)
				tx.Line(slog.LevelInfo, "change line", "n", 2)
				tx.AfterCommit(func() { callbacks.Store(true) })
				return p.derived.Put(tx.Tx, 1, &anyRow{N: 1})
			})
			if err != nil {
				t.Fatal(err)
			}
			if got := h.AttrValuesExact("change line", "n"); !slices.Equal(got, []string{"1", "2"}) {
				t.Errorf("the queued lines written = %q, want each once, in queue order", got)
			}
			if !slices.Equal(committed, []bool{true, true}) {
				t.Errorf("the row was readable at each line = %v, want every line written after the commit", committed)
			}
			if !slices.Equal(afterCallbacks, []bool{true, true}) {
				t.Errorf("the commit's callbacks had run at each line = %v, want every line written after them", afterCallbacks)
			}
		})
	}

	errBody := errors.New("the body refuses")
	failed := []struct {
		body    func(c commitSchema, tx *store.Tx, failCommit *atomic.Bool) error
		wantErr error
		name    string
		want    []string
	}{
		{
			name:    "a rolled-back write writes nothing",
			body:    func(commitSchema, *store.Tx, *atomic.Bool) error { return errBody },
			wantErr: errBody,
		},
		{
			name: "a failed commit writes only the write helper's ERROR",
			body: func(_ commitSchema, _ *store.Tx, failCommit *atomic.Bool) error {
				failCommit.Store(true)
				return nil
			},
			wantErr: bolttable.ErrCommit,
			want:    []string{"store write failed"},
		},
	}
	for _, c := range failed {
		t.Run(c.name, func(t *testing.T) {
			rec := capture.Default(t)
			cs := newCommitSchema(t)
			failCommit := new(atomic.Bool)
			st, err := store.Open(filepath.Join(t.TempDir(), "s.db"), cs.s, store.Options{CommitFault: func(context.Context) error {
				if failCommit.Swap(false) {
					return errors.New("no space left")
				}
				return nil
			}})
			if err != nil {
				t.Fatal(err)
			}
			defer closeStore(t, st)
			mark := rec.Len()
			err = st.Write(t.Context(), testOp, func(tx *store.Tx) error {
				tx.Line(slog.LevelInfo, "change line")
				if err := cs.plain.Put(tx.Tx, 1, &anyRow{N: 1}); err != nil {
					return err
				}
				return c.body(cs, tx, failCommit)
			})
			if !errors.Is(err, c.wantErr) {
				t.Fatalf("Write = %v, want %v", err, c.wantErr)
			}
			if got := messagesSince(rec, mark); !slices.Equal(got, c.want) {
				t.Errorf("lines written = %q, want %q", got, c.want)
			}
		})
	}

	t.Run("a discarded Batch run writes none and its re-run writes its lines once", func(t *testing.T) {
		rec := capture.Default(t)
		p := newPolicySchema(t, 1, 1, false)
		st := p.open(t, filepath.Join(t.TempDir(), "s.db"))
		defer closeStore(t, st)

		var runs atomic.Int32
		err := st.Write(t.Context(), opLinesBatch, func(tx *store.Tx) error {
			n := runs.Add(1)
			tx.Line(slog.LevelInfo, "batch line", "run", n)
			if err := p.derived.Put(tx.Tx, 1, &anyRow{N: int(n)}); err != nil {
				return err
			}
			if n == 1 {
				return errBody
			}
			return nil
		})
		if err != nil {
			t.Fatalf("Write = %v, want the re-run's commit", err)
		}
		if runs.Load() != 2 {
			t.Fatalf("the Batch body ran %d times, want bbolt's solo re-run after the failed first run", runs.Load())
		}
		if got := rec.AttrValuesExact("batch line", "run"); !slices.Equal(got, []string{"2"}) {
			t.Errorf("batch line runs written = %q, want only the committed re-run's", got)
		}
	})

	t.Run("a blocked line holds only its own write's return", func(t *testing.T) {
		const blockFor = time.Second
		h := hookDefault(t)
		p := newPolicySchema(t, 1, 1, false)
		st := p.open(t, filepath.Join(t.TempDir(), "s.db"))
		defer closeStore(t, st)

		entered, release := make(chan struct{}), make(chan struct{})
		var once, heldFull atomic.Bool
		h.on = func(r slog.Record) {
			if r.Message != "slow line" || !once.CompareAndSwap(false, true) {
				return
			}
			close(entered)
			select {
			case <-release:
			case <-time.After(blockFor):
				heldFull.Store(true)
			}
		}
		slow := make(chan error, 1)
		go func() {
			slow <- st.Write(context.Background(), testOp, func(tx *store.Tx) error {
				tx.Line(slog.LevelInfo, "slow line")
				return p.derived.Put(tx.Tx, 1, &anyRow{N: 1})
			})
		}()
		select {
		case <-entered:
		case err := <-slow:
			t.Fatalf("the slow write = %v and wrote no slow line", err)
		}

		var swapped bool
		err := st.Write(t.Context(), testOp, func(tx *store.Tx) error {
			tx.AfterCommit(func() { swapped = true })
			return p.derived.Put(tx.Tx, 2, &anyRow{N: 2})
		})
		var slowErr error
		select {
		case slowErr = <-slow:
			t.Error("the blocked line's write returned before its handler did")
		default:
			close(release)
			slowErr = <-slow
		}
		if err != nil || !swapped {
			t.Errorf("the next write = %v, its callback ran %t; want it committed with its callbacks", err, swapped)
		}
		if slowErr != nil {
			t.Errorf("the blocked line's write = %v", slowErr)
		}
		if heldFull.Load() {
			t.Errorf("the next commit's callbacks waited the blocked handler's full %v", blockFor)
		}
	})
}
