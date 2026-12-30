package indexer

import (
	"context"
	"errors"
	"log/slog"
	"sync/atomic"
	"testing"
	"time"

	"github.com/cplieger/seadex-scout/internal/seadex"
	"github.com/cplieger/seadex-scout/internal/store"
	"github.com/cplieger/seadex-scout/internal/store/storetest"
)

var opTestPublish = store.Op{Name: "test.publish"}

// feedStore is a store with a feed served from it.
type feedStore struct {
	// told counts the writes that changed what a page shows.
	told   *atomic.Uint64
	st     *store.Store
	tables *Tables
	feed   *Feed
}

func newFeedStore(t testing.TB) *feedStore {
	t.Helper()
	return openFeedStore(t, t.TempDir())
}

func openFeedStore(t testing.TB, dir string) *feedStore {
	t.Helper()
	told := &atomic.Uint64{}
	st, err := store.Open(t.Context(), dir, store.Options{Build: "test", Told: func([]string) { told.Add(1) }})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	return &feedStore{told: told, st: st, tables: &Tables{}, feed: &Feed{}}
}

// writer is a Nyaa-and-AB feed writer over fs with the clock pinned to now.
func (fs *feedStore) writer(up UpstreamConfig, now time.Time) *FeedWriter {
	w := NewFeedWriter(&FeedWriterConfig{Store: fs.st, Tables: fs.tables, Feed: fs.feed, Upstreams: on(up)}, nil, nil)
	w.now = func() time.Time { return now }
	return w
}

// passBuilder is a writer as the publish helpers drive it.
type passBuilder interface {
	Catalogue(ctx context.Context, entries []seadex.Entry, info FeedInfo) (*Publication, error)
	liveConfig() *UpstreamConfig
}

// publish builds one pass under w's live switches and writes it in its own
// publish transaction.
func (fs *feedStore) publish(t testing.TB, w passBuilder, entries []seadex.Entry, info FeedInfo, gone Pruner) *Publication {
	t.Helper()
	info.Switches = w.liveConfig().Switches()
	p, err := w.Catalogue(t.Context(), entries, info)
	if err != nil {
		t.Fatalf("build the pass: %v", err)
	}
	if err := fs.st.Write(t.Context(), opTestPublish, func(tx *store.Tx) error { return p.Write(tx, gone) }); err != nil {
		t.Fatalf("publish: %v", err)
	}
	return p
}

// seedLedger writes the ledger rows, so the next pass is not a first boot.
func (fs *feedStore) seedLedger(t testing.TB, keys ...string) {
	t.Helper()
	storetest.Write(t, fs.st, func(tx *store.Tx) error {
		return (&Publication{published: publishedSignals(keys...), now: time.UnixMilli(1)}).writeLedger(tx, nil)
	})
}

// ledgerKeys are the ledger's identities, each with whether it is forfeited.
func (fs *feedStore) ledgerKeys(t testing.TB) map[string]bool {
	t.Helper()
	out := map[string]bool{}
	storetest.Read(t, fs.st, func(r *store.ReadTx) error {
		return store.Each(r, func(scan store.Scan) error {
			var id string
			var forfeited bool
			err := scan(&id, &forfeited)
			out[id] = forfeited
			return err
		}, "select identity, forfeited from feed_ledger")
	})
	return out
}

func (fs *feedStore) itemCount(t testing.TB) int {
	t.Helper()
	return storetest.Count(t, fs.st, "feed_items", "")
}

// goneSet is a Pruner over a fixed set of identities.
type goneSet map[string]bool

func (g goneSet) Has(id string) bool { return g[id] }

func curatedNyaa(alID int, url, hash string) seadex.Entry {
	return seadex.Entry{AniListID: alID, Torrents: []seadex.Torrent{{
		Tracker: "Nyaa", URL: url, InfoHash: hash, IsBest: true, ReleaseGroup: "G",
		Files: []seadex.File{{Name: "Show - 01 (1080p) [G].mkv", Length: 1 << 30}},
	}}}
}

