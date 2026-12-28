package store_test

import (
	"bytes"
	"context"
	"errors"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/cplieger/go/slogx/capture"
	"github.com/cplieger/seadex-scout/internal/store"
	"github.com/cplieger/seadex-scout/internal/store/storetest"
)

var backupT0 = time.Date(2026, 11, 6, 3, 0, 0, 0, time.UTC)

const (
	sealedKey = "sealed-sonarr-key"
	plainURL  = "http://sonarr:8989"
)

// fill gives st one row of each kind a restore treats in its own way.
func fill(t *testing.T, st *store.Store) {
	t.Helper()
	storetest.Write(t, st, func(tx *store.Tx) error {
		for _, q := range []string{
			`insert into settings (part, version, saved_at, body) values ('connections', 1, 1, '{"sonarr":{"url":"` + plainURL + `"}}')`,
			`insert into settings_secrets (part, field, sealed) values ('connections', 'sonarr.api_key', '` + sealedKey + `')`,
			`insert into catalogue (al_id, body) values (1, '{}')`,
			`update catalogue_fetch set fetched_at = 5`,
			`update map_release set tag = 'v1'`,
			`insert into map_entries (al_id, record) values (1, '{}')`,
			`insert into health (component, facts, since_at) values ('seadex', '{}', 1)`,
			`insert into overrides (al_id, record, version, saved_at) values (1, '{}', 1, 1)`,
		} {
			if _, err := tx.Exec(q); err != nil {
				return err
			}
		}
		return saveKey("before")(tx)
	})
}

