package align

import (
	"maps"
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
func upgradable(item *library.Item, scoped *scopeResult, listing *Listing) (up upgrade, ok bool) {
	if scoped.Held.Movie || !everyFilePlaced(item) {
		return upgrade{}, false
	}
	pairs, lookup := scoped.Held.Episodes, listedIn(item)
	if scoped.Kind == ScopeSeason {
		pairs = pairsOf(scoped.Season, slices.Sorted(maps.Keys(item.SeasonEpisodes[scoped.Season])))
	}
	up.standing, up.bySize = StandingAlt, true
	var others []Pair
	files := make(map[int]bool)
	for _, p := range pairs {
		listed, _ := lookup(p)
		file := item.SeasonEpisodes[p.Season][p.Episode].File
		standing, bySize, sure := fileStanding(item, p, listed.Group, listing)
		switch {
		case !sure:
			return upgrade{}, false
		case standing == StandingBest:
			continue
		}
		others, files[file] = append(others, p), true
		up.add(standing, bySize)
	}
	if !holdOnly(item, files, others) {
		return upgrade{}, false
	}
	for i, spans := range listing.Downloads {
		if hasEpisodes(item, scoped, others, spans) {
			up.from = append(up.from, i)
		}
	}
	if up.scoped, ok = episodesScope(item, others); !ok || len(up.from) == 0 {
		return upgrade{}, false
	}
	return up, true
}

// fileStanding is the standing of the file at p by its size, else by its group. sure
// is false when it may be from a best release.
func fileStanding(item *library.Item, p Pair, group string, listing *Listing) (standing Standing, bySize, sure bool) {
	if standing, bySize = sizeStanding(item, &Held{Episodes: []Pair{p}}, listing); bySize {
		return standing, true, true
	}
	switch release.GroupsOverlap([]string{group}, listing.Best) {
	case release.OverlapKnown:
		return StandingBest, false, true
	case release.OverlapUnknown:
		return StandingUnverified, false, false
	}
	return groupLadder([]string{group}, listing), false, item.FileBytes[item.SeasonEpisodes[p.Season][p.Episode].File] > 0
}

// holdOnly reports whether files hold no episode but those at pairs.
func holdOnly(item *library.Item, files map[int]bool, pairs []Pair) bool {
	for season, held := range item.SeasonEpisodes {
		for ep, on := range held {
			if files[on.File] && !slices.Contains(pairs, Pair{Season: season, Episode: ep}) {
				return false
			}
		}
	}
	return true
}

// hasEpisodes reports whether a release with the files spans surely has the episode
// at each of pairs. A number without a season counts through the series, and places
// nothing where it can count something else: among the specials, in an entry that
// begins later in its season, and where the season has an episode of that number.
func hasEpisodes(item *library.Item, scoped *scopeResult, pairs []Pair, spans []payload.EpisodeSpan) bool {
	fromStart := len(scoped.Pairs) == 0 || slices.MinFunc(scoped.Pairs, comparePairs).Episode == 1
	for _, p := range pairs {
		absolute := item.SeasonEpisodes[p.Season][p.Episode].Absolute
		_, alone := item.AbsoluteEpisode(p.Season, absolute)
		_, own := item.Listed[p.Season][absolute]
		counted := p.Season != specialSeason && fromStart && alone && (absolute == p.Episode || !own)
		if !slices.ContainsFunc(spans, func(s payload.EpisodeSpan) bool {
			if s.Season == payload.AbsoluteSeason {
				return counted && s.First <= absolute && absolute <= s.Last
			}
			return s.Season == p.Season && s.First <= p.Episode && p.Episode <= s.Last
		}) {
			return false
		}
	}
	return true
}
