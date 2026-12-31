package inputs

import (
	"time"

	"github.com/cplieger/seadex-scout/internal/seadex"
	"github.com/cplieger/seadex-scout/internal/store"
)

var catalogueTopics = []string{store.TopicEntry}

// Catalogue reads every stored SeaDex entry, ascending by AniList id.
func (*Tables) Catalogue(r *store.ReadTx) ([]seadex.Entry, error) {
	return store.All(r, store.Body[seadex.Entry], "select body from catalogue order by al_id")
}

// CatalogueEntry reads one stored SeaDex entry; found is false when the
// catalogue does not list aniListID.
func (*Tables) CatalogueEntry(r *store.ReadTx, aniListID int) (e seadex.Entry, found bool, err error) {
	return store.One(r, store.Body[seadex.Entry], "select body from catalogue where al_id = ?", aniListID)
}

// CatalogueFetchedAt is the time of the fetch that last changed the
// catalogue, zero before the first full check stored one.
func (*Tables) CatalogueFetchedAt(r *store.ReadTx) (time.Time, error) {
	at, err := store.Value[store.Millis](r, "select fetched_at from catalogue_fetch")
	return at.TimeOrZero(), err
}

// CatalogueCoveredAt is until when the catalogue holds each change of SeaDex.
func (*Tables) CatalogueCoveredAt(r *store.ReadTx) (time.Time, error) {
	at, err := store.Value[store.Millis](r, "select covered_at from meta")
	return at.TimeOrZero(), err
}

// CoverCatalogue sets CatalogueCoveredAt.
func (*Tables) CoverCatalogue(tx *store.Tx, at time.Time) error {
	_, err := tx.Exec("update meta set covered_at = ?", store.MillisOf(at))
	return err
}

// ReplaceCatalogue stores a complete catalogue, which covers all until fetchedAt:
// entries absent from it are deleted, and its fetch time changes only when a row did.
func (t *Tables) ReplaceCatalogue(tx *store.Tx, entries []seadex.Entry, fetchedAt time.Time) error {
	changed, err := t.PutEntries(tx, entries)
	if err != nil {
		return err
	}
	ids := make([]int, len(entries))
	for i := range entries {
		ids[i] = entries[i].AniListID
	}
	deleted, err := deleteAbsent(tx, catalogueTopics, "delete from catalogue where al_id not in (select value from json_each(?))", ids)
	if err != nil {
		return err
	}
	_, err = tx.ExecFor([]string{store.TopicUpstream}, "update catalogue_fetch set fetched_at = ? where fetched_at = 0 or ?",
		store.MillisOrZero(fetchedAt), changed || deleted)
	if err != nil {
		return err
	}
	return t.CoverCatalogue(tx, fetchedAt)
}

// PutEntries stores entries from a partial fetch (the quick check's window)
// and deletes nothing; changed reports whether a stored row changed.
func (*Tables) PutEntries(tx *store.Tx, entries []seadex.Entry) (changed bool, err error) {
	for i := range entries {
		n, err := tx.ExecFor(catalogueTopics, `insert into catalogue (al_id, body) values (?, ?)
			on conflict (al_id) do update set body = excluded.body where body <> excluded.body`,
			entries[i].AniListID, store.JSON(&entries[i]))
		if err != nil {
			return false, err
		}
		changed = changed || n > 0
	}
	return changed, nil
}
