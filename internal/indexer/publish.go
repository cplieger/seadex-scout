package indexer

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/cplieger/seadex-scout/internal/passes"
	"github.com/cplieger/seadex-scout/internal/seadex"
	"github.com/cplieger/seadex-scout/internal/store"
)

// Pruner answers whether SeaDex no longer lists a release identity
// (inputs.Gone). A nil Pruner prunes nothing.
type Pruner interface {
	Has(identity string) bool
}

// Identities are the ledger keys of one curated torrent: its tracker key
// and its info hash namespaced by the torrent's tracker scope.
func Identities(t *seadex.Torrent) []string {
	return publicationSignals(trackerScope(t.Tracker), t)
}

// errNoStore marks a writer built without its store, tables or feed.
var errNoStore = errors.New("indexer: feed writer has no store")

// Publication is one built feed pass waiting for the publish transaction.
type Publication struct {
	now       time.Time
	ev        *curationEvidence
	info      FeedInfo
	infoFor   EntryInfoFunc
	forfeited map[string]bool
	// published is the identities this pass recorded, new or already known.
	published map[string]bool
	offerings map[string]Offering
	// offered is every offering the pass decided, rendered by the pass itself:
	// no save waits for thousands of names.
	offered map[offerKey]ReleaseOffer
	w       *FeedWriter
	snap    snapshot
	// entries and info are what the pass was built from, which Redo builds
	// it from again; gen is the feed generation it was built over.
	entries      []seadex.Entry
	js           journalStats
	inputEntries int
	gen          uint64
	baseline     bool
}

// Fresh reports whether the feed r holds is the one p was built over: no
// feed write has committed a new generation since.
func (p *Publication) Fresh(r *store.ReadTx) (bool, error) {
	if p.w.tables == nil {
		return false, errNoStore
	}
	gen, err := p.w.tables.generation(r)
	return gen == p.gen, err
}

// Redo builds p's pass again over the feed r holds, under info, with no
// title harvest: the pass a publish writes when the feed or the policy p
// was built under changed before its transaction.
func (p *Publication) Redo(ctx context.Context, r *store.ReadTx, info FeedInfo) (*Publication, error) {
	prev, err := p.w.tables.load(r)
	if err != nil {
		return nil, fmt.Errorf("indexer: read the feed: %w", err)
	}
	return p.w.pass(ctx, &prev, p.entries, info, false), nil
}

// Catalogue builds the pass over the whole SeaDex catalogue: the previous
// state is read in one View and the title harvest runs outside any
// transaction.
func (w *FeedWriter) Catalogue(ctx context.Context, entries []seadex.Entry, info FeedInfo) (*Publication, error) {
	return w.build(ctx, entries, info, true)
}

// Rebuild is Catalogue over stored entries with no title harvest, so it
// makes no network call.
func (w *FeedWriter) Rebuild(ctx context.Context, entries []seadex.Entry, info FeedInfo) (*Publication, error) {
	return w.build(ctx, entries, info, false)
}

// RebuildIn is Rebuild reading the previous state through r, the read view
// of the transaction the publication's Write runs in. Every pass that
// fetches no whole catalogue passes the stored one with its fetched entries
// merged in, so it gives the full check's answer.
func (w *FeedWriter) RebuildIn(ctx context.Context, r *store.ReadTx, entries []seadex.Entry, info FeedInfo) (*Publication, error) {
	if w.tables == nil {
		return nil, errNoStore
	}
	prev, err := w.tables.load(r)
	if err != nil {
		return nil, fmt.Errorf("indexer: read the feed: %w", err)
	}
	return w.pass(ctx, &prev, entries, info, false), nil
}

func (w *FeedWriter) build(ctx context.Context, entries []seadex.Entry, info FeedInfo, harvest bool) (*Publication, error) {
	if w.store == nil || w.tables == nil {
		return nil, errNoStore
	}
	var prev feedState
	err := w.store.View(ctx, func(r *store.ReadTx) error {
		var err error
		prev, err = w.tables.load(r)
		return err
	})
	if err != nil {
		return nil, fmt.Errorf("indexer: read the feed: %w", err)
	}
	return w.pass(ctx, &prev, entries, info, harvest), nil
}

// Counts are the pass's feed counts for its run row: the items each
// tracker's feed serves, the new items and the AnimeBytes releases held
// back for a missing passkey.
func (p *Publication) Counts() passes.FeedCounts {
	return passes.FeedCounts{
		PerTracker: map[string]int{upstreamNyaa: servedCount(p.snap.NyaaFeed, p.now), upstreamAB: servedCount(p.snap.ABFeed, p.now)},
		New:        p.js.added,
		HeldAB:     p.js.abSkippedNoPasskey,
	}
}

func servedCount(feed []journalItem, now time.Time) int {
	n := 0
	for i := range feed {
		if feed[i].servedAt(now) {
			n++
		}
	}
	return n
}

