package indexer

import (
	"cmp"
	"slices"
	"strings"
	"time"

	"github.com/cplieger/seadex-scout/internal/classify"
	"github.com/cplieger/seadex-scout/internal/payload"
	"github.com/cplieger/seadex-scout/internal/release"
	"github.com/cplieger/seadex-scout/internal/seadex"
)

// journalItem is one RSS-journal record (a stored item): the served wire
// item plus the journal bookkeeping the wire never carries.
type journalItem struct {
	FirstSeen time.Time `json:"-"`
	Key       string    `json:"-"`
	// SonarrWithheld is the gate that left the item with no Sonarr title when
	// it was rendered; "" when it has one or Sonarr takes the plain title.
	SonarrWithheld Withheld `json:"sonarr_withheld,omitempty"`
	item
	AniListID int `json:"al_id,omitempty"`
	// NonFilm is whether the entry whose title the item carries is not a film,
	// the one case the original reaches Sonarr (twinsFor). A stored item without
	// it reads as a film's title.
	NonFilm bool `json:"non_film,omitempty"`
}

// feedJournalMaxAge bounds how long the RSS feed serves a newly curated
// release. The arrs poll RSS on a minutes-scale sync interval, so 14 days
// survives a week-long arr outage while keeping the feed a recent-additions
// journal. The feed stops serving an item at this age (servedAt), and the next
// catalogue pass (a full check, a re-evaluate or a save re-judge's rebuild)
// deletes it and its harvested title; its identity stays in the ledger while
// SeaDex lists the release, so it re-enters as new only after SeaDex stops
// listing it and lists it again.
const feedJournalMaxAge = 14 * 24 * time.Hour

// curatedRef points at one occurrence of a curated torrent. A torrent can be
// attached to several SeaDex entries, so a journal key can map to multiple
// refs; renderJournalItem folds them (best-wins marker, category union).
type curatedRef struct {
	entry   *seadex.Entry
	torrent *seadex.Torrent
}

// servedAt reports whether the RSS feed serves it at now: until
// feedJournalMaxAge after it was journaled.
func (it *journalItem) servedAt(now time.Time) bool {
	return now.Sub(it.FirstSeen) <= feedJournalMaxAge
}

// journalPass owns one pass's journal-scoped collaborators: the curation evidence this
// pass holds, the loaded publication log, this pass's own publications, the entry-info lookup, the
// transition counters, and the pass clock.
type journalPass struct {
	w *FeedWriter
	// cfg is the configuration the pass captured.
	cfg       *UpstreamConfig
	ev        *curationEvidence
	published map[string]bool
	publish   map[string]bool
	infoFor   EntryInfoFunc
	js        *journalStats
	// forfeited is the pass's publication's (Publication).
	forfeited map[string]bool
	// carried holds the journal keys carryJournal kept. growJournal must not
	// journal one again: the ledger prune can delete a carried release's
	// identities, and a second item under one key would serve a GUID twice.
	carried map[string]bool
	now     time.Time
}

// journalKey returns a torrent's journal identity - its tracker key
// (nyaa:{id} / ab:{id}), the same stable id the search curation set and the
// harvest matching key on - or "" when the torrent has no parseable tracker
// id (such a torrent cannot be journaled: no download link is buildable
// either).
func journalKey(t *seadex.Torrent) string { return trackerKey(t.Tracker, t.URL) }

// identitySignals returns the CROSS-SCOPE identity forms of a curated
// torrent: its tracker key and its BARE info hash. This is the identity the
// curation-warned exclusion graph is built over (splitCurationWarned /
// sharesWarnedIdentity), where a warning against the bytes must retract every
// tracker listing of them - so the hash deliberately stays un-namespaced.
func identitySignals(t *seadex.Torrent) []string {
	var ids []string
	if k := journalKey(t); k != "" {
		ids = append(ids, k)
	}
	if h := validInfoHash(t.InfoHash); h != "" {
		ids = append(ids, h)
	}
	return ids
}

// publicationSignals returns the identity forms the publication log (the ledger)
// records for one curated torrent: its tracker key (already scope-namespaced) and its
// info hash NAMESPACED BY SCOPE.
func publicationSignals(scope string, t *seadex.Torrent) []string {
	var ids []string
	if k := journalKey(t); k != "" {
		ids = append(ids, k)
	}
	if h := validInfoHash(t.InfoHash); h != "" {
		ids = append(ids, scope+":h:"+h)
	}
	return ids
}

