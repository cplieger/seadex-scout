package server

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"reflect"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/cplieger/go/core/errcode"
	"github.com/cplieger/go/httpwire"
	"github.com/cplieger/seadex-scout/internal/mapping"
	"github.com/cplieger/seadex-scout/internal/overrides"
	"github.com/cplieger/seadex-scout/internal/scout"
	"github.com/cplieger/seadex-scout/internal/store"
	"github.com/cplieger/seadex-scout/internal/view"
	"github.com/cplieger/seadex-scout/internal/wire"
)

var opOverridesFixture = store.Op{Name: "test.overrides"}

// tableWriter commits each override write straight through the overrides
// table, as the composition's writer does without its locks.
type tableWriter struct{ f *readsFixture }

func (w tableWriter) SaveOverride(ctx context.Context, s *overrides.Save) (overrides.Saved, error) {
	var saved overrides.Saved
	err := w.f.st.Write(ctx, opOverridesFixture, func(tx *store.Tx) (err error) {
		saved, err = w.f.rd.Overrides.Apply(tx, s)
		return err
	})
	return saved, err
}

func (w tableWriter) RemoveOverride(ctx context.Context, id int, tag string) error {
	return w.f.st.Write(ctx, opOverridesFixture, func(tx *store.Tx) error {
		_, err := w.f.rd.Overrides.Remove(tx, id, tag)
		return err
	})
}

func (w tableWriter) ImportOverrides(ctx context.Context, im *overrides.Import) (overrides.Imported, error) {
	var done overrides.Imported
	err := w.f.st.Write(ctx, opOverridesFixture, func(tx *store.Tx) (err error) {
		done, err = w.f.rd.Overrides.Import(tx, im)
		return err
	})
	return done, err
}

// overridesFixture is the saves fixture with the override routes writing
// through tableWriter, its clock advanced by each write it sends, and the
// preview answering preview.
type overridesFixture struct {
	*savesFixture
	now     time.Time
	preview scout.Preview
	drafts  []mapping.Record
}

func newOverridesFixture(t *testing.T) *overridesFixture {
	t.Helper()
	f := newSavesFixture(t)
	o := &overridesFixture{savesFixture: f, now: readsT0}
	f.rd.Now = func() time.Time { return o.now }
	f.srv = f.server(t, &Config{Deps: Deps{Reads: f.rd, Overrides: tableWriter{f: f.readsFixture}, Previewer: fixturePreview{o}}})
	return o
}

// fixturePreview answers every draft with the fixture's preview as it
// stands, and keeps the drafts it was given.
type fixturePreview struct{ o *overridesFixture }

func (p fixturePreview) PreviewOverride(_ context.Context, draft *mapping.Record) (scout.Preview, error) {
	p.o.drafts = append(p.o.drafts, *draft)
	return p.o.preview, nil
}

func (f *overridesFixture) put(t *testing.T, id int, version uint64, record string) *httptest.ResponseRecorder {
	t.Helper()
	f.now = f.now.Add(time.Minute)
	return f.send(t, http.MethodPut, "/api/overrides/"+strconv.Itoa(id), f.tag(version), `{"record":`+record+`}`)
}

func (f *overridesFixture) importBody(t *testing.T, body string) *httptest.ResponseRecorder {
	t.Helper()
	f.now = f.now.Add(time.Minute)
	return f.send(t, http.MethodPost, "/api/overrides/import", "", body)
}

func (f *overridesFixture) list(t *testing.T) []wire.OverrideRow {
	t.Helper()
	var got wire.Overrides
	if w := f.get(t, "/api/overrides/all", &got); w.Code != http.StatusOK {
		t.Fatalf("GET /api/overrides/all = %d %s", w.Code, w.Body)
	}
	return got.Overrides
}

func decodeAs[T any](t *testing.T, w *httptest.ResponseRecorder) T {
	t.Helper()
	var v T
	if w.Code != http.StatusOK {
		t.Fatalf("answer %d %s, want 200", w.Code, w.Body)
	}
	if err := decodeStrict(w.Body.Bytes(), &v); err != nil {
		t.Fatal(err)
	}
	return v
}

