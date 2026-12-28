package accounts_test

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"github.com/cplieger/bolttable"
	"github.com/cplieger/seadex-scout/internal/accounts"
	store "github.com/cplieger/seadex-scout/internal/boltstore"
)

// markTable is a test table the InitSeen of the tests writes, so a test
// can see which marks committed.
var markTable = store.TableSpec{Namespace: store.NamespaceSpec{Name: "test", Class: store.Derived}, Name: "marks", Prefix: 0x7E}

type markRow struct {
	UserID string       `json:"user_id"`
	At     store.Millis `json:"at"`
}

func (*markRow) Canonicalize() {}

// markWriter is an InitSeen that writes a mark row, calling before, when
// set, in each run of the write.
func markWriter(st *store.Store, marks *bolttable.Table[uint64, markRow], before func(userID string)) accounts.InitSeen {
	return func(ctx context.Context, userID string, now time.Time) error {
		return st.Write(ctx, store.Op{Name: "test.mark", Kind: store.KindAction}, func(tx *store.Tx) error {
			if before != nil {
				before(userID)
			}
			id, err := marks.NextID(tx.Tx)
			if err != nil {
				return err
			}
			return marks.Put(tx.Tx, id, &markRow{UserID: userID, At: store.MillisOf(now)})
		})
	}
}

// opened is one open file and the account store over it.
type opened struct {
	s      *accounts.Store
	st     *store.Store
	t      *accounts.Tables
	marks  *bolttable.Table[uint64, markRow]
	path   string
	closed bool
}

// openAt opens path with opts, its schema the accounts tables and the mark
// table; the test's cleanup closes it.
func openAt(t testing.TB, path string, opts store.Options) *opened {
	t.Helper()
	s, err := store.NewSchema()
	if err != nil {
		t.Fatal(err)
	}
	tables, err := accounts.Declare(s)
	if err != nil {
		t.Fatal(err)
	}
	marks, err := store.Define[uint64, markRow](s, markTable, bolttable.Uint64Key{}, 1)
	if err != nil {
		t.Fatal(err)
	}
	st, err := store.Open(path, s, opts)
	if err != nil {
		t.Fatal(err)
	}
	o := &opened{st: st, t: tables, marks: marks, path: path}
	o.s = accounts.New(st, tables, markWriter(st, marks, nil))
	t.Cleanup(func() { o.close(t) })
	return o
}

func openFresh(t *testing.T) *opened {
	t.Helper()
	return openAt(t, filepath.Join(t.TempDir(), "accounts.db"), store.Options{})
}

func (o *opened) close(t testing.TB) {
	t.Helper()
	if o.closed {
		return
	}
	o.closed = true
	if err := o.st.Close(); err != nil {
		t.Errorf("Close: %v", err)
	}
}

// markCount is how many marks committed.
func (o *opened) markCount(t *testing.T) int {
	t.Helper()
	n := 0
	err := o.st.View(t.Context(), func(r *bolttable.ReadTx) error {
		return o.marks.Scan(r, bolttable.Range{}, func(uint64, *markRow) (bool, error) {
			n++
			return true, nil
		})
	})
	if err != nil {
		t.Fatal(err)
	}
	return n
}
