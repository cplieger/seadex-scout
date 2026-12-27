package align

import (
	"slices"

	"github.com/cplieger/seadex-scout/internal/library"
)

// sizeStanding is the standing file sizes alone prove, ok false when they prove
// none. A group's name does not say which of its releases a file is; its exact
// size does. A unit whose every file has the size of a file of a best release is
// at best, whatever releases they come from; one whose every file has the size of
// another listed release's holds an alt. Files of both are at best when they hold
// all of a best release, which then has none for the others, and else, as with a
// file of another size or of an unknown one, the groups decide.
func sizeStanding(sizes []int64, listing *Listing) (standing Standing, ok bool) {
	held, bests := make(map[int64]bool, len(sizes)), 0
	for _, size := range sizes {
		held[size] = true
		switch {
		case listing.BestSizes[size]:
			bests++
		case !listing.Sizes[size]:
			return StandingNoFile, false
		}
	}
	switch {
	case len(sizes) == 0:
		return StandingNoFile, false
	case bests == len(sizes):
		return StandingBest, true
	case bests == 0:
		// A best release's file of no size could be any of these.
		return StandingAlt, !listing.BestSizes[0]
	}
	return StandingBest, slices.ContainsFunc(listing.BestEpisodes, func(episodes []int64) bool {
		return len(episodes) > 0 && !slices.ContainsFunc(episodes, func(size int64) bool { return !held[size] })
	})
}

// unitBySize is sizeStanding of a single unit, season its season: a movie's
// file, or those on the season's, or the placed, episodes.
func unitBySize(item *library.Item, scoped *scopeResult, season int, listing *Listing) (standing Standing, ok bool) {
	switch {
	case scoped.Kind == ScopeMovie:
		files := make(map[int]bool, len(item.FileBytes))
		for file := range item.FileBytes {
			files[file] = true
		}
		return sizeStanding(fileSizes(item, files), listing)
	case !everyFilePlaced(item):
		return StandingNoFile, false
	}
	return sizeStanding(seasonSizes(item, season, scoped.Episodes), listing)
}

// seriesBySize is the standing of a whole series whose every counted season's
// sizes prove one (sizeStanding): an alt when one is. One season they do not tell
// leaves the series to the groups.
func seriesBySize(item *library.Item, e *Entry, listing *Listing) (standing Standing, ok bool) {
	if !everyFilePlaced(item) {
		return StandingNoFile, false
	}
	standing = StandingBest
	for season, groups := range item.SeasonGroups {
		if season == specialSeason || len(groups) == 0 || !ownSeason(season, e.SiblingSeasons, e.Seasons) {
			continue
		}
		of, proved := sizeStanding(seasonSizes(item, season, nil), listing)
		if !proved {
			return StandingNoFile, false
		}
		ok = true
		if of == StandingAlt {
			standing = StandingAlt
		}
	}
	return standing, ok
}

// everyFilePlaced reports whether each of a series' files is on an episode. One
// on none may be another file of any season.
func everyFilePlaced(item *library.Item) bool {
	placed := make(map[int]bool, len(item.FileBytes))
	for _, held := range item.SeasonEpisodes {
		for _, on := range held {
			placed[on.File] = true
		}
	}
	for file := range item.FileBytes {
		if !placed[file] {
			return false
		}
	}
	return true
}

// seasonSizes is the size of each file on season's episodes, only on those of
// episodes when it is not nil; nil when one is unknown.
func seasonSizes(item *library.Item, season int, episodes []int) []int64 {
	files := make(map[int]bool)
	for ep, on := range item.SeasonEpisodes[season] {
		if episodes == nil || slices.Contains(episodes, ep) {
			files[on.File] = true
		}
	}
	return fileSizes(item, files)
}

// fileSizes is the size of each of files, nil when one is unknown.
func fileSizes(item *library.Item, files map[int]bool) []int64 {
	sizes := make([]int64, 0, len(files))
	for file := range files {
		size := item.FileBytes[file]
		if size <= 0 {
			return nil
		}
		sizes = append(sizes, size)
	}
	return sizes
}

// MatchedBy names what decided the standing for an operator: "size" or "group".
func (d *Decision) MatchedBy() string {
	if d.BySize {
		return "size"
	}
	return "group"
}
