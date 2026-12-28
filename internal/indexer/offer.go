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

// offer is the pass's offering of the release key to Sonarr's and Radarr's
// copies, false when the pass's switches turn key's scope off, which
// serves it nowhere, or when the journal holds no item for key (it is nil) and
// no occurrence of key renders one. A release the pass withholds from the
// whole feed is offered withheld; a journaled one as its stored item serves
// it; any other on search, as the item renderJournalItem renders for it, so
// the occurrence and title match what the journal would serve.
func (p *Publication) offer(key string, it *journalItem) (sonarr, radarr ReleaseOffer, ok bool) {
	if !p.info.Switches.On(scopeOfKey(key)) {
		return ReleaseOffer{}, ReleaseOffer{}, false
	}
	o := p.offerings[key]
	if o.Feed != "" {
		w := ReleaseOffer{Withheld: o.Feed}
		return w, w, true
	}
	if it != nil {
		return journaledOffer(it, true), journaledOffer(it, false), true
	}
	rendered, ok := p.w.renderJournalItem(key, p.ev.refs(key), p.ev.hashRefs, p.infoFor, p.info.Switches.Passkey)
	if !ok {
		return ReleaseOffer{}, ReleaseOffer{}, false
	}
	item := rendered.item
	stampTwin(&item, rendered.twin)
	if harvested := p.snap.Titles[key]; harvested != "" {
		item.Title = harvested
	}
	sonarr, radarr = journaledOffer(&item, true), journaledOffer(&item, false)
	if o.Sonarr != "" {
		sonarr = ReleaseOffer{Withheld: o.Sonarr}
	}
	return sonarr, radarr, true
}

// decidedKeys are the feed keys of every release whose offering the
// pass decided: each one its evidence holds, and each the tag policy
// withheld.
func (p *Publication) decidedKeys() []string {
	seen := map[string]bool{}
	for key := range p.ev.filtered() {
		if key != "" {
			seen[key] = true
		}
	}
	entries := p.ev.entries()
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
		return ReleaseOffer{Title: it.SonarrTitle, Category: twinCategory}
	case sonarr && it.SonarrWithheld != "":
		return ReleaseOffer{Withheld: it.SonarrWithheld}
	}
	out := ReleaseOffer{Title: it.Title}
	if len(it.Categories) > 0 {
		out.Category = it.Categories[0]
	}
	return out
}
