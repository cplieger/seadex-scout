package indexer

import (
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/cplieger/bolttable"
	"github.com/cplieger/seadex-scout/internal/library"
	"github.com/cplieger/seadex-scout/internal/seadex"
	"github.com/cplieger/seadex-scout/internal/store"
)

// offering is fs's feed_offers row of the release key for arr.
func (fs *feedStore) offering(t testing.TB, key, arr string) (ReleaseOffer, bool) {
	t.Helper()
	var got ReleaseOffer
	var found bool
	err := fs.st.View(t.Context(), func(r *bolttable.ReadTx) (err error) {
		got, found, err = fs.tables.Offering(r, key, arr)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	return got, found
}

// TestJournaledOffer pins what a journaled release offers a copy: the twin's
// title and category to Sonarr when the item has one, else the withhold code
// the item stores for Sonarr, else the item's own title and first category;
// Radarr always gets the item's own title.
func TestJournaledOffer(t *testing.T) {
	twinned := &journalItem{Title: "Show 01", SonarrTitle: "Show S01E01", Categories: []int{catMovies}}
	plain := &journalItem{Title: "Film", Categories: []int{catMovies, catAnime}}
	coded := &journalItem{SonarrWithheld: WithheldNotEntryAlone, Title: "Pack", Categories: []int{catAnime}}
	cases := []struct {
		name   string
		it     *journalItem
		want   ReleaseOffer
		sonarr bool
	}{
		{name: "a Sonarr copy of an item with a twin", it: twinned, sonarr: true, want: ReleaseOffer{Title: "Show S01E01", Category: twinCategory}},
		{name: "a Radarr copy of an item with a twin", it: twinned, want: ReleaseOffer{Title: "Show 01", Category: catMovies}},
		{name: "a Sonarr copy of an item with no twin and no code", it: plain, sonarr: true, want: ReleaseOffer{Title: "Film", Category: catMovies}},
		{name: "a Sonarr copy of an item storing a code", it: coded, sonarr: true, want: ReleaseOffer{Withheld: WithheldNotEntryAlone}},
		{name: "a Radarr copy of an item storing a Sonarr code", it: coded, want: ReleaseOffer{Title: "Pack", Category: catAnime}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := journaledOffer(tc.it, tc.sonarr); got != tc.want {
				t.Errorf("journaledOffer = %+v, want %+v", got, tc.want)
			}
		})
	}
}

// openNamingStore is a feed store whose stored copies name exactly the feed
// item keys in named.
func openNamingStore(t *testing.T, named ...string) *feedStore {
	t.Helper()
	s, err := store.NewSchema()
	if err != nil {
		t.Fatal(err)
	}
	tables, err := Declare(s)
	if err != nil {
		t.Fatal(err)
	}
	tables.KeepNamed(func(_ *bolttable.ReadTx, key []byte) (bool, error) {
		return slices.Contains(named, string(key)), nil
	})
	st, err := store.Open(filepath.Join(t.TempDir(), "seadex-scout.db"), s, store.Options{Build: "test"})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	return &feedStore{st: st, tables: tables, feed: &Feed{}}
}

// TestOffersKeepWhatACopyNames: a feed pass writes an offering per arr for
// every release it decides, and deletes the offerings of a release it no
// longer decides unless a stored copy names it, which keeps the last one.
func TestOffersKeepWhatACopyNames(t *testing.T) {
	now := time.Date(2026, 11, 1, 12, 0, 0, 0, time.UTC)
	fs := openNamingStore(t, "nyaa:2")
	w := fs.writer(nyaaOnly, now)
	one, two, three := curatedNyaa(1, "https://nyaa.si/view/1", ""), curatedNyaa(2, "https://nyaa.si/view/2", ""), curatedNyaa(3, "https://nyaa.si/view/3", "")
	fs.publish(t, w, []seadex.Entry{one, two, three}, FeedInfo{}, nil)
	first := map[string]ReleaseOffer{}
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

// TestSearchOfferRendersTheJournalsOccurrence: a release the journal does
// not hold is offered from the occurrence the journal would render, so an
// occurrence with no title of its own (no files, no group) is passed over.
func TestSearchOfferRendersTheJournalsOccurrence(t *testing.T) {
	now := time.Date(2026, 11, 1, 12, 0, 0, 0, time.UTC)
	const url = "https://nyaa.si/view/9"
	bare := seadex.Entry{AniListID: 1, Torrents: []seadex.Torrent{{Tracker: "Nyaa", URL: url, IsBest: true}}}
	titled := curatedNyaa(2, url, "")
	want := synthesizeTitle(&titled.Torrents[0], &EntryInfo{})
	if want == "" || synthesizeTitle(&bare.Torrents[0], &EntryInfo{}) != "" {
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
