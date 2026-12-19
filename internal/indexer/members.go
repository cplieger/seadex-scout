package indexer

import (
	"cmp"
	"slices"
	"strconv"
	"strings"
)

// This file is the persisted feed contract: one store, two facts, two
// projections, and one fixed write rule per member.

// currentFeedVersion is the persisted feed.json schema version. It exists because
// the file carries members that ACCUMULATE state and cannot be re-derived from the
// catalogue: the publication log is permanent by design, and the journal renders
// carry FirstSeen plus harvested titles no SeaDex record holds. An older binary
// silently drops unknown fields and rewrites the file, which for those members is
// irreversible. A snapshot at any other version RE-BASELINES rather than being
// refused: the cost is one empty-RSS window, against a permanently mis-recorded
// publication log.
const currentFeedVersion = 2

// snapshotMember is one persisted top-level feed.json member. The values are the
// on-disk JSON keys, so the decoder's vocabulary and the file's are literally the
// same strings. Each member names the ONE fixed write rule it is written by, and
// the UNIT that rule's "what you evaluated" is measured in - naming the unit is
// what lets one rule cover both an entry-scoped and an item-scoped member.
type snapshotMember string

const (
	// memberVersion is the ENVELOPE, measured per snapshot: the schema version
	// itself, stamped by the writer and never carried from the loaded file. It is
	// not a fact about the catalogue.
	memberVersion snapshotMember = "version"
	// memberOwners is the PRESENT fact, measured per ENTRY: every pass holds the
	// whole catalogue, so it replaces the member as a whole with what it observed.
	memberOwners snapshotMember = "owners"
	// memberPublished is the PAST fact, measured per RELEASE IDENTITY: recorded
	// when the fact occurs, never rewritten and never deleted by any pass. You
	// cannot un-serve something (see appendPublished).
	memberPublished snapshotMember = "published"
	// memberHarvestedTitles CARRIES VALIDATED, measured per JOURNAL KEY: the
	// tracker titles the harvest fetched, never an app edit, in the form the
	// loader already VOUCHED rather than the raw decoded one, which is what stops
	// a value the ingress gate refused being re-persisted by every pass that does
	// not own it. Older builds kept edited titles under "titles", which this
	// build reads as an unknown key, so those items are harvested again.
	memberHarvestedTitles snapshotMember = "harvested_titles"
	// memberHarvestCursor CARRIES VALIDATED, measured per snapshot: the vouched
	// harvest rotation position, for the same reason as memberHarvestedTitles.
	memberHarvestCursor snapshotMember = "harvest_cursor"
	// memberNyaaFeed is the MATERIALIZED PAST, measured per ITEM: append plus an
	// age-out whose criterion is the item's OWN FirstSeen rather than membership
	// of the pass's input.
	memberNyaaFeed snapshotMember = "nyaa_feed"
	// memberABFeed is the MATERIALIZED PAST, measured per ITEM: append plus an
	// age-out on the item's own FirstSeen, as memberNyaaFeed.
	memberABFeed snapshotMember = "ab_feed"
)

// allSnapshotMembers is the canonical member order: the order the decoder
// recognizes keys in, and the order buildSnapshot writes them in. It is the
// closed set the totality test compares the snapshot struct against.
var allSnapshotMembers = [...]snapshotMember{
	memberVersion, memberOwners, memberPublished,
	memberHarvestedTitles, memberHarvestCursor, memberNyaaFeed, memberABFeed,
}

