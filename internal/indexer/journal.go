package indexer

import (
	"cmp"
	"slices"
	"strings"
	"time"

	"github.com/cplieger/seadex-scout/internal/classify"
	"github.com/cplieger/seadex-scout/internal/payload"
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
	w         *FeedWriter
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
	// counted are the keys growJournal has tried, so a release two entries list
	// counts once.
	counted map[string]bool
	now     time.Time
	// on are the pass's FeedInfo.Switches.
	on Switches
}

// journalKey returns a torrent's journal identity - its tracker key
// (nyaa:{id} / ab:{id}), the same stable id the search curation set and the
// harvest matching key on - or "" when the torrent has no parseable tracker
// id (such a torrent cannot be journaled: no download link is buildable
// either).
func journalKey(t *seadex.Torrent) string { return trackerKey(t.Tracker, t.URL) }

// identitySignals returns the CROSS-SCOPE identity forms of a curated
// torrent: its tracker key and its BARE info hash. This is the identity the
// curation-warned exclusion is built over (splitCurationWarned), where a warning against the bytes must retract every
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
// (refreshCarriedItem).
type renderOutcome uint8

const (
	// renderUnresolvable: no occurrence renders, for want of a link or a name,
	// or for a field over the persisted cap.
	renderUnresolvable renderOutcome = iota
	// renderNoPasskey: an AnimeBytes release with no passkey to build its
	// link (journalLink).
	renderNoPasskey
	// renderServed: an occurrence rendered.
	renderServed
)

// scopeOfKey returns the tracker scope a journal key belongs to (the prefix of
// its "scope:id" form).
func scopeOfKey(key string) string {
	scope, _, _ := strings.Cut(key, ":")
	return scope
}

// journalIdentityMatches reports whether a journal item's stored GUID still
// proves its journal identity: a non-empty Key that the GUID resolves back
// to via trackerKeyFromURL. It is the ONE home of the journal's GUID-to-Key
// invariant, shared by the writer's carry gates and what is served
// (servableItems): a cross-key, foreign-host, empty, or
// undecodable GUID must never authorize serving - or deriving a download
// link for - a different torrent than the persisted curation binding names.
func journalIdentityMatches(it *journalItem) bool {
	return it.Key != "" && trackerKeyFromURL(it.GUID) == it.Key
}

// renderJournalItem renders the journal row of key from the occurrences SeaDex
// lists under it now, the first that can be served. stored is the row carried,
// nil for a new one: its GUID stays, so an arr sees the item it knows.
func renderJournalItem(key string, ev *curationEvidence, infoFor EntryInfoFunc, stored *journalItem, passkey bool) (journalItem, renderOutcome) {
	id := ev.identity(key)
	s0 := ev.seasonZero(id.root, infoFor)
	mayPlace := s0.pack != nil || s0.mayPlace() && onePlace(id.holders, infoFor)
	titled := s0.titled(infoFor)
	ordered := slices.SortedStableFunc(slices.Values(ev.cur[key]), occurrenceOrder(titled, mayPlace))
	if s0.pack != nil {
		filmsFirst(ordered, titled)
	}
	outcome := renderUnresolvable
	for _, occ := range ordered {
		it, linkless, ok := occurrenceItem(occ, key, &id, infoFor, stored, passkey)
		if linkless {
			outcome = renderNoPasskey
		}
		it.Title = synthesizeTitle(occ.torrent, titled.ref(occ.entry.AniListID), mayPlace)
		if !ok || it.Title == "" || !validPersistedItem(&it) {
			continue
		}
		it.nameForSonarr(s0, id.holders, infoFor, mayPlace)
		return it, renderServed
	}
	return journalItem{}, outcome
}

