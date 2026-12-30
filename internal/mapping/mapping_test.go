package mapping

import (
	"bytes"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/cplieger/animap/mapread"
	"github.com/cplieger/go/core/slogx/capture"
)

// TestRecord_routes pins the user's rule on the record: a TMDB movie id is a
// Radarr route, a TVDB id a Sonarr route, and both are both.
func TestRecord_routes(t *testing.T) {
	tests := []struct {
		name                  string
		rec                   Record
		radarr, sonarr, route bool
	}{
		{name: "tmdb only", rec: Record{TmdbMovies: []int{4}}, radarr: true, route: true},
		{name: "tvdb only", rec: Record{TvdbID: 100}, sonarr: true, route: true},
		{name: "both", rec: Record{TvdbID: 100, TmdbMovies: []int{4}}, radarr: true, sonarr: true, route: true},
		{name: "neither", rec: Record{AniDBID: 7, SeasonKind: SeasonPresent}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := tt.rec.RadarrRoute(); got != tt.radarr {
				t.Errorf("RadarrRoute() = %v, want %v", got, tt.radarr)
			}
			if got := tt.rec.SonarrRoute(); got != tt.sonarr {
				t.Errorf("SonarrRoute() = %v, want %v", got, tt.sonarr)
			}
			if got := tt.rec.HasRoute(); got != tt.route {
				t.Errorf("HasRoute() = %v, want %v", got, tt.route)
			}
		})
	}
}

// TestRecord_SonarrSpecial pins specials to season 0: a record is a special
// only for a TVDB series it lands on season 0 of, whatever its TMDB link.
func TestRecord_SonarrSpecial(t *testing.T) {
	tests := []struct {
		name string
		rec  Record
		want bool
	}{
		{name: "season 0", rec: Record{TvdbID: 1, SeasonKind: SeasonPresent}, want: true},
		{name: "a film in season 0", rec: Record{TvdbID: 1, TmdbMovies: []int{4}, SeasonKind: SeasonPresent}, want: true},
		{name: "a positive season", rec: Record{TvdbID: 1, SeasonKind: SeasonPresent, SeasonTvdb: 2}},
		{name: "the whole series", rec: Record{TvdbID: 1, SeasonKind: SeasonAbsent}},
		{name: "unknown season", rec: Record{TvdbID: 1}},
		{name: "no series", rec: Record{TmdbMovies: []int{4}, SeasonKind: SeasonPresent}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := tt.rec.SonarrSpecial(); got != tt.want {
				t.Errorf("SonarrSpecial() = %v, want %v", got, tt.want)
			}
		})
	}
}

// TestRecord_HasMappedSeason pins the season predicate to a POSITIVE
// season. Season 0 is what an unmapped record and a mapping-typed special both
// carry, so admitting it would relabel a pack's season half to S00 on the
// strength of a season the upstream never stated, and would count every
// seasonless record toward the season-scoped population.
func TestRecord_HasMappedSeason(t *testing.T) {
	tests := map[int]bool{-1: false, 0: false, 1: true, 12: true}
	for season, want := range tests {
		if got := (&Record{SeasonTvdb: season}).HasMappedSeason(); got != want {
			t.Errorf("Record{SeasonTvdb: %d}.HasMappedSeason() = %v, want %v", season, got, want)
		}
	}
}

// TestRecord_SeasonPresence pins the three-valued season kind: the ZERO value
// reads unknown rather than absent (the one state a Record persisted before the
// field existed can carry, and reading it as absent would strand every
// mapped-zero special served from the persisted cache), an unrecognized
// string reads unknown too rather than failing the record, and the two named
// spellings survive.
func TestRecord_SeasonPresence(t *testing.T) {
	tests := map[SeasonKind]SeasonKind{
		"":            seasonUnknown,
		SeasonPresent: SeasonPresent,
		SeasonAbsent:  SeasonAbsent,
		"mapped":      seasonUnknown,
		"PRESENT":     seasonUnknown,
	}
	for stored, want := range tests {
		if got := (&Record{SeasonKind: stored}).SeasonPresence(); got != want {
			t.Errorf("Record{SeasonKind: %q}.SeasonPresence() = %q, want %q", stored, got, want)
		}
	}
}

// TestNewIndex_canonicalizesSeasonKind pins the kind's normalization at the
// INDEX boundary, which is what lets the scope dispatch read the field directly:
// NewIndex canonicalizes every record on both the animap and the persisted-cache
// path, so an unrecognized string can never reach a consumer as a fourth state,
// while a record's real kind round-trips untouched.
func TestNewIndex_canonicalizesSeasonKind(t *testing.T) {
	idx := NewIndex(Source{Records: []Record{
		{AniListID: 1, TvdbID: 100, SeasonKind: "mapped-positive", SeasonTvdb: 2},
		{AniListID: 2, TvdbID: 200, SeasonKind: SeasonPresent},
		{AniListID: 3, TvdbID: 300, SeasonKind: SeasonAbsent},
		{AniListID: 4, TvdbID: 400},
	}})
	want := map[int]SeasonKind{1: seasonUnknown, 2: SeasonPresent, 3: SeasonAbsent, 4: seasonUnknown}
	for id, kind := range want {
		rec, ok := idx.Lookup(id)
		if !ok {
			t.Fatalf("Lookup(%d) missing", id)
		}
		if rec.SeasonKind != kind {
			t.Errorf("Lookup(%d).SeasonKind = %q, want %q", id, rec.SeasonKind, kind)
		}
	}
	// The garbage kind normalizes without touching the season NUMBER: the pair
	// (unknown, positive season) is legitimate and takes the union arm.
	if rec, _ := idx.Lookup(1); rec.SeasonTvdb != 2 {
		t.Errorf("Lookup(1).SeasonTvdb = %d, want 2 (normalizing the kind must not clamp the season)", rec.SeasonTvdb)
	}
}

