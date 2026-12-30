package store_test

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/cplieger/go/sqlitestore"
	"github.com/cplieger/go/sqlitestore/backup"
	"github.com/cplieger/seadex-scout/internal/store"
)

// TestMadeByPeople: the backup an app that nobody has set up makes of itself
// holds nothing a person made, and one that somebody moved here does.
func TestMadeByPeople(t *testing.T) {
	const saved = `insert into settings (part, version, saved_at, body, tag, from_tag, attempt) values ('display', 1, 1, '{}', 'tag-1', '', '')`
	const person = `insert into access_users (id, username, display_name, rights, oidc_name, enabled, owner, waiting) values (1, 'anna', 'Anna', '[]', '', 1, 1, 0)`
	open := func(t *testing.T, dir string) *store.Store {
		t.Helper()
		st, err := store.Open(t.Context(), dir, store.Options{Build: "test"})
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = st.Close() })
		return st
	}
	back := func(t *testing.T, st *store.Store) {
		t.Helper()
		if _, err := st.Backups().Run(t.Context(), backup.Nightly, ""); err != nil {
			t.Fatal(err)
		}
	}
	write := func(t *testing.T, db *sqlitestore.DB, sql string) {
		t.Helper()
		if err := db.Save(t.Context(), func(ctx context.Context, tx *sqlitestore.Tx) error {
			_, err := tx.ExecContext(ctx, sql)
			return err
		}); err != nil {
			t.Fatal(err)
		}
	}
	want := func(t *testing.T, st *store.Store, what string, made bool) {
		t.Helper()
		if got, err := st.MadeByPeople(t.Context()); err != nil || got != made {
			t.Errorf("%s: MadeByPeople = %v, %v; want %v", what, got, err, made)
		}
	}
	t.Run("its own backup of a fresh app", func(t *testing.T) {
		st := open(t, t.TempDir())
		want(t, st, "before any backup", false)
		back(t, st)
		want(t, st, "after the first night", false)
	})
	t.Run("a person's save", func(t *testing.T) {
		st := open(t, t.TempDir())
		if err := st.Write(t.Context(), store.Op{Name: "test"}, func(tx *store.Tx) error { _, err := tx.Exec(saved); return err }); err != nil {
			t.Fatal(err)
		}
		want(t, st, "with a saved part", true)
	})
	t.Run("a backup from elsewhere", func(t *testing.T) {
		old, dir := open(t, t.TempDir()), t.TempDir()
		db, err := old.People()
		if err != nil {
			t.Fatal(err)
		}
		write(t, db, person)
		back(t, old)
		st := open(t, dir)
		f, err := old.Backups().List(t.Context())
		if err != nil || len(f.Backups) == 0 {
			t.Fatalf("backups = %v, %v", f.Backups, err)
		}
		if err := os.MkdirAll(store.BackupsDir(dir), 0o700); err != nil {
			t.Fatal(err)
		}
		for _, b := range f.Backups {
			raw, err := os.ReadFile(filepath.Join(f.Dir, b.Name))
			if err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(store.BackupsDir(dir), b.Name), raw, 0o600); err != nil {
				t.Fatal(err)
			}
		}
		want(t, st, "with somebody's backup in the folder", true)
	})
}
