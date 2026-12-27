package indexer

import (
	"context"
	"fmt"
	"slices"

	"github.com/cplieger/seadex-scout/internal/classify"
	"github.com/cplieger/seadex-scout/internal/payload"
	"github.com/cplieger/seadex-scout/internal/seadex"
	"github.com/cplieger/seadex-scout/internal/tagfilter"
)

// This file is THE pass. The reconcile and the tick run it over the same
// input, the whole SeaDex catalogue (the tick's is the scout's held catalogue
// with its window merged in); the only difference is the Prowlarr harvest.

// Pass names which loop iteration runs a feed pass. Both fold every entry they
// are handed; only the full pass harvests tracker titles, because the harvest
// is rate-paced and rotates over the whole journal on the reconcile's cadence.
type Pass int

const (
	// FullPass is the reconcile's pass over a fresh full fetch.
	FullPass Pass = iota + 1
	// QuickPass is the tick's pass over the scout's held catalogue.
	QuickPass
)

// name is the pass's `scope` value on the snapshot log lines.
func (p Pass) name() string {
	if p == FullPass {
		return "full"
	}
	return "quick"
}

// passEvidence is what one pass holds about curation: the tag-filtered entries,
// indexed by journal key, the release identities of every listing (ids, which
// the warned walk reads too), each identity's kept listings in catalogue
// order (groups), with its info hashes and its season-0 decision once a
// reader asked for them, and the warned closure. The input is the whole
// catalogue, so a key absent from it is absent from SeaDex.
type passEvidence struct {
	cur    map[string][]curatedRef
	ids    *identities
	groups map[string][]curatedRef
	hashes map[string][]string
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
func newEvidence(entries []seadex.Entry, tags tagfilter.Filter) *passEvidence {
	ids := identitiesOf(entries)
	kept, warned := splitCurationWarned(entries, tags, ids)
	ev := &passEvidence{kept: kept, cur: indexCurated(kept), ids: ids, warned: warned, groups: groupListings(kept, ids)}
	ev.hashes = make(map[string][]string, len(ev.groups))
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
// catalogue order, and the identity's distinct info hashes. Every fold of an
// item reads these holders.
func (e *passEvidence) identity(key string) itemIdentity {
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
	return itemIdentity{root: root, hashes: e.hashesOf(root), holders: holders}
}

// hashesOf is the distinct valid info hashes of the identity root's kept
// listings (currentHashes), computed once per pass.
func (e *passEvidence) hashesOf(root string) []string {
	h, ok := e.hashes[root]
	if !ok {
		h = currentHashes(e.groups[root])
		e.hashes[root] = h
	}
	return h
}

// seasonZero is the season-0 decision of the identity root names, made on
// its first use in the pass over every listing of the identity.
func (e *passEvidence) seasonZero(root string, infoFor EntryInfoFunc) *s0Decision {
	if d, ok := e.s0[root]; ok {
		return d
	}
	d := decideSeasonZero(e.groups[root], len(e.hashesOf(root)) > 1, infoFor)
	e.s0[root] = d
	return d
}

// ownership reads the PRESENT fact off a pass's entries (ev.kept): each
// entry's records, one per release it contributes, with that entry's OWN
// isBest vote, TVDB id and titles. A torrent with no tracker key and no hash
// gives no record: nothing a search can match on, so nothing to own.
func ownership(ev *passEvidence, infoFor EntryInfoFunc) map[string][]ownedRelease {
	out := make(map[string][]ownedRelease, len(ev.kept))
	for i := range ev.kept {
		owner, info := ownerKey(ev.kept[i].AniListID), infoFor(ev.kept[i].AniListID)
		for j := range ev.kept[i].Torrents {
			t := &ev.kept[i].Torrents[j]
			key, hash := trackerKey(t.Tracker, t.URL), validInfoHash(t.InfoHash)
			if key == "" && hash == "" {
				continue
			}
			veto := seasonVetoOf(t.Files)
			r := ownedRelease{
				Key: key, Hash: hash, TvdbID: info.TvdbID,
				IsBest: t.IsBest, TitlePolicy: titlePolicyVersion, NonFilm: info.Kind != KindMovie || info.namesEpisodes(),
				RefutesSeason: veto.count, SeveralSeasons: veto.seasons,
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
		r.Title = swapTitle(t, info)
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

// run is the one pass. The harvest is the only step a quick pass skips.
func (w *FeedWriter) run(ctx context.Context, entries []seadex.Entry, info FeedInfo, kind Pass) error {
	infoFor := entryInfoFunc(info.Entry)
	prev, err := w.loadPrevious(ctx)
	if err != nil {
		return err
	}

	ev := newEvidence(entries, w.tags)
	check := newTitleCheck(ctx, w.reads)
	now := w.now()
	var js journalStats
	writes := passWrites{
		owners:    ownership(ev, infoFor),
		titles:    prev.titles,
		cursor:    prev.cursor,
		published: map[string]bool{},
	}
	if prev.baseline {
		// The whole current curation set is FORFEITED into the publication log and
		// the journal starts empty, growing only from genuinely new curation:
		// backfill is search's job.
		writes.published = baselinePublications(ev.kept)
		writes.titles = map[string]string{}
		w.log.Info("indexer feed journal baselined; RSS feed starts empty and grows from newly curated releases",
			"reason", prev.reason, "published", len(writes.published))
	} else {
		pass := &journalPass{
			w: w, ev: ev, published: prev.published, publish: writes.published,
			infoFor: infoFor, nonAired: info.nonAiredOrder, js: &js, now: now,
			stamped: prev.stamped,
		}
		// ONE audit value across both feeds, so its onset latch is per PASS.
		audit := titleAudit{check: check, report: w.packDisagreementReporter()}
		// Carry BOTH journals regardless of configuration: a tracker's off switch must
		// be reversible.
		carriedNyaa := pass.carryJournal(prev.nyaaFeed, upstreamNyaa)
		carriedAB := pass.carryJournal(prev.abFeed, upstreamAB)
		// journalIfNew baselines an unconfigured tracker's releases instead of
		// journaling them, so an off tracker's journal shrinks but never grows.
		newNyaa, newAB := pass.growJournal(ev.kept)
		carriedNyaa = append(carriedNyaa, newNyaa...)
		carriedAB = append(carriedAB, newAB...)
		writes.nyaa, writes.ab = carriedNyaa, carriedAB

		// Only a row SeaDex lists now has a title the census decides, and only one
		// whose own title does not stand can take a tracker's, so only such rows are
		// due a harvest query.
		feeds := map[string][]journalItem{upstreamNyaa: pass.wanting(writes.nyaa), upstreamAB: pass.wanting(writes.ab)}
		if kind == FullPass {
			js.harvest, writes.cursor = w.harvest.harvestTitles(ctx, feeds, writes.titles, infoFor, prev.cursor)
		} else {
			// The other three harvest counters are ACTIONS, so a quick pass's zeros are true.
			js.harvest.pending = unharvestedCount(feeds, writes.titles)
		}
		// The harvested titles are decided on each item's whole holder set.
		audit.census = pass.census(writes.nyaa, writes.ab)
		applyTitles(writes.nyaa, writes.titles, audit)
		applyTitles(writes.ab, writes.titles, audit)
	}

	js.readsSkipped, js.readsInterrupted = check.skipped, check.interrupted

	// The reader serves the persisted order with no sort of its own, and an arr
	// walking an RSS feed stops at the first item older than its last sync, so a
	// new item appended at the tail would be unreachable.
	writes.nyaa, writes.ab = sortFeed(writes.nyaa), sortFeed(writes.ab)
	// The harvest cache keeps only the keys still journaled.
	writes.titles = retainTitles(writes.titles, writes.nyaa, writes.ab)

	snap := buildSnapshot(&prev, &writes)
	if err := w.publicationLogPersistable(&snap, kind); err != nil {
		return err
	}
	if err := w.persist(ctx, &snap); err != nil {
		return err
	}
	// Only after persist: a refused snapshot leaves the previous journal served,
	// and a key still in it must stay reported.
	w.retainPackWarned(snap.NyaaFeed, snap.ABFeed)
	w.logPass(&snap, ev, &js, len(entries), kind)
	return nil
}

// publicationLogPersistable applies the publication log's caps to the snapshot
// this pass built, and reports an error when it may NOT be written. Growth is the
// only way to cross either cap, and the answer is the same for both passes: keep
// the last-good feed.json and fail the pass so the cycle reports degradation.
func (w *FeedWriter) publicationLogPersistable(snap *snapshot, kind Pass) error {
	if publicationLogWithinLimits(snap.Published) && publicationLogEntriesWithinDecodeCap(len(snap.Published)) {
		return nil
	}
	w.log.Warn("indexer publication log crossed its decode caps; the last-good feed snapshot is kept unchanged - remove feed.json to re-baseline",
		"scope", kind.name(), "entries", len(snap.Published), "max_entries", maxSnapshotMapEntries)
	return fmt.Errorf("indexer: publication log exceeds its decode caps (%d entries, max %d): snapshot not written",
		len(snap.Published), maxSnapshotMapEntries)
}

// logPass emits the one completion line both passes share. The scope attribute
// is what an operator reads to tell a reconcile from a tick.
func (w *FeedWriter) logPass(snap *snapshot, ev *passEvidence, js *journalStats, inputEntries int, kind Pass) {
	w.log.Info("indexer feed snapshot written",
		"scope", kind.name(),
		"input_entries", inputEntries, "curated_entries", len(ev.kept),
		"owners", len(snap.Owners),
		"nyaa_feed", len(snap.NyaaFeed), "ab_feed", len(snap.ABFeed),
		"warned_excluded", len(ev.warned.keys),
		"journal_new", js.added, "journal_pruned", js.pruned, "journal_dropped", js.dropped,
		"journal_warned_dropped", js.warned,
		"journal_stored_decurated", js.storedDecurated,
		"journal_stored_unrenderable", js.storedUnrenderable,
		"journal_clock_rebased", js.rebased,
		"skipped_unresolvable", js.unresolvable,
		"title_reads_skipped", js.readsSkipped, "title_reads_interrupted", js.readsInterrupted,
		"ab_releases_skipped", js.abSkippedNoPasskey,
		"published", len(snap.Published),
		"harvest_queries", js.harvest.queries, "harvest_matched", js.harvest.matched,
		"harvest_rejected", js.harvest.rejected, "harvest_pending", js.harvest.pending)
	if js.abSkippedNoPasskey > 0 && w.enablement.enabled(upstreamAB) {
		// The nudge fires on BOTH paths so the operator learns why the AB feed is
		// empty from the pass that met the releases. Nothing is published for a
		// release the app could not hand an arr, so the count is recoverable: the
		// releases journal as new once the passkey arrives.
		w.log.Warn("ab RSS feed empty of grabbable links: set indexer.ab_passkey to serve AnimeBytes releases",
			"ab_releases_skipped", js.abSkippedNoPasskey)
	}
}