var nyaaOnly = UpstreamConfig{NyaaTorznabURL: "http://prowlarr/1/api"}

func TestIdentitiesAreTheLedgerKeys(t *testing.T) {
	tor := curatedNyaa(1, "https://nyaa.si/view/1", "0123456789abcdef0123456789abcdef01234567").Torrents[0]
	got := Identities(&tor)
	want := publicationSignals(upstreamNyaa, &tor)
	if len(got) != 2 || got[0] != want[0] || got[1] != want[1] {
		t.Errorf("Identities = %q, want %q", got, want)
	}
}

func TestPublishPrunesTheLedgerByGone(t *testing.T) {
	now := time.Date(2026, 11, 1, 12, 0, 0, 0, time.UTC)
	listed := curatedNyaa(1, "https://nyaa.si/view/1", "0123456789abcdef0123456789abcdef01234567")
	listedIDs := Identities(&listed.Torrents[0])
	const goneKey = "nyaa:9"

	t.Run("a full check deletes exactly the gone keys", func(t *testing.T) {
		fs := newFeedStore(t)
		fs.seedLedger(t, append([]string{goneKey}, listedIDs...)...)
		gone := goneSet{goneKey: true}
		fs.publish(t, fs.writer(nyaaOnly, now), []seadex.Entry{listed}, FeedInfo{}, gone)
		got := fs.ledgerKeys(t)
		if _, ok := got[goneKey]; ok {
			t.Errorf("ledger keeps %q, which Gone reports", goneKey)
		}
		for _, id := range listedIDs {
			if _, ok := got[id]; !ok {
				t.Errorf("ledger lost %q, a listed release's key", id)
			}
		}
	})

	t.Run("a full check with no Gone prunes nothing", func(t *testing.T) {
		fs := newFeedStore(t)
		fs.seedLedger(t, goneKey)
		fs.publish(t, fs.writer(nyaaOnly, now), []seadex.Entry{listed}, FeedInfo{}, nil)
		if _, ok := fs.ledgerKeys(t)[goneKey]; !ok {
			t.Errorf("ledger lost %q with no Gone", goneKey)
		}
	})
}

func TestPublishSwapsAfterCommit(t *testing.T) {
	now := time.Date(2026, 11, 1, 12, 0, 0, 0, time.UTC)
	fs := newFeedStore(t)
	fs.seedLedger(t, "nyaa:seed")
	w := fs.writer(nyaaOnly, now)
	p, err := w.Catalogue(t.Context(), []seadex.Entry{curatedNyaa(1, "https://nyaa.si/view/1", "")}, FeedInfo{Switches: nyaaOnly.Switches()})
	if err != nil {
		t.Fatal(err)
	}
	refused := fs.st.Write(t.Context(), opTestPublish, func(tx *store.Tx) error {
		if err := p.Write(tx, nil); err != nil {
			return err
		}
		return errors.New("refuse the commit")
	})
	if refused == nil {
		t.Fatal("the refused publish committed")
	}
	if fs.feed.Current() != nil {
		t.Errorf("a rolled-back publish swapped generation %d in", fs.feed.Current().Generation())
	}
	fs.publish(t, w, []seadex.Entry{curatedNyaa(1, "https://nyaa.si/view/1", "")}, FeedInfo{}, nil)
	if fs.feed.Current() == nil || fs.itemCount(t) != 1 {
		t.Errorf("after a committed publish: serving %v, %d items stored; want a snapshot and one item", fs.feed.Current(), fs.itemCount(t))
	}
}

