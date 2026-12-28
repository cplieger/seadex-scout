package indexer

import (
	"maps"
	"net/url"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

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
	// Entry 10 demotes it, and entry 20 keeps its alt vote.
	set := projectCuration(mergeOwners(ownsBy(10, hashed(key, hash, false)), ownsBy(20, hashed(key, hash, false))))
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
				return EntryInfo{Title: "Minami-ke Special", Kind: KindMovie, TvdbID: 4242, TwinEpisodes: []int{tc.episodes[alID]}, SeriesTitle: "Minami-ke", SeasonKnown: true}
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
// alID in a window fetch exactly as in a full one. The union is still the safe fail
// direction for a hand-fed Rebuild caller, which the second case below covers.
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
// leaving the entry no owner member.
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
			if present != (tc.want > 0) {
				t.Fatalf("ownershipOf(%+v): entry 9 member present %v, want %v", tc.torrent, present, tc.want > 0)
			}
			if len(owned) != tc.want {
				t.Errorf("ownershipOf(%+v) owns %d releases, want %d: %v", tc.torrent, len(owned), tc.want, owned)
			}
		})
	}
}

// TestEveryPassReplacesTheOwners: every pass holds the whole catalogue, so the
// snapshot's owners are the ones it built: an entry an earlier pass listed and
// this one does not is gone, and so is the search match it gave.
func TestEveryPassReplacesTheOwners(t *testing.T) {
	path := filepath.Join(t.TempDir(), "feed.json")
	seedEmptyFeed(t, path)
	w := newTestWriter(t, path, "", false)
	kept, left := showTorrent(), showTorrent()
	left.URL = "https://nyaa.si/view/12"
	start := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	both := []seadex.Entry{{AniListID: 1, Torrents: []seadex.Torrent{kept}}, {AniListID: 2, Torrents: []seadex.Torrent{left}}}
	rebuildWith(t, w, start, both, showInfo)
	if owners := readSnapshotFile(t, path).Owners; len(owners) != 2 {
		t.Fatalf("first pass owners = %v, want entries 1 and 2", owners)
	}
	rebuildWith(t, w, start.Add(time.Hour), both[:1], showInfo)
	owners := readSnapshotFile(t, path).Owners
	if _, ok := owners[ownerKey(2)]; len(owners) != 1 || ok {
		t.Fatalf("second pass owners = %v, want entry 1 alone", owners)
	}
	set := projectCuration(owners)
	if v := set.lookup(upstreamNyaa, "", left.URL, left.URL); v.matched {
		t.Errorf("the entry the pass no longer lists still matches a search: %+v", v)
	}
	if v := set.lookup(upstreamNyaa, "", kept.URL, kept.URL); !v.matched {
		t.Errorf("the listed entry no longer matches a search: %+v", v)
	}
}

// TestLookupFoldsEveryHolderOfASignal: a search result's verdict folds every
// holder of each identity signal it carries through the twin vote: a holder
// with another twin, with none, or a film's vetoes it, and the original goes
// to Sonarr whenever a holder is not a film. A key and a hash one record
// carries are one release, so a result carrying either reaches every holder
// of both.
func TestLookupFoldsEveryHolderOfASignal(t *testing.T) {
	const (
		page = "https://nyaa.si/view/42"
		twin = "Show S00E02 [G]"
	)
	hash := strings.Repeat("b", 40)
	twinned := ownedRelease{Key: "nyaa:42", Hash: hash, SonarrTitle: twin, NonFilm: true, IsBest: true}
	other := twinned
	other.SonarrTitle = "Show S00E03 [G]"
	none := twinned
	none.SonarrTitle = ""
	film := none
	film.NonFilm = false
	mirror := other
	mirror.Key = "nyaa:43"
	type verdict struct {
		title    string
		original bool
	}
	tests := map[string]struct {
		holders []ownedRelease
		hash    string
		want    verdict
	}{
		"one holder":                              {holders: []ownedRelease{twinned}, hash: hash, want: verdict{twin, true}},
		"two holders of one twin":                 {holders: []ownedRelease{twinned, twinned}, hash: hash, want: verdict{twin, true}},
		"two twins":                               {holders: []ownedRelease{twinned, other}, hash: hash, want: verdict{"", true}},
		"a holder with no twin":                   {holders: []ownedRelease{none, twinned}, hash: hash, want: verdict{"", true}},
		"a film beside a holder that is not one":  {holders: []ownedRelease{film, twinned}, hash: hash, want: verdict{"", true}},
		"films only":                              {holders: []ownedRelease{film}, hash: hash, want: verdict{"", false}},
		"a hash holder under another key":         {holders: []ownedRelease{twinned, mirror}, hash: hash, want: verdict{"", true}},
		"a hash holder a hashless result reaches": {holders: []ownedRelease{twinned, mirror}, hash: "", want: verdict{"", true}},
	}
	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			owners := make(map[string][]ownedRelease, len(tc.holders))
			for i := range tc.holders {
				owners[ownerKey(i+1)] = tc.holders[i : i+1]
			}
			set := projectCuration(owners)
			v := set.lookup(upstreamNyaa, tc.hash, page, page)
			if !v.matched || v.sonarrTitle != tc.want.title || v.nonFilm != tc.want.original {
				t.Errorf("lookup = %+v, want a match with Sonarr title %q and the original offered %v", v, tc.want.title, tc.want.original)
			}
		})
	}
}

