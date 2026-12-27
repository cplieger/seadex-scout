package store_test

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/cplieger/bolttable"
	"github.com/cplieger/seadex-scout/internal/store"
	"go.etcd.io/bbolt"
)

// resetSchema is the policy schema plus the accounts secrets table, which a
// reset must leave empty.
func resetSchema(t *testing.T) policySchema {
	t.Helper()
	p := newPolicySchema(t, 1, 1, false)
	bolttable.Must(store.Define[uint64, anyRow](p.s, store.AccountSecrets, bolttable.Uint64Key{}, 1))
	return p
}

// storedRows counts the rows of every table bucket in the file, by
// "namespace.prefix".
func storedRows(t *testing.T, path string) map[string]int {
	t.Helper()
	db, err := bbolt.Open(path, 0o600, &bbolt.Options{ReadOnly: true})
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	out := map[string]int{}
	err = db.View(func(tx *bbolt.Tx) error {
		for _, spec := range append(store.Tables(), tDerived, tDurable) {
			ns := tx.Bucket([]byte(spec.Namespace.Name))
			if ns == nil {
				continue
			}
			if b := ns.Bucket([]byte{spec.Prefix}); b != nil {
				if n := b.Stats().KeyN; n > 0 {
					out[spec.Namespace.Name+"."+spec.Name] = n
				}
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return out
}

func TestReset(t *testing.T) {
	t.Run("a reset moves the file aside and commits only the creation row", func(t *testing.T) {
		path := filepath.Join(t.TempDir(), "s.db")
		garbage := bytes.Repeat([]byte("not a database "), 4096)
		if err := os.WriteFile(path, garbage, 0o600); err != nil {
			t.Fatal(err)
		}
		aside, err := store.Reset(path, resetSchema(t).s, store.Options{Build: "test"})
		if err != nil {
			t.Fatalf("Reset: %v", err)
		}
		if !strings.HasPrefix(aside, path+".corrupt-") {
			t.Errorf("aside = %q, want %s.corrupt-<UTC>", aside, path)
		}
		if !bytes.Equal(garbage, readFile(t, aside)) {
			t.Error("the moved file's bytes changed")
		}
		if got := storedRows(t, path); len(got) != 1 || got["meta.store"] != 1 {
			t.Errorf("rows in the new file = %v, want meta.store's one row alone", got)
		}

		p := resetSchema(t)
		st := p.open(t, path)
		defer closeStore(t, st)
		row, err := st.MetaStore(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		if row.Origin != store.OriginReset || row.CreatedBy != "test" || row.CreatedAt == 0 {
			t.Errorf("meta.store = %+v, want origin reset by build test", row)
		}
		if err := st.Start(t.Context(), store.RestoreSteps{}); err != nil {
			t.Fatalf("Start: %v", err)
		}
		p.put(t, st, 1)
		if got := readOrigin(t, st); got != store.OriginReset {
			t.Errorf("origin after a daemon start and write = %q, want reset", got)
		}
	})

	t.Run("a reset whose new file fails to commit puts the old file back", func(t *testing.T) {
		path := filepath.Join(t.TempDir(), "s.db")
		garbage := bytes.Repeat([]byte("not a database "), 4096)
		if err := os.WriteFile(path, garbage, 0o600); err != nil {
			t.Fatal(err)
		}
		boom := errors.New("boom")
		o := store.Options{CommitFault: func(context.Context) error { return boom }}
		aside, err := store.Reset(path, resetSchema(t).s, o)
		if !errors.Is(err, boom) || aside != "" {
			t.Errorf("Reset = %q, %v; want no aside and the commit's error", aside, err)
		}
		if !bytes.Equal(garbage, readFile(t, path)) {
			t.Error("the file at path is not the old one")
		}
		if m, _ := filepath.Glob(path + ".corrupt-*"); len(m) != 0 {
			t.Errorf("moved-aside files = %v, want none", m)
		}
	})

	t.Run("a held lock gives ErrLocked and moves nothing", func(t *testing.T) {
		store.SetLockWait(t, 10*time.Millisecond)
		p := resetSchema(t)
		path := filepath.Join(t.TempDir(), "s.db")
		st := p.open(t, path)
		defer closeStore(t, st)
		p.put(t, st, 1)
		before := readFile(t, path)
		_, err := store.Reset(path, resetSchema(t).s, store.Options{})
		if !errors.Is(err, store.ErrLocked) {
			t.Errorf("Reset = %v, want ErrLocked", err)
		}
		if !bytes.Equal(before, readFile(t, path)) {
			t.Error("the file changed")
		}
		if m, _ := filepath.Glob(path + ".corrupt-*"); len(m) != 0 {
			t.Errorf("moved-aside files = %v, want none", m)
		}
	})
}
