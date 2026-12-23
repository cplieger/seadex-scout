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
	// it, approved: its identity's season-0 decision's twin for a special
	// (s0Decision.twinOf), else its listing's (listingTwin); "" when it gives
	// none or its identity's twin vote was vetoed before its check
	// (readFreeVotes.settled). While TwinUndecided it is only the owner's
	// candidate, read by the fold for agreement alone. At rest because the
	// search render reads it here; re-derived every pass.
	SonarrTitle string `json:"sonarr_title,omitempty"`
	// Title is THIS owner's swap title vote (swapCandidate, approved), "" when
	// it has none, when its identity's season-0 decision lets it place nothing
	// (s0Decision.mayPlace), or when its check was not made because its
	// identity's swap vote was already vetoed. Re-derived every pass, so
	// nothing accumulates.
	Title string `json:"title,omitempty"`
	// TwinSeries, TwinFirst and TwinLast are set beside a special's
	// SonarrTitle: the Sonarr series and the season-0 run, which decide the
	// special searches its twin answers (special). URL and Size, the published
	// page URL and the payload size, are set beside them where they qualify
	// the record to supply a catalogue row (servableRow, addTwin); whether the
	// row renders is the row's own lookup's. Re-derived every pass, so nothing
	// accumulates; the decode drops what cannot be served (dropUnservableTwin).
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
	// RefutesSeason is whether the release's files hold at most one episode
	// outside season 0 (payload.Episodes.RefutesSeason), so no whole-season
	// title fits it, and SeveralSeasons whether they name two or more real
	// seasons (namesSeasons), so no one-season title does (seasonVeto,
	// searchResultTitle). Re-derived every pass, so nothing accumulates.
	RefutesSeason  bool `json:"refutes_season,omitempty"`
	SeveralSeasons bool `json:"several_seasons,omitempty"`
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

// servableSpecial reports whether a record's special fields can be served
// from: a decided twin title, a run within 1..maxTwinEpisode and a non-blank
// series within the persisted cap. servableRow reports whether its catalogue
// fields can be too: a page URL within the cap that is the record's own
// tracker identity, and a non-negative size. They are the one rule for both
// the pass that writes the fields (ownership) and the decode
// (dropUnservableTwin), so the in-process install and a reload serve the
// same specials.
func (r *ownedRelease) servableSpecial() bool {
	runOK := r.TwinFirst >= 1 && r.TwinFirst <= r.TwinLast && r.TwinLast <= maxTwinEpisode
	seriesOK := strings.TrimSpace(r.TwinSeries) != "" && len(r.TwinSeries) <= maxPersistedFieldBytes
	return !r.TwinUndecided && r.SonarrTitle != "" && runOK && seriesOK
}

func (r *ownedRelease) servableRow() bool {
	return r.servableSpecial() && len(r.URL) <= maxPersistedFieldBytes && r.Size >= 0 && r.Key != "" && trackerKeyFromURL(r.URL) == r.Key
}

// dropUnservableTwin clears every special field of a record whose special
// cannot be served from, else its catalogue fields alone when only they
// cannot be. SonarrTitle stays, since the proxied search folds it apart.
func (r *ownedRelease) dropUnservableTwin() {
	switch {
	case !r.servableSpecial():
		r.clearTwinSet()
	case !r.servableRow():
		r.URL, r.Size = "", 0
	}
}

// special is the special the record's twin answers, none without one.
func (r *ownedRelease) special() specialRun {
	return specialRun{series: seriesQueryKey(r.TwinSeries), first: r.TwinFirst, last: r.TwinLast}
}

// clearTwinSet clears the special fields set beside a special's SonarrTitle.
func (r *ownedRelease) clearTwinSet() {
	r.TwinSeries, r.URL, r.Size, r.TwinFirst, r.TwinLast = "", "", 0, 0, 0
}

// dropUnapprovedTitles reads a persisted record the current title checks did
// not decide (TitlePolicy) as one with no swap title, an undecided twin
// (TwinUndecided) and both season vetoes set, with no candidate and no
// special fields, until the next pass decides them: a whole-season claim is
// withheld, never served on a fact the record may lack.
func (r *ownedRelease) dropUnapprovedTitles() {
	if r.TitlePolicy == titlePolicyVersion {
		return
	}
	r.Title, r.SonarrTitle, r.TwinUndecided = "", "", true
	r.RefutesSeason, r.SeveralSeasons = true, true
	r.clearTwinSet()
}

// seasonVeto is the record's season veto (seasonVeto).
func (r *ownedRelease) seasonVeto() seasonVeto {
	return seasonVeto{count: r.RefutesSeason, seasons: r.SeveralSeasons}
}

// ownerKey is an AniList entry id in its persisted map-key form: JSON object keys
// are strings, so the id is written as its decimal spelling.
func ownerKey(alID int) string { return strconv.Itoa(alID) }