// nameForSonarr gives the row the title Sonarr is served beside its own, and
// a film that has none the reason.
func (it *journalItem) nameForSonarr(s0 *s0Decision, holders []curatedRef, infoFor EntryInfoFunc, mayPlace bool) {
	title := sonarrTwin(s0, holders, infoFor)
	if title == "" && !it.NonFilm {
		title = fitsRow(filmForSonarr(holders, s0.titled(infoFor), mayPlace))
	}
	it.setTwin(title)
	if !validPersistedItem(it) {
		it.setTwin("")
	}
	if it.SonarrTitle == "" && !it.NonFilm {
		it.SonarrWithheld = keptFromSonarr(holders, infoFor)
	}
}

// keptFromSonarr is why Sonarr is offered nothing for a film: the reason of
// the first of its entries that has one.
func keptFromSonarr(holders []curatedRef, infoFor EntryInfoFunc) Withheld {
	for _, ref := range slices.SortedFunc(slices.Values(holders), holderOrder) {
		if why := infoFor.ref(ref.entry.AniListID).Withheld; why != "" {
			return why
		}
	}
	return ""
}

// onePlace reports whether no two holders put the release on different episodes,
// which no holder alone may title it with. Two whole seasons are no conflict: a
// pack of both is each.
func onePlace(holders []curatedRef, infoFor EntryInfoFunc) bool {
	var place wanted
	for _, ref := range holders {
		w, ok := wantedPlacement(ref.torrent, infoFor.ref(ref.entry.AniListID))
		switch {
		case !ok:
		case place == wanted{}:
			place = w
		case w != place && (w.kind != wantSeason || place.kind != wantSeason):
			return false
		}
	}
	return true
}

// sonarrTwin is the Sonarr item title of an identity: its season-0 decision's
// for a special, else the one every holder names.
func sonarrTwin(s0 *s0Decision, holders []curatedRef, infoFor EntryInfoFunc) string {
	if s0.specials {
		return s0.twin
	}
	var vote titleVote
	for _, ref := range holders {
		vote.add(listingTwin(ref.torrent, infoFor.ref(ref.entry.AniListID)))
	}
	return vote.resolve()
}

// filmsFirst moves the films' listings of a season's pack to the front: Radarr
// gets the film's title, and Sonarr the season's as the second item
// (filmForSonarr).
func filmsFirst(ordered []curatedRef, infoFor EntryInfoFunc) {
	rank := func(ref curatedRef) int {
		if infoFor(ref.entry.AniListID).Kind == KindMovie {
			return 0
		}
		return 1
	}
	slices.SortStableFunc(ordered, func(a, b curatedRef) int { return cmp.Compare(rank(a), rank(b)) })
}

// occurrenceOrder orders the listings of one journal key. An entry with neither
// a title nor a series comes last, since it can name no show. Two listings can
// share an AniList id (a duplicated trs relation row) and every other catalogue
// fact; the title, which reads the whole file list, is made only for such two.
func occurrenceOrder(infoFor EntryInfoFunc, mayPlace bool) func(a, b curatedRef) int {
	nameless := func(ref curatedRef) int {
		if info := infoFor.ref(ref.entry.AniListID); strings.TrimSpace(info.Title) == "" && info.TvdbID == 0 {
			return 1
		}
		return 0
	}
	title := func(ref curatedRef) string {
		return synthesizeTitle(ref.torrent, infoFor.ref(ref.entry.AniListID), mayPlace)
	}
	return func(a, b curatedRef) int {
		if c := cmp.Or(cmp.Compare(nameless(a), nameless(b)), holderOrder(a, b)); c != 0 {
			return c
		}
		return cmp.Or(cmp.Compare(title(a), title(b)), cmp.Compare(payload.TotalSize(a.torrent.Files), payload.TotalSize(b.torrent.Files)))
	}
}