// baselinePublications collects every identity signal in the current curation
// set: what a BASELINE forfeits into the publication log so the journal only
// grows from curation genuinely newer than the baseline.
func baselinePublications(entries []seadex.Entry) map[string]bool {
	published := make(map[string]bool)
	for i := range entries {
		for j := range entries[i].Torrents {
			t := &entries[i].Torrents[j]
			scope := trackerScope(t.Tracker)
			if journalKey(t) == "" {
				// No journal key - an unsupported tail tracker, or a supported tracker
				// whose URL fails the ownership gate - so nothing is forfeited.
				continue
			}
			for _, id := range publicationSignals(scope, t) {
				published[id] = true
			}
		}
	}
	return published
}

// indexCurated groups the current catalogue's torrents by journal key, so the
// journal can re-render a carried item from its current source data and fold a
// torrent attached to several entries into one item.
func indexCurated(entries []seadex.Entry) map[string][]curatedRef {
	cur := make(map[string][]curatedRef)
	for i := range entries {
		for j := range entries[i].Torrents {
			t := &entries[i].Torrents[j]
			if k := journalKey(t); k != "" {
				cur[k] = append(cur[k], curatedRef{entry: &entries[i], torrent: t})
			}
		}
	}
	return cur
}

// indexCuratedByHash indexes the same occurrences by their BARE info hash, the
// second identity signal a curated release can carry. It exists because the
// key-grouped index above skips a holder that carries no tracker key at all, and
// without the hash union a fold misses that holder's vote on the rendered
// marker, categories and tvdb id.
func indexCuratedByHash(entries []seadex.Entry) map[string][]curatedRef {
	byHash := make(map[string][]curatedRef)
	for i := range entries {
		for j := range entries[i].Torrents {
			t := &entries[i].Torrents[j]
			if h := validInfoHash(t.InfoHash); h != "" {
				byHash[h] = append(byHash[h], curatedRef{entry: &entries[i], torrent: t})
			}
		}
	}
	return byHash
}

// tvdbVote folds the tvdb ids of every holder of one release identity into one
// answer, in THREE states, because two cannot hold "contradicted": a zero would
// conflate "no holder supplied an id" with "holders disagreed", and the second
// reads as abstention at the next fold. Holders-agree is decided once per
// identity, after every holder has been seen.
type tvdbVote struct {
	id       int
	conflict bool
}

// add records one holder's id. A non-positive id ABSTAINS (204 of the 206
// asymmetric identities are the parent-series-plus-unmapped-special shape this
// attribute exists to rescue, so absence must not veto); a second DIFFERENT
// positive sets the conflict bit.
func (v *tvdbVote) add(id int) {
	switch {
	case id <= 0:
	case v.id == 0:
		v.id = id
	case v.id != id:
		v.conflict = true
	}
}

// merge folds another holder set's vote into this one. The conflict bit travels
// with it, which is the whole point: a contested vote collapsed to an int before
// this fold would read as an abstention here, and an agreeing sibling signal would
// then publish an id its own holders contradict (the search render folds an item's
// hash signal and its tracker-key signal exactly this way).
func (v *tvdbVote) merge(other tvdbVote) {
	if other.conflict {
		v.conflict = true
	}
	v.add(other.id)
}

// resolve returns the id to render: none on a conflict, and none when no holder
// supplied one. Measured, the live catalogue has 0 conflicting identities, so the
// veto is future-safe rather than a live fix - it fails closed.
func (v tvdbVote) resolve() int {
	if v.conflict {
		return 0
	}
	return v.id
}

// renderedItem is one journal render plus the two facts the persisted item cannot
// carry: the three-state tvdb-id vote, collapsed by the caller once every holder
// has been seen, and whether an AnimeBytes occurrence was skipped for want of a
// passkey. The vote is deliberately NOT a field on journalItem - an unexported
// accumulator on a persisted item would make a carried-verbatim item and a
// re-rendered one compare unequal over state the wire does not carry.
type renderedItem struct {
	twin      twinVote
	item      journalItem
	vote      tvdbVote
	noPasskey bool
}

// scopeOfKey returns the tracker scope a journal key belongs to (the prefix of
// its "scope:id" form).
func scopeOfKey(key string) string {
	scope, _, _ := strings.Cut(key, ":")
	return scope
}

// journalIdentityMatches reports whether a journal item's stored GUID still
// proves its journal identity: a non-empty Key that the GUID resolves back
// to via trackerKeyFromURL. It is the ONE home of the journal's GUID-to-Key
// invariant, shared by the writer's carry gates and the reader's snapshot
// rebuild (servableItems): a cross-key, foreign-host, empty, or
// undecodable GUID must never authorize serving - or deriving a download
// link for - a different torrent than the persisted curation binding names.
func journalIdentityMatches(it *journalItem) bool {
	return it.Key != "" && trackerKeyFromURL(it.GUID) == it.Key
}

