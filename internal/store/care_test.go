package store_test

import (
	"context"
	"errors"
	"log/slog"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/cplieger/bolttable"
	"github.com/cplieger/go/slogx/capture"
	"github.com/cplieger/seadex-scout/internal/store"
)

// commitOps records the op of every commit through Options.CommitFault.
type commitOps struct {
	ops []string
	mu  sync.Mutex
}

func (c *commitOps) fault(ctx context.Context) error {
	op, _ := store.OpOf(ctx)
	c.mu.Lock()
	c.ops = append(c.ops, op)
	c.mu.Unlock()
	return nil
}

func (c *commitOps) count(op string) int {
	c.mu.Lock()
	defer c.mu.Unlock()
	n := 0
	for _, o := range c.ops {
		if o == op {
			n++
		}
	}
	return n
}

// pruneTwo deletes at most two rows of table per call, lowest key first, and
// reports more while rows remain.
func pruneTwo(table *bolttable.Table[uint64, anyRow], calls *int, ops *[]string) store.RetainFunc {
	return func(tx *store.Tx, _ time.Time) (bool, error) {
		*calls++
		*ops = append(*ops, tx.Op().Name)
		var keys []uint64
		err := table.Scan(tx.Read(), bolttable.Range{}, func(k uint64, _ *anyRow) (bool, error) {
			keys = append(keys, k)
			return true, nil
		})
		if err != nil {
			return false, err
		}
		for i, k := range keys {
			if i == 2 {
				return true, nil
			}
			if _, err := table.Delete(tx.Tx, k); err != nil {
				return false, err
			}
		}
		return false, nil
	}
}

func countRows(t *testing.T, st *store.Store, table *bolttable.Table[uint64, anyRow]) int {
	t.Helper()
	n := 0
	err := st.View(t.Context(), func(r *bolttable.ReadTx) error {
		return table.Scan(r, bolttable.Range{}, func(uint64, *anyRow) (bool, error) {
			n++
			return true, nil
		})
	})
	if err != nil {
		t.Fatal(err)
	}
	return n
}

