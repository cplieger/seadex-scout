package indexer

import (
	"maps"
	"reflect"
	"slices"
	"testing"

	"github.com/cplieger/seadex-scout/internal/seadex"
)

// TestNamesFollowWhatTheyAreMadeFrom: the names one pass worked out serve the
// next only while the listings, their entries and the passkey stay the same;
// after any change they are those of a pass that knew nothing.
func TestNamesFollowWhatTheyAreMadeFrom(t *testing.T) {
	hash := s0HashA
	entries := func() []seadex.Entry {
		nyaa := showTorrent()
		nyaa.InfoHash = hash
		ab := nyaa
		ab.Tracker, ab.URL = "AB", "https://animebytes.tv/torrents.php?id=1&torrentid=500"
		again := nyaa
		again.ReleaseGroup, again.IsBest = "G2", !nyaa.IsBest
		return []seadex.Entry{{AniListID: 1, Torrents: []seadex.Torrent{nyaa, again}}, {AniListID: 2, Torrents: []seadex.Torrent{ab}}}
	}
	type names struct {
		owners map[string][]ownedRelease
		rows   map[string]namedRow
	}
	all := func(n *namer) names {
		got := names{owners: n.ownership(), rows: map[string]namedRow{}}
		for _, key := range slices.Sorted(maps.Keys(n.ev.cur)) {
			item, outcome := n.row(key)
			got.rows[key] = namedRow{item: item, outcome: outcome}
		}
		return got
	}
	first := newNamer(evOf(entries()), showInfo, true, nil)
	before := all(first)

	kept := newNamer(evOf(entries()), showInfo, true, first.names)
	for root := range kept.ev.groups {
		if n := kept.of(root); len(n.rows) != 2 || len(n.records) != 3 {
			t.Errorf("an unchanged identity keeps %d rows and %d records, want 2 and 3", len(n.rows), len(n.records))
		}
	}
	if got := all(kept); !reflect.DeepEqual(got, before) {
		t.Errorf("an unchanged pass names %+v, want %+v", got, before)
	}

	for name, tc := range map[string]struct {
		change  func(e []seadex.Entry)
		info    EntryInfoFunc
		passkey bool
	}{
		"a file's name":          {passkey: true, change: func(e []seadex.Entry) { e[0].Torrents[0].Files[0].Name = "Show - S01E02 (720p) [G].mkv" }},
		"the other listing best": {passkey: true, change: func(e []seadex.Entry) { e[1].Torrents[0].IsBest = true }},
		"another group":          {passkey: true, change: func(e []seadex.Entry) { e[0].Torrents[0].ReleaseGroup = "Other" }},
		"a listing gone":         {passkey: true, change: func(e []seadex.Entry) { e[1].Torrents = nil }},
		"another release listed before two of the identity": {passkey: true, change: func(e []seadex.Entry) {
			other := showTorrent()
			other.URL, other.ReleaseGroup = "https://nyaa.si/view/77", "Unrelated"
			e[0].Torrents = append([]seadex.Torrent{other}, e[0].Torrents...)
		}},
		"the show's title": {passkey: true, info: func(id int) EntryInfo {
			info := showInfo(id)
			info.Title = "Another Show"
			return info
		}},
		"no passkey": {},
	} {
		t.Run(name, func(t *testing.T) {
			e, info := entries(), EntryInfoFunc(showInfo)
			if tc.change != nil {
				tc.change(e)
			}
			if tc.info != nil {
				info = tc.info
			}
			got, want := all(newNamer(evOf(e), info, tc.passkey, first.names)), all(newNamer(evOf(e), info, tc.passkey, nil))
			if !reflect.DeepEqual(got, want) {
				t.Errorf("names %+v, want %+v", got, want)
			}
			if reflect.DeepEqual(got, before) {
				t.Errorf("the change left the names as they were: %+v", got)
			}
		})
	}
}
