package align

import (
	"slices"

	"github.com/cplieger/seadex-scout/internal/library"
	"github.com/cplieger/seadex-scout/internal/payload"
	"github.com/cplieger/seadex-scout/internal/release"
)

// upgradable scopes a unit its groups put at best to the files that are from no
// best release, by size or by group, when a best release surely has every episode
// of theirs. ok is false when there is no such file, and when one is in doubt: a
// missed upgrade is better than a wrong one.
func upgradable(item *library.Item, scoped *scopeResult, season int, listing *Listing) (rest scopeResult, ok bool) {
	if !everyFilePlaced(item) {
		return scopeResult{}, false
	}
	listed := item.Listed[season]
	if season == specialSeason {
		listed = item.Specials
	}
	var episodes []int
	for ep, on := range item.SeasonEpisodes[season] {
		if scoped.Episodes != nil && !slices.Contains(scoped.Episodes, ep) {
			continue
		}
		size, group := item.FileBytes[on.File], release.GroupsOverlap([]string{listed[ep].Group}, listing.Best)
		switch {
		case group == release.OverlapKnown, size > 0 && listing.BestSizes[size]:
			continue
		case group == release.OverlapUnknown, size <= 0, !listing.HasEpisode(item, season, ep):
			return scopeResult{}, false
		}
		episodes = append(episodes, ep)
	}
	slices.Sort(episodes)
	return episodesScope(listed, season, episodes)
}

// HasEpisode reports whether a best release surely has a file for an episode item
// holds, by its number in season or by its absolute one. The absolute one places
// nothing where season has an episode of that number itself: "- 13" can be episode
// 13 of season 2 as well as the series' 13th.
func (l *Listing) HasEpisode(item *library.Item, season, episode int) bool {
	absolute := item.SeasonEpisodes[season][episode].Absolute
	_, alone := item.AbsoluteEpisode(season, absolute)
	_, own := item.Listed[season][absolute]
	return slices.ContainsFunc(l.BestEpisodes, func(s payload.EpisodeSpan) bool {
		if s.Season == payload.AbsoluteSeason {
			return alone && (absolute == episode || !own) && s.First <= absolute && absolute <= s.Last
		}
		return s.Season == season && s.First <= episode && episode <= s.Last
	})
}