// ownedRelease is one release an AniList entry contributes to the curation index:
// its tracker key, its info hash, and whether that entry votes the release BEST.
// Keeping the vote PER OWNER is what makes the isBest fold across owners exact
// for the shared-torrent case (4.4% of torrents have several entries).
type ownedRelease struct {
	Key  string `json:"key,omitempty"`
	Hash string `json:"hash,omitempty"`
	// SonarrTitle is the title of the release's Sonarr item THIS owner gives
	// it (twinFor), "" when the owner gives it none. While TwinUndecided it is
	// only the owner's candidate, which no check approved, read by the fold
	// for agreement alone. At rest for the same reason TvdbID is: the search
	// render reads it here. Re-derived every pass, so nothing accumulates.
	SonarrTitle string `json:"sonarr_title,omitempty"`
	// Title is the title the search render serves in place of a tracker title
	// Sonarr cannot place (titleCheck.swapTitle), "" when THIS owner has none to give.
	// Re-derived every pass, so nothing accumulates.
	Title string `json:"title,omitempty"`
	// TwinSeries, URL, Size, TwinFirst and TwinLast are set beside a special's
	// SonarrTitle: the Sonarr series, the published page URL, the payload size
	// and the season-0 run, which is what a special search is answered with
	// from the curation alone (answerSpecial). Re-derived every pass, so
	// nothing accumulates; decodeSnapshotOwners drops a set that cannot be served.
	TwinSeries string `json:"twin_series,omitempty"`
	URL        string `json:"url,omitempty"`
	Size       int64  `json:"size,omitempty"`
	TwinFirst  int    `json:"twin_first,omitempty"`
	TwinLast   int    `json:"twin_last,omitempty"`
	// TvdbID is the owning entry's TVDB id, 0 when it has none. It is the SEARCH
	// render's carrier and has to be at rest: the server is a pure snapshot reader
	// with no mapping access. Re-derived every pass, so nothing accumulates.
	TvdbID int `json:"tvdb_id,omitempty"`
	// TitlePolicy is the title policy version (titlePolicyVersion) whose
	// checks decided Title and the twin. A record under another version, or
	// under none (an older build's), loads with no title and an undecided twin
	// (dropUnapprovedTitles).
	TitlePolicy int  `json:"title_policy,omitempty"`
	IsBest      bool `json:"best,omitempty"`
	// NonFilm is whether the owning entry is not a film; only then may a
	// Sonarr search be served the release under its own title (twinsFor). The
	// polarity is the fail-safe one: a record written without the field reads
	// as a film. Re-derived every pass, so nothing accumulates.
	NonFilm bool `json:"non_film,omitempty"`
	// TwinUndecided is whether this owner's twin is undecided: its check did
	// not finish on the pass that wrote the record, or no check of this build
	// decided it (dropUnapprovedTitles). The record then leaves the twin vote
	// of each identity signal it holds unresolved (titleVote.addUndecided), so
	// a search result that signal reaches offers Sonarr neither the twin nor
	// the original until a pass decides it (curationVerdict.sonarrOriginal).
	// Re-derived every pass, so nothing accumulates.
	TwinUndecided bool `json:"twin_undecided,omitempty"`
}

// servableTwinSet reports whether a record's catalogue fields can be served
// from: a decided twin title, a run within 1..maxTwinEpisode, a non-blank
// series and a URL within the persisted cap, the URL the record's own tracker
// identity, and a non-negative size. It is the one rule for both the pass
// that writes the fields (ownershipOf) and the decode (dropUnservableTwin),
// so the in-process install and a reload serve the same catalogue.
func (r *ownedRelease) servableTwinSet() bool {
	runOK := r.TwinFirst >= 1 && r.TwinFirst <= r.TwinLast && r.TwinLast <= maxTwinEpisode
	textOK := strings.TrimSpace(r.TwinSeries) != "" && len(r.TwinSeries) <= maxPersistedFieldBytes && len(r.URL) <= maxPersistedFieldBytes
	return !r.TwinUndecided && r.SonarrTitle != "" && runOK && textOK && r.Size >= 0 && r.Key != "" && trackerKeyFromURL(r.URL) == r.Key
}

// dropUnservableTwin clears the catalogue fields of a record that cannot be
// served from (servableTwinSet). SonarrTitle stays, since the proxied search
// folds it apart.
func (r *ownedRelease) dropUnservableTwin() {
	if !r.servableTwinSet() {
		r.clearTwinSet()
	}
}

// clearTwinSet clears the catalogue fields set beside a special's SonarrTitle.
func (r *ownedRelease) clearTwinSet() {
	r.TwinSeries, r.URL, r.Size, r.TwinFirst, r.TwinLast = "", "", 0, 0, 0
}

// dropUnapprovedTitles reads a persisted record the current title checks did
// not decide (TitlePolicy) as one with no swap title and an undecided twin,
// with no candidate and no catalogue fields: a search result its signals
// reach serves the tracker title, and its unresolved twin vote offers Sonarr
// neither the twin nor the original, until the next pass decides them.
func (r *ownedRelease) dropUnapprovedTitles() {
	if r.TitlePolicy == titlePolicyVersion {
		return
	}
	r.Title, r.SonarrTitle, r.TwinUndecided = "", "", true
	r.clearTwinSet()
}

// ownerKey is an AniList entry id in its persisted map-key form: JSON object keys
// are strings, so the id is written as its decimal spelling.
func ownerKey(alID int) string { return strconv.Itoa(alID) }

// projectCuration derives the search maps and the twin catalogue from the
// owner-keyed ownership fact, so they can never drift from it or be tampered
// with independently. Every fold is recomputed from every owner's vote rather
// than accumulated, which makes a best-to-alt demotion expressible and puts
// holders-agree on the tvdb id here. byPair is always allocated, never absent.
// A twin several entries share is owned by the lowest AniList id, so its entry
// link does not follow map order.
func projectCuration(owners map[string][]ownedRelease) curation {
	set := curation{
		byHash: make(map[string]curatedSignal, len(owners)),
		byKey:  make(map[string]curatedSignal, len(owners)),
		byPair: make(map[string]bool, len(owners)),
		twins:  make(map[string][]catalogueTwin),
	}
	for owner, releases := range owners {
		for i := range releases {
			r := &releases[i]
			if r.Hash != "" {
				set.byHash[r.Hash] = foldOwnerIntoSignal(set.byHash[r.Hash], r)
			}
			if r.Key != "" {
				set.byKey[r.Key] = foldOwnerIntoSignal(set.byKey[r.Key], r)
			}
			if r.Hash != "" && r.Key != "" {
				set.byPair[pairKey(r.Hash, r.Key)] = true
			}
			set.addTwin(ownerAniListID(owner), r)
		}
	}
	for series := range set.twins {
		// Map iteration order must not reach the rendered order.
		slices.SortFunc(set.twins[series], func(a, b catalogueTwin) int { return cmp.Compare(a.key, b.key) })
	}
	return set
}