// TestRecord_seasonKindRoundTrips pins the persisted json key: it is additive
// and omitempty, so an unknown kind writes nothing while the two named spellings
// survive a Cache write and read.
func TestRecord_seasonKindRoundTrips(t *testing.T) {
	for _, kind := range []SeasonKind{seasonUnknown, SeasonPresent, SeasonAbsent} {
		encoded, err := json.Marshal(Record{AniListID: 7, SeasonKind: kind})
		if err != nil {
			t.Fatalf("Marshal(%q) error: %v", kind, err)
		}
		if kind == seasonUnknown && strings.Contains(string(encoded), "season_kind") {
			t.Errorf("Marshal(unknown) = %s, want no season_kind key (omitempty)", encoded)
		}
		var back Record
		if err := json.Unmarshal(encoded, &back); err != nil {
			t.Fatalf("Unmarshal(%s) error: %v", encoded, err)
		}
		if back.SeasonKind != kind {
			t.Errorf("round trip of %q = %q", kind, back.SeasonKind)
		}
	}
}

func TestIndex_nilSafe(t *testing.T) {
	var idx *Index
	if _, ok := idx.Lookup(1); ok {
		t.Error("nil Index Lookup returned ok=true")
	}
	if idx.Len() != 0 {
		t.Error("nil Index Len != 0")
	}
	called := false
	idx.ForEachRecord(func(Record) { called = true })
	if called {
		t.Error("nil Index ForEachRecord invoked fn")
	}
	if _, ok := idx.MappingFor(&Record{AniDBID: 1}); ok {
		t.Error("nil Index MappingFor returned ok=true")
	}
}

// TestIndex_MappingFor pins the AniDB join: a record with
// no AniDB id never joins (0 is absent, not a key), an id the map lacks is
// false, a known id returns the stored value, and the served map is the one
// handed to the index rather than anything derived from Record.
func TestIndex_MappingFor(t *testing.T) {
	want := Mapping{Specials: []int{8}, SpecialsTvdb: 79151, SpecialsEpisodes: 1, Seasons: []SeasonRange{{Season: 1, First: 1, Last: 13}}, SeasonsTvdb: 79151}
	idx := NewIndex(Source{
		Records:  []Record{{AniListID: 1, AniDBID: 12276, TvdbID: 79151}, {AniListID: 2, AniDBID: 999}, {AniListID: 3}},
		Mappings: map[int]Mapping{12276: want, 0: {Seasons: []SeasonRange{{Season: 9, First: 1, Last: 1}}}},
	})
	tests := []struct {
		name    string
		rec     *Record
		want    Mapping
		wantHit bool
	}{
		{name: "nil_record", rec: nil},
		{name: "no_anidb_id_never_joins_the_zero_key", rec: &Record{AniListID: 3}},
		{name: "id_the_map_lacks", rec: &Record{AniListID: 2, AniDBID: 999}},
		{name: "known_id", rec: &Record{AniListID: 1, AniDBID: 12276, TvdbID: 79151}, want: want, wantHit: true},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got, ok := idx.MappingFor(tc.rec)
			if ok != tc.wantHit {
				t.Fatalf("MappingFor(%+v) ok = %v, want %v", tc.rec, ok, tc.wantHit)
			}
			if !sameMapping(got, tc.want) {
				t.Errorf("MappingFor(%+v) = %+v, want %+v", tc.rec, got, tc.want)
			}
		})
	}
	if _, ok := NewIndex(Source{Records: []Record{{AniListID: 1, AniDBID: 12276}}}).MappingFor(&Record{AniDBID: 12276}); ok {
		t.Error("NewIndex (no facts) MappingFor returned ok=true, want false")
	}
}

func TestIndex_MappingForKeepsThePlacementOnItsSeries(t *testing.T) {
	idx := NewIndex(Source{Mappings: map[int]Mapping{
		70: {Specials: []int{9}, SpecialsTvdb: 500, SpecialsEpisodes: 1},
		71: {Specials: []int{3}, SpecialsTvdb: 500, SpecialsEpisodes: 1},
	}})
	for _, tc := range []struct {
		rec          Record
		wantSpecials []int
		wantCount    int
		wantHit      bool
	}{
		{rec: Record{AniDBID: 70, TvdbID: 500}, wantSpecials: []int{9}, wantCount: 1, wantHit: true},
		{rec: Record{AniDBID: 70, TvdbID: 600}},
		{rec: Record{AniDBID: 71, TvdbID: 600}},
	} {
		got, ok := idx.MappingFor(&tc.rec)
		if ok != tc.wantHit || !slices.Equal(got.Specials, tc.wantSpecials) || got.SpecialsEpisodes != tc.wantCount ||
			(!tc.wantHit && got.SpecialsTvdb != 0) {
			t.Errorf("MappingFor(anidb %d, tvdb %d) = %+v, %v, want specials %v (count %d), %v",
				tc.rec.AniDBID, tc.rec.TvdbID, got, ok, tc.wantSpecials, tc.wantCount, tc.wantHit)
		}
	}
}

// TestIndex_MappingForKeepsSeasonRangesOnTheirSeries pins that season
// ranges reach a record only on the series they number, through either
// join key, whether or not an upstream record is the whole anime.
func TestIndex_MappingForKeepsSeasonRangesOnTheirSeries(t *testing.T) {
	ranges := []SeasonRange{{Season: 2, First: 1, Last: 12}}
	idx := NewIndex(Source{
		Records:         []Record{{AniListID: 1, AniDBID: 80, TvdbID: 500}},
		Mappings:        map[int]Mapping{80: {Seasons: ranges, SeasonsTvdb: 500}, 82: {Seasons: ranges, SeasonsTvdb: 500}},
		AniListMappings: map[int]Mapping{7: {Seasons: ranges, SeasonsTvdb: 500}},
	})
	for _, tc := range []struct {
		name string
		want []SeasonRange
		rec  Record
	}{
		{name: "its record's series", rec: Record{AniListID: 1, AniDBID: 80, TvdbID: 500}, want: ranges},
		{name: "an override moving the record", rec: Record{AniListID: 1, AniDBID: 80, TvdbID: 600}},
		{name: "an anime no record is the whole of, on its series", rec: Record{AniListID: 9, AniDBID: 82, TvdbID: 500}, want: ranges},
		{name: "an anime no record is the whole of, on another series", rec: Record{AniListID: 9, AniDBID: 82, TvdbID: 600}},
		{name: "an AniList-keyed entry on its series", rec: Record{AniListID: 7, TvdbID: 500}, want: ranges},
		{name: "an AniList-keyed entry on another series", rec: Record{AniListID: 7, TvdbID: 600}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, ok := idx.MappingFor(&tc.rec)
			wantSeries := 0
			if tc.want != nil {
				wantSeries = 500
			}
			if !slices.Equal(got.Seasons, tc.want) || got.SeasonsTvdb != wantSeries || ok != (tc.want != nil) {
				t.Errorf("MappingFor(%+v) = %+v ok=%v, want seasons %+v on %d", tc.rec, got, ok, tc.want, wantSeries)
			}
		})
	}
}

