package align

import (
	"maps"
	"slices"

	"github.com/cplieger/seadex-scout/internal/library"
	"github.com/cplieger/seadex-scout/internal/payload"
	"github.com/cplieger/seadex-scout/internal/release"
)

// upgradable scopes a unit its groups put at best to the files that are from no
// best release, by size or by group, when a best release surely has every episode
// of theirs. ok is false when there is no such file, and when one is in doubt: a
// missed upgrade is better than a wrong one.
func upgradable(item *library.Item, scoped *scopeResult, listing *Listing) (rest scopeResult, ok bool) {
	if scoped.Held.Movie || !everyFilePlaced(item) {
		return scopeResult{}, false
	}
	pairs, lookup := scoped.Held.Episodes, listedIn(item)
	if scoped.Kind == ScopeSeason {
		pairs = pairsOf(scoped.Season, slices.Sorted(maps.Keys(item.SeasonEpisodes[scoped.Season])))
	}
	var others []Pair
	for _, p := range pairs {
		listed, _ := lookup(p)
		size := item.FileBytes[item.SeasonEpisodes[p.Season][p.Episode].File]
		group := release.GroupsOverlap([]string{listed.Group}, listing.Best)
		switch {
		case group == release.OverlapKnown, size > 0 && listing.BestSizes[size]:
			continue
		case group == release.OverlapUnknown, size <= 0, !listing.HasEpisode(item, p):
			return scopeResult{}, false
		}
		others = append(others, p)
	}
	return episodesScope(item, others)
}

// HasEpisode reports whether a best release surely has a file for an episode item
// holds, by its number in the season or by its absolute one. The absolute one
// places nothing where the season has an episode of that number itself: "- 13"
// can be episode 13 of season 2 as well as the series' 13th.
func (l *Listing) HasEpisode(item *library.Item, p Pair) bool {
	absolute := item.SeasonEpisodes[p.Season][p.Episode].Absolute
	_, alone := item.AbsoluteEpisode(p.Season, absolute)
	_, own := item.Listed[p.Season][absolute]
	return slices.ContainsFunc(l.BestEpisodes, func(s payload.EpisodeSpan) bool {
		if s.Season == payload.AbsoluteSeason {
			return alone && (absolute == p.Episode || !own) && s.First <= absolute && absolute <= s.Last
		}
		return s.Season == p.Season && s.First <= p.Episode && p.Episode <= s.Last
	})
}
