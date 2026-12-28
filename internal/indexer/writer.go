package indexer

import (
	"log/slog"
	"net/http"
	"slices"
	"sync/atomic"
	"time"

	"github.com/cplieger/go/callgate"
	"github.com/cplieger/seadex-scout/internal/seadex"
	"github.com/cplieger/seadex-scout/internal/store"
	"github.com/cplieger/seadex-scout/internal/tagfilter"
)

const (
	// maxPersistedFieldBytes caps each feed item's string field (title,
	// GUID/info URL, journal key).
	maxPersistedFieldBytes = maxUpstreamFieldBytes
	// maxPersistedCategories caps one item's category list. The writer unions
	// at most the three Torznab ids the feed uses (TV, Anime, Movies).
	maxPersistedCategories = 8
)

// validPersistedItem reports whether one rendered feed item may be journaled:
// every string field under maxPersistedFieldBytes, the category list under
// maxPersistedCategories, and the non-negative numeric domain the render
// guarantees (toItem clamps size/seeders/leechers to >= 0; payload.TotalSize
// returns 0 on negative/overflowing sums).
func validPersistedItem(it *journalItem) bool {
	if it.Size < 0 || it.Seeders < 0 || it.Leechers < 0 || it.TvdbID < 0 {
		return false
	}
	for _, f := range []string{it.Title, it.GUID, it.InfoURL, it.InfoHash, it.DownloadVolumeFactor, it.Key, it.SonarrTitle, it.SonarrGUID} {
		if len(f) > maxPersistedFieldBytes {
			return false
		}
	}
	if len(it.Categories) > maxPersistedCategories {
		return false
	}
	for _, category := range it.Categories {
		if category <= 0 {
			return false
		}
	}
	return true
}

// snapshot is what one pass builds and the server serves: per-entry curation
// ownership and the publication identities (the two facts), the two journals
// and the harvested-title cache. The search index is a projection of the
// ownership, derived when a Snapshot is built (projectCuration).
type snapshot struct {
	// Owners is the present fact: an AniList id (ownerKey) mapped to the set
	// of releases that entry contributes.
	Owners map[string][]ownedRelease
	// Published is the past fact: every release identity the feed ever
	// recorded (the ledger).
	Published     map[string]bool
	Titles        map[string]string
	HarvestCursor string
	NyaaFeed      []journalItem
	ABFeed        []journalItem
}

// FeedWriterConfig configures NewFeedWriter.
type FeedWriterConfig struct {
	// Store, Tables and Feed are where a publish reads, writes and swaps.
	Store  *store.Store
	Tables *Tables
	Feed   *Feed
	// Now is the clock a pass journals and ages items by; nil is time.Now.
	Now func() time.Time
	Upstreams
}

// FeedWriter builds each feed pass from a SeaDex fetch (Catalogue, Rebuild) for
// the publish transaction to write. It holds no SeaDex/animap clients of its
// own - the compare cycle owns the shared fetch - and no Prowlarr clients
// either: the title harvest is its own component (harvester, see harvest.go),
// held here as a single collaborator because the catalogue pass is where it
// runs. A pass journals, forfeits and offers under its FeedInfo's Switches;
// only the harvest reads the live Indexer configuration.
type FeedWriter struct {
	log     *slog.Logger
	now     func() time.Time
	harvest *harvester
	// wire builds each harvest's upstreams from the configuration it captures.
	wire   *wiring
	store  *store.Store
	tables *Tables
	feed   *Feed
	// names are those of the last pass (namer.last).
	names atomic.Pointer[map[string]*identityNames]
}

// lastNames is the names of the last pass, nil before one.
func (w *FeedWriter) lastNames() map[string]*identityNames {
	if last := w.names.Load(); last != nil {
		return *last
	}
	return nil
}

// NewFeedWriter returns a FeedWriter for cfg. client is the HTTP client the title
// harvest queries Prowlarr with (nil disables harvesting - items then keep their
// synthesized titles) and log may be nil (falls back to slog.Default).
func NewFeedWriter(cfg *FeedWriterConfig, log *slog.Logger, client *http.Client) *FeedWriter {
	if log == nil {
		log = slog.Default()
	}
	w := &FeedWriter{
		log:    log,
		now:    cfg.Now,
		store:  cfg.Store,
		tables: cfg.Tables,
		feed:   cfg.Feed,
	}
	if w.now == nil {
		w.now = time.Now
	}
	// The harvest and its upstreams read the writer's clock through a closure
	// over w rather than a copy of the func value: w.now is a live field the
	// test suite replaces AFTER construction (the pacing/time-slice tests drive
	// a fake clock).
	now := func() time.Time { return w.now() }
	w.wire = newWiring(client, log, now, &cfg.Upstreams, callgate.Background)
	w.harvest = newHarvester(log, now, cfg.Calls)
	return w
}

