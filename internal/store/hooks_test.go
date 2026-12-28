package store_test

import (
	"context"
	"errors"
	"slices"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/cplieger/bolttable"
	"github.com/cplieger/seadex-scout/internal/store"
)

// factsStore is a store counting OnFactsChanged calls and recording the
// corrupt set and backup error each call read.
type factsStore struct {
	st      *store.Store
	armed   atomic.Bool
	calls   atomic.Int64
	corrupt [][]string
	backup  []error
}

func openFactsStore(t *testing.T, b brittleStore, backupDir string) *factsStore {
	t.Helper()
	f := &factsStore{}
	var ready atomic.Bool
	f.st = b.open(t, store.Options{
		Build:     "test",
		BackupDir: backupDir,
		CommitFault: func(context.Context) error {
			if f.armed.Load() {
				return syscall.ENOSPC
			}
			return nil
		},
		OnCommitUnknown: func() {},
		OnFactsChanged: func() {
			if !ready.Load() {
				return
			}
			f.calls.Add(1)
			f.corrupt = append(f.corrupt, f.st.Corrupt())
			f.backup = append(f.backup, f.st.BackupHealth().Err)
		},
	})
	t.Cleanup(func() { _ = f.st.Close() })
	ready.Store(true)
	return f
}

func TestOnFactsChanged(t *testing.T) {
	t.Run("a commit and a write fault do not call it", func(t *testing.T) {
		f := openFactsStore(t, newBrittleStore(t), "")
		if err := f.st.Write(t.Context(), testOp, func(*store.Tx) error { return nil }); err != nil {
			t.Fatal(err)
		}
		f.armed.Store(true)
		_ = f.st.Write(t.Context(), testOp, func(*store.Tx) error { return nil })
		if n := f.calls.Load(); n != 0 {
			t.Errorf("OnFactsChanged called %d times, want 0", n)
		}
	})

	t.Run("a corrupt table's first meeting calls it once, after the set holds it", func(t *testing.T) {
		b := newBrittleStore(t)
		f := openFactsStore(t, b, "")
		if err := f.st.Write(t.Context(), testOp, func(tx *store.Tx) error {
			return b.brittle.Put(tx.Tx, 1, &brittleRow{N: brittleN})
		}); err != nil {
			t.Fatal(err)
		}
		brittleRefuses.Store(true)
		for range 2 {
			if err := f.st.View(t.Context(), b.get); !errors.Is(err, bolttable.ErrCorrupt) {
				t.Fatalf("read = %v, want ErrCorrupt", err)
			}
		}
		want := [][]string{{nsBrittle.Name + ".t"}}
		if !slices.EqualFunc(f.corrupt, want, slices.Equal) {
			t.Errorf("OnFactsChanged read the corrupt sets %v, want %v", f.corrupt, want)
		}
	})

	t.Run("a backup calls it once with its outcome recorded", func(t *testing.T) {
		f := openFactsStore(t, newBrittleStore(t), t.TempDir())
		if _, err := f.st.Backup(t.Context(), time.Now()); err != nil {
			t.Fatal(err)
		}
		if len(f.backup) != 1 || f.backup[0] != nil {
			t.Errorf("OnFactsChanged read the backup errors %v, want one call reading none", f.backup)
		}
	})

	t.Run("a backup with no directory calls it once with the failure recorded", func(t *testing.T) {
		f := openFactsStore(t, newBrittleStore(t), "")
		if _, err := f.st.Backup(t.Context(), time.Now()); err == nil {
			t.Fatal("backup with no directory succeeded")
		}
		if len(f.backup) != 1 || f.backup[0] == nil {
			t.Errorf("OnFactsChanged read the backup errors %v, want one call reading the failure", f.backup)
		}
	})
}