// TestIndex_MappingForJoinsARecordWithoutAniDBOnItsAniListID pins the second
// join: a record with no AniDB id reads the facts kept under its AniList id,
// and a record with an AniDB id never does, whatever its AniList id.
func TestIndex_MappingForJoinsARecordWithoutAniDBOnItsAniListID(t *testing.T) {
	link := Mapping{Specials: []int{8}, SpecialsTvdb: 303073, SpecialsEpisodes: 1}
	idx := NewIndex(Source{Records: []Record{{AniListID: 21777}}, AniListMappings: map[int]Mapping{21777: link}})
	if got, ok := idx.MappingFor(&Record{AniListID: 21777, TvdbID: 303073}); !ok || !sameMapping(got, link) {
		t.Errorf("MappingFor(no AniDB id, AniList 21777) = %+v ok=%v, want %+v", got, ok, link)
	}
	if got, ok := idx.MappingFor(&Record{AniListID: 21777, AniDBID: 5, TvdbID: 303073}); ok {
		t.Errorf("MappingFor(AniDB 5, AniList 21777) = %+v ok=true, want the AniDB join only", got)
	}
}

// MappingFor keeps a record's positive-season episodes only on the series
// and season they number: an override moving the record drops them.
func TestIndex_MappingForDropsEpisodesOfAnotherSeriesOrSeason(t *testing.T) {
	facts := Mapping{Episodes: []int{1}, EpisodesTvdb: 82099, EpisodesSeason: 1}
	idx := NewIndex(Source{AniListMappings: map[int]Mapping{2593: facts}, Mappings: map[int]Mapping{4932: facts}})
	for _, tc := range []struct {
		rec  Record
		name string
		want []int
	}{
		{Record{AniListID: 2593, TvdbID: 82099, SeasonTvdb: 1}, "its own season, AniList join", []int{1}},
		{Record{AniListID: 1, AniDBID: 4932, TvdbID: 82099, SeasonTvdb: 1}, "its own season, AniDB join", []int{1}},
		{Record{AniListID: 2593, TvdbID: 82099, SeasonTvdb: 2}, "another season", nil},
		{Record{AniListID: 2593, TvdbID: 5, SeasonTvdb: 1}, "another series", nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, ok := idx.MappingFor(&tc.rec)
			if !slices.Equal(got.Episodes, tc.want) || ok != (tc.want != nil) {
				t.Errorf("MappingFor(%+v) = %+v ok=%v, want episodes %v", tc.rec, got, ok, tc.want)
			}
			if tc.want == nil && (got.EpisodesTvdb != 0 || got.EpisodesSeason != 0) {
				t.Errorf("MappingFor(%+v) kept the dropped episodes' series and season: %+v", tc.rec, got)
			}
		})
	}
}

// TestLoader_Load_overrideAniDBIDJoinsThatAnime pins the override rule: an
// override that names an anidb_id joins the facts of that anime, one no
// AniList entry names included, so the operator supplies the key and never
// the facts.
func TestLoader_Load_overrideAniDBIDJoinsThatAnime(t *testing.T) {
	doc := document([]mapread.Anime{
		{AniDBID: 42, Type: "TV", TVDBID: 100, Last: mapread.Last{Regular: 1}},
		{AniDBID: 12276, Type: "MOVIE", TVDBID: 100, Last: mapread.Last{Regular: 1}, Episodes: []mapread.Run{regular(1, 1, targets(at(0, 8)))}},
	}, []mapread.Entry{{AniListID: 42, Type: "TV", Parts: []mapread.Part{{AniDBID: 42, Kind: mapread.Regular}}}})
	rel := newRelease(t, testTag, encode(t, doc))
	_, idx, err := rel.loader().Load(t.Context(), nil, []Record{{AniListID: 42, TmdbMovies: []int{7}, TvdbID: 100, AniDBID: 12276}})
	if err != nil {
		t.Fatalf("Load error: %v", err)
	}
	rec, ok := idx.Lookup(42)
	if !ok || rec.AniDBID != 12276 || !rec.RadarrRoute() {
		t.Fatalf("Lookup(42) = %+v ok=%v, want the override record carrying anidb_id 12276", rec, ok)
	}
	if m, ok := idx.MappingFor(&rec); !ok || !slices.Equal(m.Specials, []int{8}) || m.SpecialsEpisodes != 1 {
		t.Errorf("MappingFor(override) = %+v ok=%v, want the anime's S00E08", m, ok)
	}
}