// refusal is the answer's code and the path and code of each field.
func refusal(t *testing.T, w *httptest.ResponseRecorder) (int, errcode.Code, []string) {
	t.Helper()
	env := decodeEnvelope(t, w.Body)
	var fields []string
	for _, f := range env.Fields {
		fields = append(fields, f.Path+" "+string(f.Code))
	}
	return w.Code, env.Code, fields
}

const (
	bebopRecord = `{"anilist_id":1,"tvdb_id":76885,"season_kind":"present","season_tvdb":1}`
	akiraRecord = `{"anilist_id":47,"tmdb_movies":[149]}`
)

func TestOverrideList(t *testing.T) {
	t.Run("no override answers an empty list", func(t *testing.T) {
		if got := newOverridesFixture(t).list(t); len(got) != 0 {
			t.Errorf("overrides = %+v, want none", got)
		}
	})

	t.Run("each override by AniList id with its mapping, version and saved-at time", func(t *testing.T) {
		f := newOverridesFixture(t)
		decodeAs[wire.OverrideSaved](t, f.put(t, 47, 0, akiraRecord))
		first := f.now
		decodeAs[wire.OverrideSaved](t, f.put(t, 1, 0, bebopRecord))
		decodeAs[wire.OverrideSaved](t, f.put(t, 47, 1, `{"anilist_id":47,"tmdb_movies":[149,30]}`))
		got := f.list(t)
		want := []wire.OverrideRow{
			{ALID: 1, Override: wire.Override{SavedAt: first.Add(time.Minute), Version: 1, Mapping: wire.Mapping{TvdbID: 76885, SeasonKind: "present", SeasonTvdb: 1}}},
			{ALID: 47, Override: wire.Override{SavedAt: f.now, Version: 2, Mapping: wire.Mapping{TmdbMovies: []wire.SafeInt{30, 149}}}},
		}
		if len(got) != len(want) {
			t.Fatalf("overrides = %+v, want %+v", got, want)
		}
		for i := range want {
			g, w := got[i], want[i]
			if g.ALID != w.ALID || !g.Override.SavedAt.Equal(w.Override.SavedAt) || g.Override.Version != w.Override.Version ||
				!slices.Equal(g.Override.Mapping.TmdbMovies, w.Override.Mapping.TmdbMovies) ||
				g.Override.Mapping.TvdbID != w.Override.Mapping.TvdbID || g.Override.Mapping.SeasonTvdb != w.Override.Mapping.SeasonTvdb {
				t.Errorf("override %d = %+v, want %+v", i, g, w)
			}
		}
	})

	t.Run("an override carries no mark of where it came from", func(t *testing.T) {
		f := newOverridesFixture(t)
		decodeAs[wire.OverrideSaved](t, f.put(t, 1, 0, bebopRecord))
		w := f.get(t, "/api/overrides/all", nil)
		if w.Code != http.StatusOK || strings.Contains(w.Body.String(), "from_seed") {
			t.Errorf("GET /api/overrides/all = %d %s, want 200 with no from_seed field", w.Code, w.Body)
		}
	})
}