// renderJournalItem materializes the journal item for key from its current curated
// occurrences: synthesis from the first RENDERABLE occurrence in ascending AniList-ID
// order, then best-wins on the marker and category union across all of them (a torrent
// attached to several entries must not render conflicting duplicates).
func (w *FeedWriter) renderJournalItem(key string, refs []curatedRef, hashRefs hashLookup, infoFor EntryInfoFunc, passkey string) (rendered renderedItem, ok bool) {
	ordered := slices.Clone(refs)
	// The order must be total: two occurrences of one key can share an AniList id
	// (a duplicated trs relation row on one record), and a stable sort would then
	// let catalogue order pick the synthesized one.
	slices.SortStableFunc(ordered, func(a, b curatedRef) int {
		return cmp.Or(
			cmp.Compare(a.entry.AniListID, b.entry.AniListID),
			cmp.Compare(a.torrent.URL, b.torrent.URL),
			cmp.Compare(a.torrent.InfoHash, b.torrent.InfoHash),
			cmp.Compare(a.torrent.Tracker, b.torrent.Tracker),
			cmp.Compare(
				synthesizeTitle(a.torrent, infoFor.ref(a.entry.AniListID)),
				synthesizeTitle(b.torrent, infoFor.ref(b.entry.AniListID)),
			),
			cmp.Compare(payload.TotalSize(a.torrent.Files), payload.TotalSize(b.torrent.Files)),
		)
	})
	for _, occ := range ordered {
		dl, resolved, linkless := journalLink(occ.torrent, passkey)
		if linkless {
			// Reported for the operator nudge; nothing is published, so the
			// release journals as new once the passkey arrives.
			rendered.noPasskey = true
		}
		if !resolved {
			continue
		}
		info := infoFor.ref(occ.entry.AniListID)
		it := journalItem{
			Title:                synthesizeTitle(occ.torrent, info),
			GUID:                 classify.PublishURL(occ.torrent),
			InfoURL:              entryURL(occ.entry.AniListID),
			DownloadURL:          dl,
			InfoHash:             validInfoHash(occ.torrent.InfoHash),
			DownloadVolumeFactor: dvfAlt,
			Size:                 payload.TotalSize(occ.torrent.Files),
			Key:                  key,
			AniListID:            occ.entry.AniListID,
			NonFilm:              info.Kind != KindMovie,
		}
		if it.Title == "" {
			// No episode files and no release group on this occurrence: an
			// arr cannot parse or match a title-less item, so try the next
			// occurrence (counted as unresolvable only when all fail).
			continue
		}
		if !journalIdentityMatches(&it) {
			// An unpublishable page URL that still passes trackerKey would journal an
			// item every reader load drops as undecodable.
			continue
		}
		rendered.vote, rendered.twin = foldRefs(&it, refs, hashRefs, infoFor)
		if !validPersistedItem(&it) {
			// An oversized external value is unservable: XML escaping could amplify
			// it past the memory budget (maxPersistedFieldBytes).
			continue
		}
		rendered.item = it
		return rendered, true
	}
	return rendered, false
}

// journalLink resolves the download link for one journal render under the
// pass's passkey, splitting the AnimeBytes-passkey case out of plain
// unresolvability.
func journalLink(t *seadex.Torrent, passkey string) (dl string, ok, linkless bool) {
	// UnusableABPasskey owns the passkey test; downloadURLForScope applies it for
	// the first arm.
	scope := trackerScope(t.Tracker)
	if dl, resolved := downloadURLForScope(scope, t.URL, passkey); resolved {
		return dl, true, false
	}
	if scope == upstreamAB && UnusableABPasskey(passkey) && resolvableForScope(scope, t.URL) {
		return "", false, true
	}
	return "", false, false
}

// hashLookup returns the curated occurrences that carry one bare info hash. It is
// the second half of a journal identity's owner set; nil is legal and means the
// caller has no hash index (the folds then see the key occurrences alone).
type hashLookup func(hash string) []curatedRef

