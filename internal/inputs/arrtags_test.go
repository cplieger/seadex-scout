package inputs_test

import (
	"slices"
	"testing"

	"github.com/cplieger/seadex-scout/internal/library"
	"github.com/cplieger/seadex-scout/internal/store"
)

func TestArrTags(t *testing.T) {
	f := openStore(t)
	tagsOf := func(t *testing.T) (labels []string, found bool) {
		t.Helper()
		f.read(t, func(r *store.ReadTx) (err error) {
			labels, found, err = f.in.LibraryTags(r, library.ArrSonarr)
			return err
		})
		return labels, found
	}
	t.Run("a walk with no tag list is told from no walk", func(t *testing.T) {
		if _, found := tagsOf(t); found {
			t.Error("LibraryTags found a list before any walk")
		}
		f.write(t, func(tx *store.Tx) error {
			_, err := f.in.ReplaceLibrary(tx, library.ArrSonarr, []library.Item{sonarrItem()})
			return err
		})
		if got, found := tagsOf(t); !found || len(got) != 0 {
			t.Errorf("LibraryTags = %v, %t, want an empty list, found", got, found)
		}
	})
	t.Run("the list reads back", func(t *testing.T) {
		f.write(t, func(tx *store.Tx) error {
			return f.in.ReplaceArrTags(tx, library.ArrSonarr, []string{"anime", "keep"})
		})
		if got, _ := tagsOf(t); !slices.Equal(got, []string{"anime", "keep"}) {
			t.Errorf("tags = %v", got)
		}
	})
	t.Run("a new library keeps the stored list", func(t *testing.T) {
		f.write(t, func(tx *store.Tx) error { _, err := f.in.ReplaceLibrary(tx, library.ArrSonarr, nil); return err })
		if got, _ := tagsOf(t); !slices.Equal(got, []string{"anime", "keep"}) {
			t.Errorf("tags = %v, want the list kept", got)
		}
	})
	t.Run("an empty list replaces it", func(t *testing.T) {
		f.write(t, func(tx *store.Tx) error { return f.in.ReplaceArrTags(tx, library.ArrSonarr, []string{}) })
		if got, _ := tagsOf(t); len(got) != 0 {
			t.Errorf("tags = %v, want none", got)
		}
	})
}