// TestLoader_Load_overrideReplacesAnAniListKeyedRecordsFacts pins that the
// facts a record with no AniDB id carries under its AniList id go with the
// record an override replaces: the override reaches facts only through an
// anidb_id it names, exactly as for every other record.
func TestLoader_Load_overrideReplacesAnAniListKeyedRecordsFacts(t *testing.T) {
	doc := document([]mapread.Anime{
		{AniDBID: 2, Type: "TV", TVDBID: 200, Last: mapread.Last{Regular: 1}},
		{
			AniDBID: 11500, Type: "TV", TVDBID: 303073, Last: mapread.Last{Regular: 1, Special: 1},
			Episodes: []mapread.Run{{Kind: mapread.Special, Start: 1, End: 1, TVDB: targets(at(0, 8))}},
		},
	}, []mapread.Entry{
		{AniListID: 2, Type: "TV", Parts: []mapread.Part{{AniDBID: 2, Kind: mapread.Regular}}},
		{AniListID: 21777, Type: "SPECIAL", Parts: []mapread.Part{{AniDBID: 11500, Kind: mapread.Special, Start: 1, End: 1}}},
	})
	rel := newRelease(t, testTag, encode(t, doc))
	cache, idx, err := rel.loader().Load(t.Context(), nil, nil)
	if err != nil {
		t.Fatalf("Load error: %v", err)
	}
	rec, _ := idx.Lookup(21777)
	if m, ok := idx.MappingFor(&rec); !ok || !slices.Equal(m.Specials, []int{8}) {
		t.Fatalf("MappingFor(21777) = %+v ok=%v, want the link's own S00E08", m, ok)
	}

	override := Record{AniListID: 21777, TvdbID: 303073, SeasonKind: SeasonPresent}
	cache.FetchedAt = time.Now()
	_, idx, err = unused(WithRefresh(time.Hour)).Load(t.Context(), &cache, []Record{override})
	if err != nil {
		t.Fatalf("Load(with override) error: %v", err)
	}
	rec, _ = idx.Lookup(21777)
	if m, ok := idx.MappingFor(&rec); ok {
		t.Errorf("MappingFor(overridden 21777) = %+v ok=true, want no facts: the override names no anidb_id", m)
	}
	if len(cache.AniListMappings) != 1 {
		t.Errorf("the override deleted %d persisted AniList-keyed facts, want the cache left intact", 1-len(cache.AniListMappings))
	}
}

func TestIndex_ForEachRecordAndNewIndex(t *testing.T) {
	idx := NewIndex(Source{Records: []Record{{AniListID: 1}, {AniListID: 2}}})
	var got []int
	idx.ForEachRecord(func(r Record) { got = append(got, r.AniListID) })
	slices.Sort(got)
	if !slices.Equal(got, []int{1, 2}) {
		t.Errorf("ForEachRecord visited %v, want [1 2]", got)
	}
}

// TestNewIndex_ignoresZeroAndKeepsLastDuplicate pins the public NewIndex
// contract consumers rely on: non-positive AniList IDs are omitted
// (unkeyable; real AniList IDs are positive) and the last duplicate wins, so
// upstream ordering cannot silently retain a stale record.
func TestNewIndex_ignoresZeroAndKeepsLastDuplicate(t *testing.T) {
	idx := NewIndex(Source{Records: []Record{
		{AniListID: 0, TvdbID: 99},
		{AniListID: -7, TvdbID: 77},
		{AniListID: 42, TvdbID: 100},
		{AniListID: 42, TvdbID: 200},
	}})

	if got := idx.Len(); got != 1 {
		t.Errorf("NewIndex length = %d, want 1", got)
	}
	got, ok := idx.Lookup(42)
	if !ok {
		t.Fatal("NewIndex lookup 42 missing")
	}
	if got.TvdbID != 200 {
		t.Errorf("NewIndex duplicate TVDB ID = %d, want last value 200", got.TvdbID)
	}
	if _, ok := idx.Lookup(0); ok {
		t.Error("NewIndex retained zero AniList ID")
	}
	if _, ok := idx.Lookup(-7); ok {
		t.Error("NewIndex retained negative AniList ID")
	}
}

// TestIndex_SiblingSeasons pins the per-tvdb summary the whole-series aggregate
// consumes. "A SIBLING maps this season" has to be exact rather than "any record
// maps it", which is why the accumulator counts holders: a record must not report
// its OWN season back when it is that season's only holder, but must when a
// cour-split sibling shares it (Fire Force season 3 spans two AniList entries in
// one TVDB season).
func TestIndex_SiblingSeasons(t *testing.T) {
	idx := NewIndex(Source{Records: []Record{
		// Gintama's shape: one seasonless entry plus season-scoped siblings.
		{AniListID: 918, TvdbID: 79895, SeasonKind: SeasonAbsent},
		{AniListID: 100, TvdbID: 79895, SeasonKind: SeasonPresent, SeasonTvdb: 5},
		{AniListID: 101, TvdbID: 79895, SeasonKind: SeasonPresent, SeasonTvdb: 6},
		// A cour split: two entries on one season.
		{AniListID: 200, TvdbID: 12345, SeasonKind: SeasonPresent, SeasonTvdb: 3},
		{AniListID: 201, TvdbID: 12345, SeasonKind: SeasonPresent, SeasonTvdb: 3},
		// A sole holder of its season, on its own tvdb id.
		{AniListID: 300, TvdbID: 6789, SeasonKind: SeasonPresent, SeasonTvdb: 1},
		// No tvdb id at all.
		{AniListID: 400, TmdbMovies: []int{7}},
		// Season-scoped records that carry no tvdb id: they share no series.
		{AniListID: 500, SeasonKind: SeasonPresent, SeasonTvdb: 1},
		{AniListID: 501, SeasonKind: SeasonPresent, SeasonTvdb: 2},
	}})
	tests := []struct {
		name string
		id   int
		want []int
	}{
		{name: "a seasonless record reports every sibling season", id: 918, want: []int{5, 6}},
		{name: "a season-scoped record does not report its own sole season", id: 100, want: []int{6}},
		{name: "a cour-split record DOES report its shared season", id: 200, want: []int{3}},
		{name: "a sole holder on its own tvdb id reports nothing", id: 300},
		{name: "a record with no tvdb id reports nil", id: 400},
		{name: "a season-scoped record with no tvdb id reports nil beside others like it", id: 500},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			rec, ok := idx.Lookup(tt.id)
			if !ok {
				t.Fatalf("Lookup(%d) missing", tt.id)
			}
			if got := idx.SiblingSeasons(&rec); !slices.Equal(got, tt.want) {
				t.Errorf("SiblingSeasons(%d) = %v, want %v", tt.id, got, tt.want)
			}
		})
	}
	var nilIndex *Index
	if got := nilIndex.SiblingSeasons(&Record{TvdbID: 1}); got != nil {
		t.Errorf("nil index SiblingSeasons = %v, want nil", got)
	}
}