func TestOverrideSave(t *testing.T) {
	t.Run("a new override saves at version 1", func(t *testing.T) {
		f := newOverridesFixture(t)
		got := decodeAs[wire.OverrideSaved](t, f.put(t, 1, 0, bebopRecord))
		if got.Version != 1 || !got.SavedAt.Equal(f.now) {
			t.Errorf("saved = %+v, want version 1 at %v", got, f.now)
		}
	})

	t.Run("the override rules refuse through the route, naming the key under record", func(t *testing.T) {
		for _, c := range []struct {
			name, record, field string
			code                errcode.Code
		}{
			{"an IMDb id", `{"anilist_id":1,"imdb_ids":["tt1"]}`, "record.imdb_ids", wire.CodeOverridesInvalid},
			{"a type key", `{"anilist_id":1,"type":"tv","tvdb_id":76885}`, "record.type", wire.CodeOverridesInvalid},
			{"a record naming another AniList id", `{"anilist_id":2,"tmdb_movies":[1]}`, "record.anilist_id", wire.CodeOverridesInvalid},
			{"a key in another case", `{"anilist_id":1,"tmdb_movies":[1],"TMDB_MOVIES":[2]}`, "record", wire.CodeOverridesInvalid},
			{"a repeated key", `{"anilist_id":1,"tmdb_movies":[1],"tmdb_movies":[2]}`, "record", httpwire.CodeBadBody},
			{"a record that is no object", `[1]`, "record", wire.CodeOverridesInvalid},
		} {
			t.Run(c.name, func(t *testing.T) {
				f := newOverridesFixture(t)
				status, code, fields := refusal(t, f.put(t, 1, 0, c.record))
				if status != http.StatusBadRequest || code != c.code || len(fields) != 1 || !strings.HasPrefix(fields[0], c.field+" ") {
					t.Errorf("save = %d %s %v, want 400 %s naming %s", status, code, fields, c.code, c.field)
				}
				if got := f.list(t); len(got) != 0 {
					t.Errorf("a refused save wrote %+v", got)
				}
			})
		}
	})

	t.Run("a save loaded before another tab's save answers 412 stale_version", func(t *testing.T) {
		f := newOverridesFixture(t)
		decodeAs[wire.OverrideSaved](t, f.put(t, 1, 0, bebopRecord))
		status, code, _ := refusal(t, f.put(t, 1, 0, `{"anilist_id":1,"tvdb_id":76885,"season_kind":"present","season_tvdb":2}`))
		if status != http.StatusPreconditionFailed || code != httpwire.CodeStaleVersion {
			t.Errorf("concurrent save = %d %s, want 412 stale_version", status, code)
		}
		if got := f.list(t); len(got) != 1 || got[0].Override.Mapping.SeasonTvdb != 1 {
			t.Errorf("overrides = %+v, want the first save's", got)
		}
	})

	t.Run("a save with no If-Match is refused", func(t *testing.T) {
		f := newOverridesFixture(t)
		w := f.send(t, http.MethodPut, "/api/overrides/1", "", `{"record":`+bebopRecord+`}`)
		if _, code, _ := refusal(t, w); code != httpwire.CodeIfMatchRequired {
			t.Errorf("save = %s, want if_match_required", code)
		}
	})
}

func TestOverrideDelete(t *testing.T) {
	f := newOverridesFixture(t)
	del := func(id int, version string) *httptest.ResponseRecorder {
		return f.send(t, http.MethodDelete, "/api/overrides/"+strconv.Itoa(id), version, "")
	}
	t.Run("an id with no override answers 404 override_not_found", func(t *testing.T) {
		if status, code, _ := refusal(t, del(1, f.tag(0))); status != http.StatusNotFound || code != wire.CodeOverrideNotFound {
			t.Errorf("delete = %d %s, want 404 override_not_found", status, code)
		}
	})
	decodeAs[wire.OverrideSaved](t, f.put(t, 1, 0, bebopRecord))
	t.Run("a removal loaded at another version answers 412 stale_version", func(t *testing.T) {
		if status, code, _ := refusal(t, del(1, f.tag(0))); status != http.StatusPreconditionFailed || code != httpwire.CodeStaleVersion {
			t.Errorf("delete = %d %s, want 412 stale_version", status, code)
		}
	})
	t.Run("a removal at the stored version removes it", func(t *testing.T) {
		if w := del(1, f.tag(1)); w.Code != http.StatusNoContent {
			t.Errorf("delete = %d %s, want 204", w.Code, w.Body)
		}
		if got := f.list(t); len(got) != 0 {
			t.Errorf("overrides = %+v, want none", got)
		}
	})
}

