package store_test

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"testing/synctest"
	"time"

	"github.com/cplieger/bolttable"
	"github.com/cplieger/go/slogx/capture"
	"github.com/cplieger/seadex-scout/internal/store"
)

var (
	nsDerived = store.NamespaceSpec{Name: "d", Class: store.Derived}
	nsDurable = store.NamespaceSpec{Name: "u", Class: store.Durable}
	nsJournal = store.NamespaceSpec{Name: "journal", Class: store.Derived}
	tDerived  = store.TableSpec{Namespace: nsDerived, Name: "t", Prefix: 0xE0}
	tDurable  = store.TableSpec{Namespace: nsDurable, Name: "t", Prefix: 0xE1}
	tJournal  = store.TableSpec{Namespace: nsJournal, Name: "events", Prefix: 0xE2}
	testOp    = store.Op{Name: "test.write", Kind: store.KindAction}
)

type policySchema struct {
	s       *store.Schema
	derived *bolttable.Table[uint64, anyRow]
	durable *bolttable.Table[uint64, anyRow]
}

// newPolicySchema declares one derived and one durable test table at the
// given codec versions; a version change is a format change of its
// namespace. journal also declares a table in the retired namespace.
func newPolicySchema(t *testing.T, derivedV, durableV uint32, journal bool) policySchema {
	t.Helper()
	s, err := store.NewSchema()
	if err != nil {
		t.Fatal(err)
	}
	p := policySchema{s: s}
	p.derived = bolttable.Must(store.Define[uint64, anyRow](s, tDerived, bolttable.Uint64Key{}, derivedV))
	p.durable = bolttable.Must(store.Define[uint64, anyRow](s, tDurable, bolttable.Uint64Key{}, durableV))
	if journal {
		bolttable.Must(store.Define[uint64, anyRow](s, tJournal, bolttable.Uint64Key{}, 1))
	}
	return p
}

func (p policySchema) open(t *testing.T, path string) *store.Store {
	t.Helper()
	st, err := store.Open(path, p.s, store.Options{Build: "test"})
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	return st
}

func (p policySchema) put(t *testing.T, st *store.Store, n int) {
	t.Helper()
	err := st.Write(t.Context(), testOp, func(tx *store.Tx) error {
		if err := p.derived.Put(tx.Tx, 1, &anyRow{N: n}); err != nil {
			return err
		}
		return p.durable.Put(tx.Tx, 1, &anyRow{N: n})
	})
	if err != nil {
		t.Fatalf("Write: %v", err)
	}
}

