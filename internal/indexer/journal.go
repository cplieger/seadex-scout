package indexer

import (
	"cmp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/cplieger/seadex-scout/internal/classify"
	"github.com/cplieger/seadex-scout/internal/payload"
	"github.com/cplieger/seadex-scout/internal/release"
	"github.com/cplieger/seadex-scout/internal/seadex"
)

// journalItem is one persisted RSS-journal record: the served wire item plus the
// journal bookkeeping the wire never carries.
type journalItem struct {
	FirstSeen time.Time `json:"FirstSeen,omitzero"`
	Key       string    `json:"Key,omitempty"`
	item
	AniListID int `json:"AniListID,omitempty"`
	// NonFilm is whether the entry whose title the item carries is not a film,
	// the one case the original reaches Sonarr (twinsFor). A stored item without
	// it reads as a film's title.
	NonFilm bool `json:"NonFilm,omitempty"`
}

// feedJournalMaxAge bounds how long a newly curated release stays in the
// synthesized RSS journal. The arrs poll RSS on a minutes-scale sync interval,
// so 14 days is generous - it survives a week-long arr outage with margin -
// while keeping the feed a recent-additions journal rather than a catalogue
// re-broadcast. An aged-out item leaves the journal AND drops its cached
// harvested title; its identity stays in the never-pruned publication log, so
// it can never re-enter the journal as new.
const feedJournalMaxAge = 14 * 24 * time.Hour

// curatedRef points at one occurrence of a curated torrent. A torrent can be
// attached to several SeaDex entries, so a journal key can map to multiple
// refs; renderJournalItem folds them (best-wins marker, category union).
type curatedRef struct {
	entry   *seadex.Entry
	torrent *seadex.Torrent
}