// foldRefs applies the order-independent folds across every HOLDER of this
// torrent's identity: best-wins on the download-volume-factor marker, the
// category union, and the two votes it returns for the caller to collapse once
// every holder has been seen - the tvdb id and the Sonarr item title.
//
// All of them see the union of the KEY's occurrences and those sharing only its
// bare HASH: the key-grouped index skips a holder with no tracker key, so
// without the hash union a fold misses that holder's vote.
func foldRefs(it *journalItem, refs []curatedRef, hashRefs hashLookup, infoFor EntryInfoFunc) (tvdbVote, twinVote) {
	var vote tvdbVote
	var twin twinVote
	for _, ref := range holdersOf(it, refs, hashRefs) {
		if ref.torrent.IsBest {
			it.DownloadVolumeFactor = dvfBest
		}
		info := infoFor(ref.entry.AniListID)
		vote.add(info.TvdbID)
		twin.offer(twinOffer(ref.torrent, &info))
		foldHolderCategories(it, &info)
	}
	// The union above appends in catalogue order, which is the one input
	// renderJournalItem's sort exists to neutralize: without a canonical order a
	// torrent attached to both a movie and a series entry persists and serves its
	// categories in whichever order PocketBase returned the relation in.
	slices.Sort(it.Categories)
	return vote, twin
}

func foldHolderCategories(it *journalItem, info *EntryInfo) {
	for _, c := range categoriesFor(info.Kind == KindMovie) {
		if !slices.Contains(it.Categories, c) {
			it.Categories = append(it.Categories, c)
		}
	}
}

// stampTwin collapses the Sonarr item vote onto the item, its title or the gate
// that withheld one, once, after every holder has been seen and after the
// item's GUID is final (the twin GUID derives from it).
func stampTwin(it *journalItem, twin twinVote) {
	if title := twin.resolve(); title != "" {
		it.SonarrTitle = title
		it.SonarrGUID = twinGUID(it.GUID)
		return
	}
	it.SonarrWithheld = twin.why()
}

// holdersOf returns the item's whole holder set: the occurrences the pass grouped
// under its journal KEY, plus the ones that share only its bare info HASH.
func holdersOf(it *journalItem, refs []curatedRef, hashRefs hashLookup) []curatedRef {
	if hashRefs == nil || it.InfoHash == "" {
		return refs
	}
	var extra []curatedRef
	for _, ref := range hashRefs(it.InfoHash) {
		if journalKey(ref.torrent) == it.Key {
			// Already one of the key occurrences above.
			continue
		}
		extra = append(extra, ref)
	}
	if len(extra) == 0 {
		return refs
	}
	// Clone rather than append into the evidence's own slice: refs is the pass's
	// index entry and every other reader of that key sees it.
	return append(slices.Clone(refs), extra...)
}

// journalStats counts one pass's journal transitions for the pass log
// line. abSkippedNoPasskey counts the AnimeBytes releases this pass could not
// turn into a grabbable link because no indexer.ab_passkey is configured (they
// are NOT journaled and nothing is published for them - see journalLink - so
// they journal as new once the passkey arrives); it keeps its name because the
// pass WARN publishes it as
// ab_releases_skipped, the attribute an operator's log queries already read.
type journalStats struct {
	harvest            harvestStats
	added              int
	addedAB            int
	pruned             int
	dropped            int
	warned             int
	rebased            int
	unresolvable       int
	abSkippedNoPasskey int
	// storedDecurated counts the items kept on their stored render because the
	// torrent has left SeaDex's curation set - the state this app's runbook
	// calls an expected steady state for up to feedJournalMaxAge, and the one
	// number an operator diagnosing "the feed lists it, the site does not" needs.
	storedDecurated int
	// storedUnrenderable counts the items kept on their stored render while
	// STILL curated, because every current occurrence failed to render. It is the
	// carry-path twin of unresolvable: without it a systematic upstream data
	// change freezes every carried render with no signal above Debug.
	storedUnrenderable int
}

// carryItem re-renders or prunes one carried journal item, updating js, and
// reports whether it survives into the rebuilt journal: clock/expiry
// (prepareCarriedItem), the scope and warned retractions, then refreshed
// (refreshCarriedItem) while curated or kept on its stored render
// (carryStoredItem) once de-curated.
func (p *journalPass) carryItem(it *journalItem, scope string) (journalItem, bool) {
	if !p.prepareCarriedItem(it) {
		return journalItem{}, false
	}
	if scopeOfKey(it.Key) != scope {
		// The feed an item was loaded into is its scope binding. A key naming another
		// tracker (only a corrupted row) would re-render with that tracker's link and
		// spend a harvest query on the wrong upstream.
		p.w.log.Debug("indexer journal item refused: key names another tracker scope",
			"key", it.Key, "feed_scope", scope, "cause", "scope-mismatch")
		p.js.dropped++
		return journalItem{}, false
	}
	if p.ev.retracts(it) {
		p.js.warned++
		return journalItem{}, false
	}
	if refs := p.ev.refs(it.Key); refs != nil {
		return p.refreshCarriedItem(it, refs)
	}
	kept, keptOK := p.carryStoredItem(it)
	if keptOK {
		p.js.storedDecurated++
	}
	return kept, keptOK
}

