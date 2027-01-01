package indexer

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"maps"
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

// Publication is one built feed pass waiting for the publish transaction. It
// holds nothing of what the pass worked with but entries and info: the rest is
// as big as SeaDex's list, and a publish takes a while.
type Publication struct {
	now       time.Time
	info      FeedInfo
	forfeited map[string]bool
	// published is the identities this pass recorded, new or already known.
	published map[string]bool
	// offered is every offering the pass decided, rendered by the pass itself:
	// no save waits for thousands of names.
	offered map[offerKey]releaseOffer
	w       *FeedWriter
	snap    snapshot
	// entries and info are what the pass was built from, which Redo builds
	// it from again; gen is the feed generation it was built over.
	entries      []seadex.Entry
	js           journalStats
	inputEntries int
	// curated and warned count the entries kept and the releases a tag left out.
	curated, warned int
	gen             uint64
	baseline        bool
}

// Fresh reports whether p still stands over the feed r holds, under on: no
// feed write has committed a new generation since p was built, and it was
// built under the same switches.
func (p *Publication) Fresh(r *store.ReadTx, on Switches) (bool, error) {
	if p.w.tables == nil {
		return false, errNoStore
	}
	gen, err := p.w.tables.generation(r)
	return gen == p.gen && on == p.info.Switches, err
}

// Redo builds p's pass again over the feed r holds, under info, asking
// Prowlarr nothing and keeping the titles p harvested: the pass a publish
// writes when p is no longer Fresh.
func (p *Publication) Redo(ctx context.Context, r *store.ReadTx, info FeedInfo) (*Publication, error) {
	prev, err := p.w.tables.load(r)
	if err != nil {
		return nil, fmt.Errorf("indexer: read the feed: %w", err)
	}
	if !prev.baseline && !p.baseline {
		maps.Copy(prev.titles, p.snap.Titles)
		prev.cursor = p.snap.HarvestCursor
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
// stored journals' servable items (servableItems), and the search index
// projected from the ownership. It holds no credential: feedFor builds each
// AnimeBytes link from the request's passkey.
func (p *Publication) serving(gen uint64) *Snapshot {
	nyaa, nyaaDropped := servableItems(p.snap.NyaaFeed, upstreamNyaa)
	ab, abDropped := servableItems(p.snap.ABFeed, upstreamAB)
	if nyaaDropped+abDropped > 0 {
		p.w.log.Warn("feed.items.dropped", "detail", "no download URL can be worked out from the tracker's page URL",
			"nyaa_dropped", nyaaDropped, "ab_dropped", abDropped)
	}
	snap := snapshot{Owners: p.snap.Owners, NyaaFeed: nyaa, ABFeed: ab}
	return &Snapshot{snap: snap, cur: projectCuration(snap.Owners), gen: gen}
}

// LoadSnapshot reads the stored feed into the snapshot to serve before the
// listener accepts, logging to log (slog.Default() when nil) the items it
// cannot serve.
func (t *Tables) LoadSnapshot(ctx context.Context, st *store.Store, log *slog.Logger) (*Snapshot, error) {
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
	p := &Publication{w: &FeedWriter{log: log}}
	p.snap = snapshot{Owners: prev.owners, NyaaFeed: prev.nyaaFeed, ABFeed: prev.abFeed}
	return p.serving(prev.gen), nil
}

// servableItems are feed's items a serving snapshot keeps, and dropped counts
// the others: an item is kept when its identity matches its key and its
// tracker page URL (the GUID) gives a download target, through the
// tracker-ownership gate journal admission runs (downloadTarget). A Nyaa item
// gets its download URL here; an AnimeBytes one has none, since its link holds
// the passkey (feedFor).
func servableItems(feed []journalItem, scope string) (out []journalItem, dropped int) {
	out = make([]journalItem, 0, len(feed))
	for i := range feed {
		it := feed[i]
		if !journalIdentityMatches(&it) || !resolvableForScope(scope, it.GUID) {
			dropped++
			continue
		}
		it.DownloadURL, _ = downloadURLForScope(scope, it.GUID, "")
		out = append(out, it)
	}
	return out, dropped
}
