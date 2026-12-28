package indexer

import (
	"cmp"
	"slices"
	"strconv"
)

// This file is the feed pass's contract: two facts (the present ownership and
// the past publication identities), two projections (the search index and the
// journals), and one fixed write rule per fact.

// ownedRelease is one release an AniList entry contributes to the curation index:
// its tracker key, its info hash, and whether that entry votes the release BEST.
// Persisting the vote PER OWNER is what makes the isBest fold across owners
// recomputable exactly, for the shared-torrent case (4.4% of torrents have
// several entries).
type ownedRelease struct {
	Key  string `json:"key,omitempty"`
	Hash string `json:"hash,omitempty"`
	// SonarrTitle is the title of the release's Sonarr item THIS owner gives
	// it (twinOffer), "" when the owner gives it none. At rest for the same
	// reason TvdbID is: the search render reads it here. Re-derived every
	// pass, so nothing accumulates.
	SonarrTitle string `json:"sonarr_title,omitempty"`
	// TwinSeries, URL, Size, TwinFirst and TwinLast are set beside a special's
	// SonarrTitle: the Sonarr series, the published page URL, the payload size
	// and the season-0 run, which is what a special search is answered with
	// from the curation alone (answerSpecial). Re-derived every pass, so
	// nothing accumulates.
	TwinSeries string `json:"twin_series,omitempty"`
	URL        string `json:"url,omitempty"`
	Size       int64  `json:"size,omitempty"`
	TwinFirst  int    `json:"twin_first,omitempty"`
	TwinLast   int    `json:"twin_last,omitempty"`
	// TvdbID is the owning entry's TVDB id, 0 when it has none. It is the SEARCH
	// render's carrier and has to be stored: the server is a pure snapshot reader
	// with no mapping access. Re-derived every pass, so nothing accumulates.
	TvdbID int  `json:"tvdb_id,omitempty"`
	IsBest bool `json:"best,omitempty"`
	// NonFilm is whether the owning entry is not a film; only then may a
	// Sonarr search be served the release under its own title (twinsFor). The
	// polarity is the fail-safe one: the zero value reads as a film.
	// Re-derived every pass, so nothing accumulates.
	NonFilm bool `json:"non_film,omitempty"`
}

// ownerKey is an AniList entry id in its owners map-key form, its decimal
// spelling (feed_owners keys it as a uint64).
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

func (c *curation) addTwin(alID int, r *ownedRelease) {
	series := seriesQueryKey(r.TwinSeries)
	if r.SonarrTitle == "" || r.TwinFirst < 1 || series == "" {
		return
	}
	for i := range c.twins[series] {
		have := &c.twins[series][i]
		if have.key == r.Key {
			if alID > 0 && (have.alID == 0 || alID < have.alID) {
				have.alID = alID
			}
			return
		}
	}
	c.twins[series] = append(c.twins[series], catalogueTwin{
		key: r.Key, hash: r.Hash, url: r.URL, size: r.Size, alID: alID, first: r.TwinFirst, last: r.TwinLast,
	})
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
// film, holders-agree on the tvdb id and unanimity on the Sonarr item title,
// through the same folds the RSS render uses (tvdbVote, twinVote), so the two
// render paths cannot disagree about a contested id or title.
func foldOwnerIntoSignal(acc curatedSignal, r *ownedRelease) curatedSignal {
	acc.isBest = acc.isBest || r.IsBest
	acc.nonFilm = acc.nonFilm || r.NonFilm
	acc.vote.add(r.TvdbID)
	acc.twin.add(r.SonarrTitle)
	return acc
}

// ownersOf applies the PRESENT-fact rule to one pass's evaluation: every
// entry the pass evaluated has its contribution set to what the pass observed,
// and, because the evaluated set is the whole catalogue, every other entry's
// is deleted.
func ownersOf(evaluated map[string][]ownedRelease) map[string][]ownedRelease {
	out := make(map[string][]ownedRelease, len(evaluated))
	for id, releases := range evaluated {
		// An entry the pass evaluated down to nothing contributes nothing: an
		// empty list would persist a member the projection cannot use.
		if len(releases) > 0 {
			out[id] = releases
		}
	}
	return out
}

// passWrites is what one pass PRODUCED, fact by fact: buildSnapshot applies
// each one's own rule instead of mutating a few and implicitly carrying the
// rest, so a pass cannot drop one by omission.
type passWrites struct {
	// evaluated is the ownership contribution of every entry this pass
	// evaluated, keyed by ownerKey.
	evaluated map[string][]ownedRelease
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

// buildSnapshot folds one pass's writes onto the previous state and is the only
// constructor of a pass's snapshot.
func buildSnapshot(prev *feedState, w *passWrites) snapshot {
	return snapshot{
		Owners:        ownersOf(w.evaluated),
		Published:     appendPublished(prev.published, w.published),
		Titles:        w.titles,
		HarvestCursor: w.cursor,
		NyaaFeed:      w.nyaa,
		ABFeed:        w.ab,
	}
}

// appendPublished applies the PAST-fact rule: the union of what was already
// recorded and what this pass published. A pass never removes an identity;
// Publication.Write prunes the ones SeaDex no longer lists.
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
