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
	// Title is THIS owner's swap title (titleCheck.swapTitle), "" when it has
	// none to give: a search serving the original may serve it in place of a
	// tracker title Sonarr cannot place when every owner its lookup reaches
	// gives the same one.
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
	// decided it (dropUnapprovedTitles). The record then casts an unresolved
	// vote in the twin vote of each identity signal it holds
	// (titleVote.addUndecided). The vote settles over every holder
	// (titleVote.settle: a veto by another holder still settles it), and
	// twinsFor routes on the verdict lookup settles. Re-derived every pass,
	// so nothing accumulates.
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
// not decide (TitlePolicy) as one with no swap title and an undecided twin
// (TwinUndecided), with no candidate and no catalogue fields: a search result
// its signals reach serves the tracker title, and the record casts an
// unresolved twin vote, until the next pass decides them.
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
// holders-agree on the tvdb id here. byPair is always allocated and derived
// from the owner records, never persisted.
// A catalogue row takes its info hash from every record of its tracker key,
// catalogued or not (keyHash), and its other fields from the record of the
// lowest AniList id (addTwin), so neither follows map order.
func projectCuration(owners map[string][]ownedRelease) curation {
	set := curation{
		byHash: make(map[string]curatedSignal, len(owners)),
		byKey:  make(map[string]curatedSignal, len(owners)),
		byPair: make(map[string]bool, len(owners)),
		twins:  make(map[string][]catalogueTwin),
	}
	hashes := make(map[string]keyHash)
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
				hashes[r.Key] = hashes[r.Key].with(r.Hash)
			}
			set.addTwin(ownerAniListID(owner), r)
		}
	}
	set.settleTwinRows(hashes)
	return set
}

// settleTwinRows gives every catalogue row its tracker key's hash state and
// sorts each series' rows by key, so map iteration order reaches neither.
func (c *curation) settleTwinRows(hashes map[string]keyHash) {
	for _, rows := range c.twins {
		for i := range rows {
			h := hashes[rows[i].key]
			rows[i].hash, rows[i].split = h.hash, h.split
		}
		slices.SortFunc(rows, func(a, b catalogueTwin) int { return cmp.Compare(a.key, b.key) })
	}
}

// keyHash is the info hash the records of one tracker key carry: the only
// non-empty hash they report (a record with no hash names none), or split
// when they report two distinct ones, since one lookup cannot reach the
// holders of both hashes that hold only a hash.
type keyHash struct {
	hash  string
	split bool
}

func (h keyHash) with(hash string) keyHash {
	switch {
	case h.split || hash == h.hash:
		return h
	case h.hash == "":
		return keyHash{hash: hash}
	}
	return keyHash{split: true}
}

// addTwin files r's twin in the catalogue under its series, one row per
// tracker key whatever order the owners come in: the row's run, URL and size
// are those of the record that sorts first (rowBefore), the lowest AniList
// id's, the entry it links to. projectCuration sets the row's hash.
func (c *curation) addTwin(alID int, r *ownedRelease) {
	series := seriesQueryKey(r.TwinSeries)
	if r.SonarrTitle == "" || r.TwinFirst < 1 || series == "" {
		return
	}
	row := catalogueTwin{key: r.Key, url: r.URL, size: r.Size, alID: alID, first: r.TwinFirst, last: r.TwinLast}
	for i := range c.twins[series] {
		have := &c.twins[series][i]
		if have.key != r.Key {
			continue
		}
		if rowBefore(&row, have) {
			*have = row
		}
		return
	}
	c.twins[series] = append(c.twins[series], row)
}

// rowBefore orders two records' rows of one tracker key: a positive AniList
// id before none, the lower id first, then the served fields, so records
// that share an id (two spellings of one owner key, or one entry listing the
// key twice) still give one row whatever their order.
func rowBefore(a, b *catalogueTwin) bool {
	if (a.alID > 0) != (b.alID > 0) {
		return a.alID > 0
	}
	return cmp.Or(
		cmp.Compare(a.alID, b.alID), cmp.Compare(a.url, b.url), cmp.Compare(a.size, b.size),
		cmp.Compare(a.first, b.first), cmp.Compare(a.last, b.last),
	) < 0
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
// titles, with the vote types the RSS render folds too (tvdbVote, titleVote). A
// signal holds only the records of its own key or hash, while RSS folds every
// holder its key's occurrences and their hashes reach (holdersOf): a search
// result that carries one signal only cannot see a holder the other would
// reach. An owner whose twin is undecided casts an unresolved twin vote, as an
// unfinished check does in the journal's twin vote (twinVote).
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
