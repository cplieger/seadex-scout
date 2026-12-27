package inputs

import (
	"bytes"
	"encoding/json"
	"fmt"
	"slices"

	"github.com/cplieger/bolttable"
	"github.com/cplieger/seadex-scout/internal/library"
	"github.com/cplieger/seadex-scout/internal/store"
)

// LibraryMeta is an arr's library as a whole: its item count, and its tag
// labels as the last walk that read them returned them.
type LibraryMeta struct {
	Tags  []string
	Items int
}

func validArr(arr string) error {
	if arr == "" || len(arr) > 255 {
		return fmt.Errorf("inputs: arr name %q is empty or over 255 bytes", arr)
	}
	return nil
}

func arrRange(arr string) bolttable.Range {
	return bolttable.Range{Prefix: append(arrPrefix(nil, arr), arr...)}
}

// Library reads arr's stored items, ascending by arr item id.
func (t *Tables) Library(r *bolttable.ReadTx, arr string) ([]library.Item, error) {
	if err := validArr(arr); err != nil {
		return nil, err
	}
	var out []library.Item
	err := t.library.Scan(r, arrRange(arr), func(k itemKey, row *libraryRow) (bool, error) {
		out = append(out, row.item(idOf(k.ID)))
		return true, nil
	})
	return out, err
}

// LibraryMetaOf reads arr's meta row; found is false before a walk of arr
// was stored.
func (t *Tables) LibraryMetaOf(r *bolttable.ReadTx, arr string) (meta LibraryMeta, found bool, err error) {
	if verr := validArr(arr); verr != nil {
		return LibraryMeta{}, false, verr
	}
	row, found, err := t.libraryMeta.Get(r, []byte(arr))
	if err != nil || !found {
		return LibraryMeta{}, false, err
	}
	return LibraryMeta(row), true, nil
}

// ReplaceLibrary stores arr's whole list as returned: its items absent from
// items are deleted. Every item's Arr must be arr.
func (t *Tables) ReplaceLibrary(tx *store.Tx, arr string, items []library.Item) error {
	if err := validArr(arr); err != nil {
		return err
	}
	keep := make(map[uint64]bool, len(items))
	for i := range items {
		it := &items[i]
		if it.Arr != arr || it.ArrID <= 0 {
			return fmt.Errorf("inputs: %s library holds item %s/%d", arr, it.Arr, it.ArrID)
		}
		row := libraryRowOf(it)
		if err := t.library.Put(tx.Tx, itemKey{Arr: arr, ID: keyOf(it.ArrID)}, &row); err != nil {
			return err
		}
		keep[keyOf(it.ArrID)] = true
	}
	if _, err := deleteAbsent(tx, t.library, new(arrRange(arr)), func(k itemKey) bool { return keep[k.ID] }); err != nil {
		return err
	}
	old, _, err := t.libraryMeta.Get(tx.Read(), []byte(arr))
	if err != nil {
		return err
	}
	return t.libraryMeta.Put(tx.Tx, []byte(arr), &libraryMetaRow{Items: len(keep), Tags: old.Tags})
}

// ReplaceArrTags stores labels as arr's tag list on its meta row, which
// ReplaceLibrary must have written.
func (t *Tables) ReplaceArrTags(tx *store.Tx, arr string, labels []string) error {
	if err := validArr(arr); err != nil {
		return err
	}
	row, found, err := t.libraryMeta.Get(tx.Read(), []byte(arr))
	if err != nil {
		return err
	}
	if !found {
		return fmt.Errorf("inputs: %s tag list with no stored library", arr)
	}
	row.Tags = slices.Clone(labels)
	return t.libraryMeta.Put(tx.Tx, []byte(arr), &row)
}

// LibraryItem reads arr's stored item id; found is false when none is stored.
func (t *Tables) LibraryItem(r *bolttable.ReadTx, arr string, id int) (it library.Item, found bool, err error) {
	if verr := validArr(arr); verr != nil {
		return library.Item{}, false, verr
	}
	row, found, err := t.library.Get(r, itemKey{Arr: arr, ID: keyOf(id)})
	if err != nil || !found {
		return library.Item{}, false, err
	}
	return row.item(id), true, nil
}

// PutLibraryItem stores it as its arr's item, keeping the arr's other items.
func (t *Tables) PutLibraryItem(tx *store.Tx, it *library.Item) error {
	if err := validArr(it.Arr); err != nil {
		return err
	}
	if it.ArrID <= 0 {
		return fmt.Errorf("inputs: %s item id %d is not positive", it.Arr, it.ArrID)
	}
	k := itemKey{Arr: it.Arr, ID: keyOf(it.ArrID)}
	_, existed, err := t.library.Get(tx.Read(), k)
	if err != nil {
		return err
	}
	row := libraryRowOf(it)
	if err := t.library.Put(tx.Tx, k, &row); err != nil {
		return err
	}
	if existed {
		return nil
	}
	return t.addItems(tx, it.Arr, 1)
}