// TestOverrideTags: the tag a save answers is the one the list and the
// entry read answer, and it is the If-Match the next write takes.
func TestOverrideTags(t *testing.T) {
	f := newOverridesFixture(t)
	saved := decodeAs[wire.OverrideSaved](t, f.put(t, 1, 0, bebopRecord))
	if saved.Tag == "" || saved.Tag == store.Unsaved {
		t.Fatalf("the save answered tag %q, want one of its own", saved.Tag)
	}
	if got := f.list(t); len(got) != 1 || got[0].Tag != saved.Tag {
		t.Errorf("the list = %+v, want one row tagged %q", got, saved.Tag)
	}
	var e wire.Entry
	if w := f.get(t, "/api/entries/1", &e); w.Code != http.StatusOK || e.OverrideTag != saved.Tag {
		t.Errorf("the entry read = %d, override_tag %q; want 200 and %q", w.Code, e.OverrideTag, saved.Tag)
	}
	if w := f.send(t, http.MethodDelete, "/api/overrides/1", strconv.Quote(saved.Tag), ""); w.Code != http.StatusNoContent {
		t.Errorf("delete = %d %s, want 204", w.Code, w.Body)
	}
	if got := f.list(t); len(got) != 0 {
		t.Errorf("after the removal at the answered tag: %+v, want none", got)
	}
}

// TestOverrideSentAgain: a save that a client sends again, having got no
// answer, answers as the first did; a removal sent again answers that there is
// no override, and is refused once a new one has the place.
func TestOverrideSentAgain(t *testing.T) {
	f := newOverridesFixture(t)
	first := decodeAs[wire.OverrideSaved](t, f.put(t, 1, 0, bebopRecord))
	save := func(tag string) *httptest.ResponseRecorder {
		return f.send(t, http.MethodPut, "/api/overrides/1", strconv.Quote(tag), `{"record":`+bebopRecord+`}`)
	}
	if again := decodeAs[wire.OverrideSaved](t, save(store.Unsaved)); again.Tag != first.Tag || again.Version != 1 {
		t.Errorf("saved again = %+v, want the first save's version 1 and tag %q", again, first.Tag)
	}
	remove := func() *httptest.ResponseRecorder {
		return f.send(t, http.MethodDelete, "/api/overrides/1", strconv.Quote(first.Tag), "")
	}
	if w := remove(); w.Code != http.StatusNoContent {
		t.Fatalf("removal = %d %s, want 204", w.Code, w.Body)
	}
	if status, code, _ := refusal(t, remove()); status != http.StatusNotFound || code != wire.CodeOverrideNotFound {
		t.Errorf("the removal sent again = %d %s, want 404 override_not_found", status, code)
	}
	if status, code, _ := refusal(t, save(store.Unsaved)); status != http.StatusPreconditionFailed || code != httpwire.CodeStaleVersion {
		t.Errorf("the first save sent again after the removal = %d %s, want 412 stale_version", status, code)
	}
	decodeAs[wire.OverrideSaved](t, save(decodeAs[wire.OverridePreview](t, f.previewDraft(t, 1, bebopRecord)).Tag))
	if status, code, _ := refusal(t, remove()); status != http.StatusPreconditionFailed || code != httpwire.CodeStaleVersion {
		t.Errorf("the removal after a new override = %d %s, want 412 stale_version", status, code)
	}
	if got := f.list(t); len(got) != 1 {
		t.Errorf("overrides = %+v, want the new one", got)
	}
}

func importJSON(file string, replace, dryRun bool) string {
	return `{"overrides":` + file + `,"replace":` + strconv.FormatBool(replace) + `,"dry_run":` + strconv.FormatBool(dryRun) + `}`
}