// TestCatalogueTwinRowIsTheSameInEveryOrder: a key's catalogue row does not
// follow the owner map's order. It takes the URL and size of the record that
// sorts first (the lowest AniList id, then the served fields), and its info
// hash from every record of the key, one with no catalogue fields or under
// another series included; a key whose holders name two specials renders no
// catalogue twin. A row that
// kept a hashless record's empty hash would miss a holder of the hash under
// another key, whose different candidate the whole vote vetoes.
func TestCatalogueTwinRowIsTheSameInEveryOrder(t *testing.T) {
	hash := strings.Repeat("c", 40)
	hashless := ownedRelease{
		Key: "nyaa:42", SonarrTitle: "Show S00E02 [G]", TwinSeries: "Show", URL: "https://nyaa.si/view/42", Size: 7,
		TwinFirst: 2, TwinLast: 2, NonFilm: true, IsBest: true,
	}
	hashed := hashless
	hashed.Hash, hashed.URL, hashed.Size = hash, "https://nyaa.si/view/42?dl=1", 9
	series := seriesQueryKey("Show")
	t.Run("the row's source", func(t *testing.T) {
		same := hashed
		same.URL = "https://nyaa.si/view/42?dl=0"
		for name, tc := range map[string]struct {
			lowerID, higherID int
			lower, higher     ownedRelease
			want              catalogueTwin
		}{
			"the lower AniList id":         {10, 20, hashless, hashed, catalogueTwin{key: "nyaa:42", url: hashless.URL, size: 7, alID: 10}},
			"an id before none":            {20, 0, hashed, hashless, catalogueTwin{key: "nyaa:42", url: hashed.URL, size: 9, alID: 20}},
			"one id, the lower served URL": {10, 10, same, hashed, catalogueTwin{key: "nyaa:42", url: same.URL, size: 9, alID: 10}},
		} {
			for _, first := range []bool{true, false} {
				set := curation{twins: map[string][]catalogueTwin{}}
				if first {
					set.addTwin(tc.lowerID, &tc.lower)
					set.addTwin(tc.higherID, &tc.higher)
				} else {
					set.addTwin(tc.higherID, &tc.higher)
					set.addTwin(tc.lowerID, &tc.lower)
				}
				if rows := set.twins[series]; len(rows) != 1 || rows[0] != tc.want {
					t.Errorf("%s, sorting one added first %v: rows %+v, want %+v", name, first, rows, tc.want)
				}
			}
		}
	})
	// The same release as hashed with its catalogue fields cleared, as a page
	// URL over the persisted cap leaves them (dropUnservableTwin).
	uncatalogued := hashed
	uncatalogued.URL = "https://nyaa.si/view/42?" + strings.Repeat("a", maxPersistedFieldBytes)
	uncatalogued.dropUnservableTwin()
	elsewhere := hashed
	elsewhere.TwinSeries = "Show Gaiden"
	for name, tc := range map[string]struct {
		owners   map[string][]ownedRelease
		hash     string
		rendered int
	}{
		"a hashed record beside a hashless one":         {map[string][]ownedRelease{"10": {hashless}, "20": {hashed}}, hash, 1},
		"a hash from a record with no catalogue fields": {map[string][]ownedRelease{"10": {hashless}, "20": {uncatalogued}}, hash, 1},
		"a hash from a record under another series":     {map[string][]ownedRelease{"10": {hashless}, "20": {elsewhere}}, hash, 0},
	} {
		set := projectCuration(tc.owners)
		rows := set.twins[series]
		if len(rows) != 1 || rows[0].hash != tc.hash {
			t.Errorf("%s: rows %+v, want one with hash %q", name, rows, tc.hash)
			continue
		}
		rendered := set.catalogueAnswer(series, 2, upstreamNyaa, "", nil)
		if len(rendered) != tc.rendered {
			t.Errorf("%s: %d catalogue twins rendered, want %d", name, len(rendered), tc.rendered)
			continue
		}
		if tc.rendered == 1 {
			it := rendered[0]
			if it.InfoHash != hash || it.Size != 7 || it.InfoURL != entryURL(10) || it.GUID != twinGUID(hashless.URL) || it.Title != hashless.SonarrTitle {
				t.Errorf("%s: rendered %+v, want the lowest id's row with the key's hash", name, it)
			}
		}
		if rendered := set.catalogueAnswer(series, 3, upstreamNyaa, "", nil); len(rendered) != 0 {
			t.Errorf("%s: episode 3 rendered %d catalogue twins, want none (the run is episode 2)", name, len(rendered))
		}
	}
	mirror := ownedRelease{Key: "nyaa:43", Hash: hash, SonarrTitle: "Show S00E03 [G]", NonFilm: true, IsBest: true}
	set := projectCuration(map[string][]ownedRelease{"10": {hashless}, "20": {hashed}, "30": {mirror}})
	if rendered := set.catalogueAnswer(series, 2, upstreamNyaa, "", nil); len(rendered) != 0 {
		t.Errorf("beside the hash's holder under another key: %d catalogue twins rendered, want none", len(rendered))
	}
}