// projectCuration derives the search maps and the twin catalogue from the
// owner-keyed ownership fact, recomputing every fold from every owner's vote
// (so a best release can be demoted to alt). Every record is folded into its
// release identity's signal (identities), and each key and hash of the
// identity maps to that one signal, so a result carrying either, or both,
// reads every holder of the release. The catalogue holds one row per series
// and tracker key (addTwin). byPair is derived, never persisted.
func projectCuration(owners map[string][]ownedRelease) curation {
	set := curation{
		byHash: make(map[string]curatedSignal, len(owners)),
		byKey:  make(map[string]curatedSignal, len(owners)),
		byPair: make(map[string]bool, len(owners)),
		twins:  make(map[string][]catalogueTwin),
	}
	ids := newIdentities()
	for _, releases := range owners {
		for i := range releases {
			ids.add(releases[i].Key, releases[i].Hash)
		}
	}
	signals, hashes := set.foldOwners(owners, ids)
	for _, releases := range owners {
		for i := range releases {
			r := &releases[i]
			if r.Key != "" {
				set.byKey[r.Key] = signals[ids.of(r.Key, "")]
			}
			if r.Hash != "" {
				set.byHash[r.Hash] = signals[ids.of("", r.Hash)]
			}
		}
	}
	set.settleTwinRows(hashes)
	return set
}

// foldOwners folds every record into its identity's signal, records each
// key and hash pair a record carries (byPair) with each key's lowest hash,
// and files each record's catalogue row (addTwin).
func (c *curation) foldOwners(owners map[string][]ownedRelease, ids *identities) (signals map[string]curatedSignal, hashes map[string]string) {
	signals, hashes = make(map[string]curatedSignal, len(owners)), make(map[string]string)
	for owner, releases := range owners {
		for i := range releases {
			r := &releases[i]
			if root := ids.of(r.Key, r.Hash); root != "" {
				foldOwnerIntoSignal(signals, root, r)
			}
			if r.Hash != "" && r.Key != "" {
				c.byPair[pairKey(r.Hash, r.Key)] = true
				if h := hashes[r.Key]; h == "" || r.Hash < h {
					hashes[r.Key] = r.Hash
				}
			}
			c.addTwin(ownerAniListID(owner), r)
		}
	}
	return signals, hashes
}

// settleTwinRows gives every catalogue row its tracker key's info hash and
// release identity, and sorts each series' rows by key, so map iteration
// order reaches neither. A key with two hashes is an identity no season-0
// decision agrees, whose records carry no special fields; any other record
// set gives the lowest, whatever the order.
func (c *curation) settleTwinRows(hashes map[string]string) {
	for _, rows := range c.twins {
		for i := range rows {
			rows[i].hash, rows[i].identity = hashes[rows[i].key], c.byKey[rows[i].key].identity
		}
		slices.SortFunc(rows, func(a, b catalogueTwin) int { return cmp.Compare(a.key, b.key) })
	}
}

// addTwin files r's twin in the catalogue under its series when r has
// catalogue fields (servableRow), one row per tracker key whatever order the
// owners come in: the row's URL and size are those of the record that sorts
// first (rowBefore), the lowest AniList id's, the entry it links to.
// projectCuration sets the row's hash.
func (c *curation) addTwin(alID int, r *ownedRelease) {
	series := seriesQueryKey(r.TwinSeries)
	if r.URL == "" || series == "" {
		return
	}
	row := catalogueTwin{key: r.Key, url: r.URL, size: r.Size, alID: alID}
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
	return cmp.Or(cmp.Compare(a.alID, b.alID), cmp.Compare(a.url, b.url), cmp.Compare(a.size, b.size)) < 0
}

func ownerAniListID(owner string) int {
	id, err := strconv.Atoi(owner)
	if err != nil {
		return 0
	}
	return id
}

// foldOwnerIntoSignal folds one owner's stored votes into signals' entry for
// one key or hash, id: best-wins on the vote, on not being a film and on
// refuting a season, holders-agree on the tvdb id, unanimity on the twin
// and swap titles and on the special (tvdbVote, titleVote, specialVote); an
// undecided twin adds an unresolved vote (titleVote.addUndecided).
func foldOwnerIntoSignal(signals map[string]curatedSignal, id string, r *ownedRelease) {
	acc := signals[id]
	acc.identity = id
	acc.isBest = acc.isBest || r.IsBest
	acc.nonFilm = acc.nonFilm || r.NonFilm
	acc.veto = acc.veto.or(r.seasonVeto())
	acc.vote.add(r.TvdbID)
	if r.TwinUndecided {
		acc.twin.addUndecided(r.SonarrTitle)
	} else {
		acc.twin.add(r.SonarrTitle)
	}
	acc.title.add(r.Title)
	acc.special.add(r.special())
	signals[id] = acc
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
