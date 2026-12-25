package indexer

import (
	"encoding/json"
	"net/url"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/cplieger/seadex-scout/internal/seadex"
)

// TestEveryPassReplacesTheOwners: every pass holds the whole catalogue, so the
// snapshot's owners are the ones it built: an entry an earlier pass listed and
// this one does not is gone, and so is the search match it gave.
func TestEveryPassReplacesTheOwners(t *testing.T) {
	path := filepath.Join(t.TempDir(), "feed.json")
	seedEmptyFeed(t, path)
	w := newTestWriter(path, "", false)
	kept, left := deferralTorrent(), deferralTorrent()
	left.URL = "https://nyaa.si/view/12"
	start := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	both := []seadex.Entry{{AniListID: 1, Torrents: []seadex.Torrent{kept}}, {AniListID: 2, Torrents: []seadex.Torrent{left}}}
	rebuildWith(t, w, testReads, start, both, deferralInfo, QuickPass)
	if owners := readSnapshotFile(t, path).Owners; len(owners) != 2 {
		t.Fatalf("first pass owners = %v, want entries 1 and 2", owners)
	}
	rebuildWith(t, w, testReads, start.Add(time.Hour), both[:1], deferralInfo, QuickPass)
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
			set := projectCuration(ownershipOf(testCheck(t), entries, func(alID int) EntryInfo {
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
			set := projectCuration(ownershipOf(testCheck(t), entries, func(alID int) EntryInfo {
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

// TestProjectCurationKeepsAnUndecidedTwinUnresolved pins the search fold over
// the owners of a special whose twin check did not finish: the release's
// season-0 decision makes one check for all of them, so every owner is
// undecided and the twin unresolved, and once the check finishes every owner
// is approved, though each owner's listing is its own (by its entry's year).
// A decision the owners do not agree on (another run, an owner with none)
// vetoes with no read. Both signals of one release fold the same owners.
func TestProjectCurationKeepsAnUndecidedTwinUnresolved(t *testing.T) {
	const key = "nyaa:42"
	hash := strings.Repeat("a", 40)
	torrent := seadex.Torrent{
		Tracker: "Nyaa", URL: "https://nyaa.si/view/42", InfoHash: hash, ReleaseGroup: "G",
		Files: []seadex.File{{Length: 1, Name: "Minami-ke Special (1080p) [G].mkv"}},
	}
	tests := map[string]struct {
		episodes map[int]int
		owners   []int
		reads    int
		want     titleOutcome
		title    string
	}{
		"beside an owner that agrees":         {episodes: map[int]int{10: 2, 20: 2}, owners: []int{10, 20}, reads: 1, want: titleOK, title: "Minami-ke S00E02 1080p [G]"},
		"beside an owner that agrees, unread": {episodes: map[int]int{10: 2, 20: 2}, owners: []int{10, 20}, reads: 0, want: titleDeferred},
		"its only owner":                      {episodes: map[int]int{20: 2}, owners: []int{20}, reads: 0, want: titleDeferred},
		"beside another candidate":            {episodes: map[int]int{10: 2, 20: 3}, owners: []int{10, 20}, reads: 1, want: titleRefused},
		"beside an owner with none":           {episodes: map[int]int{20: 2}, owners: []int{10, 20}, reads: 0, want: titleRefused},
	}
	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			entries := make([]seadex.Entry, 0, len(tc.owners))
			for _, id := range tc.owners {
				entries = append(entries, seadex.Entry{AniListID: id, Torrents: []seadex.Torrent{torrent}})
			}
			c := newTitleCheck(t.Context(), readBudget{reads: tc.reads, within: time.Hour})
			set := projectCuration(ownershipOf(c, entries, func(alID int) EntryInfo {
				return EntryInfo{Title: "Minami-ke Special", Kind: KindMovie, TvdbID: 4242, TwinEpisodes: []int{tc.episodes[alID]}, SeriesTitle: "Minami-ke", Year: 2000 + alID, SeasonKnown: true}
			}))
			for signal, sig := range map[string]curatedSignal{"byKey": set.byKey[key], "byHash": set.byHash[hash]} {
				if title, got := sig.twin.settle(); got != tc.want || title != tc.title {
					t.Errorf("%s twin = (%q, %v), want (%q, %v)", signal, title, got, tc.title, tc.want)
				}
			}
		})
	}
}

// TestLookupFoldsEveryHolderOfASignal: a search result's verdict folds
// every holder of each identity signal it carries through the twin vote. An
// undecided holder beside an approval of the same title, or a record no check
// of this build decided, leaves the twin unresolved, so Sonarr is offered
// neither item; a different candidate, a holder with no twin or a film holder
// vetoes the twin, and the original then goes to Sonarr only when a holder is
// not a film. A key and a hash one record carries are one release, so a
// result carrying either reaches every holder of both.
func TestLookupFoldsEveryHolderOfASignal(t *testing.T) {
	const (
		page = "https://nyaa.si/view/42"
		twin = "Show S00E02 [G]"
	)
	hash := strings.Repeat("b", 40)
	approved := ownedRelease{Key: "nyaa:42", Hash: hash, SonarrTitle: twin, NonFilm: true, IsBest: true, TitlePolicy: titlePolicyVersion}
	undecided := func(candidate string) ownedRelease {
		r := approved
		r.SonarrTitle, r.TwinUndecided = candidate, true
		return r
	}
	none := approved
	none.SonarrTitle = ""
	film := none
	film.NonFilm = false
	unstamped := approved
	unstamped.TitlePolicy = 0
	unstamped.dropUnapprovedTitles()
	mirror := undecided(twin)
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
		"an approval alone": {holders: []ownedRelease{approved}, hash: hash, want: verdict{twin, true}},
		"undecided beside an approval of the same title": {holders: []ownedRelease{approved, undecided(twin)}, hash: hash, want: verdict{"", false}},
		"undecided beside another candidate":             {holders: []ownedRelease{approved, undecided("Show S00E03 [G]")}, hash: hash, want: verdict{"", true}},
		"undecided beside a holder with no twin":         {holders: []ownedRelease{none, undecided(twin)}, hash: hash, want: verdict{"", true}},
		"a record of another policy beside an approval":  {holders: []ownedRelease{approved, unstamped}, hash: hash, want: verdict{"", false}},
		"two undecided":                           {holders: []ownedRelease{undecided(twin), undecided(twin)}, hash: hash, want: verdict{"", false}},
		"a film beside a holder that is not one":  {holders: []ownedRelease{film, approved}, hash: hash, want: verdict{"", true}},
		"films only":                              {holders: []ownedRelease{film}, hash: hash, want: verdict{"", false}},
		"a hash holder under another key":         {holders: []ownedRelease{approved, mirror}, hash: hash, want: verdict{"", false}},
		"a hash holder a hashless result reaches": {holders: []ownedRelease{approved, mirror}, hash: "", want: verdict{"", false}},
	}
	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			owners := make(map[string][]ownedRelease, len(tc.holders))
			for i := range tc.holders {
				owners[ownerKey(i+1)] = tc.holders[i : i+1]
			}
			set := projectCuration(owners)
			v := set.lookup(upstreamNyaa, tc.hash, page, page)
			if !v.matched || v.sonarrTitle != tc.want.title || v.sonarrOriginal != tc.want.original {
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
		TwinFirst: 2, TwinLast: 2, NonFilm: true, IsBest: true, TitlePolicy: titlePolicyVersion,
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
	mirror := ownedRelease{Key: "nyaa:43", Hash: hash, SonarrTitle: "Show S00E03 [G]", TwinUndecided: true, NonFilm: true, IsBest: true, TitlePolicy: titlePolicyVersion}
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
			TwinFirst: first, TwinLast: last, NonFilm: true, TitlePolicy: titlePolicyVersion,
		}
	}
	result := func(id string) item { return item{Title: "[G] Show " + id, GUID: page + id, InfoURL: page + id} }
	hash := strings.Repeat("f", 40)
	plain := ownedRelease{Key: "nyaa:9", NonFilm: true, TitlePolicy: titlePolicyVersion}
	twin := special("1", "Show S00E02 [G]", 2, 2)
	other := twin
	other.TwinSeries = "Other"
	positive := ownedRelease{Key: "nyaa:1", SonarrTitle: "Show S01E02 [G]", NonFilm: true, TitlePolicy: titlePolicyVersion}
	longer := special("1", "Show S00E02 [G]", 2, 3)
	retitled := special("1", "Show S00E02 [H]", 2, 2)
	veto := ownedRelease{Key: "nyaa:1", NonFilm: true, TitlePolicy: titlePolicyVersion}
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
		"an original under a twin's GUID keeps its place": {
			owners: map[string][]ownedRelease{"1": {plain}, "2": {special("5", "Show S00E02 [G]", 2, 2)}}, raw: []item{result("9"), sonarrGUID},
			query: "q=Show&season=00&ep=2", want: []string{page + "5#sonarr#sonarr", page + "9", page + "5#sonarr"},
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
				got[i] = out[i].guid()
			}
			if !slices.Equal(got, tc.want) {
				t.Errorf("answerSpecial(%s) = %q, want %q", tc.query, got, tc.want)
			}
		})
	}
}

