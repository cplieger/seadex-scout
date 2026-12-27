package overrides_test

import (
	"errors"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/cplieger/bolttable"
	"github.com/cplieger/go/jsonx"
	"github.com/cplieger/go/slogx/capture"
	"github.com/cplieger/seadex-scout/internal/mapping"
	"github.com/cplieger/seadex-scout/internal/overrides"
	"github.com/cplieger/seadex-scout/internal/store"
)

func parsedIDs(p *overrides.Parsed) []int {
	var out []int
	for _, r := range p.Records {
		out = append(out, r.AniListID)
	}
	return out
}

// array is a JSON array of n elements, element(i) for i from 1.
func array(n int, element func(i int) string) string {
	var b strings.Builder
	b.WriteString("[")
	for i := 1; i <= n; i++ {
		if i > 1 {
			b.WriteString(",")
		}
		b.WriteString(element(i))
	}
	b.WriteString("]")
	return b.String()
}

func film(i int) string { return `{"anilist_id":` + strconv.Itoa(i) + `,"tmdb_movies":[1]}` }

func TestParse(t *testing.T) {
	t.Run("records, last record wins in first-seen order", func(t *testing.T) {
		p, err := overrides.Parse([]byte(` [
			{"anilist_id": 21, "tvdb_id": 81797, "season_kind": "present", "season_tvdb": 1},
			{"anilist_id": 5114, "tmdb_movies": [1]},
			{"anilist_id": 21, "tvdb_id": 81797, "season_kind": "present", "season_tvdb": 2}
		] `))
		if err != nil {
			t.Fatalf("Parse: %v", err)
		}
		if !slices.Equal(parsedIDs(&p), []int{21, 5114}) {
			t.Fatalf("ids = %v, want [21 5114]", parsedIDs(&p))
		}
		if p.Records[0].SeasonTvdb != 2 {
			t.Errorf("record 21 = %+v, want the last record's season_tvdb 2", p.Records[0])
		}
		if len(p.Refused) != 0 {
			t.Errorf("refused = %+v, want none", p.Refused)
		}
	})

	t.Run("each refused record is named by index, AniList id and field, and the rest are kept", func(t *testing.T) {
		p, err := overrides.Parse([]byte(`[
			{"anilist_id": 0, "tvdb_id": 1},
			{"anilist_id": 7, "imdb_ids": ["tt1"]},
			{"anilist_id": 8, "type": "tv", "tvdb_id": 9},
			"x",
			{"anilist_id": 11, "tmdb_movies": [1], "TMDB_MOVIES": [2]},
			{"anilist_id": "12", "tmdb_movies": [1]},
			{"anilist_id": 9, "tvdb_id": 10, "season_kind": "present", "season_tvdb": 1}
		]`))
		if err != nil {
			t.Fatalf("Parse: %v", err)
		}
		if !slices.Equal(parsedIDs(&p), []int{9}) {
			t.Errorf("ids = %v, want [9]", parsedIDs(&p))
		}
		type named struct {
			field, code string
			index, id   int
		}
		var got []named
		for _, r := range p.Refused {
			got = append(got, named{index: r.Index, id: r.AniListID, field: r.Field, code: r.Code})
			if r.Message == "" {
				t.Errorf("record %d refused with no message", r.Index)
			}
		}
		want := []named{
			{index: 0, field: "anilist_id", code: mapping.OverrideInvalid},
			{index: 1, id: 7, field: "imdb_ids", code: mapping.OverrideMalformed},
			{index: 2, id: 8, field: "type", code: mapping.OverrideMalformed},
			{index: 3, code: mapping.OverrideMalformed},
			{index: 4, id: 11, field: "TMDB_MOVIES", code: mapping.OverrideMalformed},
			{index: 5, field: "anilist_id", code: mapping.OverrideMalformed},
		}
		if !slices.Equal(got, want) {
			t.Errorf("refused = %+v\nwant %+v", got, want)
		}
	})

	t.Run("an empty array", func(t *testing.T) {
		p, err := overrides.Parse([]byte(`[]`))
		if err != nil || len(p.Records) != 0 || len(p.Refused) != 0 {
			t.Errorf("Parse([]) = %+v, %v", p, err)
		}
	})

	for _, doc := range []string{``, `null`, `{"anilist_id": 1}`, `[{"anilist_id": 1}] []`, `[{"anilist_id": 1}`, `[1,]`} {
		t.Run("refuses "+strconv.Quote(doc)+" whole", func(t *testing.T) {
			_, err := overrides.Parse([]byte(doc))
			fe, ok := errors.AsType[*overrides.FileError](err)
			if !ok || !errors.Is(err, overrides.ErrInvalid) || len(fe.Records) != 0 || fe.Reason == "" {
				t.Errorf("Parse(%q) = %v, want a *FileError refusing the file whole", doc, err)
			}
		})
	}

	t.Run("the element budget counts every element, a repeated one too", func(t *testing.T) {
		if p, err := overrides.Parse([]byte(array(overrides.MaxFileRecords, film))); err != nil || len(p.Records) != overrides.MaxFileRecords {
			t.Fatalf("Parse at the budget = %d records, %v", len(p.Records), err)
		}
		over := array(overrides.MaxFileRecords+1, func(i int) string { return film(1 + i%2) })
		_, err := overrides.Parse([]byte(over))
		if !errors.Is(err, jsonx.ErrElementBudget) || !errors.Is(err, overrides.ErrInvalid) {
			t.Errorf("Parse over the budget = %v, want the element budget error", err)
		}
	})

	t.Run("a file over 4 MiB is refused before it is read", func(t *testing.T) {
		body := `[` + strings.Repeat(" ", overrides.MaxFileBytes) + `]`
		if _, err := overrides.Parse([]byte(body)); !errors.Is(err, overrides.ErrTooLarge) {
			t.Errorf("Parse = %v, want ErrTooLarge", err)
		}
		if _, err := overrides.Parse([]byte(body[:overrides.MaxFileBytes-1] + `]`)); err != nil {
			t.Errorf("Parse at the cap = %v", err)
		}
	})
}

