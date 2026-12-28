package store_test

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/cplieger/go/slogx/capture"
	"github.com/cplieger/seadex-scout/internal/store"
	"github.com/cplieger/seadex-scout/internal/store/storetest"
)

var backupT0 = time.Date(2026, 11, 6, 3, 0, 0, 0, time.UTC)

func backupPaths(t *testing.T, dir string) []string {
	t.Helper()
	files, err := store.Backups(dir)
	if err != nil {
		t.Fatalf("Backups: %v", err)
	}
	out := make([]string, 0, len(files))
	for _, f := range files {
		out = append(out, f.Path)
	}
	return out
}

func into(dir string) func(*store.Options) { return func(o *store.Options) { o.BackupDir = dir } }

func TestBackup(t *testing.T) {
	path := func(dir string, at time.Time) string { return filepath.Join(dir, store.BackupName(at)) }
	t.Run("one a day, the newest seven stay", func(t *testing.T) {
		rec, dir := capture.Default(t), t.TempDir()
		other := filepath.Join(dir, "notes.txt")
		if err := os.WriteFile(other, nil, 0o600); err != nil {
			t.Fatal(err)
		}
		st := storetest.Open(t, into(dir))
		var want []string
		for i := range 9 {
			at := backupT0.Add(time.Duration(i) * 24 * time.Hour)
			got, err := st.Backup(t.Context(), at)
			if err != nil || got != path(dir, at) {
				t.Fatalf("Backup %d = %s, %v", i, got, err)
			}
			want = append([]string{got}, want...)
		}
		if got := backupPaths(t, dir); !slices.Equal(got, want[:7]) {
			t.Errorf("Backups = %v, want %v", got, want[:7])
		}
		if _, err := os.Stat(other); err != nil {
			t.Errorf("a file of somebody else: %v", err)
		}
		if n := rec.CountLevel(slog.LevelInfo, "store backup written"); n != 9 {
			t.Errorf("%d lines, want 9", n)
		}
	})
	t.Run("one stamped by a clock that went back stays too", func(t *testing.T) {
		dir := t.TempDir()
		st := storetest.Open(t, into(dir))
		for i := range 8 {
			if _, err := st.Backup(t.Context(), backupT0.Add(-time.Duration(i)*time.Hour)); err != nil {
				t.Fatal(err)
			}
		}
		if last := path(dir, backupT0.Add(-7*time.Hour)); !slices.Contains(backupPaths(t, dir), last) {
			t.Errorf("the backup just written is gone: %v", backupPaths(t, dir))
		}
	})
	t.Run("one that fails removes nothing and is known until the next succeeds", func(t *testing.T) {
		dir, told := t.TempDir(), 0
		st := storetest.Open(t, into(dir), func(o *store.Options) { o.OnFactsChanged = func() { told++ } })
		if h := st.BackupHealth(); h != (store.BackupHealth{}) {
			t.Errorf("before any backup %+v", h)
		}
		for i := range 7 {
			if _, err := st.Backup(t.Context(), backupT0.Add(time.Duration(i)*time.Hour)); err != nil {
				t.Fatal(err)
			}
		}
		before, taken := backupPaths(t, dir), backupT0.Add(24*time.Hour)
		if err := os.Mkdir(path(dir, taken), 0o700); err != nil {
			t.Fatal(err)
		}
		_, failed := st.Backup(t.Context(), taken)
		if failed == nil || !slices.Equal(backupPaths(t, dir), before) {
			t.Errorf("Backup over a folder = %v, left %v", failed, backupPaths(t, dir))
		}
		if h := st.BackupHealth(); !errors.Is(h.Err, failed) || !h.LastFailedAt.Equal(taken) {
			t.Errorf("after the failure %+v", h)
		}
		good := taken.Add(time.Hour)
		if _, err := st.Backup(t.Context(), good); err != nil {
			t.Fatal(err)
		}
		if h := st.BackupHealth(); h.Err != nil || !h.LastOKAt.Equal(good) || !h.LastFailedAt.Equal(taken) || told != 9 {
			t.Errorf("after a success %+v, told %d times", h, told)
		}
	})
	t.Run("only files of our names are backups", func(t *testing.T) {
		dir := t.TempDir()
		for _, name := range []string{"seadex-scout-20261106T030000.000Z.db", ".seadex-scout-20261107T030000.000Z.db", "seadex-scout-latest.db", "other-20261106T030000.000Z.db"} {
			if err := os.WriteFile(filepath.Join(dir, name), nil, 0o600); err != nil {
				t.Fatal(err)
			}
		}
		if got := backupPaths(t, dir); !slices.Equal(got, []string{path(dir, backupT0)}) {
			t.Errorf("Backups = %v", got)
		}
	})
}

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
	st := storetest.Open(t, into(t.TempDir()))
	fill(t, st)
	kept, err := st.Backup(t.Context(), backupT0)
	if err != nil {
		t.Fatal(err)
	}
	download, remove, err := st.Snapshot(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{kept, download} {
		data, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		if bytes.Contains(data, []byte(sealedKey)) || !bytes.Contains(data, []byte(plainURL)) {
			t.Errorf("%s: a secret %t, the settings %t", filepath.Base(path), bytes.Contains(data, []byte(sealedKey)), bytes.Contains(data, []byte(plainURL)))
		}
	}
	if len(backupPaths(t, filepath.Dir(kept))) != 1 {
		t.Error("the download is listed as a backup")
	}
	remove()
	if _, err := os.Stat(filepath.Dir(download)); !os.IsNotExist(err) {
		t.Errorf("the download's copy after it: %v", err)
	}
}

func TestRestore(t *testing.T) {
	// prepare makes a store with fill's rows, a backup of it, and a change
	// after the backup.
	prepare := func(t *testing.T) (dir, backup string, o store.Options) {
		t.Helper()
		dir, o = t.TempDir(), store.Options{BackupDir: t.TempDir(), Now: func() time.Time { return backupT0.Add(48 * time.Hour) }}
		st, err := store.Open(t.Context(), dir, o)
		if err != nil {
			t.Fatal(err)
		}
		fill(t, st)
		if backup, err = st.Backup(t.Context(), backupT0); err != nil {
			t.Fatal(err)
		}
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
		if want := (store.RestoreRecord{At: o.Now(), BackupAt: backupT0, Backup: filepath.Base(backup)}); got != want {
			t.Errorf("the record %+v, want %+v", got, want)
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
			dir, o := t.TempDir(), store.Options{BackupDir: t.TempDir(), Now: func() time.Time { return backupT0 }}
			st, err := store.Open(t.Context(), dir, o)
			if err != nil {
				t.Fatal(err)
			}
			fill(t, st)
			_, berr := st.Backup(t.Context(), backupT0)
			if err := errors.Join(berr, st.Close()); err != nil {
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
