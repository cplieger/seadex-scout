package indexer

import (
	"cmp"
	"context"
	"log/slog"
	"slices"

	"github.com/cplieger/seadex-scout/internal/classify"
	"github.com/cplieger/seadex-scout/internal/payload"
	"github.com/cplieger/seadex-scout/internal/seadex"
	"github.com/cplieger/seadex-scout/internal/store"
	"github.com/cplieger/seadex-scout/internal/tagfilter"
)

// curationEvidence is what one pass holds about curation: the tag-filtered entries,
// indexed by journal key, the release identities of every listing (ids, which
// the warned walk reads too), each identity's kept listings in catalogue
// order (groups), with its season-0 decision once a reader asked for it, and
// the warned closure. The input is the whole catalogue, so a key absent from
// it is absent from SeaDex.
type curationEvidence struct {
	cur    map[string][]curatedRef
	ids    *identities
	groups map[string][]curatedRef
	s0     map[string]*s0Decision
	warned warnedSet
	kept   []seadex.Entry
}

// newEvidence builds the evidence for one pass over entries. The warned closure
// spans every entry because warning identity is transitive across occurrences:
// SeaDex lists one release on two trackers with a shared info hash and the
// `broken` tag on one occurrence only, and filtering each torrent alone would
// journal the untagged twin and record its identity in the never-pruned
// publication log, after which it can never be re-admitted.
func newEvidence(entries []seadex.Entry, tags tagfilter.Filter) *curationEvidence {
	ids := identitiesOf(entries)
	kept, warned := splitCurationWarned(entries, tags, ids)
	ev := &curationEvidence{kept: kept, cur: indexCurated(kept), ids: ids, warned: warned, groups: groupListings(kept, ids)}
	ev.s0 = make(map[string]*s0Decision, len(ev.groups))
	return ev
}

// identitiesOf joins every listing of entries into release identities.
func identitiesOf(entries []seadex.Entry) *identities {
	ids := newIdentities()
	for i := range entries {
		ts := entries[i].Torrents
		for j := range ts {
			ids.add(journalKey(&ts[j]), validInfoHash(ts[j].InfoHash))
		}
	}
	return ids
}

// groupListings groups kept's listings by release identity, in catalogue
// order; a listing with no key and no hash is no identity's. A warned walk
// removes whole identities, so the kept ones are those of kept alone.
func groupListings(kept []seadex.Entry, ids *identities) map[string][]curatedRef {
	groups := make(map[string][]curatedRef)
	for i := range kept {
		for j := range kept[i].Torrents {
			t := &kept[i].Torrents[j]
			if root := ids.of(journalKey(t), validInfoHash(t.InfoHash)); root != "" {
				groups[root] = append(groups[root], curatedRef{entry: &kept[i], torrent: t})
			}
		}
	}
	return groups
}

// identity is the identity of the journal item for key: the key's own
// listings first, then every other listing of its release identity in
// catalogue order. Every fold of an item reads these holders.
func (e *curationEvidence) identity(key string) itemIdentity {
	root := e.ids.of(key, "")
	group := e.groups[root]
	own := e.cur[key]
	mine := make(map[*seadex.Torrent]bool, len(own))
	for _, ref := range own {
		mine[ref.torrent] = true
	}
	holders := slices.Clone(own)
	for _, ref := range group {
		if !mine[ref.torrent] {
			holders = append(holders, ref)
		}
	}
	return itemIdentity{root: root, holders: holders}
}

// seasonZero is the season-0 decision of the identity root names, made on
// its first use in the pass over every listing of the identity.
func (e *curationEvidence) seasonZero(root string, infoFor EntryInfoFunc) *s0Decision {
	if d, ok := e.s0[root]; ok {
		return d
	}
	d := decideSeasonZero(e.groups[root], len(currentHashes(e.groups[root])) > 1, infoFor)
	e.s0[root] = d
	return d
}

