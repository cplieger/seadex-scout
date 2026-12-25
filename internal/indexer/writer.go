package indexer

import (
	"log/slog"
	"net/http"
	"slices"
	"time"

	"github.com/cplieger/bolttable/v2"
	"github.com/cplieger/seadex-scout/internal/seadex"
	"github.com/cplieger/seadex-scout/internal/tagfilter"
)

const (
	// maxPersistedFieldBytes caps each text of a feed item: SeaDex's data is
	// other people's, and the XML of a feed can make a long text far longer.
	maxPersistedFieldBytes = maxUpstreamFieldBytes
	// maxPersistedCategories is more categories than an item can have.
	maxPersistedCategories = 8
)

// validPersistedItem reports whether one feed item respects the limits of what
// a feed takes from outside: each scalar string field at most
// maxPersistedFieldBytes, at most maxPersistedCategories categories, each
// positive, and no negative Size, Seeders, Leechers or TvdbID.
func validPersistedItem(it *journalItem) bool {
	if it.Size < 0 || it.Seeders < 0 || it.Leechers < 0 || it.TvdbID < 0 {
		return false
	}
	for _, f := range []string{it.Title, it.GUID, it.InfoURL, it.DownloadURL, it.InfoHash, it.DownloadVolumeFactor, it.Key, it.SonarrTitle, it.SonarrGUID} {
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

// FeedWriterConfig configures NewFeedWriter.
type FeedWriterConfig struct {
	DB     *bolttable.DB
	Memory *Memory
	// Server serves what the writer saves; nil for none.
	Server *Indexer
	// TagFilter is the tags of SeaDex whose releases stay out of the feed.
	TagFilter tagfilter.Filter
	UpstreamConfig
}

// FeedWriter works the feed out anew from a whole reading of SeaDex.
type FeedWriter struct {
	log    *slog.Logger
	now    func() time.Time
	db     *bolttable.DB
	memory *Memory
	asker  asker
	cache  *served
	tags   tagfilter.Filter
	// memo is the ownership's checks of the last pass (ownershipMemo).
	memo ownershipMemo
	// enablement is which trackers are in use, and AnimeBytes' passkey.
	enablement UpstreamConfig
	// reads is the read budget of each of a pass's two title units, its
	// ownership and its journal (passReadBudget).
	reads readBudget
}

// NewFeedWriter returns a FeedWriter for cfg. client is the HTTP client
// Prowlarr is asked with (nil asks nothing) and log may be nil (falls back to
// slog.Default).
func NewFeedWriter(cfg *FeedWriterConfig, log *slog.Logger, client *http.Client) *FeedWriter {
	if log == nil {
		log = slog.Default()
	}
	w := &FeedWriter{
		log: log, now: time.Now, db: cfg.DB, memory: cfg.Memory, tags: cfg.TagFilter,
		enablement: cfg.enablementOnly(), reads: passReadBudget,
		asker: asker{log: log, upstreams: wireUpstreams(client, log, cfg.UpstreamConfig)},
	}
	if cfg.Server != nil {
		w.cache = cfg.Server.cache
	}
	return w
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
