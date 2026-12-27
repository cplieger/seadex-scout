package indexer

import (
	"bytes"
	"maps"
	"slices"

	"github.com/cplieger/bolttable"
	"github.com/cplieger/seadex-scout/internal/library"
	"github.com/cplieger/seadex-scout/internal/seadex"
	"github.com/cplieger/seadex-scout/internal/store"
)

// ReleaseOffer is one release's feed offering to one arr's copies: Withheld
// names the gate that kept it from that arr, else Title and Category are
// what the feed offers it as.
type ReleaseOffer struct {
	Title    string
	Withheld Withheld
	Category int
}

// offerKey is a feed.offers key: the feed item key, 0x00, then the arr.
func offerKey(item, arr string) []byte {
	return append(append([]byte(item), 0), arr...)
}

// offerItem is the feed item key of the feed.offers key k.
func offerItem(k []byte) []byte {
	if before, _, found := bytes.CutLast(k, []byte{0}); found {
		return before
	}
	return k
}

// offerRows are the feed.offers rows of every release the pass decided, by
// key.
func (p *Publication) offerRows() map[string]*offerRow {
	journal := map[string]*journalItem{}
	for _, feed := range [][]journalItem{p.snap.NyaaFeed, p.snap.ABFeed} {
		for i := range feed {
			journal[feed[i].Key] = &feed[i]
		}
	}
	out := map[string]*offerRow{}
	for _, key := range p.decidedKeys() {
		sonarr, radarr, ok := p.offer(key, journal[key])
		if !ok {
			continue
		}
		s, r := offerRow(sonarr), offerRow(radarr)
		out[string(offerKey(key, library.ArrSonarr))] = &s
		out[string(offerKey(key, library.ArrRadarr))] = &r
	}
	return out
}

// offer is the pass's offering of the release key to Sonarr's and Radarr's
// copies, false when the pass's configuration turns key's scope off, which
// serves it neither over RSS nor on search, or when the journal holds no
// item for key (it is nil) and no occurrence of key renders one. A release
// the pass withholds from the whole feed is offered withheld; a journaled
// one as its feed.items row serves it; any other on search, as the item
// renderJournalItem renders for it, so the occurrence and title match what
// the journal would serve.
func (p *Publication) offer(key string, it *journalItem) (sonarr, radarr ReleaseOffer, ok bool) {
	if !p.cfg.Enabled(scopeOfKey(key)) {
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
	rendered, ok := p.w.renderJournalItem(key, p.ev.refs(key), p.ev.hashRefs, p.infoFor, p.cfg.ABPasskey)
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

// decidedKeys are the feed.items keys of every release whose offering the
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

// ItemKey is the key of t's feed.items row, empty when the feed can journal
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

// Offering is the offering to arr's copies of the release whose feed.items
// key is key, as the last feed pass that decided it wrote it; found is
// false when none did.
func (t *Tables) Offering(r *bolttable.ReadTx, key, arr string) (ReleaseOffer, bool, error) {
	row, found, err := t.offers.Get(r, offerKey(key, arr))
	if err != nil || !found {
		return ReleaseOffer{}, false, err
	}
	return ReleaseOffer(row), true, nil
}

// writeOffers puts every offering the pass decided and deletes each
// feed.offers row of a release it did not decide that no stored copy
// names, so a copy naming a release SeaDex dropped keeps the last offering.
func (p *Publication) writeOffers(tx *store.Tx, r *bolttable.ReadTx) error {
	t := p.w.tables
	want := p.offerRows()
	for k, row := range want {
		if _, err := putChanged(tx, r, t.offers, []byte(k), row); err != nil {
			return err
		}
	}
	var drop [][]byte
	err := t.offers.Scan(r, bolttable.Range{}, func(k []byte, _ *offerRow) (bool, error) {
		if _, ok := want[string(k)]; ok {
			return true, nil
		}
		named, err := t.named(r, offerItem(k))
		if !named {
			drop = append(drop, slices.Clone(k))
		}
		return err == nil, err
	})
	if err != nil {
		return err
	}
	for _, k := range drop {
		if _, err := t.offers.Delete(tx.Tx, k); err != nil {
			return err
		}
	}
	return nil
}

// NamesFunc reports whether a stored copy names a feed item key.
type NamesFunc func(r *bolttable.ReadTx, key []byte) (bool, error)

// KeepNamed makes the feed pass keep the feed.offers rows of a release it no
// longer decides while copyNames reports a stored copy naming its item key.
func (t *Tables) KeepNamed(copyNames NamesFunc) { t.copyNames = copyNames }

// named reports whether a stored copy names the feed item key.
func (t *Tables) named(r *bolttable.ReadTx, key []byte) (bool, error) {
	if t.copyNames == nil {
		return false, nil
	}
	return t.copyNames(r, key)
}
