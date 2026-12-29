package indexer

import (
	"cmp"
	"maps"
	"slices"
	"strings"

	"github.com/cplieger/seadex-scout/internal/payload"
	"github.com/cplieger/seadex-scout/internal/seadex"
)

// s0Decision is one release identity's season-0 decision, made once per
// pass over its holders (curationEvidence.seasonZero): the one source of a
// season-0 placement taken from the mapping; the files' own is ownPlacement's.
// specials: a holder's
// Sonarr scope is season 0. agreed: every holder is on it with a Sonarr
// route (placeable), one mapped run its files are the whole of (twinRun),
// one TVDB series and one series title, over one payload; or the holders are
// the several specials its files are (boxRun). run and twin
// are then that run and its one Sonarr title. pack is the season's entry of a
// release that is a season with its specials (packOf). A specials identity that
// is neither places nothing.
type s0Decision struct {
	pack     *EntryInfo
	series   string
	twin     string
	run      wanted
	specials bool
	agreed   bool
}

// mayPlace reports whether the identity's titles may carry an app-made
// placement at all: any identity that is not a special, a special whose holders
// agree on its run, which is then the only placement written, and a season with
// its specials.
func (d *s0Decision) mayPlace() bool { return !d.specials || d.agreed || d.pack != nil }

// titled is infoFor, but with the season's entry for every entry of a season
// with its specials, a film's kept.
func (d *s0Decision) titled(infoFor EntryInfoFunc) EntryInfoFunc {
	if d.pack == nil {
		return infoFor
	}
	return func(alID int) EntryInfo {
		if info := infoFor(alID); info.Kind == KindMovie {
			return info
		}
		return *d.pack
	}
}

// decideSeasonZero is the decision over holders, ambiguous when the identity
// names two payloads (two info hashes), which agrees on nothing.
func decideSeasonZero(holders []curatedRef, ambiguous bool, infoFor EntryInfoFunc) *s0Decision {
	special := func(ref curatedRef) bool { return resolvesSpecials(infoFor.ref(ref.entry.AniListID)) }
	d := &s0Decision{specials: slices.ContainsFunc(holders, special)}
	if !d.specials || ambiguous {
		return d
	}
	run, ok := sharedRun(holders, infoFor)
	if !ok {
		run, ok = boxRun(holders, infoFor)
	}
	if !ok {
		d.pack = packOf(holders, infoFor)
		return d
	}
	lead := infoFor.ref(holders[0].entry.AniListID)
	d.agreed, d.run, d.series = true, run, strings.TrimSpace(lead.SeriesTitle)
	d.twin = canonicalTwin(holders, d.series, d.run)
	return d
}

// packOf is the entry whose season, or run of episodes, a release of several
// entries is, when the others are specials or films of the same series the pack
// holds beside it; nil when there is none, when two entries place it
// differently, or when its numbered files are the whole of a special and only
// a part of the season.
func packOf(holders []curatedRef, infoFor EntryInfoFunc) *EntryInfo {
	var pack *EntryInfo
	var place wanted
	series := infoFor.ref(holders[0].entry.AniListID).TvdbID
	for _, ref := range slices.SortedFunc(slices.Values(holders), holderOrder) {
		info := infoFor.ref(ref.entry.AniListID)
		if !placeable(info) || info.TvdbID != series {
			return nil
		}
		if resolvesSpecials(info) || info.Kind == KindMovie {
			continue
		}
		w, ok := wantedPlacement(ref.torrent, info)
		if !ok || w.kind != wantSeason && w.first == w.last || pack != nil && w != place {
			return nil
		}
		pack, place = cmp.Or(pack, info), w
	}
	if place.kind == wantEpisodes && isSpecialPack(holders, infoFor) {
		return nil
	}
	return pack
}

// isSpecialPack reports whether the numbered files of a holder that is a special
// are the whole of it.
func isSpecialPack(holders []curatedRef, infoFor EntryInfoFunc) bool {
	return slices.ContainsFunc(holders, func(ref curatedRef) bool {
		info := infoFor.ref(ref.entry.AniListID)
		_, _, whole := twinRun(ref.torrent, info)
		return whole && resolvesSpecials(info) && isPack(ref.torrent)
	})
}

