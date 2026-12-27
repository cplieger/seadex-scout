package indexer

import (
	"testing"

	"github.com/cplieger/seadex-scout/internal/store"
	"github.com/cplieger/seadex-scout/internal/store/storetest"
	"pgregory.net/rapid"
)

func TestCanonicalEncoding(t *testing.T) {
	t.Run("feed.items", func(t *testing.T) { storetest.CanonicalProperty[itemRow](t, genItemRow) })
	t.Run("feed.owners", func(t *testing.T) { storetest.CanonicalProperty[ownersRow](t, genOwnersRow) })
	t.Run("feed.titles", func(t *testing.T) { storetest.CanonicalProperty[titleRow](t, nil) })
	t.Run("feed.harvest", func(t *testing.T) { storetest.CanonicalProperty[harvestRow](t, nil) })
	t.Run("feed.generations", func(t *testing.T) { storetest.CanonicalProperty[generationRow](t, nil) })
	t.Run("ledger.feed", func(t *testing.T) { storetest.CanonicalProperty[ledgerRow](t, nil) })
}

// numbered draws a list and numbers its elements in draw order, as a row
// built from an ordered source does.
func numbered[T any](t *rapid.T, label string, gen *rapid.Generator[T], set func(*T, int)) []T {
	xs := rapid.SliceOfN(gen, 0, 4).Draw(t, label)
	for i := range xs {
		set(&xs[i], i)
	}
	return xs
}

var genItemRow = rapid.Custom(func(t *rapid.T) itemRow {
	cat := rapid.Custom(func(t *rapid.T) categoryRow {
		return categoryRow{ID: rapid.IntRange(1000, 9999).Draw(t, "id")}
	})
	return itemRow{
		Title:      rapid.String().Draw(t, "title"),
		GUID:       rapid.String().Draw(t, "guid"),
		InfoHash:   rapid.String().Draw(t, "hash"),
		Categories: numbered(t, "categories", cat, func(c *categoryRow, i int) { c.Pos = i }),
		FirstSeen:  store.Millis(rapid.Int64().Draw(t, "first_seen")),
		PubDate:    store.Millis(rapid.Int64().Draw(t, "pub_date")),
		Size:       rapid.Int64().Draw(t, "size"),
		AniListID:  rapid.Int().Draw(t, "anilist"),
		NonFilm:    rapid.Bool().Draw(t, "non_film"),
	}
})

var genOwnersRow = rapid.Custom(func(t *rapid.T) ownersRow {
	rel := rapid.Custom(func(t *rapid.T) ownedReleaseRow {
		return ownedReleaseRow{
			Key:         rapid.String().Draw(t, "key"),
			Hash:        rapid.String().Draw(t, "hash"),
			SonarrTitle: rapid.String().Draw(t, "sonarr_title"),
			TvdbID:      rapid.Int().Draw(t, "tvdb"),
			IsBest:      rapid.Bool().Draw(t, "best"),
		}
	})
	return ownersRow{Releases: numbered(t, "releases", rel, func(r *ownedReleaseRow, i int) { r.Pos = i })}
})
