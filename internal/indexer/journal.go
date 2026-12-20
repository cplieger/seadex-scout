package indexer

import (
	"cmp"
	"crypto/sha256"
	"encoding/hex"
	"maps"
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
	// Proof is the one info hash Key's occurrences named while SeaDex showed
	// one (proofOf). It is never served, and a pass reads it only to take
	// away: the warned closure (splitCurationWarned) and the holders that may
	// veto (proofHolders).
	Proof string `json:"Proof,omitempty"`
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
	// NonAired is whether the series a stored render is placed in uses a
	// non-aired episode order this pass (applyStoredOrder): the reader serves
	// neither its twin nor, for a series render, the item (servedItems).
	NonAired bool `json:"NonAired,omitempty"`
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
	infoFor   EntryInfoFunc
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

// veto records a holder that may only take the id away (itemIdentity's
// vetoers): a positive id other than the one the holders named sets the
// conflict bit, and it never names one itself. It runs after every add.
func (v *tvdbVote) veto(id int) {
	if id > 0 && v.id > 0 && id != v.id {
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
// (renderJournalItem). The new-release path counts each one it cannot
// publish (journalStats.unpublished), and the carry path acts on it
// (refreshCarriedItem, withholdUnrenderable).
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

// renderJournalItem projects the journal item for key from its current
// curated occurrences, tried in the order below: it renders the first whose
// fields fit (occurrenceItem) and whose title rssTitle gives within the cap,
// takes the twin vote there, and tries the next when the twin's GUID does not
// fit. It stops deferred at an occurrence whose title check did not finish,
// or when the twin vote settles unfinished (renderTwin.stamp). stored
// is the carried item this render refreshes, nil for a new release: its
// GUID, while it still proves the key, is the one kept.
func (w *FeedWriter) renderJournalItem(c *titleCheck, key string, refs []curatedRef, hashRefs hashLookup, infoFor EntryInfoFunc, stored *journalItem) renderedItem {
	// Two occurrences of one key can share an AniList id (a duplicated trs
	// relation row); catalogue order breaks a tie on every key below.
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
	id := identityOf(key, refs, stored, hashRefs)
	var twin renderTwin
	var misses renderMisses
	for _, occ := range ordered {
		info := infoFor.ref(occ.entry.AniListID)
		it, vote, linkless, ok := w.occurrenceItem(occ, info, key, &id, infoFor, stored)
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
			misses.tooLong = true
			continue
		}
		twinO := twin.stamp(&it, c, id.everyHolder(), infoFor)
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
// the persisted cap and the render can use occ, so its own title is never
// read otherwise (it can still be a holder a sibling's twin vote reads);
// linkless reports a resolvable AnimeBytes listing whose passkey is unusable
// (journalLink).
func (w *FeedWriter) occurrenceItem(occ curatedRef, info *EntryInfo, key string, id *itemIdentity, infoFor EntryInfoFunc, stored *journalItem) (it journalItem, vote tvdbVote, linkless, ok bool) {
	dl, resolved, linkless := w.journalLink(occ.torrent)
	if !resolved {
		return it, vote, linkless, false
	}
	if synthesizeTitle(occ.torrent, info) == "" {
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
		Proof:                id.proof,
		AniListID:            occ.entry.AniListID,
		TitlePolicy:          titlePolicyVersion,
		NonFilm:              info.Kind != KindMovie,
	}
	if !journalIdentityMatches(&it) {
		// The GUID-to-Key invariant at creation: an occurrence whose page URL is
		// unpublishable (a bad-port-bearing URL that still passes trackerKey)
		// would journal an item every reader load drops as undecodable.
		return journalItem{}, vote, false, false
	}
	it.GUID = keptGUID(stored, it.GUID)
	vote = foldHolders(&it, id, infoFor)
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
// occurrence whose title rssTitle gave and that fits the cap.
type renderTwin struct {
	vote  titleVote
	taken bool
}

// stamp gives it, whose title fits, the twin the vote names when the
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
// returns for the caller to collapse once every holder has been seen. A
// vetoer only takes the id away (tvdbVote.veto).
func foldHolders(it *journalItem, id *itemIdentity, infoFor EntryInfoFunc) tvdbVote {
	var vote tvdbVote
	for _, ref := range id.holders {
		if ref.torrent.IsBest {
			it.DownloadVolumeFactor = dvfBest
		}
		info := infoFor(ref.entry.AniListID)
		vote.add(info.TvdbID)
		foldHolderCategories(it, &info)
	}
	for _, ref := range id.vetoers {
		vote.veto(infoFor(ref.entry.AniListID).TvdbID)
	}
	// The union above appends in catalogue order, which is the one input
	// renderJournalItem's sort exists to neutralize: without a canonical order a
	// torrent attached to both a movie and a series entry persists and serves its
	// categories in whichever order PocketBase returned the relation in.
	slices.Sort(it.Categories)
	return vote
}

// twinVote is the holders' vote on the Sonarr item title, for
// renderTwin.stamp. It looks for a read-free veto before any reader call,
// building each holder's candidate (twinCandidate): it stops at a holder
// with none or with one not ready for the wire, or at a second different
// title. Then each candidate's check (verdict) votes: a refusal vetoes,
// even after a check that did not finish left the vote unresolved.
func twinVote(c *titleCheck, holders []curatedRef, infoFor EntryInfoFunc) titleVote {
	var twin titleVote
	checks := make([]candidate, 0, len(holders))
	for _, ref := range holders {
		info := infoFor(ref.entry.AniListID)
		cand, _, _, _ := twinCandidate(ref.torrent, &info)
		twin.addCandidate(&cand)
		if twin.vetoed() {
			return twin
		}
		checks = append(checks, cand)
	}
	for _, cand := range checks {
		switch cand.verdict(c) {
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

// itemIdentity is a journal item's identity at one pass: its key, the
// distinct valid info hashes its key's current occurrences carry, and its
// proof hash. holders are the key's occurrences and every other occurrence
// carrying one of hashes (holdersOf), the evidence every fold reads; vetoers
// are the occurrences that carry the proof hash alone, which may only take
// away (a tvdb id, a twin, an edit), so the proof hash never makes the feed
// say more.
type itemIdentity struct {
	hashes  []string
	proof   string
	holders []curatedRef
	vetoers []curatedRef
}

// identityOf is the identity of the item for key whose current occurrences
// are refs; stored is the carried item, nil for a new release.
func identityOf(key string, refs []curatedRef, stored *journalItem, hashRefs hashLookup) itemIdentity {
	var prior string
	if stored != nil {
		prior = stored.Proof
	}
	id := itemIdentity{hashes: currentHashes(refs), proof: proofOf(prior, refs)}
	id.holders = holdersOf(key, refs, id.hashes, hashRefs)
	if hashRefs != nil && id.proof != "" && !slices.Contains(id.hashes, id.proof) {
		id.vetoers = hashRefs(id.proof)
	}
	return id
}

// everyHolder is the holders, then the vetoers: the twin vote's electorate,
// whose vote serves a twin only when every one of them names it.
func (id *itemIdentity) everyHolder() []curatedRef {
	if len(id.vetoers) == 0 {
		return id.holders
	}
	return append(slices.Clone(id.holders), id.vetoers...)
}

// payloads is how many info hashes the identity is known by: two or more
// name two payloads.
func (id *itemIdentity) payloads() int {
	if id.proof != "" && !slices.Contains(id.hashes, id.proof) {
		return len(id.hashes) + 1
	}
	return len(id.hashes)
}

// currentHashes is the sorted distinct valid info hashes refs carry.
func currentHashes(refs []curatedRef) []string {
	var hashes []string
	for _, ref := range refs {
		if h := validInfoHash(ref.torrent.InfoHash); h != "" && !slices.Contains(hashes, h) {
			hashes = append(hashes, h)
		}
	}
	slices.Sort(hashes)
	return hashes
}

// proofOf is the proof hash of a key whose current occurrences are refs and
// whose item stored prior: the one valid hash refs carry, none when they
// carry two different ones, and prior when they carry none (SeaDex redacted
// or withdrew the hash, or the key left the curation set).
func proofOf(prior string, refs []curatedRef) string {
	switch hashes := currentHashes(refs); len(hashes) {
	case 0:
		return prior
	case 1:
		return hashes[0]
	}
	return ""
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
	if p.ev.warned.retracts(it) {
		p.js.warned++
		return journalItem{}, false
	}
	if refs, curated := p.ev.cur[it.Key]; curated {
		return p.refreshCarriedItem(it, refs)
	}
	kept, keptOK := p.carryStoredItem(it)
	if keptOK {
		p.decuratedVotes(&kept)
		p.js.storedDecurated++
	}
	return kept, keptOK
}

// decuratedVotes applies to a de-curated item the votes of the live
// occurrences that carry its proof hash under other keys (the same bytes):
// two different positive tvdb ids remove its id, and a twin vote that does
// not settle on its stored twin removes the twin. A vote only removes, and
// what it removed is stored, so it stays removed to the item's age-out. Its
// edit is judged with its census (journalPass.census, titleAudit.title).
func (p *journalPass) decuratedVotes(it *journalItem) {
	holders := p.ev.proofHolders(it.Proof)
	if len(holders) == 0 {
		return
	}
	var vote tvdbVote
	vote.add(it.TvdbID)
	for _, ref := range holders {
		vote.add(p.infoFor(ref.entry.AniListID).TvdbID)
	}
	if vote.conflict {
		// The id is also the series applyStoredOrder checks: an item withheld
		// for a non-aired order could not be checked again without it, so it
		// stays withheld to its age-out.
		if it.NonAired {
			it.TitlePolicy = 0
		}
		it.TvdbID = 0
	}
	if it.SonarrTitle == "" {
		return
	}
	switch name, o := twinVote(p.check, holders, p.infoFor).settle(); {
	case o == titleRefused, o == titleOK && name != it.SonarrTitle:
		it.setTwin("")
	}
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
// GUID-identity gate, with its order visibility derived (applyStoredOrder).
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
	kept := *it
	p.applyStoredOrder(&kept)
	return kept, true
}

// applyStoredOrder derives a stored render's NonAired this pass: whether
// Sonarr numbers in a non-aired order the series the current EntryInfo of the
// entry whose title it carries names, or the series its stored TvdbID names,
// since the entry's mapping may have moved since the render. Every holder
// twins identically (titleVote), so that series is the twin's too. The render
// stays whole, so the item is served again once the series is in aired order.
func (p *journalPass) applyStoredOrder(it *journalItem) {
	it.NonAired = p.infoFor(it.AniListID).NonAiredOrder || p.nonAired(it.TvdbID)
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
	kept.Proof = proofOf(it.Proof, p.ev.cur[it.Key])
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

// settleItem makes the journal item of a served or deferred render: the tvdb
// id vote resolves here, and a carried item (stored) keeps its FirstSeen as
// its date. Only a carried item settles deferred (newJournalItem publishes a
// new one whole or not yet): it is withheld (TitlePolicy 0), under its
// stored title when its own title check did not finish.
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

// census is the pass's evidence (packCensus) for each journal item in feeds:
// a curated item is judged on its whole identity (identityOf), and a
// de-curated one on the live occurrences that carry its proof hash, which
// may only remove its edit (packCensus.removalOnly).
func (p *journalPass) census(feeds ...[]journalItem) map[string]packCensus {
	census := make(map[string]packCensus)
	for _, feed := range feeds {
		for i := range feed {
			it := &feed[i]
			if refs := p.ev.cur[it.Key]; len(refs) > 0 {
				id := identityOf(it.Key, refs, it, p.ev.hashRefs)
				census[it.Key] = censusOf(&id, p.infoFor)
				continue
			}
			if holders := p.ev.proofHolders(it.Proof); len(holders) > 0 {
				c := censusOf(&itemIdentity{proof: it.Proof, holders: holders}, p.infoFor)
				c.removalOnly = true
				census[it.Key] = c
			}
		}
	}
	return census
}

// growJournal adds the newly published releases to the per-scope journals.
// Novelty is decided per identity, a key with the publication signals of all
// its current occurrences (publicationIdentities), in two phases, so neither
// the catalogue's order nor which key an alias appears under decides how
// many items one payload gets: every already-published identity records its
// aliases first (recordAliases), then the other keys are judged in sorted
// order (journalIfNew).
func (p *journalPass) growJournal(entries []seadex.Entry) (nyaa, ab []journalItem) {
	ids := publicationIdentities(p.ev.cur)
	keys := slices.Sorted(maps.Keys(ids))
	aliased := p.recordAliases(keys, ids)
	for _, key := range keys {
		if aliased[key] {
			continue
		}
		it, ok := p.journalIfNew(key, ids[key])
		if !ok {
			continue
		}
		it.FirstSeen, it.PubDate = p.now, p.now
		p.js.added++
		if scopeOfKey(key) == upstreamAB {
			ab = append(ab, it)
		} else {
			nyaa = append(nyaa, it)
		}
	}
	p.countKeyless(entries, ids)
	return nyaa, ab
}

// publicationIdentities is each journal key's publication signals: its key
// and the scope-namespaced valid info hash of each of its occurrences
// (publicationSignals).
func publicationIdentities(cur map[string][]curatedRef) map[string][]string {
	ids := make(map[string][]string, len(cur))
	for key, refs := range cur {
		sig := []string{key}
		for _, ref := range refs {
			for _, s := range publicationSignals(trackerScope(ref.torrent.Tracker), ref.torrent) {
				if !slices.Contains(sig, s) {
					sig = append(sig, s)
				}
			}
		}
		ids[key] = sig
	}
	return ids
}

// recordAliases is growJournal's first phase: each key whose identity shares
// a signal with the publication log, the previous passes' or one this phase
// recorded, is already published, and records every signal of its identity,
// until no key is left that shares one. It returns those keys.
func (p *journalPass) recordAliases(keys []string, ids map[string][]string) map[string]bool {
	aliased := make(map[string]bool)
	for grew := true; grew; {
		grew = false
		for _, key := range keys {
			if !aliased[key] && p.alreadyPublished(ids[key]) {
				aliased[key], grew = true, true
				p.record(ids[key])
			}
		}
	}
	return aliased
}

// alreadyPublished reports whether any of an identity's signals is already
// in the publication log - either from a previous pass or from earlier in
// THIS one, so two keys naming the same payload cannot both journal it.
func (p *journalPass) alreadyPublished(ids []string) bool {
	for _, id := range ids {
		if p.published[id] || p.publish[id] {
			return true
		}
	}
	return false
}

// record appends an identity's signals to this pass's publication set.
// APPEND is the log's only rule: nothing here ever removes an entry, because you
// cannot un-serve something.
func (p *journalPass) record(ids []string) {
	for _, id := range ids {
		p.publish[id] = true
	}
}

// journalIfNew is growJournal's second phase for one key not yet published,
// whose identity is ids: it materializes the key's journal item when the
// release is genuinely new and servable. It is the ONE site that decides what
// enters the publication log for a new key, and every arm below says which of
// the three things it is doing: publishing, baselining a disabled scope, or
// recording nothing at all.
func (p *journalPass) journalIfNew(key string, ids []string) (journalItem, bool) {
	if p.alreadyPublished(ids) {
		// An identity this phase published shares a signal: not new. Recording
		// every signal is an APPEND like any other, and makes the next pass's
		// first phase find this key by its own.
		p.record(ids)
		return journalItem{}, false
	}
	if !p.w.enablement.enabled(scopeOfKey(key)) {
		// BASELINING a disabled scope, not recording a refusal: this write is
		// the one that keeps re-enabling a tracker from re-broadcasting its
		// whole catalogue. The README's off switch: nothing is persisted for
		// the release itself.
		p.record(ids)
		return journalItem{}, false
	}
	it, ok := p.newJournalItem(key)
	if !ok {
		// Not publishable this pass, for the reason newJournalItem counted.
		// Nothing is recorded, so a later pass that renders it publishes it then.
		return journalItem{}, false
	}
	p.record(ids)
	return it, true
}

// countKeyless counts on the pass line, as unresolvable, each release of an
// enabled scope that no torrent with a journal key stands for (a tail tracker
// trackerKey refuses, such as AnimeTosho, or an upstream DATA defect on a
// supported one: a URL failing the ownership gate). A keyless torrent whose
// hash a key's identity or the publication log holds is that release, so it
// is not counted again; the others count once per URL, or each on its own
// when it has no URL.
func (p *journalPass) countKeyless(entries []seadex.Entry, ids map[string][]string) {
	keyed := make(map[string]bool)
	for _, sig := range ids {
		for _, s := range sig {
			keyed[s] = true
		}
	}
	counted := make(map[string]bool)
	for i := range entries {
		for j := range entries[i].Torrents {
			if t := &entries[i].Torrents[j]; p.keylessRelease(t, keyed) && (t.URL == "" || !counted[t.URL]) {
				counted[t.URL] = true
				p.js.unpublished(renderUnresolvable)
			}
		}
	}
}

// keylessRelease reports whether t is a release of an enabled scope with no
// journal key that neither a keyed identity of this pass (keyed) nor the
// publication log stands for.
func (p *journalPass) keylessRelease(t *seadex.Torrent, keyed map[string]bool) bool {
	scope := trackerScope(t.Tracker)
	if journalKey(t) != "" || !p.w.enablement.enabled(scope) {
		return false
	}
	sig := publicationSignals(scope, t)
	return !slices.ContainsFunc(sig, func(s string) bool { return keyed[s] }) && !p.alreadyPublished(sig)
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

// unpublished counts on the pass line a new release this pass cannot
// publish, by its render's outcome: deferred, held, no passkey (the operator
// nudge: see journalLink) or unresolvable. countKeyless also counts a
// keyless release unresolvable.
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

// applyTitles serves each current-policy journal item's harvested tracker
// title as the audit decides it (titleAudit.served); an item the audit does
// not judge, or that this pass withholds, keeps its title. The cache holds
// the raw title, so each decision starts from what the tracker wrote; the
// GUID, the RSS dedupe identity, never changes with the title.
func applyTitles(items []journalItem, titles map[string]string, audit titleAudit) {
	for i := range items {
		raw := titles[items[i].Key]
		if raw == "" || items[i].TitlePolicy != titlePolicyVersion {
			continue
		}
		if title, judged := audit.title(&items[i], raw); judged {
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
	// NonAired is whether a holder's series is numbered in a non-aired
	// order, under which the edit writes no placement (correct).
	NonAired bool
}

// fileFacts is what one holder's files state about its payload
// (holderWordOf).
type fileFacts struct {
	// Coverage digests the census spans sorted and merged into runs
	// (coverageOf), "" when a file names no episode of its own.
	Coverage string
	Revision release.Revision
	// Span is a single episode's span as its representative file states it
	// (episodeSpan): its season (payload.AbsoluteSeason for an absolute
	// number) and its numbers; Spanned is whether the file states one.
	Span    payload.EpisodeSpan
	Spanned bool
	Grade   packEvidence
}

// agrees reports whether two holders' files state the same grade and
// revision and, for one episode, the same span, which both must state; their
// coverage is folded apart (packCensus.vetoes).
func (f *fileFacts) agrees(g *fileFacts) bool {
	if f.Grade != g.Grade || f.Revision != g.Revision {
		return false
	}
	return f.Grade != packEvidenceSingle || f.Spanned && g.Spanned && f.Span == g.Span
}

// holderWord is one holder's evidence on a harvested title.
type holderWord struct {
	files       fileFacts
	season      int
	seasonKnown bool
	// twoSeasons: its files name two real seasons (packSeason).
	twoSeasons bool
	// vetoOnly: the holder carries only the item's proof hash
	// (itemIdentity.vetoers), so it can veto an edit but never be its basis.
	vetoOnly bool
	// nonAired: Sonarr numbers the holder's entry's series in a non-aired
	// order (EntryInfo.NonAiredOrder).
	nonAired bool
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

// statesOtherSeason reports whether f's stated span names a season other than
// season; an absolute number names none.
func (f *fileFacts) statesOtherSeason(season int) bool {
	return f.Spanned && f.Span.Season != payload.AbsoluteSeason && f.Span.Season != season
}

// packCensus is the evidence a pass holds about one journal item's harvested
// title: each holder's word and how many info hashes the item's identity is
// known by (two or more name two payloads).
type packCensus struct {
	holders []holderWord
	hashes  int
	// removalOnly: the item left the curation set, and its holders carry
	// its proof hash; they may only take its stored edit away (removal).
	removalOnly bool
}

// twoPayloads reports whether the item's identity names two payloads, which
// vetoes every edit.
func (c *packCensus) twoPayloads() bool { return c.hashes > 1 }

// vetoes reports whether the holders contradict an edit resting on b: a
// holder contradicts b, two readable coverages differ, b's own first (a
// coverage one side cannot read abstains), or, where no holder resolves a
// season, b's files state a season other than the title's.
func (c *packCensus) vetoes(b *titleBasis) bool {
	coverage := b.Files.Coverage
	resolved := false
	for i := range c.holders {
		h := &c.holders[i]
		if b.contradicts(h) {
			return true
		}
		resolved = resolved || h.seasonKnown
		switch {
		case h.files.Coverage == "":
		case coverage == "":
			coverage = h.files.Coverage
		case h.files.Coverage != coverage:
			return true
		}
	}
	// With no resolved season, the files' own season is the title's only check.
	return b.Seasoned && !resolved && b.Files.statesOtherSeason(b.Season)
}

// basis is the basis an edit of a title read as p would rest on: the files of
// the first holder that states facts and may be a basis, p's season, and
// whether a holder's series is in a non-aired order.
func (c *packCensus) basis(p *lineRead) titleBasis {
	b := titleBasis{Season: p.season, Seasoned: p.kind != placeAbsolute}
	b.Files = c.baseFiles()
	b.NonAired = slices.ContainsFunc(c.holders, func(h holderWord) bool { return h.nonAired })
	return b
}

// baseFiles is the files of the first holder that states facts and is not
// a vetoer.
func (c *packCensus) baseFiles() fileFacts {
	if i := slices.IndexFunc(c.holders, func(h holderWord) bool { return !h.vetoOnly && h.files.Grade != packEvidenceUnknown }); i >= 0 {
		return c.holders[i].files
	}
	return fileFacts{}
}

// readFreeVeto reports whether the holders' files contradict each other,
// which vetoes every edit whatever the title reads.
func (c *packCensus) readFreeVeto() bool {
	return c.vetoes(&titleBasis{Files: c.baseFiles()})
}

// removal is a de-curated item's answer, title and judged being judge's for
// its raw title: its stored title current is kept unless the holders
// contradict it, which serves raw: a judged title other than current, or,
// when nothing was judged, holders whose files contradict each other. It
// never serves an edit current does not hold.
func (c *packCensus) removal(current, raw, title string, judged bool) (string, bool) {
	if current != raw && (judged && title != current || !judged && c.readFreeVeto()) {
		return raw, true
	}
	return "", false
}

// readDecides reports whether a harvested title's reading can change what
// judge serves or what disagreement reports. With two payloads judge serves
// the title whatever it reads, and disagreement warns only where a holder's
// files grade one episode or a pack.
func (c *packCensus) readDecides() bool {
	return !c.twoPayloads() || c.saw(packEvidenceSingle) || c.saw(packEvidencePack)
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

// title is the answer for it's harvested title raw: served's, and for a
// de-curated item removal's.
func (a titleAudit) title(it *journalItem, raw string) (string, bool) {
	title, judged := a.served(it.Key, raw)
	if c := a.census[it.Key]; c.removalOnly {
		return c.removal(it.Title, raw, title, judged)
	}
	return title, judged
}

// served is judge's answer for the harvested title raw of the item at key,
// after raw's read where its reading can change that answer (readDecides);
// unjudged without a census for the key.
func (a titleAudit) served(key, raw string) (string, bool) {
	c, ok := a.census[key]
	if !ok {
		return "", false
	}
	r := titleRead{outcome: titleDeferred}
	if c.readDecides() {
		r = a.check.read(raw)
	}
	return a.judge(key, raw, &r, &c)
}

// judge decides raw from its reading r over census c. With two payloads it
// serves raw, judged even when r is titleDeferred; otherwise nothing is
// judged when r or the edit's check is titleDeferred, and a judged raw is
// served as titleBasis.edit decides when r reads plainly and no holder
// vetoes, as written otherwise. disagreement decides what a judged title
// reports.
func (a titleAudit) judge(key, raw string, r *titleRead, c *packCensus) (string, bool) {
	p, plain := r.plain()
	title, corrected := raw, false
	switch {
	case c.twoPayloads():
	case r.outcome == titleDeferred:
		return "", false
	case plain:
		if b := c.basis(&p); !c.vetoes(&b) {
			var o titleOutcome
			if title, corrected, o = b.edit(a.check, r, &p, raw); o == titleDeferred {
				return "", false
			}
		}
	}
	// A de-curated item serves no correction this pass makes (removal).
	a.disagreement(key, r, &p, plain, c, corrected && !c.removalOnly)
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
	if p.kind == placeSeason && b.Files.Grade == packEvidenceSingle && !b.NonAired {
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
	w := wanted{kind: wantEpisodes, season: ed.w.season, first: b.Files.Span.First, last: b.Files.Span.Last}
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

// censusOf reads the evidence (packCensus) of one journal item's identity:
// its holders' words, then its vetoers', and the count of hashes it is known
// by, so the audit can tell what a harvested title claims from what the
// release ships.
func censusOf(id *itemIdentity, infoFor EntryInfoFunc) packCensus {
	c := packCensus{holders: make([]holderWord, 0, len(id.holders)+len(id.vetoers)), hashes: id.payloads()}
	for _, ref := range id.holders {
		c.holders = append(c.holders, holderWordOf(ref, infoFor))
	}
	for _, ref := range id.vetoers {
		h := holderWordOf(ref, infoFor)
		h.vetoOnly = true
		c.holders = append(c.holders, h)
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
	h := holderWord{season: info.Season, seasonKnown: info.SeasonKnown, twoSeasons: named && !oneSeason, nonAired: info.NonAiredOrder}
	grade := packEvidenceOf(t)
	if grade == packEvidenceUnknown {
		return h
	}
	h.files = fileFacts{Grade: grade, Revision: classify.PayloadRevision(t.Files), Coverage: coverageOf(t.Files)}
	if grade == packEvidenceSingle {
		h.files.Span, h.files.Spanned = episodeSpan(t.Files)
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