// TestBackupHoldsNoSecret: neither a backup nor a download carries a sealed
// key or what a check finds again.
func TestBackupHoldsNoSecret(t *testing.T) {
	st := storetest.Open(t)
	fill(t, st)
	name := storetest.Backup(t, st)
	folder, err := st.Backups().List(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	kept, err := os.Open(filepath.Join(folder.Dir, name))
	if err != nil {
		t.Fatal(err)
	}
	download, err := st.Snapshot(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	for what, f := range map[string]*os.File{"the backup": kept, "the download": download} {
		data, err := io.ReadAll(f)
		if err := errors.Join(err, f.Close()); err != nil {
			t.Fatal(err)
		}
		if bytes.Contains(data, []byte(sealedKey)) || !bytes.Contains(data, []byte(plainURL)) {
			t.Errorf("%s: a secret %t, the settings %t", what, bytes.Contains(data, []byte(sealedKey)), bytes.Contains(data, []byte(plainURL)))
		}
	}
	if left, err := os.ReadDir(folder.Dir); err != nil || len(left) != 1 {
		t.Errorf("the folder holds %v after a backup and a download, %v; want the backup alone", left, err)
	}
}

func TestRestore(t *testing.T) {
	// prepare makes a store with fill's rows, a backup of it, and a change
	// after the backup.
	prepare := func(t *testing.T) (dir, backup string, o store.Options) {
		t.Helper()
		dir, o = t.TempDir(), store.Options{Now: func() time.Time { return backupT0 }}
		st, err := store.Open(t.Context(), dir, o)
		if err != nil {
			t.Fatal(err)
		}
		fill(t, st)
		backup = filepath.Join(store.BackupsDir(dir), storetest.Backup(t, st))
		storetest.Write(t, st, func(tx *store.Tx) error {
			_, err := tx.Exec("delete from overrides")
			return errors.Join(err, saveKey("after")(tx))
		})
		if err := st.Close(); err != nil {
			t.Fatal(err)
		}
		return dir, backup, o
	}
	open := func(t *testing.T, dir string, o store.Options) *store.Store {
		t.Helper()
		st, err := store.Open(t.Context(), dir, o)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = st.Close() })
		return st
	}
	t.Run("data comes back, today's feed keys and secrets stay, and it is told once", func(t *testing.T) {
		rec := capture.Default(t)
		dir, backup, o := prepare(t)
		if err := store.Restore(t.Context(), dir, backup, false, o); err != nil {
			t.Fatal(err)
		}
		st := open(t, dir, o)
		for table, want := range map[string]int{
			"overrides": 1, "settings": 1, "settings_secrets": 1, "feed_keys": 2, "catalogue": 0, "map_entries": 0, "health": 0, "catalogue_fetch": 1, "map_release": 1,
		} {
			if n := storetest.Count(t, st, table, ""); n != want {
				t.Errorf("%d rows of %s, want %d", n, table, want)
			}
		}
		if storetest.Count(t, st, "settings_secrets", "sealed = ?", sealedKey) != 1 || storetest.Count(t, st, "map_release", "tag = ''") != 1 {
			t.Error("the secret is not today's, or the map is still called loaded")
		}
		var got store.RestoreRecord
		storetest.Read(t, st, func(r *store.ReadTx) (err error) { got, _, err = r.LastRestore(); return err })
		if got.At != backupT0 || got.Backup != filepath.Base(backup) || time.Since(got.BackupAt) > time.Hour {
			t.Errorf("the record %+v, want a restore at %v of %s", got, backupT0, backup)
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
	t.Run("a file that is no backup is refused and nothing changes", func(t *testing.T) {
		dir, _, o := prepare(t)
		bad := filepath.Join(t.TempDir(), "bad.db")
		if err := os.WriteFile(bad, []byte("no backup"), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := store.Restore(t.Context(), dir, bad, false, o); !errors.Is(err, store.ErrBackupRefused) {
			t.Errorf("Restore = %v, want ErrBackupRefused", err)
		}
		if n := storetest.Count(t, open(t, dir, o), "feed_keys", ""); n != 2 {
			t.Errorf("%d keys, want 2", n)
		}
	})
	t.Run("a running app is left alone", func(t *testing.T) {
		dir, backup, o := prepare(t)
		open(t, dir, o)
		if err := store.Restore(t.Context(), dir, backup, false, o); !errors.Is(err, store.ErrLocked) {
			t.Errorf("Restore = %v, want ErrLocked", err)
		}
		if _, err := store.Reset(t.Context(), dir, o); !errors.Is(err, store.ErrLocked) {
			t.Errorf("Reset = %v, want ErrLocked", err)
		}
	})
	t.Run("a damaged store of today asks first", func(t *testing.T) {
		dir, backup, o := prepare(t)
		if err := os.WriteFile(live(dir), []byte("damaged"), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := store.Restore(t.Context(), dir, backup, false, o); !errors.Is(err, store.ErrToday) {
			t.Fatalf("Restore = %v, want ErrToday", err)
		}
		if err := store.Restore(t.Context(), dir, backup, true, o); err != nil {
			t.Fatal(err)
		}
		st := open(t, dir, o)
		if keys, secrets := storetest.Count(t, st, "feed_keys", ""), storetest.Count(t, st, "settings_secrets", "sealed is not null"); keys != 1 || secrets != 0 {
			t.Errorf("%d keys and %d secrets, want the backup's one key and none", keys, secrets)
		}
	})
	t.Run("a start that fails tells the restore again", func(t *testing.T) {
		rec := capture.Default(t)
		dir, backup, o := prepare(t)
		if err := store.Restore(t.Context(), dir, backup, false, o); err != nil {
			t.Fatal(err)
		}
		st, mine := open(t, dir, o), errors.New("mine")
		if err := st.Start(t.Context(), func(*store.Tx) error { return mine }); !errors.Is(err, mine) {
			t.Fatalf("Start = %v", err)
		}
		if err := st.Start(t.Context()); err != nil || rec.Count("store restored") != 1 {
			t.Errorf("Start = %v, lines %v", err, rec.Messages())
		}
	})
}

func TestReset(t *testing.T) {
	for name, damage := range map[string]bool{"a store": false, "a damaged store": true} {
		t.Run(name+" is moved aside and a new one stands there", func(t *testing.T) {
			dir, o := t.TempDir(), store.Options{Now: func() time.Time { return backupT0 }}
			st, err := store.Open(t.Context(), dir, o)
			if err != nil {
				t.Fatal(err)
			}
			fill(t, st)
			if err := st.Close(); err != nil {
				t.Fatal(err)
			}
			if damage {
				if err := os.WriteFile(live(dir), []byte("damaged"), 0o600); err != nil {
					t.Fatal(err)
				}
			}
			before, err := os.ReadFile(live(dir))
			if err != nil {
				t.Fatal(err)
			}
			aside, err := store.Reset(t.Context(), dir, o)
			if err != nil {
				t.Fatal(err)
			}
			if after, err := os.ReadFile(filepath.Join(aside, "seadex-scout.db")); err != nil || damage && !bytes.Equal(before, after) {
				t.Errorf("the old store at %s: %v", aside, err)
			}
			if st, err = store.Open(t.Context(), dir, o); err != nil {
				t.Fatal(err)
			}
			defer func() { _ = st.Close() }()
			if n := storetest.Count(t, st, "feed_keys", ""); n != 0 {
				t.Errorf("%d keys in the new store", n)
			}
		})
	}
}

func TestCare(t *testing.T) {
	rec := capture.Default(t)
	st := storetest.Open(t)
	storetest.Write(t, st, func(tx *store.Tx) error {
		_, err := tx.Exec(`with recursive n(i) as (select 1 union all select i + 1 from n where i < 2500)
			insert into runs (id, kind, finished_at, body) select i, 'quick', i, '{}' from n`)
		return err
	})
	beats := 0
	st.Retain("broken", func(*store.Tx, time.Time) (bool, error) { return true, errors.New("mine") })
	st.Retain("runs", store.Prune("delete from runs where id in (select id from runs where finished_at < ? limit ?)", 0))
	st.RunCare(t.Context(), time.UnixMilli(2401), func() { beats++ })
	if n := storetest.Count(t, st, "runs", ""); n != 100 || beats != 1+3 {
		t.Errorf("%d runs left after %d writes, want 100 after 4", n, beats)
	}
	if rec.CountLevel(slog.LevelError, "store retention failed") != 1 {
		t.Errorf("lines %v", rec.Messages())
	}
	ended, cancel := context.WithCancel(t.Context())
	cancel()
	st.RunCare(ended, time.UnixMilli(5000), func() { t.Error("a write after the end") })
}

func TestCheck(t *testing.T) {
	st := storetest.Open(t)
	if faults, err := st.Check(t.Context()); err != nil || len(faults) != 0 || st.Damaged() {
		t.Errorf("Check of a sound store = %v, %v", faults, err)
	}
}
