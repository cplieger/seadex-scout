package align

import (
	"maps"
	"slices"

	"github.com/cplieger/seadex-scout/internal/library"
)

// Monitored reports whether the arr watches item and something of what the
// copy of e that d judged covers, nil when the switches that tell were not read.
// A season is watched while its own switch or one of its episodes' is on. A
// copy placed on no episodes covers its series' seasons, those of e's own.
func Monitored(item *library.Item, e *Entry, d *Decision) *bool {
	sw := item.Monitored
	if sw == nil {
		return nil
	}
	watched := func(season int) bool {
		return slices.Contains(sw.Seasons, season) || len(sw.Episodes[season]) > 0
	}
	on := sw.Title
	switch {
	case !on || d.Kind == ScopeMovie:
	case len(d.Pairs) > 0:
		on = slices.ContainsFunc(d.Pairs, func(p Pair) bool { return slices.Contains(sw.Episodes[p.Season], p.Episode) })
	case d.Kind == ScopeSeason:
		on = watched(d.Season)
	case d.Kind == ScopeOffered && len(e.Specials) > 0:
		on = slices.ContainsFunc(e.Specials, func(n int) bool { return slices.Contains(sw.Episodes[specialSeason], n) })
	case d.Kind == ScopeOffered:
		on = watched(specialSeason)
	default:
		seasons := slices.Concat(sw.Seasons, slices.Collect(maps.Keys(sw.Episodes)))
		on = slices.ContainsFunc(seasons, func(season int) bool {
			return season != specialSeason && ownSeason(season, e.SiblingSeasons, e.Seasons)
		})
	}
	if !on && sw.Title && d.Kind != ScopeMovie && sw.Episodes == nil {
		return nil
	}
	return &on
}