// addTwin files r's twin in the catalogue under its series, one row per
// tracker key whatever order the owners come in: the row's run, URL and size
// are those of the record of the lowest AniList id, the entry it links to,
// and its info hash is the one any of the key's records carries. A key whose
// records name two hashes is split, with no hash: its row is never rendered,
// since one lookup cannot reach both hashes' holders.
func (c *curation) addTwin(alID int, r *ownedRelease) {
	series := seriesQueryKey(r.TwinSeries)
	if r.SonarrTitle == "" || r.TwinFirst < 1 || series == "" {
		return
	}
	row := catalogueTwin{
		key: r.Key, hash: r.Hash, url: r.URL, size: r.Size, alID: alID, first: r.TwinFirst, last: r.TwinLast,
	}
	for i := range c.twins[series] {
		have := &c.twins[series][i]
		if have.key != r.Key {
			continue
		}
		hash, split := have.hash, have.split
		switch {
		case split || r.Hash == "" || r.Hash == hash:
		case hash == "":
			hash = r.Hash
		default:
			hash, split = "", true
		}
		if alID > 0 && (have.alID == 0 || alID < have.alID) {
			*have = row
		}
		have.hash, have.split = hash, split
		return
	}
	c.twins[series] = append(c.twins[series], row)
}

func ownerAniListID(owner string) int {
	id, err := strconv.Atoi(owner)
	if err != nil {
		return 0
	}
	return id
}

// foldOwnerIntoSignal folds one owner's stored contribution into the accumulated
// verdict for one identity signal: best-wins on the vote and on not being a
// film, holders-agree on the tvdb id and unanimity on the Sonarr item and search
// titles, through the folds the RSS render uses (tvdbVote, titleVote), so over
// one holder set the two paths decide alike. A signal holds only the records of
// its own key or hash, while RSS folds every holder its key's occurrences and
// their hashes reach (holdersOf): a search result that carries one signal only
// cannot see a holder the other would reach. An owner whose twin is undecided
// leaves the twin vote unresolved, as an unfinished check does in the
// journal's twin vote (twinVote).
func foldOwnerIntoSignal(acc curatedSignal, r *ownedRelease) curatedSignal {
	acc.isBest = acc.isBest || r.IsBest
	acc.nonFilm = acc.nonFilm || r.NonFilm
	acc.vote.add(r.TvdbID)
	if r.TwinUndecided {
		acc.twin.addUndecided(r.SonarrTitle)
	} else {
		acc.twin.add(r.SonarrTitle)
	}
	acc.title.add(r.Title)
	return acc
}

// passWrites is what one pass PRODUCED, member by member: the persist path
// walks each member applying its own rule instead of mutating a few and
// implicitly carrying the rest.
type passWrites struct {
	// owners is the ownership contribution of every entry this pass holds,
	// keyed by ownerKey.
	owners map[string][]ownedRelease
	// published is the identities that ENTERED a feed on this pass, plus the two
	// deliberate FORFEITURES that write it without publishing: the fresh-journal
	// baseline (so a new install starts quiet instead of broadcasting everything
	// SeaDex already lists) and a DISABLED scope, whose curated releases are
	// forfeited as they are seen so re-enabling cannot re-broadcast its catalogue.
	published map[string]bool
	// titles is the validated harvested-title cache, advanced by whatever this
	// pass's harvest earned.
	titles map[string]string
	// cursor is the validated harvest rotation position.
	cursor string
	// nyaa and ab are the journals after carry, age-out and growth.
	nyaa, ab []journalItem
}

// buildSnapshot folds one pass's writes onto the previous state, member by member
// in the canonical order, and is the only constructor of a persisted snapshot.
// Every member is a direct assignment, so there is nothing here that can fail.
func buildSnapshot(prev *feedState, w *passWrites) snapshot {
	return snapshot{
		Version:       currentFeedVersion,
		Owners:        w.owners,
		Published:     appendPublished(prev.published, w.published),
		Titles:        w.titles,
		HarvestCursor: w.cursor,
		NyaaFeed:      w.nyaa,
		ABFeed:        w.ab,
	}
}

// appendPublished applies the PAST-fact rule: the union of what was already
// recorded and what this pass published. Nothing is ever removed, so the only
// bound is the decode's cardinality cap and the catalogue re-derivation
// loadPrevious prescribes when it is crossed.
func appendPublished(prev, added map[string]bool) map[string]bool {
	out := make(map[string]bool, len(prev)+len(added))
	for id := range prev {
		out[id] = true
	}
	for id := range added {
		out[id] = true
	}
	return out
}
