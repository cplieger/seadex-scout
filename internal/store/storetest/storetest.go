// Package storetest gives a test a store of its own.
package storetest

import (
	"sync"
	"sync/atomic"
	"testing"

	"github.com/cplieger/go/sqlitestore"
	"github.com/cplieger/go/sqlitestore/backup"
	"github.com/cplieger/seadex-scout/internal/store"
)

// Open opens a new store that is closed with t. Each of with changes the
// options it opens under.
func Open(t testing.TB, with ...func(*store.Options)) *store.Store {
	t.Helper()
	n := &atomic.Uint64{}
	o := store.Options{Build: "test", Told: func([]string) { n.Add(1) }}
	for _, fn := range with {
		fn(&o)
	}
	st, err := store.Open(t.Context(), t.TempDir(), o)
	if err != nil {
		t.Fatalf("open the store: %v", err)
	}
	told.Store(st, n)
	t.Cleanup(func() {
		told.Delete(st)
		if err := st.Close(); err != nil {
			t.Errorf("close the store: %v", err)
		}
	})
	return st
}

// File hands db the open file, for the faults of sqlitestore's storetest.
func File(db **sqlitestore.DB) func(*store.Options) {
	return func(o *store.Options) { o.Opened = func(f *sqlitestore.DB) { *db = f } }
}

// Backup makes a backup of st by hand and answers the name of the app's file.
func Backup(t testing.TB, st *store.Store) string {
	t.Helper()
	made, err := st.Files().Backups.Run(t.Context(), backup.ByHand, "")
	if err != nil {
		t.Fatalf("back up the store: %v", err)
	}
	for i := range made {
		if made[i].File == "seadex-scout" {
			return made[i].Name
		}
	}
	t.Fatalf("no backup of the app's file among %d", len(made))
	return ""
}

// Write runs fn in one write of st and fails t on its error.
func Write(t testing.TB, st *store.Store, fn func(tx *store.Tx) error) {
	t.Helper()
	if err := st.Write(t.Context(), store.Op{Name: "test"}, fn); err != nil {
		t.Fatalf("write: %v", err)
	}
}

// Read runs fn on one moment of st and fails t on its error.
func Read(t testing.TB, st *store.Store, fn func(r *store.ReadTx) error) {
	t.Helper()
	if err := st.View(t.Context(), fn); err != nil {
		t.Fatalf("read: %v", err)
	}
}

// told counts, by store that Open gave, the writes that changed a topic.
var told sync.Map

// Rev is how many writes of st, which Open gave, changed something a page
// shows.
func Rev(t testing.TB, st *store.Store) uint64 {
	t.Helper()
	n, ok := told.Load(st)
	if !ok {
		t.Fatal("storetest did not open this store")
	}
	return n.(*atomic.Uint64).Load() //nolint:errcheck // Open stores nothing else
}

// Count is how many rows of table meet where, all of them for "".
func Count(t testing.TB, st *store.Store, table, where string, args ...any) (n int) {
	t.Helper()
	query := "select count(*) from " + table
	if where != "" {
		query += " where " + where
	}
	Read(t, st, func(r *store.ReadTx) (err error) {
		n, err = store.Value[int](r, query, args...)
		return err
	})
	return n
}
