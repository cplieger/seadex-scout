package store_test

import (
	"bytes"
	"database/sql"
	"errors"
	"log/slog"
	"os"
	"slices"
	"testing"
	"time"

	"github.com/cplieger/go/core/slogx/capture"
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

func (*restoring) close(t *testing.T, st *store.Store) {
	t.Helper()
	if err := st.Close(); err != nil {
		t.Fatal(err)
	}
}

func (r *restoring) bringBack(t *testing.T, withoutToday ...string) error {
	t.Helper()
	b, err := backup.New(store.BackupConfig(r.dir, &r.o))
	if err != nil {
		t.Fatal(err)
	}
	return b.Restore(t.Context(), backup.Choice{Names: []string{r.backup}, WithoutToday: withoutToday})
}

func (r *restoring) restore(t *testing.T, withoutToday ...string) *store.Store {
	t.Helper()
	if err := r.bringBack(t, withoutToday...); err != nil {
		t.Fatal(err)
	}
	return r.open(t)
}

// damageTable writes over the first page of a table in the file of today, whose other tables
// stay readable.
func (r *restoring) damageTable(t *testing.T, table string) {
	t.Helper()
	db, err := sql.Open("sqlite", live(r.dir))
	if err != nil {
		t.Fatal(err)
	}
	var page, size int64
	err = errors.Join(db.QueryRowContext(t.Context(), "select rootpage, (select page_size from pragma_page_size) from sqlite_schema where name = ?", table).Scan(&page, &size), db.Close())
	if err != nil {
		t.Fatal(err)
	}
	f, err := os.OpenFile(live(r.dir), os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	_, err = f.WriteAt(bytes.Repeat([]byte{0xff}, int(size)), (page-1)*size)
	if err = errors.Join(err, f.Close()); err != nil {
		t.Fatal(err)
	}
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
	if n := storetest.Count(t, st, "settings_secrets", "text is not null"); n != secrets {
		t.Errorf("%d secrets, want %d", n, secrets)
	}
}

func TestRestore(t *testing.T) {
	t.Run("data comes back, today's feed keys and secrets stay, and it is told once", func(t *testing.T) {
		rec, r := capture.Default(t), newRestoring(t)
		st := r.restore(t)
		wantKeys(t, st, 1, "before", "after")
		for table, want := range map[string]int{
			"overrides": 1, "settings_sections": 1, "catalogue": 0, "map_entries": 0, "health": 0, "catalogue_fetch": 1, "map_release": 1,
		} {
			if n := storetest.Count(t, st, table, ""); n != want {
				t.Errorf("%d rows of %s, want %d", n, table, want)
			}
		}
		if storetest.Count(t, st, "map_release", "tag = ''") != 1 {
			t.Error("the map is still called loaded")
		}
		if got := st.Restored(); time.Since(got.At) > time.Hour || time.Since(got.BackupAt) > time.Hour || got.At.Before(got.BackupAt) {
			t.Errorf("the restore %+v, want one of now of a backup made before it", got)
		}
		for range 2 {
			if err := st.Start(t.Context()); err != nil {
				t.Fatal(err)
			}
		}
		if n := rec.CountLevel(slog.LevelWarn, "store.restore.done"); n != 1 {
			t.Errorf("told %d times, want once", n)
		}
	})
	t.Run("a start that fails tells the restore again", func(t *testing.T) {
		rec, r := capture.Default(t), newRestoring(t)
		st, mine := r.restore(t), errors.New("mine")
		if err := st.Start(t.Context(), func(*store.Tx) error { return mine }); !errors.Is(err, mine) {
			t.Fatalf("Start = %v", err)
		}
		if err := st.Start(t.Context()); err != nil || rec.Count("store.restore.done") != 1 {
			t.Errorf("Start = %v, lines %v", err, rec.Messages())
		}
	})
	t.Run("a damaged store of today gives nothing", func(t *testing.T) {
		r := newRestoring(t)
		if err := os.WriteFile(live(r.dir), []byte("damaged"), 0o600); err != nil {
			t.Fatal(err)
		}
		wantKeys(t, r.restore(t, "seadex-scout"), 0)
	})
	t.Run("a store of today whose feed keys alone are damaged asks first, and then those of the backup are off", func(t *testing.T) {
		r := newRestoring(t)
		r.damageTable(t, "feed_keys")
		if err := r.bringBack(t); !errors.Is(err, sqlitestore.ErrToday) {
			t.Fatalf("Restore = %v, want ErrToday until somebody agrees", err)
		}
		st := r.restore(t, "seadex-scout")
		wantKeys(t, st, 0)
		if !st.Restored().FeedKeysOff {
			t.Errorf("told as %+v, want the feed keys off", st.Restored())
		}
	})
	t.Run("after a reset the backup's feed keys come back revoked, and it is told", func(t *testing.T) {
		r := newRestoring(t)
		if err := sqlitestore.Reset(t.Context(), store.BackupConfig(r.dir, &r.o).Store, "seadex-scout"); err != nil {
			t.Fatal(err)
		}
		rec, st := capture.Default(t), r.restore(t)
		wantKeys(t, st, 0)
		if n := storetest.Count(t, st, "feed_keys", "name = 'before' and revoked_at > 0"); n != 1 {
			t.Errorf("%d revoked keys of the backup in the list, want its one", n)
		}
		if err := st.Start(t.Context()); err != nil || !rec.HasAttr("store.restore.done", "detail", store.FeedKeysOffSays) || !st.Restored().FeedKeysOff {
			t.Errorf("Start = %v, told %+v; want the log and the store to say that the feed keys are off", err, st.Restored())
		}
	})
	t.Run("a feed key only the backup has does not come in", func(t *testing.T) {
		r := newRestoring(t)
		st := r.open(t)
		storetest.Write(t, st, func(tx *store.Tx) error { _, err := tx.Exec("delete from feed_keys where name = 'before'"); return err })
		r.close(t, st)
		wantKeys(t, r.restore(t), 1, "after")
	})
}

// TestGoingBackAfterAReset: the store of today knows no feed key, so nobody can tell which of
// those of then were revoked since.
func TestGoingBackAfterAReset(t *testing.T) {
	r := newRestoring(t)
	conf := store.BackupConfig(r.dir, &r.o).Store
	if err := errors.Join(sqlitestore.Reset(t.Context(), conf, "seadex-scout"), sqlitestore.Back(t.Context(), conf, "")); err != nil {
		t.Fatal(err)
	}
	st := r.open(t)
	wantKeys(t, st, 1)
	if got := st.Restored(); !got.FeedKeysOff || time.Since(got.At) > time.Minute || !got.BackupAt.IsZero() {
		t.Errorf("the return is told as %+v, want the feed keys off since now, and no backup", got)
	}
}

// TestGoingBack: the state before a restore comes back whole, but a key
// revoked since stays revoked.
func TestGoingBack(t *testing.T) {
	r := newRestoring(t)
	st := r.restore(t)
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
