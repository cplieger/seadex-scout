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
	// counted is every key whose first listing this pass rendered, so a key
	// two entries list is rendered and counted once (journalIfNew).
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
// curation-warned exclusion graph is built over (collectWarnedIdentities),
// where a warning against the bytes must retract every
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
	id := identityOf(key, refs, hashRefs)
	specials, _, agreed := specialDecision(id.holders, infoFor)
	mayPlace := !specials || agreed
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
		title, o := c.rssTitle(occ.torrent, info, mayPlace)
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
		twinO := twin.stamp(&it, c, id.holders, infoFor)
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
// returns for the caller to collapse once every holder has been seen.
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
	for _, c := range categoriesFor(it.filmTitled(info)) {
		if !slices.Contains(it.Categories, c) {
			it.Categories = append(it.Categories, c)
		}
	}
}

// filmTitled reports whether it carries a film's title, by its stored NonFilm
// or by info. With any holder's info the item is listed under Movies
// (foldHolderCategories); with the info of its own entry no harvest edit
// writes a placement into it (journalPass.census).
func (it *journalItem) filmTitled(info *EntryInfo) bool {
	return info.Kind == KindMovie || !it.NonFilm
}

// itemIdentity is a journal item's identity at one pass: the distinct valid
// info hashes its key's current occurrences carry, and its holders, the key's
// occurrences and every other occurrence carrying one of those hashes
// (holdersOf), the evidence every fold reads.
type itemIdentity struct {
	hashes  []string
	holders []curatedRef
}