// TestAnUnchangedPassKeepsTheFeedNumber: the served feed's number and the
// open pages' lists move only with the items and the owners.
func TestAnUnchangedPassKeepsTheFeedNumber(t *testing.T) {
	now := time.Date(2026, 11, 1, 12, 0, 0, 0, time.UTC)
	fs := newFeedStore(t)
	fs.seedLedger(t, "nyaa:seed")
	entries := []seadex.Entry{curatedNyaa(1, "https://nyaa.si/view/1", "")}
	fs.publish(t, fs.writer(nyaaOnly, now), entries, FeedInfo{}, nil)
	gen, rev := fs.feed.Current().Generation(), fs.told.Load()
	if gen == 0 || rev == 0 {
		t.Fatalf("the first publish is feed %d at rev %d, want both above 0", gen, rev)
	}
	fs.publish(t, fs.writer(nyaaOnly, now.Add(time.Hour)), entries, FeedInfo{}, nil)
	if got, at := fs.feed.Current().Generation(), fs.told.Load(); got != gen || at != rev {
		t.Errorf("after the same pass again: feed %d at rev %d, want still %d at %d", got, at, gen, rev)
	}
	fs.publish(t, fs.writer(nyaaOnly, now.Add(2*time.Hour)), nil, FeedInfo{}, nil)
	if got, at := fs.feed.Current().Generation(), fs.told.Load(); got != gen+1 || at <= rev {
		t.Errorf("after an entry left: feed %d at rev %d, want %d above rev %d", got, at, gen+1, rev)
	}
}

// TestFirstBootServesOnlyThePlaceholder pins the baseline: an empty
// ledger forfeits every current release, stores no item and serves only the
// bootstrap placeholder.
func TestFirstBootServesOnlyThePlaceholder(t *testing.T) {
	now := time.Date(2026, 11, 1, 12, 0, 0, 0, time.UTC)
	fs := newFeedStore(t)
	entries := []seadex.Entry{
		curatedNyaa(1, "https://nyaa.si/view/1", "0123456789abcdef0123456789abcdef01234567"),
		curatedNyaa(2, "https://nyaa.si/view/2", ""),
	}
	fs.publish(t, fs.writer(nyaaOnly, now), entries, FeedInfo{}, nil)

	t.Run("every current release is forfeited", func(t *testing.T) {
		ledger := fs.ledgerKeys(t)
		for i := range entries {
			for _, id := range Identities(&entries[i].Torrents[0]) {
				if !ledger[id] {
					t.Errorf("ledger = %v; want %q forfeited", ledger, id)
				}
			}
		}
	})
	t.Run("no item is stored", func(t *testing.T) {
		if n := fs.itemCount(t); n != 0 {
			t.Errorf("feed_items holds %d rows, want 0", n)
		}
	})
	t.Run("only the placeholder is served", func(t *testing.T) {
		srv := emptyRSSUpstream(t)
		ix := New(&Config{
			Keys:      envKey("k"),
			Feed:      fs.feed,
			Upstreams: on(UpstreamConfig{NyaaTorznabURL: srv.URL + "/1/api", ProwlarrAPIKey: "pk"}),
		}, slog.New(slog.DiscardHandler), srv.Client())
		feed := serveFeed(t, ix, "/nyaa", "")
		if len(feed.Items) != 1 || feed.Items[0].GUID != bootstrapGUID {
			t.Errorf("served %+v, want the bootstrap placeholder alone", feed.Items)
		}
	})
	t.Run("the next pass journals only new curation", func(t *testing.T) {
		next := append(entries, curatedNyaa(3, "https://nyaa.si/view/3", ""))
		fs.publish(t, fs.writer(nyaaOnly, now.Add(time.Hour)), next, FeedInfo{}, nil)
		if n := fs.itemCount(t); n != 1 {
			t.Errorf("feed_items holds %d rows after one new release, want 1", n)
		}
	})
}