// TestOwnershipCataloguesOnlyWhatTheDecodeKeeps: ownershipOf applies the
// decode's rule (dropUnservableTwin), so the specials a pass installs in
// process are the ones a reload serves: a special whose page URL is over the
// persisted cap keeps its twin title and its special for the proxied search,
// and no catalogue fields.
func TestOwnershipCataloguesOnlyWhatTheDecodeKeeps(t *testing.T) {
	long := twinTorrent()
	long.URL += "?" + strings.Repeat("a", maxPersistedFieldBytes)
	for name, tc := range map[string]struct {
		torrent    seadex.Torrent
		catalogued bool
	}{
		"a page URL within the cap": {torrent: twinTorrent(), catalogued: true},
		"a page URL over the cap":   {torrent: long, catalogued: false},
	} {
		owners := ownershipOf(testCheck(t), []seadex.Entry{{AniListID: 21519, Torrents: []seadex.Torrent{tc.torrent}}}, twinInfo)
		r := owners[ownerKey(21519)]
		if len(r) != 1 {
			t.Fatalf("%s: %d owner records, want 1", name, len(r))
		}
		if got := r[0]; got.SonarrTitle == "" || got.special() != (specialRun{series: seriesQueryKey(twinInfo(0).SeriesTitle), first: 4, last: 4}) ||
			(got.URL != "") != tc.catalogued || got.servableRow() != tc.catalogued {
			t.Errorf("%s: (twin title, special, URL bytes) = (%q, %+v, %d), want a twin title, the special S00E04, catalogued %v",
				name, got.SonarrTitle, got.special(), len(got.URL), tc.catalogued)
		}
	}
}

