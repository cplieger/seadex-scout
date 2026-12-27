package settings

import (
	"testing"

	"github.com/cplieger/seadex-scout/internal/store"
	"github.com/cplieger/seadex-scout/internal/store/storetest"
	"pgregory.net/rapid"
)

func TestCanonicalEncoding(t *testing.T) {
	t.Run("user.settings", func(t *testing.T) { storetest.CanonicalProperty[partRow](t, genPartRow) })
}

var genPartRow = rapid.Custom(func(t *rapid.T) partRow {
	strs := rapid.SliceOfN(rapid.String(), 0, 4)
	return partRow{
		Version: rapid.Uint64().Draw(t, "version"),
		SavedAt: store.Millis(rapid.Int64().Draw(t, "saved_at")),
		Filters: Filters{
			ExcludeTags:    rapid.MapOfN(rapid.String(), strs, 0, 3).Draw(t, "exclude_tags"),
			ArrTagsInclude: strs.Draw(t, "include"), ArrTagsExclude: strs.Draw(t, "exclude"),
			Ignore: rapid.SliceOfN(rapid.Int(), 0, 4).Draw(t, "ignore"),
		},
		Display: Display{Columns: strs.Draw(t, "columns")},
		Indexer: Indexer{ExpectedCallers: rapid.SliceOfN(rapid.Custom(func(t *rapid.T) ExpectedCaller {
			return ExpectedCaller{
				Arr: rapid.SampledFrom([]string{"sonarr", "radarr"}).Draw(t, "arr"), Route: rapid.String().Draw(t, "route"),
				KeyID: rapid.Uint64().Draw(t, "key"), RecordedAt: store.Millis(rapid.Int64().Draw(t, "at")),
			}
		}), 0, 3).Draw(t, "callers")},
	}
})