// prepareCarriedItem applies carryItem's clock-correction and expiry phase,
// reporting whether the item is still carryable: a future FirstSeen is rebased,
// and an item older than feedJournalMaxAge is pruned.
func (p *journalPass) prepareCarriedItem(it *journalItem) bool {
	// A FirstSeen ahead of the wall clock (a clock rollback, or a store
	// restored from a future-skewed host) would make the max-age check below
	// see a negative age and keep the item past the bounded journal window.
	if rebaseFutureFirstSeen(it, p.now) {
		p.js.rebased++
	}
	if p.now.Sub(it.FirstSeen) > feedJournalMaxAge {
		p.js.pruned++
		return false
	}
	return true
}

// rebaseFutureFirstSeen applies the clock-skew correction to a carried item:
// one whose FirstSeen sits ahead of now (a store restored from a future-skewed
// host) has BOTH its journal timestamp and its derived PubDate reset to now, so
// its remaining lifetime is bounded by feedJournalMaxAge and the served
// <pubDate> can never advertise a negative release age (an arr delay profile
// would otherwise hold the release indefinitely).
func rebaseFutureFirstSeen(it *journalItem, now time.Time) bool {
	if !it.FirstSeen.After(now) {
		return false
	}
	it.FirstSeen, it.PubDate = now, now
	return true
}

// carryStoredItem applies carryItem's DE-CURATED carry policy: an item whose
// torrent has left the curation set keeps its stored render, subject to the
// GUID-identity gate.
func (p *journalPass) carryStoredItem(it *journalItem) (journalItem, bool) {
	// The one arm with standing to refuse and no fresh render to heal from: the
	// snapshot derives the served download link from the GUID, so a GUID that no
	// longer proves this key would serve another torrent.
	if !journalIdentityMatches(it) {
		p.w.log.Debug("indexer journal item refused: stored GUID no longer proves its journal identity",
			"key", it.Key, "cause", "guid-identity")
		p.js.dropped++
		return journalItem{}, false
	}
	return *it, true
}

// refreshCarriedItem applies carryItem's still-curated carry policy: a fresh
// render (rerender). When it fails - for either reason - the item keeps its
// STORED render (carryStoredItem) rather than being dropped, since the ledger
// keeps the identity while SeaDex lists it, which makes a drop permanent.
func (p *journalPass) refreshCarriedItem(it *journalItem, refs []curatedRef) (journalItem, bool) {
	if fresh, ok := p.rerender(it, refs); ok {
		return fresh, true
	}
	// Both failure reasons take the same stance: keep the stored render, subject
	// to carryStoredItem's gates.
	kept, keptOK := p.carryStoredItem(it)
	if keptOK {
		p.js.storedUnrenderable++
	}
	return kept, keptOK
}

// rerender renders a carried item afresh from refs, every occurrence of its
// key, keeping its FirstSeen and, while it still proves its key, its GUID;
// false when no occurrence renders.
func (p *journalPass) rerender(it *journalItem, refs []curatedRef) (journalItem, bool) {
	rendered, ok := p.w.renderJournalItem(it.Key, refs, p.ev.hashRefs, p.infoFor, p.cfg.ABPasskey)
	if !ok {
		if !rendered.noPasskey {
			// The fresh render failed for an upstream DATA reason on every occurrence
			// (a title that no longer synthesizes, an unpublishable page URL, an
			// over-limit field).
			p.w.log.Debug("indexer journal item not re-rendered: still curated but no longer renderable",
				"key", it.Key, "cause", "render-unresolvable")
		}
		return journalItem{}, false
	}
	fresh := rendered.item
	// The votes are collapsed HERE, once, after every holder the render folded has
	// been seen.
	fresh.TvdbID = rendered.vote.resolve()
	fresh.FirstSeen = it.FirstSeen
	fresh.PubDate = it.FirstSeen
	// GUID is journal identity, not refreshable presentation: the arrs dedupe RSS
	// releases by GUID, so a SeaDex URL-text change on the same tracker identity (a
	// query param appended, scheme/casing normalized) must never mint a new GUID and
	// re-trigger a grab for an already-journaled torrent.
	if journalIdentityMatches(it) {
		fresh.GUID = it.GUID
	}
	// After the GUID is final: the twin GUID derives from it.
	stampTwin(&fresh, rendered.twin)
	return fresh, true
}