func TestApplyRepeatedKey(t *testing.T) {
	f := openOverrides(t)
	_, err := f.save(t, 1, `{"anilist_id":1,"tvdb_id":76885,"season_kind":"present","season_tvdb":1,"Season_Tvdb":2}`, 0, t0)
	oe, ok := errors.AsType[*mapping.OverrideError](err)
	if !errors.Is(err, overrides.ErrInvalid) || !ok || oe.Code != mapping.OverrideMalformed {
		t.Errorf("Apply = %v, want a malformed refusal of the repeated key", err)
	}
	if _, found := f.get(t, 1); found {
		t.Error("the refused record was written")
	}
}

func (f *fixture) importFile(t *testing.T, body string, replace bool, now time.Time) (overrides.Imported, error) {
	t.Helper()
	file, err := overrides.Parse([]byte(body))
	if err != nil {
		return overrides.Imported{}, err
	}
	var out overrides.Imported
	err = f.st.Write(t.Context(), overrides.OpImport, func(tx *store.Tx) error {
		var err error
		out, err = f.ov.Import(tx, &overrides.Import{File: file, Replace: replace, Now: now})
		return err
	})
	return out, err
}

// snapshot is every stored override and the set's version.
type snapshot struct {
	list []overrides.Override
	set  uint64
}