// journalPass owns one pass's journal-scoped collaborators: the curation EVIDENCE this
// pass holds (see curationEvidence - a catalogue pass and a windowed pass hold
// different types, so the windowed one cannot be handed a catalogue-wide warned set),
// the loaded publication log, this pass's own publications, the entry-info lookup, the
// transition counters, and the pass clock.
type journalPass struct {
	w         *FeedWriter
	ev        curationEvidence
	check     *titleCheck
	published map[string]bool
	publish   map[string]bool
	// prior is the ownership fact the PREVIOUS snapshot holds (feedState.owners): the
	// only record of the votes of the owners this pass did NOT evaluate.
	prior map[string][]ownedRelease
	// evaluated memoizes the ownerKey set this pass evaluated, so a vote the pass
	// has already replaced is never carried on top of its own fresh evidence.
	// Built on first use by evaluatedOwners; one pass runs on one goroutine.
	evaluated map[string]bool
	// counted is every release this pass's skip counters counted, so a
	// release two entries list counts once (journalIfNew).
	counted map[string]bool
	infoFor EntryInfoFunc
	// nonAired is the pass's FeedInfo.nonAiredOrder, never nil.
	nonAired func(tvdbID int) bool
	js       *journalStats
	now      time.Time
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

// publicationSignals returns the identity forms the never-pruned publication log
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
// the RSS folds must see the same owner set the search projection folds over -
// otherwise a reconcile and a tick disagree about the item, and the rendered
// marker, categories and tvdb id oscillate between pass kinds.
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
	twin      titleVote
	item      journalItem
	vote      tvdbVote
	noPasskey bool
	// held is an occurrence the render skipped because no title for it reads
	// as built (titleCheck.rssTitle).
	held bool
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
// rebuild (rebuildDownloadURLs): a cross-key, foreign-host, empty, or
// undecodable GUID must never authorize serving - or deriving a download
// link for - a different torrent than the persisted curation binding names.
func journalIdentityMatches(it *journalItem) bool {
	return it.Key != "" && trackerKeyFromURL(it.GUID) == it.Key
}

// renderJournalItem materializes the journal item for key from its current curated
// occurrences: synthesis from the first RENDERABLE occurrence in ascending AniList-ID
// order, then best-wins on the marker and category union across all of them (a torrent
// attached to several entries must not render conflicting duplicates).
func (w *FeedWriter) renderJournalItem(c *titleCheck, key string, refs []curatedRef, hashRefs hashLookup, infoFor EntryInfoFunc) (rendered renderedItem, ok bool) {
	// Deterministic synthesis order: a torrent attached to several entries
	// must render the same item regardless of catalogue order (marker and
	// categories are already order-independent folds below).
	ordered := slices.Clone(refs)
	// The order must be TOTAL, not just AniList-ascending: two occurrences of one
	// journal key can share an AniList id (a duplicated trs relation row on one record
	// - NOT two catalogue records sharing an alID, which
	// seadexapi.validatePageIdentities refuses outright at either scope), and a stable
	// sort then leaves catalogue order deciding which one is synthesized - the exact
	// dependency this sort exists to remove.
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
		dl, resolved, linkless := w.journalLink(occ.torrent)
		if linkless {
			// Not journaled for want of a grabbable link (AnimeBytes, no
			// passkey): report it so the caller can nudge the operator. Nothing
			// is published, so the release journals as new once the passkey
			// arrives (see journalLink).
			rendered.noPasskey = true
		}
		if !resolved {
			continue
		}
		info := infoFor.ref(occ.entry.AniListID)
		if synthesizeTitle(occ.torrent, info) == "" {
			// No episode files and no release group on this occurrence: an
			// arr cannot parse or match a title-less item, so try the next
			// occurrence (counted as unresolvable only when all fail).
			continue
		}
		title, approved := c.rssTitle(occ.torrent, info)
		if !approved {
			rendered.held = true
			continue
		}
		it := journalItem{
			Title:                title,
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
		if !journalIdentityMatches(&it) {
			// Creation-time enforcement of the journal's GUID-to-Key invariant (the
			// carry gates and the reader's rebuild already enforce it): an occurrence
			// whose page URL is unpublishable (the publisher dropped it - e.g. a
			// bad-port-bearing URL that still passes trackerKey) would journal an item
			// every reader load then drops as undecodable.
			continue
		}
		rendered.vote, rendered.twin = foldRefs(c, &it, refs, hashRefs, infoFor)
		if !validPersistedItem(&it) {
			// An oversized external value (a SeaDex filename synthesized into the
			// title, an over-long URL) is unservable: renderFeed's XML escaping could
			// amplify it well past the container memory budget (see
			// maxPersistedFieldBytes).
			continue
		}
		rendered.item = it
		return rendered, true
	}
	return rendered, false
}

// journalLink resolves the download link for one journal render, splitting the
// AnimeBytes-passkey case out of plain unresolvability.
func (w *FeedWriter) journalLink(t *seadex.Torrent) (dl string, ok, linkless bool) {
	// Both arms read unusableABPasskey - the app's ONE home for "can this passkey build
	// a grabbable AnimeBytes link" (server.go, over internal/secretref), applied inside
	// downloadURLForScope for the first arm - so neither carries its own emptiness
	// test.
	scope := trackerScope(t.Tracker)
	if dl, resolved := downloadURLForScope(scope, t.URL, w.enablement.ABPasskey); resolved {
		return dl, true, false
	}
	if scope == upstreamAB && unusableABPasskey(w.enablement.ABPasskey) && resolvableForScope(scope, t.URL) {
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
// bare HASH. Without it each fold oscillates between pass kinds, since a
// reconcile's evidence is key-grouped while a tick adds hash-or-key priors.
func foldRefs(c *titleCheck, it *journalItem, refs []curatedRef, hashRefs hashLookup, infoFor EntryInfoFunc) (tvdbVote, titleVote) {
	var vote tvdbVote
	var twin titleVote
	for _, ref := range holdersOf(it, refs, hashRefs) {
		if ref.torrent.IsBest {
			it.DownloadVolumeFactor = dvfBest
		}
		info := infoFor(ref.entry.AniListID)
		vote.add(info.TvdbID)
		twin.add(twinTitle(c, ref.torrent, &info))
		foldHolderCategories(it, &info)
	}
	// The union above appends in catalogue order, which is the one input
	// renderJournalItem's sort exists to neutralize: without a canonical order a
	// torrent attached to both a movie and a series entry persists and serves its
	// categories in whichever order PocketBase returned the relation in.
	slices.Sort(it.Categories)
	return vote, twin
}

// foldHolderCategories adds one holder's categories (categoriesFor) to it. An
// item under a film's title is listed under Movies alone, whoever else holds
// it: Sonarr is offered a film only as its twin.
func foldHolderCategories(it *journalItem, info *EntryInfo) {
	for _, c := range categoriesFor(info.Kind == KindMovie || !it.NonFilm) {
		if !slices.Contains(it.Categories, c) {
			it.Categories = append(it.Categories, c)
		}
	}
}

// stampTwin collapses the Sonarr item vote onto the item, once, after every holder
// - the pass's own and the carried unevaluated owners - has been seen, and after
// the item's GUID is final (the twin GUID derives from it).
func stampTwin(it *journalItem, twin titleVote) {
	if title := twin.resolve(); title != "" {
		it.SonarrTitle = title
		it.SonarrGUID = twinGUID(it.GUID)
	}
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
	pruned             int
	dropped            int
	warned             int
	rebased            int
	unresolvable       int
	abSkippedNoPasskey int
	// held counts the new releases left unpublished, and unseen, because no
	// title for them reads as built: a later rebuild that builds one publishes
	// the release then.
	held int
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
// reports whether it survives into the rebuilt journal: the top-down
// dispatcher over the cohesive carry phases - validation/clock/expiry
// (prepareCarriedItem), the warned retraction, and the carry policy
// (refreshCarriedItem / carryStoredItem / carryUnevaluatedItem).
func (p *journalPass) carryItem(it *journalItem, scope string) (journalItem, bool) {
	if !p.prepareCarriedItem(it) {
		return journalItem{}, false
	}
	if scopeOfKey(it.Key) != scope {
		// The feed an item was loaded from IS its scope binding. A key naming the OTHER
		// tracker (only reachable from a corrupted or hand-edited snapshot) would
		// otherwise re-render with the wrong tracker's download link, consume a
		// rate-paced harvest query against the wrong upstream, and be dropped again by
		// every reader load (rebuild*DownloadURLs) for the item's whole journal window.
		p.w.log.Debug("indexer journal item refused: key names another tracker scope",
			"key", it.Key, "feed_scope", scope, "cause", "scope-mismatch")
		p.js.dropped++
		return journalItem{}, false
	}
	if p.ev.retracts(it) {
		p.js.warned++
		return journalItem{}, false
	}
	switch policy, refs := p.ev.carryPolicy(it.Key); policy {
	case carryRefreshed:
		return p.refreshCarriedItem(it, refs)
	case carryDeCurated:
		kept, keptOK := p.carryStoredItem(it)
		if keptOK {
			p.js.storedDecurated++
		}
		return kept, keptOK
	default:
		return carryUnevaluatedItem(it)
	}
}

// carryUnevaluatedItem is the WINDOW's arm, and its ONLY arm: this pass holds no
// evidence it may act on for this item, so the stored item is carried VERBATIM -
// no de-curation verdict, no re-render, and deliberately no GUID gate.
func carryUnevaluatedItem(it *journalItem) (journalItem, bool) {
	return *it, true
}

// prepareCarriedItem applies carryItem's clock-correction and expiry phase,
// reporting whether the item is still carryable: a future FirstSeen is rebased,
// and an item older than feedJournalMaxAge is pruned.
func (p *journalPass) prepareCarriedItem(it *journalItem) bool {
	// The persisted InfoHash this phase hands to warnedSet.retracts is already
	// canonical: decodeSnapshot runs normalizeSnapshotItems (validInfoHash) on both
	// feeds for BOTH consumers before loadPrevious returns them, which is where that
	// invariant is documented and pinned
	// (TestRebuildCanonicalizesStoredHashBeforeWarningRetraction).

	// A FirstSeen ahead of the wall clock (a clock rollback, or a snapshot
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

// rebaseFutureFirstSeen applies the clock-skew correction both consumers of a persisted
// snapshot need: an item whose FirstSeen sits ahead of now (a snapshot restored from a
// future-skewed host, a hand-edited year-9999 value) has BOTH its journal timestamp and
// its derived PubDate reset to now, so its remaining lifetime is bounded by
// feedJournalMaxAge and the served <pubDate> can never advertise a negative release age
// (an arr delay profile would otherwise hold the release indefinitely).
func rebaseFutureFirstSeen(it *journalItem, now time.Time) bool {
	if !it.FirstSeen.After(now) {
		return false
	}
	it.FirstSeen, it.PubDate = now, now
	return true
}

// rebaseFutureFeed applies rebaseFutureFirstSeen across a whole persisted feed,
// returning how many items it corrected.
func rebaseFutureFeed(feed []journalItem, now time.Time) int {
	rebased := 0
	for i := range feed {
		if rebaseFutureFirstSeen(&feed[i], now) {
			rebased++
		}
	}
	return rebased
}

// carryStoredItem applies carryItem's DE-CURATED carry policy: an item whose
// torrent has left the curation set - which only a CATALOGUE pass can establish
// - keeps its stored render, subject to the GUID-identity gate and to
// applyStoredOrder.
func (p *journalPass) carryStoredItem(it *journalItem) (journalItem, bool) {
	// The journal's GUID-to-Key invariant, applied by the one arm that has both the
	// standing to refuse and no fresh render to self-heal from: a stored GUID that no
	// longer proves this item's journal identity (a cross-key, foreign-host, or empty
	// GUID from a hand-edited snapshot) must not be carried, because reload derives the
	// SERVED download link from that GUID, so a cross-key GUID would plant a fetch
	// target for a different torrent id on the same tracker for the item's whole
	// journal window.
	if !journalIdentityMatches(it) {
		p.w.log.Debug("indexer journal item refused: stored GUID no longer proves its journal identity",
			"key", it.Key, "cause", "guid-identity")
		p.js.dropped++
		return journalItem{}, false
	}
	return p.applyStoredOrder(it)
}

// applyStoredOrder judges a stored render under a non-aired order: that of the
// series the current EntryInfo of the entry whose title it carries names, or
// that of the series its stored TvdbID names, since the entry's mapping may
// have moved since the render. Every holder twins identically (titleVote), so
// that series is the twin's too. The twin goes; so does an item whose title is
// not a film's by its stored NonFilm or the entry's current KindSeries, since
// the title may hold a TheTVDB season and cannot be re-rendered. KindUnknown
// is no such evidence: a film whose typing is gone keeps its title.
func (p *journalPass) applyStoredOrder(it *journalItem) (journalItem, bool) {
	info := p.infoFor(it.AniListID)
	if !info.NonAiredOrder && !p.nonAired(it.TvdbID) {
		return *it, true
	}
	if it.NonFilm || info.Kind == KindSeries {
		p.w.log.Debug("indexer journal item refused: its series uses a non-aired episode order and the stored title cannot be re-rendered",
			"key", it.Key, "cause", "non-aired-order")
		p.js.dropped++
		return journalItem{}, false
	}
	kept := *it
	kept.SonarrTitle, kept.SonarrGUID = "", ""
	return kept, true
}

// refreshCarriedItem applies carryItem's still-curated carry policy: a fresh
// render from current data with the item's FirstSeen (and, when identity
// still holds, its GUID) preserved. When the fresh render fails - for either
// reason - the item keeps its STORED render (carryStoredItem) rather than being
// dropped, since the never-pruned publication log makes a drop permanent.
func (p *journalPass) refreshCarriedItem(it *journalItem, refs []curatedRef) (journalItem, bool) {
	rendered, ok := p.w.renderJournalItem(p.check, it.Key, refs, p.ev.hashRefs, p.infoFor)
	if !ok {
		if !rendered.noPasskey {
			// The fresh render failed for an upstream DATA reason on every occurrence
			// (a title that no longer synthesizes, an unpublishable page URL, an
			// over-limit field).
			p.w.log.Debug("indexer journal item kept on its stored render: still curated but no longer renderable",
				"key", it.Key, "cause", "render-unresolvable")
		}
		// Both failure reasons take the same stance: keep the stored render, subject
		// to carryStoredItem's gates.
		kept, keptOK := p.carryStoredItem(it)
		if keptOK {
			p.js.storedUnrenderable++
		}
		return kept, keptOK
	}
	fresh := rendered.item
	// The votes are collapsed HERE, once, after every holder the render folded has
	// been seen. A refresh is authorized only by a catalogue pass, which holds every
	// occurrence of the key, so there are no unevaluated owners left to carry.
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
	for i := range prevFeed {
		if it, ok := p.carryItem(&prevFeed[i], scope); ok {
			kept = append(kept, it)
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

// record appends a torrent's identity signals to this pass's publication set.
// APPEND is the log's only rule: nothing here ever removes an entry, because you
// cannot un-serve something.
func (p *journalPass) record(ids []string) {
	for _, id := range ids {
		p.publish[id] = true
	}
}

// journalIfNew applies growJournal's novelty test to one torrent and
// materializes its journal item when it is genuinely new and servable. It is
// the ONE site that decides what enters the publication log, and every arm below
// says which of the three things it is doing: publishing, baselining a
// disabled scope, or recording nothing at all.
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
		if p.w.enablement.enabled(scope) && p.countOnce("url:"+t.URL) {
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
	if !p.w.enablement.enabled(scope) {
		// BASELINING a disabled scope, not recording a refusal - see
		// growJournal's doc for why this write is the one that keeps
		// re-enabling a tracker from re-broadcasting its whole catalogue. The
		// README's off switch: nothing is persisted for the release itself.
		p.record(ids)
		return journalItem{}, "", false
	}
	if !p.countOnce(key) {
		// Every occurrence of the key rendered together on its first listing
		// (renderPolicy), and that render failed.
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

// countOnce reports whether release id is new to this pass's skip counters,
// and remembers it.
func (p *journalPass) countOnce(id string) bool {
	if p.counted[id] {
		return false
	}
	if p.counted == nil {
		p.counted = make(map[string]bool)
	}
	p.counted[id] = true
	return true
}

// newJournalItem renders one newly curated torrent into its journal item,
// updating the skip counters when it cannot be served: an AnimeBytes release the
// app cannot hand an arr for want of a passkey counts toward the operator nudge
// (nothing is journaled and nothing published - see journalLink - so the nudge's
// implied recovery actually happens when the passkey arrives), and an in-scope
// torrent with no parseable title counts as unresolvable so an upstream data
// change surfaces on the pass log line instead of silently shrinking the feed.
func (p *journalPass) newJournalItem(key string) (journalItem, bool) {
	policy, refs := p.ev.renderPolicy(key)
	rendered, ok := p.w.renderJournalItem(p.check, key, refs, p.ev.hashRefs, p.infoFor)
	if rendered.noPasskey {
		p.js.abSkippedNoPasskey++
	}
	if !ok {
		// Includes renderUnevaluated, which hands the render no occurrence at
		// all: there is nothing to serve, so the general failure path applies
		// and nothing is published.
		switch {
		case rendered.held:
			p.js.held++
		case !rendered.noPasskey:
			p.js.unresolvable++
		}
		return journalItem{}, false
	}
	it, vote, twin := rendered.item, rendered.vote, rendered.twin
	if policy == renderPartial {
		p.carryUnevaluatedVotes(&it, &vote, &twin)
	}
	// Collapsed once, after the carried owners too: a mid-fold int cannot hold a
	// veto, so an owner disagreeing with the occurrences this pass holds would
	// otherwise be masked. The twin is collapsed last, on the final GUID.
	it.TvdbID = vote.resolve()
	stampTwin(&it, twin)
	return it, true
}

// carryUnevaluatedVotes completes a partially-authorized render by carrying the
// votes of the owners this pass did NOT evaluate, read from the previous
// snapshot's ownership fact.
func (p *journalPass) carryUnevaluatedVotes(it *journalItem, vote *tvdbVote, twin *titleVote) {
	if len(p.prior) == 0 {
		return
	}
	evaluated := p.evaluatedOwners()
	carried := false
	for owner, releases := range p.prior {
		if evaluated[owner] {
			// This pass replaced that owner's contribution wholesale, so its
			// fresh evidence is already in the render.
			continue
		}
		if p.carryOwnerVote(it, owner, releases, vote, twin) {
			carried = true
		}
	}
	if carried {
		// The same canonical order foldRefs leaves: the union appends in map
		// iteration order, which must not reach the persisted item.
		slices.Sort(it.Categories)
	}
}

// carryOwnerVote applies ONE unevaluated owner's stored votes to the item and
// reports whether that owner owns this release at all. Every vote is additive:
// best-wins on the marker, the category union, the tvdb id and the twin title -
// the same folds foldRefs applies across the occurrences the pass does hold. An
// unevaluated owner has no torrent in hand, so its twin title is the one its
// ownership record stored (ownedRelease.SonarrTitle).
func (p *journalPass) carryOwnerVote(it *journalItem, owner string, releases []ownedRelease, vote *tvdbVote, twin *titleVote) bool {
	owned := priorOwnerVote(releases, it.Key, it.InfoHash)
	if len(owned) == 0 {
		return false
	}
	for i := range owned {
		if owned[i].IsBest {
			it.DownloadVolumeFactor = dvfBest
		}
		twin.add(owned[i].SonarrTitle)
	}
	alID, err := strconv.Atoi(owner)
	if err != nil {
		// An owner key that is not an AniList id cannot be typed, so its
		// category vote is unknowable; its best vote still counts.
		return true
	}
	info := p.infoFor(alID)
	vote.add(info.TvdbID)
	foldHolderCategories(it, &info)
	return true
}

// evaluatedOwners returns the ownerKey set this pass evaluated, memoized for the
// pass. It is what separates a stored vote the pass has already replaced from one
// it never saw.
func (p *journalPass) evaluatedOwners() map[string]bool {
	if p.evaluated != nil {
		return p.evaluated
	}
	entries := p.ev.entries()
	p.evaluated = make(map[string]bool, len(entries))
	for i := range entries {
		p.evaluated[ownerKey(entries[i].AniListID)] = true
	}
	return p.evaluated
}

// priorOwnerVote returns the stored contributions of one owner that name this
// journal identity - the releases whose votes (best, twin title) the caller
// folds. The identity test is the snapshot's own (ownedRelease): the journal key,
// or the item's canonical info hash. Empty when the owner does not own it.
func priorOwnerVote(releases []ownedRelease, key, hash string) []ownedRelease {
	var owned []ownedRelease
	for i := range releases {
		if releases[i].Key != key && (hash == "" || releases[i].Hash != hash) {
			continue
		}
		owned = append(owned, releases[i])
	}
	return owned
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
		// Re-applying an already-corrected title is a no-op: its SxxEyy token
		// reads as the one episode the census names, so served returns it
		// verbatim and reports nothing.
		titles[items[i].Key] = served
	}
}

// packCensus is what ONE journal key's file list proves about its episode count
// (packEvidenceOf), plus the census's own single-episode marker - the token a
// correction splices into a title that wrongly claims a whole season - and the
// newest revision its payload files carry (classify.PayloadRevision). The marker
// is meaningful only for packEvidenceSingle.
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

// seasonServed is served's season-pack cross-check over one key's census: a
// title Sonarr reads as one whole season over a single-episode file list is
// corrected, and a title naming one episode over a pack is reported. Every
// other reading, a partial or multi-season pack and a season's extras among
// them, is served as it stands.
func (a titleAudit) seasonServed(key, title string, c *packCensus) string {
	read := payload.ReadTitle(title)
	oneEpisode := (read.Kind == payload.TitleEpisodes || read.Kind == payload.TitleAbsolute) && read.First == read.Last
	switch {
	case read.Kind == payload.TitleFullSeason && c.evidence == packEvidenceSingle:
		corrected, done := correctedTitle(title, read, c.marker)
		a.warn(key, true, false, done)
		return corrected
	case oneEpisode && c.evidence == packEvidencePack:
		a.warn(key, false, true, false)
		return title
	default:
		return title
	}
}

// revisedTitle adds the payload's revision token right after the token Sonarr
// places a harvested title by when the title reads an older revision than the
// newest payload file carries. It refuses when no token is followed by more
// text (the trailing-token rule on joinWithRevision), when Sonarr would place
// the revised title differently or read another version, or past the
// persisted-field cap (an over-limit title is dropped on reload).
func revisedTitle(title string, payloadRev release.Revision) string {
	token := payloadRev.Token()
	if token == "" || release.ParseTitleRevision(title).Version >= payloadRev.Version {
		return title
	}
	read := payload.ReadTitle(title)
	at := read.End
	if read.Kind == payload.TitleUnparsed || !strings.HasPrefix(title[at:], " ") || strings.TrimSpace(title[at:]) == "" {
		return title
	}
	revised := title[:at] + " " + token + title[at:]
	if payload.ReadTitle(revised).Placement != read.Placement || release.ParseTitleRevision(revised).Version != payloadRev.Version ||
		len(revised) > maxPersistedFieldBytes {
		return title
	}
	return revised
}

// warn reports one disagreement through the audit's sink, if it has one.
func (a titleAudit) warn(key string, titlePack, filesPack, corrected bool) {
	if a.report == nil {
		return
	}
	a.report(key, titlePack, filesPack, corrected)
}

// correctedTitle rewrites the season token of a title read as one whole
// season into the season+episode token the file census's own marker names:
// the season stays the title's claim, the episode half comes from the files,
// and the rest of the title survives byte for byte. It refuses a read that is
// not one whole season, a marker it cannot read, a token Sonarr does not read
// as episodes of that season, a result Sonarr reads otherwise than the token,
// and a result over the persisted-field cap: an over-limit title is dropped by
// the shared decode gate on reload (validPersistedItem), and losing the item
// is far worse than serving its wrong season claim.
func correctedTitle(title string, read payload.Title, marker string) (string, bool) {
	episode, ok := episodeSuffix(marker)
	if read.Kind != payload.TitleFullSeason || !ok {
		return title, false
	}
	token := seasonLabel(read.Season) + episode
	want := tokenPlacement(token)
	corrected := title[:read.Start] + token + title[read.End:]
	if want.Kind != payload.TitleEpisodes || want.Season != read.Season ||
		payload.ReadTitle(corrected).Placement != want || len(corrected) > maxPersistedFieldBytes {
		return title, false
	}
	return corrected, true
}

// censusPacks reads the three-valued file-list evidence (packEvidenceOf) for
// every journal key the PASS EVALUATED, so applyTitles can tell what a harvested
// title claims from what the release actually ships. It is reached through
// curationEvidence.census, whose scope decides which keys are judged at all: a
// key the pass did not evaluate is absent here and its title is carried instead.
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