// TestNewIndexCanonicalizesRecords pins the boundary that OWNS the id-usability
// rule: the accessors do not filter on read, so a record reaching NewIndex
// through plain encoding/json - the persisted-cache and stale-on-error paths -
// must be canonicalized on insertion, which is what
// makes the route predicates' presence check sound.
func TestNewIndexCanonicalizesRecords(t *testing.T) {
	idx := NewIndex(Source{Records: []Record{{
		AniListID:  7,
		TvdbID:     -3,
		SeasonTvdb: -1,
		TmdbMovies: []int{0, -1, 42},
	}}})
	rec, ok := idx.Lookup(7)
	if !ok {
		t.Fatal("Lookup(7) = not found, want the indexed record")
	}
	if !slices.Equal(rec.TmdbMovies, []int{42}) {
		t.Errorf("TmdbMovies = %v, want [42] (canonicalized on insertion)", rec.TmdbMovies)
	}
	if rec.TvdbID != 0 || rec.SeasonTvdb != 0 {
		t.Errorf("TvdbID/SeasonTvdb = %d/%d, want 0/0 (canonicalized on insertion)", rec.TvdbID, rec.SeasonTvdb)
	}
	if !rec.RadarrRoute() || rec.SonarrRoute() {
		t.Errorf("routes = Radarr %v, Sonarr %v, want Radarr only over the canonical record", rec.RadarrRoute(), rec.SonarrRoute())
	}
}

// TestLoader_refreshCache_refusedTagUnchanged pins the refused tag's two
// readings: a tag the current reader refused is not downloaded again and
// keeps its reason, and a tag whose fetch failed is fetched again.
func TestLoader_refreshCache_refusedTagUnchanged(t *testing.T) {
	t.Run("a mapread refusal", func(t *testing.T) {
		rel := newRelease(t, testTag, nil)
		prev := staleCache("v2026.10.16")
		prev.RefusedTag, prev.RefusedReason, prev.RefusedBy = testTag, "refresh checksum mismatch", rel.loader().reader()
		next, err := rel.loader().refreshCache(t.Context(), prev)
		if stale, ok := errors.AsType[*StaleMapError](err); !ok || !attrsContain(stale.LogAttrs(), "stale_reason", "refresh checksum mismatch") {
			t.Errorf("refresh error = %v, want stale_reason \"refresh checksum mismatch\"", err)
		}
		if rel.downloads() != 0 || next.RefusedTag != testTag || next.RefusedReason != prev.RefusedReason {
			t.Errorf("downloads %d, refused %q (%q), want none and the refusal kept", rel.downloads(), next.RefusedTag, next.RefusedReason)
		}
	})
	t.Run("a failed fetch", func(t *testing.T) {
		rel := newRelease(t, testTag, entriesBody(t, seriesEntries(4)...))
		prev := staleCache("v2026.10.16")
		prev.RefusedTag, prev.RefusedReason = testTag, reasonFetchFailed
		next, err := rel.loader().refreshCache(t.Context(), prev)
		if err != nil || next.Tag != testTag || next.RefusedTag != "" {
			t.Errorf("refresh = tag %q, refused %q, %v, want %q loaded", next.Tag, next.RefusedTag, err, testTag)
		}
	})
}

// approachingSizeCapMessage is the fixed WARN message a refresh emits before
// the download size cap becomes a hard refusal. The class is the message and
// the facts ride as structured fields, so the test pins it verbatim.
const approachingSizeCapMessage = "mapping: animap body approaching the download size cap; " +
	"a body past it refuses every refresh and freezes the map stale"

// TestRefresh_approachingDownloadSizeCapWarns pins the operator's only
// advance notice before maxMapBytes becomes a permanent refusal: a release
// whose body reaches the threshold warns once (the shared guard is
// inclusive); one byte below it stays silent.
func TestRefresh_approachingDownloadSizeCapWarns(t *testing.T) {
	// The threshold is hardcoded rather than recomputed from the shared fraction:
	// a fixture derived from the expression under test moves with it.
	// 26843544 is maxMapBytes/10*8 (32 MiB), truncated down.
	const warnThresholdBytes = 26_843_544
	doc := entriesBody(t, seriesEntries(1)...)
	padded := func(total int) []byte {
		return append(doc, bytes.Repeat([]byte(" "), total-len(doc))...)
	}
	for name, tc := range map[string]struct {
		total int
		warns int
	}{
		"at the threshold":  {total: warnThresholdBytes, warns: 1},
		"one byte below it": {total: warnThresholdBytes - 1},
	} {
		t.Run(name, func(t *testing.T) {
			rel := newRelease(t, testTag, padded(tc.total))
			logger, rec := capture.New()
			next, err := NewLoader(rel.srv.Client(), rel.source(), WithLogger(logger)).refreshCache(t.Context(), staleCache(""))
			if err != nil || next.Tag != testTag {
				t.Fatalf("refresh = %+v, %v, want the padded release accepted", next, err)
			}
			if n := rec.CountLevel(slog.LevelWarn, approachingSizeCapMessage); n != tc.warns {
				t.Fatalf("%d bytes warned %d times at WARN, want %d: %v", tc.total, n, tc.warns, rec.Messages())
			}
			if tc.warns > 0 && (!rec.HasAttr(approachingSizeCapMessage, "bytes", strconv.Itoa(tc.total)) ||
				!rec.HasAttr(approachingSizeCapMessage, "cap", strconv.Itoa(maxMapBytes))) {
				t.Errorf("approaching-cap log = %v, want bytes=%d and cap=%d", rec.Messages(), tc.total, maxMapBytes)
			}
		})
	}
}

