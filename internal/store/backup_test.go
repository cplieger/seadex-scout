package store_test

import (
	"errors"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/cplieger/bolttable"
	"github.com/cplieger/go/slogx/capture"
	"github.com/cplieger/seadex-scout/internal/store"
)

func openWith(t *testing.T, p policySchema, path string, o store.Options) *store.Store {
	t.Helper()
	st, err := store.Open(path, p.s, o)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	return st
}

// backupAt is the backup name a backup taken at the given time gets.
func backupAt(dir string, at time.Time) string {
	return filepath.Join(dir, "seadex-scout-"+at.UTC().Format("20060102T150405.000Z")+".db")
}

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

var backupT0 = time.Date(2026, 11, 6, 3, 0, 0, 0, time.UTC)

func TestBackup(t *testing.T) {
	t.Run("a backup is written under the backup directory with one line", func(t *testing.T) {
		rec := capture.Default(t)
		dir := t.TempDir()
		p := newPolicySchema(t, 1, 1, false)
		st := openWith(t, p, filepath.Join(t.TempDir(), "s.db"), store.Options{BackupDir: dir})
		defer closeStore(t, st)
		p.put(t, st, 5)
		got, err := st.Backup(t.Context(), backupT0)
		if err != nil {
			t.Fatalf("Backup: %v", err)
		}
		if want := backupAt(dir, backupT0); got != want {
			t.Errorf("Backup path = %s, want %s", got, want)
		}
		rdb, err := bolttable.OpenReadOnly(got, newPolicySchema(t, 1, 1, false).s.Bolttable(), bolttable.ReadOptions{})
		if err != nil {
			t.Fatalf("the backup does not open: %v", err)
		}
		_ = rdb.Close()
		if n := rec.CountLevel(slog.LevelInfo, "store backup written"); n != 1 {
			t.Errorf("store backup written lines = %d, want 1: %v", n, rec.Messages())
		}
		files, err := store.Backups(dir)
		if err != nil || len(files) != 1 || !files[0].At.Equal(backupT0) {
			t.Errorf("Backups = %+v, %v; want the one backup at %v", files, err, backupT0)
		}
	})

	t.Run("the newest 7 backups are kept and listed newest first", func(t *testing.T) {
		dir := t.TempDir()
		other := filepath.Join(dir, "notes.txt")
		if err := os.WriteFile(other, nil, 0o600); err != nil {
			t.Fatal(err)
		}
		p := newPolicySchema(t, 1, 1, false)
		st := openWith(t, p, filepath.Join(t.TempDir(), "s.db"), store.Options{BackupDir: dir})
		defer closeStore(t, st)
		p.put(t, st, 5)
		var want []string
		for i := range 9 {
			at := backupT0.Add(time.Duration(i) * 24 * time.Hour)
			if _, err := st.Backup(t.Context(), at); err != nil {
				t.Fatalf("Backup %d: %v", i, err)
			}
			want = append([]string{backupAt(dir, at)}, want...)
		}
		if got := backupPaths(t, dir); !slices.Equal(got, want[:7]) {
			t.Errorf("Backups = %v, want the newest 7 %v", got, want[:7])
		}
		for _, old := range want[7:] {
			if _, err := os.Stat(old); !errors.Is(err, fs.ErrNotExist) {
				t.Errorf("old backup %s: %v, want removed", old, err)
			}
		}
		if _, err := os.Stat(other); err != nil {
			t.Errorf("another file in the directory: %v, want kept", err)
		}
	})

	t.Run("a failed backup is an error and removes nothing", func(t *testing.T) {
		dir := t.TempDir()
		p := newPolicySchema(t, 1, 1, false)
		st := openWith(t, p, filepath.Join(t.TempDir(), "s.db"), store.Options{BackupDir: dir})
		defer closeStore(t, st)
		p.put(t, st, 5)
		for i := range 7 {
			if _, err := st.Backup(t.Context(), backupT0.Add(time.Duration(i)*time.Hour)); err != nil {
				t.Fatalf("Backup %d: %v", i, err)
			}
		}
		before := backupPaths(t, dir)
		taken := backupAt(dir, backupT0.Add(24*time.Hour))
		if err := os.Mkdir(taken, 0o700); err != nil {
			t.Fatal(err)
		}
		if _, err := st.Backup(t.Context(), backupT0.Add(24*time.Hour)); err == nil {
			t.Fatal("Backup over an existing name succeeded")
		}
		for _, b := range before {
			if _, err := os.Stat(b); err != nil {
				t.Errorf("backup %s after the failure: %v, want kept", b, err)
			}
		}
	})

	t.Run("a backup stamped older than seven others is kept", func(t *testing.T) {
		dir := t.TempDir()
		p := newPolicySchema(t, 1, 1, false)
		st := openWith(t, p, filepath.Join(t.TempDir(), "s.db"), store.Options{BackupDir: dir})
		defer closeStore(t, st)
		p.put(t, st, 5)
		var newer []string
		for i := range 7 {
			at := backupT0.Add(time.Duration(i+1) * 24 * time.Hour)
			if _, err := st.Backup(t.Context(), at); err != nil {
				t.Fatalf("Backup %d: %v", i, err)
			}
			newer = append([]string{backupAt(dir, at)}, newer...)
		}
		got, err := st.Backup(t.Context(), backupT0)
		if err != nil {
			t.Fatalf("Backup: %v", err)
		}
		if _, err := os.Stat(got); err != nil {
			t.Errorf("the backup just written: %v, want kept", err)
		}
		if want := append(slices.Clone(newer[:6]), got); !slices.Equal(backupPaths(t, dir), want) {
			t.Errorf("Backups = %v, want the newest 6 others and the new one %v", backupPaths(t, dir), want)
		}
	})

	t.Run("BackupHealth holds a failure until the next backup succeeds", func(t *testing.T) {
		dir := t.TempDir()
		p := newPolicySchema(t, 1, 1, false)
		st := openWith(t, p, filepath.Join(t.TempDir(), "s.db"), store.Options{BackupDir: dir})
		defer closeStore(t, st)
		if h := st.BackupHealth(); h != (store.BackupHealth{}) {
			t.Errorf("BackupHealth before any backup = %+v, want zero", h)
		}
		failAt := backupT0
		if err := os.Mkdir(backupAt(dir, failAt), 0o700); err != nil {
			t.Fatal(err)
		}
		_, berr := st.Backup(t.Context(), failAt)
		if berr == nil {
			t.Fatal("Backup over an existing name succeeded")
		}
		if h := st.BackupHealth(); !errors.Is(h.Err, berr) || !h.LastFailedAt.Equal(failAt) || !h.LastOKAt.IsZero() {
			t.Errorf("BackupHealth after a failure = %+v, want the error at %v and no success", h, failAt)
		}
		okAt := backupT0.Add(time.Hour)
		if _, err := st.Backup(t.Context(), okAt); err != nil {
			t.Fatalf("Backup: %v", err)
		}
		if h := st.BackupHealth(); h.Err != nil || !h.LastOKAt.Equal(okAt) || !h.LastFailedAt.Equal(failAt) {
			t.Errorf("BackupHealth after a success = %+v, want no error, success at %v, failure kept at %v", h, okAt, failAt)
		}
	})

	t.Run("Backups skips temporaries and other names", func(t *testing.T) {
		dir := t.TempDir()
		for _, name := range []string{
			"seadex-scout-20261106T030000.000Z.db",
			".seadex-scout-20261107T030000.000Z.db.bolttable-tmp",
			"seadex-scout-latest.db",
			"other-20261106T030000.000Z.db",
		} {
			if err := os.WriteFile(filepath.Join(dir, name), nil, 0o600); err != nil {
				t.Fatal(err)
			}
		}
		if got, want := backupPaths(t, dir), []string{backupAt(dir, backupT0)}; !slices.Equal(got, want) {
			t.Errorf("Backups = %v, want %v", got, want)
		}
	})

	t.Run("Open removes the backup temporaries a crash stranded", func(t *testing.T) {
		dir := t.TempDir()
		tmp := filepath.Join(dir, ".seadex-scout-20261106T030000.000Z.db.bolttable-tmp")
		keep := backupAt(dir, backupT0)
		for _, f := range []string{tmp, keep} {
			if err := os.WriteFile(f, nil, 0o600); err != nil {
				t.Fatal(err)
			}
		}
		st := openWith(t, newPolicySchema(t, 1, 1, false), filepath.Join(t.TempDir(), "s.db"), store.Options{BackupDir: dir})
		defer closeStore(t, st)
		if _, err := os.Stat(tmp); !errors.Is(err, fs.ErrNotExist) {
			t.Errorf("stranded temporary: %v, want removed", err)
		}
		if _, err := os.Stat(keep); err != nil {
			t.Errorf("backup beside it: %v, want kept", err)
		}
	})

	t.Run("Open removes the snapshot directory a crash mid-download stranded", func(t *testing.T) {
		dir := t.TempDir()
		snap := filepath.Join(dir, ".snapshot-123456")
		if err := os.MkdirAll(snap, 0o700); err != nil {
			t.Fatal(err)
		}
		keep := backupAt(dir, backupT0)
		for _, f := range []string{filepath.Join(snap, "seadex-scout-snapshot.db"), keep} {
			if err := os.WriteFile(f, []byte("copy"), 0o600); err != nil {
				t.Fatal(err)
			}
		}
		st := openWith(t, newPolicySchema(t, 1, 1, false), filepath.Join(t.TempDir(), "s.db"), store.Options{BackupDir: dir})
		defer closeStore(t, st)
		if _, err := os.Stat(snap); !errors.Is(err, fs.ErrNotExist) {
			t.Errorf("stranded snapshot directory: %v, want removed", err)
		}
		if _, err := os.Stat(keep); err != nil {
			t.Errorf("backup beside it: %v, want kept", err)
		}
	})
}
