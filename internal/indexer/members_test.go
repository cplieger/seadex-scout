package indexer

import (
	"maps"
	"reflect"
	"strings"
	"testing"

	"github.com/cplieger/seadex-scout/internal/seadex"
)

// TestPublicationLogIsNeverDeletable pins that no pass removes an identity from
// the publication log: you cannot un-serve something, and the
// only prune is Publication.Write's, by inputs.Gone. appendPublished is a
// union.
func TestPublicationLogIsNeverDeletable(t *testing.T) {
	prev := publishedSignals("nyaa:1", "ab:2")
	want := publishedSignals("nyaa:1", "ab:2", "nyaa:3")
	if got := appendPublished(prev, publishedSignals("nyaa:3")); !maps.Equal(got, want) {
		t.Errorf("appendPublished(%v, {nyaa:3}) = %v, want %v", prev, got, want)
	}
	snap := buildSnapshot(&feedState{published: prev}, &passWrites{})
	for id := range prev {
		if !snap.Published[id] {
			t.Errorf("a pass deleted %q from the publication log; it must never be able to", id)
		}
	}
}

// TestOwnersOfDeletesAnEntryMissingFromItsInput: the evaluated set is the
// whole catalogue, so an entry missing from it has left SeaDex.
func TestOwnersOfDeletesAnEntryMissingFromItsInput(t *testing.T) {
	prev := feedState{owners: mergeOwners(ownsBy(10, keyed("nyaa:1", true)), ownsBy(20, keyed("nyaa:2", false)))}
	evaluated := ownsBy(20, keyed("nyaa:2", false))
	got := buildSnapshot(&prev, &passWrites{evaluated: evaluated}).Owners
	if _, still := got[ownerKey(10)]; still {
		t.Error("entry 10 survived a pass that did not list it")
	}
	if !reflect.DeepEqual(got, evaluated) {
		t.Errorf("owners = %v, want exactly the evaluated set %v", got, evaluated)
	}
}

// TestPerOwnerVotesMakeADemotionRepresentable is the reason ownership is
// persisted per owner rather than as an OR-accumulated map. Two entries share a
// torrent, one votes it best; when that entry demotes it, the projection must
// recompute to alt. Under the old accumulated by_hash/by_key an `=` overwrite
// would have lost the other owner's vote and a `||` merge could never lower a
// stored true, which is why the note deletes the never-lower rule outright.
func TestPerOwnerVotesMakeADemotionRepresentable(t *testing.T) {
	const key, hash = "nyaa:42", "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	owners := mergeOwners(
		ownsBy(10, hashed(key, hash, true)),
		ownsBy(20, hashed(key, hash, false)),
	)
	if !projectCuration(owners).byKey[key].isBest {
		t.Fatal("a best vote from ANY owner must project as best")
	}
	// Entry 10 demotes it; entry 20's vote is unchanged.
	demoted := ownersOf(mergeOwners(ownsBy(10, hashed(key, hash, false)), ownsBy(20, hashed(key, hash, false))))
	set := projectCuration(demoted)
	if set.byKey[key].isBest {
		t.Error("the release still projects as best after its only best-voting owner demoted it")
	}
	if _, member := set.byKey[key]; !member && !set.byPair[pairKey(hash, key)] {
		t.Error("the demoted release left the index entirely; a demotion changes the marker, not membership")
	}
}

// TestProjectCurationFoldsTheTvdbIDPerSignal pins holders-agree AT the fold, which
// is where several owners of one identity signal collapse into one answer for the
// search render: an id every holder that HAS one agrees on projects, a holder with
// none abstains, and two holders that disagree leave the signal with no id at all.
//
// Driven through ownershipOf, because the id only reaches the projection if the
// ownership fact carries it: the server is a pure snapshot reader with no mapping
// access, so an id the pass failed to record is one no search can ever stamp.
func TestProjectCurationFoldsTheTvdbIDPerSignal(t *testing.T) {
	const key = "nyaa:42"
	hash := strings.Repeat("a", 40)
	torrent := seadex.Torrent{
		Tracker: "Nyaa", URL: "https://nyaa.si/view/42", InfoHash: hash,
		Files: []seadex.File{{Length: 1, Name: "Show - S01E01 (1080p) [G].mkv"}},
	}
	tests := map[string]struct {
		desc string
		ids  map[int]int
		want int
	}{
		"both owners agree": {
			desc: "one id, twice",
			ids:  map[int]int{10: 79525, 20: 79525}, want: 79525,
		},
		"one owner carries none": {
			desc: "the parent-series-plus-unmapped-special shape: absence abstains",
			ids:  map[int]int{10: 79525}, want: 79525,
		},
		"the owners disagree": {
			desc: "two positive ids that differ veto the attribute for this signal",
			ids:  map[int]int{10: 79525, 20: 12345}, want: 0,
		},
		"nobody carries one": {
			desc: "nothing to stamp",
			want: 0,
		},
	}
	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			entries := []seadex.Entry{
				{AniListID: 10, Torrents: []seadex.Torrent{torrent}},
				{AniListID: 20, Torrents: []seadex.Torrent{torrent}},
			}
			set := projectCuration(ownershipOf(entries, func(alID int) EntryInfo {
				return EntryInfo{TvdbID: tc.ids[alID]}
			}))
			if got := set.byKey[key].vote.resolve(); got != tc.want {
				t.Errorf("byKey[%q] id = %d, want %d (%s)", key, got, tc.want, tc.desc)
			}
			if got := set.byHash[hash].vote.resolve(); got != tc.want {
				t.Errorf("byHash id = %d, want %d (%s): both signals of one release fold the same owners",
					got, tc.want, tc.desc)
			}
		})
	}
}

