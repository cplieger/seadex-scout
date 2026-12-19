package indexer

import (
	"cmp"
	"crypto/sha256"
	"encoding/hex"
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
	// Hashes is the sorted distinct info hashes the occurrences of Key carried
	// when the item was rendered (identityHashes); InfoHash is only the hash of
	// the occurrence its title came from. A pass links a carried item's
	// holders by both (carriedIdentity).
	Hashes []string `json:"Hashes,omitempty"`
	item
	AniListID int `json:"AniListID,omitempty"`
	// TitlePolicy is the title policy version (titlePolicyVersion) whose checks
	// approved the item's titles on the last pass that rendered it (a
	// de-curated item keeps its last render's stamp), 0 when they did not: an
	// item an older build wrote, or one a pass withheld (settleItem,
	// withholdUnrenderable). The reader serves only an item stamped with the
	// current version (approvedItems); the writer keeps the others for their
	// GUID and FirstSeen until a render approves them again or they age out.
	TitlePolicy int `json:"TitlePolicy,omitempty"`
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

// journalPass owns one pass's journal-scoped collaborators: the curation evidence
// this pass holds, the loaded publication log, this pass's own publications, the
// entry-info lookup, the transition counters, and the pass clock.
type journalPass struct {
	w         *FeedWriter
	ev        *passEvidence
	check     *titleCheck
	published map[string]bool
	publish   map[string]bool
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
// the RSS folds must see the same owner set the search projection folds over.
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

// renderOutcome is a render's one decision about a release
// (renderJournalItem). The new-release path counts it (journalStats.unpublished)
// and the carry path acts on it (refreshCarriedItem); the withheld DEBUG lines
// name it.
type renderOutcome uint8

const (
	// renderUnresolvable: no occurrence renders, for want of a link, a title,
	// or a field within the persisted cap.
	renderUnresolvable renderOutcome = iota
	// renderNoPasskey: an AnimeBytes release with no passkey to build its
	// link (journalLink).
	renderNoPasskey
	// renderHeld: a title was refused (titleCheck.rssTitle), and no occurrence
	// whose title was approved failed the cap.
	renderHeld
	// renderDeferred: the chosen occurrence's title check or the twin vote did
	// not finish; the item is the chosen occurrence's render.
	renderDeferred
	// renderServed: the chosen occurrence's title and twin are decided and
	// every field it stores fits.
	renderServed
)

// renderedItem is this pass's projection of one release (renderJournalItem),
// which settleItem makes the journal item of: outcome is the render's
// decision; for a served or deferred one, item is the chosen occurrence's
// render, with its title and twin when approved, title that title check's
// outcome, and vote the holders' tvdb-id vote, collapsed once every holder
// has been seen. The vote is not a journalItem field: an unexported
// accumulator on a persisted item would make a carried-verbatim item and a
// re-rendered one compare unequal over state the wire does not carry.
type renderedItem struct {
	item    journalItem
	vote    tvdbVote
	title   titleOutcome
	outcome renderOutcome
}

// renderMisses is what a render met on the occurrences it could not use.
type renderMisses struct {
	// tooLong: an occurrence whose title was approved has a field over the
	// persisted cap: its title, or its twin's GUID.
	tooLong bool
	// refused: an occurrence's title was refused.
	refused bool
	// linkless: an AnimeBytes occurrence had no passkey to build its link.
	linkless bool
}

// outcome is the decision of a render no occurrence of which rendered, by
// one precedence rule: an approved occurrence over the cap makes the release
// unresolvable whatever its siblings' titles, since its title would have
// served it; else a refused title holds it; else a missing passkey is the
// reason; else nothing renders.
func (m renderMisses) outcome() renderOutcome {
	switch {
	case m.tooLong:
		return renderUnresolvable
	case m.refused:
		return renderHeld
	case m.linkless:
		return renderNoPasskey
	}
	return renderUnresolvable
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

// renderJournalItem projects the journal item for key from its current curated
// occurrences: synthesis from the first RENDERABLE occurrence in ascending AniList-ID
// order, then best-wins on the marker and category union across all of them (a torrent
// attached to several entries must not render conflicting duplicates). An
// occurrence is admitted only once every field it would store fits: the
// fields it holds before a read first, its approved title before the twin
// vote reads, and the twin's GUID once the vote names a twin. An occurrence
// whose title check did not finish is the one chosen, undecided. stored is
// the carried item this render refreshes, nil for a new release: its GUID,
// while it still proves the key, is the one the item keeps, and so the one
// its twin's GUID derives from.
func (w *FeedWriter) renderJournalItem(c *titleCheck, key string, refs []curatedRef, hashRefs hashLookup, infoFor EntryInfoFunc, stored *journalItem) renderedItem {
	// A torrent attached to several entries renders the same item whatever the
	// catalogue order, so the order is TOTAL: two occurrences of one key can share
	// an AniList id (a duplicated trs relation row on one record), and a stable
	// sort would leave catalogue order choosing the one synthesized.
	ordered := slices.Clone(refs)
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
	hashes := identityHashes(refs)
	holders := holdersOf(key, refs, hashes, hashRefs)
	var twin renderTwin
	var misses renderMisses
	for _, occ := range ordered {
		info := infoFor.ref(occ.entry.AniListID)
		it, vote, linkless, ok := w.occurrenceItem(occ, info, key, hashes, holders, infoFor, stored)
		if linkless {
			// Not journaled for want of a grabbable link (AnimeBytes, no
			// passkey): report it so the caller can nudge the operator. Nothing
			// is published, so the release journals as new once the passkey
			// arrives (see journalLink).
			misses.linkless = true
		}
		if !ok {
			continue
		}
		title, o := c.rssTitle(occ.torrent, info)
		switch o {
		case titleRefused:
			misses.refused = true
			continue
		case titleDeferred:
			return renderedItem{item: it, vote: vote, title: o, outcome: renderDeferred}
		}
		it.Title = title
		if !validPersistedItem(&it) {
			// The approved title: a film's takes no check.
			misses.tooLong = true
			continue
		}
		twinO := twin.stamp(&it, c, holders, infoFor)
		if !validPersistedItem(&it) {
			// The twin's GUID, which is longer than its original's.
			misses.tooLong = true
			continue
		}
		outcome := renderServed
		if twinO == titleDeferred {
			outcome = renderDeferred
		}
		return renderedItem{item: it, vote: vote, title: o, outcome: outcome}
	}
	return renderedItem{outcome: misses.outcome()}
}

// occurrenceItem is occ's journal item, under its entry's info, before its
// title is read: its link, its identity, the GUID it keeps (keptGUID), the
// holders' folds and their tvdb-id vote. ok holds only when these fields fit
// the persisted cap, so no read is spent on an occurrence that cannot be
// stored, and false for an occurrence the render cannot use; linkless
// reports an AnimeBytes one with no passkey to build its link (journalLink).
func (w *FeedWriter) occurrenceItem(occ curatedRef, info *EntryInfo, key string, hashes []string, holders []curatedRef, infoFor EntryInfoFunc, stored *journalItem) (it journalItem, vote tvdbVote, linkless, ok bool) {
	dl, resolved, linkless := w.journalLink(occ.torrent)
	if !resolved {
		return it, vote, linkless, false
	}
	if synthesizeTitle(occ.torrent, info) == "" {
		// No title can be built for this occurrence: an arr cannot parse or
		// match a title-less item, so try the next occurrence (counted as
		// unresolvable only when all fail).
		return it, vote, false, false
	}
	it = journalItem{
		GUID:                 classify.PublishURL(occ.torrent),
		InfoURL:              entryURL(occ.entry.AniListID),
		DownloadURL:          dl,
		InfoHash:             validInfoHash(occ.torrent.InfoHash),
		DownloadVolumeFactor: dvfAlt,
		Size:                 payload.TotalSize(occ.torrent.Files),
		Key:                  key,
		AniListID:            occ.entry.AniListID,
		TitlePolicy:          titlePolicyVersion,
		Hashes:               hashes,
		NonFilm:              info.Kind != KindMovie,
	}
	if !journalIdentityMatches(&it) {
		// The GUID-to-Key invariant at creation: an occurrence whose page URL is
		// unpublishable (a bad-port-bearing URL that still passes trackerKey)
		// would journal an item every reader load drops as undecodable.
		return journalItem{}, vote, false, false
	}
	it.GUID = keptGUID(stored, it.GUID)
	vote = foldHolders(&it, holders, infoFor)
	// An oversized external value is unservable: renderFeed's XML escaping
	// could amplify it well past the container memory budget (see
	// maxPersistedFieldBytes).
	ok = validPersistedItem(&it)
	return it, vote, false, ok
}

// keptGUID is the GUID a render keeps: a carried item's stored one while it
// still proves the key, else the occurrence's own. GUID is journal identity,
// not refreshable presentation: the arrs dedupe RSS releases by GUID, so a
// SeaDex URL-text change on the same tracker identity (a query param
// appended, scheme/casing normalized) must never mint a new GUID and
// re-trigger a grab for an already-journaled torrent.
func keptGUID(stored *journalItem, fresh string) string {
	if stored != nil && journalIdentityMatches(stored) {
		return stored.GUID
	}
	return fresh
}

// renderTwin is one render's twin vote over every holder. The holders do not
// depend on the occurrence, so the vote is taken once, at the first
// occurrence whose title is approved.
type renderTwin struct {
	vote  titleVote
	taken bool
}

// stamp gives it, whose title is approved, the twin the vote names when the
// vote finished (item.setTwin), and returns the vote's outcome; the render
// then holds the twin's fields to the persisted cap with every other field.
func (t *renderTwin) stamp(it *journalItem, c *titleCheck, holders []curatedRef, infoFor EntryInfoFunc) titleOutcome {
	if !t.taken {
		t.vote, t.taken = twinVote(c, holders, infoFor), true
	}
	name, o := t.vote.settle()
	if o == titleOK {
		it.setTwin(name)
	}
	return o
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

// foldHolders applies the read-free, order-independent folds across every
// HOLDER of this torrent's identity (holdersOf: the KEY's occurrences and
// those sharing only a HASH it carries): best-wins on the
// download-volume-factor marker, the category union, and the tvdb id vote it
// returns for the caller to collapse once every holder has been seen.
func foldHolders(it *journalItem, holders []curatedRef, infoFor EntryInfoFunc) tvdbVote {
	var vote tvdbVote
	for _, ref := range holders {
		if ref.torrent.IsBest {
			it.DownloadVolumeFactor = dvfBest
		}
		info := infoFor(ref.entry.AniListID)
		vote.add(info.TvdbID)
		foldHolderCategories(it, &info)
	}
	// The union above appends in catalogue order, which is the one input
	// renderJournalItem's sort exists to neutralize: without a canonical order a
	// torrent attached to both a movie and a series entry persists and serves its
	// categories in whichever order PocketBase returned the relation in.
	slices.Sort(it.Categories)
	return vote
}

// twinVote is the holders' vote on the Sonarr item title, for
// renderTwin.stamp. Every holder's candidate (twinCandidate) is built and
// judged first, with no read: a holder with no candidate, or one not ready
// for the wire, vetoes, as do two different candidates. Then each
// candidate's reads vote: a refusal vetoes, and a check that did not finish
// leaves the vote unresolved, though a later refusal still vetoes.
func twinVote(c *titleCheck, holders []curatedRef, infoFor EntryInfoFunc) titleVote {
	var twin titleVote
	checks := make([]candidate, 0, len(holders))
	for _, ref := range holders {
		info := infoFor(ref.entry.AniListID)
		cand, _, _, _ := twinCandidate(ref.torrent, &info)
		twin.add(cand.title)
		if !cand.ready {
			twin.add("")
		}
		if twin.vetoed() {
			return twin
		}
		checks = append(checks, cand)
	}
	for _, cand := range checks {
		switch cand.reads(c) {
		case titleRefused:
			twin.add("")
			return twin
		case titleDeferred:
			twin.addUndecided(cand.title)
		}
	}
	return twin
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

// maxItemHashes bounds a journal item's stored Hashes: two already name two
// payloads, which disputes every edit.
const maxItemHashes = 8

// identityHashes returns the sorted distinct valid info hashes a journal
// identity is known by: those its occurrences refs carry, plus known (a
// carried item's stored Hashes and InfoHash), at most maxItemHashes.
func identityHashes(refs []curatedRef, known ...string) []string {
	var hashes []string
	add := func(h string) {
		if h = validInfoHash(h); h != "" && !slices.Contains(hashes, h) {
			hashes = append(hashes, h)
		}
	}
	for _, ref := range refs {
		add(ref.torrent.InfoHash)
	}
	for _, h := range known {
		add(h)
	}
	slices.Sort(hashes)
	return hashes[:min(len(hashes), maxItemHashes)]
}

// carriedIdentity returns the hashes a pass knows a carried item by: those of
// the key occurrences it holds, the item's stored Hashes and its InfoHash.
func carriedIdentity(it *journalItem, refs []curatedRef) []string {
	return identityHashes(refs, append(slices.Clone(it.Hashes), it.InfoHash)...)
}

// holdersOf returns the holders of one journal identity a pass holds: the
// occurrences grouped under its key, plus every other occurrence carrying one
// of its hashes (one SeaDex record can redact the hash another carries).
func holdersOf(key string, refs []curatedRef, hashes []string, hashRefs hashLookup) []curatedRef {
	if hashRefs == nil {
		return refs
	}
	var extra []curatedRef
	for _, h := range hashes {
		for _, ref := range hashRefs(h) {
			if journalKey(ref.torrent) == key {
				// Already one of the key occurrences above.
				continue
			}
			extra = append(extra, ref)
		}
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
	// deferred counts the new releases left unpublished, and unseen, because
	// their title check or twin vote did not finish: a later pass that
	// finishes them decides them.
	deferred int
	// readsSkipped and readsInterrupted are the pass's reader calls its read
	// budgets left unmade and those the reader's time budget or the context
	// cut (titleCheck).
	readsSkipped, readsInterrupted int
	// storedDecurated counts the items kept on their stored render because the
	// torrent has left SeaDex's curation set, each served only if the last
	// pass that rendered it approved it (its stamp) - the state this app's
	// runbook calls an expected steady state for up to feedJournalMaxAge, and
	// the one number an operator diagnosing "the feed lists it, the site does
	// not" needs.
	storedDecurated int
	// storedUnrenderable counts the STILL curated items withheld because no
	// current occurrence renders (an AnimeBytes one for want of a passkey
	// included); one whose every title is refused is not counted here. It is
	// the carry-path twin of unresolvable: without it a systematic upstream
	// data change withholds every carried item with no signal above Debug.
	storedUnrenderable int
}

// carryItem re-renders or prunes one carried journal item, updating js, and
// reports whether it survives into the rebuilt journal: the top-down
// dispatcher over the cohesive carry phases - validation/clock/expiry
// (prepareCarriedItem), the warned retraction, then a fresh render of a
// still-curated item (refreshCarriedItem) or the stored render of a de-curated
// one (carryStoredItem).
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
	if p.ev.warned.retracts(it, carriedIdentity(it, p.ev.cur[it.Key])) {
		p.js.warned++
		return journalItem{}, false
	}
	if refs, curated := p.ev.cur[it.Key]; curated {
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
	// normalizeSnapshotItems owns the canonical InfoHash warnedSet.retracts reads.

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

// carryStoredItem applies carryItem's DE-CURATED carry: an item whose torrent
// has left the curation set keeps its stored render, subject to the
// GUID-identity gate and to applyStoredOrder.
func (p *journalPass) carryStoredItem(it *journalItem) (journalItem, bool) {
	// This arm has no fresh render to self-heal from, so it enforces the GUID-to-Key
	// invariant: reload derives the served download link from the stored GUID, and a
	// cross-key one would fetch another torrent for the item's whole journal window.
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
	kept.setTwin("")
	return kept, true
}

// refreshCarriedItem applies carryItem's still-curated carry policy: this
// pass's render of the item (settleItem), with its FirstSeen and, when
// identity still holds, its GUID. An item no occurrence renders is withheld
// (withholdUnrenderable).
func (p *journalPass) refreshCarriedItem(it *journalItem, refs []curatedRef) (journalItem, bool) {
	rendered := p.w.renderJournalItem(p.check, it.Key, refs, p.ev.hashRefs, p.infoFor, it)
	switch rendered.outcome {
	case renderServed, renderDeferred:
		return p.settleItem(&rendered, it), true
	}
	return p.withholdUnrenderable(it, rendered.outcome)
}

// withholdUnrenderable keeps a still-curated item no current occurrence
// renders, subject to carryStoredItem's gates, rather than dropping it, since
// the never-pruned publication log makes a drop permanent. It is withheld from
// the wire: its stored title, twin, tvdb id and marker rest on evidence this
// pass does not hold. A render that approves it serves it again. outcome is
// the render's: a held item is counted only in journal_withheld
// (withheldItems), the others in storedUnrenderable too.
func (p *journalPass) withholdUnrenderable(it *journalItem, outcome renderOutcome) (journalItem, bool) {
	kept, keptOK := p.carryStoredItem(it)
	if !keptOK {
		return kept, false
	}
	kept.TitlePolicy = 0
	switch outcome {
	case renderHeld:
		p.w.log.Debug("indexer journal item withheld: no title for it reads as built",
			"key", it.Key, "cause", "render-held")
	case renderNoPasskey:
		p.js.storedUnrenderable++
	default:
		p.w.log.Debug("indexer journal item withheld: still curated but no longer renderable",
			"key", it.Key, "cause", "render-unresolvable")
		p.js.storedUnrenderable++
	}
	return kept, true
}

// settleItem makes the journal item of a served or deferred render of a
// release, for a new release (stored nil) or a carried one. Every field is
// this pass's, the tvdb id vote collapsed here, once every holder has been
// seen; a carried item keeps its FirstSeen, and the render gave it its GUID
// and, when the twin vote named one, its twin. An item is served only when
// its title and twin checks both finished: until then the twin vote decides
// whether Sonarr gets the original at all. A deferred carried item is
// withheld (TitlePolicy 0), its title the stored one when its own check did
// not finish. A deferred new release is not settled: it is published whole,
// or not yet (newJournalItem).
func (p *journalPass) settleItem(rendered *renderedItem, stored *journalItem) journalItem {
	it := rendered.item
	it.TvdbID = rendered.vote.resolve()
	if stored != nil {
		it.FirstSeen, it.PubDate = stored.FirstSeen, stored.FirstSeen
	}
	if rendered.outcome == renderServed {
		return it
	}
	p.w.log.Debug("indexer journal item withheld: its title checks did not finish",
		"key", it.Key, "cause", "render-deferred")
	if rendered.title == titleDeferred {
		it.Title = stored.Title
	}
	it.TitlePolicy = 0
	return it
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

// census is the pass's evidence (packCensus) for each journal item in feeds
// whose key it holds: every curated item is judged on its whole holder set,
// and a de-curated one keeps its title.
func (p *journalPass) census(feeds ...[]journalItem) map[string]packCensus {
	census := make(map[string]packCensus)
	for _, feed := range feeds {
		for i := range feed {
			refs := p.ev.cur[feed[i].Key]
			if len(refs) == 0 {
				continue
			}
			hashes := identityHashes(refs)
			census[feed[i].Key] = censusOf(holdersOf(feed[i].Key, refs, hashes, p.ev.hashRefs), len(hashes), p.infoFor)
		}
	}
	return census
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
		// No journal key: a tail tracker trackerKey refuses (AnimeTosho), or an
		// upstream DATA defect on a supported one (a URL failing the ownership gate,
		// an AnimeBytes record whose hash SeaDex redacts).
		if p.w.enablement.enabled(scope) && p.countOnce("url:"+t.URL) {
			p.js.unpublished(renderUnresolvable)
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
		// Every occurrence of the key rendered together on its first listing,
		// and that render failed.
		return journalItem{}, "", false
	}
	it, ok = p.newJournalItem(key)
	if !ok {
		// Not publishable this pass, for the reason newJournalItem counted.
		// Nothing is recorded, so a later pass that renders it publishes it then.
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

// newJournalItem renders one newly curated torrent into its journal item
// (settleItem), or counts why it cannot be published this pass
// (journalStats.unpublished).
func (p *journalPass) newJournalItem(key string) (journalItem, bool) {
	rendered := p.w.renderJournalItem(p.check, key, p.ev.cur[key], p.ev.hashRefs, p.infoFor, nil)
	if rendered.outcome != renderServed {
		p.js.unpublished(rendered.outcome)
		return journalItem{}, false
	}
	return p.settleItem(&rendered, nil), true
}

// unpublished counts on the pass line, by its render's outcome, a new
// release this pass cannot publish: one whose title or twin check did not
// finish (deferred), one held for a refused title, an AnimeBytes release
// with no passkey to build its link (the operator nudge: see journalLink),
// and one with no key or no occurrence that renders, for want of a link, a
// title or a field within the persisted cap (unresolvable), so an upstream
// data change surfaces instead of silently shrinking the feed.
func (js *journalStats) unpublished(o renderOutcome) {
	switch o {
	case renderDeferred:
		js.deferred++
	case renderHeld:
		js.held++
	case renderNoPasskey:
		js.abSkippedNoPasskey++
	case renderUnresolvable:
		js.unresolvable++
	}
}

// applyTitles serves each journal item's harvested tracker title as the
// pass's audit decides it (titleAudit.served). An item the audit does not
// judge keeps its title: a de-curated one, which the audit holds no census
// for, and one whose audit did not finish, which keeps the title its render
// approved this pass. An item this pass withholds (TitlePolicy 0) is not
// judged at all: no read is spent on it and nothing is reported for it, and
// it stays withheld. The cache holds the raw title only, so every decision
// starts from what the tracker wrote. GUIDs never change with the title, so
// a new title cannot re-trigger a grab.
func applyTitles(items []journalItem, titles map[string]string, audit titleAudit) {
	for i := range items {
		raw := titles[items[i].Key]
		if raw == "" || items[i].TitlePolicy != titlePolicyVersion {
			continue
		}
		if title, judged := audit.served(items[i].Key, raw); judged {
			items[i].Title = title
		}
	}
}

// titleBasis is what an edit of a harvested title rests on: the file facts
// its holders agreed on and the season the raw title states; a holder that
// contradicts it vetoes the edit (contradicts).
type titleBasis struct {
	Files  fileFacts
	Season int
	// Seasoned is whether the raw title states Season: a season or
	// episodes reading, where an absolute one states none.
	Seasoned bool
}

// fileFacts is what one holder's files state about its payload
// (holderWordOf).
type fileFacts struct {
	// Coverage digests the census spans sorted and merged into runs
	// (coverageOf), "" when a file names no episode of its own.
	Coverage string
	Revision release.Revision
	// First and Last are a single episode's numbers, 0 when its
	// representative file states none, which renderToken refuses.
	First int
	Last  int
	Grade packEvidence
}

// agrees reports whether two holders' files state the same grade, revision
// and single-episode numbers; their coverage is folded apart
// (packCensus.vetoes).
func (f *fileFacts) agrees(g *fileFacts) bool {
	return f.Grade == g.Grade && f.Revision == g.Revision && f.First == g.First && f.Last == g.Last
}

// holderWord is one holder's evidence on a harvested title.
type holderWord struct {
	files       fileFacts
	season      int
	seasonKnown bool
	// twoSeasons: its files name two real seasons (packSeason).
	twoSeasons bool
}

// contradicts reports whether holder h vetoes an edit resting on b: its
// entry's known resolved season is not the season the title states, its files
// name two real seasons under a stated season, or they state another grade,
// revision or episode.
func (b *titleBasis) contradicts(h *holderWord) bool {
	if b.Seasoned && (h.seasonKnown && h.season != b.Season || h.twoSeasons) {
		return true
	}
	return h.files.Grade != packEvidenceUnknown && !h.files.agrees(&b.Files)
}

// packCensus is the evidence a pass holds about one journal item's harvested
// title: each holder's word and how many info hashes the item's identity is
// known by (two or more name two payloads).
type packCensus struct {
	holders []holderWord
	hashes  int
}

// twoPayloads reports whether the item's identity names two payloads, which
// vetoes every edit.
func (c *packCensus) twoPayloads() bool { return c.hashes > 1 }

// vetoes reports whether the holders contradict an edit resting on b: a
// holder contradicts b, or two readable coverages differ, b's own first (a
// coverage one side cannot read abstains). Two payloads veto every edit
// before any basis is taken (titleAudit.served).
func (c *packCensus) vetoes(b *titleBasis) bool {
	coverage := b.Files.Coverage
	for i := range c.holders {
		h := &c.holders[i]
		if b.contradicts(h) {
			return true
		}
		switch {
		case h.files.Coverage == "":
		case coverage == "":
			coverage = h.files.Coverage
		case h.files.Coverage != coverage:
			return true
		}
	}
	return false
}

// basis is the basis an edit of a title read as p would rest on: the files of
// the first holder that states facts, and p's season.
func (c *packCensus) basis(p *lineRead) titleBasis {
	b := titleBasis{Season: p.season, Seasoned: p.kind != placeAbsolute}
	if i := slices.IndexFunc(c.holders, func(h holderWord) bool { return h.files.Grade != packEvidenceUnknown }); i >= 0 {
		b.Files = c.holders[i].files
	}
	return b
}

// saw reports whether a holder's files have grade g, which the warnings read
// whatever the other holders say.
func (c *packCensus) saw(g packEvidence) bool {
	return slices.ContainsFunc(c.holders, func(h holderWord) bool { return h.files.Grade == g })
}

// titleAudit is applyTitles' title-vs-file-list cross-check, and the one place a
// harvested title is edited: census holds the pass's evidence per journal key
// (journalPass.census), check reads the titles, and report is the per-pass
// diagnostic sink (FeedWriter.packDisagreementReporter). The zero value judges
// nothing.
type titleAudit struct {
	census map[string]packCensus
	check  *titleCheck
	report func(key string, titlePack, filesPack, corrected bool)
}

// served returns the title to serve for one item's harvested title raw, and
// whether the audit judged it: not when it holds no census for the key, nor
// when a read the decision needs (raw's, or its edit's approval) did not
// finish. It edits the title only on a reading both lines give plainly
// (titleRead.plain) that no holder vetoes (packCensus.vetoes,
// titleBasis.edit), and reports a disagreement between the title and the file
// list; any other reading is Unknown and served as written. Two payloads veto
// every edit, so raw is then served as written whatever its read gives, and
// that read only feeds the report.
func (a titleAudit) served(key, raw string) (string, bool) {
	c, ok := a.census[key]
	if !ok {
		return "", false
	}
	r := a.check.read(raw)
	p, plain := r.plain()
	title, corrected := raw, false
	switch {
	case c.twoPayloads():
	case r.outcome == titleDeferred:
		return "", false
	case plain:
		if b := c.basis(&p); !c.vetoes(&b) {
			var o titleOutcome
			if title, corrected, o = b.edit(a.check, &r, &p, raw); o == titleDeferred {
				return "", false
			}
		}
	}
	a.disagreement(key, &r, &p, plain, &c, corrected)
	return title, true
}

// disagreement reports how title reading r (p when plain) disagrees with the
// holders' files: a whole-season reading over one episode, plain or not, since
// Sonarr may take the episode as a season; or one plain episode over a pack. A
// read that did not finish reports nothing.
func (a titleAudit) disagreement(key string, r *titleRead, p *lineRead, plain bool, c *packCensus, corrected bool) {
	switch {
	case c.saw(packEvidenceSingle) && r.readsSeason():
		a.warn(key, true, false, corrected)
	case plain && p.kind != placeSeason && p.first == p.last && c.saw(packEvidencePack):
		a.warn(key, false, true, false)
	}
}

// titleEdit is a journal edit of a harvested title: the edited title and the
// placement it must read as, its numbers at bytes [start, end).
type titleEdit struct {
	title      string
	w          wanted
	start, end int
}

// edit decides one plain, unvetoed reading p of raw: a whole season over a
// single-episode list becomes that episode of the title's season (correct),
// and a title reading an older revision than the payload gets the payload's
// after its token (withRevision). The edit is served only once it reads as
// made (editOf, approved), else raw is; corrected reports a served
// correction, and o is titleDeferred when the edit's check did not finish.
func (b *titleBasis) edit(check *titleCheck, r *titleRead, p *lineRead, raw string) (title string, corrected bool, o titleOutcome) {
	ed := titleEdit{title: raw, w: p.wanted(), start: p.tokenStart, end: p.tokenEnd}
	if p.kind == placeSeason && b.Files.Grade == packEvidenceSingle {
		corrected = b.correct(&ed)
	}
	rev := release.ParseTitleRevision(raw)
	if revised := withRevision(ed.title, ed.end, b.Files.Revision); revised != ed.title {
		ed.title, rev = revised, b.Files.Revision
	}
	if ed.title == raw {
		return raw, false, titleOK
	}
	e, ok := editOf(r, ed.w, ed.start, ed.end)
	if !ok || !wireReady(ed.title, rev) {
		return raw, false, titleRefused
	}
	if o = check.approved(ed.title, &e); o != titleOK {
		return raw, false, o
	}
	return ed.title, corrected, o
}

// correct turns ed, a whole season over b's single-episode list, into that
// episode of the title's season, keeping every other byte, and reports
// whether it did: not when the list names no one episode.
func (b *titleBasis) correct(ed *titleEdit) bool {
	w := wanted{kind: wantEpisodes, season: ed.w.season, first: b.Files.First, last: b.Files.Last}
	token := renderToken(w)
	if token == "" {
		return false
	}
	ed.title = ed.title[:ed.start] + token + ed.title[ed.end:]
	ed.w, ed.end = w, ed.start+len(token)
	return true
}

// warn reports one disagreement through the audit's sink, if it has one.
func (a titleAudit) warn(key string, titlePack, filesPack, corrected bool) {
	if a.report == nil {
		return
	}
	a.report(key, titlePack, filesPack, corrected)
}

// censusOf reads the evidence (packCensus) of one journal item's holders
// (holdersOf), with the count of hashes its identity is known by, so the
// audit can tell what a harvested title claims from what the release ships.
func censusOf(holders []curatedRef, hashes int, infoFor EntryInfoFunc) packCensus {
	c := packCensus{holders: make([]holderWord, 0, len(holders)), hashes: hashes}
	for _, ref := range holders {
		c.holders = append(c.holders, holderWordOf(ref, infoFor))
	}
	return c
}

// holderWordOf is what one holder states: its files' facts, whether they name
// two real seasons, and its entry's resolved season. A holder whose files name
// no episode states no file facts.
func holderWordOf(ref curatedRef, infoFor EntryInfoFunc) holderWord {
	t := ref.torrent
	info := infoFor(ref.entry.AniListID)
	_, oneSeason, named := packSeason(t.Files)
	h := holderWord{season: info.Season, seasonKnown: info.SeasonKnown, twoSeasons: named && !oneSeason}
	grade := packEvidenceOf(t)
	if grade == packEvidenceUnknown {
		return h
	}
	h.files = fileFacts{Grade: grade, Revision: classify.PayloadRevision(t.Files), Coverage: coverageOf(t.Files)}
	if grade == packEvidenceSingle {
		if span, ok := episodeSpan(t.Files); ok {
			h.files.First, h.files.Last = span.First, span.Last
		}
	}
	return h
}

// coverageOf digests a census's episode coverage: its spans sorted and merged
// into runs, so it keeps each file's season, absolute numbering and gaps; ""
// when a file names no episode of its own (payload.Spans).
func coverageOf(files []seadex.File) string {
	spans, ok := payload.Spans(payload.Census(files))
	if !ok || len(spans) == 0 {
		return ""
	}
	slices.SortFunc(spans, func(a, b payload.EpisodeSpan) int {
		return cmp.Or(cmp.Compare(a.Season, b.Season), cmp.Compare(a.First, b.First), cmp.Compare(a.Last, b.Last))
	})
	var text []byte
	run := spans[0]
	for _, s := range spans[1:] {
		if s.Season == run.Season && s.First <= run.Last+1 {
			run.Last = max(run.Last, s.Last)
			continue
		}
		text = appendRun(text, run)
		run = s
	}
	sum := sha256.Sum256(appendRun(text, run))
	return hex.EncodeToString(sum[:16])
}

// appendRun appends one coverage run's text, "season:first-last;".
func appendRun(text []byte, s payload.EpisodeSpan) []byte {
	text = strconv.AppendInt(text, int64(s.Season), 10)
	text = append(text, ':')
	text = strconv.AppendInt(text, int64(s.First), 10)
	text = append(text, '-')
	text = strconv.AppendInt(text, int64(s.Last), 10)
	return append(text, ';')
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