// TestStampedOwnerRecordShapes: only this build's stamp means what its fields
// say; any other stamp, and none, loads with no swap title, an undecided twin
// and both season vetoes set. The stamps are literal, so moving
// titlePolicyVersion fails here until the rows say what the old stamps mean.
// Stamp 8's twin and swap title were its own listing's, stamp 9's its
// identity's one season-0 decision; stamp 9 also labeled an episode 0 or a
// special beside one episode as a pack, and stamp 10 records both season
// facts, so a stamp-9 record loads as any old stamp does. Stamp 10 labeled a
// pack that starts late as its whole season and read no frame size.
func TestStampedOwnerRecordShapes(t *testing.T) {
	if titlePolicyVersion != 11 {
		t.Fatalf("titlePolicyVersion = %d: record here what a stamp-11 record meant and what the new version means", titlePolicyVersion)
	}
	const (
		page    = "https://nyaa.si/view/42"
		twin    = "Show S00E02 [G]"
		special = `,"sonarr_title":"` + twin + `","twin_series":"Show","twin_first":2,"twin_last":2`
		catalog = special + `,"url":"` + page + `","size":7`
	)
	hash := strings.Repeat("e", 40)
	answers := specialRun{series: seriesQueryKey("Show"), first: 2, last: 2}
	undecided := seasonVeto{count: true, seasons: true}
	tests := map[string]struct {
		fields    string
		title     string
		special   specialRun
		original  bool
		catalogue int
		swap      string
		veto      seasonVeto
	}{
		"dev's unstamped record with a twin":           {fields: catalog, title: "", original: false, catalogue: 0, veto: undecided},
		"stamp 1 with a twin":                          {fields: catalog + `,"title_policy":1`, title: "", original: false, catalogue: 0, veto: undecided},
		"stamp 2 with a twin":                          {fields: catalog + `,"title_policy":2`, title: "", original: false, catalogue: 0, veto: undecided},
		"stamp 3 with a twin":                          {fields: catalog + `,"title_policy":3`, title: "", original: false, catalogue: 0, veto: undecided},
		"stamp 4 with a twin":                          {fields: catalog + `,"title_policy":4`, title: "", original: false, catalogue: 0, veto: undecided},
		"stamp 5 with a twin":                          {fields: catalog + `,"title_policy":5`, title: "", original: false, catalogue: 0, veto: undecided},
		"stamp 6 with a twin":                          {fields: catalog + `,"title_policy":6`, title: "", original: false, catalogue: 0, veto: undecided},
		"stamp 7 with a twin":                          {fields: catalog + `,"title_policy":7`, title: "", original: false, catalogue: 0, veto: undecided},
		"stamp 7 with a swap title":                    {fields: `,"title":"Show S01 [G]","title_policy":7`, title: "", original: false, catalogue: 0, veto: undecided},
		"stamp 8 with a twin":                          {fields: catalog + `,"title_policy":8`, title: "", original: false, catalogue: 0, veto: undecided},
		"stamp 8 with a swap title":                    {fields: `,"title":"Show S01 [G]","title_policy":8`, title: "", original: false, catalogue: 0, veto: undecided},
		"stamp 9 with a twin":                          {fields: catalog + `,"title_policy":9`, title: "", original: false, catalogue: 0, veto: undecided},
		"stamp 9 with a swap title":                    {fields: `,"title":"Show S01 [G]","title_policy":9`, title: "", original: false, catalogue: 0, veto: undecided},
		"stamp 10 with a twin":                         {fields: catalog + `,"title_policy":10`, title: "", original: false, catalogue: 0, veto: undecided},
		"stamp 10 with a swap title":                   {fields: `,"title":"Show S01 [G]","title_policy":10`, title: "", original: false, catalogue: 0, veto: undecided},
		"a record of another policy":                   {fields: catalog + `,"title_policy":12`, title: "", original: false, catalogue: 0, veto: undecided},
		"stamp 11 with a twin":                         {fields: catalog + `,"title_policy":11`, title: twin, special: answers, original: true, catalogue: 1},
		"stamp 11 with a twin and no catalogue fields": {fields: special + `,"title_policy":11`, title: twin, special: answers, original: true, catalogue: 0},
		"stamp 11 with no twin":                        {fields: `,"title_policy":11`, title: "", original: true, catalogue: 0},
		"stamp 5 with a swap title":                    {fields: `,"title":"Show S01 [G]","title_policy":5`, title: "", original: false, catalogue: 0, veto: undecided},
		"stamp 6 with a swap title":                    {fields: `,"title":"Show S01 [G]","title_policy":6`, title: "", original: false, catalogue: 0, veto: undecided},
		"stamp 11 with a swap title":                   {fields: `,"title":"Show S01 [G]","title_policy":11`, title: "", original: true, catalogue: 0, swap: "Show S01 [G]"},
		"stamp 11 with an undecided twin":              {fields: `,"sonarr_title":"` + twin + `","twin_undecided":true,"title_policy":11`, title: "", original: false, catalogue: 0},
		"stamp 11 refuting a season":                   {fields: `,"refutes_season":true,"title_policy":11`, title: "", original: true, catalogue: 0, veto: seasonVeto{count: true}},
		"stamp 11 naming several seasons":              {fields: `,"several_seasons":true,"title_policy":11`, title: "", original: true, catalogue: 0, veto: seasonVeto{seasons: true}},
		"another policy with one season fact":          {fields: `,"refutes_season":true,"title_policy":12`, title: "", original: false, catalogue: 0, veto: undecided},
		"another policy with season facts":             {fields: `,"refutes_season":true,"several_seasons":true,"title_policy":12`, title: "", original: false, catalogue: 0, veto: undecided},
	}
	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			set := projectCuration(ownsBy(1, storedOwner(t, `{"key":"nyaa:42","hash":"`+hash+`","best":true,"non_film":true`+tc.fields+`}`)))
			if v := set.lookup(upstreamNyaa, hash, page, page); !v.matched || v.sonarrTitle != tc.title || v.special != tc.special || v.sonarrOriginal != tc.original ||
				v.title != tc.swap || v.veto != tc.veto {
				t.Errorf("lookup = %+v, want a match with Sonarr title %q, special %+v, the original offered %v, swap title %q and season veto %+v",
					v, tc.title, tc.special, tc.original, tc.swap, tc.veto)
			}
			rows := set.twins[seriesQueryKey("Show")]
			if rendered := set.catalogueAnswer(seriesQueryKey("Show"), 2, upstreamNyaa, "", nil); len(rows) != tc.catalogue || len(rendered) != tc.catalogue {
				t.Errorf("%d catalogue rows, %d rendered, want %d", len(rows), len(rendered), tc.catalogue)
			}
		})
	}
}