// ownership reads the PRESENT fact off a pass's entries (ev.kept): each
// entry's records, one per release it contributes, with that entry's OWN
// isBest vote, TVDB id and titles. A torrent with no tracker key and no hash
// gives no record: nothing a search can match on, so nothing to own.
func ownership(ev *curationEvidence, infoFor EntryInfoFunc) map[string][]ownedRelease {
	out := make(map[string][]ownedRelease, len(ev.kept))
	for i := range ev.kept {
		owner, info := ownerKey(ev.kept[i].AniListID), infoFor(ev.kept[i].AniListID)
		for j := range ev.kept[i].Torrents {
			t := &ev.kept[i].Torrents[j]
			key, hash := trackerKey(t.Tracker, t.URL), validInfoHash(t.InfoHash)
			if key == "" && hash == "" {
				continue
			}
			r := ownedRelease{
				Key: key, Hash: hash, TvdbID: info.TvdbID,
				IsBest: t.IsBest, NonFilm: info.Kind != KindMovie || info.namesEpisodes(),
			}
			r.setTitles(t, &info, ev.seasonZero(ev.ids.of(key, hash), infoFor))
			out[owner] = append(out[owner], r)
		}
	}
	return out
}

// setTitles gives r the titles this owner names for its release under its
// identity's season-0 decision: the Sonarr item's, with the special fields
// beside an agreed special's, and the swap title a search may serve.
func (r *ownedRelease) setTitles(t *seadex.Torrent, info *EntryInfo, s0 *s0Decision) {
	if s0.mayPlace() {
		r.Title = swapTitle(t, cmp.Or(s0.pack, info))
	}
	if !s0.specials {
		r.SonarrTitle = listingTwin(t, info)
		return
	}
	if r.SonarrTitle = s0.twin; r.SonarrTitle == "" {
		return
	}
	// Only a special gets special fields: answerSpecial serves season-0
	// searches, and a positive-season item answers none. The decode's rule
	// (dropUnservableTwin) decides what is kept, so a reload serves the
	// specials this pass installs.
	r.TwinFirst, r.TwinLast, r.TwinSeries = s0.run.first, s0.run.last, s0.series
	r.URL, r.Size = classify.PublishURL(t), payload.TotalSize(t.Files)
	r.dropUnservableTwin()
}

// pass builds one pass over prev from entries, the whole catalogue, running
// the title harvest when harvest is set.
func (w *FeedWriter) pass(ctx context.Context, prev *feedState, entries []seadex.Entry, info FeedInfo, harvest bool) *Publication {
	infoFor := entryInfoFunc(info.Entry)
	p := &Publication{
		w: w, inputEntries: len(entries), forfeited: map[string]bool{}, infoFor: infoFor,
		entries: entries, info: info, gen: prev.gen,
	}
	ev := newEvidence(entries, info.Tags)
	p.ev, p.baseline, p.now = ev, prev.baseline, w.now()
	writes := passWrites{
		owners:    ownership(ev, infoFor),
		titles:    prev.titles,
		cursor:    prev.cursor,
		published: map[string]bool{},
	}

	if prev.baseline {
		// The whole current curation set is FORFEITED into the publication log
		// and the journal starts empty, growing only from genuinely new
		// curation: backfill is search's job.
		writes.published = baselinePublications(ev.kept)
		writes.titles = map[string]string{}
	} else {
		pass := &journalPass{
			w: w, on: info.Switches, ev: ev, published: prev.published, publish: writes.published,
			infoFor: infoFor, js: &p.js, now: p.now, forfeited: p.forfeited, counted: map[string]bool{},
		}
		// The file-census pack verdict per journal key, so applyTitles can tell
		// when a harvested title contradicts the payload it names. A de-curated
		// key has no census entry and keeps the title the app already serves.
		// Carry BOTH journals regardless of configuration: a tracker's off switch must
		// be reversible.
		carriedNyaa := pass.carryJournal(prev.nyaaFeed, upstreamNyaa)
		carriedAB := pass.carryJournal(prev.abFeed, upstreamAB)
		// newJournalItem returns early for an unconfigured tracker, so an off
		// tracker's journal shrinks but never grows.
		newNyaa, newAB := pass.growJournal(ev.kept)
		carriedNyaa = append(carriedNyaa, newNyaa...)
		carriedAB = append(carriedAB, newAB...)
		writes.nyaa, writes.ab = carriedNyaa, carriedAB

		feeds := map[string][]journalItem{upstreamNyaa: pass.wanting(writes.nyaa), upstreamAB: pass.wanting(writes.ab)}
		if harvest {
			// The Prowlarr title harvest is rate-paced and rotates over the whole
			// journal, so only a full check runs it.
			hs, cursor := w.harvest.harvestTitles(ctx, w.wire.upstreams(w.wire.ups.Live()), feeds, writes.titles, infoFor, prev.cursor)
			writes.cursor = cursor
			p.js.harvest = hs
		} else {
			// The other three harvest counters are ACTIONS, so a pass that harvests
			// nothing reports true zeros.
			p.js.harvest.pending = unharvestedCount(feeds, writes.titles)
		}
		pass.applyTitles(writes.nyaa, writes.titles)
		pass.applyTitles(writes.ab, writes.titles)
	}

	// The reader serves the stored order with no sort of its own, and an arr walking an RSS feed stops at the first
	// item older than its last sync - so a new item appended at the tail is
	// unreachable.
	writes.nyaa, writes.ab = sortFeed(writes.nyaa), sortFeed(writes.ab)
	writes.titles = retainTitles(writes.titles, writes.nyaa, writes.ab)
	p.published = writes.published
	p.snap = buildSnapshot(prev, &writes)
	p.offered = p.offers()
	return p
}

