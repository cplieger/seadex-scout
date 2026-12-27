package store_test

import (
	"context"
	"errors"
	"path/filepath"
	"testing"

	"github.com/cplieger/seadex-scout/internal/store"
)

// code is the code the server's error mapping answers for err: the first
// entry of Codes that err matches.
func code(err error) string {
	for _, c := range store.Codes {
		if errors.Is(err, c.Err) {
			return c.Code
		}
	}
	return ""
}

func TestCodes(t *testing.T) {
	t.Run("a write fault is outcome_unknown", func(t *testing.T) {
		p := newPolicySchema(t, 1, 1, false)
		st, err := store.Open(filepath.Join(t.TempDir(), "s.db"), p.s, store.Options{
			CommitFault:     func(context.Context) error { return errors.New("injected") },
			OnCommitUnknown: func() {},
		})
		if err != nil {
			t.Fatal(err)
		}
		defer closeStore(t, st)
		err = st.Write(t.Context(), testOp, func(tx *store.Tx) error {
			return p.derived.Put(tx.Tx, 1, &anyRow{N: 1})
		})
		if got := code(err); got != "outcome_unknown" {
			t.Errorf("faulted write %v answers %q, want outcome_unknown", err, got)
		}
		err = st.Write(t.Context(), testOp, func(*store.Tx) error { return nil })
		if got := code(err); got != "store_unavailable" {
			t.Errorf("write after the fault %v answers %q, want store_unavailable", err, got)
		}
	})
	t.Run("a corrupt row is store_corrupt", func(t *testing.T) {
		b := newBrittleStore(t)
		st := b.openBroken(t, store.Options{})
		defer closeStore(t, st)
		err := st.View(t.Context(), b.get)
		if got := code(err); got != "store_corrupt" {
			t.Errorf("corrupt read %v answers %q, want store_corrupt", err, got)
		}
	})
}