// TestSpecialAnswerFollowsTheLookup: a special search leads with the
// proxied twins whose own special, as their holders agree it, answers the
// request, then the catalogue twins a lookup gives such a special; every
// other result keeps its place. No catalogue row promotes a result, and an
// original is never promoted, whatever its GUID ends in.
func TestSpecialAnswerFollowsTheLookup(t *testing.T) {
	const page = "https://nyaa.si/view/"
	special := func(id, title string, first, last int) ownedRelease {
		return ownedRelease{
			Key: "nyaa:" + id, SonarrTitle: title, TwinSeries: "Show", URL: page + id, Size: 1,
			TwinFirst: first, TwinLast: last, NonFilm: true,
		}
	}
	result := func(id string) item { return item{Title: "[G] Show " + id, GUID: page + id, InfoURL: page + id} }
	hash := strings.Repeat("f", 40)
	plain := ownedRelease{Key: "nyaa:9", NonFilm: true}
	twin := special("1", "Show S00E02 [G]", 2, 2)
	other := twin
	other.TwinSeries = "Other"
	positive := ownedRelease{Key: "nyaa:1", SonarrTitle: "Show S01E02 [G]", NonFilm: true}
	longer := special("1", "Show S00E02 [G]", 2, 3)
	retitled := special("1", "Show S00E02 [H]", 2, 2)
	veto := ownedRelease{Key: "nyaa:1", NonFilm: true}
	hashOnly := twin
	hashOnly.Key, hashOnly.Hash, hashOnly.URL, hashOnly.Size = "", hash, "", 0
	joined := hashOnly
	joined.Key = "nyaa:1"
	sonarrGUID := result("5")
	sonarrGUID.GUID += "#" + twinFragment
	for name, tc := range map[string]struct {
		owners map[string][]ownedRelease
		raw    []item
		query  string
		want   []string
	}{
		"a twin that answers leads": {
			owners: map[string][]ownedRelease{"1": {plain}, "2": {twin}}, raw: []item{result("9"), result("1")},
			query: "q=Show&season=00&ep=2&cat=5070", want: []string{page + "1#sonarr", page + "9"},
		},
		"every special asked for": {
			owners: map[string][]ownedRelease{"1": {plain}, "2": {twin}}, raw: []item{result("9"), result("1")},
			query: "q=Show+00&cat=5070", want: []string{page + "1#sonarr", page + "9"},
		},
		"a twin of another episode keeps its place": {
			owners: map[string][]ownedRelease{"1": {plain}, "2": {twin}}, raw: []item{result("9"), result("1")},
			query: "q=Show&season=00&ep=3&cat=5070", want: []string{page + "9", page + "1#sonarr"},
		},
		"another series' twin keeps its place": {
			owners: map[string][]ownedRelease{"1": {plain}, "2": {other}}, raw: []item{result("9"), result("1")},
			query: "q=Show&season=00&ep=2&cat=5070", want: []string{page + "9", page + "1#sonarr"},
		},
		"a positive-season twin keeps its place": {
			owners: map[string][]ownedRelease{"1": {plain}, "2": {positive}}, raw: []item{result("9"), result("1")},
			query: "q=Show+00&cat=5070", want: []string{page + "9", page + "1#sonarr"},
		},
		"a twin its holders give two specials keeps its place": {
			owners: map[string][]ownedRelease{"1": {plain}, "2": {twin}, "3": {longer}}, raw: []item{result("9"), result("1")},
			query: "q=Show&season=00&ep=2&cat=5070", want: []string{page + "9", page + "1#sonarr"},
		},
		"a hash-only twin beside a vetoed key with no row": {
			owners: map[string][]ownedRelease{"1": {plain}, "2": {veto}, "3": {hashOnly}}, raw: []item{result("9"), {Title: "[G] Show", InfoHash: hash}},
			query: "q=Show&season=00&ep=2&cat=5070", want: []string{hash + "#sonarr", page + "9"},
		},
		"a hash result whose record carries the vetoed key": {
			owners: map[string][]ownedRelease{"1": {plain}, "2": {veto}, "3": {joined}}, raw: []item{result("9"), {Title: "[G] Show", InfoHash: hash}},
			query: "q=Show&season=00&ep=2&cat=5070", want: []string{page + "9", hash},
		},

		"a catalogue twin leads": {
			owners: map[string][]ownedRelease{"1": {plain}, "2": {twin}}, raw: []item{result("9")},
			query: "q=Show&season=00&ep=2&cat=5070", want: []string{page + "1#sonarr", page + "9"},
		},
		"holders naming two twins of one special give no catalogue twin": {
			owners: map[string][]ownedRelease{"1": {plain}, "2": {twin}, "3": {retitled}}, raw: []item{result("9")},
			query: "q=Show&season=00&ep=2&cat=5070", want: []string{page + "9"},
		},
	} {
		t.Run(name, func(t *testing.T) {
			q, err := url.ParseQuery(tc.query)
			if err != nil {
				t.Fatal(err)
			}
			set := projectCuration(tc.owners)
			results, _, _ := markAndDedupe(tc.raw, len(tc.raw), &set, upstreamNyaa, requesterOf(q))
			out, _ := set.answerSpecial(q, upstreamNyaa, "", results)
			got := make([]string, len(out))
			for i := range out {
				got[i] = out[i].GUID
			}
			if !slices.Equal(got, tc.want) {
				t.Errorf("answerSpecial(%s) = %q, want %q", tc.query, got, tc.want)
			}
		})
	}
}

// TestOwnershipOfListsNoEntryWithoutReleases: an entry with no release a
// search can match contributes no owner member, so a pass whose entry lost its
// releases stores none for it.
func TestOwnershipOfListsNoEntryWithoutReleases(t *testing.T) {
	got := ownershipOf([]seadex.Entry{{AniListID: 9}}, noInfo)
	if _, present := got[ownerKey(9)]; present {
		t.Errorf("owners = %v, want no member for entry 9", got)
	}
}