// carryJournal re-renders or prunes one scope's previous journal items against this
// pass's evidence.
func (p *journalPass) carryJournal(prevFeed []journalItem, scope string) []journalItem {
	kept := make([]journalItem, 0, len(prevFeed))
	if p.carried == nil {
		p.carried = map[string]bool{}
	}
	for i := range prevFeed {
		if it, ok := p.carryItem(&prevFeed[i], scope); ok {
			kept = append(kept, it)
			p.carried[it.Key] = true
		}
	}
	return kept
}

// growJournal adds the newly published torrents to the per-scope journals.
func (p *journalPass) growJournal(entries []seadex.Entry) (nyaa, ab []journalItem) {
	for i := range entries {
		for j := range entries[i].Torrents {
			it, scope, ok := p.journalIfNew(&entries[i].Torrents[j])
			if !ok {
				continue
			}
			it.FirstSeen, it.PubDate = p.now, p.now
			p.js.added++
			if scope == upstreamAB {
				p.js.addedAB++
				ab = append(ab, it)
			} else {
				nyaa = append(nyaa, it)
			}
		}
	}
	return nyaa, ab
}

// alreadyPublished reports whether any of a torrent's identity signals is
// already in the publication log - either from a previous pass or from earlier
// in THIS one, so two ENTRIES naming the same release cannot both journal it.
func (p *journalPass) alreadyPublished(ids []string) bool {
	for _, id := range ids {
		if p.published[id] || p.publish[id] {
			return true
		}
	}
	return false
}

// record adds a torrent's identity signals to this pass's publication set; a
// pass never removes one (only Publication.Write's Gone prune does).
func (p *journalPass) record(ids []string) {
	for _, id := range ids {
		p.publish[id] = true
	}
}

// journalIfNew applies growJournal's novelty test to one torrent and
// materializes its journal item when it is genuinely new and servable. It is
// the ONE site that decides what enters the publication log, and every arm below
// says which of the things it is doing: publishing, re-recording a release the
// journal already holds, baselining a disabled scope, or recording nothing.
func (p *journalPass) journalIfNew(t *seadex.Torrent) (it journalItem, scope string, ok bool) {
	scope = trackerScope(t.Tracker)
	key := journalKey(t)
	if key == "" {
		// No journal key: this torrent can never be journaled. Either its
		// tracker is unsupported - a tail tracker (AnimeTosho, RuTracker),
		// which trackerKey refuses outright - or the reason is an upstream
		// DATA defect on a supported tracker (a URL that fails the
		// tracker-ownership gate, or no stable identity at all - a configured
		// AnimeBytes record whose hash SeaDex redacts lands exactly here).
		if p.cfg.Enabled(scope) {
			p.js.unresolvable++
		}
		return journalItem{}, "", false
	}
	ids := publicationSignals(scope, t)
	if p.alreadyPublished(ids) {
		// Already served, so not new. Re-record every signal: a record that has
		// since gained a second identity form (an info hash SeaDex used to
		// redact) must be matched by either one next pass, and adding a signal
		// to an existing record is an APPEND like any other.
		p.record(ids)
		return journalItem{}, "", false
	}
	if !p.cfg.Enabled(scope) {
		// BASELINING a disabled scope, not recording a refusal - see
		// growJournal's doc for why this write is the one that keeps
		// re-enabling a tracker from re-broadcasting its whole catalogue. The
		// README's off switch: nothing is persisted for the release itself.
		p.record(ids)
		for _, id := range ids {
			p.forfeited[id] = true
		}
		return journalItem{}, "", false
	}
	if p.carried[key] {
		// SeaDex lists again a release the full check pruned from the ledger while
		// its item is still carried: the carried item, FirstSeen and GUID kept, is
		// its one journal item, and the ledger takes its identities back.
		p.record(ids)
		return journalItem{}, "", false
	}
	it, ok = p.newJournalItem(key)
	if !ok {
		// The render failed for an upstream DATA reason on a tracker the operator has
		// ENABLED (no parseable title, an unpublishable page URL, a field over the
		// persisted limits).
		return journalItem{}, "", false
	}
	p.record(ids)
	return it, scope, true
}

