package alerting

import (
	"testing"

	"github.com/cplieger/seadex-scout/internal/store"
	"github.com/cplieger/seadex-scout/internal/store/storetest"
	"pgregory.net/rapid"
)

func TestCanonicalEncoding(t *testing.T) {
	t.Run("ledger.alerts", func(t *testing.T) { storetest.CanonicalProperty[row](t, genRow) })
}

var genRow = rapid.Custom(func(t *rapid.T) row {
	text := func(label string) string { return rapid.String().Draw(t, label) }
	return row{
		Labels: Labels{
			Class: text("class"), AniListID: text("al_id"), Arr: text("arr"), Season: text("season"),
			Finding: text("finding"), Title: text("title"), RecommendedGroup: text("group"),
			PublicTracker: text("public_tracker"), ABTracker: text("ab_tracker"), SeadexURL: text("seadex_url"),
			ArrURL: text("arr_url"), NyaaURL: text("nyaa_url"), PublicURL: text("public_url"), ABURL: text("ab_url"),
			EntryURL: text("entry_url"), SeadexTags: text("tags"), Cause: text("cause"), Order: text("order"),
		},
		AnnouncedAt: store.Millis(rapid.Int64().Draw(t, "announced")),
		ResolvedAt:  store.Millis(rapid.Int64().Draw(t, "resolved")),
		GoneAt:      store.Millis(rapid.Int64().Draw(t, "gone")),
		Forfeited:   rapid.Bool().Draw(t, "forfeited"),
	}
})
