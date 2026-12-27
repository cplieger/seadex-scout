package main

import (
	"fmt"
	"maps"
	"slices"
	"time"

	"github.com/cplieger/animap/mapread"
	"github.com/cplieger/bolttable"
	"github.com/cplieger/seadex-scout/internal/indexer"
	"github.com/cplieger/seadex-scout/internal/library"
	"github.com/cplieger/seadex-scout/internal/seadex"
	"github.com/cplieger/seadex-scout/internal/view"
)

// The release groups of the library fixture: SeaDex lists bestGroup as each
// entry's best, and otherGroup is a release it does not list.
const (
	bestGroup  = "Best"
	otherGroup = "Other"
)

// fixtureCopy is one arr item of the library fixture and the AniList entry
// animap routes it to. Series have AniList ids below movieIDBase, movies at
// or above it.
type fixtureCopy struct {
	Group string
	Size  int64
	ID    int
}

const movieIDBase = 1000

func (c fixtureCopy) arr() string {
	if c.ID >= movieIDBase {
		return library.ArrRadarr
	}
	return library.ArrSonarr
}

func (c fixtureCopy) key() view.Key { return view.Key{Arr: c.arr(), AniListID: c.ID} }

func (c fixtureCopy) title() string {
	if c.arr() == library.ArrRadarr {
		return fmt.Sprintf("Movie %d", c.ID)
	}
	return fmt.Sprintf("Series %d", c.ID)
}

func (c fixtureCopy) file() fakeFile {
	return fakeFile{
		Path:  fmt.Sprintf("%s - 01 [%s].mkv", c.title(), c.Group),
		Group: c.Group, Episodes: []int{1}, Season: 1, Size: c.Size,
	}
}

// fixtureEntry is the SeaDex entry of AniList id: one Nyaa best of
// bestGroup with one file of size bytes.
func fixtureEntry(id int, size int64) seadex.Entry {
	c := fixtureCopy{ID: id, Group: bestGroup, Size: size}
	return seadex.Entry{AniListID: id, Torrents: []seadex.Torrent{{
		Tracker: "Nyaa", URL: fmt.Sprintf("https://nyaa.si/view/%d", id), IsBest: true,
		ReleaseGroup: bestGroup, Files: []seadex.File{{Name: c.file().Path, Length: size}},
	}}}
}

// fixtureDocument is the animap document routing every id: a series id to
// TVDB series id*100, a movie id to TMDB movie id*10, each a one-episode
// AniDB anime of the same id.
func fixtureDocument(ids []int) *mapread.Document {
	doc := &mapread.Document{}
	for _, id := range ids {
		a := mapread.Anime{AniDBID: id, Last: mapread.Last{Regular: 1}}
		run := mapread.Run{Kind: mapread.Regular, Start: 1, End: 1}
		if id >= movieIDBase {
			run.TMDBMovies = []int{id * 10}
		} else {
			a.TVDBID = id * 100
		}
		a.Episodes = []mapread.Run{run}
		doc.Anime = append(doc.Anime, a)
		doc.Entries = append(doc.Entries, mapread.Entry{AniListID: id, Parts: []mapread.Part{{AniDBID: id, Kind: mapread.Regular}}})
	}
	return doc
}

// siblingID is the AniList entry siblingDocument routes onto series 1
// beside entry 1, so two copies name one Sonarr series.
const siblingID = 5

// siblingDocument is doc with siblingID routed, as its own AniDB anime, to
// series 1's TVDB series and episode.
func siblingDocument(doc *mapread.Document) *mapread.Document {
	doc.Anime = append(doc.Anime, mapread.Anime{
		AniDBID: siblingID, TVDBID: 100, Last: mapread.Last{Regular: 1},
		Episodes: []mapread.Run{{Kind: mapread.Regular, Start: 1, End: 1}},
	})
	doc.Entries = append(doc.Entries, mapread.Entry{AniListID: siblingID, Parts: []mapread.Part{{AniDBID: siblingID, Kind: mapread.Regular}}})
	slices.SortFunc(doc.Anime, func(a, b mapread.Anime) int { return a.AniDBID - b.AniDBID })
	slices.SortFunc(doc.Entries, func(a, b mapread.Entry) int { return a.AniListID - b.AniListID })
	return doc
}

// specialID is the AniList entry specialDocument places on series 2's
// special S00E01, so the feed offers its release to Sonarr as a twin while
// series 2 is stored and the best holds the entry alone.
const specialID = 6

