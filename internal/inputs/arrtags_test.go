package inputs_test

import (
	"slices"
	"testing"

	"github.com/cplieger/bolttable"
	"github.com/cplieger/seadex-scout/internal/library"
	"github.com/cplieger/seadex-scout/internal/store"
)

func TestArrTags(t *testing.T) {
	f := openStore(t)
	tagsOf := func(t *testing.T) []string {
		t.Helper()
		var tags []string
		f.read(t, func(r *bolttable.ReadTx) error {
			meta, _, err := f.in.LibraryMetaOf(r, library.ArrSonarr)
			tags = meta.Tags
			return err
		})
		return tags
	}
	t.Run("a tag list needs a stored library", func(t *testing.T) {
		err := f.st.Write(t.Context(), opTest, func(tx *store.Tx) error {
			return f.in.ReplaceArrTags(tx, library.ArrSonarr, []string{"anime"})
		})
		if err == nil {
			t.Error("ReplaceArrTags with no meta row = nil, want an error")
		}
	})
	f.write(t, func(tx *store.Tx) error {
		if err := f.in.ReplaceLibrary(tx, library.ArrSonarr, []library.Item{sonarrItem()}); err != nil {
			return err
		}
		return f.in.ReplaceArrTags(tx, library.ArrSonarr, []string{"anime", "keep"})
	})
	t.Run("the list reads back on the meta row", func(t *testing.T) {
		if got := tagsOf(t); !slices.Equal(got, []string{"anime", "keep"}) {
			t.Errorf("tags = %v", got)
		}
	})
	t.Run("a new library keeps the stored list", func(t *testing.T) {
		f.write(t, func(tx *store.Tx) error { return f.in.ReplaceLibrary(tx, library.ArrSonarr, nil) })
		if got := tagsOf(t); !slices.Equal(got, []string{"anime", "keep"}) {
			t.Errorf("tags = %v, want the list kept", got)
		}
	})
	t.Run("an empty list replaces it", func(t *testing.T) {
		f.write(t, func(tx *store.Tx) error { return f.in.ReplaceArrTags(tx, library.ArrSonarr, []string{}) })
		if got := tagsOf(t); len(got) != 0 {
			t.Errorf("tags = %v, want none", got)
		}
	})
}