// onOneSeries reports whether every holder is on specials of one titled
// series, with a Sonarr route of its own (placeable).
func onOneSeries(holders []curatedRef, infoFor EntryInfoFunc) bool {
	lead := infoFor.ref(holders[0].entry.AniListID)
	series := strings.TrimSpace(lead.SeriesTitle)
	return series != "" && !slices.ContainsFunc(holders, func(ref curatedRef) bool {
		info := infoFor.ref(ref.entry.AniListID)
		return !resolvesSpecials(info) || info.TwinSeason != 0 || !placeable(info) ||
			info.TvdbID != lead.TvdbID || strings.TrimSpace(info.SeriesTitle) != series
	})
}

// sharedRun is the one mapped run every holder's files are the whole of
// (twinRun), on one series.
func sharedRun(holders []curatedRef, infoFor EntryInfoFunc) (wanted, bool) {
	if !onOneSeries(holders, infoFor) {
		return wanted{}, false
	}
	var run wanted
	for i, ref := range holders {
		first, last, ok := twinRun(ref.torrent, infoFor.ref(ref.entry.AniListID))
		w := wanted{kind: wantEpisodes, first: first, last: last}
		if !ok || i > 0 && w != run {
			return wanted{}, false
		}
		run = w
	}
	return run, true
}

// boxRun is the run of specials a release of several entries is, such as a box
// of films: no two entries share a special, together they are one run of one
// series, and each listing holds one video for each of them.
func boxRun(holders []curatedRef, infoFor EntryInfoFunc) (wanted, bool) {
	if !onOneSeries(holders, infoFor) {
		return wanted{}, false
	}
	entries, owner := map[int]bool{}, map[int]int{}
	for _, ref := range holders {
		id := ref.entry.AniListID
		if !ownSpecials(infoFor.ref(id), id, owner) {
			return wanted{}, false
		}
		entries[id] = true
	}
	eps := slices.Sorted(maps.Keys(owner))
	first, last := eps[0], eps[len(eps)-1]
	if len(entries) < 2 || first < 1 || last > maxTwinEpisode || last-first+1 != len(eps) {
		return wanted{}, false
	}
	if slices.ContainsFunc(holders, func(ref curatedRef) bool { return !holdsVideos(ref.torrent, first, last) }) {
		return wanted{}, false
	}
	return wanted{kind: wantEpisodes, first: first, last: last}, true
}

// ownSpecials records entry id as the owner of each special it is; false when
// it is none, another entry owns one, or its episodes and specials do not
// number the same. Of unknown count only a film is taken, since a row may name
// one episode of a several-episode OVA.
func ownSpecials(info *EntryInfo, id int, owner map[int]int) bool {
	n := info.TwinEntryEpisodes
	if len(info.TwinEpisodes) == 0 || n != len(info.TwinEpisodes) && (n != 0 || info.Kind != KindMovie) {
		return false
	}
	for _, ep := range info.TwinEpisodes {
		if other, taken := owner[ep]; taken && other != id {
			return false
		}
		owner[ep] = id
	}
	return true
}

// holdsVideos reports whether t is one video for each special from first to
// last, numbered all or none, with no special of its own outside them.
func holdsVideos(t *seadex.Torrent, first, last int) bool {
	e := payload.EpisodesOf(t.Files)
	numbered, n := e.Bound(), last-first+1
	if slices.ContainsFunc(e.Files(), func(f payload.FileEpisode) bool {
		return f.SpanOK && f.Span.Season == 0 && (f.Span.First < first || f.Span.Last > last)
	}) {
		return false
	}
	return len(e.Files()) == n && (numbered == 0 || numbered == n) && e.Owned() == numbered && !e.Restarts() && !namesSeasons(&e)
}

// canonicalTwin is the one Sonarr title of an agreed special: the series,
// the run and the release flags of the holder that sorts first (holderOrder,
// then its own title), except Dual Audio and the release group, which it
// keeps only where every holder states the same, never taking one holder's.
func canonicalTwin(holders []curatedRef, series string, run wanted) string {
	t := *slices.MinFunc(holders, func(a, b curatedRef) int {
		if c := holderOrder(a, b); c != 0 {
			return c
		}
		return cmp.Compare(headedTitle(series, run, a.torrent, false), headedTitle(series, run, b.torrent, false))
	}).torrent
	for _, ref := range holders {
		t.DualAudio = t.DualAudio && ref.torrent.DualAudio
		if strings.TrimSpace(ref.torrent.ReleaseGroup) != strings.TrimSpace(t.ReleaseGroup) {
			t.ReleaseGroup = ""
		}
	}
	return fitsRow(headedTitle(series, run, &t, false))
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
