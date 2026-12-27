package indexer

import (
	"path/filepath"
	"testing"

	"github.com/cplieger/bolttable"
	"github.com/cplieger/seadex-scout/internal/store"
)

// TestGrabItem pins the join: a grabbed history record names a
// feed item when its guid is the item's (or Sonarr's twin's) and it came
// through this feed, whose RSS item links the SeaDex entry page as its
// comments, which the arr records as nzbInfoUrl; with no guid, the entry
// page and the served title name the item.
func TestGrabItem(t *testing.T) {
	const guid = "https://nyaa.si/view/1"
	key := trackerKeyFromURL(guid)
	if key == "" {
		t.Fatalf("no tracker key for %s", guid)
	}
	entry := entryURL(154587)
	fs := openFeedStore(t, filepath.Join(t.TempDir(), "feed.db"))
	err := fs.st.Write(t.Context(), opTestPublish, func(tx *store.Tx) error {
		return fs.tables.items.Put(tx.Tx, []byte(key), &itemRow{
			Title: "[Group] Show - 01", GUID: guid, InfoURL: entry, SonarrTitle: "[Group] Show S01E01", SonarrGUID: twinGUID(guid),
		})
	})
	if err != nil {
		t.Fatal(err)
	}
	cases := []struct {
		name string
		g    Grabbed
		want string
	}{
		{name: "the feed's RSS item taken by Radarr", g: Grabbed{GUID: guid, InfoURL: entry}, want: key},
		{name: "the feed's RSS item taken by Sonarr", g: Grabbed{GUID: guid, InfoURL: entry, Sonarr: true}, want: key},
		{name: "the same torrent through another indexer", g: Grabbed{GUID: guid, InfoURL: guid}},
		{name: "the same torrent with no info URL", g: Grabbed{GUID: guid}},
		{name: "the Sonarr twin", g: Grabbed{GUID: twinGUID(guid), InfoURL: guid, Sonarr: true}, want: key},
		{name: "the Sonarr twin's guid on Radarr", g: Grabbed{GUID: twinGUID(guid), InfoURL: guid}},
		{name: "a torrent the feed holds no item for", g: Grabbed{GUID: "https://nyaa.si/view/2", InfoURL: entry}},
		{name: "a guid that is no tracker link", g: Grabbed{GUID: "abc", InfoURL: entry}},
		{name: "no guid, the entry page and the served title", g: Grabbed{InfoURL: entry, Title: "[Group] Show - 01"}, want: key},
		{name: "no guid, the entry page and Sonarr's title", g: Grabbed{InfoURL: entry, Title: "[Group] Show S01E01", Sonarr: true}, want: key},
		{name: "no guid, Sonarr's title on Radarr", g: Grabbed{InfoURL: entry, Title: "[Group] Show S01E01"}},
		{name: "no guid, another title", g: Grabbed{InfoURL: entry, Title: "[Other] Show - 01"}},
		{name: "no guid and no info URL", g: Grabbed{Title: "[Group] Show - 01"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var got string
			err := fs.st.View(t.Context(), func(r *bolttable.ReadTx) (err error) {
				got, err = fs.tables.GrabItem(r, &tc.g)
				return err
			})
			if err != nil || got != tc.want {
				t.Errorf("GrabItem(%+v) = %q, %v; want %q", tc.g, got, err, tc.want)
			}
		})
	}
}