func TestRelistedReleaseIsJournaledOnce(t *testing.T) {
	first := time.Date(2026, 11, 1, 12, 0, 0, 0, time.UTC)
	relisted := curatedNyaa(1, "https://nyaa.si/view/1", "0123456789abcdef0123456789abcdef01234567")
	other := curatedNyaa(2, "https://nyaa.si/view/2", "1123456789abcdef0123456789abcdef01234567")
	relistedIDs := Identities(&relisted.Torrents[0])
	fs := newFeedStore(t)
	fs.seedLedger(t, "nyaa:seed")
	fs.publish(t, fs.writer(nyaaOnly, first), []seadex.Entry{relisted, other}, FeedInfo{}, nil)
	delisted := goneSet{relistedIDs[0]: true, relistedIDs[1]: true}
	fs.publish(t, fs.writer(nyaaOnly, first.Add(time.Hour)), []seadex.Entry{other}, FeedInfo{}, delisted)
	for _, id := range relistedIDs {
		if _, ok := fs.ledgerKeys(t)[id]; ok {
			t.Fatalf("the full check kept %q, which Gone reports", id)
		}
	}
	fs.publish(t, fs.writer(nyaaOnly, first.Add(2*time.Hour)), []seadex.Entry{relisted, other}, FeedInfo{}, nil)

	served := fs.feed.Current().snap.NyaaFeed
	byKey := map[string][]journalItem{}
	for _, it := range served {
		byKey[it.Key] = append(byKey[it.Key], it)
	}
	if n := len(byKey["nyaa:1"]); n != 1 {
		t.Fatalf("served %d items under the relisted key, want 1", n)
	}
	if it := byKey["nyaa:1"][0]; !it.FirstSeen.Equal(first) || it.GUID != "https://nyaa.si/view/1" {
		t.Errorf("relisted item FirstSeen %v GUID %q, want the carried %v and %q", it.FirstSeen, it.GUID, first, "https://nyaa.si/view/1")
	}
	if stored := fs.itemCount(t); stored != len(served) {
		t.Errorf("feed_items holds %d rows, the served snapshot %d items", stored, len(served))
	}
	for _, id := range relistedIDs {
		if _, ok := fs.ledgerKeys(t)[id]; !ok {
			t.Errorf("the ledger did not take back %q", id)
		}
	}
}

// TestPublicationRedoOverANewerFeed pins the publish's rebuild rule: a pass
// built before another write committed a new feed generation is no longer
// fresh, and its Redo, built over the feed the transaction holds, keeps the
// release the newer write journaled.
func TestPublicationRedoOverANewerFeed(t *testing.T) {
	now := time.Date(2026, 11, 1, 12, 0, 0, 0, time.UTC)
	fs := newFeedStore(t)
	fs.seedLedger(t, "nyaa:seed")
	w := fs.writer(nyaaOnly, now)
	one := curatedNyaa(1, "https://nyaa.si/view/1", "")
	two := curatedNyaa(2, "https://nyaa.si/view/2", "")
	info := FeedInfo{Switches: nyaaOnly.Switches()}
	stale, err := w.Catalogue(t.Context(), []seadex.Entry{one, two}, info)
	if err != nil {
		t.Fatal(err)
	}
	fs.publish(t, w, []seadex.Entry{one}, FeedInfo{}, nil)
	firstSeen := fs.feed.Current().snap.NyaaFeed[0].FirstSeen

	err = fs.st.Write(t.Context(), opTestPublish, func(tx *store.Tx) error {
		r := tx.Read()
		fresh, err := stale.Fresh(r, info.Switches)
		if err != nil {
			return err
		}
		if fresh {
			t.Error("Fresh = true over a feed a later write replaced")
		}
		redone, err := stale.Redo(t.Context(), r, info)
		if err != nil {
			return err
		}
		if fresh, err := redone.Fresh(r, info.Switches); err != nil || !fresh {
			t.Errorf("the redone pass: Fresh = %v, %v; want true over the feed it was built from", fresh, err)
		}
		return redone.Write(tx, nil)
	})
	if err != nil {
		t.Fatal(err)
	}
	byKey := map[string]journalItem{}
	for _, it := range fs.feed.Current().snap.NyaaFeed {
		byKey[it.Key] = it
	}
	if it, ok := byKey["nyaa:1"]; !ok || !it.FirstSeen.Equal(firstSeen) {
		t.Errorf("after the redo nyaa:1 = %+v, %v; want it kept with its first-seen time %v", it, ok, firstSeen)
	}
	if _, ok := byKey["nyaa:2"]; !ok {
		t.Error("the redo lost nyaa:2, which its own entries list")
	}
}