// TestProjectCurationFoldsTheTwinTitlePerSignal is unanimity on the film twin
// AT the search projection's fold: two owners of one release naming the same
// twin title project it, while an owner with none, or two owners naming
// different titles, leave the signal with no twin at all. Driven through
// ownershipOf, so the title reaches the projection only the way a pass records
// it (ownedRelease.SonarrTitle).
func TestProjectCurationFoldsTheTwinTitlePerSignal(t *testing.T) {
	const key = "nyaa:42"
	hash := strings.Repeat("a", 40)
	torrent := seadex.Torrent{
		Tracker: "Nyaa", URL: "https://nyaa.si/view/42", InfoHash: hash, ReleaseGroup: "G",
		Files: []seadex.File{{Length: 1, Name: "Minami-ke Special (1080p) [G].mkv"}},
	}
	tests := map[string]struct {
		desc     string
		episodes map[int]int
		want     string
	}{
		"both owners agree": {
			desc:     "one special episode, twice",
			episodes: map[int]int{10: 2, 20: 2}, want: "Minami-ke S00E02 1080p [G]",
		},
		"one owner carries none": {
			desc:     "an owner with no twin holds the torrent too, so it vetoes",
			episodes: map[int]int{10: 2}, want: "",
		},
		"the owners disagree": {
			desc:     "the Minami-ke shape: two episodes veto the twin for this signal",
			episodes: map[int]int{10: 2, 20: 3}, want: "",
		},
		"nobody carries one": {
			desc: "nothing to twin",
			want: "",
		},
	}
	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			entries := []seadex.Entry{
				{AniListID: 10, Torrents: []seadex.Torrent{torrent}},
				{AniListID: 20, Torrents: []seadex.Torrent{torrent}},
			}
			set := projectCuration(ownershipOf(entries, func(alID int) EntryInfo {
				return EntryInfo{Title: "Minami-ke Special", Kind: KindMovie, TwinEpisodes: []int{tc.episodes[alID]}, SeriesTitle: "Minami-ke"}
			}))
			if got := set.byKey[key].twin.resolve(); got != tc.want {
				t.Errorf("byKey[%q] twin = %q, want %q (%s)", key, got, tc.want, tc.desc)
			}
			if got := set.byHash[hash].twin.resolve(); got != tc.want {
				t.Errorf("byHash twin = %q, want %q (%s): both signals of one release fold the same owners",
					got, tc.want, tc.desc)
			}
		})
	}
}

// TestProjectCurationOwnsASharedTwinByTheLowestEntry pins the catalogue owner
// of a twin several entries agree on: the lowest AniList id, whatever order
// the owner map ranges in, so the rendered entry link is stable across reloads.
func TestProjectCurationOwnsASharedTwinByTheLowestEntry(t *testing.T) {
	shared := ownedRelease{
		Key: "nyaa:1", SonarrTitle: "Overlord S00E11 [G]", TwinSeries: "Overlord",
		URL: "https://nyaa.si/view/1", TwinFirst: 11, TwinLast: 11,
	}
	owners := map[string][]ownedRelease{"not-an-id": {shared}}
	for id := 900; id >= 300; id -= 100 {
		owners[ownerKey(id)] = []ownedRelease{shared}
	}
	twins := projectCuration(owners).twins[seriesQueryKey("Overlord")]
	if len(twins) != 1 || twins[0].alID != 300 {
		t.Errorf("projectCuration(7 owners of one twin).twins = %+v, want one candidate owned by 300", twins)
	}
}

// TestProjectionAlwaysAllocatesThePairRelation: a nil pair relation fails every
// search closed, so deriving it from the ownership fact rather than persisting it
// is what makes it impossible to be absent.
func TestProjectionAlwaysAllocatesThePairRelation(t *testing.T) {
	set := projectCuration(nil)
	if set.byHash == nil || set.byKey == nil || set.byPair == nil {
		t.Fatalf("projection of an empty ownership fact left a nil map: %+v", set)
	}
}

