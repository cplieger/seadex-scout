package inputs

import (
	"fmt"
	"time"

	"github.com/cplieger/bolttable"
	"github.com/cplieger/seadex-scout/internal/seadex"
	"github.com/cplieger/seadex-scout/internal/store"
)

// CatalogueMeta describes the stored catalogue as a whole.
type CatalogueMeta struct {
	// FetchedAt is the time of the fetch that last changed the catalogue.
	FetchedAt   time.Time
	Entries     int
	Pages       int
	TagsDropped int
}

// Catalogue reads every stored SeaDex entry, ascending by AniList id.
func (t *Tables) Catalogue(r *bolttable.ReadTx) ([]seadex.Entry, error) {
	var out []seadex.Entry
	err := t.catalogue.Scan(r, bolttable.Range{}, func(id uint64, row *catalogueRow) (bool, error) {
		out = append(out, row.entry(idOf(id)))
		return true, nil
	})
	return out, err
}

// CatalogueEntry reads one stored SeaDex entry; found is false when the
// catalogue does not list aniListID.
func (t *Tables) CatalogueEntry(r *bolttable.ReadTx, aniListID int) (e seadex.Entry, found bool, err error) {
	if aniListID < 1 {
		return seadex.Entry{}, false, nil
	}
	row, found, err := t.catalogue.Get(r, keyOf(aniListID))
	if err != nil || !found {
		return seadex.Entry{}, false, err
	}
	return row.entry(aniListID), true, nil
}

// CatalogueMetaOf reads the catalogue's meta row; found is false before the
// first full check stored one.
func (t *Tables) CatalogueMetaOf(r *bolttable.ReadTx) (meta CatalogueMeta, found bool, err error) {
	row, found, err := t.catalogueMeta.Get(r, metaKey)
	if err != nil || !found {
		return CatalogueMeta{}, false, err
	}
	return CatalogueMeta{FetchedAt: timeOf(row.FetchedAt), Entries: row.Entries, Pages: row.Pages, TagsDropped: row.TagsDropped}, true, nil
}

// ReplaceCatalogue stores a complete catalogue: entries absent from it are
// deleted, and the meta row records its count and pages with the fetch time,
// which changes only when a row did.
func (t *Tables) ReplaceCatalogue(tx *store.Tx, entries []seadex.Entry, pages int, fetchedAt time.Time) error {
	changed, err := t.putEntries(tx, entries)
	if err != nil {
		return err
	}
	keep := make(map[uint64]bool, len(entries))
	for i := range entries {
		keep[keyOf(entries[i].AniListID)] = true
	}
	deleted, err := deleteAbsent(tx, t.catalogue, &bolttable.Range{}, func(id uint64) bool { return keep[id] })
	if err != nil {
		return err
	}
	old, found, err := t.catalogueMeta.Get(tx.Read(), metaKey)
	if err != nil {
		return err
	}
	meta := catalogueMetaRow{FetchedAt: old.FetchedAt, Entries: len(keep), Pages: pages, TagsDropped: old.TagsDropped}
	if changed || deleted || !found {
		meta.FetchedAt = millisOf(fetchedAt)
	}
	return t.catalogueMeta.Put(tx.Tx, metaKey, &meta)
}

// PutEntries stores entries from a partial fetch (the quick check's window)
// and deletes nothing; changed reports whether a stored row changed.
func (t *Tables) PutEntries(tx *store.Tx, entries []seadex.Entry) (changed bool, err error) {
	return t.putEntries(tx, entries)
}

func (t *Tables) putEntries(tx *store.Tx, entries []seadex.Entry) (bool, error) {
	var changed bool
	for i := range entries {
		e := &entries[i]
		if e.AniListID <= 0 {
			return false, fmt.Errorf("inputs: catalogue entry with AniList id %d", e.AniListID)
		}
		row := catalogueRowOf(e)
		c, err := put(tx, t.catalogue, keyOf(e.AniListID), &row)
		if err != nil {
			return false, err
		}
		changed = changed || c
	}
	return changed, nil
}

func catalogueRowOf(e *seadex.Entry) catalogueRow {
	row := catalogueRow{Notes: e.Notes, TheoreticalBest: e.TheoreticalBest, Incomplete: e.Incomplete}
	for i, tr := range e.Torrents {
		tw := torrentRow{
			ReleaseGroup: tr.ReleaseGroup, Tracker: tr.Tracker, InfoHash: tr.InfoHash, URL: tr.URL,
			Tags: tr.Tags, Pos: i, IsBest: tr.IsBest, DualAudio: tr.DualAudio,
		}
		for j, f := range tr.Files {
			tw.Files = append(tw.Files, fileRow{Name: f.Name, Length: f.Length, Pos: j})
		}
		row.Torrents = append(row.Torrents, tw)
	}
	return row
}

func (row *catalogueRow) entry(id int) seadex.Entry {
	e := seadex.Entry{AniListID: id, Notes: row.Notes, TheoreticalBest: row.TheoreticalBest, Incomplete: row.Incomplete}
	for i := range row.Torrents {
		tw := &row.Torrents[i]
		tr := seadex.Torrent{
			ReleaseGroup: tw.ReleaseGroup, Tracker: tw.Tracker, InfoHash: tw.InfoHash, URL: tw.URL,
			Tags: tw.Tags, IsBest: tw.IsBest, DualAudio: tw.DualAudio,
		}
		for _, f := range tw.Files {
			tr.Files = append(tr.Files, seadex.File{Name: f.Name, Length: f.Length})
		}
		e.Torrents = append(e.Torrents, tr)
	}
	return e
}
