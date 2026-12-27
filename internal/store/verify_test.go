package store_test

import (
	"bytes"
	"encoding/json"
	"errors"
	"log/slog"
	"path/filepath"
	"slices"
	"sync/atomic"
	"testing"

	"github.com/cplieger/bolttable"
	"github.com/cplieger/go/slogx/capture"
	"github.com/cplieger/seadex-scout/internal/store"
	"go.etcd.io/bbolt"
)

var (
	nsIndexed = store.NamespaceSpec{Name: "x", Class: store.Derived}
	tIndexed  = store.TableSpec{Namespace: nsIndexed, Name: "t", Prefix: 0xE8}
)

// defineIndexed declares a table with one index, by N, in its own derived
// namespace.
func defineIndexed(t *testing.T, s *store.Schema) *bolttable.Table[uint64, anyRow] {
	t.Helper()
	tbl := bolttable.Must(store.Define[uint64, anyRow](s, tIndexed, bolttable.Uint64Key{}, 1))
	bolttable.Must(bolttable.DefineIndex(tbl, "by_n", bolttable.IndexOptions{Version: 1}, func(_ uint64, v *anyRow) []bolttable.Entry {
		return []bolttable.Entry{{Key: []byte{byte(v.N)}}}
	}))
	return tbl
}

// dropIndexEntries deletes every entry of the by_n index from the file.
func dropIndexEntries(t *testing.T, path string) {
	t.Helper()
	db, err := bbolt.Open(path, 0o600, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	err = db.Update(func(tx *bbolt.Tx) error {
		ns := tx.Bucket([]byte(nsIndexed.Name))
		if err := ns.DeleteBucket([]byte("index:by_n")); err != nil {
			return err
		}
		_, err := ns.CreateBucket([]byte("index:by_n"))
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
}

// metaRow is meta.store's row as JSON, to compare before and after.
func metaRow(t *testing.T, st *store.Store) []byte {
	t.Helper()
	row, err := st.MetaStore(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	b, err := json.Marshal(row)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func commitCount(t *testing.T, st *store.Store) uint64 {
	t.Helper()
	n, err := st.Commits(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	return n
}

// The WARN lines Open writes for a reset, one per namespace.
const (
	formatResetMsg  = "store namespace reset on a format change"
	corruptResetMsg = "store namespace reset after a corrupt row"
)

// wantResetWarn checks the one msg WARN a reset of ns writes: it names the
// namespace, reason and the .old copy it kept, which it returns.
func wantResetWarn(t *testing.T, rec *capture.Recorder, msg, reason, ns, path string) string {
	t.Helper()
	if n := rec.CountLevel(slog.LevelWarn, msg); n != 1 {
		t.Errorf("%s WARN lines = %d, want 1: %v", msg, n, rec.Messages())
	}
	if got, _ := rec.AttrValueExact(capture.Message(msg), "namespace"); got != ns {
		t.Errorf("%s WARN names namespace %q, want %q", msg, got, ns)
	}
	if got, _ := rec.AttrValueExact(capture.Message(msg), "reason"); got != reason {
		t.Errorf("%s WARN reason = %q, want %s", msg, got, reason)
	}
	kept, _ := rec.AttrValueExact(capture.Message(msg), "kept")
	if !slices.Contains(oldCopies(t, path), kept) {
		t.Errorf("%s WARN keeps %q, want one of the .old copies %v", msg, kept, oldCopies(t, path))
	}
	return kept
}

// wantCorruptReset checks the one WARN a start-time reset of ns writes.
func wantCorruptReset(t *testing.T, rec *capture.Recorder, ns, path string) {
	t.Helper()
	wantResetWarn(t, rec, corruptResetMsg, "corrupt", ns, path)
}

func TestVerify(t *testing.T) {
	t.Run("an undecodable derived row found at open is reset by the same open", func(t *testing.T) {
		rec := capture.Default(t)
		path := filepath.Join(t.TempDir(), "s.db")
		p := newPolicySchema(t, 1, 1, false)
		st := p.open(t, path)
		p.put(t, st, 7)
		closeStore(t, st)
		corruptRow(t, path, tDerived, 1)

		st = p.open(t, path)
		defer closeStore(t, st)
		if err := st.Start(t.Context(), store.RestoreSteps{}); err != nil {
			t.Fatalf("Start: %v", err)
		}
		if d, u := p.rows(t, st); d != -1 || u != 7 {
			t.Errorf("rows = derived %d, durable %d; want the derived row reset and durable 7", d, u)
		}
		wantCorruptReset(t, rec, nsDerived.Name, path)
		if !st.ResetAtOpen() {
			t.Error("ResetAtOpen after a corrupt-row reset = false, want true")
		}
		if got := st.Corrupt(); len(got) != 0 {
			t.Errorf("Corrupt() = %v, want none after the reset", got)
		}
	})

	t.Run("an undecodable durable row is in the corrupt set after open and never reset", func(t *testing.T) {
		path := filepath.Join(t.TempDir(), "s.db")
		p := newPolicySchema(t, 1, 1, false)
		st := p.open(t, path)
		p.put(t, st, 7)
		closeStore(t, st)
		corruptRow(t, path, tDurable, 1)

		st = p.open(t, path)
		defer closeStore(t, st)
		if got, want := st.Corrupt(), []string{nsDurable.Name + ".t"}; !slices.Equal(got, want) {
			t.Errorf("Corrupt() = %v, want %v", got, want)
		}
		if olds := oldCopies(t, path); len(olds) != 0 {
			t.Errorf(".old copies = %v, want none: a durable namespace is never reset", olds)
		}
		if d := getRow(t, st, p.derived); d != 7 {
			t.Errorf("derived row = %d, want 7 untouched", d)
		}
	})

	t.Run("an index mismatch found at open is repaired with one WARN", func(t *testing.T) {
		rec := capture.Default(t)
		path := filepath.Join(t.TempDir(), "s.db")
		p := newPolicySchema(t, 1, 1, false)
		indexed := defineIndexed(t, p.s)
		st := p.open(t, path)
		putRow(t, st, indexed, 3)
		closeStore(t, st)
		dropIndexEntries(t, path)

		st = p.open(t, path)
		if n := rec.CountLevel(slog.LevelWarn, "store verify repaired"); n != 1 {
			t.Errorf("store verify repaired WARN lines = %d, want 1: %v", n, rec.Messages())
		}
		if v, ok := rec.AttrValue("store verify repaired", "table"); !ok || v != "x.by_n" {
			t.Errorf("repaired table = %q (%v), want x.by_n", v, ok)
		}
		if v, ok := rec.AttrValue("store verify repaired", "missing"); !ok || v != "1" {
			t.Errorf("repaired missing count = %q (%v), want 1", v, ok)
		}
		if olds := oldCopies(t, path); len(olds) != 0 {
			t.Errorf(".old copies = %v, want none for an index repair", olds)
		}
		closeStore(t, st)

		rec2 := capture.Default(t)
		st = p.open(t, path)
		defer closeStore(t, st)
		if n := rec2.Count("store verify repaired"); n != 0 {
			t.Errorf("WARN lines at the next open = %d, want none after the repair", n)
		}
	})

	t.Run("a corrupt derived row Verify finds while serving writes nothing and the next start resets it", func(t *testing.T) {
		rec := capture.Default(t)
		path := filepath.Join(t.TempDir(), "s.db")
		p := newPolicySchema(t, 1, 1, false)
		brittle := bolttable.Must(store.Define[uint64, brittleRow](p.s, tBrittle, bolttable.Uint64Key{}, 1))
		st := p.open(t, path)
		err := st.Write(t.Context(), testOp, func(tx *store.Tx) error {
			return brittle.Put(tx.Tx, 1, &brittleRow{N: brittleN})
		})
		if err != nil {
			t.Fatal(err)
		}
		brittleRefuses.Store(true)
		t.Cleanup(func() { brittleRefuses.Store(false) })
		before, commits := metaRow(t, st), commitCount(t, st)
		if err := st.Verify(t.Context()); err != nil {
			t.Fatalf("Verify: %v", err)
		}
		if got, want := st.Corrupt(), []string{nsBrittle.Name + ".t"}; !slices.Equal(got, want) {
			t.Errorf("Corrupt() = %v, want %v", got, want)
		}
		if got, n := metaRow(t, st), commitCount(t, st); !bytes.Equal(got, before) || n != commits {
			t.Errorf("meta.store after Verify = %s (%d commits), want %s unchanged (%d)", got, n, before, commits)
		}
		closeStore(t, st)

		st = p.open(t, path)
		defer closeStore(t, st)
		wantCorruptReset(t, rec, nsBrittle.Name, path)
		var found bool
		err = st.View(t.Context(), func(r *bolttable.ReadTx) (err error) { _, found, err = brittle.Get(r, 1); return err })
		if err != nil || found {
			t.Errorf("the brittle row after the restart = found %t, %v; want the namespace rebuilt", found, err)
		}
	})
}

var (
	nsBrittle = store.NamespaceSpec{Name: "b", Class: store.Derived}
	tBrittle  = store.TableSpec{Namespace: nsBrittle, Name: "t", Prefix: 0xE9}
)

// brittleRow refuses to decode brittleN once brittleRefuses is set, so a
// test can make a stored row undecodable while the file is open; bolttable
// decodes every value it encodes before it stores it.
const brittleN = 13

var brittleRefuses atomic.Bool

type brittleRow struct {
	N int `json:"n"`
}

func (*brittleRow) Canonicalize() {}

func (r *brittleRow) UnmarshalJSON(b []byte) error {
	var v struct {
		N int `json:"n"`
	}
	if err := json.Unmarshal(b, &v); err != nil {
		return err
	}
	if v.N == brittleN && brittleRefuses.Load() {
		return errors.New("brittle row")
	}
	r.N = v.N
	return nil
}
