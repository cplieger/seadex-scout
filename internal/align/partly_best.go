package align

import (
	"slices"

	"github.com/cplieger/seadex-scout/internal/library"
	"github.com/cplieger/seadex-scout/internal/payload"
	"github.com/cplieger/seadex-scout/internal/release"
)

// upgrade is what a unit partly at best could still get.
type upgrade struct {
	// from is Decision.From.
	from []int
	// scoped is the unit's files that are from no best release.
	scoped scopeResult
	// standing is unlisted when one of them is, else unverified when one is, else alt.
	standing Standing
	bySize   bool
}

// add counts one file's standing into the upgrade's.
func (up *upgrade) add(standing Standing, bySize bool) {
	up.bySize = up.bySize && bySize
	if up.standing != StandingUnlisted && standing != StandingAlt {
		up.standing = standing
	}
}

// upgradable finds the upgrade of a unit its groups put at best. ok is false when
// every file is from a best release, by its size or its group, when one is in doubt
// or also holds an episode outside the unit, and when no best release surely has all
// the episodes: a missed upgrade is better than a wrong one.
func upgradable(item *library.Item, scoped *scopeResult, season int, listing *Listing) (up upgrade, ok bool) {
	if !everyFilePlaced(item) {
		return upgrade{}, false
	}
	listed := item.Listed[season]
	if season == specialSeason {
		listed = item.Specials
	}
	up.standing, up.bySize = StandingAlt, true
	var episodes []int
	files := make(map[int]bool)
	for ep, on := range item.SeasonEpisodes[season] {
		if scoped.Episodes != nil && !slices.Contains(scoped.Episodes, ep) {
			continue
		}
		standing, bySize, sure := fileStanding(listed[ep].Group, item.FileBytes[on.File], listing)
		switch {
		case !sure:
			return upgrade{}, false
		case standing == StandingBest:
			continue
		}
		episodes, files[on.File] = append(episodes, ep), true
		up.add(standing, bySize)
	}
	if !holdOnly(item, files, season, episodes) {
		return upgrade{}, false
	}
	slices.Sort(episodes)
	for i, spans := range listing.Downloads {
		if hasEpisodes(item, scoped, season, episodes, spans) {
			up.from = append(up.from, i)
		}
	}
	if up.scoped, ok = episodesScope(listed, season, episodes); !ok || len(up.from) == 0 {
		return upgrade{}, false
	}
	return up, true
}

// fileStanding is the standing of one file by its size, else by its group. sure is
// false when it may be from a best release.
func fileStanding(group string, size int64, listing *Listing) (standing Standing, bySize, sure bool) {
	best := release.GroupsOverlap([]string{group}, listing.Best)
	switch {
	case best == release.OverlapKnown, size > 0 && listing.BestSizes[size]:
		return StandingBest, false, true
	case best == release.OverlapUnknown, size <= 0:
		return StandingUnverified, false, false
	}
	if standing, bySize = sizeStanding([]int64{size}, listing); bySize {
		return standing, true, true
	}
	return groupLadder([]string{group}, listing), false, true
}

// holdOnly reports whether files hold no episode but episodes of season.
func holdOnly(item *library.Item, files map[int]bool, season int, episodes []int) bool {
	for s, held := range item.SeasonEpisodes {
		for ep, on := range held {
			if files[on.File] && (s != season || !slices.Contains(episodes, ep)) {
				return false
			}
		}
	}
	return true
}

// hasEpisodes reports whether a release with the files spans surely has each of
// episodes of season. A number without a season counts through the series, and
// places nothing where it can count something else: among the specials, in an entry
// that begins later in its season, and where season has an episode of that number.
func hasEpisodes(item *library.Item, scoped *scopeResult, season int, episodes []int, spans []payload.EpisodeSpan) bool {
	counted := season != specialSeason && (len(scoped.Episodes) == 0 || slices.Min(scoped.Episodes) == 1)
	for _, ep := range episodes {
		absolute := item.SeasonEpisodes[season][ep].Absolute
		_, alone := item.AbsoluteEpisode(season, absolute)
		_, own := item.Listed[season][absolute]
		if !slices.ContainsFunc(spans, func(s payload.EpisodeSpan) bool {
			if s.Season == payload.AbsoluteSeason {
				return counted && alone && (absolute == ep || !own) && s.First <= absolute && absolute <= s.Last
			}
			return s.Season == season && s.First <= ep && ep <= s.Last
		}) {
			return false
		}
	}
	return true
}
