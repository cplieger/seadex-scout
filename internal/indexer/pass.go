package indexer

import (
	"context"
	"crypto/sha256"
	"fmt"
	"strings"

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
// indexed by journal key and by info hash, and the warned closure over all of
// them. The input is the whole catalogue, so a key absent from it is absent
// from SeaDex.
type passEvidence struct {
	cur    map[string][]curatedRef
	byHash map[string][]curatedRef
	warned warnedSet
	kept   []seadex.Entry
}

// newEvidence builds the evidence for one pass over entries and the carried
// journals. The warned closure spans every entry because warning identity is
// transitive across occurrences: SeaDex lists one release on two trackers with
// a shared info hash and the `broken` tag on one occurrence only, and
// filtering each torrent alone would journal the untagged twin and record its
// identity in the never-pruned publication log, after which it can never be
// re-admitted. It also spans each carried item's proof hash as this pass's
// listings leave it (proofOf), so RSS and search retract one identity.
func newEvidence(entries []seadex.Entry, tags tagfilter.Filter, carried ...[]journalItem) *passEvidence {
	listed := indexCurated(entries)
	proofs := make(map[string]string)
	for _, feed := range carried {
		for i := range feed {
			if proof := proofOf(feed[i].Proof, listed[feed[i].Key]); proof != "" {
				proofs[feed[i].Key] = proof
			}
		}
	}
	kept, warned := splitCurationWarned(entries, tags, proofs)
	// The by-hash index is built over the SAME kept set as the key-grouped one,
	// so the RSS folds and the search projection see one owner set per identity.
	return &passEvidence{kept: kept, cur: indexCurated(kept), byHash: indexCuratedByHash(kept), warned: warned}
}

// hashRefs returns the occurrences carrying one bare info hash: the second
// identity signal, the half a key-grouped index cannot see.
func (e *passEvidence) hashRefs(hash string) []curatedRef { return e.byHash[hash] }

// proofHolders returns the occurrences carrying proof, a journal item's proof
// hash; none for an item with no proof hash.
func (e *passEvidence) proofHolders(proof string) []curatedRef {
	if proof == "" {
		return nil
	}
	return e.byHash[proof]
}

// ownershipMemo is the ownership's memo between passes: each listing's
// planned candidates and the checks a pass finished on them, by the
// listing's digest. The ownership pass is its one writer and reader, and
// keeps the listings of the last pass only. It holds no candidate's reader
// (withoutReaders) and is never persisted: it lives in one process, so the
// title policy and the reader copy cannot change under it, and a restart
// starts it empty.
type ownershipMemo struct {
	listings map[listingDigest]listingChecks
}

// ownership reads the PRESENT fact off a pass's entries: each entry's records,
// one per release it contributes, with that entry's OWN isBest vote and TVDB
// id, so two entries listing one torrent give two records and the fold across
// owners can see a contested id. Records and candidates are planned before
// any read (plan); a check runs only while its signals' votes can still
// change a lookup (readFreeVotes.settled), and one that leaves its title
// empty is folded into them (abstain). m keeps the checks, never the votes.
func (m *ownershipMemo) ownership(c *titleCheck, entries []seadex.Entry, infoFor EntryInfoFunc) map[string][]ownedRelease {
	planned, listings := m.plan(entries, infoFor)
	votes := newReadFreeVotes(planned)
	out := make(map[string][]ownedRelease, len(entries))
	for i := range planned {
		p := &planned[i]
		twinSettled, swapSettled := votes.settled(&p.r)
		twinLeft := !twinSettled && p.decideTwin(c) == titleRefused
		// A swap title whose check did not finish is left empty, as a refused
		// one is: a search that serves this owner's original serves it under
		// the tracker title. The swap title decides no routing.
		swapLeft := false
		if !swapSettled {
			if p.decide(c, &p.l.checks.swap) == titleOK {
				p.r.Title = p.l.checks.swap.cand.title
			} else {
				swapLeft = true
			}
		}
		votes.abstain(&p.r, twinLeft, swapLeft)
		out[p.owner] = append(out[p.owner], p.r)
	}
	m.listings = make(map[listingDigest]listingChecks, len(listings))
	for d, l := range listings {
		m.listings[d] = l.checks.withoutReaders()
	}
	return out
}

// listingDigest identifies a listing (one torrent as the pass kept it) with
// its entry's EntryInfo: what its candidates and checks are computed from.
type listingDigest [sha256.Size]byte

// digestListing hashes both in Go syntax (%#v). For today's types, whose
// fields are strings, integers, booleans and slices of those, that spells
// every field and quotes text byte for byte, so a new field of those kinds is
// covered with no change here. A pointer, map or interface field, or a
// GoString or Format method, changes what the spelling holds: review this
// encoding before adding one.
func digestListing(t *seadex.Torrent, info *EntryInfo) listingDigest {
	h := sha256.New()
	fmt.Fprintf(h, "%#v\n%#v", *t, *info)
	var d listingDigest
	h.Sum(d[:0])
	return d
}

// listingChecks is a listing's twin and swap checks with the twin's run.
type listingChecks struct {
	twin, swap  listingCheck
	first, last int
}

// listingCheck is one candidate and, once a check of it finished (this
// pass or one before it), the outcome: titleOK or titleRefused, never
// titleDeferred, so a deferral is retried.
type listingCheck struct {
	cand    candidate
	done    bool
	outcome titleOutcome
}

// withoutReaders is l as the memo keeps it: no candidate keeps its reader,
// which is code bound to its own title and show text.
func (l *listingChecks) withoutReaders() listingChecks {
	k := *l
	k.twin.cand.reads, k.swap.cand.reads = nil, nil
	return k
}

// plannedListing is one listing's checks in a pass, shared by every owner
// record that holds the listing, so a check one record finished decides it
// for the others. built reports whether its candidates are this pass's, with
// their readers; ones the memo kept have none.
type plannedListing struct {
	checks listingChecks
	built  bool
}

// build makes l's candidates from its listing (twinCandidate,
// swapCandidate), keeping any outcome its checks hold: a listing's
// candidates are the same on every pass its digest is.
func (l *plannedListing) build(t *seadex.Torrent, info *EntryInfo) {
	k := &l.checks
	k.twin.cand, k.first, k.last, _ = twinCandidate(t, info)
	k.swap.cand = swapCandidate(t, info)
	l.built = true
}

// plannedOwner is one owner record before any read: the fields that need
// none, its listing's checks, and the torrent and entry they come from.
type plannedOwner struct {
	t     *seadex.Torrent
	l     *plannedListing
	owner string
	r     ownedRelease
	info  EntryInfo
}

// plan builds every owner record of entries with no read, and each listing's
// checks once (from the memo where the listing is unchanged). A torrent with
// no tracker key and no hash gives no record: nothing a search can match on,
// so nothing to own.
func (m *ownershipMemo) plan(entries []seadex.Entry, infoFor EntryInfoFunc) (planned []plannedOwner, listings map[listingDigest]*plannedListing) {
	listings = map[listingDigest]*plannedListing{}
	for i := range entries {
		owner, info := ownerKey(entries[i].AniListID), infoFor(entries[i].AniListID)
		for j := range entries[i].Torrents {
			t := &entries[i].Torrents[j]
			p := plannedOwner{t: t, owner: owner, info: info, r: ownedRelease{
				Key: trackerKey(t.Tracker, t.URL), Hash: validInfoHash(t.InfoHash), TvdbID: info.TvdbID,
				IsBest: t.IsBest, TitlePolicy: titlePolicyVersion, NonFilm: info.Kind != KindMovie,
			}}
			if p.r.Key == "" && p.r.Hash == "" {
				continue
			}
			d := digestListing(t, &info)
			if p.l = listings[d]; p.l == nil {
				p.l = &plannedListing{}
				if prior, ok := m.listings[d]; ok {
					p.l.checks = prior
				} else {
					p.l.build(t, &info)
				}
				listings[d] = p.l
			}
			planned = append(planned, p)
		}
	}
	return planned, listings
}

// decide is k's outcome: the one a pass finished, else its candidate's
// verdict, its candidates built first where the memo kept them.
func (p *plannedOwner) decide(c *titleCheck, k *listingCheck) titleOutcome {
	if k.done {
		return k.outcome
	}
	if !p.l.built {
		p.l.build(p.t, &p.info)
	}
	o := k.cand.verdict(c)
	if o != titleDeferred {
		k.done, k.outcome = true, o
	}
	return o
}

// decideTwin sets p's twin from its check's outcome (decide) and returns
// it. A check that did not finish leaves this owner's twin undecided for the
// pass, its candidate kept for the fold's agreement alone: the record casts
// an unresolved vote in the twin vote of each identity it holds
// (TwinUndecided).
func (p *plannedOwner) decideTwin(c *titleCheck) titleOutcome {
	k := &p.l.checks
	o := p.decide(c, &k.twin)
	switch o {
	case titleDeferred:
		p.r.SonarrTitle, p.r.TwinUndecided = k.twin.cand.title, true
	case titleOK:
		p.r.SonarrTitle = k.twin.cand.title
		// Only a special whose twin is approved gets special fields:
		// answerSpecial serves season-0 searches, and a positive-season item
		// answers none. The decode's rule (dropUnservableTwin) decides what is
		// kept, so a reload serves the specials this pass installs.
		if p.info.TwinSeason == 0 {
			r := &p.r
			r.TwinFirst, r.TwinLast = k.first, k.last
			r.TwinSeries, r.URL, r.Size = strings.TrimSpace(p.info.SeriesTitle), classify.PublishURL(p.t), payload.TotalSize(p.t.Files)
			r.dropUnservableTwin()
		}
	}
	return o
}

// readFreeVotes is each identity signal's twin and swap vote over its
// records' candidates before any read (titleVote.addCandidate), and over the
// checks that left a title empty since (abstain), grouped as projectCuration
// groups the records: by tracker key and by info hash.
type readFreeVotes struct {
	byKey, byHash map[string]candidateVotes
}

// candidateVotes is one identity signal's twin and swap votes.
type candidateVotes struct{ twin, swap titleVote }

func newReadFreeVotes(planned []plannedOwner) readFreeVotes {
	v := readFreeVotes{byKey: make(map[string]candidateVotes, len(planned)), byHash: make(map[string]candidateVotes, len(planned))}
	for i := range planned {
		p := &planned[i]
		if p.r.Key != "" {
			v.byKey[p.r.Key] = v.byKey[p.r.Key].with(p)
		}
		if p.r.Hash != "" {
			v.byHash[p.r.Hash] = v.byHash[p.r.Hash].with(p)
		}
	}
	return v
}

func (cv candidateVotes) with(p *plannedOwner) candidateVotes {
	cv.twin.addCandidate(&p.l.checks.twin.cand)
	cv.swap.addCandidate(&p.l.checks.swap.cand)
	return cv
}

// abstain folds into the votes of r's signals the checks of r that left its
// twin or its swap title empty, as lookup folds r (foldOwnerIntoSignal): an
// empty title abstains, so a later holder of a signal it vetoes is settled.
// A twin left undecided is not folded: its candidate is already in the vote,
// and its unresolved flag vetoes nothing.
func (v readFreeVotes) abstain(r *ownedRelease, twin, swap bool) {
	if !twin && !swap {
		return
	}
	fold := func(votes map[string]candidateVotes, id string) {
		if id == "" {
			return
		}
		cv := votes[id]
		if twin {
			cv.twin.add("")
		}
		if swap {
			cv.swap.add("")
		}
		votes[id] = cv
	}
	fold(v.byKey, r.Key)
	fold(v.byHash, r.Hash)
}

// settled reports, for r's twin and for its swap title, whether the vote of
// every identity signal r holds is already vetoed, so no check of r can change
// what a lookup gives: lookup merges the signals a result carries, and a
// result may carry one alone. A settled check is not made, its title left "".
func (v readFreeVotes) settled(r *ownedRelease) (twin, swap bool) {
	key, hash := v.byKey[r.Key], v.byHash[r.Hash]
	twin = (r.Key == "" || key.twin.vetoed()) && (r.Hash == "" || hash.twin.vetoed())
	swap = (r.Key == "" || key.swap.vetoed()) && (r.Hash == "" || hash.swap.vetoed())
	return twin, swap
}

// run is the one pass. The harvest is the only step a quick pass skips.
func (w *FeedWriter) run(ctx context.Context, entries []seadex.Entry, info FeedInfo, kind Pass) error {
	infoFor := entryInfoFunc(info.Entry)
	prev, err := w.loadPrevious(ctx)
	if err != nil {
		return err
	}

	ev := newEvidence(entries, w.tags, prev.nyaaFeed, prev.abFeed)
	// The ownership and the journal read under budgets of their own, so cold
	// ownership work never spends the journal's reads or its time.
	owned := newTitleCheck(ctx, w.reads)
	journaled := newTitleCheck(ctx, w.reads)
	now := w.now()
	var js journalStats
	writes := passWrites{
		owners:    w.memo.ownership(owned, ev.kept, infoFor),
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
			w: w, ev: ev, check: journaled, published: prev.published, publish: writes.published,
			infoFor: infoFor, nonAired: info.nonAiredOrder, js: &js, now: now,
		}
		// ONE audit value across both feeds, so its onset latch is per PASS.
		audit := titleAudit{check: journaled, report: w.packDisagreementReporter()}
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

		feeds := map[string][]journalItem{upstreamNyaa: writes.nyaa, upstreamAB: writes.ab}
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

	js.readsSkipped = owned.skipped + journaled.skipped
	js.readsInterrupted = owned.interrupted + journaled.interrupted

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
		"journal_withheld", withheldItems(snap.NyaaFeed, snap.ABFeed),
		"journal_clock_rebased", js.rebased,
		"skipped_unresolvable", js.unresolvable,
		"releases_held", js.held, "releases_deferred", js.deferred,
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
