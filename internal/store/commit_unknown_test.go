package store_test

import (
	"context"
	"errors"
	"log/slog"
	"path/filepath"
	"sync/atomic"
	"syscall"
	"testing"

	"github.com/cplieger/bolttable"
	"github.com/cplieger/go/slogx/capture"
	"github.com/cplieger/seadex-scout/internal/store"
)

const writeFailed = "store write failed"

// unknownStore is a store whose armed commits fail with its fault, ENOSPC
// unless a test sets another, counting the commits bolttable began and the
// OnCommitUnknown calls.
type unknownStore struct {
	st      *store.Store
	put     func(*store.Tx) error
	fault   error
	armed   atomic.Bool
	commits atomic.Int64
	unknown atomic.Int64
}

func openUnknownStore(t *testing.T) *unknownStore {
	t.Helper()
	u := &unknownStore{fault: syscall.ENOSPC}
	p := newPolicySchema(t, 1, 1, false)
	st, err := store.Open(filepath.Join(t.TempDir(), "seadex-scout.db"), p.s, store.Options{
		Build: "test",
		CommitFault: func(context.Context) error {
			u.commits.Add(1)
			if u.armed.Load() {
				return u.fault
			}
			return nil
		},
		OnCommitUnknown: func() { u.unknown.Add(1) },
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	u.st = st
	u.put = func(tx *store.Tx) error { return p.derived.Put(tx.Tx, 1, &anyRow{N: 1}) }
	return u
}

func TestUnknownCommit(t *testing.T) {
	for _, op := range []store.Op{testOp, {Name: "test.batch", Kind: store.KindObserve, Batch: true}} {
		t.Run(op.Name, func(t *testing.T) {
			rec := capture.Default(t)
			u := openUnknownStore(t)
			u.armed.Store(true)
			if err := u.st.Write(t.Context(), op, u.put); !errors.Is(err, bolttable.ErrCommit) {
				t.Fatalf("faulted write = %v, want ErrCommit", err)
			}
			if n := u.unknown.Load(); n != 1 {
				t.Errorf("OnCommitUnknown called %d times, want 1", n)
			}
			if n := rec.CountLevel(slog.LevelError, writeFailed); n != 1 {
				t.Fatalf("%q logged %d times at ERROR, want 1", writeFailed, n)
			}
			for key, want := range map[capture.AttrName]string{"op": op.Name, "kind": string(op.Kind), "cause": "ENOSPC", "reason": "no space left on device"} {
				if got, _ := rec.AttrValueExact(writeFailed, key); got != want {
					t.Errorf("%s = %q, want %q", key, got, want)
				}
			}

			u.armed.Store(false)
			began := u.commits.Load()
			ran := false
			err := u.st.Write(t.Context(), op, func(tx *store.Tx) error { ran = true; return u.put(tx) })
			if !errors.Is(err, store.ErrStopping) {
				t.Errorf("write after the unknown commit = %v, want ErrStopping", err)
			}
			if ran || u.commits.Load() != began {
				t.Error("a write after the unknown commit ran its body or began a commit")
			}
			if n := u.unknown.Load(); n != 1 {
				t.Errorf("OnCommitUnknown called %d times after a refused write, want 1", n)
			}
			if n := rec.CountExact(writeFailed); n != 1 {
				t.Errorf("%q logged %d times, want 1", writeFailed, n)
			}
		})
	}

	// The cause is a label from a closed list; the reason is the system's
	// text, so a fault outside the list still says what it was. A fault with
	// no errno has no reason attribute. The texts are Linux's: the app and its
	// CI run on Linux only.
	for _, tc := range []struct {
		name          string
		fault         error
		cause, reason string
	}{
		{"an errno outside the list", syscall.EACCES, "other", "permission denied"},
		{"an errno Go has no name for", syscall.Errno(1000), "other", "errno 1000"},
		{"a fault with no errno", errors.New("grow the file"), "other", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rec := capture.Default(t)
			u := openUnknownStore(t)
			u.fault = tc.fault
			u.armed.Store(true)
			if err := u.st.Write(t.Context(), testOp, u.put); !errors.Is(err, bolttable.ErrCommit) {
				t.Fatalf("faulted write = %v, want ErrCommit", err)
			}
			if got, _ := rec.AttrValueExact(writeFailed, "cause"); got != tc.cause {
				t.Errorf("cause = %q, want %q", got, tc.cause)
			}
			got, found := rec.AttrValueExact(writeFailed, "reason")
			switch {
			case tc.reason == "" && found:
				t.Errorf("reason = %q, want no reason attribute", got)
			case tc.reason != "" && got != tc.reason:
				t.Errorf("reason = %q, want %q", got, tc.reason)
			}
		})
	}

	t.Run("a refusal does not stop the store", func(t *testing.T) {
		u := openUnknownStore(t)
		refused := errors.New("refused")
		if err := u.st.Write(t.Context(), testOp, func(*store.Tx) error { return refused }); !errors.Is(err, refused) {
			t.Fatalf("write = %v, want the body's error", err)
		}
		if err := u.st.Write(t.Context(), testOp, u.put); err != nil {
			t.Fatalf("write after a refusal = %v, want a commit", err)
		}
		if n := u.unknown.Load(); n != 0 {
			t.Errorf("OnCommitUnknown called %d times, want 0", n)
		}
	})
}