// specialDocument is doc with specialID routed, as its own AniDB anime, to
// series 2's S00E01.
func specialDocument(doc *mapread.Document) *mapread.Document {
	doc.Anime = append(doc.Anime, mapread.Anime{
		AniDBID: specialID, TVDBID: 200, Last: mapread.Last{Regular: 1},
		Episodes: []mapread.Run{{Kind: mapread.Regular, Start: 1, End: 1, TVDB: &[]mapread.Target{{Season: 0, Episode: 1}}}},
	})
	doc.Entries = append(doc.Entries, mapread.Entry{AniListID: specialID, Parts: []mapread.Part{{AniDBID: specialID, Kind: mapread.Regular}}})
	slices.SortFunc(doc.Anime, func(a, b mapread.Anime) int { return a.AniDBID - b.AniDBID })
	slices.SortFunc(doc.Entries, func(a, b mapread.Entry) int { return a.AniListID - b.AniListID })
	return doc
}

// routedTo is every AniList id a siblingDocument and a specialDocument
// route arr's item to.
func routedTo(arr string, item int) []int {
	switch {
	case arr == library.ArrSonarr && item == 1:
		return []int{1, siblingID}
	case arr == library.ArrSonarr && item == 2:
		return []int{2, specialID}
	}
	return []int{item}
}

// hasCopy reports whether arr's item, as setLibraryWith serves it with the
// special, gives entry id a copy when SeaDex lists the routed ids listed:
// those listed, or with none listed all of them, not_on_seadex. Series 2's
// regular episode is its own entry's in any case, and its special's entry
// has a copy only while listed.
func hasCopy(arr string, item, id int, listed []int) bool {
	if arr == library.ArrSonarr && item == 2 {
		return id != specialID || slices.Contains(listed, id)
	}
	return len(listed) == 0 || slices.Contains(listed, id)
}

// itemOf is the arr item a siblingDocument and a specialDocument route copy
// k's entry to.
func itemOf(k view.Key) int {
	switch k {
	case view.Key{Arr: library.ArrSonarr, AniListID: siblingID}:
		return 1
	case view.Key{Arr: library.ArrSonarr, AniListID: specialID}:
		return 2
	}
	return k.AniListID
}

// setLibrary serves copies as the arrs' lists. An item of an arr that
// copies does not name is not listed.
func (u *upstreamFakes) setLibrary(copies []fixtureCopy) { u.setLibraryWith(copies, false) }

// setLibraryWith is setLibrary with series 2, when listed and special is
// set, also holding its S00E01 in the copy's group and size.
func (u *upstreamFakes) setLibraryWith(copies []fixtureCopy, special bool) {
	var series []fakeSeries
	var movies []fakeMovie
	for _, c := range copies {
		f := c.file()
		if c.arr() == library.ArrRadarr {
			movies = append(movies, fakeMovie{File: &f, Title: c.title(), ID: c.ID, TMDBID: c.ID * 10})
			continue
		}
		files := []fakeFile{f}
		if special && c.ID == 2 {
			files = append(files, fakeFile{
				Path: fmt.Sprintf("%s - S00E01 [%s].mkv", c.title(), c.Group), Group: c.Group, Episodes: []int{1}, Season: 0, Size: c.Size,
			})
		}
		series = append(series, fakeSeries{Title: c.title(), Files: files, ID: c.ID, TVDBID: c.ID * 100})
	}
	u.setSeries(series...)
	u.setMovies(movies...)
}

// libraryFixture is what the fakes serve: the copies the arrs list, and the
// SeaDex entries with the size of each entry's best.
type libraryFixture struct {
	copies  []fixtureCopy
	entries map[int]int64
}

// serve points up at f: the arrs list f.copies, SeaDex lists f.entries
// updated at updated, and animap routes every id either names.
func (f *libraryFixture) serve(t harnessT, up *upstreamFakes, updated time.Time) {
	t.Helper()
	ids := map[int]bool{}
	for _, c := range f.copies {
		ids[c.ID] = true
	}
	var entries []seadex.Entry
	for _, id := range slices.Sorted(maps.Keys(f.entries)) {
		ids[id] = true
		entries = append(entries, fixtureEntry(id, f.entries[id]))
	}
	up.setCatalogue(updated, entries...)
	up.setMapping(t, fixtureDocument(slices.Sorted(maps.Keys(ids))))
	up.setLibrary(f.copies)
}