func (f *fixture) snapshot(t testing.TB) snapshot {
	t.Helper()
	var s snapshot
	err := f.st.View(t.Context(), func(r *bolttable.ReadTx) error {
		var err error
		if s.list, err = f.ov.List(r); err != nil {
			return err
		}
		s.set, err = f.ov.SetVersion(r)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func (f *fixture) export(t testing.TB) []byte {
	t.Helper()
	var out []byte
	err := f.st.View(t.Context(), func(r *bolttable.ReadTx) error {
		var err error
		out, err = f.ov.Export(r)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	return out
}

const (
	haruhi  = `{"anilist_id":21,"tvdb_id":81797,"season_kind":"present","season_tvdb":1}`
	haruhi2 = `{"anilist_id":21,"tvdb_id":81797,"season_kind":"present","season_tvdb":2}`
	akira   = `{"anilist_id":47,"tmdb_movies":[149]}`
)

func TestImport(t *testing.T) {
	t.Run("a merge adds and changes by AniList id and keeps the rest", func(t *testing.T) {
		f := openOverrides(t)
		if _, err := f.save(t, 1, bebop, 0, t0); err != nil {
			t.Fatal(err)
		}
		if _, err := f.save(t, 21, haruhi, 0, t0); err != nil {
			t.Fatal(err)
		}
		later := t0.Add(time.Hour)
		got, err := f.importFile(t, `[`+haruhi2+`,`+akira+`]`, false, later)
		if err != nil {
			t.Fatalf("Import: %v", err)
		}
		if got.Added != 1 || got.Changed != 1 || got.Unchanged != 0 || got.Removed != 0 || got.Rejudged.Changed != 1 {
			t.Errorf("Imported = %+v, want one added, one changed, re-judged", got)
		}
		if f.rejudged != 3 {
			t.Errorf("re-judged %d times, want the two saves' and the import's one", f.rejudged)
		}
		s := f.snapshot(t)
		if len(s.list) != 3 || s.set != 3 {
			t.Fatalf("after import: %+v, want three overrides at set version 3", s)
		}
		byID := map[int]overrides.Override{}
		for _, o := range s.list {
			byID[o.Record.AniListID] = o
		}
		if o := byID[1]; o.Version != 1 || !o.SavedAt.Equal(t0) {
			t.Errorf("override 1 = %+v, want it untouched", o)
		}
		if o := byID[21]; o.Version != 2 || !o.SavedAt.Equal(later) || o.Record.SeasonTvdb != 2 {
			t.Errorf("override 21 = %+v, want the file's record at version 2, saved at the import", o)
		}
		if o := byID[47]; o.Version != 1 || !o.SavedAt.Equal(later) || !slices.Equal(o.Record.TmdbMovies, []int{149}) {
			t.Errorf("override 47 = %+v, want the file's record at version 1", o)
		}
	})

	t.Run("a replace removes every override the file does not name", func(t *testing.T) {
		f := openOverrides(t)
		if _, err := f.save(t, 1, bebop, 0, t0); err != nil {
			t.Fatal(err)
		}
		if _, err := f.save(t, 21, haruhi, 0, t0); err != nil {
			t.Fatal(err)
		}
		got, err := f.importFile(t, `[`+haruhi+`,`+akira+`]`, true, t0.Add(time.Hour))
		if err != nil {
			t.Fatalf("Import: %v", err)
		}
		if got.Added != 1 || got.Changed != 0 || got.Unchanged != 1 || got.Removed != 1 {
			t.Errorf("Imported = %+v, want one added, one unchanged, one removed", got)
		}
		s := f.snapshot(t)
		var ids []int
		for _, o := range s.list {
			ids = append(ids, o.Record.AniListID)
		}
		if !slices.Equal(ids, []int{21, 47}) {
			t.Errorf("ids = %v, want [21 47]", ids)
		}
		if s.list[0].Version != 1 || !s.list[0].SavedAt.Equal(t0) {
			t.Errorf("unchanged override 21 = %+v, want its version and saved-at kept", s.list[0])
		}
		if _, err := f.importFile(t, `[]`, true, t0.Add(2*time.Hour)); err != nil {
			t.Fatal(err)
		}
		if s := f.snapshot(t); len(s.list) != 0 {
			t.Errorf("an empty replace left %+v", s.list)
		}
	})

	t.Run("one refused record refuses the import, naming each refusal, and writes nothing", func(t *testing.T) {
		f := openOverrides(t)
		if _, err := f.save(t, 1, bebop, 0, t0); err != nil {
			t.Fatal(err)
		}
		before := f.snapshot(t)
		rec := capture.Default(t)
		_, err := f.importFile(t, `[`+akira+`,{"anilist_id":7,"imdb_ids":["tt1"]},{"anilist_id":0}]`, true, t0.Add(time.Hour))
		fe, ok := errors.AsType[*overrides.FileError](err)
		if !ok || !errors.Is(err, overrides.ErrInvalid) {
			t.Fatalf("Import = %v, want a *FileError", err)
		}
		if len(fe.Records) != 2 || fe.Records[0].Index != 1 || fe.Records[0].AniListID != 7 || fe.Records[0].Field != "imdb_ids" || fe.Records[1].Index != 2 {
			t.Errorf("refused = %+v, want records 1 and 2", fe.Records)
		}
		if after := f.snapshot(t); !reflect.DeepEqual(after, before) {
			t.Errorf("after a refused import: %+v, want %+v", after, before)
		}
		if f.rejudged != 1 {
			t.Errorf("a refused import re-judged: %d re-judges", f.rejudged)
		}
		if got := overrideLines(rec); len(got) != 0 {
			t.Errorf("lines = %+v, want none", got)
		}
	})

	t.Run("a file refused whole writes nothing", func(t *testing.T) {
		f := openOverrides(t)
		if _, err := f.save(t, 1, bebop, 0, t0); err != nil {
			t.Fatal(err)
		}
		before := f.snapshot(t)
		for _, body := range []string{`{}`, array(overrides.MaxFileRecords+1, film), `[` + strings.Repeat(" ", overrides.MaxFileBytes) + `]`} {
			if _, err := f.importFile(t, body, true, t0); err == nil {
				t.Errorf("Import(%.20q) accepted the file", body)
			}
		}
		if after := f.snapshot(t); !reflect.DeepEqual(after, before) {
			t.Errorf("after refused imports: %+v, want %+v", after, before)
		}
	})

	t.Run("an import that changes nothing writes nothing and re-judges nothing", func(t *testing.T) {
		f := openOverrides(t)
		if _, err := f.save(t, 21, haruhi, 0, t0); err != nil {
			t.Fatal(err)
		}
		before := f.snapshot(t)
		got, err := f.importFile(t, `[`+haruhi+`]`, true, t0.Add(time.Hour))
		if err != nil || got != (overrides.Imported{Unchanged: 1}) {
			t.Errorf("Import = %+v, %v, want one unchanged", got, err)
		}
		if after := f.snapshot(t); !reflect.DeepEqual(after, before) || f.rejudged != 1 {
			t.Errorf("after a no-op import: %+v (%d re-judges), want %+v", after, f.rejudged, before)
		}
	})

	t.Run("an import logs its counts", func(t *testing.T) {
		f := openOverrides(t)
		rec := capture.Default(t)
		if _, err := f.importFile(t, `[`+akira+`]`, true, t0); err != nil {
			t.Fatal(err)
		}
		wantOverrideLine(t, rec, "overrides imported", map[string]string{"added": "1", "changed": "0", "removed": "0", "replace": "true"})
	})
}

func TestExport(t *testing.T) {
	t.Run("no override exports an empty array", func(t *testing.T) {
		if got := string(openOverrides(t).export(t)); got != "[]\n" {
			t.Errorf("Export = %q, want []", got)
		}
	})

	t.Run("the export round-trips through a replacing import", func(t *testing.T) {
		f := openOverrides(t)
		for id, body := range map[int]string{1: bebop, 21: haruhi, 47: `{"anilist_id":47,"tmdb_movies":[30,149],"anidb_id":9}`} {
			if _, err := f.save(t, id, body, 0, t0); err != nil {
				t.Fatal(err)
			}
		}
		out := f.export(t)
		if lines := strings.Count(string(out), "\n"); lines != 5 {
			t.Errorf("Export =\n%s\nwant one record per line", out)
		}
		g := openOverrides(t)
		if _, err := g.save(t, 99, `{"anilist_id":99,"tmdb_movies":[1]}`, 0, t0); err != nil {
			t.Fatal(err)
		}
		got, err := g.importFile(t, string(out), true, t0)
		if err != nil || got.Added != 3 || got.Removed != 1 {
			t.Fatalf("Import of the export = %+v, %v", got, err)
		}
		records := func(s snapshot) []mapping.Record {
			var out []mapping.Record
			for _, o := range s.list {
				out = append(out, o.Record)
			}
			return out
		}
		if want, have := records(f.snapshot(t)), records(g.snapshot(t)); !reflect.DeepEqual(have, want) {
			t.Errorf("imported %+v, want %+v", have, want)
		}
		if again := g.export(t); string(again) != string(out) {
			t.Errorf("re-export =\n%s\nwant\n%s", again, out)
		}
	})
}

func (f *fixture) planFile(t *testing.T, body string, replace bool) (overrides.Imported, error) {
	t.Helper()
	file, err := overrides.Parse([]byte(body))
	if err != nil {
		return overrides.Imported{}, err
	}
	var out overrides.Imported
	err = f.st.View(t.Context(), func(r *bolttable.ReadTx) error {
		var err error
		out, err = f.ov.PlanImport(r, &overrides.Import{File: file, Replace: replace, Now: t0})
		return err
	})
	return out, err
}

func TestPlanImport(t *testing.T) {
	t.Run("the plan counts what the import then writes, and writes nothing", func(t *testing.T) {
		f := openOverrides(t)
		for id, body := range map[int]string{1: bebop, 21: haruhi} {
			if _, err := f.save(t, id, body, 0, t0); err != nil {
				t.Fatal(err)
			}
		}
		before := f.snapshot(t)
		file := `[` + haruhi2 + `,` + akira + `]`
		want := overrides.Imported{Added: 1, Changed: 1, Removed: 1}
		plan, err := f.planFile(t, file, true)
		if err != nil || plan != want {
			t.Errorf("PlanImport = %+v, %v, want %+v", plan, err, want)
		}
		if after := f.snapshot(t); !reflect.DeepEqual(after, before) || f.rejudged != 2 {
			t.Errorf("after a plan: %+v (%d re-judges), want %+v", after, f.rejudged, before)
		}
		got, err := f.importFile(t, file, true, t0.Add(time.Hour))
		got.Rejudged = overrides.Rejudged{}
		if err != nil || got != want {
			t.Errorf("Import = %+v, %v, want the plan's %+v", got, err, want)
		}
	})

	t.Run("a refused record refuses the plan as it refuses the import", func(t *testing.T) {
		_, err := openOverrides(t).planFile(t, `[{"anilist_id":7,"imdb_ids":["tt1"]}]`, false)
		if fe, ok := errors.AsType[*overrides.FileError](err); !ok || len(fe.Records) != 1 || fe.Records[0].AniListID != 7 {
			t.Errorf("PlanImport = %v, want the record refused", err)
		}
	})

	t.Run("a film list in another order is the same record", func(t *testing.T) {
		f := openOverrides(t)
		if _, err := f.save(t, 47, `{"anilist_id":47,"tmdb_movies":[149,30]}`, 0, t0); err != nil {
			t.Fatal(err)
		}
		if got, err := f.importFile(t, `[{"anilist_id":47,"tmdb_movies":[30,149]}]`, false, t0.Add(time.Hour)); err != nil || got != (overrides.Imported{Unchanged: 1}) {
			t.Errorf("Import = %+v, %v, want one unchanged", got, err)
		}
		p, err := overrides.Parse([]byte(`[{"anilist_id":47,"tmdb_movies":[149,30]}]`))
		if err != nil || !slices.Equal(p.Records[0].TmdbMovies, []int{30, 149}) {
			t.Errorf("Parse = %+v, %v, want the films in the order the row stores them", p.Records, err)
		}
	})
}