func TestOverrideImport(t *testing.T) {
	t.Run("a merge adds and updates by AniList id", func(t *testing.T) {
		f := newOverridesFixture(t)
		decodeAs[wire.OverrideSaved](t, f.put(t, 1, 0, bebopRecord))
		decodeAs[wire.OverrideSaved](t, f.put(t, 2, 0, `{"anilist_id":2,"tmdb_movies":[5]}`))
		file := `[` + akiraRecord + `,{"anilist_id":2,"tmdb_movies":[6]},` + bebopRecord + `]`
		got := decodeAs[wire.OverridesImported](t, f.importBody(t, importJSON(file, false, false)))
		if got.Added != 1 || got.Updated != 1 || got.Unchanged != 1 || got.Removed != 0 {
			t.Errorf("imported = %+v, want one added, one updated, one unchanged", got)
		}
		if rows := f.list(t); len(rows) != 3 || rows[1].Override.Version != 2 || rows[0].Override.Version != 1 {
			t.Errorf("overrides = %+v, want 1 kept at version 1, 2 at version 2, 47 added", rows)
		}
	})

	t.Run("a replace removes every override the file does not name", func(t *testing.T) {
		f := newOverridesFixture(t)
		decodeAs[wire.OverrideSaved](t, f.put(t, 1, 0, bebopRecord))
		got := decodeAs[wire.OverridesImported](t, f.importBody(t, importJSON(`[`+akiraRecord+`]`, true, false)))
		if got.Added != 1 || got.Removed != 1 {
			t.Errorf("imported = %+v, want one added, one removed", got)
		}
		if rows := f.list(t); len(rows) != 1 || rows[0].ALID != 47 {
			t.Errorf("overrides = %+v, want 47 alone", rows)
		}
	})

	t.Run("a dry run answers the counts and writes nothing", func(t *testing.T) {
		f := newOverridesFixture(t)
		decodeAs[wire.OverrideSaved](t, f.put(t, 1, 0, bebopRecord))
		before := f.list(t)
		got := decodeAs[wire.OverridesImported](t, f.importBody(t, importJSON(`[`+akiraRecord+`]`, true, true)))
		if want := (wire.OverridesImported{Added: 1, Removed: 1}); !reflect.DeepEqual(got, want) {
			t.Errorf("dry run = %+v, want one added, one removed", got)
		}
		if after := f.list(t); len(after) != 1 || after[0].ALID != before[0].ALID || after[0].Override.Version != before[0].Override.Version {
			t.Errorf("after a dry run: %+v, want %+v", after, before)
		}
	})

	t.Run("each refused record is named by its index, and nothing is written", func(t *testing.T) {
		f := newOverridesFixture(t)
		file := `[` + akiraRecord + `,{"anilist_id":7,"imdb_ids":["tt1"]},{"anilist_id":9,"type":"tv","tvdb_id":76885},{"anilist_id":0}]`
		w := f.importBody(t, importJSON(file, false, false))
		env := decodeEnvelope(t, w.Body)
		var paths []string
		for _, fe := range env.Fields {
			paths = append(paths, fe.Path)
		}
		if w.Code != http.StatusBadRequest || env.Code != wire.CodeOverridesInvalid ||
			!slices.Equal(paths, []string{"overrides[1].imdb_ids", "overrides[2].type", "overrides[3].anilist_id"}) {
			t.Fatalf("import = %d %s %v, want 400 overrides_invalid naming records 1 to 3", w.Code, env.Code, paths)
		}
		if rows := f.list(t); len(rows) != 0 {
			t.Errorf("a refused import wrote %+v", rows)
		}
	})

	t.Run("a file refused whole is one field", func(t *testing.T) {
		f := newOverridesFixture(t)
		status, code, fields := refusal(t, f.importBody(t, importJSON(`{"anilist_id":1}`, false, false)))
		if status != http.StatusBadRequest || code != wire.CodeOverridesInvalid || !slices.Equal(fields, []string{"overrides malformed"}) {
			t.Errorf("import = %d %s %v, want 400 overrides_invalid naming the file", status, code, fields)
		}
	})

	t.Run("a file over 4 MiB answers 413 overrides_too_large", func(t *testing.T) {
		f := newOverridesFixture(t)
		file := `[` + strings.Repeat(" ", overrides.MaxFileBytes) + `]`
		if status, code, _ := refusal(t, f.importBody(t, importJSON(file, false, false))); status != http.StatusRequestEntityTooLarge || code != wire.CodeOverridesTooLarge {
			t.Errorf("import = %d %s, want 413 overrides_too_large", status, code)
		}
	})

	t.Run("a file of 4 MiB is read", func(t *testing.T) {
		f := newOverridesFixture(t)
		file := `[` + akiraRecord + strings.Repeat(" ", overrides.MaxFileBytes-len(akiraRecord)-2) + `]`
		if got := decodeAs[wire.OverridesImported](t, f.importBody(t, importJSON(file, false, false))); got.Added != 1 {
			t.Errorf("imported = %+v, want one added", got)
		}
	})

	t.Run("a 4 MiB array of zeros is refused without decoding each element", func(t *testing.T) {
		f := newOverridesFixture(t)
		const elements = overrides.MaxFileBytes/2 - 1
		body := importJSON(`[`+strings.Repeat("0,", elements-1)+`0]`, false, false)
		var before, after runtime.MemStats
		runtime.ReadMemStats(&before)
		w := f.importBody(t, body)
		runtime.ReadMemStats(&after)
		env := decodeEnvelope(t, w.Body)
		if w.Code != http.StatusBadRequest || env.Code != wire.CodeOverridesInvalid || len(env.Fields) != 1 || env.Fields[0].Path != "overrides" {
			t.Fatalf("import = %d %s %+v, want 400 overrides_invalid naming the file", w.Code, env.Code, env.Fields)
		}
		// Each decode stage holds a copy or two of the body; a tree of its
		// elements costs tens of bytes per body byte.
		limit := uint64(16 * len(body))
		if got := after.TotalAlloc - before.TotalAlloc; got > limit {
			t.Errorf("the refusal allocated %d bytes, want at most %d for a %d-byte body", got, limit, len(body))
		}
	})
}