// approachingProjectionCapMessage is the fixed WARN message a refresh emits
// before the projection budget becomes a hard refusal.
const approachingProjectionCapMessage = "mapping: animap anime episodes approaching the projection cap; " +
	"a document past it refuses every refresh and freezes the map stale"

// TestRefresh_approachingProjectionCapWarns pins the advance notice before
// maxAnimeEpisodes refuses every refresh: a document whose anime on TVDB
// place the threshold's regular episodes warns once; one fewer stays silent.
func TestRefresh_approachingProjectionCapWarns(t *testing.T) {
	// 1677720 is maxAnimeEpisodes/10*8 (2^21), truncated down.
	const warnThreshold = 1_677_720
	for name, tc := range map[string]struct {
		episodes int
		warns    int
	}{
		"at the threshold":     {episodes: warnThreshold, warns: 1},
		"one episode below it": {episodes: warnThreshold - 1},
	} {
		t.Run(name, func(t *testing.T) {
			anime := []mapread.Anime{{AniDBID: 1, Type: "TV", TVDBID: 1, Last: mapread.Last{Regular: 1}, Episodes: []mapread.Run{regular(1, 1, targets(at(1, 1)))}}}
			for aid, left := 2, tc.episodes-1; left > 0; aid++ {
				n := min(left, 1<<20)
				anime = append(anime, mapread.Anime{AniDBID: aid, Type: "TV", TVDBID: aid, Last: mapread.Last{Regular: n}})
				left -= n
			}
			doc := document(anime, []mapread.Entry{{AniListID: 1, Type: "TV", Parts: []mapread.Part{{AniDBID: 1, Kind: mapread.Regular}}}})
			logger, rec := capture.New()
			rel := newRelease(t, testTag, encode(t, doc))
			next, err := NewLoader(rel.srv.Client(), rel.source(), WithLogger(logger)).refreshCache(t.Context(), staleCache(""))
			if err != nil || next.Tag != testTag {
				t.Fatalf("refresh = %+v, %v, want the document accepted", next, err)
			}
			if n := rec.CountLevel(slog.LevelWarn, approachingProjectionCapMessage); n != tc.warns {
				t.Fatalf("%d episodes warned %d times at WARN, want %d: %v", tc.episodes, n, tc.warns, rec.Messages())
			}
			if tc.warns > 0 && (!rec.HasAttr(approachingProjectionCapMessage, "episodes", strconv.Itoa(tc.episodes)) ||
				!rec.HasAttr(approachingProjectionCapMessage, "cap", strconv.Itoa(maxAnimeEpisodes))) {
				t.Errorf("approaching-cap log = %v, want episodes=%d and cap=%d", rec.Messages(), tc.episodes, maxAnimeEpisodes)
			}
		})
	}
}

// keptCache is a usable cache of four Sonarr-routed records and one Radarr
// route, fetched two hours ago from v2026.10.16.
func keptCache() *Cache {
	prev := staleCache("v2026.10.16")
	prev.Records = []Record{
		{AniListID: 1, TvdbID: 100},
		{AniListID: 2, TvdbID: 200},
		{AniListID: 3, TvdbID: 300},
		{AniListID: 4, TvdbID: 400},
		{AniListID: 5, TmdbMovies: []int{50}},
	}
	return prev
}

// TestLoader_refreshCache_followsTheVerifiedRelease pins that seadex-scout
// runs no check of its own on a release mapread verified: one that drops
// most Sonarr routes, or every record of one kind, replaces the cache.
func TestLoader_refreshCache_followsTheVerifiedRelease(t *testing.T) {
	tests := map[string][]byte{
		"under half the Sonarr routes": entriesBody(t, entry{AniList: 9, Type: "TV", TVDB: 900, Lands: targets(at(1, 1))}, entry{AniList: 5, Type: "MOVIE", Movies: []int{50}}),
		"no Radarr route":              entriesBody(t, seriesEntries(4)...),
	}
	for name, body := range tests {
		t.Run(name, func(t *testing.T) {
			rel := newRelease(t, testTag, body)
			next, err := rel.loader().refreshCache(t.Context(), keptCache())
			if err != nil {
				t.Fatalf("refresh error = %v, want the verified release loaded", err)
			}
			if next.Tag != testTag || next.RefusedTag != "" || next.RefusedReason != "" {
				t.Errorf("cache tag %q, refused %q (%q), want %q and no refusal", next.Tag, next.RefusedTag, next.RefusedReason, testTag)
			}
		})
	}
}

// TestLoader_refreshCache_keepsTheMapOnARefusalOrAFetchError pins the one
// degrade arm: the kept map serves under a *StaleMapError naming the reason,
// and the cache records a refused tag with that reason, and nothing for a
// fetch error.
func TestLoader_refreshCache_keepsTheMapOnARefusalOrAFetchError(t *testing.T) {
	tests := []struct {
		serve      func(r *release)
		name       string
		reason     string
		refusedTag string
	}{
		{
			name: "a mapread refusal", reason: "refresh checksum mismatch", refusedTag: testTag,
			serve: func(r *release) { r.sidecar = []byte(strings.Repeat("0", 64) + "  animap.json\n") },
		},
		{
			name: "a fetch error", reason: "refresh failed",
			serve: func(r *release) {
				r.asset = func(w http.ResponseWriter, req *http.Request) bool {
					if !strings.Contains(req.URL.Path, "/releases/download/") {
						return false
					}
					w.WriteHeader(http.StatusTooManyRequests)
					return true
				}
			},
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			rel := newRelease(t, testTag, entriesBody(t, seriesEntries(4)...))
			rel.edit(tc.serve)
			prev := keptCache()
			next, err := rel.loader().refreshCache(t.Context(), prev)
			stale, ok := errors.AsType[*StaleMapError](err)
			if !ok {
				t.Fatalf("refresh error = %v, want a *StaleMapError", err)
			}
			if got := stale.LogAttrs(); !slices.Contains(got, any(tc.reason)) {
				t.Errorf("stale attrs = %v, want the reason %q", got, tc.reason)
			}
			if next.Tag != prev.Tag || len(next.Records) != len(prev.Records) || !next.FetchedAt.Equal(prev.FetchedAt) {
				t.Errorf("cache = %d records on %q fetched %v, want the kept map unchanged", len(next.Records), next.Tag, next.FetchedAt)
			}
			if next.RefusedTag != tc.refusedTag || (tc.refusedTag != "" && next.RefusedReason != tc.reason) {
				t.Errorf("refused %q (%q), want %q (%q)", next.RefusedTag, next.RefusedReason, tc.refusedTag, tc.reason)
			}
		})
	}
}

