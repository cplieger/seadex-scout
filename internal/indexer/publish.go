package indexer

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"reflect"
	"slices"
	"strconv"
	"time"

	"github.com/cplieger/bolttable"
	"github.com/cplieger/seadex-scout/internal/passes"
	"github.com/cplieger/seadex-scout/internal/seadex"
	"github.com/cplieger/seadex-scout/internal/store"
)

// Pruner answers whether SeaDex no longer lists a release identity
// (inputs.Gone). A nil Pruner prunes nothing.
type Pruner interface {
	Has(identity string) bool
}

// Identities are the ledger.feed keys of one curated torrent: its tracker key
// and its info hash namespaced by the torrent's tracker scope.
func Identities(t *seadex.Torrent) []string {
	return publicationSignals(trackerScope(t.Tracker), t)
}

// harvestKey is feed.harvest's one row.
const harvestKey uint64 = 1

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
	w         *FeedWriter
	snap      snapshot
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
func (p *Publication) Fresh(r *bolttable.ReadTx) (bool, error) {
	if p.w.tables == nil {
		return false, errNoStore
	}
	gen, err := p.w.tables.newestGeneration(r)
	return gen == p.gen, err
}

// Redo builds p's pass again over the feed r holds, under info, with no
// title harvest: the pass a publish writes when the feed or the policy p
// was built under changed before its transaction.
func (p *Publication) Redo(ctx context.Context, r *bolttable.ReadTx, info FeedInfo) (*Publication, error) {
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
func (w *FeedWriter) RebuildIn(ctx context.Context, r *bolttable.ReadTx, entries []seadex.Entry, info FeedInfo) (*Publication, error) {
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
	err := w.store.View(ctx, func(r *bolttable.ReadTx) error {
		var err error
		prev, err = w.tables.load(r)
		return err
	})
	if err != nil {
		return nil, fmt.Errorf("indexer: read the feed: %w", err)
	}
	return w.pass(ctx, &prev, entries, info, harvest), nil
}

// load reads the previous pass's state. An empty ledger.feed is the
// baseline: a first boot, or a store whose feed was reset.
func (t *Tables) load(r *bolttable.ReadTx) (feedState, error) {
	gen, err := t.newestGeneration(r)
	if err != nil {
		return feedState{}, err
	}
	st := feedState{
		gen:       gen,
		owners:    map[string][]ownedRelease{},
		published: map[string]bool{},
		titles:    map[string]string{},
	}
	err = t.ledger.Scan(r, bolttable.Range{}, func(k []byte, _ *ledgerRow) (bool, error) {
		st.published[string(k)] = true
		return true, nil
	})
	if err != nil {
		return feedState{}, err
	}
	if len(st.published) == 0 {
		return feedState{gen: gen, baseline: true}, nil
	}
	err = t.owners.Scan(r, bolttable.Range{}, func(id uint64, row *ownersRow) (bool, error) {
		st.owners[strconv.FormatUint(id, 10)] = row.releases()
		return true, nil
	})
	if err != nil {
		return feedState{}, err
	}
	err = t.titles.Scan(r, bolttable.Range{}, func(k []byte, row *titleRow) (bool, error) {
		st.titles[string(k)] = row.Title
		return true, nil
	})
	if err != nil {
		return feedState{}, err
	}
	cursor, _, err := t.harvest.Get(r, harvestKey)
	if err != nil {
		return feedState{}, err
	}
	st.cursor = cursor.Cursor
	var nyaa, ab []itemRowAt
	err = t.items.Scan(r, bolttable.Range{}, func(k []byte, row *itemRow) (bool, error) {
		at := itemRowAt{key: string(k), row: *row}
		if scopeOfKey(at.key) == upstreamAB {
			ab = append(ab, at)
		} else {
			nyaa = append(nyaa, at)
		}
		return true, nil
	})
	if err != nil {
		return feedState{}, err
	}
	st.nyaaFeed, st.abFeed = journalOf(nyaa), journalOf(ab)
	return st, nil
}

type itemRowAt struct {
	key string
	row itemRow
}

// journalOf restores one scope's journal in its stored order.
func journalOf(rows []itemRowAt) []journalItem {
	slices.SortStableFunc(rows, func(a, b itemRowAt) int { return a.row.Pos - b.row.Pos })
	out := make([]journalItem, 0, len(rows))
	for i := range rows {
		out = append(out, rows[i].row.journalItem(rows[i].key))
	}
	return out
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
// ledger.feed, deletes every ledger.feed key gone reports, and swaps the
// served snapshot once tx commits. The caller owns which publish gets a gone:
// only a full check whose SeaDex fetch completed. It deletes the feed.items
// rows its journal no longer holds and writes feed.offers (writeOffers), so
// it runs after the transaction's copy writes.
func (p *Publication) Write(tx *store.Tx, gone Pruner) error {
	r := tx.Read()
	want, err := p.itemRows()
	if err != nil {
		return err
	}
	changed, err := p.putItems(tx, r, want)
	if err != nil {
		return err
	}
	pruned, err := p.pruneItems(tx, r, want)
	if err != nil {
		return err
	}
	changed = changed || pruned
	ownersChanged, err := p.writeOwners(tx, r)
	if err != nil {
		return err
	}
	changed = changed || ownersChanged
	err = p.writeOffers(tx, r)
	if err != nil {
		return err
	}
	err = p.writeUnserved(tx, r, gone)
	if err != nil {
		return err
	}
	gen, err := p.generation(tx, r, changed)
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

// writeUnserved writes the rows the served snapshot does not read: the
// titles, the harvest cursor and the ledger.
func (p *Publication) writeUnserved(tx *store.Tx, r *bolttable.ReadTx, gone Pruner) error {
	if err := p.writeTitles(tx, r); err != nil {
		return err
	}
	if err := putIfChanged(tx, r, p.w.tables.harvest, harvestKey, &harvestRow{Cursor: p.snap.HarvestCursor}); err != nil {
		return err
	}
	return p.writeLedger(tx, r, gone)
}

// itemRows are the feed.items rows of the pass's journal, by key.
func (p *Publication) itemRows() (map[string]*itemRow, error) {
	want := make(map[string]*itemRow, len(p.snap.NyaaFeed)+len(p.snap.ABFeed))
	for _, feed := range [][]journalItem{p.snap.NyaaFeed, p.snap.ABFeed} {
		for i := range feed {
			if _, dup := want[feed[i].Key]; dup {
				return nil, fmt.Errorf("feed journal holds key %q twice", feed[i].Key)
			}
			want[feed[i].Key] = itemRowOf(&feed[i], i)
		}
	}
	return want, nil
}

func (p *Publication) putItems(tx *store.Tx, r *bolttable.ReadTx, want map[string]*itemRow) (bool, error) {
	changed := false
	for k, row := range want {
		wrote, err := putChanged(tx, r, p.w.tables.items, []byte(k), row)
		if err != nil {
			return false, err
		}
		changed = changed || wrote
	}
	return changed, nil
}

func (p *Publication) pruneItems(tx *store.Tx, r *bolttable.ReadTx, want map[string]*itemRow) (bool, error) {
	return deleteMissing(tx, r, p.w.tables.items, func(k []byte) bool { _, ok := want[string(k)]; return ok })
}

func (p *Publication) writeOwners(tx *store.Tx, r *bolttable.ReadTx) (bool, error) {
	want := make(map[uint64]*ownersRow, len(p.snap.Owners))
	for id, releases := range p.snap.Owners {
		n, err := strconv.ParseUint(id, 10, 64)
		if err != nil {
			return false, fmt.Errorf("feed owner key %q: %w", id, err)
		}
		want[n] = ownersRowOf(releases)
	}
	changed, err := deleteMissing(tx, r, p.w.tables.owners, func(k uint64) bool { _, ok := want[k]; return ok })
	if err != nil {
		return false, err
	}
	for id, row := range want {
		wrote, err := putChanged(tx, r, p.w.tables.owners, id, row)
		if err != nil {
			return false, err
		}
		changed = changed || wrote
	}
	return changed, nil
}

func (p *Publication) writeTitles(tx *store.Tx, r *bolttable.ReadTx) error {
	if _, err := deleteMissing(tx, r, p.w.tables.titles, func(k []byte) bool { _, ok := p.snap.Titles[string(k)]; return ok }); err != nil {
		return err
	}
	for k, title := range p.snap.Titles {
		if _, err := putChanged(tx, r, p.w.tables.titles, []byte(k), &titleRow{Title: title}); err != nil {
			return err
		}
	}
	return nil
}

// writeLedger adds every identity the pass recorded that ledger.feed does not
// hold, then deletes the keys gone reports.
func (p *Publication) writeLedger(tx *store.Tx, r *bolttable.ReadTx, gone Pruner) error {
	t := p.w.tables
	for id := range p.published {
		_, found, err := t.ledger.Get(r, []byte(id))
		if err != nil {
			return err
		}
		if found {
			continue
		}
		row := &ledgerRow{Tracker: scopeOfKey(id), PublishedAt: store.MillisOf(p.now), Forfeited: p.baseline || p.forfeited[id]}
		if err := t.ledger.Put(tx.Tx, []byte(id), row); err != nil {
			return err
		}
	}
	if gone == nil {
		return nil
	}
	_, err := deleteMissing(tx, r, t.ledger, func(k []byte) bool { return !gone.Has(string(k)) })
	return err
}

// generation allocates a feed.generations row when the served snapshot
// changed, and otherwise numbers the snapshot by the newest row.
func (p *Publication) generation(tx *store.Tx, r *bolttable.ReadTx, changed bool) (uint64, error) {
	t := p.w.tables
	if !changed {
		return t.newestGeneration(r)
	}
	gen, err := t.generations.NextID(tx.Tx)
	if err != nil {
		return 0, err
	}
	forfeited := p.forfeitedCount()
	row := &generationRow{
		At:           store.MillisOf(p.now),
		Nyaa:         servedCount(p.snap.NyaaFeed, p.now),
		AB:           servedCount(p.snap.ABFeed, p.now),
		ABNoPasskey:  p.js.abSkippedNoPasskey,
		Forfeited:    forfeited,
		Unresolvable: p.js.unresolvable,
	}
	return gen, t.generations.Put(tx.Tx, gen, row)
}

// forfeitedCount is the identities this publish recorded without serving: the
// whole curation set at a baseline, otherwise a disabled tracker's.
func (p *Publication) forfeitedCount() int {
	if p.baseline {
		return len(p.published)
	}
	return len(p.forfeited)
}

// newestGeneration is the newest feed.generations id, 0 before the first.
func (t *Tables) newestGeneration(r *bolttable.ReadTx) (uint64, error) {
	var last uint64
	err := t.generations.Scan(r, bolttable.Range{Reverse: true}, func(k uint64, _ *generationRow) (bool, error) {
		last = k
		return false, nil
	})
	return last, err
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
	var (
		prev feedState
		gen  uint64
	)
	err := st.View(ctx, func(r *bolttable.ReadTx) error {
		var err error
		if prev, err = t.load(r); err != nil {
			return err
		}
		return t.generations.Scan(r, bolttable.Range{Reverse: true}, func(k uint64, _ *generationRow) (bool, error) {
			gen = k
			return false, nil
		})
	})
	if err != nil {
		return nil, fmt.Errorf("indexer: read the feed: %w", err)
	}
	if log == nil {
		log = slog.Default()
	}
	p := &Publication{w: &FeedWriter{enablement: UpstreamConfig{ABPasskey: abPasskey}, log: log}}
	p.snap = snapshot{Owners: prev.owners, NyaaFeed: prev.nyaaFeed, ABFeed: prev.abFeed}
	return p.serving(gen), nil
}

func itemRowOf(it *journalItem, pos int) *itemRow {
	row := &itemRow{
		Title: it.Title, GUID: it.GUID, InfoURL: it.InfoURL, InfoHash: it.InfoHash,
		DownloadVolumeFactor: it.DownloadVolumeFactor, SonarrTitle: it.SonarrTitle, SonarrGUID: it.SonarrGUID,
		SonarrWithheld: it.SonarrWithheld, FirstSeen: store.MillisOf(it.FirstSeen), PubDate: store.MillisOf(it.PubDate),
		Size: it.Size, Seeders: it.Seeders, Leechers: it.Leechers, Pos: pos,
		TvdbID: it.TvdbID, AniListID: it.AniListID, NonFilm: it.NonFilm,
	}
	for i, c := range it.Categories {
		row.Categories = append(row.Categories, categoryRow{Pos: i, ID: c})
	}
	return row
}

func (r *itemRow) journalItem(key string) journalItem {
	it := journalItem{
		Key: key, FirstSeen: r.FirstSeen.Time(), AniListID: r.AniListID, NonFilm: r.NonFilm,
		Title: r.Title, GUID: r.GUID, InfoURL: r.InfoURL, InfoHash: r.InfoHash,
		DownloadVolumeFactor: r.DownloadVolumeFactor, SonarrTitle: r.SonarrTitle, SonarrGUID: r.SonarrGUID,
		SonarrWithheld: r.SonarrWithheld, PubDate: r.PubDate.Time(), Size: r.Size, Seeders: r.Seeders, Leechers: r.Leechers, TvdbID: r.TvdbID,
	}
	for _, c := range byPos(r.Categories, func(c *categoryRow) int { return c.Pos }) {
		it.Categories = append(it.Categories, c.ID)
	}
	return it
}

func ownersRowOf(releases []ownedRelease) *ownersRow {
	row := &ownersRow{}
	for i := range releases {
		o := &releases[i]
		row.Releases = append(row.Releases, ownedReleaseRow{
			Key: o.Key, Hash: o.Hash, SonarrTitle: o.SonarrTitle, TwinSeries: o.TwinSeries, URL: o.URL,
			Pos: i, Size: o.Size, TwinFirst: o.TwinFirst, TwinLast: o.TwinLast, TvdbID: o.TvdbID,
			IsBest: o.IsBest, NonFilm: o.NonFilm,
		})
	}
	return row
}

func (r *ownersRow) releases() []ownedRelease {
	rows := byPos(r.Releases, func(o *ownedReleaseRow) int { return o.Pos })
	out := make([]ownedRelease, 0, len(rows))
	for i := range rows {
		o := &rows[i]
		out = append(out, ownedRelease{
			Key: o.Key, Hash: o.Hash, SonarrTitle: o.SonarrTitle, TwinSeries: o.TwinSeries, URL: o.URL,
			Size: o.Size, TwinFirst: o.TwinFirst, TwinLast: o.TwinLast, TvdbID: o.TvdbID,
			IsBest: o.IsBest, NonFilm: o.NonFilm,
		})
	}
	return out
}

// putChanged puts row unless k already holds an equal one, reporting whether
// it wrote: an unchanged row records no subject in the commit.
func putChanged[K, V any](tx *store.Tx, r *bolttable.ReadTx, t *bolttable.Table[K, V], k K, row *V) (bool, error) {
	cur, found, err := t.Get(r, k)
	if err != nil {
		return false, err
	}
	if found && canonicalEqual(&cur, row) {
		return false, nil
	}
	return true, t.Put(tx.Tx, k, row)
}

func putIfChanged[K, V any](tx *store.Tx, r *bolttable.ReadTx, t *bolttable.Table[K, V], k K, row *V) error {
	_, err := putChanged(tx, r, t, k, row)
	return err
}

// canonicalEqual compares a stored row with a new one by their canonical
// form, which is what the stored bytes hold.
func canonicalEqual[V any](stored, next *V) bool {
	n := *next
	if c, ok := any(&n).(interface{ Canonicalize() }); ok {
		c.Canonicalize()
	}
	return reflect.DeepEqual(*stored, n)
}

// deleteMissing deletes every row of t whose key keep refuses, reporting
// whether it deleted any.
func deleteMissing[K, V any](tx *store.Tx, r *bolttable.ReadTx, t *bolttable.Table[K, V], keep func(K) bool) (bool, error) {
	var drop []K
	err := t.Scan(r, bolttable.Range{}, func(k K, _ *V) (bool, error) {
		if !keep(k) {
			if b, ok := any(k).([]byte); ok {
				if c, ok := any(slices.Clone(b)).(K); ok {
					k = c
				}
			}
			drop = append(drop, k)
		}
		return true, nil
	})
	if err != nil {
		return false, err
	}
	for _, k := range drop {
		if _, err := t.Delete(tx.Tx, k); err != nil {
			return false, err
		}
	}
	return len(drop) > 0, nil
}

// rebuildDownloadURLs derives each stored feed item's download URL from its
// tracker page URL (the GUID, SeaDex's public catalogue link) and, for
// AnimeBytes, the currently configured passkey, via downloadURLForScope, which
// enforces the tracker-ownership gate internally (trackerOwnForm, the same
// fail-closed check journal admission runs through trackerKey). The journal's
// row encoder leaves the download URL out, so no stored feed row holds the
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
