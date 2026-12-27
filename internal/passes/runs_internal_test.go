package passes

import (
	"errors"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/cplieger/bolttable"
	"github.com/cplieger/seadex-scout/internal/store"
)

// TestBySeqMissingRun pins that a by_seq entry naming an absent runs row
// fails the scan as a corrupt runs.runs, never a short activity list.
// bolttable writes an index with its table and Open's Verify repairs a
// stale entry, so the disagreement is built from a second table's index:
// ghost holds runs 1 to 3, runs.runs only 1 and 3.
func TestBySeqMissingRun(t *testing.T) {
	s, err := store.NewSchema()
	if err != nil {
		t.Fatal(err)
	}
	tables, err := Declare(s, time.Now, func(s string) string { return s })
	if err != nil {
		t.Fatal(err)
	}
	ghost, err := store.Define[uint64, runRow](s, store.TableSpec{Namespace: store.NSRuns, Name: "ghost", Prefix: 0x27}, bolttable.Uint64Key{}, 1)
	if err != nil {
		t.Fatal(err)
	}
	ghostSeq, err := bolttable.DefineIndex(ghost, "ghost.by_seq", bolttable.IndexOptions{Unique: true, Version: 1}, seqEntries)
	if err != nil {
		t.Fatal(err)
	}
	st, err := store.Open(filepath.Join(t.TempDir(), "seadex-scout.db"), s, store.Options{Build: "test"})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	err = st.Write(t.Context(), OpRunStart, func(tx *store.Tx) error {
		for id := uint64(1); id <= 3; id++ {
			row := runRow{Kind: string(KindFull), Trigger: "schedule", Queued: 1, Finished: 2, Seq: id}
			if err := ghost.Put(tx.Tx, id, &row); err != nil {
				return err
			}
			if id != 2 {
				if err := tables.runs.Put(tx.Tx, id, &row); err != nil {
					return err
				}
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	broken := *tables
	broken.bySeq = ghostSeq
	var seen []uint64
	err = st.View(t.Context(), func(r *bolttable.ReadTx) error {
		return broken.BySeq(r, &bolttable.Range{}, func(rec *Record) (bool, error) {
			seen = append(seen, rec.ID)
			return true, nil
		})
	})
	if !errors.Is(err, bolttable.ErrCorrupt) {
		t.Fatalf("err = %v, runs %v; want ErrCorrupt", err, seen)
	}
	if c := st.Corrupt(); !slices.Equal(c, []string{"runs.runs"}) {
		t.Errorf("corrupt = %v, want [runs.runs]", c)
	}
}