// feedState is the previous pass's state as the store holds it (Tables.load).
// baseline is an empty ledger.
type feedState struct {
	owners    map[string][]ownedRelease
	published map[string]bool
	titles    map[string]string
	cursor    string
	nyaaFeed  []journalItem
	abFeed    []journalItem
	// gen is the newest feed number when the state was read.
	gen      uint64
	baseline bool
}

// warnedSet is the exclusion set splitCurationWarned builds and the carry side consumes
// as one value: keys holds the distinct tracker keys of the excluded listings
// (also the warned_excluded operator count), and ids holds every excluded
// identity signal (tracker key AND info hash), over whole release identities
// (collectWarnedIdentities).
type warnedSet struct {
	keys map[string]struct{}
	ids  map[string]struct{}
}

// retracts reports whether a carried journal item whose key the kept curation
// does not hold shares a warned identity: its key is excluded, or its stored
// info hash is warned under any tracker key.
func (ws *warnedSet) retracts(it *journalItem) bool {
	if _, bad := ws.keys[it.Key]; bad {
		return true
	}
	if it.InfoHash != "" {
		if _, bad := ws.ids[it.InfoHash]; bad {
			return true
		}
	}
	return false
}

// splitCurationWarned partitions the catalogue for the feed: it returns a copy of
// entries without every listing of a warned release identity (ids, every
// listing's), plus the warnedSet the carry side consumes.
func splitCurationWarned(entries []seadex.Entry, tags tagfilter.Filter, ids *identities) (kept []seadex.Entry, ws warnedSet) {
	var visited []bool
	ws.keys, ws.ids, visited = collectWarnedIdentities(entries, tags, ids)
	kept = make([]seadex.Entry, len(entries))
	// visited holds one mark per torrent, entry by entry.
	node := 0
	for i := range entries {
		kept[i] = entries[i]
		n := len(entries[i].Torrents)
		if unwarned, changed := filterWarnedTorrents(entries[i].Torrents, visited[node:node+n]); changed {
			kept[i].Torrents = unwarned
		}
		node += n
	}
	return kept, ws
}

// collectWarnedIdentities marks, one mark per torrent in entry order, the
// listings the operator's tag policy excludes from the feed surface and every
// listing of their release identities (ids): visited is the one decision
// which listings leave the feed, keys holds their tracker keys, and all every
// identity signal they carry (identitySignals), so a listing sharing a
// warned torrent's info hash under another or no tracker key leaves too.
func collectWarnedIdentities(entries []seadex.Entry, tags tagfilter.Filter, ids *identities) (keys, all map[string]struct{}, visited []bool) {
	keys, all = make(map[string]struct{}), make(map[string]struct{})
	visited, warned := warnedSeeds(entries, tags, ids)
	node := 0
	for i := range entries {
		ts := entries[i].Torrents
		for j := range ts {
			t := &ts[j]
			if visited[node] || warned[ids.of(journalKey(t), validInfoHash(t.InfoHash))] {
				visited[node] = true
				for _, signal := range identitySignals(t) {
					all[signal] = struct{}{}
				}
				if k := journalKey(t); k != "" {
					keys[k] = struct{}{}
				}
			}
			node++
		}
	}
	return keys, all, visited
}

// warnedSeeds marks, one mark per torrent in entry order, the listings the
// tag policy excludes from the feed surface, and returns the release
// identities they are of; a listing with no key and no hash is of none.
func warnedSeeds(entries []seadex.Entry, tags tagfilter.Filter, ids *identities) (seeds []bool, warned map[string]bool) {
	warned = make(map[string]bool)
	for i := range entries {
		ts := entries[i].Torrents
		for j := range ts {
			t := &ts[j]
			excluded := tags.Excludes(t.Tags, tagfilter.SurfaceFeed)
			seeds = append(seeds, excluded)
			if root := ids.of(journalKey(t), validInfoHash(t.InfoHash)); excluded && root != "" {
				warned[root] = true
			}
		}
	}
	return seeds, warned
}

// filterWarnedTorrents returns ts without the torrents the warned traversal
// visited (visited holds ts's node marks) and reports whether it removed any,
// leaving the shared input unmutated.
func filterWarnedTorrents(ts []seadex.Torrent, visited []bool) ([]seadex.Torrent, bool) {
	if !slices.Contains(visited, true) {
		return ts, false
	}
	unwarned := make([]seadex.Torrent, 0, len(ts))
	for j := range ts {
		if !visited[j] {
			unwarned = append(unwarned, ts[j])
		}
	}
	return unwarned, true
}