func TestOverrideExport(t *testing.T) {
	f := newOverridesFixture(t)
	decodeAs[wire.OverrideSaved](t, f.put(t, 47, 0, `{"anilist_id":47,"tmdb_movies":[149,30],"anidb_id":9}`))
	decodeAs[wire.OverrideSaved](t, f.put(t, 1, 0, bebopRecord))
	w := f.get(t, "/api/overrides/export", nil)
	if w.Code != http.StatusOK || w.Header().Get("Content-Type") != "application/json" ||
		w.Header().Get("Content-Disposition") != `attachment; filename="overrides.json"` {
		t.Fatalf("export = %d %v, want 200 as an overrides.json attachment", w.Code, w.Header())
	}
	exported := w.Body.String()
	p, err := overrides.Parse([]byte(exported))
	if err != nil || len(p.Refused) != 0 {
		t.Fatalf("the export does not parse: %v %+v", err, p.Refused)
	}
	if ids := []int{p.Records[0].AniListID, p.Records[1].AniListID}; !slices.Equal(ids, []int{1, 47}) {
		t.Errorf("exported ids = %v, want [1 47]", ids)
	}
	t.Run("the export round-trips through the import", func(t *testing.T) {
		g := newOverridesFixture(t)
		decodeAs[wire.OverrideSaved](t, g.put(t, 99, 0, `{"anilist_id":99,"tmdb_movies":[1]}`))
		got := decodeAs[wire.OverridesImported](t, g.importBody(t, importJSON(exported, true, false)))
		if got.Added != 2 || got.Removed != 1 {
			t.Errorf("imported = %+v, want two added, one removed", got)
		}
		mappings := func(rows []wire.OverrideRow) []string {
			var out []string
			for _, r := range rows {
				b, _ := json.Marshal(r.Override.Mapping)
				out = append(out, strconv.FormatInt(int64(r.ALID), 10)+string(b))
			}
			return out
		}
		if have, want := mappings(g.list(t)), mappings(f.list(t)); !slices.Equal(have, want) {
			t.Errorf("imported %v, want %v", have, want)
		}
		if again := g.get(t, "/api/overrides/export", nil).Body.String(); again != exported {
			t.Errorf("re-export =\n%s\nwant\n%s", again, exported)
		}
	})
}

// A key a record does not have is refused as unknown, at the record: the key
// itself can be anything somebody pasted, so only version 2's are named.
func TestOverrideRefusalCodes(t *testing.T) {
	for key, want := range map[string]string{"imdb_ids": "record.imdb_ids unknown", "type": "record.type unknown", "parts": "record unknown", "AniList_ID": "record unknown"} {
		t.Run(key, func(t *testing.T) {
			f := newOverridesFixture(t)
			w := f.put(t, 1, 0, `{"anilist_id":1,"tvdb_id":76885,"season_kind":"absent","`+key+`":1}`)
			body := w.Body.String()
			if _, _, fields := refusal(t, w); !slices.Equal(fields, []string{want}) || want == "record unknown" && strings.Contains(body, key) {
				t.Errorf("fields = %v in %s, want %s", fields, body, want)
			}
		})
	}
}

