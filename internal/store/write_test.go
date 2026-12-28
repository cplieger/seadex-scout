package store_test

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"log/slog"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/cplieger/bolttable"
	"github.com/cplieger/go/slogx/capture"
	"github.com/cplieger/seadex-scout/internal/store"
	"go.etcd.io/bbolt"
)

var (
	tSecond = store.TableSpec{Namespace: nsDerived, Name: "second", Prefix: 0xE3}
	tSilent = store.TableSpec{Namespace: nsDerived, Name: "silent", Prefix: 0xE6, Silent: true}
)

type commitSchema struct {
	plain, other, silent *bolttable.Table[uint64, anyRow]
	s                    *store.Schema
}

func newCommitSchema(t *testing.T) commitSchema {
	t.Helper()
	p := newPolicySchema(t, 1, 1, false)
	c := commitSchema{s: p.s, plain: p.derived}
	c.other = bolttable.Must(store.Define[uint64, anyRow](c.s, tSecond, bolttable.Uint64Key{}, 1))
	c.silent = bolttable.Must(store.Define[uint64, anyRow](c.s, tSilent, bolttable.Uint64Key{}, 1))
	return c
}

func lastChange(t *testing.T, st *store.Store) bolttable.Change {
	t.Helper()
	var last bolttable.Change
	err := st.View(t.Context(), func(r *bolttable.ReadTx) error {
		page, err := r.Since(0, 1<<16)
		if err == nil && len(page.Changes) > 0 {
			last = page.Changes[len(page.Changes)-1]
		}
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	return last
}

func TestCommitSubjects(t *testing.T) {
	c := newCommitSchema(t)
	st, err := store.Open(filepath.Join(t.TempDir(), "s.db"), c.s, store.Options{})
	if err != nil {
		t.Fatal(err)
	}
	defer closeStore(t, st)

	err = st.Write(t.Context(), testOp, func(tx *store.Tx) error {
		for _, tbl := range []*bolttable.Table[uint64, anyRow]{c.plain, c.other, c.silent} {
			if err := tbl.Put(tx.Tx, 7, &anyRow{N: 1}); err != nil {
				return err
			}
		}
		return c.other.Put(tx.Tx, 8, &anyRow{N: 1})
	})
	if err != nil {
		t.Fatal(err)
	}
	got := slices.DeleteFunc(lastChange(t, st).Subjects, func(s bolttable.Subject) bool {
		return s[0] == store.MetaStore.Prefix // the file's first commit writes meta.store
	})
	want := []bolttable.Subject{c.plain.Subject(7), c.other.Subject(7), c.other.Subject(8)}
	slices.SortFunc(got, func(a, b bolttable.Subject) int { return bytes.Compare(a, b) })
	slices.SortFunc(want, func(a, b bolttable.Subject) int { return bytes.Compare(a, b) })
	if !slices.EqualFunc(got, want, func(a, b bolttable.Subject) bool { return bytes.Equal(a, b) }) {
		t.Errorf("change subjects = %x, want each touched row as itself and nothing of the silent table: %x", got, want)
	}
}

func TestWriteContextAndLines(t *testing.T) {
	rec := capture.Default(t)
	var seen []string
	var linesAt int
	p := newPolicySchema(t, 1, 1, false)
	st, err := store.Open(filepath.Join(t.TempDir(), "s.db"), p.s, store.Options{
		CommitFault: func(ctx context.Context) error {
			op, _ := store.OpOf(ctx)
			seen = append(seen, op)
			return nil
		},
		BeforeLines: func(context.Context) { linesAt = rec.Len() },
	})
	if err != nil {
		t.Fatal(err)
	}
	defer closeStore(t, st)

	large := store.Op{Name: "test.large", Kind: store.KindPublish}
	var afterCommit int
	err = st.Write(t.Context(), large, func(tx *store.Tx) error {
		tx.Line(slog.LevelInfo, "committed line")
		tx.AfterCommit(func() { afterCommit = rec.Len() + 1 })
		return p.derived.Put(tx.Tx, 1, &anyRow{N: 1})
	})
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(seen, []string{"test.large"}) {
		t.Errorf("CommitFault saw %v, want the write's op", seen)
	}
	if rec.CountExact("committed line") != 1 || linesAt != 0 {
		t.Errorf("the queued line was written %d times, %d lines before BeforeLines; want once, after it", rec.CountExact("committed line"), linesAt)
	}
	if afterCommit != 1 {
		t.Errorf("AfterCommit ran with %d lines written, want before the queued line", afterCommit-1)
	}
}

// corruptRow overwrites the stored value of key in table spec's bucket.
func corruptRow(t *testing.T, path string, spec store.TableSpec, key uint64) {
	t.Helper()
	db, err := bbolt.Open(path, 0o600, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	err = db.Update(func(tx *bbolt.Tx) error {
		b := tx.Bucket([]byte(spec.Namespace.Name)).Bucket([]byte{spec.Prefix})
		return b.Put(binary.BigEndian.AppendUint64(nil, key), []byte("{not json"))
	})
	if err != nil {
		t.Fatal(err)
	}
}

// corruptAccess meets a corrupt row through a write or a read; get reads it.
var corruptAccess = map[string]func(t *testing.T, st *store.Store, get func(*bolttable.ReadTx) error) error{
	"a write": func(t *testing.T, st *store.Store, get func(*bolttable.ReadTx) error) error {
		return st.Write(t.Context(), testOp, func(tx *store.Tx) error { return get(tx.Read()) })
	},
	"a read": func(t *testing.T, st *store.Store, get func(*bolttable.ReadTx) error) error {
		return st.View(t.Context(), get)
	},
}

// brittleStore is an open store whose derived brittle row 1 stops decoding
// while serving: Open's Verify resets a derived row corrupt on disk.
type brittleStore struct {
	p       policySchema
	brittle *bolttable.Table[uint64, brittleRow]
	path    string
}

func newBrittleStore(t *testing.T) brittleStore {
	t.Helper()
	p := newPolicySchema(t, 1, 1, false)
	b := brittleStore{
		p:       p,
		brittle: bolttable.Must(store.Define[uint64, brittleRow](p.s, tBrittle, bolttable.Uint64Key{}, 1)),
		path:    filepath.Join(t.TempDir(), "s.db"),
	}
	t.Cleanup(func() { brittleRefuses.Store(false) })
	return b
}

func (b brittleStore) open(t *testing.T, opts store.Options) *store.Store {
	t.Helper()
	st, err := store.Open(b.path, b.p.s, opts)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	return st
}

// openBroken opens the file, writes the brittle row and makes it refuse to
// decode.
func (b brittleStore) openBroken(t *testing.T, opts store.Options) *store.Store {
	t.Helper()
	st := b.open(t, opts)
	err := st.Write(t.Context(), testOp, func(tx *store.Tx) error {
		return b.brittle.Put(tx.Tx, 1, &brittleRow{N: brittleN})
	})
	if err != nil {
		t.Fatal(err)
	}
	brittleRefuses.Store(true)
	return st
}

func (b brittleStore) get(r *bolttable.ReadTx) error {
	_, _, err := b.brittle.Get(r, 1)
	return err
}

func TestCorruptRow(t *testing.T) {
	for access, meet := range corruptAccess {
		t.Run("in a derived namespace it writes nothing and the restart resets it, met by "+access, func(t *testing.T) {
			rec := capture.Default(t)
			b := newBrittleStore(t)
			st := b.openBroken(t, store.Options{})
			before := metaRow(t, st)
			if err := meet(t, st, b.get); !errors.Is(err, bolttable.ErrCorrupt) {
				t.Fatalf("%s = %v, want ErrCorrupt", access, err)
			}
			if want := nsBrittle.Name + ".t"; !slices.Equal(st.Corrupt(), []string{want}) {
				t.Errorf("Corrupt() = %v, want [%s]", st.Corrupt(), want)
			}
			if err := st.Write(t.Context(), testOp, func(*store.Tx) error { return nil }); err != nil {
				t.Errorf("a write after the corrupt row = %v, want a commit", err)
			}
			if got := metaRow(t, st); !bytes.Equal(got, before) {
				t.Errorf("meta.store = %s, want %s unchanged", got, before)
			}
			wantRestartFix(t, rec, nsBrittle.Name+".t")
			closeStore(t, st)

			st = b.open(t, store.Options{})
			defer closeStore(t, st)
			var found bool
			err := st.View(t.Context(), func(r *bolttable.ReadTx) error {
				var err error
				_, found, err = b.brittle.Get(r, 1)
				return err
			})
			if err != nil || found {
				t.Errorf("after the restart the brittle row = found %v, %v; want the derived namespace rebuilt", found, err)
			}
		})

		t.Run("in a durable namespace it is never reset, met by "+access, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "s.db")
			p := newPolicySchema(t, 1, 1, false)
			st := p.open(t, path)
			p.put(t, st, 7)
			closeStore(t, st)
			corruptRow(t, path, tDurable, 1)

			st = p.open(t, path)
			defer closeStore(t, st)
			get := func(r *bolttable.ReadTx) error {
				_, _, err := p.durable.Get(r, 1)
				return err
			}
			if err := meet(t, st, get); !errors.Is(err, bolttable.ErrCorrupt) {
				t.Fatalf("%s = %v, want ErrCorrupt", access, err)
			}
			if want := nsDurable.Name + ".t"; !slices.Equal(st.Corrupt(), []string{want}) {
				t.Errorf("Corrupt() = %v, want [%s]", st.Corrupt(), want)
			}
			if err := st.Write(t.Context(), testOp, func(*store.Tx) error { return nil }); err != nil {
				t.Errorf("a write after the corrupt row = %v, want a commit", err)
			}
			if olds := oldCopies(t, path); len(olds) != 0 {
				t.Errorf(".old copies = %v, want none: a durable namespace is never reset", olds)
			}
		})
	}
}

// wantRestartFix checks the one ERROR line a corrupt derived table logs:
// it names the table and the restart that resets it.
func wantRestartFix(t *testing.T, rec *capture.Recorder, table string) {
	t.Helper()
	const msg = "store row does not decode"
	if n := rec.CountLevel(slog.LevelError, msg); n != 1 {
		t.Errorf("%s ERROR lines = %d, want 1: %v", msg, n, rec.Messages())
	}
	if got, _ := rec.AttrValueExact(msg, "table"); got != table {
		t.Errorf("ERROR line names table %q, want %q", got, table)
	}
	if got, _ := rec.AttrValueExact(msg, "fix"); got != "restart: the start-time check resets derived data" {
		t.Errorf("ERROR line fix = %q, want the restart", got)
	}
}

// corruptWait bounds how long a test waits for a call that must not block.
const corruptWait = 5 * time.Second

func TestCorruptRowMetAgain(t *testing.T) {
	rec := capture.Default(t)
	b := newBrittleStore(t)
	st := b.openBroken(t, store.Options{})
	before := metaRow(t, st)
	var stuck bool
	t.Cleanup(func() {
		if !stuck {
			closeStore(t, st)
		}
	})
	read := b.get
	for range 50 {
		if err := st.View(t.Context(), read); !errors.Is(err, bolttable.ErrCorrupt) {
			t.Fatalf("View = %v, want ErrCorrupt", err)
		}
	}
	wantRestartFix(t, rec, nsBrittle.Name+".t")
	if got := metaRow(t, st); !bytes.Equal(got, before) {
		t.Errorf("meta.store after 50 reads = %s, want %s unchanged", got, before)
	}

	t.Run("a read with a write held open does not wait for it", func(t *testing.T) {
		started, release := make(chan struct{}), make(chan struct{})
		held := make(chan error, 1)
		go func() {
			held <- st.Write(t.Context(), testOp, func(*store.Tx) error {
				close(started)
				<-release
				return nil
			})
		}()
		<-started
		viewed := make(chan error, 1)
		go func() { viewed <- st.View(t.Context(), read) }()
		select {
		case err := <-viewed:
			if !errors.Is(err, bolttable.ErrCorrupt) {
				t.Errorf("View = %v, want ErrCorrupt", err)
			}
		case <-time.After(corruptWait):
			t.Errorf("View still waiting after %v behind the open write", corruptWait)
		}
		close(release)
		if err := <-held; err != nil {
			t.Fatalf("the held write: %v", err)
		}
	})

	t.Run("a read inside a write's fn returns", func(t *testing.T) {
		done := make(chan error, 1)
		go func() {
			done <- st.Write(t.Context(), testOp, func(*store.Tx) error {
				return st.View(t.Context(), read)
			})
		}()
		select {
		case err := <-done:
			if !errors.Is(err, bolttable.ErrCorrupt) {
				t.Errorf("Write = %v, want the View's ErrCorrupt", err)
			}
		case <-time.After(corruptWait):
			stuck = true
			t.Fatalf("a View inside a Write's fn still blocked after %v", corruptWait)
		}
	})
}