// newJournalItem renders one newly curated torrent into its journal item,
// updating the skip counters when it cannot be served: an AnimeBytes release the
// app cannot hand an arr for want of a passkey counts toward the operator nudge
// (nothing is journaled and nothing published - see journalLink - so the nudge's
// implied recovery actually happens when the passkey arrives), and an in-scope
// torrent with no parseable title counts as unresolvable so an upstream data
// change surfaces on the pass log line instead of silently shrinking the feed.
func (p *journalPass) newJournalItem(key string) (journalItem, bool) {
	rendered, ok := p.w.renderJournalItem(key, p.ev.refs(key), p.ev.hashRefs, p.infoFor, p.cfg.ABPasskey)
	if rendered.noPasskey {
		p.js.abSkippedNoPasskey++
	}
	if !ok {
		if !rendered.noPasskey {
			p.js.unresolvable++
		}
		return journalItem{}, false
	}
	it := rendered.item
	// Collapsed once, after every holder: a mid-fold int cannot hold a veto.
	// The twin is collapsed last, on the final GUID.
	it.TvdbID = rendered.vote.resolve()
	stampTwin(&it, rendered.twin)
	return it, true
}

// applyTitles upgrades each journal item's served title to its harvested real
// title when the cache holds one; items without a cached title keep their
// synthesized title (the permanent fallback). GUIDs never change with the
// title, so an upgrade cannot re-trigger a grab.
func applyTitles(items []journalItem, titles map[string]string, audit titleAudit) {
	for i := range items {
		t, ok := titles[items[i].Key]
		if !ok || t == "" {
			continue
		}
		served := audit.served(items[i].Key, t)
		items[i].Title = served
		// Re-applying an already-corrected title is a no-op: packFromTitle reads
		// its SxxExx token as episode evidence, so served returns it verbatim and
		// reports nothing.
		titles[items[i].Key] = served
	}
}

// packCensus is what ONE journal key's file list proves about its episode count
// (packEvidenceOf), plus the census's own single-episode marker - the token a
// correction splices into a title that wrongly claims a whole season - and the
// newest revision its payload files carry. The marker is meaningful only for
// packEvidenceSingle.
type packCensus struct {
	marker   string
	revision release.Revision
	evidence packEvidence
}

// titleAudit is applyTitles' title-vs-file-list cross-check, and the one place a
// provably-wrong season-pack claim is corrected: census holds the three-valued
// file evidence per journal key (censusPacks) and report is the per-rebuild
// diagnostic sink (FeedWriter.packDisagreementReporter). The zero value disables
// both - what a caller with no census to compare against passes (a baselined
// rebuild, whose journal is empty anyway).
type titleAudit struct {
	census map[string]packCensus
	report func(key string, titlePack, filesPack, corrected bool)
}

// served returns the title to serve for one upgraded item, reporting a
// disagreement between the harvested title and the release's own file list.
func (a titleAudit) served(key, title string) string {
	c, ok := a.census[key]
	if !ok {
		// This pass holds no file evidence for the key, so it is not entitled to judge
		// the title: serve what the cache holds, which is the title the app last SERVED
		// for it (applyTitles writes the served value back).
		return title
	}
	return revisedTitle(a.seasonServed(key, title, &c), c.revision)
}

// seasonServed is served's season-pack cross-check over one key's census.
func (a titleAudit) seasonServed(key, title string, c *packCensus) string {
	titlePack, known := packFromTitle(title)
	if !known {
		return title
	}
	switch {
	case titlePack && c.evidence == packEvidenceSingle:
		corrected, done := correctedTitle(title, c.marker)
		a.warn(key, true, false, done)
		return corrected
	case !titlePack && c.evidence == packEvidencePack && !titleNamesSeveralEpisodes(title):
		a.warn(key, false, true, false)
		return title
	default:
		return title
	}
}

// revisedTitle adds the payload's revision token right after a harvested
// title's season or episode token when the title reads an older revision than
// the newest payload file carries. It refuses when no token is followed by
// more text (the trailing-token rule on joinWithRevision), when the
// season-pack reading or the read version would come out different, or past
// the persisted-field cap that bounds every stored field.
func revisedTitle(title string, payloadRev release.Revision) string {
	token := payloadRev.Token()
	if token == "" || release.ParseTitleRevision(title).Version >= payloadRev.Version {
		return title
	}
	at, ok := seasonTokenEnd(title)
	if !ok || !strings.HasPrefix(title[at:], " ") || strings.TrimSpace(title[at:]) == "" {
		return title
	}
	revised := title[:at] + " " + token + title[at:]
	wasPack, wasKnown := packFromTitle(title)
	isPack, isKnown := packFromTitle(revised)
	if isPack != wasPack || isKnown != wasKnown || release.ParseTitleRevision(revised).Version != payloadRev.Version ||
		len(revised) > maxPersistedFieldBytes {
		return title
	}
	return revised
}

