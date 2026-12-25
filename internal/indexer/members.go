package indexer

import (
	"cmp"
	"slices"
	"strconv"
	"strings"
)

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
// tracker identity, and a non-negative size. dropUnservableTwin applies both
// before a record is stored.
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

// dropUnapprovedTitles reads a stored record the current title checks did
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

// ownerKey is an AniList entry id as the owners map spells it.
func ownerKey(alID int) string { return strconv.Itoa(alID) }

// projectCuration derives the search maps and the twin catalogue from the
// owner-keyed ownership fact, recomputing every fold from every owner's vote
// (so a best release can be demoted to alt). Every record is folded into its
// release identity's signal (identities), and each key and hash of the
// identity maps to that one signal, so a result carrying either, or both,
// reads every holder of the release. The catalogue holds one row per series
// and tracker key (addTwin). byPair is derived, never stored.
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
