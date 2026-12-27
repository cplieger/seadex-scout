package store_test

import (
	"bytes"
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
	"go.etcd.io/bbolt"
)

// writeBackup writes a file under p holding derived and durable row n, as
// a backup that build would have taken.
func writeBackup(t *testing.T, p policySchema, n int) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "seadex-scout-20261101T030000.000Z.db")
	st := p.open(t, path)
	p.put(t, st, n)
	closeStore(t, st)
	return path
}

// liveFile writes the live file under p holding row n.
func liveFile(t *testing.T, p policySchema, n int) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "s.db")
	st := p.open(t, path)
	p.put(t, st, n)
	closeStore(t, st)
	return path
}

func preRestoreCopies(t *testing.T, path string) []string {
	t.Helper()
	m, err := filepath.Glob(path + ".*.pre-restore.old")
	if err != nil {
		t.Fatal(err)
	}
	return m
}

func dropLibraryBucket(t *testing.T, path string) {
	t.Helper()
	db, err := bbolt.Open(path, 0o600, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if err := db.Update(func(tx *bbolt.Tx) error { return tx.DeleteBucket([]byte("bolttable")) }); err != nil {
		t.Fatal(err)
	}
}

func TestRestoreCheck(t *testing.T) {
	t.Run("a backup whose formats match is accepted", func(t *testing.T) {
		p := newPolicySchema(t, 1, 1, false)
		live := liveFile(t, p, 1)
		backup := writeBackup(t, newPolicySchema(t, 1, 1, false), 2)
		if _, err := store.Restore(live, backup, newPolicySchema(t, 1, 1, false).s, store.Options{}); err != nil {
			t.Fatalf("Restore: %v", err)
		}
		st := p.open(t, live)
		defer closeStore(t, st)
		if d, u := p.rows(t, st); d != 2 || u != 2 {
			t.Errorf("rows after the restore = derived %d, durable %d; want the backup's 2 and 2", d, u)
		}
	})

	t.Run("a backup differing in derived names and missing a namespace this build added is accepted", func(t *testing.T) {
		live := liveFile(t, newPolicySchema(t, 1, 1, false), 1)
		backup := writeBackup(t, newPolicySchema(t, 1, 1, false), 2)
		build := newPolicySchema(t, 2, 1, false)
		defineOtherDerived(t, build.s)
		if _, err := store.Restore(live, backup, build.s, store.Options{}); err != nil {
			t.Fatalf("Restore: %v", err)
		}
		st := build.open(t, live)
		defer closeStore(t, st)
		if d, u := build.rows(t, st); d != -1 || u != 2 {
			t.Errorf("rows after the restore = derived %d, durable %d; want the derived reset and the backup's durable 2", d, u)
		}
	})

	refusals := map[string]struct {
		backup func(t *testing.T) string
		cause  error
	}{
		"a backup whose durable namespace differs": {
			backup: func(t *testing.T) string { return writeBackup(t, newPolicySchema(t, 1, 2, false), 2) },
			cause:  bolttable.ErrFormat,
		},
		"a backup missing a namespace this build does not declare": {
			backup: func(t *testing.T) string {
				path := writeBackup(t, newPolicySchema(t, 1, 1, false), 2)
				dropLibraryBucket(t, path)
				return path
			},
			cause: bolttable.ErrFormat,
		},
		"a truncated backup": {
			backup: func(t *testing.T) string {
				path := writeBackup(t, newPolicySchema(t, 1, 1, false), 2)
				if err := os.Truncate(path, 3*int64(os.Getpagesize())); err != nil {
					t.Fatal(err)
				}
				return path
			},
			cause: bolttable.ErrInvalidFile,
		},
	}
	for name, tc := range refusals {
		t.Run(name+" is refused and the live file is untouched", func(t *testing.T) {
			live := liveFile(t, newPolicySchema(t, 1, 1, false), 1)
			before := readFile(t, live)
			_, err := store.Restore(live, tc.backup(t), newPolicySchema(t, 1, 1, false).s, store.Options{})
			if !errors.Is(err, store.ErrBackupRefused) || !errors.Is(err, tc.cause) {
				t.Errorf("Restore = %v, want ErrBackupRefused wrapping %v", err, tc.cause)
			}
			if !bytes.Equal(before, readFile(t, live)) {
				t.Error("the live file changed")
			}
			if got := preRestoreCopies(t, live); len(got) != 0 {
				t.Errorf("pre-restore copies = %v, want none", got)
			}
		})
	}

	t.Run("a held lock gives ErrLocked before the backup is read", func(t *testing.T) {
		store.SetLockWait(t, 10*time.Millisecond)
		p := newPolicySchema(t, 1, 1, false)
		live := liveFile(t, p, 1)
		st := p.open(t, live)
		defer closeStore(t, st)
		missing := filepath.Join(t.TempDir(), "absent.db")
		_, err := store.Restore(live, missing, newPolicySchema(t, 1, 1, false).s, store.Options{})
		if !errors.Is(err, store.ErrLocked) || errors.Is(err, store.ErrBackupRefused) {
			t.Errorf("Restore = %v, want ErrLocked and no word on the backup", err)
		}
	})
}

// restoreCalls counts the restore steps a start ran; each deletes the
// durable test row, which stands for the session records.
type restoreCalls struct {
	p        policySchema
	sessions int
	keys     int
}

func (c *restoreCalls) steps() store.RestoreSteps {
	return store.RestoreSteps{
		DeleteSessions: func(tx *store.Tx) error {
			c.sessions++
			_, err := c.p.durable.Delete(tx.Tx, 1)
			return err
		},
		Keys: []func(tx *store.Tx) ([]store.RestoredKey, error){
			func(*store.Tx) ([]store.RestoredKey, error) {
				c.keys++
				return []store.RestoredKey{{Kind: "api", Name: "script", CreatedAt: time.UnixMilli(1000).UTC()}}, nil
			},
			func(*store.Tx) ([]store.RestoredKey, error) {
				return []store.RestoredKey{{Kind: "feed", Name: "sonarr", CreatedAt: time.UnixMilli(2000).UTC()}}, nil
			},
		},
	}
}

func readLastRestore(t *testing.T, st *store.Store) (store.RestoreRecord, bool) {
	t.Helper()
	var rec store.RestoreRecord
	var found bool
	err := st.View(t.Context(), func(r *bolttable.ReadTx) error {
		var err error
		rec, found, err = st.LastRestore(r)
		return err
	})
	if err != nil {
		t.Fatalf("LastRestore: %v", err)
	}
	return rec, found
}

func TestRestoreMarker(t *testing.T) {
	t.Run("restore writes only the restored marker", func(t *testing.T) {
		p := newPolicySchema(t, 1, 1, false)
		live := liveFile(t, p, 1)
		backup := writeBackup(t, newPolicySchema(t, 1, 1, false), 2)
		bst := p.open(t, backup)
		want, err := bst.MetaStore(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		closeStore(t, bst)

		before := time.Now().Add(-time.Second)
		if _, err := store.Restore(live, backup, newPolicySchema(t, 1, 1, false).s, store.Options{}); err != nil {
			t.Fatalf("Restore: %v", err)
		}
		st := p.open(t, live)
		defer closeStore(t, st)
		got, err := st.MetaStore(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		m := got.Restored
		if m.Backup != backup || m.RestoredAt.Time().Before(before) || m.BackupAt == 0 {
			t.Errorf("restored marker = %+v, want backup %s with its time and the restore time", m, backup)
		}
		got.Restored = want.Restored
		if !equalMeta(got, want) {
			t.Errorf("meta.store after the restore = %+v, want the backup's %+v plus the marker", got, want)
		}
		if _, found := readLastRestore(t, st); found {
			t.Error("Restore wrote a restore record; only the next start writes it")
		}
		if !st.ResetAtOpen() {
			t.Error("ResetAtOpen after a restore that reset nothing = false, want true: the first pass after a restore is a full check")
		}
		if got := preRestoreCopies(t, live); len(got) != 1 {
			t.Errorf("pre-restore copies = %v, want the live file's one", got)
		}
	})

	t.Run("the next start deletes the sessions, writes the record and clears the marker", func(t *testing.T) {
		rec := capture.Default(t)
		p := newPolicySchema(t, 1, 1, false)
		live := liveFile(t, p, 1)
		backup := writeBackup(t, newPolicySchema(t, 1, 1, false), 2)
		if _, err := store.Restore(live, backup, newPolicySchema(t, 1, 1, false).s, store.Options{}); err != nil {
			t.Fatalf("Restore: %v", err)
		}
		st := p.open(t, live)
		defer closeStore(t, st)
		calls := &restoreCalls{p: p}
		if err := st.Start(t.Context(), calls.steps()); err != nil {
			t.Fatalf("Start: %v", err)
		}
		if calls.sessions != 1 || calls.keys != 1 {
			t.Errorf("restore steps run = sessions %d, keys %d; want 1 and 1", calls.sessions, calls.keys)
		}
		if _, u := p.rows(t, st); u != -1 {
			t.Errorf("durable row standing for the sessions = %d, want it deleted", u)
		}
		got, found := readLastRestore(t, st)
		wantKeys := []store.RestoredKey{
			{Kind: "api", Name: "script", CreatedAt: time.UnixMilli(1000).UTC()},
			{Kind: "feed", Name: "sonarr", CreatedAt: time.UnixMilli(2000).UTC()},
		}
		if !found || got.Backup != backup || got.At.IsZero() || got.RestoredAt.IsZero() || !slices.Equal(got.Keys, wantKeys) {
			t.Errorf("restore record = %+v (found %v), want backup %s with keys %v", got, found, backup, wantKeys)
		}
		row, err := st.MetaStore(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		if row.Restored.Backup != "" {
			t.Errorf("restored marker after the start = %+v, want cleared", row.Restored)
		}
		if n := rec.CountLevel(slog.LevelWarn, "store restored"); n != 1 {
			t.Errorf("store restored WARN lines = %d, want 1: %v", n, rec.Messages())
		}
	})

	t.Run("a restore whose open resets a namespace logs its WARN", func(t *testing.T) {
		live := liveFile(t, newPolicySchema(t, 1, 1, false), 1)
		backup := writeBackup(t, newPolicySchema(t, 1, 1, false), 2)
		build := newPolicySchema(t, 2, 1, false)
		rec := capture.Default(t)
		if _, err := store.Restore(live, backup, build.s, store.Options{}); err != nil {
			t.Fatalf("Restore: %v", err)
		}
		wantResetWarn(t, rec, "store namespace reset on a restore", "format", nsDerived.Name, live)
		st := build.open(t, live)
		defer closeStore(t, st)
		if !st.ResetAtOpen() {
			t.Error("ResetAtOpen after a restore whose open reset a namespace = false, want true")
		}
		if err := st.Start(t.Context(), store.RestoreSteps{}); err != nil {
			t.Fatalf("Start: %v", err)
		}
		if n := rec.CountExact(formatResetMsg); n != 0 {
			t.Errorf("%s lines after the restore = %d, want none: the restore's open made the reset", formatResetMsg, n)
		}
	})

	t.Run("a restore removes the copy temporaries a killed restore stranded", func(t *testing.T) {
		p := newPolicySchema(t, 1, 1, false)
		live := liveFile(t, p, 1)
		dir := filepath.Dir(live)
		stranded := []string{
			filepath.Join(dir, ".s.db.123.tmp"),
			filepath.Join(dir, ".s.db.20261101T030000.000Z.pre-restore.old.456.tmp"),
		}
		other := filepath.Join(dir, ".t.db.789.tmp")
		for _, f := range append(slices.Clone(stranded), other) {
			if err := os.WriteFile(f, []byte("partial"), 0o600); err != nil {
				t.Fatal(err)
			}
		}
		if _, err := store.Restore(live, writeBackup(t, newPolicySchema(t, 1, 1, false), 2), p.s, store.Options{}); err != nil {
			t.Fatalf("Restore: %v", err)
		}
		for _, f := range stranded {
			if _, err := os.Stat(f); !errors.Is(err, fs.ErrNotExist) {
				t.Errorf("stranded temporary %s: %v, want removed", f, err)
			}
		}
		if _, err := os.Stat(other); err != nil {
			t.Errorf("another file's temporary: %v, want kept", err)
		}
	})

	t.Run("a start whose restore step fails keeps the marker", func(t *testing.T) {
		p := newPolicySchema(t, 1, 1, false)
		live := liveFile(t, p, 1)
		backup := writeBackup(t, newPolicySchema(t, 1, 1, false), 2)
		if _, err := store.Restore(live, backup, newPolicySchema(t, 1, 1, false).s, store.Options{}); err != nil {
			t.Fatalf("Restore: %v", err)
		}
		st := p.open(t, live)
		defer closeStore(t, st)
		boom := errors.New("boom")
		err := st.Start(t.Context(), store.RestoreSteps{DeleteSessions: func(*store.Tx) error { return boom }})
		if !errors.Is(err, boom) {
			t.Fatalf("Start = %v, want the step's error", err)
		}
		row, err := st.MetaStore(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		if row.Restored.Backup != backup {
			t.Errorf("restored marker = %+v, want it kept for the next start", row.Restored)
		}
		if _, found := readLastRestore(t, st); found {
			t.Error("a failed start left a restore record")
		}
	})

	t.Run("a start with no marker writes no record and runs no restore step", func(t *testing.T) {
		p := newPolicySchema(t, 1, 1, false)
		st := p.open(t, liveFile(t, p, 1))
		defer closeStore(t, st)
		calls := &restoreCalls{p: p}
		if err := st.Start(t.Context(), calls.steps()); err != nil {
			t.Fatalf("Start: %v", err)
		}
		if calls.sessions != 0 || calls.keys != 0 {
			t.Errorf("restore steps run = sessions %d, keys %d; want none", calls.sessions, calls.keys)
		}
		if _, found := readLastRestore(t, st); found {
			t.Error("a start with no marker wrote a restore record")
		}
		if _, u := p.rows(t, st); u != 1 {
			t.Errorf("durable row = %d, want 1 untouched", u)
		}
	})
}

// equalMeta compares two meta.store rows field by field.
func equalMeta(a, b store.MetaStoreRow) bool {
	return a.CreatedAt == b.CreatedAt && a.CreatedBy == b.CreatedBy && a.Origin == b.Origin &&
		a.Restored == b.Restored &&
		a.LastRestore.Backup == b.LastRestore.Backup && a.LastRestore.At == b.LastRestore.At
}
