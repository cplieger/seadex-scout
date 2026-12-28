package store_test

import (
	"log/slog"
	"path/filepath"
	"strconv"
	"testing"

	"github.com/cplieger/bolttable"
	"github.com/cplieger/go/slogx/capture"
	"github.com/cplieger/seadex-scout/internal/store"
)

func TestCompaction(t *testing.T) {
	t.Run("an open over a file past both thresholds compacts and logs both sizes", func(t *testing.T) {
		store.SetCompactPolicy(t, bolttable.CompactPolicy{MinFreeRatio: 0.2, MinFreeBytes: 1 << 20})
		path := filepath.Join(t.TempDir(), "s.db")
		p := newPolicySchema(t, 1, 1, false)
		st := p.open(t, path)
		pad := make([]byte, 4096)
		for i := range 1024 {
			err := st.Write(t.Context(), testOp, func(tx *store.Tx) error {
				return p.derived.Put(tx.Tx, uint64(i), &anyRow{N: i, Pad: string(pad)})
			})
			if err != nil {
				t.Fatal(err)
			}
		}
		err := st.Write(t.Context(), testOp, func(tx *store.Tx) error {
			for i := range 1024 {
				if _, err := p.derived.Delete(tx.Tx, uint64(i)); err != nil {
					return err
				}
			}
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
		closeStore(t, st)

		rec := capture.Default(t)
		st = p.open(t, path)
		defer closeStore(t, st)
		if !st.OpenReport().Compacted {
			t.Fatal("the open did not compact")
		}
		if n := rec.CountLevel(slog.LevelInfo, "store compacted"); n != 1 {
			t.Fatalf("store compacted lines = %d, want 1: %v", n, rec.Messages())
		}
		before, okB := rec.AttrValue("store compacted", "size_before")
		after, okA := rec.AttrValue("store compacted", "size_after")
		b, errB := strconv.ParseInt(before, 10, 64)
		a, errA := strconv.ParseInt(after, 10, 64)
		if !okB || !okA || errB != nil || errA != nil || a <= 0 || a >= b {
			t.Errorf("sizes logged = before %q, after %q; want both, the after smaller", before, after)
		}
	})
}
