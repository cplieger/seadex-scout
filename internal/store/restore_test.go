package store_test

import (
	"errors"
	"log/slog"
	"os"
	"slices"
	"testing"
	"time"

	"github.com/cplieger/go/slogx/capture"
	"github.com/cplieger/go/sqlitestore"
	"github.com/cplieger/go/sqlitestore/backup"
	"github.com/cplieger/seadex-scout/internal/store"
	"github.com/cplieger/seadex-scout/internal/store/storetest"
)

var restoreT0 = time.Date(2026, 11, 6, 3, 0, 0, 0, time.UTC)

// restoring is a stopped app's store and a backup of it, which holds fill's
// rows. Since the backup the override went and the key "after" was made.
type restoring struct {
	dir, backup string
	o           store.Options
}

func newRestoring(t *testing.T) *restoring {
	t.Helper()
	r := &restoring{dir: t.TempDir(), o: store.Options{Now: func() time.Time { return restoreT0 }}}
	st := r.open(t)
	fill(t, st)
	r.backup = storetest.Backup(t, st)
	r.o.Restoring = r.backup
	storetest.Write(t, st, func(tx *store.Tx) error {
		_, err := tx.Exec("delete from overrides")
		return errors.Join(err, saveKey("after")(tx))
	})
	r.close(t, st)
	return r
}

func (r *restoring) open(t *testing.T) *store.Store {
	t.Helper()
	st, err := store.Open(t.Context(), r.dir, r.o)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	return st
}

func (r *restoring) close(t *testing.T, st *store.Store) {
	t.Helper()
	if err := st.Close(); err != nil {
		t.Fatal(err)
	}
}

func (r *restoring) restore(t *testing.T, withoutToday bool) *store.Store {
	t.Helper()
	b, err := backup.New(store.BackupConfig(r.dir, &r.o))
	if err != nil {
		t.Fatal(err)
	}
	if err := b.Restore(t.Context(), backup.Choice{Names: []string{r.backup}, WithoutToday: withoutToday}); err != nil {
		t.Fatal(err)
	}
	return r.open(t)
}

// wantKeys fails t unless st holds the usable feed keys named and secrets
// sealed secrets.
func wantKeys(t *testing.T, st *store.Store, secrets int, names ...string) {
	t.Helper()
	storetest.Read(t, st, func(r *store.ReadTx) error {
		got, err := store.All(r, store.Column[string], "select name from feed_keys where revoked_at = 0 order by id")
		if !slices.Equal(got, names) {
			t.Errorf("the usable feed keys %q, want %q", got, names)
		}
		return err
	})
	if n := storetest.Count(t, st, "settings_secrets", "sealed = ?", sealedKey); n != secrets {
		t.Errorf("%d secrets, want %d", n, secrets)
	}
}

func TestRestore(t *testing.T) {
	t.Run("data comes back, today's feed keys and secrets stay, and it is told once", func(t *testing.T) {
		rec, r := capture.Default(t), newRestoring(t)
		st := r.restore(t, false)
		wantKeys(t, st, 1, "before", "after")
		for table, want := range map[string]int{
			"overrides": 1, "settings": 1, "catalogue": 0, "map_entries": 0, "health": 0, "catalogue_fetch": 1, "map_release": 1,
		} {
			if n := storetest.Count(t, st, table, ""); n != want {
				t.Errorf("%d rows of %s, want %d", n, table, want)
			}
		}
		if storetest.Count(t, st, "map_release", "tag = ''") != 1 {
			t.Error("the map is still called loaded")
		}
		var got store.RestoreRecord
		storetest.Read(t, st, func(r *store.ReadTx) (err error) { got, _, err = r.LastRestore(); return err })
		if got.At != restoreT0 || got.Backup != r.backup || time.Since(got.BackupAt) > time.Hour {
			t.Errorf("the record %+v, want a restore at %v of %s", got, restoreT0, r.backup)
		}
		for range 2 {
			if err := st.Start(t.Context()); err != nil {
				t.Fatal(err)
			}
		}
		if n := rec.CountLevel(slog.LevelWarn, "store restored"); n != 1 {
			t.Errorf("told %d times, want once", n)
		}
	})
	t.Run("a start that fails tells the restore again", func(t *testing.T) {
		rec, r := capture.Default(t), newRestoring(t)
		st, mine := r.restore(t, false), errors.New("mine")
		if err := st.Start(t.Context(), func(*store.Tx) error { return mine }); !errors.Is(err, mine) {
			t.Fatalf("Start = %v", err)
		}
		if err := st.Start(t.Context()); err != nil || rec.Count("store restored") != 1 {
			t.Errorf("Start = %v, lines %v", err, rec.Messages())
		}
	})
	t.Run("a damaged store of today gives nothing", func(t *testing.T) {
		r := newRestoring(t)
		if err := os.WriteFile(live(r.dir), []byte("damaged"), 0o600); err != nil {
			t.Fatal(err)
		}
		wantKeys(t, r.restore(t, true), 0, "before")
	})
	t.Run("after a reset the backup's feed keys come back", func(t *testing.T) {
		r := newRestoring(t)
		if err := sqlitestore.Reset(t.Context(), store.BackupConfig(r.dir, &r.o).Store, "seadex-scout"); err != nil {
			t.Fatal(err)
		}
		wantKeys(t, r.restore(t, false), 0, "before")
	})
	t.Run("a feed key only the backup has does not come in", func(t *testing.T) {
		r := newRestoring(t)
		st := r.open(t)
		storetest.Write(t, st, func(tx *store.Tx) error { _, err := tx.Exec("delete from feed_keys where name = 'before'"); return err })
		r.close(t, st)
		wantKeys(t, r.restore(t, false), 1, "after")
	})
}

// TestGoingBack: the state before a restore comes back whole, but a key
// revoked since stays revoked.
func TestGoingBack(t *testing.T) {
	r := newRestoring(t)
	st := r.restore(t, false)
	storetest.Write(t, st, func(tx *store.Tx) error {
		_, err := tx.Exec("update feed_keys set revoked_at = 5 where name = 'before'")
		return errors.Join(err, saveKey("since")(tx))
	})
	r.close(t, st)
	if err := sqlitestore.Back(t.Context(), store.BackupConfig(r.dir, &r.o).Store, ""); err != nil {
		t.Fatal(err)
	}
	st = r.open(t)
	wantKeys(t, st, 1, "after", "since")
	if n := storetest.Count(t, st, "overrides", ""); n != 0 {
		t.Errorf("%d overrides, want none as before the restore", n)
	}
}
