package store_test

import (
	"testing"
	"time"

	"github.com/cplieger/seadex-scout/internal/store"
)

// TestShutOut: a start knows that nobody could sign in before it, and later ones since when
// somebody can again. One that never had that trouble knows of none.
func TestShutOut(t *testing.T) {
	dir, now := t.TempDir(), time.Date(2027, 1, 1, 12, 0, 0, 0, time.UTC)
	var st *store.Store
	start := func() {
		t.Helper()
		if st != nil {
			if err := st.Close(); err != nil {
				t.Fatal(err)
			}
		}
		var err error
		if st, err = store.Open(t.Context(), dir, store.Options{Now: func() time.Time { return now }}); err != nil {
			t.Fatal(err)
		}
	}
	defer func() { _ = st.Close() }()
	note := func(is bool) {
		t.Helper()
		if err := st.NoteShutOut(t.Context(), is); err != nil {
			t.Fatal(err)
		}
	}
	want := func(when string, is bool, ended time.Time) {
		t.Helper()
		if got, at := st.ShutOut(); got != is || !at.Equal(ended) {
			t.Errorf("%s: nobody can sign in: %t, and somebody again since %v; want %t and %v", when, got, at, is, ended)
		}
	}
	start()
	want("a new store", false, time.Time{})
	note(false)
	start()
	want("a start after none", false, time.Time{})
	note(true)
	now = now.Add(time.Hour)
	start()
	want("the start after it", true, time.Time{})
	note(false)
	ended := now
	now = now.Add(time.Hour)
	start()
	note(false)
	want("a later start", false, ended)
}