// TestBuildSnapshotNeverShrinksThePublicationLog: a pass never removes a record
// (only the full check's Gone prune does), so a pass that publishes nothing
// still carries every prior record.
func TestBuildSnapshotNeverShrinksThePublicationLog(t *testing.T) {
	prev := feedState{published: publishedSignals("nyaa:1", "ab:2")}
	snap := buildSnapshot(&prev, &passWrites{published: publishedSignals("nyaa:3")})
	want := publishedSignals("nyaa:1", "ab:2", "nyaa:3")
	if !maps.Equal(snap.Published, want) {
		t.Errorf("publication log = %v, want %v", snap.Published, want)
	}
}

// TestOwnershipOfUnionsDuplicateRelationRows: the contribution of entry X is everything
// the pass evaluated for X, so two occurrences under one AniList id must union rather
// than the second overwriting the first. The reachable duplicate is a repeated `trs`
// relation row on ONE record, which is upstream data this app does not control. Two
// catalogue RECORDS sharing an alID is deliberately NOT the case under test, because it
// cannot arrive: seadexapi.validatePageIdentities fails the whole fetch on a repeated
// alID. The union is still the safe fail direction for a hand-fed caller, which the
// second case below covers.
func TestOwnershipOfUnionsDuplicateRelationRows(t *testing.T) {
	t.Parallel()
	for name, entries := range map[string][]seadex.Entry{
		"one record, duplicated relation row": {{
			AniListID: 5,
			Torrents: []seadex.Torrent{
				{Tracker: "Nyaa", URL: "https://nyaa.si/view/1"},
				{Tracker: "Nyaa", URL: "https://nyaa.si/view/2"},
			},
		}},
		"hand-fed duplicate records (not reachable through the client)": {
			{AniListID: 5, Torrents: []seadex.Torrent{{Tracker: "Nyaa", URL: "https://nyaa.si/view/1"}}},
			{AniListID: 5, Torrents: []seadex.Torrent{{Tracker: "Nyaa", URL: "https://nyaa.si/view/2"}}},
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			got := ownershipOf(entries, noInfo)
			if len(got[ownerKey(5)]) != 2 {
				t.Errorf("entry 5 owns %d releases, want 2 (both occurrences unioned): %v",
					len(got[ownerKey(5)]), got)
			}
			set := projectCuration(got)
			for _, key := range []string{"nyaa:1", "nyaa:2"} {
				if _, ok := set.byKey[key]; !ok {
					t.Errorf("key %q missing from the projection", key)
				}
			}
		})
	}
}

// TestOwnershipOfNeedsAKeyOrAHashToOwnARelease pins what makes a release
// ownable at all. The ownership fold matches a stored release on its tracker key
// or its info hash, so a torrent carrying EITHER is owned - including a hash-only
// torrent, which is what an unrecognized tracker with a valid info hash produces
// - while one carrying neither is nothing a search can ever match and drops out,
// leaving the entry evaluated with no releases.
func TestOwnershipOfNeedsAKeyOrAHashToOwnARelease(t *testing.T) {
	const hash = "143ed15e5e3df072ae91adaeb149973a887590dd"
	for name, tc := range map[string]struct {
		torrent seadex.Torrent
		want    int
	}{
		"hash only, on a tracker with no key form": {
			seadex.Torrent{Tracker: "SomeOtherTracker", URL: "https://example.invalid/t/1", InfoHash: hash},
			1,
		},
		"neither a key nor a hash": {
			seadex.Torrent{Tracker: "SomeOtherTracker", URL: "https://example.invalid/t/1", InfoHash: "not-a-hash"},
			0,
		},
	} {
		t.Run(name, func(t *testing.T) {
			got := ownershipOf([]seadex.Entry{{AniListID: 9, Torrents: []seadex.Torrent{tc.torrent}}}, noInfo)
			owned, present := got[ownerKey(9)]
			if !present {
				t.Fatalf("ownershipOf(%+v): entry 9 vanished from the evaluated set", tc.torrent)
			}
			if len(owned) != tc.want {
				t.Errorf("ownershipOf(%+v) owns %d releases, want %d: %v", tc.torrent, len(owned), tc.want, owned)
			}
		})
	}
}

// TestOwnershipOfKeepsAnEvaluatedEntryWithNoReleases: an entry evaluated down to
// nothing must still APPEAR in the evaluated set, and ownersOf stores no
// member for it.
func TestOwnershipOfKeepsAnEvaluatedEntryWithNoReleases(t *testing.T) {
	got := ownershipOf([]seadex.Entry{{AniListID: 9}}, noInfo)
	if _, present := got[ownerKey(9)]; !present {
		t.Fatal("an entry with no curated releases vanished from the evaluated set")
	}
	cleared := ownersOf(got)
	if _, still := cleared[ownerKey(9)]; still {
		t.Error("entry 9's stored contribution survived a pass that evaluated it down to nothing")
	}
}