// rows reads the test tables' row 1, -1 where it is absent.
func (p policySchema) rows(t *testing.T, st *store.Store) (derived, durable int) {
	t.Helper()
	derived, durable = -1, -1
	err := st.View(t.Context(), func(r *bolttable.ReadTx) error {
		if v, ok, err := p.derived.Get(r, 1); err != nil {
			return err
		} else if ok {
			derived = v.N
		}
		if v, ok, err := p.durable.Get(r, 1); err != nil {
			return err
		} else if ok {
			durable = v.N
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return derived, durable
}

var (
	nsOther = store.NamespaceSpec{Name: "e", Class: store.Derived}
	tOther  = store.TableSpec{Namespace: nsOther, Name: "t", Prefix: 0xE7}
)

// defineOtherDerived declares a table in a second derived namespace.
func defineOtherDerived(t *testing.T, s *store.Schema) *bolttable.Table[uint64, anyRow] {
	t.Helper()
	return bolttable.Must(store.Define[uint64, anyRow](s, tOther, bolttable.Uint64Key{}, 1))
}

func putRow(t *testing.T, st *store.Store, table *bolttable.Table[uint64, anyRow], n int) {
	t.Helper()
	err := st.Write(t.Context(), testOp, func(tx *store.Tx) error {
		return table.Put(tx.Tx, 1, &anyRow{N: n})
	})
	if err != nil {
		t.Fatalf("Write: %v", err)
	}
}

// getRow reads table's row 1, -1 where it is absent.
func getRow(t *testing.T, st *store.Store, table *bolttable.Table[uint64, anyRow]) int {
	t.Helper()
	n := -1
	err := st.View(t.Context(), func(r *bolttable.ReadTx) error {
		v, ok, err := table.Get(r, 1)
		if ok {
			n = v.N
		}
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	return n
}

func resetNames(r bolttable.OpenReport) []string {
	var out []string
	for _, d := range r.Reset {
		out = append(out, d.Name)
	}
	return out
}

func closeStore(t *testing.T, st *store.Store) {
	t.Helper()
	if err := st.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
}

func readFile(t *testing.T, path string) []byte {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func oldCopies(t *testing.T, path string) []string {
	t.Helper()
	m, err := filepath.Glob(path + ".*.old")
	if err != nil {
		t.Fatal(err)
	}
	return m
}

// wantReason fails t unless err is an *OpenError with want, whose lock it
// releases when t ends.
func wantReason(t *testing.T, err error, want store.Reason) {
	t.Helper()
	var oe *store.OpenError
	if !errors.As(err, &oe) {
		t.Fatalf("Open error = %v, want an *OpenError with %s", err, want)
	}
	t.Cleanup(func() { _ = oe.Release() })
	if oe.Reason != want {
		t.Errorf("Open reason = %s, want %s (%v)", oe.Reason, want, oe.Err)
	}
}

func TestOpenPolicy(t *testing.T) {
	t.Run("a derived-only mismatch resets the derived namespace", func(t *testing.T) {
		path := filepath.Join(t.TempDir(), "s.db")
		a := newPolicySchema(t, 1, 1, false)
		st := a.open(t, path)
		a.put(t, st, 7)
		closeStore(t, st)

		b := newPolicySchema(t, 2, 1, false)
		st = b.open(t, path)
		rep := st.OpenReport()
		if len(rep.Reset) != 1 || rep.Reset[0].Name != "d" {
			t.Errorf("OpenReport.Reset = %+v, want namespace d alone", rep.Reset)
		}
		if !st.ResetAtOpen() {
			t.Error("ResetAtOpen after a format reset = false, want true")
		}
		if d, u := b.rows(t, st); d != -1 || u != 7 {
			t.Errorf("rows after the reset = derived %d, durable %d; want -1 and 7", d, u)
		}
		closeStore(t, st)
	})

	t.Run("two .old copies are kept over A, B, A, B", func(t *testing.T) {
		path := filepath.Join(t.TempDir(), "s.db")
		for i, v := range []uint32{1, 2, 1, 2, 1} {
			p := newPolicySchema(t, v, 1, false)
			st := p.open(t, path)
			p.put(t, st, i)
			closeStore(t, st)
		}
		if got := oldCopies(t, path); len(got) != 2 {
			t.Errorf(".old copies = %v, want 2", got)
		}
	})

	for name, versions := range map[string][2]uint32{
		"a durable mismatch": {1, 2},
		"a mixed mismatch":   {2, 2},
	} {
		t.Run(name+" resets nothing and starts the hold state", func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "s.db")
			a := newPolicySchema(t, 1, 1, false)
			st := a.open(t, path)
			a.put(t, st, 7)
			closeStore(t, st)
			before := readFile(t, path)

			b := newPolicySchema(t, versions[0], versions[1], false)
			_, err := store.Open(path, b.s, store.Options{})
			wantReason(t, err, store.ReasonFormat)
			if !bytes.Equal(before, readFile(t, path)) {
				t.Error("the file changed")
			}
			if got := oldCopies(t, path); len(got) != 0 {
				t.Errorf(".old copies = %v, want none", got)
			}
		})
	}

	t.Run("a namespace on the retired list is reset", func(t *testing.T) {
		path := filepath.Join(t.TempDir(), "s.db")
		a := newPolicySchema(t, 1, 1, true)
		closeStore(t, a.open(t, path))

		b := newPolicySchema(t, 1, 1, false)
		st := b.open(t, path)
		rep := st.OpenReport()
		if len(rep.Reset) != 1 || rep.Reset[0].Name != "journal" {
			t.Errorf("OpenReport.Reset = %+v, want journal alone", rep.Reset)
		}
		closeStore(t, st)
	})

	t.Run("a file written without the security namespace gains it and keeps every accounts row", func(t *testing.T) {
		path := filepath.Join(t.TempDir(), "s.db")
		accountTables := []store.TableSpec{
			store.AccountUsers, store.AccountSessions, store.AccountPasskeys, store.AccountKeys,
			store.AccountKeyAttributions, store.AccountTokens, store.AccountAuthFailures, store.AccountSecrets,
		}
		declare := func(withSecurity bool) (*store.Schema, []*bolttable.Table[uint64, anyRow]) {
			s, err := store.NewSchema()
			if err != nil {
				t.Fatal(err)
			}
			specs := accountTables
			if withSecurity {
				specs = append(slices.Clone(accountTables), store.SecurityLog, store.SecurityLogClasses)
			}
			var tables []*bolttable.Table[uint64, anyRow]
			for _, spec := range specs {
				tables = append(tables, bolttable.Must(store.Define[uint64, anyRow](s, spec, bolttable.Uint64Key{}, 1)))
			}
			return s, tables
		}
		before, tables := declare(false)
		st, err := store.Open(path, before, store.Options{Build: "test"})
		if err != nil {
			t.Fatalf("Open: %v", err)
		}
		for i, tb := range tables {
			putRow(t, st, tb, i+1)
		}
		closeStore(t, st)

		after, tables := declare(true)
		if st, err = store.Open(path, after, store.Options{Build: "test"}); err != nil {
			t.Fatalf("Open with the security namespace: %v", err)
		}
		defer closeStore(t, st)
		if got := resetNames(st.OpenReport()); len(got) != 0 {
			t.Errorf("OpenReport.Reset = %v, want none", got)
		}
		for i, spec := range accountTables {
			if got := getRow(t, st, tables[i]); got != i+1 {
				t.Errorf("%s row = %d, want %d kept", spec.Name, got, i+1)
			}
		}
		for _, tb := range tables[len(accountTables):] {
			putRow(t, st, tb, 9)
			if got := getRow(t, st, tb); got != 9 {
				t.Errorf("a security table row = %d after a write, want 9", got)
			}
		}
	})

	t.Run("a garbage file starts the hold state and is left as it was", func(t *testing.T) {
		path := filepath.Join(t.TempDir(), "s.db")
		garbage := bytes.Repeat([]byte("not a database "), 4096)
		if err := os.WriteFile(path, garbage, 0o600); err != nil {
			t.Fatal(err)
		}
		_, err := store.Open(path, newPolicySchema(t, 1, 1, false).s, store.Options{})
		wantReason(t, err, store.ReasonUnreadable)
		if !bytes.Equal(garbage, readFile(t, path)) {
			t.Error("the file changed")
		}
	})

	t.Run("a file truncated to three pages starts the hold state and is left as it was", func(t *testing.T) {
		path := filepath.Join(t.TempDir(), "s.db")
		a := newPolicySchema(t, 1, 1, false)
		st := a.open(t, path)
		a.put(t, st, 7)
		closeStore(t, st)
		if err := os.Truncate(path, 3*int64(os.Getpagesize())); err != nil {
			t.Fatal(err)
		}
		before := readFile(t, path)
		_, err := store.Open(path, newPolicySchema(t, 1, 1, false).s, store.Options{})
		wantReason(t, err, store.ReasonUnreadable)
		if !bytes.Equal(before, readFile(t, path)) {
			t.Error("the file changed")
		}
	})

	t.Run("an open that fails keeps the file's lock", func(t *testing.T) {
		path := filepath.Join(t.TempDir(), "s.db")
		if err := os.WriteFile(path, bytes.Repeat([]byte("not a database "), 4096), 0o600); err != nil {
			t.Fatal(err)
		}
		_, err := store.Open(path, newPolicySchema(t, 1, 1, false).s, store.Options{})
		wantReason(t, err, store.ReasonUnreadable)
		if l, lerr := bolttable.LockPath(path, 0); !errors.Is(lerr, bolttable.ErrLocked) {
			if lerr == nil {
				_ = l.Release()
			}
			t.Fatalf("LockPath while the open's error stands = %v, want ErrLocked", lerr)
		}
		oerr, _ := errors.AsType[*store.OpenError](err)
		if rerr := oerr.Release(); rerr != nil {
			t.Fatalf("Release = %v", rerr)
		}
		l, lerr := bolttable.LockPath(path, 0)
		if lerr != nil {
			t.Fatalf("LockPath after Release = %v, want the lock", lerr)
		}
		_ = l.Release()
	})

	t.Run("a second opener waits 5 seconds and gets ErrLocked", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "s.db")
			a := newPolicySchema(t, 1, 1, false)
			st := a.open(t, path)
			defer closeStore(t, st)

			start := time.Now()
			_, err := store.Open(path, newPolicySchema(t, 1, 1, false).s, store.Options{})
			if !errors.Is(err, store.ErrLocked) {
				t.Fatalf("second Open = %v, want ErrLocked", err)
			}
			if waited := time.Since(start); waited < 5*time.Second {
				t.Errorf("second Open gave up after %v, want 5s", waited)
			}
		})
	})

	t.Run("an undecodable derived row the start-time Verify finds is reset by a second open under the held lock", func(t *testing.T) {
		rec := capture.Default(t)
		path := filepath.Join(t.TempDir(), "s.db")
		a := newPolicySchema(t, 1, 1, false)
		st := a.open(t, path)
		a.put(t, st, 7)
		before := metaRow(t, st)
		closeStore(t, st)
		corruptRow(t, path, tDerived, 1)

		var lockErr error
		store.SetBeforeReopen(t, func() {
			l, err := bolttable.LockPath(path, 0)
			if err == nil {
				_ = l.Release()
			}
			lockErr = err
		})
		st = a.open(t, path)
		defer closeStore(t, st)
		if !errors.Is(lockErr, bolttable.ErrLocked) {
			t.Errorf("LockPath between the two opens = %v, want ErrLocked", lockErr)
		}
		if d, u := a.rows(t, st); d != -1 || u != 7 {
			t.Errorf("rows = derived %d, durable %d; want -1 and 7", d, u)
		}
		if got := metaRow(t, st); !bytes.Equal(got, before) {
			t.Errorf("meta.store after the open = %s, want %s unchanged", got, before)
		}
		if !st.ResetAtOpen() {
			t.Error("ResetAtOpen after a corrupt-row reset = false, want true")
		}
		wantCorruptReset(t, rec, nsDerived.Name, path)
		if olds := oldCopies(t, path); len(olds) != 1 {
			t.Errorf(".old copies = %v, want the reset's one", olds)
		}
		if got := st.Corrupt(); len(got) != 0 {
			t.Errorf("Corrupt() = %v, want none after the reset", got)
		}
	})

	t.Run("a format reset and a corrupt-row reset each log their own WARN and .old copy", func(t *testing.T) {
		path := filepath.Join(t.TempDir(), "s.db")
		a := newPolicySchema(t, 1, 1, false)
		other := defineOtherDerived(t, a.s)
		st := a.open(t, path)
		a.put(t, st, 7)
		putRow(t, st, other, 7)
		closeStore(t, st)
		corruptRow(t, path, tOther, 1)

		rec := capture.Default(t)
		b := newPolicySchema(t, 2, 1, false)
		other = defineOtherDerived(t, b.s)
		st = b.open(t, path)
		defer closeStore(t, st)
		if got := resetNames(st.OpenReport()); !slices.Equal(got, []string{"d"}) {
			t.Errorf("OpenReport.Reset = %v, want [d], the format reset alone", got)
		}
		if n := getRow(t, st, other); n != -1 {
			t.Errorf("row of the corrupt namespace = %d, want it reset", n)
		}
		kept := []string{
			wantResetWarn(t, rec, formatResetMsg, "format", "d", path),
			wantResetWarn(t, rec, corruptResetMsg, "corrupt", nsOther.Name, path),
		}
		slices.Sort(kept)
		if olds := oldCopies(t, path); !slices.Equal(kept, olds) || kept[0] == kept[1] {
			t.Errorf("the WARN lines keep %v, want each reset's own .old copy %v", kept, olds)
		}
	})

	t.Run("a corrupt row in a namespace the format change reset is not reset twice", func(t *testing.T) {
		path := filepath.Join(t.TempDir(), "s.db")
		a := newPolicySchema(t, 1, 1, false)
		st := a.open(t, path)
		a.put(t, st, 7)
		closeStore(t, st)
		corruptRow(t, path, tDerived, 1)

		rec := capture.Default(t)
		b := newPolicySchema(t, 2, 1, false)
		st = b.open(t, path)
		defer closeStore(t, st)
		if got := resetNames(st.OpenReport()); !slices.Equal(got, []string{"d"}) {
			t.Errorf("OpenReport.Reset = %v, want [d]", got)
		}
		wantResetWarn(t, rec, formatResetMsg, "format", "d", path)
		if n := rec.CountExact(corruptResetMsg); n != 0 {
			t.Errorf("%s lines = %d, want none", corruptResetMsg, n)
		}
		if got := oldCopies(t, path); len(got) != 1 {
			t.Errorf(".old copies = %v, want the format reset's one", got)
		}
	})

	t.Run("an open that resets nothing is no reset", func(t *testing.T) {
		path := filepath.Join(t.TempDir(), "s.db")
		a := newPolicySchema(t, 1, 1, false)
		st := a.open(t, path)
		a.put(t, st, 7)
		startStore(t, st)
		closeStore(t, st)

		st = a.open(t, path)
		defer closeStore(t, st)
		if st.ResetAtOpen() {
			t.Error("ResetAtOpen with no reset = true, want false")
		}
	})
	t.Run("a reset that fails starts the hold state and leaves the file unreset", func(t *testing.T) {
		path := filepath.Join(t.TempDir(), "s.db")
		a := newPolicySchema(t, 1, 1, false)
		st := a.open(t, path)
		a.put(t, st, 7)
		closeStore(t, st)
		// Two older copies, the oldest a non-empty directory, so the prune
		// past the two kept fails even as root.
		oldest := path + ".0000000a.20010101T000000.000000000Z.old"
		if err := os.MkdirAll(filepath.Join(oldest, "x"), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path+".0000000b.20010102T000000.000000000Z.old", nil, 0o600); err != nil {
			t.Fatal(err)
		}

		_, err := store.Open(path, newPolicySchema(t, 2, 1, false).s, store.Options{})
		wantReason(t, err, store.ReasonResetFailed)
		if !errors.Is(err, bolttable.ErrReset) {
			t.Errorf("Open error = %v, want it to wrap bolttable.ErrReset", err)
		}
		if oerr, ok := errors.AsType[*store.OpenError](err); ok {
			_ = oerr.Release()
		}
		st = a.open(t, path)
		defer closeStore(t, st)
		if d, _ := a.rows(t, st); d != 7 {
			t.Errorf("derived row after the failed reset = %d, want 7", d)
		}
	})

	t.Run("the first commit records the file's creation, once", func(t *testing.T) {
		path := filepath.Join(t.TempDir(), "s.db")
		a := newPolicySchema(t, 1, 1, false)
		st := a.open(t, path)
		before, err := st.MetaStore(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		if before.CreatedAt != 0 || before.Origin != "" {
			t.Errorf("meta.store before any commit = %+v, want absent", before)
		}
		a.put(t, st, 1)
		first, err := st.MetaStore(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		closeStore(t, st)
		st = a.open(t, path)
		defer closeStore(t, st)
		a.put(t, st, 2)
		again, err := st.MetaStore(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		if first.Origin != store.OriginFresh || first.CreatedBy != "test" || first.CreatedAt == 0 {
			t.Errorf("meta.store = %+v, want origin fresh by build test", first)
		}
		if again.CreatedAt != first.CreatedAt {
			t.Errorf("a later commit rewrote the creation time: %d then %d", first.CreatedAt, again.CreatedAt)
		}
	})

	t.Run("a file created by a reset keeps origin reset through later writes", func(t *testing.T) {
		path := filepath.Join(t.TempDir(), "s.db")
		a := newPolicySchema(t, 1, 1, false)
		st := a.open(t, path)
		if err := st.CommitCreated(t.Context(), store.OriginReset); err != nil {
			t.Fatalf("first commit: %v", err)
		}
		a.put(t, st, 1)
		if got := readOrigin(t, st); got != store.OriginReset {
			t.Errorf("origin after a write in the creating process = %q, want %q", got, store.OriginReset)
		}
		closeStore(t, st)
		st = a.open(t, path)
		defer closeStore(t, st)
		a.put(t, st, 2)
		if got := readOrigin(t, st); got != store.OriginReset {
			t.Errorf("origin after a write in a later process = %q, want %q", got, store.OriginReset)
		}
		row, err := st.MetaStore(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		if row.CreatedBy != "test" || row.CreatedAt == 0 {
			t.Errorf("meta.store = %+v, want created by build test with a creation time", row)
		}
	})
}

func readOrigin(t *testing.T, st *store.Store) string {
	t.Helper()
	var origin string
	err := st.View(t.Context(), func(r *bolttable.ReadTx) error {
		var err error
		origin, err = st.Origin(r)
		return err
	})
	if err != nil {
		t.Fatalf("Origin: %v", err)
	}
	return origin
}

func startStore(t *testing.T, st *store.Store) {
	t.Helper()
	if err := st.Start(t.Context(), store.RestoreSteps{}); err != nil {
		t.Fatalf("Start: %v", err)
	}
}
