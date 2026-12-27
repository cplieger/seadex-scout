package overrides_test

import (
	"errors"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/cplieger/seadex-scout/internal/mapping"
	"github.com/cplieger/seadex-scout/internal/overrides"
)

// FuzzOverridesImport imports arbitrary bytes into one store: a refused
// file writes nothing and answers only the package's refusals, one over a
// budget answers that budget's error, and an accepted one leaves exactly
// the file's records, which the export reads back as the same set.
func FuzzOverridesImport(f *testing.F) {
	f.Add([]byte(`[`+bebop+`,`+haruhi+`,`+akira+`]`), true)
	f.Add([]byte(`[`+haruhi2+`]`), false)
	f.Add([]byte(`[{"anilist_id":7,"imdb_ids":["tt1"]},`+akira+`]`), true)
	f.Add([]byte(`[{"anilist_id":11,"tmdb_movies":[1],"TMDB_MOVIES":[2]}]`), true)
	f.Add([]byte(`[]`), true)
	f.Add([]byte(`{"anilist_id":1}`), false)
	f.Add([]byte(`[1,]`), false)
	f.Add([]byte(array(overrides.MaxFileRecords+1, film)), true)
	f.Add([]byte(`[`+strings.Repeat(" ", overrides.MaxFileBytes)+`]`), true)
	fx := openOverrides(f)
	f.Fuzz(func(t *testing.T, data []byte, replace bool) {
		before := fx.snapshot(t)
		_, err := fx.importFile(t, string(data), replace, t0)
		if len(data) > overrides.MaxFileBytes && !errors.Is(err, overrides.ErrTooLarge) {
			t.Fatalf("Import of %d bytes = %v, want ErrTooLarge", len(data), err)
		}
		if err != nil {
			if !errors.Is(err, overrides.ErrInvalid) && !errors.Is(err, overrides.ErrTooLarge) {
				t.Fatalf("Import = %v, want a refusal of the file", err)
			}
			if after := fx.snapshot(t); !reflect.DeepEqual(after, before) {
				t.Fatalf("a refused import wrote: %+v, want %+v", after, before)
			}
			return
		}
		p, err := overrides.Parse(data)
		if err != nil || len(p.Refused) > 0 {
			t.Fatalf("Import accepted a file Parse refuses: %v, %+v", err, p.Refused)
		}
		stored := map[int]mapping.Record{}
		for _, o := range fx.snapshot(t).list {
			stored[o.Record.AniListID] = o.Record
		}
		for _, rec := range p.Records {
			if !reflect.DeepEqual(stored[rec.AniListID], rec) {
				t.Fatalf("override %d = %+v, want the file's %+v", rec.AniListID, stored[rec.AniListID], rec)
			}
		}
		if replace && len(stored) != len(p.Records) {
			t.Fatalf("a replacing import left %d overrides, want the file's %d", len(stored), len(p.Records))
		}
		back, err := overrides.Parse(fx.export(t))
		if err != nil || len(back.Refused) > 0 || len(back.Records) != len(stored) {
			t.Fatalf("the export does not read back: %v, %d refused, %d of %d records", err, len(back.Refused), len(back.Records), len(stored))
		}
		if !slices.IsSortedFunc(back.Records, func(a, b mapping.Record) int { return a.AniListID - b.AniListID }) {
			t.Fatal("the export is not by AniList id")
		}
		for _, rec := range back.Records {
			if !reflect.DeepEqual(stored[rec.AniListID], rec) {
				t.Fatalf("exported override %d = %+v, want the stored %+v", rec.AniListID, rec, stored[rec.AniListID])
			}
		}
	})
}
