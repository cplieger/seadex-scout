// Package storetest gives a test a store of its own.
package storetest

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/cplieger/go/sqlitestore"
	"github.com/cplieger/go/sqlitestore/backup"
	"github.com/cplieger/seadex-scout/internal/store"
)

// Empty is each file of a store just made, by its name. Making the tables takes longer than
// opening a store, so a test lays these with Lay in place of it. A synctest bubble may not be
// the first to ask.
var Empty = sync.OnceValues(func() (map[string][]byte, error) {
	dir, err := os.MkdirTemp("", "empty-store")
	if err != nil {
		return nil, err
	}
	defer func() { _ = os.RemoveAll(dir) }()
	st, err := store.Open(context.Background(), dir, store.Options{Build: "empty"})
	if err != nil {
		return nil, err
	}
	if err = st.Close(); err != nil {
		return nil, err
	}
	live := store.LiveDir(dir)
	entries, err := os.ReadDir(live)
	if err != nil {
		return nil, err
	}
	files := map[string][]byte{}
	for _, e := range entries {
		if files[e.Name()], err = os.ReadFile(filepath.Join(live, e.Name())); err != nil {
			return nil, err
		}
	}
	return files, nil
})

// Lay puts a store just made below dir, unless one lies there.
func Lay(t interface {
	Helper()
	Fatalf(format string, args ...any)
}, dir string,
) {
	t.Helper()
	files, err := Empty()
	if err != nil {
		t.Fatalf("making an empty store: %v", err)
	}
	live := store.LiveDir(dir)
	if err := os.Mkdir(live, 0o700); errors.Is(err, fs.ErrExist) {
		return
	} else if err != nil {
		t.Fatalf("laying an empty store: %v", err)
	}
	for name, b := range files {
		if err := os.WriteFile(filepath.Join(live, name), b, 0o600); err != nil {
			t.Fatalf("laying an empty store: %v", err)
		}
	}
}

// Open opens a new store that is closed with t. Each of with changes the
// options it opens under, and then the store is made under them.
func Open(t testing.TB, with ...func(*store.Options)) *store.Store {
	t.Helper()
	n := &atomic.Uint64{}
	o := store.Options{Build: "test", Told: func([]string) { n.Add(1) }}
	for _, fn := range with {
		fn(&o)
	}
	dir := t.TempDir()
	if len(with) == 0 {
		Lay(t, dir)
	}
	st, err := store.Open(t.Context(), dir, o)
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