// TestRedoUnderOtherSwitchesKeepsTheHarvest: a pass is not Fresh under other
// switches than its own. Its Redo journals under those, asks Prowlarr nothing
// and keeps the title and the rotation position the pass harvested.
func TestRedoUnderOtherSwitchesKeepsTheHarvest(t *testing.T) {
	mock, srv := newHarvestMock(func(int) string {
		return torznabBody(torznabItem("Show S01E01 1080p BluRay [G]", "https://nyaa.si/view/1"))
	})
	defer srv.Close()
	fs := newFeedStore(t)
	fs.seedLedger(t, "nyaa:seed")
	up := UpstreamConfig{NyaaTorznabURL: srv.URL}
	w := NewFeedWriter(&FeedWriterConfig{Store: fs.st, Tables: fs.tables, Feed: fs.feed, Upstreams: on(up)}, nil, srv.Client())
	other := curatedNyaa(2, "https://animebytes.tv/torrents.php?id=7&torrentid=70", "")
	other.Torrents[0].Tracker = "AB"
	info := FeedInfo{Switches: up.Switches(), Entry: func(int) EntryInfo { return EntryInfo{Title: "Show", Season: 1, SeasonKnown: true} }}
	built, err := w.Catalogue(t.Context(), []seadex.Entry{curatedNyaa(1, "https://nyaa.si/view/1", ""), other}, info)
	if err != nil {
		t.Fatal(err)
	}
	title, cursor := built.snap.Titles["nyaa:1"], built.snap.HarvestCursor
	if title == "" || cursor == "" || len(built.snap.ABFeed) != 0 {
		t.Fatalf("the pass harvested %q up to %q and journaled %d AnimeBytes items, want a title, a position and none", title, cursor, len(built.snap.ABFeed))
	}

	saved := info
	saved.Switches.AB, saved.Switches.Passkey = true, true
	storetest.Read(t, fs.st, func(r *store.ReadTx) error {
		for on, want := range map[Switches]bool{info.Switches: true, saved.Switches: false} {
			if fresh, err := built.Fresh(r, on); err != nil || fresh != want {
				t.Errorf("Fresh under %+v = %v, %v; want %v", on, fresh, err, want)
			}
		}
		redone, err := built.Redo(t.Context(), r, saved)
		if err != nil {
			return err
		}
		if got := redone.snap; got.Titles["nyaa:1"] != title || got.HarvestCursor != cursor || len(got.ABFeed) != 1 {
			t.Errorf("the redone pass holds the title %q, the position %q and %d AnimeBytes items, want %q, %q and 1",
				got.Titles["nyaa:1"], got.HarvestCursor, len(got.ABFeed), title, cursor)
		}
		return nil
	})
	if n := mock.calls(); n != 1 {
		t.Errorf("Prowlarr was asked %d times, want the pass's one query", n)
	}
}

// TestFeedInfoTagsDecideThePass pins that the exclude tags a pass is built
// under are the ones its FeedInfo carries.
func TestFeedInfoTagsDecideThePass(t *testing.T) {
	now := time.Date(2026, 11, 1, 12, 0, 0, 0, time.UTC)
	broken := curatedNyaa(1, "https://nyaa.si/view/1", "")
	broken.Torrents[0].Tags = []string{"Broken"}
	for _, tc := range []struct {
		info   FeedInfo
		name   string
		served bool
	}{
		{name: "no tags", served: true},
		{name: "broken excluded on the feed", info: excluding(FeedInfo{})},
	} {
		t.Run(tc.name, func(t *testing.T) {
			fs := newFeedStore(t)
			fs.seedLedger(t, "nyaa:seed")
			fs.publish(t, fs.writer(nyaaOnly, now), []seadex.Entry{broken}, tc.info, nil)
			if got := len(fs.feed.Current().snap.NyaaFeed) == 1; got != tc.served {
				t.Errorf("served the Broken release: %t, want %t", got, tc.served)
			}
		})
	}
}