func (f *overridesFixture) previewDraft(t *testing.T, id int, record string) *httptest.ResponseRecorder {
	t.Helper()
	return f.send(t, http.MethodPost, "/api/overrides/"+strconv.Itoa(id)+"/preview", "", `{"record":`+record+`}`)
}

func TestOverridePreview(t *testing.T) {
	sonarr, radarr := view.Key{Arr: "sonarr", AniListID: 1}, view.Key{Arr: "radarr", AniListID: 1}
	season := func(n int, verdict, action string) view.Copy {
		return view.Copy{Shape: view.ShapeJudged, Item: 501, Judged: view.Judged{
			Verdict: verdict, Action: action, MatchedBy: "mapping", Scope: view.Scope{Kind: "season", Season: n},
		}}
	}
	film := view.Copy{Shape: view.ShapeJudged, Item: 9, Judged: view.Judged{Verdict: "have_best", Action: "none_at_best", MatchedBy: "mapping"}}

	t.Run("the draft reaches the judgement as the override rules read it", func(t *testing.T) {
		f := newOverridesFixture(t)
		decodeAs[wire.OverridePreview](t, f.previewDraft(t, 1, bebopRecord))
		want := mapping.Record{AniListID: 1, TvdbID: 76885, SeasonKind: mapping.SeasonPresent, SeasonTvdb: 1}
		if len(f.drafts) != 1 || !slices.Equal(f.drafts[0].TmdbMovies, want.TmdbMovies) ||
			f.drafts[0].AniListID != want.AniListID || f.drafts[0].TvdbID != want.TvdbID ||
			f.drafts[0].SeasonKind != want.SeasonKind || f.drafts[0].SeasonTvdb != want.SeasonTvdb {
			t.Errorf("drafts judged = %+v, want one %+v", f.drafts, want)
		}
	})

	t.Run("each copy whose judgement moves, Sonarr first, with before and after", func(t *testing.T) {
		f := newOverridesFixture(t)
		f.preview = scout.Preview{
			Before: map[view.Key]view.Copy{sonarr: season(1, "have_alt", "better_release"), radarr: film},
			After:  map[view.Key]view.Copy{sonarr: season(2, "no_file", ""), radarr: film},
		}
		got := decodeAs[wire.OverridePreview](t, f.previewDraft(t, 1, bebopRecord))
		if len(got.Copies) != 1 {
			t.Fatalf("copies = %+v, want the Sonarr copy alone", got.Copies)
		}
		c := got.Copies[0]
		if c.Arr != wire.ArrSonarr || c.Before == nil || c.After == nil {
			t.Fatalf("copy = %+v, want Sonarr with both sides", c)
		}
		if c.Before.Scope.Season != 1 || c.Before.Action != wire.ActionBetterRelease || c.Before.Verdict != wire.VerdictHaveAlt {
			t.Errorf("before = %+v, want season 1 have_alt better_release", *c.Before)
		}
		if c.After.Scope.Season != 2 || c.After.Verdict != wire.VerdictNoFile || c.After.Action != "" || c.After.Item != 501 {
			t.Errorf("after = %+v, want season 2 no_file on item 501", *c.After)
		}
	})

	t.Run("a copy only one side holds is absent on the other", func(t *testing.T) {
		f := newOverridesFixture(t)
		f.preview = scout.Preview{
			Before: map[view.Key]view.Copy{sonarr: season(1, "have_alt", "better_release")},
			After:  map[view.Key]view.Copy{radarr: film},
		}
		got := decodeAs[wire.OverridePreview](t, f.previewDraft(t, 1, bebopRecord))
		if len(got.Copies) != 2 {
			t.Fatalf("copies = %+v, want both", got.Copies)
		}
		if s := got.Copies[0]; s.Arr != wire.ArrSonarr || s.Before == nil || s.After != nil {
			t.Errorf("Sonarr = %+v, want a before and no after", s)
		}
		if r := got.Copies[1]; r.Arr != wire.ArrRadarr || r.Before != nil || r.After == nil || r.After.Verdict != wire.VerdictHaveBest {
			t.Errorf("Radarr = %+v, want no before and a have_best after", r)
		}
	})

	t.Run("a draft that moves nothing answers no copy", func(t *testing.T) {
		f := newOverridesFixture(t)
		same := map[view.Key]view.Copy{sonarr: season(1, "have_alt", "better_release")}
		f.preview = scout.Preview{Before: same, After: same}
		w := f.previewDraft(t, 1, bebopRecord)
		if got := decodeAs[wire.OverridePreview](t, w); got.Copies == nil || len(got.Copies) != 0 {
			t.Errorf("copies = %#v, want an empty list", got.Copies)
		}
	})

	t.Run("a draft the override rules refuse answers as a save does and judges nothing", func(t *testing.T) {
		cases := []struct {
			name, record, field string
			code                errcode.Code
		}{
			{"the retired imdb_ids", `{"anilist_id":1,"imdb_ids":["tt1"]}`, "record.imdb_ids unknown", wire.CodeOverridesInvalid},
			{"a type key", `{"anilist_id":1,"type":"tv","tvdb_id":76885}`, "record.type unknown", wire.CodeOverridesInvalid},
			{"a repeated key", `{"anilist_id":1,"tmdb_movies":[1],"tmdb_movies":[2]}`, "record malformed", httpwire.CodeBadBody},
			{"another AniList id", `{"anilist_id":2,"tmdb_movies":[1]}`, "record.anilist_id malformed", wire.CodeOverridesInvalid},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				f := newOverridesFixture(t)
				code, ec, fields := refusal(t, f.previewDraft(t, 1, tc.record))
				if code != http.StatusBadRequest || ec != tc.code || !slices.Equal(fields, []string{tc.field}) {
					t.Errorf("answer = %d %s %v, want 400 %s [%s]", code, ec, fields, tc.code, tc.field)
				}
				if len(f.drafts) != 0 {
					t.Errorf("a refused draft was judged: %+v", f.drafts)
				}
			})
		}
	})

	t.Run("a preview writes nothing", func(t *testing.T) {
		f := newOverridesFixture(t)
		before := f.list(t)
		decodeAs[wire.OverridePreview](t, f.previewDraft(t, 1, bebopRecord))
		if after := f.list(t); len(before) != 0 || len(after) != 0 {
			t.Errorf("overrides after a preview = %+v, want none", after)
		}
	})
}