// TestARecordBeforeTheSeasonFactsWithholdsAWholeSeason: a stamp-9 record,
// written before the season facts existed, serves no whole-season claim to
// a search until the next pass decides it, even to a requester that is
// offered the original; a title naming one episode is served as before.
func TestARecordBeforeTheSeasonFactsWithholdsAWholeSeason(t *testing.T) {
	hash, page := strings.Repeat("e", 40), "https://nyaa.si/view/42"
	set := projectCuration(ownsBy(1, storedOwner(t, `{"key":"nyaa:42","hash":"`+hash+`","best":true,"non_film":true,"title_policy":9}`)))
	v := set.lookup(upstreamNyaa, hash, page, page)
	original, _ := requesterAny.twinsFor(v.sonarrTitle != "", v.sonarrOriginal)
	if !v.matched || !original {
		t.Fatalf("lookup = %+v, offered the original %v, want a match offered to an unattributed request", v, original)
	}
	res := &searchResult{agreed: v.title, placed: v.special, original: true, veto: v.veto}
	for tracker, want := range map[string]string{
		"Show S01 1080p [G]":     "",
		"Show S01-S02 1080p [G]": "",
		"Show S01E05 1080p [G]":  "Show S01E05 1080p [G]",
	} {
		if got, served := testCheck(t).searchResultTitle(tracker, res, requesterAny); got != want || served != (want != "") {
			t.Errorf("searchResultTitle(%q) = (%q, %v), want (%q, %v)", tracker, got, served, want, want != "")
		}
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
// dual-signal match closed, so the projection allocates it whatever the
// ownership fact holds; it derives the relation from that fact, so the
// relation is never stored.
func TestProjectionAlwaysAllocatesThePairRelation(t *testing.T) {
	set := projectCuration(nil)
	if set.byHash == nil || set.byKey == nil || set.byPair == nil {
		t.Fatalf("projection of an empty ownership fact left a nil map: %+v", set)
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
			got := ownershipOf(testCheck(t), entries, noInfo)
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
			got := ownershipOf(testCheck(t), []seadex.Entry{{AniListID: 9, Torrents: []seadex.Torrent{tc.torrent}}}, noInfo)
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

// TestOwnershipOfListsNoEntryWithoutReleases: an entry with no release a
// search can match contributes no owner member, so a pass whose entry lost its
// releases stores none for it.
func TestOwnershipOfListsNoEntryWithoutReleases(t *testing.T) {
	got := ownershipOf(testCheck(t), []seadex.Entry{{AniListID: 9}}, noInfo)
	if _, present := got[ownerKey(9)]; present {
		t.Errorf("owners = %v, want no member for entry 9", got)
	}
}

// storedOwner is a stored owner record as load gives it.
func storedOwner(t *testing.T, doc string) ownedRelease {
	t.Helper()
	var r ownedRelease
	if err := json.Unmarshal([]byte(doc), &r); err != nil {
		t.Fatal(err)
	}
	r.dropUnapprovedTitles()
	return r
}