// fourSeries is a usable cache of four series records from tag
// v2026.10.16.
func fourSeries() *Cache {
	prev := staleCache("v2026.10.16")
	prev.Records = []Record{
		{AniListID: 1, TvdbID: 100},
		{AniListID: 2, TvdbID: 200},
		{AniListID: 3, TvdbID: 300},
		{AniListID: 4, TvdbID: 400},
	}
	return prev
}

// TestLoader_refreshCache_refusalsKeepTheCache pins every mapread refusal:
// each is asked once, never retried, keeps the cache unchanged, names its
// stale_reason, and, once a tag was resolved, records it with that reason.
func TestLoader_refreshCache_refusalsKeepTheCache(t *testing.T) {
	good := entriesBody(t, seriesEntries(4)...)
	tests := []struct {
		serve      func(r *release)
		sentinel   error
		name       string
		reason     string
		refusedTag string
	}{
		{
			name: "latest names a tag that is not a dated release", sentinel: mapread.ErrRelease, reason: "refresh unexpected release answer",
			serve: func(r *release) {
				r.latest = func(w http.ResponseWriter, _ *http.Request) {
					w.Header().Set("Location", r.srv.URL+"/"+DefaultRepo+"/releases/tag/mapread/v0.1.0")
					w.WriteHeader(http.StatusFound)
				}
			},
		},
		{
			name: "a redirect to a foreign host", sentinel: mapread.ErrRedirect, reason: "refresh redirect refused", refusedTag: testTag,
			serve: func(r *release) { r.asset = redirectAsset("https://example.invalid/animap.json") },
		},
		{
			name: "a redirect to plain HTTP", sentinel: mapread.ErrRedirect, reason: "refresh redirect refused", refusedTag: testTag,
			serve: func(r *release) {
				r.asset = redirectAsset(strings.Replace(r.srv.URL, "https://", "http://", 1) + "/asset")
			},
		},
		{
			name: "a sidecar naming another body", sentinel: mapread.ErrChecksum, reason: "refresh checksum mismatch", refusedTag: testTag,
			serve: func(r *release) { r.sidecar = []byte(strings.Repeat("0", 64) + "  animap.json\n") },
		},
		{
			name: "a malformed sidecar", sentinel: mapread.ErrChecksum, reason: "refresh checksum mismatch", refusedTag: testTag,
			serve: func(r *release) { r.sidecar = []byte("not a checksum\n") },
		},
		{
			name: "a version 1 document", sentinel: mapread.ErrVersion, reason: "refresh unsupported schema version", refusedTag: testTag,
			serve: func(r *release) {
				r.publish(testTag, []byte(`{"version":1,"records":[{"anilist_id":1,"tvdb_id":100}]}`))
			},
		},
		{
			name: "not an animap document", sentinel: mapread.ErrNotDocument, reason: "refresh not an animap document", refusedTag: testTag,
			serve: func(r *release) { r.publish(testTag, []byte(`null`)) },
		},
		{
			name: "an invalid row", sentinel: mapread.ErrInvalid, reason: "refresh invalid document", refusedTag: testTag,
			serve: func(r *release) {
				r.publish(testTag, encode(t, document(nil, []mapread.Entry{{AniListID: 1, Parts: []mapread.Part{{AniDBID: 7, Kind: mapread.Regular}}}})))
			},
		},
		{
			name: "a row over the row cap", sentinel: mapread.ErrTooLarge, reason: "refresh exceeded size cap", refusedTag: testTag,
			serve: func(r *release) {
				r.publish(testTag, []byte(strings.Replace(string(good), `{"anidb_id":1,`, `{"anidb_id":1,"pad":"`+strings.Repeat("x", 300<<10)+`",`, 1)))
			},
		},
		{
			name: "anime placing more episodes than the projection reads", sentinel: mapread.ErrTooLarge, reason: "refresh exceeded size cap", refusedTag: testTag,
			serve: func(r *release) {
				var anime []mapread.Anime
				for aid := 1; aid <= 3; aid++ {
					anime = append(anime, mapread.Anime{AniDBID: aid, TVDBID: aid, Last: mapread.Last{Regular: maxAnimeEpisodes / 2}})
				}
				r.publish(testTag, encode(t, document(anime, nil)))
			},
		},
		{
			name: "a body over maxMapBytes", sentinel: mapread.ErrTooLarge, reason: "refresh exceeded size cap", refusedTag: testTag,
			serve: func(r *release) { r.publish(testTag, append(good, make([]byte, maxMapBytes)...)) },
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			rel := newRelease(t, testTag, good)
			rel.edit(tc.serve)
			prev := fourSeries()
			next, err := rel.loader().refreshCache(t.Context(), prev)
			stale, ok := errors.AsType[*StaleMapError](err)
			if !ok || !errors.Is(err, tc.sentinel) {
				t.Fatalf("refresh error = %v, want a *StaleMapError wrapping %v", err, tc.sentinel)
			}
			if next.RefusedTag != tc.refusedTag || (tc.refusedTag != "" && next.RefusedReason != tc.reason) {
				t.Errorf("refused tag %q (%q), want %q (%q)", next.RefusedTag, next.RefusedReason, tc.refusedTag, tc.reason)
			}
			if len(next.Records) != 4 || next.Tag != "v2026.10.16" || !next.FetchedAt.Equal(prev.FetchedAt) {
				t.Errorf("cache = %d records on %q fetched %v, want the stale cache unchanged", len(next.Records), next.Tag, next.FetchedAt)
			}
			if got := stale.LogAttrs(); !attrsContain(got, "stale_reason", tc.reason) {
				t.Errorf("stale attrs = %v, want stale_reason %q", got, tc.reason)
			}
			if paths := rel.paths(); len(paths) != len(slices.Compact(slices.Sorted(slices.Values(paths)))) {
				t.Errorf("requests = %v, want each asked once: a refusal is not retried", paths)
			}
		})
	}
}

