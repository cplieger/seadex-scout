package indexer

import (
	"cmp"
	"slices"
	"strings"
)

// s0Decision is one release identity's season-0 decision, made once per
// pass over its holders (passEvidence.seasonZero): the one source of a
// season-0 placement taken from the mapping; the files' own is ownPlacement's.
// specials: a holder's
// Sonarr scope is season 0. agreed: every holder is on it with a Sonarr
// route (placeable), one mapped run its files are the whole of (twinRun),
// one TVDB series and one series title, over one payload; run and twin are
// then that run and its one Sonarr title. A specials identity that does not
// agree places nothing.
type s0Decision struct {
	series   string
	twin     string
	run      wanted
	tvdbID   int
	specials bool
	agreed   bool
}

// mayPlace reports whether the identity's titles may carry an app-made
// placement at all: any identity that is not a special, and a special whose
// holders agree on its run, which is then the only placement written.
func (d *s0Decision) mayPlace() bool { return !d.specials || d.agreed }

// decideSeasonZero is the decision over holders, ambiguous when the identity
// names two payloads (two info hashes).
func decideSeasonZero(holders []curatedRef, ambiguous bool, infoFor EntryInfoFunc) *s0Decision {
	d := &s0Decision{}
	agreed := len(holders) > 0 && !ambiguous
	for i, ref := range holders {
		info := infoFor.ref(ref.entry.AniListID)
		first, last, ok := twinRun(ref.torrent, info)
		w := wanted{kind: wantEpisodes, first: first, last: last}
		series := strings.TrimSpace(info.SeriesTitle)
		d.specials = d.specials || resolvesSpecials(info)
		agreed = agreed && ok && resolvesSpecials(info) && info.TwinSeason == 0 && placeable(info) && series != "" &&
			(i == 0 || w == d.run && info.TvdbID == d.tvdbID && series == d.series)
		d.run, d.tvdbID, d.series = w, info.TvdbID, series
	}
	if !d.specials || !agreed {
		return &s0Decision{specials: d.specials}
	}
	d.agreed = true
	d.twin = canonicalTwin(holders, d.series, d.run)
	return d
}

// canonicalTwin is the one Sonarr title of an agreed special: the series,
// the run and the release flags of the holder that sorts first (holderOrder,
// then its own title), except Dual Audio and the release group, which it
// keeps only where every holder states the same, never taking one holder's.
func canonicalTwin(holders []curatedRef, series string, run wanted) string {
	t := *slices.MinFunc(holders, func(a, b curatedRef) int {
		return cmp.Or(holderOrder(a, b), cmp.Compare(headedTitle(series, run, a.torrent), headedTitle(series, run, b.torrent)))
	}).torrent
	for _, ref := range holders {
		t.DualAudio = t.DualAudio && ref.torrent.DualAudio
		if strings.TrimSpace(ref.torrent.ReleaseGroup) != strings.TrimSpace(t.ReleaseGroup) {
			t.ReleaseGroup = ""
		}
	}
	return fitsRow(headedTitle(series, run, &t))
}

// holderOrder orders an identity's holders by catalogue facts alone, so the
// canonical holder does not depend on the order a pass fetched them in.
func holderOrder(a, b curatedRef) int {
	return cmp.Or(
		cmp.Compare(a.entry.AniListID, b.entry.AniListID),
		cmp.Compare(a.torrent.URL, b.torrent.URL),
		cmp.Compare(a.torrent.InfoHash, b.torrent.InfoHash),
		cmp.Compare(a.torrent.Tracker, b.torrent.Tracker),
	)
}