// DeleteLibraryItem deletes arr's stored item id, keeping the arr's other
// items; it reports whether one was stored.
func (t *Tables) DeleteLibraryItem(tx *store.Tx, arr string, id int) (bool, error) {
	if err := validArr(arr); err != nil {
		return false, err
	}
	deleted, err := t.library.Delete(tx.Tx, itemKey{Arr: arr, ID: keyOf(id)})
	if err != nil || !deleted {
		return false, err
	}
	return true, t.addItems(tx, arr, -1)
}

// addItems moves arr's meta row's item count by n.
func (t *Tables) addItems(tx *store.Tx, arr string, n int) error {
	row, _, err := t.libraryMeta.Get(tx.Read(), []byte(arr))
	if err != nil {
		return err
	}
	row.Items = max(row.Items+n, 0)
	return t.libraryMeta.Put(tx.Tx, []byte(arr), &row)
}

// SameItem reports whether a and b store as the same library row.
func SameItem(a, b *library.Item) bool {
	ra, rb := libraryRowOf(a), libraryRowOf(b)
	ra.Canonicalize()
	rb.Canonicalize()
	ja, erra := json.Marshal(&ra)
	jb, errb := json.Marshal(&rb)
	return erra == nil && errb == nil && bytes.Equal(ja, jb)
}

func libraryRowOf(it *library.Item) libraryRow {
	row := libraryRow{
		SeasonGroups: it.SeasonGroups, SeasonRevisions: it.SeasonRevisions, SeasonEpisodes: it.SeasonEpisodes,
		FileBytes: it.FileBytes, Revisions: it.Revisions,
		Arr: it.Arr, Title: it.Title, ArrURL: it.ArrURL, AltTitles: it.AltTitles, AniListIDs: it.AniListIDs,
		Groups: it.Groups, Current: it.Current, TvdbID: it.TvdbID, TmdbID: it.TmdbID, Year: it.Year,
		HasFile: it.HasFile, Failed: it.Failed, SpecialsFileUnknown: it.SpecialsFileUnknown,
		EpisodeTVDB:         it.EpisodeTVDB,
		EpisodeTVDBKnown:    it.EpisodeTVDB != nil,
		AniListIDsKnown:     it.AniListIDs != nil,
		SeasonEpisodesKnown: it.SeasonEpisodes != nil,
		SpecialsKnown:       it.Specials != nil,
		ListedKnown:         it.Listed != nil,
	}
	if it.Order != nil {
		row.Order, row.HasOrder = *it.Order, true
	}
	if len(it.Specials) > 0 {
		row.Specials = make(map[int]listedRow, len(it.Specials))
		for n, e := range it.Specials {
			row.Specials[n] = listedRow(e)
		}
	}
	if len(it.Listed) > 0 {
		row.Listed = make(map[int]map[int]listedRow, len(it.Listed))
		for s, eps := range it.Listed {
			m := make(map[int]listedRow, len(eps))
			for n, e := range eps {
				m[n] = listedRow(e)
			}
			row.Listed[s] = m
		}
	}
	return row
}

func (row *libraryRow) item(id int) library.Item {
	it := library.Item{
		SeasonGroups: row.SeasonGroups, SeasonRevisions: row.SeasonRevisions, FileBytes: row.FileBytes,
		Revisions: row.Revisions, SeasonEpisodes: row.SeasonEpisodes,
		Arr: row.Arr, Title: row.Title, ArrURL: row.ArrURL, AltTitles: row.AltTitles, AniListIDs: row.AniListIDs,
		Groups: row.Groups, Current: row.Current, ArrID: id, TvdbID: row.TvdbID, TmdbID: row.TmdbID, Year: row.Year,
		HasFile: row.HasFile, Failed: row.Failed, SpecialsFileUnknown: row.SpecialsFileUnknown,
		EpisodeTVDB: row.EpisodeTVDB,
	}
	if row.EpisodeTVDBKnown && it.EpisodeTVDB == nil {
		it.EpisodeTVDB = map[int]map[int]int{}
	}
	if row.HasOrder {
		o := row.Order
		it.Order = &o
	}
	if row.AniListIDsKnown && it.AniListIDs == nil {
		it.AniListIDs = []int{}
	}
	if row.SeasonEpisodesKnown && it.SeasonEpisodes == nil {
		it.SeasonEpisodes = map[int]map[int]library.Episode{}
	}
	if row.SpecialsKnown {
		it.Specials = listedEpisodes(row.Specials)
	}
	if row.ListedKnown {
		it.Listed = make(map[int]map[int]library.ListedEpisode, len(row.Listed))
		for s, eps := range row.Listed {
			var m map[int]library.ListedEpisode
			if eps != nil {
				m = listedEpisodes(eps)
			}
			it.Listed[s] = m
		}
	}
	return it
}

// listedEpisodes is eps as items hold them, never nil.
func listedEpisodes(eps map[int]listedRow) map[int]library.ListedEpisode {
	m := make(map[int]library.ListedEpisode, len(eps))
	for n, e := range eps {
		m[n] = library.ListedEpisode(e)
	}
	return m
}