func fillRows(t *testing.T, st *store.Store, table *bolttable.Table[uint64, anyRow], n int) {
	t.Helper()
	err := st.Write(t.Context(), testOp, func(tx *store.Tx) error {
		for i := range n {
			if err := table.Put(tx.Tx, uint64(i+1), &anyRow{N: i}); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}

func TestCare(t *testing.T) {
	t.Run("a retention function runs in its own care.prune commits while it answers more", func(t *testing.T) {
		p := newPolicySchema(t, 1, 1, false)
		var calls int
		var ops []string
		var gotNow time.Time
		prune := pruneTwo(p.derived, &calls, &ops)
		err := store.Retain(p.s, tDerived, store.Hourly, func(tx *store.Tx, now time.Time) (bool, error) {
			gotNow = now
			return prune(tx, now)
		})
		if err != nil {
			t.Fatal(err)
		}
		commits := &commitOps{}
		st := openWith(t, p, filepath.Join(t.TempDir(), "s.db"), store.Options{CommitFault: commits.fault})
		defer closeStore(t, st)
		fillRows(t, st, p.derived, 5)

		now := time.Date(2026, 11, 6, 4, 0, 0, 0, time.UTC)
		beats := 0
		st.RunCare(t.Context(), store.Hourly, now, func() { beats++ })
		if beats != 3 {
			t.Errorf("beats = %d, want one per care.prune write", beats)
		}
		if n := countRows(t, st, p.derived); n != 0 {
			t.Errorf("rows left = %d, want all pruned", n)
		}
		if calls != 3 {
			t.Errorf("calls = %d, want 3 (2, 2, then 1 row)", calls)
		}
		if n := commits.count(store.OpCarePrune.Name); n != 3 {
			t.Errorf("care.prune commits = %d, want one per call", n)
		}
		for _, op := range ops {
			if op != store.OpCarePrune.Name {
				t.Errorf("a retention function ran in op %q, want %q", op, store.OpCarePrune.Name)
			}
		}
		if !gotNow.Equal(now) {
			t.Errorf("now passed = %v, want %v", gotNow, now)
		}
	})

	t.Run("a failing function rolls back and leaves the others running", func(t *testing.T) {
		rec := capture.Default(t)
		p := newPolicySchema(t, 1, 1, false)
		boom := errors.New("boom")
		err := store.Retain(p.s, tDurable, store.Hourly, func(tx *store.Tx, _ time.Time) (bool, error) {
			if _, err := p.durable.Delete(tx.Tx, 1); err != nil {
				return false, err
			}
			return false, boom
		})
		if err != nil {
			t.Fatal(err)
		}
		var calls int
		var ops []string
		if err := store.Retain(p.s, tDerived, store.Hourly, pruneTwo(p.derived, &calls, &ops)); err != nil {
			t.Fatal(err)
		}
		st := p.open(t, filepath.Join(t.TempDir(), "s.db"))
		defer closeStore(t, st)
		p.put(t, st, 1)

		st.RunCare(t.Context(), store.Hourly, time.Now(), func() {})
		if d, u := p.rows(t, st); d != -1 || u != 1 {
			t.Errorf("rows = derived %d, durable %d; want the derived pruned and the failed delete rolled back", d, u)
		}
		if n := rec.CountLevel(slog.LevelError, ""); n != 1 {
			t.Errorf("ERROR lines = %d, want 1: %v", n, rec.Messages())
		}
		if v, ok := rec.AttrValue("", "table"); !ok || v != "u.t" {
			t.Errorf("table named = %q (%v), want u.t", v, ok)
		}
	})

	t.Run("only the run's schedule is called", func(t *testing.T) {
		p := newPolicySchema(t, 1, 1, false)
		var hourly, daily int
		err := errors.Join(
			store.Retain(p.s, tDerived, store.Hourly, func(*store.Tx, time.Time) (bool, error) { hourly++; return false, nil }),
			store.Retain(p.s, tDurable, store.Daily, func(*store.Tx, time.Time) (bool, error) { daily++; return false, nil }),
		)
		if err != nil {
			t.Fatal(err)
		}
		st := p.open(t, filepath.Join(t.TempDir(), "s.db"))
		defer closeStore(t, st)
		st.RunCare(t.Context(), store.Daily, time.Now(), func() {})
		if hourly != 0 || daily != 1 {
			t.Errorf("a daily run called hourly %d, daily %d; want 0 and 1", hourly, daily)
		}
		st.RunCare(t.Context(), store.Hourly, time.Now(), func() {})
		if hourly != 1 || daily != 1 {
			t.Errorf("after an hourly run: hourly %d, daily %d; want 1 and 1", hourly, daily)
		}
	})

	t.Run("a cancelled run stops repeating", func(t *testing.T) {
		p := newPolicySchema(t, 1, 1, false)
		ctx, cancel := context.WithCancel(t.Context())
		calls := 0
		err := store.Retain(p.s, tDerived, store.Hourly, func(*store.Tx, time.Time) (bool, error) {
			calls++
			cancel()
			return true, nil
		})
		if err != nil {
			t.Fatal(err)
		}
		st := p.open(t, filepath.Join(t.TempDir(), "s.db"))
		defer closeStore(t, st)
		st.RunCare(ctx, store.Hourly, time.Now(), func() {})
		if calls != 1 {
			t.Errorf("calls = %d, want 1: a function that always answers more stops at cancellation", calls)
		}
	})

	t.Run("a registration after Open is refused", func(t *testing.T) {
		p := newPolicySchema(t, 1, 1, false)
		closeStore(t, p.open(t, filepath.Join(t.TempDir(), "s.db")))
		err := store.Retain(p.s, tDerived, store.Hourly, func(*store.Tx, time.Time) (bool, error) { return false, nil })
		if err == nil {
			t.Error("Retain after Open = nil, want refused")
		}
	})

	t.Run("an unknown schedule is refused", func(t *testing.T) {
		p := newPolicySchema(t, 1, 1, false)
		if err := store.Retain(p.s, tDerived, "weekly", func(*store.Tx, time.Time) (bool, error) { return false, nil }); err == nil {
			t.Error("Retain on schedule weekly = nil, want refused")
		}
	})
}