// seasonTokenEnd returns the offset right after a title's LAST season+episode
// token, else right after its season-only token, and whether either exists.
func seasonTokenEnd(title string) (int, bool) {
	if l := payload.LastSubmatchIndex(payload.EpisodeToken, title); l != nil {
		return l[3], true
	}
	if m := seasonOnlyTitle.FindStringSubmatchIndex(title); m != nil {
		return m[3], true
	}
	return 0, false
}

// warn reports one disagreement through the audit's sink, if it has one.
func (a titleAudit) warn(key string, titlePack, filesPack, corrected bool) {
	if a.report == nil {
		return
	}
	a.report(key, titlePack, filesPack, corrected)
}

// correctedTitle applies the season-token rewrite, refusing it when the marker
// is unreadable - defensively, since packEvidenceSingle guarantees a recognized
// token - or when the rewritten title would exceed the persisted-field cap that
// bounds every stored field (maxPersistedFieldBytes).
func correctedTitle(title, marker string) (string, bool) {
	corrected, ok := correctSeasonOnlyTitle(title, marker)
	if !ok || len(corrected) > maxPersistedFieldBytes {
		return title, false
	}
	return corrected, true
}

// censusPacks reads the three-valued file-list evidence (packEvidenceOf) for
// every journal key the PASS EVALUATED, so applyTitles can tell what a harvested
// title claims from what the release actually ships. It is reached through
// curationEvidence.census: a de-curated key is absent here and its title is
// carried instead.
func censusPacks(cur map[string][]curatedRef) map[string]packCensus {
	packs := make(map[string]packCensus, len(cur))
	for key, refs := range cur {
		var c packCensus
		revs := make([]release.Revision, 0, len(refs))
		for _, ref := range refs {
			if e := packEvidenceOf(ref.torrent); e > c.evidence {
				c.evidence = e
			}
			revs = append(revs, classify.PayloadRevision(ref.torrent.Files))
		}
		c.revision = release.NewestRevision(revs...)
		if c.evidence == packEvidenceSingle {
			c.marker = censusMarker(refs)
		}
		packs[key] = c
	}
	return packs
}

// censusMarker returns the single-episode marker a corrected title is built
// from: the smallest non-empty marker across the key's occurrences, so the
// choice cannot depend on catalogue order either (the occurrences are the same
// tracker torrent, so in practice they all name the same episode).
func censusMarker(refs []curatedRef) string {
	best := ""
	for _, ref := range refs {
		m := singleEpisodeMarker(ref.torrent.Files)
		if m == "" {
			continue
		}
		if best == "" || m < best {
			best = m
		}
	}
	return best
}

// retainTitles prunes the harvested-title cache to the keys still present in
// the journal feeds, so an aged-out or dropped item's cached title leaves with
// it (its publication record guarantees it can never return to need it).
func retainTitles(titles map[string]string, feeds ...[]journalItem) map[string]string {
	kept := make(map[string]string, len(titles))
	for _, feed := range feeds {
		for i := range feed {
			if t, ok := titles[feed[i].Key]; ok {
				kept[feed[i].Key] = t
			}
		}
	}
	return kept
}

// offerings is the feed offering of every release the pass evaluated and
// withholds from the feed or from Sonarr, by journal key; an absent key is
// offered.
func (p *journalPass) offerings() map[string]Offering {
	out := map[string]Offering{}
	for key := range p.ev.filtered() {
		out[key] = Offering{Feed: WithheldFiltered}
	}
	seen := map[string]bool{}
	entries := p.ev.entries()
	for i := range entries {
		for j := range entries[i].Torrents {
			t := &entries[i].Torrents[j]
			key := journalKey(t)
			if key == "" || seen[key] {
				continue
			}
			seen[key] = true
			var o Offering
			if _, _, linkless := journalLink(t, p.cfg.ABPasskey); linkless {
				o.Feed = WithheldUnobtainable
			} else {
				o.Sonarr = p.sonarrWithheld(key, validInfoHash(t.InfoHash))
			}
			if o != (Offering{}) {
				out[key] = o
			}
		}
	}
	return out
}

// sonarrWithheld is the gate that leaves key's Sonarr item untitled, folded
// over the same holders the render stamps (foldRefs), so it names why a
// release the journal does not hold is offered to Sonarr with no twin.
func (p *journalPass) sonarrWithheld(key, hash string) Withheld {
	probe := journalItem{Key: key, InfoHash: hash}
	_, twin := foldRefs(&probe, p.ev.refs(key), p.ev.hashRefs, p.infoFor)
	return twin.why()
}