// filmForSonarr is the Sonarr item title of an item under a film's title whose
// holders agree on no episodes: the title of the first holder that is no film,
// else that of the first film whose episodes the map names (namesEpisodes),
// with no episode number of a file's; "" for a film the map names none for,
// since Sonarr could only guess its episode.
func filmForSonarr(holders []curatedRef, infoFor EntryInfoFunc, mayPlace bool) string {
	film := ""
	for _, ref := range slices.SortedFunc(slices.Values(holders), holderOrder) {
		info := infoFor.ref(ref.entry.AniListID)
		if info.Kind == KindMovie && (film != "" || !info.namesEpisodes()) {
			continue
		}
		title := synthesizeTitle(ref.torrent, info, mayPlace)
		if info.Kind != KindMovie && title != "" {
			return title
		}
		if info.Kind == KindMovie {
			film = title
			if strings.TrimSpace(info.Title) == "" {
				n := payload.ReadName(title, false)
				film = unplacedName(title, ref.torrent.ReleaseGroup, &n)
			}
		}
	}
	return film
}

// occurrenceItem is the row of one occurrence without its titles. linkless
// reports an AnimeBytes release that only lacks the passkey its link needs.
func occurrenceItem(occ curatedRef, key string, id *itemIdentity, infoFor EntryInfoFunc, stored *journalItem, passkey bool) (it journalItem, linkless, ok bool) {
	info := infoFor.ref(occ.entry.AniListID)
	resolved, linkless := journalLink(occ.torrent, passkey)
	if !resolved {
		return it, linkless, false
	}
	it = journalItem{
		GUID:                 classify.PublishURL(occ.torrent),
		InfoURL:              entryURL(occ.entry.AniListID),
		InfoHash:             validInfoHash(occ.torrent.InfoHash),
		DownloadVolumeFactor: dvfAlt,
		Size:                 payload.TotalSize(occ.torrent.Files),
		Key:                  key,
		AniListID:            occ.entry.AniListID,
		NonFilm:              info.Kind != KindMovie,
	}
	if !journalIdentityMatches(&it) {
		return journalItem{}, false, false
	}
	it.GUID = keptGUID(stored, it.GUID)
	it.TvdbID = foldHolders(&it, id, infoFor).resolve()
	return it, false, true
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

// journalLink reports whether t can be given a download link (ok), and
// whether an AnimeBytes release lacks only the passkey for it (linkless). The
// link itself is built where the item is served.
func journalLink(t *seadex.Torrent, passkey bool) (ok, linkless bool) {
	scope := trackerScope(t.Tracker)
	if !resolvableForScope(scope, t.URL) {
		return false, false
	}
	linkless = scope == upstreamAB && !passkey
	return !linkless, linkless
}

// foldHolders applies the read-free, order-independent folds across every
// HOLDER of this torrent's identity (curationEvidence.identity): best-wins on the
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
// or by info, and so is listed under Movies (foldHolderCategories).
func (it *journalItem) filmTitled(info *EntryInfo) bool {
	return info.Kind == KindMovie || !it.NonFilm
}

// itemIdentity is a journal item's identity at one pass
// (curationEvidence.identity): its release identity (root) and its holders, the
// key's listings and every other listing of the identity, the evidence every
// fold reads.
type itemIdentity struct {
	root    string
	holders []curatedRef
}

// currentHashes is the sorted distinct valid info hashes refs carry.
func currentHashes(refs []curatedRef) []string {
	var hashes []string
	for _, ref := range refs {
		if h := validInfoHash(ref.torrent.InfoHash); h != "" {
			hashes = append(hashes, h)
		}
	}
	slices.Sort(hashes)
	return slices.Compact(hashes)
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
		p.w.log.Debug("feed.item.refused", "detail", "its key names another tracker scope",
			"key", it.Key, "feed_scope", scope, "cause", "scope-mismatch")
		p.js.dropped++
		return journalItem{}, false
	}
	if p.lists(it.Key) {
		// The kept listings passed the warned filter; the stored hash is the
		// last render's and may predate a correction.
		return p.refreshCarriedItem(it)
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
		p.w.log.Debug("feed.item.refused", "detail", "its stored GUID no longer proves its journal identity",
			"key", it.Key, "cause", "guid-identity")
		p.js.dropped++
		return journalItem{}, false
	}
	return *it, true
}

