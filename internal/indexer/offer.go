package indexer

import (
	"maps"
	"slices"

	"github.com/cplieger/seadex-scout/internal/library"
	"github.com/cplieger/seadex-scout/internal/seadex"
)

// ReleaseOffer is one release's feed offering to one arr's copies: Withheld
// names the gate that kept it from that arr, else Title and Category are
// what the feed offers it as.
type ReleaseOffer struct {
	Title    string
	Withheld Withheld
	Category int
}

// offerKey names one offering: the release's feed key and the arr.
type offerKey struct{ item, arr string }

// offers are the offerings of every release the pass decided.
func (p *Publication) offers() map[offerKey]ReleaseOffer {
	journal := map[string]*journalItem{}
	for _, feed := range [][]journalItem{p.snap.NyaaFeed, p.snap.ABFeed} {
		for i := range feed {
			journal[feed[i].Key] = &feed[i]
		}
	}
	out := map[offerKey]ReleaseOffer{}
	for _, key := range p.decidedKeys() {
		if sonarr, radarr, ok := p.offer(key, journal[key]); ok {
			out[offerKey{key, library.ArrSonarr}], out[offerKey{key, library.ArrRadarr}] = sonarr, radarr
		}
	}
	return out
}

// offer is how the feed offers key to the copies of each arr; ok is false for
// a tracker that is off and for a release no link can be built for. it is the
// release's row in the feed, nil when it has none.
func (p *Publication) offer(key string, it *journalItem) (sonarr, radarr ReleaseOffer, ok bool) {
	scope := scopeOfKey(key)
	if !p.info.Switches.On(scope) {
		return ReleaseOffer{}, ReleaseOffer{}, false
	}
	kept := func(why Withheld) (sonarr, radarr ReleaseOffer, ok bool) {
		w := ReleaseOffer{Withheld: why}
		return w, w, true
	}
	if _, filtered := p.ev.warned.keys[key]; filtered {
		return kept(WithheldFiltered)
	}
	if scope == upstreamAB && !p.info.Switches.Passkey {
		return kept(WithheldUnobtainable)
	}
	if it == nil {
		rendered, outcome := renderJournalItem(key, p.ev, p.infoFor, nil, p.info.Switches.Passkey)
		if outcome != renderServed {
			return ReleaseOffer{}, ReleaseOffer{}, false
		}
		if tracker := p.snap.Titles[key]; tracker != "" {
			rendered.takeTracker(tracker)
		}
		it = &rendered
	}
	return journaledOffer(it, true), journaledOffer(it, false), true
}

// decidedKeys are the feed keys of every release whose offering the
// pass decided: each one its evidence holds, and each the tag policy
// withheld.
func (p *Publication) decidedKeys() []string {
	seen := map[string]bool{}
	for key := range p.ev.warned.keys {
		if key != "" {
			seen[key] = true
		}
	}
	entries := p.ev.kept
	for i := range entries {
		for j := range entries[i].Torrents {
			if key := journalKey(&entries[i].Torrents[j]); key != "" {
				seen[key] = true
			}
		}
	}
	return slices.Sorted(maps.Keys(seen))
}

// ItemKey is the key of t's stored item, empty when the feed can journal
// no row for t.
func ItemKey(t *seadex.Torrent) string { return journalKey(t) }

func journaledOffer(it *journalItem, sonarr bool) ReleaseOffer {
	switch {
	case sonarr && it.SonarrTitle != "":
		return ReleaseOffer{Title: it.SonarrTitle, Category: catAnime}
	case sonarr && it.SonarrWithheld != "":
		return ReleaseOffer{Withheld: it.SonarrWithheld}
	}
	out := ReleaseOffer{Title: it.Title}
	if len(it.Categories) > 0 {
		out.Category = it.Categories[0]
	}
	return out
}
