package indexer

import (
	"log/slog"
	"net/http"
	"sync"
	"time"

	"github.com/cplieger/go/callgate"
	"github.com/cplieger/seadex-scout/internal/seadex"
	"github.com/cplieger/seadex-scout/internal/store"
	"github.com/cplieger/seadex-scout/internal/tagfilter"
)

const (
	// maxPersistedFieldBytes caps each feed item's string field (title,
	// GUID/info/download URL, journal key).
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

// snapshot is what one pass builds and the server serves: per-entry curation
// ownership and the publication identities (the two facts), the two journals
// and the harvested-title cache. The search index is a projection of the
// ownership, derived when a Snapshot is built (projectCuration).
type snapshot struct {
	// Owners is the present fact: an AniList id (ownerKey) mapped to the set
	// of releases that entry contributes.
	Owners map[string][]ownedRelease
	// Published is the past fact: every release identity the feed ever
	// recorded (ledger.feed).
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
	UpstreamConfig
}

// FeedWriter builds each feed pass from a SeaDex fetch (Catalogue, Rebuild) for
// the publish transaction to write. It holds no SeaDex/animap clients of its
// own - the compare cycle owns the shared fetch - and no Prowlarr clients
// either: the title harvest is its own component (harvester, see harvest.go),
// held here as a single collaborator because the catalogue pass is where it
// runs.
type FeedWriter struct {
	log     *slog.Logger
	now     func() time.Time
	harvest *harvester
	// enablement is the operator's per-tracker input, held whole rather than flattened
	// into derived booleans, mirroring Indexer.enablement: enabled(scope) is the
	// package's one home for the scope-to-config dispatch (see
	// UpstreamConfig.torznabURL), so the writer evaluates the same expression the
	// server's gates do and a third tracker stays one case.
	enablement UpstreamConfig
	store      *store.Store
	tables     *Tables
	feed       *Feed
	// packWarned holds the journal keys whose uncorrected pack disagreement has
	// WARNed in this process (packDisagreementReporter).
	packWarned keySet
}

// NewFeedWriter returns a FeedWriter for cfg. client is the HTTP client the title
// harvest queries Prowlarr with (nil disables harvesting - items then keep their
// synthesized titles) and log may be nil (falls back to slog.Default).
func NewFeedWriter(cfg *FeedWriterConfig, log *slog.Logger, client *http.Client) *FeedWriter {
	if log == nil {
		log = slog.Default()
	}
	w := &FeedWriter{
		log:        log,
		now:        cfg.Now,
		enablement: cfg.enablementOnly(),
		store:      cfg.Store,
		tables:     cfg.Tables,
		feed:       cfg.Feed,
	}
	if w.now == nil {
		w.now = time.Now
	}
	// The harvest and its upstreams read the writer's clock through a closure
	// over w rather than a copy of the func value: w.now is a live field the
	// test suite replaces AFTER construction (the pacing/time-slice tests drive
	// a fake clock).
	now := func() time.Time { return w.now() }
	w.harvest = newHarvester(log, now, wireUpstreams(client, log, now, &cfg.UpstreamConfig, callgate.Background), cfg.Calls)
	return w
}

// feedState is the previous pass's state as the store holds it (Tables.load).
// baseline is an empty ledger.feed.
type feedState struct {
	owners    map[string][]ownedRelease
	published map[string]bool
	titles    map[string]string
	cursor    string
	nyaaFeed  []journalItem
	abFeed    []journalItem
	// gen is the newest feed.generations id when the state was read.
	gen      uint64
	baseline bool
}

// packDisagreementReporter returns applyTitles' contradiction sink for ONE
// rebuild. A corrected title logs at Info, the first in the rebuild only. An
// uncorrected one WARNs once per journal key in this process, the first new key
// in the rebuild only, and stays reported while journaled even if it stops and
// recurs; every other report logs at Debug. Each line carries the journal key,
// both verdicts and whether the title was corrected.
func (w *FeedWriter) packDisagreementReporter() func(key string, titlePack, filesPack, corrected bool) {
	informed, warned := false, false
	return func(key string, titlePack, filesPack, corrected bool) {
		log := w.log.Debug
		switch {
		case corrected:
			if !informed {
				informed, log = true, w.log.Info
			}
		case !warned && w.packWarned.add(key):
			warned, log = true, w.log.Warn
		}
		log("indexer feed title and file list disagree about a season pack",
			"key", key, "title_pack", titlePack, "files_pack", filesPack, "corrected", corrected)
	}
}

// retainPackWarned prunes the keys whose pack disagreement has WARNed to those
// in the committed journal, so the set stays bounded and a returning key WARNs
// again.
func (w *FeedWriter) retainPackWarned(feeds ...[]journalItem) {
	w.packWarned.retain(feeds...)
}

// keySet is a mutex-guarded set of journal keys; its zero value is empty.
type keySet struct {
	keys map[string]struct{}
	mu   sync.Mutex
}

func (s *keySet) add(key string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, ok := s.keys[key]; ok {
		return false
	}
	if s.keys == nil {
		s.keys = map[string]struct{}{}
	}
	s.keys[key] = struct{}{}
	return true
}

func (s *keySet) retain(feeds ...[]journalItem) {
	s.mu.Lock()
	defer s.mu.Unlock()
	kept := make(map[string]struct{}, len(s.keys))
	for _, feed := range feeds {
		for i := range feed {
			if _, ok := s.keys[feed[i].Key]; ok {
				kept[feed[i].Key] = struct{}{}
			}
		}
	}
	s.keys = kept
}

// warnedSet is the exclusion set splitCurationWarned builds and the carry side consumes
// as one value: keys holds the excluded journal keys (every directly excluded
// occurrence plus every duplicate removed through a shared identity - also the
// warned_excluded operator count), and ids holds the excluded identity-signal set
// (journal key AND info hash), transitively closed over shared identities by
// collectWarnedIdentities' graph traversal, which retracts uses to drop a previously
// journaled item whose stored info hash is excluded under a DIFFERENT tracker key.
type warnedSet struct {
	keys map[string]struct{}
	ids  map[string]struct{}
}

// retracts reports whether a carried journal item shares a warned identity:
// its key is excluded, or its stored info hash is warned under any tracker
// key (RSS must never keep serving bytes search suppresses).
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
// entries with every EXCLUDED torrent removed, plus the warnedSet the carry side
// consumes (see warnedSet for the two sets it holds and warnedSet.retracts for the
// retraction decision).
func splitCurationWarned(entries []seadex.Entry, tags tagfilter.Filter) (kept []seadex.Entry, ws warnedSet) {
	ws.keys, ws.ids = collectWarnedIdentities(entries, tags)
	kept = make([]seadex.Entry, len(entries))
	for i := range entries {
		kept[i] = entries[i]
		if unwarned, changed := filterWarnedTorrents(entries[i].Torrents, ws.ids, tags); changed {
			kept[i].Torrents = unwarned
		}
	}
	return kept, ws
}

// collectWarnedIdentities is splitCurationWarned's first pass: keys holds the
// warned journal keys (carryJournal's drop set and the warned_excluded count),
// all holds every warned identity signal (journal key AND info hash, the
// package's identitySignals definition), so a duplicate occurrence sharing a
// warned torrent's info hash under a different or unparseable URL is excluded
// too.
func collectWarnedIdentities(entries []seadex.Entry, tags tagfilter.Filter) (keys, all map[string]struct{}) {
	keys, all = make(map[string]struct{}), make(map[string]struct{})
	nodes, bySignal, pending := indexWarnedIdentities(entries, tags)
	visited := make([]bool, len(nodes))
	expanded := make(map[string]struct{}, len(bySignal))
	for len(pending) > 0 {
		idx := pending[len(pending)-1]
		pending = pending[:len(pending)-1]
		if visited[idx] {
			continue
		}
		visited[idx] = true
		node := &nodes[idx]
		if node.key != "" {
			keys[node.key] = struct{}{}
		}
		for _, signal := range node.signals {
			all[signal] = struct{}{}
			// Each signal expands once: every torrent carrying it is
			// enqueued, and a later node sharing it needs no second sweep.
			if _, done := expanded[signal]; done {
				continue
			}
			expanded[signal] = struct{}{}
			pending = append(pending, bySignal[signal]...)
		}
	}
	return keys, all
}

// warnedNode is one torrent's contribution to the warned-identity graph: its
// journal key (the carry-drop identity, empty when the URL carries no parseable
// tracker id) and its identity signals (key + bare info hash), read once so the
// traversal never re-parses a URL.
type warnedNode struct {
	key     string
	signals []string
}

// indexWarnedIdentities builds the warned-identity graph in one catalogue pass:
// one node per torrent, an index from each identity signal to the nodes carrying
// it (the graph's edges, since two torrents are adjacent exactly when they share
// a signal), and the traversal seeds - the nodes the operator's tag policy
// excludes from the feed surface. With the default (empty) policy there are no
// seeds, so the traversal is a no-op and the whole catalogue is kept.
func indexWarnedIdentities(entries []seadex.Entry, tags tagfilter.Filter) (nodes []warnedNode, bySignal map[string][]int, seeds []int) {
	total := 0
	for i := range entries {
		total += len(entries[i].Torrents)
	}
	nodes = make([]warnedNode, 0, total)
	bySignal = make(map[string][]int, total)
	for i := range entries {
		for j := range entries[i].Torrents {
			t := &entries[i].Torrents[j]
			idx := len(nodes)
			nodes = append(nodes, warnedNode{key: journalKey(t), signals: identitySignals(t)})
			for _, signal := range nodes[idx].signals {
				bySignal[signal] = append(bySignal[signal], idx)
			}
			if tags.Excludes(t.Tags, tagfilter.SurfaceFeed) {
				seeds = append(seeds, idx)
			}
		}
	}
	return nodes, bySignal, seeds
}

// sharesWarnedIdentity reports whether any of t's identity signals is already
// in the warned set.
func sharesWarnedIdentity(t *seadex.Torrent, all map[string]struct{}) bool {
	for _, id := range identitySignals(t) {
		if _, warned := all[id]; warned {
			return true
		}
	}
	return false
}

// filterWarnedTorrents is splitCurationWarned's second pass for one entry's torrents:
// it drops every occurrence the operator's tag policy excludes from the feed surface OR
// that shares an excluded identity signal (journal key or info hash), reporting whether
// anything was removed (the caller only swaps in the fresh slice then, keeping the
// shared input unmutated).
func filterWarnedTorrents(ts []seadex.Torrent, warnedIDs map[string]struct{}, tags tagfilter.Filter) ([]seadex.Torrent, bool) {
	unwarned := make([]seadex.Torrent, 0, len(ts))
	changed := false
	for j := range ts {
		t := &ts[j]
		if tags.Excludes(t.Tags, tagfilter.SurfaceFeed) || sharesWarnedIdentity(t, warnedIDs) {
			changed = true
			continue
		}
		unwarned = append(unwarned, *t)
	}
	return unwarned, changed
}
