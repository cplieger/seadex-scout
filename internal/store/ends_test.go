package store_test

import (
	"testing"

	"github.com/cplieger/go/sqlitestore"
	"github.com/cplieger/seadex-scout/internal/store"
	"github.com/cplieger/seadex-scout/internal/store/storetest"
)

// TestUncleanEnds: a start counts that the last run ended while it served and nobody had asked
// for it, once, and keeps the count. One that somebody stopped, and one that never served, is
// none. A file of then that comes back begins at 0, so that no older count looks like new ends.
func TestUncleanEnds(t *testing.T) {
	r := newRestoring(t)
	start := func() *store.Store {
		t.Helper()
		st := r.open(t)
		if err := st.Start(t.Context()); err != nil {
			t.Fatal(err)
		}
		return st
	}
	serving := func(st *store.Store, is bool) {
		t.Helper()
		if err := st.Serving(t.Context(), is); err != nil {
			t.Fatal(err)
		}
	}
	want := func(after string, st *store.Store, n uint64) {
		t.Helper()
		if got := st.UncleanEnds(); got != n {
			t.Errorf("after %s %d unclean ends, want %d", after, got, n)
		}
	}
	st := start()
	want("no end at all", st, 0)
	r.close(t, st)
	st = start()
	want("a start that never served", st, 0)
	serving(st, true)
	r.close(t, st) // as a kill leaves it
	st = start()
	want("an end while it served", st, 1)
	r.close(t, st)
	st = start()
	want("a start that never served", st, 1)
	serving(st, true)
	r.backup = storetest.Backup(t, st)
	serving(st, false)
	r.close(t, st)
	st = start()
	want("a stop", st, 1)
	r.close(t, st)
	st = r.restore(t)
	want("a restore", st, 0)
	r.close(t, st)
	if err := sqlitestore.Back(t.Context(), store.BackupConfig(r.dir, &r.o).Store, ""); err != nil {
		t.Fatal(err)
	}
	want("the way back", r.open(t), 0)
}
