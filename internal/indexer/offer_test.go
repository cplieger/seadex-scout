package indexer

import (
	"errors"
	"testing"
	"time"

	"github.com/cplieger/seadex-scout/internal/library"
	"github.com/cplieger/seadex-scout/internal/seadex"
	"github.com/cplieger/seadex-scout/internal/store"
	"github.com/cplieger/seadex-scout/internal/store/storetest"
)

// offering is fs's feed_offers row of the release key for arr.
func (fs *feedStore) offering(t testing.TB, key, arr string) (releaseOffer, bool) {
	t.Helper()
	var got releaseOffer
	var found bool
	storetest.Read(t, fs.st, func(r *store.ReadTx) (err error) {
		got, found, err = store.One(r, func(scan store.Scan) (o releaseOffer, err error) {
			return o, scan(&o.Title, &o.Withheld, &o.Category)
		}, "select title, withheld, category from feed_offers where item = ? and arr = ?", key, arr)
		return err
	})
	return got, found
}

// TestOffersKeepWhatACopyNames: a feed pass writes an offering per arr for
// every release it decides, and deletes the offerings of a release it no
// longer decides unless a stored copy names it, which keeps the last one.
func TestOffersKeepWhatACopyNames(t *testing.T) {
	now := time.Date(2026, 11, 1, 12, 0, 0, 0, time.UTC)
	fs := newFeedStore(t)
	storetest.Write(t, fs.st, func(tx *store.Tx) error {
		_, copyErr := tx.Exec("insert into copies (al_id, arr, item, body) values (2, 'sonarr', 1, '{}')")
		_, itemErr := tx.Exec("insert into copy_items (item, al_id, arr) values ('nyaa:2', 2, 'sonarr')")
		return errors.Join(copyErr, itemErr)
	})
	w := fs.writer(nyaaOnly, now)
	one, two, three := curatedNyaa(1, "https://nyaa.si/view/1", ""), curatedNyaa(2, "https://nyaa.si/view/2", ""), curatedNyaa(3, "https://nyaa.si/view/3", "")
	fs.publish(t, w, []seadex.Entry{one, two, three}, FeedInfo{}, nil)
	first := map[string]releaseOffer{}
	for _, key := range []string{"nyaa:1", "nyaa:2", "nyaa:3"} {
		for _, arr := range []string{library.ArrSonarr, library.ArrRadarr} {
			got, found := fs.offering(t, key, arr)
			if !found || got.Title == "" || got.Category != catAnime {
				t.Fatalf("%s for %s = %+v found %v, want a series offering", key, arr, got, found)
			}
			first[key+" "+arr] = got
		}
	}
	fs.publish(t, w, []seadex.Entry{one}, FeedInfo{}, nil)
	for _, tc := range []struct {
		name  string
		key   string
		found bool
	}{
		{name: "a release the pass decided", key: "nyaa:1", found: true},
		{name: "a release a copy names keeps its last offering", key: "nyaa:2", found: true},
		{name: "a release nothing names is deleted", key: "nyaa:3"},
		{name: "a release no pass decided has none", key: "nyaa:4"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			for _, arr := range []string{library.ArrSonarr, library.ArrRadarr} {
				got, found := fs.offering(t, tc.key, arr)
				if found != tc.found || (found && got != first[tc.key+" "+arr]) {
					t.Errorf("%s: offering %+v found %v, want %+v found %v", arr, got, found, first[tc.key+" "+arr], tc.found)
				}
			}
		})
	}
}

// TestJournaledOffer pins what a journaled release offers a copy: the twin's
// title and category to Sonarr when the item has one, else the withhold code
// the item stores for Sonarr, else the item's own title and first category;
// Radarr always gets the item's own title.
func TestJournaledOffer(t *testing.T) {
	twinned := &journalItem{Title: "Show 01", SonarrTitle: "Show S01E01", Categories: []int{catMovies}}
	plain := &journalItem{Title: "Film", Categories: []int{catMovies, catAnime}}
	coded := &journalItem{SonarrWithheld: WithheldNoMapping, Title: "Lone film", Categories: []int{catMovies}}
	cases := []struct {
		name   string
		it     *journalItem
		want   releaseOffer
		sonarr bool
	}{
		{name: "a Sonarr copy of an item with a twin", it: twinned, sonarr: true, want: releaseOffer{Title: "Show S01E01", Category: catAnime}},
		{name: "a Radarr copy of an item with a twin", it: twinned, want: releaseOffer{Title: "Show 01", Category: catMovies}},
		{name: "a Sonarr copy of an item with no twin and no code", it: plain, sonarr: true, want: releaseOffer{Title: "Film", Category: catMovies}},
		{name: "a Sonarr copy of an item storing a code", it: coded, sonarr: true, want: releaseOffer{Withheld: WithheldNoMapping}},
		{name: "a Radarr copy of an item storing a Sonarr code", it: coded, want: releaseOffer{Title: "Lone film", Category: catMovies}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := journaledOffer(tc.it, tc.sonarr); got != tc.want {
				t.Errorf("journaledOffer = %+v, want %+v", got, tc.want)
			}
		})
	}
}

// TestSearchOfferRendersTheJournalsOccurrence: a release the journal does
// not hold is offered from the occurrence the journal would render, so an
// occurrence with no title of its own (no files, no group) is passed over.
func TestSearchOfferRendersTheJournalsOccurrence(t *testing.T) {
	now := time.Date(2026, 11, 1, 12, 0, 0, 0, time.UTC)
	const url = "https://nyaa.si/view/9"
	bare := seadex.Entry{AniListID: 1, Torrents: []seadex.Torrent{{Tracker: "Nyaa", URL: url, IsBest: true}}}
	titled := curatedNyaa(2, url, "")
	want := synthesizeTitle(&titled.Torrents[0], &EntryInfo{}, true)
	if want == "" || synthesizeTitle(&bare.Torrents[0], &EntryInfo{}, true) != "" {
		t.Fatalf("fixture: titled renders %q, bare must render none", want)
	}
	fs := newFeedStore(t)
	fs.publish(t, fs.writer(nyaaOnly, now), []seadex.Entry{bare, titled}, FeedInfo{}, nil)
	for _, arr := range []string{library.ArrSonarr, library.ArrRadarr} {
		got, found := fs.offering(t, "nyaa:9", arr)
		if !found || got.Title != want || got.Withheld != "" {
			t.Errorf("%s: offering %+v found %v, want title %q", arr, got, found, want)
		}
	}
}
