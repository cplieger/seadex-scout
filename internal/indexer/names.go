package indexer

import (
	"fmt"
	"hash/maphash"
	"sync"

	"github.com/cplieger/seadex-scout/internal/seadex"
)

// namer names the releases of one pass. Naming all of SeaDex takes many
// seconds and changes little from one pass to the next, so what the last pass
// worked out for a release identity is kept while nothing it was made from
// has changed.
type namer struct {
	ev      *curationEvidence
	infoFor EntryInfoFunc
	last    map[string]*identityNames
	names   map[string]*identityNames
	passkey bool
}

// identityNames are the rows of one identity's keys and the owner records of
// its listings, both filled as they are asked for. Passes made from the same
// share them, so mu guards both.
type identityNames struct {
	rows     map[string]namedRow
	records  map[int]ownedRelease // by the listing's place among the identity's
	mu       sync.Mutex
	madeFrom uint64
}

type namedRow struct {
	item    journalItem
	outcome renderOutcome
}

func newNamer(ev *curationEvidence, infoFor EntryInfoFunc, passkey bool, last map[string]*identityNames) *namer {
	return &namer{ev: ev, infoFor: infoFor, passkey: passkey, last: last, names: make(map[string]*identityNames, len(ev.groups))}
}

// of is the names of the identity root.
func (n *namer) of(root string) *identityNames {
	if have := n.names[root]; have != nil {
		return have
	}
	have, madeFrom := n.last[root], n.madeFrom(root)
	if have == nil || have.madeFrom != madeFrom {
		have = &identityNames{madeFrom: madeFrom, rows: map[string]namedRow{}, records: map[int]ownedRelease{}}
	}
	n.names[root] = have
	return have
}

// namesSeed is the process's own: no fingerprint is stored.
var namesSeed = maphash.MakeSeed()

// madeFrom is a fingerprint of all that the names of the identity root come
// from: its listings, what is known of their entries, and the passkey.
func (n *namer) madeFrom(root string) uint64 {
	var h maphash.Hash
	h.SetSeed(namesSeed)
	for _, ref := range n.ev.groups[root] {
		_, _ = fmt.Fprintf(&h, "%d %#v %#v %t\n", ref.entry.AniListID, *ref.torrent, n.infoFor(ref.entry.AniListID), n.passkey)
	}
	return h.Sum64()
}

// row is the journal row of key as a new release's.
func (n *namer) row(key string) (journalItem, renderOutcome) {
	names := n.of(n.ev.ids.of(key, ""))
	names.mu.Lock()
	defer names.mu.Unlock()
	r, ok := names.rows[key]
	if !ok {
		r.item, r.outcome = renderJournalItem(key, n.ev, n.infoFor, nil, n.passkey)
		names.rows[key] = r
	}
	return r.item, r.outcome
}

// ownership reads the PRESENT fact off a pass's entries (ev.kept): each
// entry's records, one per release it contributes, with that entry's OWN
// isBest vote, TVDB id and titles. A torrent with no tracker key and no hash
// gives no record: nothing a search can match on, so nothing to own.
func (n *namer) ownership() map[string][]ownedRelease {
	kept := n.ev.kept
	out := make(map[string][]ownedRelease, len(kept))
	seen := make(map[string]int, len(n.ev.groups))
	for i := range kept {
		id := kept[i].AniListID
		info := n.infoFor(id)
		for j := range kept[i].Torrents {
			t := &kept[i].Torrents[j]
			root := n.ev.ids.of(trackerKey(t.Tracker, t.URL), validInfoHash(t.InfoHash))
			if root == "" {
				continue
			}
			at := seen[root]
			seen[root]++
			out[ownerKey(id)] = append(out[ownerKey(id)], n.record(root, at, t, &info))
		}
	}
	return out
}

// record is the record of t, the listing at place at of the identity root.
func (n *namer) record(root string, at int, t *seadex.Torrent, info *EntryInfo) ownedRelease {
	names := n.of(root)
	names.mu.Lock()
	defer names.mu.Unlock()
	r, ok := names.records[at]
	if !ok {
		r = ownerRecord(t, info, n.ev.seasonZero(root, n.infoFor))
		names.records[at] = r
	}
	return r
}

// ownerRecord is the record of one listing of an entry known as info.
func ownerRecord(t *seadex.Torrent, info *EntryInfo, s0 *s0Decision) ownedRelease {
	r := ownedRelease{
		Key: trackerKey(t.Tracker, t.URL), Hash: validInfoHash(t.InfoHash), TvdbID: info.TvdbID,
		IsBest: t.IsBest, NonFilm: info.Kind != KindMovie || info.namesEpisodes(),
	}
	r.setTitles(t, info, s0)
	return r
}
