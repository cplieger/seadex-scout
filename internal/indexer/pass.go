package indexer

import (
	"context"
	"crypto/sha256"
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

// listsHash reports whether a current listing carries hash, by its identity.
func (e *passEvidence) listsHash(hash string) bool {
	h := validInfoHash(hash)
	return h != "" && len(e.groups[e.ids.of("", h)]) > 0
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

// ownershipMemo is the ownership's memo between passes: each listing's
// planned candidates and the checks a pass finished on them, by the
// listing's digest. The ownership pass is its one writer and reader, and
// keeps the listings of the last pass only. It holds no candidate's reader
// (withoutReaders) and is never persisted: it lives in one process, so the
// title policy and the reader copy cannot change under it, and a restart
// starts it empty.
type ownershipMemo struct {
	listings map[listingDigest]listingChecks
	// specials is the season-0 twin checks a pass finished, by
	// s0Decision.memoKey.
	specials map[string]titleOutcome
}

// ownership reads the PRESENT fact off a pass's entries (ev.kept): each
// entry's records, one per release it contributes, with that entry's OWN
// isBest vote and TVDB id. Records and candidates are planned before any read
// (plan, candidateVotes.with); a check runs only while its identity's votes
// can still change a lookup (readFreeVotes.settled); a refused twin check,
// or a swap check that did not approve, vetoes them (vetoEmpty), and a twin
// check that did not finish leaves the twin undecided. m keeps the checks,
// never the votes.
func (m *ownershipMemo) ownership(c *titleCheck, ev *passEvidence, infoFor EntryInfoFunc) map[string][]ownedRelease {
	planned, listings := m.plan(ev, infoFor)
	votes := newReadFreeVotes(planned)
	out := make(map[string][]ownedRelease, len(ev.kept))
	for i := range planned {
		p := &planned[i]
		twinSettled, swapSettled := votes.settled(p)
		twinLeft := !twinSettled && p.decideTwin(c, m.specials) == titleRefused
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
		votes.vetoEmpty(p, twinLeft, swapLeft)
		out[p.owner] = append(out[p.owner], p.r)
	}
	m.listings = make(map[listingDigest]listingChecks, len(listings))
	for d, l := range listings {
		m.listings[d] = l.checks.withoutReaders()
	}
	m.specials = finishedSpecials(ev.s0)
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

// listingChecks is a listing's twin and swap checks.
type listingChecks struct {
	twin, swap listingCheck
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

// build makes l's candidates from its listing (listingTwin,
// swapCandidate), keeping any outcome its checks hold: a listing's
// candidates are the same on every pass its digest is.
func (l *plannedListing) build(t *seadex.Torrent, info *EntryInfo) {
	k := &l.checks
	k.twin.cand, _ = listingTwin(t, info)
	k.swap.cand = swapCandidate(t, info)
	l.built = true
}

// plannedOwner is one owner record before any read: the fields that need
// none, its listing's checks, the torrent and entry they come from, and its
// release identity (root) with that identity's season-0 decision.
type plannedOwner struct {
	t     *seadex.Torrent
	l     *plannedListing
	s0    *s0Decision
	owner string
	root  string
	r     ownedRelease
	info  EntryInfo
}

// plan builds every owner record of ev.kept with no read, and each listing's
// checks once (from the memo where the listing is unchanged). A torrent with
// no tracker key and no hash gives no record: nothing a search can match on,
// so nothing to own.
func (m *ownershipMemo) plan(ev *passEvidence, infoFor EntryInfoFunc) (planned []plannedOwner, listings map[listingDigest]*plannedListing) {
	listings = map[listingDigest]*plannedListing{}
	for i := range ev.kept {
		owner, info := ownerKey(ev.kept[i].AniListID), infoFor(ev.kept[i].AniListID)
		for j := range ev.kept[i].Torrents {
			t := &ev.kept[i].Torrents[j]
			veto := seasonVetoOf(t.Files)
			p := plannedOwner{t: t, owner: owner, info: info, r: ownedRelease{
				Key: trackerKey(t.Tracker, t.URL), Hash: validInfoHash(t.InfoHash), TvdbID: info.TvdbID,
				IsBest: t.IsBest, TitlePolicy: titlePolicyVersion, NonFilm: info.Kind != KindMovie,
				RefutesSeason: veto.count, SeveralSeasons: veto.seasons,
			}}
			if p.r.Key == "" && p.r.Hash == "" {
				continue
			}
			p.root = ev.ids.of(p.r.Key, p.r.Hash)
			p.s0 = ev.seasonZero(p.root, infoFor)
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

// decideTwin sets p's twin and returns its outcome: for a specials identity
// the decision's (s0Decision.twinOf, with the memo of earlier passes), with
// the special fields beside an approved one; else its listing's check
// (decide). A check that did not finish leaves this owner's twin undecided
// for the pass, its candidate kept for the fold's agreement alone: the record
// casts an unresolved vote in its identity's twin vote (TwinUndecided).
func (p *plannedOwner) decideTwin(c *titleCheck, memo map[string]titleOutcome) titleOutcome {
	var title string
	var o titleOutcome
	if p.s0.specials {
		title, o = p.s0.twinOf(c, memo)
	} else {
		o, title = p.decide(c, &p.l.checks.twin), p.l.checks.twin.cand.title
	}
	switch o {
	case titleDeferred:
		p.r.SonarrTitle, p.r.TwinUndecided = title, true
	case titleOK:
		p.r.SonarrTitle = title
		// Only a special gets special fields: answerSpecial serves season-0
		// searches, and a positive-season item answers none. The decode's
		// rule (dropUnservableTwin) decides what is kept, so a reload serves
		// the specials this pass installs.
		if p.s0.specials {
			r := &p.r
			r.TwinFirst, r.TwinLast, r.TwinSeries = p.s0.run.first, p.s0.run.last, p.s0.series
			r.URL, r.Size = classify.PublishURL(p.t), payload.TotalSize(p.t.Files)
			r.dropUnservableTwin()
		}
	}
	return o
}

// readFreeVotes is each release identity's twin and swap vote over its
// records' candidates before any read (titleVote.addCandidate), and over the
// checks that left a title empty since (vetoEmpty), grouped as projectCuration
// groups the records: by identity.
type readFreeVotes struct {
	byIdentity map[string]candidateVotes
}

// candidateVotes is one identity's twin and swap votes.
type candidateVotes struct{ twin, swap titleVote }

func newReadFreeVotes(planned []plannedOwner) readFreeVotes {
	v := readFreeVotes{byIdentity: make(map[string]candidateVotes, len(planned))}
	for i := range planned {
		p := &planned[i]
		v.byIdentity[p.root] = v.byIdentity[p.root].with(p)
	}
	return v
}

// with adds p's candidates: a specials identity's twin is its decision's
// (none, which vetoes, unless the holders agree), and a record its decision
// lets place nothing has no swap.
func (cv candidateVotes) with(p *plannedOwner) candidateVotes {
	twin, swap := &p.l.checks.twin.cand, &p.l.checks.swap.cand
	if p.s0.specials {
		twin = &p.s0.twin
	}
	if !p.s0.mayPlace() {
		swap = &candidate{}
	}
	cv.twin.addCandidate(twin)
	cv.swap.addCandidate(swap)
	return cv
}

// vetoEmpty folds into p's identity's votes the checks of p that left its
// twin or its swap title empty, as lookup folds the record
// (foldOwnerIntoSignal): an empty title vetoes the vote, so a later holder of
// that identity is settled. A twin left undecided is not folded: its
// candidate is already in the vote, and its unresolved flag vetoes nothing.
func (v readFreeVotes) vetoEmpty(p *plannedOwner, twin, swap bool) {
	if !twin && !swap {
		return
	}
	cv := v.byIdentity[p.root]
	if twin {
		cv.twin.add("")
	}
	if swap {
		cv.swap.add("")
	}
	v.byIdentity[p.root] = cv
}

// settled reports, for p's twin and for its swap title, whether its
// identity's vote is already vetoed, so no check of p can change what a
// lookup gives: lookup folds every record of the identity a result reaches.
// A settled check is not made, its title left "".
func (v readFreeVotes) settled(p *plannedOwner) (twin, swap bool) {
	cv := v.byIdentity[p.root]
	return cv.twin.vetoed(), cv.swap.vetoed()
}

// run is the one pass. The harvest is the only step a quick pass skips.
func (w *FeedWriter) run(ctx context.Context, entries []seadex.Entry, info FeedInfo, kind Pass) error {
	infoFor := entryInfoFunc(info.Entry)
	prev, err := w.loadPrevious(ctx)
	if err != nil {
		return err
	}

	ev := newEvidence(entries, w.tags)
	// The ownership and the journal read under budgets of their own, so cold
	// ownership work never spends the journal's reads or its time.
	owned := newTitleCheck(ctx, w.reads)
	journaled := newTitleCheck(ctx, w.reads)
	now := w.now()
	var js journalStats
	writes := passWrites{
		owners:    w.memo.ownership(owned, ev, infoFor),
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

		// Only a row SeaDex lists now has a title the census decides, so only
		// such rows are due a harvest query.
		feeds := map[string][]journalItem{upstreamNyaa: pass.listed(writes.nyaa), upstreamAB: pass.listed(writes.ab)}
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
