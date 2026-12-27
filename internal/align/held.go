package align

import (
	"maps"
	"slices"

	"github.com/cplieger/seadex-scout/internal/library"
	"github.com/cplieger/seadex-scout/internal/release"
)

// Held is the files of the unit a Decision judged, as scope and the
// whole-series summary chose them. It is zero for a withheld comparison and
// for an item whose file data the walk could not establish.
type Held struct {
	// Revisions is the newest revision per normalized group across the
	// unit's files; a group missing from it reads as unknown.
	Revisions map[string]release.Revision
	// Seasons are the seasons the unit reads whole: a mapped season, the
	// offered season-0 bucket, or a whole series' own filed seasons.
	Seasons []int
	// Episodes are the unit's placed episodes that hold a file.
	Episodes []Pair
	// Movie marks a movie, whose unit is every file of the item.
	Movie bool
}

// Files is the distinct ids, ascending, of the files h names on item, false
// when the walk did not read which file each of the unit's episodes holds.
func (h *Held) Files(item *library.Item) ([]int, bool) {
	if h.Movie {
		return slices.Sorted(maps.Keys(item.FileBytes)), true
	}
	if item.SeasonEpisodes == nil {
		return nil, false
	}
	ids := map[int]struct{}{}
	for _, season := range h.Seasons {
		for _, ep := range item.SeasonEpisodes[season] {
			ids[ep.File] = struct{}{}
		}
	}
	for _, p := range h.Episodes {
		ep, ok := item.SeasonEpisodes[p.Season][p.Episode]
		if !ok {
			return nil, false
		}
		ids[ep.File] = struct{}{}
	}
	return slices.Sorted(maps.Keys(ids)), true
}

// EpisodesWithFile counts the unit's placed episodes and the episodes with a
// file of its positive seasons, false when a positive season's episodes were
// not read.
func (h *Held) EpisodesWithFile(item *library.Item) (int, bool) {
	n := len(h.Episodes)
	for _, season := range h.Seasons {
		if season == specialSeason {
			continue
		}
		if item.SeasonEpisodes == nil {
			return 0, false
		}
		n += len(item.SeasonEpisodes[season])
	}
	return n, true
}

// ItemHeld is the unit of an item no SeaDex entry covers, as ItemKind scopes
// it (a movie's files, or every positive season a series holds files in),
// and the groups it holds there. Where the unit is unknown the groups are
// the item's own.
func ItemHeld(item *library.Item) (held Held, groups []string) {
	if !item.Comparable() {
		return Held{}, slices.Clone(item.Groups)
	}
	if item.Arr == library.ArrRadarr {
		return Held{Movie: true, Revisions: maps.Clone(item.Revisions)}, slices.Clone(item.Groups)
	}
	s := summarizeWholeSeries(item, &Listing{}, nil, nil)
	return seasonsHeld(item, s.seasons), s.Groups
}

// seasonsHeld is the unit of whole seasons of item, with each group's
// revision folded across them.
func seasonsHeld(item *library.Item, seasons []int) Held {
	readings := map[string][]release.Revision{}
	for _, season := range seasons {
		for _, group := range item.SeasonGroups[season] {
			normalized := release.NormalizeGroup(group)
			readings[normalized] = append(readings[normalized], item.SeasonRevisions[season][normalized])
		}
	}
	h := Held{Seasons: seasons}
	if len(readings) > 0 {
		h.Revisions = make(map[string]release.Revision, len(readings))
		for group, revs := range readings {
			h.Revisions[group] = release.NewestRevision(revs...)
		}
	}
	return h
}

// clone is h with its own Revisions map: scope reads a movie's straight
// from the library snapshot.
func (h Held) clone() Held {
	h.Revisions = maps.Clone(h.Revisions)
	return h
}
