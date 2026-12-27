package store_test

import (
	"path/filepath"
	"testing"

	"github.com/cplieger/bolttable"
	"github.com/cplieger/seadex-scout/internal/store"
)

func seedDue(t *testing.T, st *store.Store) bool {
	t.Helper()
	var due bool
	err := st.View(t.Context(), func(r *bolttable.ReadTx) error {
		var err error
		due, err = st.SeedDue(r)
		return err
	})
	if err != nil {
		t.Fatalf("SeedDue: %v", err)
	}
	return due
}

func TestSeedDue(t *testing.T) {
	t.Run("a new file and a fresh file are due", func(t *testing.T) {
		p := newPolicySchema(t, 1, 1, false)
		st := p.open(t, filepath.Join(t.TempDir(), "s.db"))
		defer closeStore(t, st)
		if !seedDue(t, st) {
			t.Error("a file that never committed is not due")
		}
		p.put(t, st, 1)
		if !seedDue(t, st) {
			t.Error("a fresh file is not due")
		}
	})

	t.Run("a store reset file is not due", func(t *testing.T) {
		st := newPolicySchema(t, 1, 1, false).open(t, filepath.Join(t.TempDir(), "s.db"))
		defer closeStore(t, st)
		if err := st.CommitCreated(t.Context(), store.OriginReset); err != nil {
			t.Fatal(err)
		}
		if seedDue(t, st) {
			t.Error("an origin=reset file is due")
		}
	})

	t.Run("a restored file is not due, before and after its first start", func(t *testing.T) {
		p := newPolicySchema(t, 1, 1, false)
		live := liveFile(t, p, 1)
		backup := writeBackup(t, newPolicySchema(t, 1, 1, false), 2)
		if _, err := store.Restore(live, backup, newPolicySchema(t, 1, 1, false).s, store.Options{}); err != nil {
			t.Fatalf("Restore: %v", err)
		}
		st := p.open(t, live)
		defer closeStore(t, st)
		if seedDue(t, st) {
			t.Error("a file holding the restored marker is due")
		}
		if err := st.Start(t.Context(), store.RestoreSteps{}); err != nil {
			t.Fatal(err)
		}
		if seedDue(t, st) {
			t.Error("a file holding a restore record is due")
		}
	})
}