// Write writes the pass's rows in tx, adds the identities it recorded to
// the ledger, deletes every one gone reports, and swaps the served snapshot
// once tx commits. The caller owns which publish gets a gone: only a full
// check whose SeaDex fetch completed. It runs after the transaction's copy
// writes, whose releases decide which offers are kept.
func (p *Publication) Write(tx *store.Tx, gone Pruner) error {
	items, err := p.writeItems(tx)
	if err != nil {
		return err
	}
	owners, err := p.writeOwners(tx)
	if err != nil {
		return err
	}
	err = p.writeOffers(tx)
	if err != nil {
		return err
	}
	err = p.writeTitles(tx)
	if err != nil {
		return err
	}
	err = p.writeLedger(tx, gone)
	if err != nil {
		return err
	}
	if items || owners {
		tx.Changed(store.TopicFeed)
	}
	gen, _, err := store.One(tx.Read(), store.Column[uint64], "update feed_state set harvest_cursor = ?, generation = generation + ? returning generation",
		p.snap.HarvestCursor, items || owners)
	if err != nil {
		return err
	}
	next := p.serving(gen)
	p.queueLines(tx)
	tx.AfterCommit(func() {
		if p.w.feed != nil {
			p.w.feed.Swap(next)
		}
		p.committed()
	})
	return nil
}

// forfeitedCount is the identities this publish recorded without serving: the
// whole curation set at a baseline, otherwise a disabled tracker's.
func (p *Publication) forfeitedCount() int {
	if p.baseline {
		return len(p.published)
	}
	return len(p.forfeited)
}

// serving is the snapshot the Torznab handler serves for this pass: the
// stored journals with their download URLs derived, and the search index
// projected from the ownership.
func (p *Publication) serving(gen uint64) *Snapshot {
	passkey := p.w.enablement.ABPasskey
	nyaa, nyaaDropped, samples := rebuildDownloadURLs(p.snap.NyaaFeed, upstreamNyaa, "")
	var ab []journalItem
	abDropped := 0
	if !UnusableABPasskey(passkey) {
		var abSamples []string
		ab, abDropped, abSamples = rebuildDownloadURLs(p.snap.ABFeed, upstreamAB, passkey)
		samples = append(samples, abSamples...)
	}
	if nyaaDropped+abDropped > 0 {
		p.w.log.Warn("indexer feed items dropped; no download URL derivable from tracker page URL",
			"nyaa_dropped", nyaaDropped, "ab_dropped", abDropped, "sample_guids", samples)
	}
	snap := snapshot{Owners: p.snap.Owners, NyaaFeed: nyaa, ABFeed: ab}
	return &Snapshot{snap: snap, cur: projectCuration(snap.Owners), gen: gen}
}

// LoadSnapshot reads the stored feed into the snapshot to serve before the
// listener accepts, logging to log (slog.Default() when nil) the items it
// cannot serve.
func (t *Tables) LoadSnapshot(ctx context.Context, st *store.Store, abPasskey string, log *slog.Logger) (*Snapshot, error) {
	var prev feedState
	err := st.View(ctx, func(r *store.ReadTx) (err error) {
		prev, err = t.load(r)
		return err
	})
	if err != nil {
		return nil, fmt.Errorf("indexer: read the feed: %w", err)
	}
	if log == nil {
		log = slog.Default()
	}
	p := &Publication{w: &FeedWriter{enablement: UpstreamConfig{ABPasskey: abPasskey}, log: log}}
	p.snap = snapshot{Owners: prev.owners, NyaaFeed: prev.nyaaFeed, ABFeed: prev.abFeed}
	return p.serving(prev.gen), nil
}

// rebuildDownloadURLs derives each stored feed item's download URL from its
// tracker page URL (the GUID, SeaDex's public catalogue link) and, for
// AnimeBytes, the currently configured passkey, via downloadURLForScope, which
// enforces the tracker-ownership gate internally (trackerOwnForm, the same
// fail-closed check journal admission runs through trackerKey). An item's
// JSON leaves the download URL out, so no stored feed row holds the
// AnimeBytes download link or the passkey in it.
func rebuildDownloadURLs(feed []journalItem, scope, passkey string) (out []journalItem, dropped int, samples []string) {
	out = make([]journalItem, 0, len(feed))
	// The sample GUIDs are SeaDex's public catalogue links, bounded through the
	// shared emit-boundary policy before they reach the log.
	drop := func(guid string) {
		dropped++
		if len(samples) < 3 {
			samples = append(samples, capLogText(guid, 256))
		}
	}
	for i := range feed {
		it := feed[i]
		if !journalIdentityMatches(&it) {
			drop(it.GUID)
			continue
		}
		dl, ok := downloadURLForScope(scope, it.GUID, passkey)
		if !ok {
			drop(it.GUID)
			continue
		}
		it.DownloadURL = dl
		out = append(out, it)
	}
	return out, dropped, samples
}
