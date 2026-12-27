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
	switch bests {
	case len(sizes):
		return StandingBest, len(sizes) > 0
	case 0:
		return StandingAlt, true
	}
	return StandingBest, slices.ContainsFunc(listing.BestEpisodes, func(episodes []int64) bool {
		return len(episodes) > 0 && !slices.ContainsFunc(episodes, func(size int64) bool { return !held[size] })
	})
}

// unitSizes is the size of each file on a unit's episodes, or a movie's file,
// nil when one is unknown.
func unitSizes(item *library.Item, scoped *scopeResult, season int) []int64 {
	switch scoped.Kind {
	case ScopeMovie:
		sizes := make([]int64, 0, len(item.FileBytes))
		for _, size := range item.FileBytes {
			if size <= 0 {
				return nil
			}
			sizes = append(sizes, size)
		}
		return sizes
	case ScopeSeason:
		return episodeSizes(item, season, nil)
	case ScopeEpisodes:
		return episodeSizes(item, season, scoped.Episodes)
	case ScopeWholeSeries, ScopeOffered:
		// Judged season by season, or not at all.
	}
	return nil
}

// episodeSizes is the size of the file on each of season's episodes that has
// one, only on those of episodes when it is not nil; nil when one is unknown.
func episodeSizes(item *library.Item, season int, episodes []int) []int64 {
	held := item.SeasonEpisodes[season]
	if episodes == nil {
		for ep := range held {
			episodes = append(episodes, ep)
		}
	}
	var sizes []int64
	for _, ep := range episodes {
		on, ok := held[ep]
		if !ok {
			continue
		}
		size := item.FileBytes[on.File]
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