// identityOf is the identity of the item for key whose current occurrences
// are refs.
func identityOf(key string, refs []curatedRef, hashRefs hashLookup) itemIdentity {
	hashes := currentHashes(refs)
	return itemIdentity{hashes: hashes, holders: holdersOf(key, refs, hashes, hashRefs)}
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
// reports whether it survives into the rebuilt journal: an item whose key the
// kept curation holds is re-rendered from those listings (refreshCarriedItem);
// any other is retracted when warned, else keeps its stored render
// (carryStoredItem).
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
	if refs, curated := p.ev.cur[it.Key]; curated {
		// The kept listings passed the warned filter; the stored hash is the
		// last render's and may predate a correction.
		return p.refreshCarriedItem(it, refs)
	}
	if p.ev.warned.retracts(it) {
		p.js.warned++
		return journalItem{}, false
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
// GUID-identity gate (storedIdentityHolds) and to applyStoredOrder.
func (p *journalPass) carryStoredItem(it *journalItem) (journalItem, bool) {
	if !p.storedIdentityHolds(it) {
		return journalItem{}, false
	}
	return p.applyStoredOrder(it)
}

// storedIdentityHolds is the GUID-to-Key gate of an arm with no fresh render
// to self-heal from: reload derives the served download link from the stored
// GUID, and a cross-key one would fetch another torrent for the item's whole
// journal window. It counts a refused item dropped.
func (p *journalPass) storedIdentityHolds(it *journalItem) bool {
	if journalIdentityMatches(it) {
		return true
	}
	p.w.log.Debug("indexer journal item refused: stored GUID no longer proves its journal identity",
		"key", it.Key, "cause", "guid-identity")
	p.js.dropped++
	return false
}

// applyStoredOrder judges a de-curated render under a non-aired order: that of
// the series the current EntryInfo of the entry whose title it carries names,
// or that of the series its stored TvdbID names, since the entry's mapping may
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
// renders, subject only to the GUID gate (storedIdentityHolds), rather than
// dropping it, since the never-pruned publication log makes a drop permanent.
// It is withheld from the wire: its stored title, twin, tvdb id and marker
// rest on evidence this pass does not hold, so no order rule applies to it
// (applyStoredOrder's drop would lose it for good). A render that approves it
// serves it again. outcome is the render's: a held item is counted only in
// journal_withheld (withheldItems), the others in storedUnrenderable too.
func (p *journalPass) withholdUnrenderable(it *journalItem, outcome renderOutcome) (journalItem, bool) {
	if !p.storedIdentityHolds(it) {
		return journalItem{}, false
	}
	kept := *it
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

// census is the pass's evidence (packCensus) for each journal item in feeds
// whose key it holds: every curated item is judged on its whole identity
// (identityOf), and a de-curated one keeps its title. A key two rows carry
// is unplaceable when either row is, whichever comes first.
func (p *journalPass) census(feeds ...[]journalItem) map[string]packCensus {
	census := make(map[string]packCensus)
	for _, feed := range feeds {
		for i := range feed {
			key := feed[i].Key
			if !p.lists(key) {
				continue
			}
			id := identityOf(key, p.ev.cur[key], p.ev.hashRefs)
			c := censusOf(&id, p.infoFor)
			own := p.infoFor(feed[i].AniListID)
			c.unplaceable = census[key].unplaceable || !placeable(&own) || feed[i].filmTitled(&own)
			census[key] = c
		}
	}
	return census
}

// lists reports whether SeaDex lists key now (the pass's curated index).
func (p *journalPass) lists(key string) bool { return len(p.ev.cur[key]) > 0 }

// listed is the rows of feed whose key SeaDex lists now, in order.
func (p *journalPass) listed(feed []journalItem) []journalItem {
	out := make([]journalItem, 0, len(feed))
	for i := range feed {
		if p.lists(feed[i].Key) {
			out = append(out, feed[i])
		}
	}
	return out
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
	p.countKeyless(entries)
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
		// an AnimeBytes record whose hash SeaDex redacts). countKeyless counts it.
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
		// BASELINING a disabled scope, not recording a refusal: this write is
		// the one that keeps re-enabling a tracker from re-broadcasting its
		// whole catalogue. The README's off switch: nothing is persisted for
		// the release itself.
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

// countOnce reports whether key is new to this pass's renders, and
// remembers it.
func (p *journalPass) countOnce(key string) bool {
	if p.counted[key] {
		return false
	}
	if p.counted == nil {
		p.counted = make(map[string]bool)
	}
	p.counted[key] = true
	return true
}

// countKeyless counts on the pass line, as unresolvable, each release of an
// enabled scope that no torrent with a journal key stands for (a tail tracker
// trackerKey refuses, such as AnimeTosho, or an upstream DATA defect on a
// supported one: a URL failing the ownership gate). A keyless torrent whose
// hash a keyed occurrence of this pass or the publication log holds is that
// release, so it is not counted again; the others count once per URL, or each
// on its own when it has no URL.
func (p *journalPass) countKeyless(entries []seadex.Entry) {
	keyed := make(map[string]bool)
	for _, refs := range p.ev.cur {
		for _, ref := range refs {
			for _, s := range publicationSignals(trackerScope(ref.torrent.Tracker), ref.torrent) {
				keyed[s] = true
			}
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
// journal key that neither a keyed occurrence of this pass (keyed) nor the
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
		if title, judged := audit.served(items[i].Key, raw); judged {
			items[i].Title = title
		}
	}
}

// titleBasis is what an edit of a harvested title rests on: the file facts
// its holders agreed on and the season the raw title states; a holder that
// contradicts it vetoes the edit (contradicts).
type titleBasis struct {
	Files fileFacts
	// Special is the holders' agreed special run (specialDecision), the one
	// placement a correction under S00 of a specials identity (Specials) may
	// write; SpecialRun is whether they agree on one.
	Special wanted
	Season  int
	// Seasoned is whether the raw title states Season: a season or
	// episodes reading, where an absolute one states none.
	Seasoned bool
	// NoPlacement is whether the edit may write no placement (correct): the
	// item carries a film's title, its own entry is not placeable, or a
	// holder's series is numbered in a non-aired order.
	NoPlacement bool
	Specials    bool
	SpecialRun  bool
}

// fileFacts is what one holder's files state about its payload
// (holderWordOf).
type fileFacts struct {
	// Coverage digests the census spans sorted and merged into runs
	// (coverageOf), "" when the census states no span for every file.
	Coverage string
	Revision release.Revision
	// Span is a single episode's span as its representative file states it
	// (episodeSpan): its season (payload.AbsoluteSeason for an absolute
	// number) and its numbers; Spanned is whether the file states one.
	Span payload.EpisodeSpan
	// Season is the one season a pack's files name (packSeason), and Named
	// whether they name one; an absolute-numbered pack under no SxxExx folder
	// names none. OwnedSeason and OwnedNamed are the same over the files' own
	// SxxExx tokens (ownedPackSeason), never a context season.
	Season      int
	OwnedSeason int
	Grade       packEvidence
	Spanned     bool
	Named       bool
	OwnedNamed  bool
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
	// nonAired: Sonarr numbers the holder's entry's series in a non-aired
	// order (EntryInfo.NonAiredOrder).
	nonAired bool
	// inexact: its files cannot tell one episode from several, or their
	// numbering restarts (payload.Episodes.Inexact).
	inexact bool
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

// statesOtherSeason reports whether f names a season other than season: a
// single episode's stated span, or the one season a pack's files name, by
// every stated season or by the files' own. An absolute number names none.
func (f *fileFacts) statesOtherSeason(season int) bool {
	if f.Spanned {
		return f.Span.Season != payload.AbsoluteSeason && f.Span.Season != season
	}
	return f.Named && f.Season != season || f.OwnedNamed && f.OwnedSeason != season
}

// packCensus is the evidence a pass holds about one journal item's harvested
// title: each holder's word and how many info hashes the item's identity is
// known by (two or more name two payloads).
type packCensus struct {
	holders []holderWord
	// special is the holders' agreed special run when specialRun; specials:
	// a holder's entry resolves season 0, so a served title may place only
	// that run (specialDecision).
	special wanted
	hashes  int
	// unplaceable: the journal item gets no app-made placement: it carries a
	// film's title (filmTitled), or its own entry is not placeable.
	unplaceable bool
	specials    bool
	specialRun  bool
}

// twoPayloads reports whether the item's identity names two payloads, which
// vetoes every edit.
func (c *packCensus) twoPayloads() bool { return c.hashes > 1 }

// vetoes reports whether the holders contradict an edit resting on b: a
// holder contradicts b or its files are inexact (save a lone holder's proven
// pack, whose edit can only add its revision to a season title), two readable
// coverages differ, b's own first (a coverage one side cannot read abstains),
// or, where no holder resolves a season, a holder's files state another season.
func (c *packCensus) vetoes(b *titleBasis) bool {
	coverage := b.Files.Coverage
	resolved, otherSeason := false, false
	for i := range c.holders {
		h := &c.holders[i]
		if b.contradicts(h) || h.inexact && (len(c.holders) > 1 || h.files.Grade != packEvidencePack) {
			return true
		}
		resolved = resolved || h.seasonKnown
		otherSeason = otherSeason || h.files.statesOtherSeason(b.Season)
		switch {
		case h.files.Coverage == "":
		case coverage == "":
			coverage = h.files.Coverage
		case h.files.Coverage != coverage:
			return true
		}
	}
	// With no resolved season, the files' own seasons are the title's only check.
	return b.Seasoned && !resolved && otherSeason
}

// basis is the basis an edit of a title read as p would rest on: the files of
// the first holder that states facts, p's season, and whether the edit may
// write no placement.
func (c *packCensus) basis(p *lineRead) titleBasis {
	b := titleBasis{Season: p.season, Seasoned: p.kind != placeAbsolute}
	if i := slices.IndexFunc(c.holders, func(h holderWord) bool { return h.files.Grade != packEvidenceUnknown }); i >= 0 {
		b.Files = c.holders[i].files
	}
	b.NoPlacement = c.unplaceable || slices.ContainsFunc(c.holders, func(h holderWord) bool { return h.nonAired })
	b.Specials, b.Special, b.SpecialRun = c.specials, c.special, c.specialRun
	return b
}

// readDecides reports whether a harvested title's reading can change what
// judge serves or what disagreement reports. With two payloads judge edits
// nothing and serves the title whatever it reads, unless a holder resolves
// season 0 (placesAgreedSpecial) or a holder's files grade one episode (a
// whole-S00 reading withholds it), and disagreement warns only where a
// holder's files grade one episode or a pack.
func (c *packCensus) readDecides() bool {
	return !c.twoPayloads() || c.specials || c.saw(packEvidenceSingle) || c.saw(packEvidencePack)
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

// judge decides raw from its reading r over census c. With two payloads raw
// is never edited, and is judged even when r is titleDeferred unless a
// holder's files grade one episode, where r's reading can withhold it.
// Otherwise nothing is judged when r or the edit's check is titleDeferred,
// and raw is served as titleBasis.edit decides when r reads plainly and no
// holder vetoes, as written otherwise. Over a specials census either title
// is served only as placesAgreedSpecial allows; then disagreement reports,
// and an uncorrected whole-S00 title over a census of one episode is withheld.
func (a titleAudit) judge(key, raw string, r *titleRead, c *packCensus) (string, bool) {
	p, plain := r.plain()
	title, corrected := raw, false
	switch {
	case r.outcome == titleDeferred && (!c.twoPayloads() || c.saw(packEvidenceSingle)):
		return "", false
	case c.twoPayloads():
	case plain:
		if b := c.basis(&p); !c.vetoes(&b) {
			var o titleOutcome
			if title, corrected, o = b.edit(a.check, r, &p, raw); o == titleDeferred {
				return "", false
			}
		}
	}
	if c.specials && !c.placesAgreedSpecial(r, &p, plain, corrected) {
		return "", false
	}
	a.disagreement(key, r, &p, plain, c, corrected)
	if !corrected && c.saw(packEvidenceSingle) && r.readsSpecialsSeason() {
		return "", false
	}
	return title, true
}

// placesAgreedSpecial reports whether a title read r (p when plain), and
// corrected or not, places nothing or exactly the holders' agreed special
// run, the only titles a specials identity serves in place of its own.
func (c *packCensus) placesAgreedSpecial(r *titleRead, p *lineRead, plain, corrected bool) bool {
	switch {
	case r.outcome == titleOK && r.placesNothing():
		return true
	case !c.specialRun || !plain:
		return false
	}
	return corrected || p.wanted() == c.special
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
// after its token (withRevision), a pack's only when the title names a whole
// season, since the pack's revision may be another episode's. The edit is
// served only once it reads as made (editOf, approved), else raw is;
// corrected reports a served correction, and o is titleDeferred when the
// edit's check did not finish.
func (b *titleBasis) edit(check *titleCheck, r *titleRead, p *lineRead, raw string) (title string, corrected bool, o titleOutcome) {
	ed := titleEdit{title: raw, w: p.wanted(), start: p.tokenStart, end: p.tokenEnd}
	if p.kind == placeSeason && b.Files.Grade == packEvidenceSingle && !b.NoPlacement {
		corrected = b.correct(&ed)
	}
	rev := release.ParseTitleRevision(raw)
	if revised := withRevision(ed.title, ed.end, b.Files.Revision); revised != ed.title && (p.kind == placeSeason || b.Files.Grade != packEvidencePack) {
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
// whether it did: not when the list names no one episode. Under S00 the
// episode is a specials identity's agreed run (b.Special), else the file's
// own S00 span, never a number of another form, which counts the entry's
// episodes; with neither it does not.
func (b *titleBasis) correct(ed *titleEdit) bool {
	w := wanted{kind: wantEpisodes, season: ed.w.season, first: b.Files.Span.First, last: b.Files.Span.Last}
	switch {
	case ed.w.season != 0:
	case b.Specials:
		if !b.SpecialRun {
			return false
		}
		w = b.Special
	case b.Files.Span.Season != 0:
		return false
	}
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
// its holders' words and the count of hashes it is known by, so the audit
// can tell what a harvested title claims from what the release ships.
func censusOf(id *itemIdentity, infoFor EntryInfoFunc) packCensus {
	c := packCensus{holders: make([]holderWord, 0, len(id.holders)), hashes: len(id.hashes)}
	for _, ref := range id.holders {
		c.holders = append(c.holders, holderWordOf(ref, infoFor))
	}
	c.specials, c.special, c.specialRun = specialDecision(id.holders, infoFor)
	return c
}

// specialDecision is the one decision on a release's special placement, which
// its original title, a harvested title and its correction read: specials
// when a holder's entry resolves season 0, and then agreed when every holder
// resolves season 0 and places it on one mapped run (wantedPlacement), that
// run. A holder on another season or none never agrees, even where its files'
// own token reads the same.
func specialDecision(holders []curatedRef, infoFor EntryInfoFunc) (specials bool, run wanted, agreed bool) {
	agreed = len(holders) > 0
	for i, ref := range holders {
		info := infoFor.ref(ref.entry.AniListID)
		w, placed := wantedPlacement(ref.torrent, info)
		specials = specials || resolvesSpecials(info)
		agreed = agreed && placed && resolvesSpecials(info) && (i == 0 || w == run)
		run = w
	}
	if !specials || !agreed {
		return specials, wanted{}, false
	}
	return true, run, true
}

// holderWordOf is what one holder states: its files' facts, whether they name
// two real seasons, and its entry's resolved season. A holder whose files
// prove nothing (packEvidenceUnknown) states no file facts.
func holderWordOf(ref curatedRef, infoFor EntryInfoFunc) holderWord {
	t := ref.torrent
	info := infoFor(ref.entry.AniListID)
	season, oneSeason, named := packSeason(t.Files)
	h := holderWord{
		season: info.Season, seasonKnown: info.SeasonKnown, twoSeasons: named && !oneSeason,
		nonAired: info.NonAiredOrder, inexact: payload.EpisodesOf(t.Files).Inexact(),
	}
	grade := packEvidenceOf(t)
	if grade == packEvidenceUnknown {
		return h
	}
	h.files = fileFacts{Grade: grade, Revision: classify.PayloadRevision(t.Files), Coverage: coverageOf(t.Files)}
	switch grade {
	case packEvidenceSingle:
		h.files.Span, h.files.Spanned = episodeSpan(t.Files)
	case packEvidencePack:
		h.files.Season, h.files.Named = season, oneSeason
		h.files.OwnedSeason, h.files.OwnedNamed = ownedPackSeason(t.Files)
	}
	return h
}

// coverageOf digests a census's episode coverage: its spans sorted and merged
// into runs, so it keeps each file's season, absolute numbering and gaps; ""
// when the census states no span for every file (payload.Episodes.Spans).
func coverageOf(files []seadex.File) string {
	spans, ok := payload.EpisodesOf(files).Spans()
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