// setEntries serves one fixtureEntry per id of sizes, each updated at its
// time in updated.
func (u *upstreamFakes) setEntries(sizes map[int]int64, updated map[int]time.Time) {
	u.setSplitEntries(sizes, updated, nil)
}

// setSplitEntries is setEntries with the best of each id in split carrying
// a second episode file of the same total size. For an entry whose map
// states a Sonarr run, that file fails the twin rule's one-entry gate.
func (u *upstreamFakes) setSplitEntries(sizes map[int]int64, updated map[int]time.Time, split map[int]bool) {
	u.setTaggedEntries(sizes, updated, split, nil)
}

// setTaggedEntries is setSplitEntries with the best of each id in broken
// tagged Broken.
func (u *upstreamFakes) setTaggedEntries(sizes map[int]int64, updated map[int]time.Time, split, broken map[int]bool) {
	u.mu.Lock()
	defer u.mu.Unlock()
	u.catalogue = u.catalogue[:0]
	for _, id := range slices.Sorted(maps.Keys(sizes)) {
		e := fixtureEntry(id, sizes[id])
		if broken[id] {
			e.Torrents[0].Tags = []string{"Broken"}
		}
		if split[id] {
			c := fixtureCopy{ID: id, Group: bestGroup}
			e.Torrents[0].Files[0].Length--
			e.Torrents[0].Files = append(e.Torrents[0].Files, seadex.File{Name: fmt.Sprintf("%s - 02 [%s].mkv", c.title(), bestGroup), Length: 1})
		}
		u.catalogue = append(u.catalogue, fakeRecord{entry: e, updated: pbTime(updated[id])})
	}
}

// copies reads every copy row.
func (p *passHarness) copies(t harnessT) map[view.Key]view.Copy {
	t.Helper()
	out := map[view.Key]view.Copy{}
	err := p.c.db.db.View(t.Context(), func(r *bolttable.ReadTx) error {
		return p.deps.schema.view.Each(r, func(k view.Key, c *view.Copy) bool {
			out[k] = *c
			return true
		})
	})
	if err != nil {
		t.Fatalf("reading the view: %v", err)
	}
	return out
}

// libraryItems reads arr's stored library items by arr id.
func (p *passHarness) libraryItems(t harnessT, arr string) map[int]library.Item {
	t.Helper()
	out := map[int]library.Item{}
	err := p.c.db.db.View(t.Context(), func(r *bolttable.ReadTx) error {
		items, err := p.deps.schema.inputs.Library(r, arr)
		for i := range items {
			out[items[i].ArrID] = items[i]
		}
		return err
	})
	if err != nil {
		t.Fatalf("reading %s's library: %v", arr, err)
	}
	return out
}

// catalogueKeys is the feed item key of every release the stored catalogue
// lists: the keys a feed pass, which folds the whole stored catalogue,
// decides.
func (p *passHarness) catalogueKeys(t harnessT) map[string]bool {
	t.Helper()
	out := map[string]bool{}
	err := p.c.db.db.View(t.Context(), func(r *bolttable.ReadTx) error {
		entries, err := p.deps.schema.inputs.Catalogue(r)
		for i := range entries {
			for j := range entries[i].Torrents {
				if key := indexer.ItemKey(&entries[i].Torrents[j]); key != "" {
					out[key] = true
				}
			}
		}
		return err
	})
	if err != nil {
		t.Fatalf("reading the catalogue: %v", err)
	}
	return out
}

// rev is the store's change-log head.
func (p *passHarness) rev(t harnessT) uint64 {
	t.Helper()
	var rev uint64
	err := p.c.db.db.View(t.Context(), func(r *bolttable.ReadTx) (err error) { rev, err = r.Rev(); return err })
	if err != nil {
		t.Fatal(err)
	}
	return rev
}

// changesSince returns the subjects of every change after rev, one slice
// per revision.
func (p *passHarness) changesSince(t harnessT, rev uint64) [][]bolttable.Subject {
	t.Helper()
	var out [][]bolttable.Subject
	err := p.c.db.db.View(t.Context(), func(r *bolttable.ReadTx) error {
		page, err := r.Since(rev, 1000)
		if err != nil {
			return err
		}
		for _, c := range page.Changes {
			out = append(out, slices.Clone(c.Subjects))
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return out
}