// TestLoader_refreshCache_aStatusJudgesNoRelease pins mapread's rule that an
// answer refused only for its status says nothing about the release: the
// kept map serves as a failed refresh, never as a refusal.
func TestLoader_refreshCache_aStatusJudgesNoRelease(t *testing.T) {
	tests := []struct {
		serve func(r *release)
		name  string
	}{
		{
			name: "latest answers 200",
			serve: func(r *release) {
				r.latest = func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusOK) }
			},
		},
		{
			name: "the tag lacks the asset",
			serve: func(r *release) {
				r.asset = func(w http.ResponseWriter, req *http.Request) bool {
					if req.URL.Path != assetPath(testTag, "") {
						return false
					}
					http.NotFound(w, req)
					return true
				}
			},
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			rel := newRelease(t, testTag, entriesBody(t, seriesEntries(4)...))
			rel.edit(tc.serve)
			prev := fourSeries()
			next, err := rel.loader().refreshCache(t.Context(), prev)
			stale, ok := errors.AsType[*StaleMapError](err)
			if !ok || mapread.Refusal(err) != nil {
				t.Fatalf("refresh error = %v, want a *StaleMapError carrying no refusal", err)
			}
			if got := stale.LogAttrs(); !attrsContain(got, "stale_reason", reasonFetchFailed) {
				t.Errorf("stale attrs = %v, want stale_reason %q", got, reasonFetchFailed)
			}
			if len(next.Records) != 4 || next.Tag != "v2026.10.16" || !next.FetchedAt.Equal(prev.FetchedAt) {
				t.Errorf("cache = %d records on %q fetched %v, want the stale cache unchanged", len(next.Records), next.Tag, next.FetchedAt)
			}
		})
	}
}

// redirectAsset answers both assets with a 302 to target.
func redirectAsset(target string) func(http.ResponseWriter, *http.Request) bool {
	return func(w http.ResponseWriter, req *http.Request) bool {
		if !strings.Contains(req.URL.Path, "/releases/download/") {
			return false
		}
		http.Redirect(w, req, target, http.StatusFound)
		return true
	}
}

// TestLoader_refreshCache_transientFailuresKeepTheCache pins every transient
// arm: a come-back-later status on any request, or a body cut short, keeps
// the cache under stale_reason "refresh failed", and a failure after the
// release check records its tag with that reason.
func TestLoader_refreshCache_transientFailuresKeepTheCache(t *testing.T) {
	status := func(code int) func(http.ResponseWriter, *http.Request) {
		return func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(code) }
	}
	onAsset := func(suffix string, h func(http.ResponseWriter, *http.Request)) func(*release) {
		return func(r *release) {
			r.asset = func(w http.ResponseWriter, req *http.Request) bool {
				if req.URL.Path != assetPath(testTag, suffix) {
					return false
				}
				h(w, req)
				return true
			}
		}
	}
	tests := map[string]func(*release){
		"latest 408":  func(r *release) { r.latest = status(http.StatusRequestTimeout) },
		"latest 425":  func(r *release) { r.latest = status(http.StatusTooEarly) },
		"latest 429":  func(r *release) { r.latest = status(http.StatusTooManyRequests) },
		"latest 500":  func(r *release) { r.latest = status(http.StatusInternalServerError) },
		"latest 503":  func(r *release) { r.latest = status(http.StatusServiceUnavailable) },
		"sidecar 502": onAsset(".sha256", status(http.StatusBadGateway)),
		"body 429":    onAsset("", status(http.StatusTooManyRequests)),
		"body 504":    onAsset("", status(http.StatusGatewayTimeout)),
		"a truncated body": onAsset("", func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Length", "1000")
			_, _ = w.Write([]byte(`{"version":2,`))
		}),
		"a truncated sidecar": onAsset(".sha256", func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Length", "200")
			_, _ = w.Write([]byte("0123"))
		}),
	}
	for name, serve := range tests {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			rel := newRelease(t, testTag, entriesBody(t, seriesEntries(4)...))
			rel.edit(serve)
			prev := fourSeries()
			next, err := rel.loader().refreshCache(t.Context(), prev)
			stale, ok := errors.AsType[*StaleMapError](err)
			if !ok || refusal(err) != "" {
				t.Fatalf("refresh error = %v, want a *StaleMapError carrying no refusal", err)
			}
			if len(next.Records) != 4 || next.Tag != "v2026.10.16" {
				t.Errorf("cache = %d records on %q, want the stale cache", len(next.Records), next.Tag)
			}
			if next.RefusedTag != "" && next.RefusedReason != reasonFetchFailed {
				t.Errorf("refused %q (%q), want the reason %q", next.RefusedTag, next.RefusedReason, reasonFetchFailed)
			}
			if got := stale.LogAttrs(); !attrsContain(got, "stale_reason", "refresh failed") {
				t.Errorf("stale attrs = %v, want stale_reason \"refresh failed\"", got)
			}
		})
	}
}

// attrsContain reports whether the flattened slog key/value pairs carry key
// with the wanted value.
func attrsContain(attrs []any, key, want string) bool {
	for i := 0; i+1 < len(attrs); i += 2 {
		if k, ok := attrs[i].(string); ok && k == key {
			if v, ok := attrs[i+1].(string); ok {
				return v == want
			}
		}
	}
	return false
}
