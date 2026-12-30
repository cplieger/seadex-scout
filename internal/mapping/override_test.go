package mapping

import (
	"errors"
	"reflect"
	"slices"
	"testing"

	"github.com/cplieger/go/core/errcode"
)

// overrideRefusals are ParseOverride's refusals of one record, the editor's,
// the import's and the seed's save's alike.
var overrideRefusals = map[string]struct {
	body  string
	field string
	code  errcode.Code
}{
	"a key spelled in another case":  {body: `{"AniList_ID":5}`, field: "", code: errcode.FieldUnknown},
	"type beside a stated season":    {body: `{"anilist_id":5,"type":"TV","tvdb_id":10,"season_kind":"absent"}`, field: "type", code: errcode.FieldUnknown},
	"the retired imdb_ids":           {body: `{"anilist_id":5,"tmdb_movies":[9],"imdb_ids":["tt1"]}`, field: "imdb_ids", code: errcode.FieldUnknown},
	"animap's parts":                 {body: `{"anilist_id":5,"parts":[{"anidb_id":1}]}`, field: "", code: errcode.FieldUnknown},
	"a repeated key":                 {body: `{"anilist_id":5,"tvdb_id":1,"season_kind":"absent","tvdb_id":2}`, field: "tvdb_id", code: errcode.FieldDuplicate},
	"a repeated anilist_id":          {body: `{"anilist_id":5,"anilist_id":6}`, field: "anilist_id", code: errcode.FieldDuplicate},
	"a missing anilist_id":           {body: `{"tvdb_id":10,"season_tvdb":1}`, field: "anilist_id", code: errcode.FieldRequired},
	"a non-positive anilist_id":      {body: `{"anilist_id":-3}`, field: "anilist_id", code: errcode.FieldRequired},
	"an anilist_id that is a string": {body: `{"anilist_id":"5"}`, field: "anilist_id", code: errcode.FieldMalformed},
	"not an object":                  {body: `[{"anilist_id":5}]`, field: "", code: errcode.FieldMalformed},
	"null":                           {body: `null`, field: "", code: errcode.FieldMalformed},
	"data after the object":          {body: `{"anilist_id":5} {}`, field: "", code: errcode.FieldMalformed},
	"a truncated object":             {body: `{"anilist_id":5,`, field: "", code: errcode.FieldMalformed},
}

func TestParseOverrideRefusals(t *testing.T) {
	for name, tc := range overrideRefusals {
		t.Run(name, func(t *testing.T) {
			_, err := ParseOverride([]byte(tc.body))
			oe, ok := errors.AsType[*OverrideError](err)
			if !ok {
				t.Fatalf("ParseOverride = %v, want an *OverrideError", err)
			}
			if oe.Field != tc.field || oe.Code != tc.code {
				t.Errorf("OverrideError = %+v, want field %q code %q", oe, tc.field, tc.code)
			}
		})
	}
}

func TestParseOverride(t *testing.T) {
	t.Run("a Sonarr override with its season", func(t *testing.T) {
		rec, err := ParseOverride([]byte(`{"anilist_id":21,"tvdb_id":81797,"season_kind":"present","season_tvdb":2,"anidb_id":69}`))
		if err != nil {
			t.Fatal(err)
		}
		want := Record{AniListID: 21, TvdbID: 81797, SeasonKind: SeasonPresent, SeasonTvdb: 2, AniDBID: 69}
		if !reflect.DeepEqual(rec, want) {
			t.Errorf("ParseOverride = %+v, want %+v", rec, want)
		}
	})

	t.Run("tmdb_movies keeps its positive ids", func(t *testing.T) {
		rec, err := ParseOverride([]byte(`{"anilist_id":7,"tmdb_movies":[3,-1,0]}`))
		if err != nil || rec.AniListID != 7 || !slices.Equal(rec.TmdbMovies, []int{3}) {
			t.Errorf("ParseOverride = %+v, %v, want AniList 7 with TMDB [3]", rec, err)
		}
	})

	t.Run("season_kind places a mapped zero, an absent season, and reads an odd value unknown", func(t *testing.T) {
		for body, want := range map[string]Record{
			`{"anilist_id":5,"tvdb_id":100,"season_kind":"present","season_tvdb":0}`: {AniListID: 5, TvdbID: 100, SeasonKind: SeasonPresent},
			`{"anilist_id":6,"tvdb_id":200,"season_kind":"absent"}`:                  {AniListID: 6, TvdbID: 200, SeasonKind: SeasonAbsent},
			`{"anilist_id":7,"tvdb_id":300,"season_kind":"maybe"}`:                   {AniListID: 7, TvdbID: 300},
		} {
			rec, err := ParseOverride([]byte(body))
			if err != nil || !reflect.DeepEqual(rec, want) {
				t.Errorf("ParseOverride(%s) = %+v, %v; want %+v", body, rec, err, want)
			}
		}
	})

	t.Run("a negative anidb_id clamps to absent", func(t *testing.T) {
		rec, err := ParseOverride([]byte(`{"anilist_id":6,"tvdb_id":200,"anidb_id":-3,"season_kind":"absent"}`))
		if err != nil || rec.AniDBID != 0 {
			t.Errorf("ParseOverride = %+v, %v, want anidb_id 0", rec, err)
		}
	})

	t.Run("a record with no route parses: it un-maps its entry", func(t *testing.T) {
		rec, err := ParseOverride([]byte(`{"anilist_id":5}`))
		if err != nil || rec.HasRoute() {
			t.Errorf("ParseOverride = %+v, %v, want a routeless record", rec, err)
		}
	})

	t.Run("an over-long body is refused", func(t *testing.T) {
		body := append([]byte(`{"anilist_id":5,"tvdb_id":1`), make([]byte, maxOverrideRecordBytes)...)
		_, err := ParseOverride(append(body, '}'))
		if oe, ok := errors.AsType[*OverrideError](err); !ok || oe.Code != errcode.FieldRange {
			t.Errorf("ParseOverride = %v, want a range refusal of the record", err)
		}
	})
}

func TestRenderOverride(t *testing.T) {
	rec := Record{AniListID: 9, TmdbMovies: []int{4, 2}, SeasonKind: SeasonAbsent}
	back, err := ParseOverride(RenderOverride(&rec))
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(back, rec) {
		t.Errorf("round trip = %+v, want %+v", back, rec)
	}
}

func FuzzParseOverride_roundtrip(f *testing.F) {
	for _, tc := range overrideRefusals {
		f.Add([]byte(tc.body))
	}
	f.Add([]byte(`{"anilist_id":21,"tvdb_id":81797,"season_kind":"present","season_tvdb":2}`))
	f.Add([]byte(`{"anilist_id":5,"tmdb_movies":[1,2,2,-4],"season_kind":"absent"}`))
	f.Add([]byte(`{"anilist_id":2,"e\u001bvil":1}`))
	f.Fuzz(func(t *testing.T, data []byte) {
		rec, err := ParseOverride(data)
		if err != nil {
			if _, ok := errors.AsType[*OverrideError](err); !ok {
				t.Fatalf("ParseOverride refused with %T %v, want *OverrideError", err, err)
			}
			return
		}
		if rec.AniListID <= 0 {
			t.Fatalf("accepted a non-positive AniList id: %+v", rec)
		}
		out := RenderOverride(&rec)
		back, err := ParseOverride(out)
		if err != nil {
			t.Fatalf("re-parsing %s: %v", out, err)
		}
		if !reflect.DeepEqual(back, rec) {
			t.Fatalf("round trip of %s = %+v, want %+v", out, back, rec)
		}
	})
}