// TestARecordThatLeadsNowhereIsNamed: the preview, the save, the same save sent again and
// both kinds of import name an entry whose record has neither a series nor a film. It is
// saved all the same.
func TestARecordThatLeadsNowhereIsNamed(t *testing.T) {
	const nowhere = `{"anilist_id":1,"season_kind":"present","season_tvdb":2}`
	f := newOverridesFixture(t)
	want := func(what string, got []wire.ALID, ids ...wire.ALID) {
		t.Helper()
		if !slices.Equal(got, ids) {
			t.Errorf("%s names %v as leading nowhere, want %v", what, got, ids)
		}
	}
	draft := func(id, record string) wire.OverridePreview {
		return decodeAs[wire.OverridePreview](t, f.send(t, http.MethodPost, "/api/overrides/"+id+"/preview", "", `{"record":`+record+`}`))
	}
	want("the preview", draft("1", nowhere).Unmapped, 1)
	want("the preview of a film", draft("47", akiraRecord).Unmapped)
	want("the save", decodeAs[wire.OverrideSaved](t, f.put(t, 1, 0, nowhere)).Unmapped, 1)
	want("the save of a series", decodeAs[wire.OverrideSaved](t, f.put(t, 1, 1, bebopRecord)).Unmapped)
	for _, dry := range []string{"true", "false"} {
		body := `{"overrides":[` + nowhere + `,` + akiraRecord + `,{"anilist_id":9}],"replace":false,"dry_run":` + dry + `}`
		want("the import, dry "+dry, decodeAs[wire.OverridesImported](t, f.importBody(t, body)).Unmapped, 1, 9)
	}
	if n := len(f.list(t)); n != 3 {
		t.Errorf("%d overrides stored, want all three", n)
	}
}