// queueLines queues on tx feed published for a publish that added
// items or forfeited identities, and the journal counters as a DEBUG
// diagnostic for every pass.
func (p *Publication) queueLines(tx *store.Tx) {
	w, js, snap, now := p.w, &p.js, &p.snap, p.now
	forfeited := p.forfeitedCount()
	if js.added > 0 || forfeited > 0 {
		tx.LineTo(w.log, slog.LevelInfo, "feed published",
			"nyaa_new", js.added-js.addedAB, "ab_new", js.addedAB,
			"ab_held", js.abSkippedNoPasskey, "forfeited", forfeited)
	}
	tx.LineTo(w.log, slog.LevelDebug, "feed journal counts",
		"input_entries", p.inputEntries, "curated_entries", len(p.ev.kept),
		"owners", len(snap.Owners),
		"nyaa_feed", servedCount(snap.NyaaFeed, now), "ab_feed", servedCount(snap.ABFeed, now),
		"warned_excluded", len(p.ev.warned.keys),
		"journal_new", js.added, "journal_pruned", js.pruned, "journal_dropped", js.dropped,
		"journal_warned_dropped", js.warned,
		"journal_stored_decurated", js.storedDecurated,
		"journal_stored_unrenderable", js.storedUnrenderable,
		"journal_clock_rebased", js.rebased,
		"skipped_unresolvable", js.unresolvable,
		"ab_releases_skipped", js.abSkippedNoPasskey,
		"published", len(snap.Published),
		"harvest_queries", js.harvest.queries, "harvest_matched", js.harvest.matched,
		"harvest_rejected", js.harvest.rejected, "harvest_pending", js.harvest.pending)
	if js.abSkippedNoPasskey > 0 && p.info.Switches.AB {
		// The nudge fires on BOTH paths so the operator learns why the AB feed is
		// empty from the pass that met the releases. Nothing is published for a
		// release the app could not hand an arr, so the count is recoverable: the
		// releases journal as new once the passkey arrives.
		tx.LineTo(w.log, slog.LevelWarn, "ab RSS feed empty of grabbable links: set indexer.ab_passkey to serve AnimeBytes releases",
			"ab_releases_skipped", js.abSkippedNoPasskey)
	}
}