// refreshCarriedItem renders a carried row again from what SeaDex lists now;
// one that renders no more stays as it is stored.
func (p *journalPass) refreshCarriedItem(it *journalItem) (journalItem, bool) {
	rendered, outcome := renderJournalItem(it.Key, p.ev, p.infoFor, it, p.on.Passkey)
	if outcome == renderServed {
		rendered.FirstSeen, rendered.PubDate = it.FirstSeen, it.FirstSeen
		return rendered, true
	}
	kept, ok := p.carryStoredItem(it)
	if ok {
		p.js.storedUnrenderable++
	}
	return kept, ok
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

// lists reports whether SeaDex lists key now (the pass's curated index).
func (p *journalPass) lists(key string) bool { return len(p.ev.cur[key]) > 0 }

// wanting is the rows of feed whose key SeaDex lists now and whose own title
// lacks a quality (completeTitle) or, for a series, a placement, in order.
func (p *journalPass) wanting(feed []journalItem) []journalItem {
	out := make([]journalItem, 0, len(feed))
	for i := range feed {
		full := completeTitle(feed[i].Title, !feed[i].NonFilm) && (!feed[i].NonFilm || placeToken.MatchString(feed[i].Title))
		if p.lists(feed[i].Key) && !full {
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
		if p.on.On(scope) {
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
	if !p.on.On(scope) {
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
	if p.counted[key] {
		return journalItem{}, "", false
	}
	p.counted[key] = true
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

// newJournalItem renders a release no arr was offered yet, and counts one that
// cannot be served.
func (p *journalPass) newJournalItem(key string) (journalItem, bool) {
	it, outcome := renderJournalItem(key, p.ev, p.infoFor, nil, p.on.Passkey)
	switch outcome {
	case renderNoPasskey:
		p.js.abSkippedNoPasskey++
	case renderUnresolvable:
		p.js.unresolvable++
	case renderServed:
	}
	return it, outcome == renderServed
}

// applyTitles gives each row of feed SeaDex lists now what its tracker's title
// tells (takeTracker). The cache holds the raw title, so each pass starts from
// what the tracker wrote; the GUID, the RSS dedupe identity, never changes with
// the title.
func (p *journalPass) applyTitles(feed []journalItem, titles map[string]string) {
	for i := range feed {
		if raw := titles[feed[i].Key]; raw != "" && p.lists(feed[i].Key) {
			feed[i].takeTracker(raw, p.ev.cur[feed[i].Key][0].torrent)
		}
	}
}

// takeTracker completes the item's own titles from the tracker's title raw
// (completed). Only a series row whose own title places nothing is served under
// raw itself, as a search would be: Sonarr then reads what the tracker wrote, and
// the reissue t's files show (seasonRevised).
func (it *journalItem) takeTracker(raw string, t *seadex.Torrent) {
	if it.SonarrTitle != "" {
		it.setTwin(completed(it.SonarrTitle, raw, false))
	}
	if it.NonFilm && !placeToken.MatchString(it.Title) {
		it.Title = seasonRevised(raw, t)
		return
	}
	it.Title = completed(it.Title, raw, !it.NonFilm)
}

// seasonRevised is a tracker's title of a whole season with the revision of t's files
// before the first bracket behind the season (withRevision). A title that names an
// episode stays as it is, because the reissued file may be another episode.
func seasonRevised(raw string, t *seadex.Torrent) string {
	m := placeToken.FindStringSubmatchIndex(raw)
	if n := payload.ReadName(raw, false); m == nil || n.Stated() {
		return raw
	}
	at := strings.IndexAny(raw[m[3]:], "[(")
	if at < 1 {
		return raw
	}
	return fitsOr(withRevision(raw, m[3]+at-1, t, false), raw)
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
