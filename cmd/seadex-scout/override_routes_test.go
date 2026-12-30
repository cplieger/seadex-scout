package main

import (
	"encoding/json"
	"net/http"
	"slices"
	"strconv"
	"sync"
	"testing"
	"time"

	"github.com/cplieger/go/core/errcode"
	"github.com/cplieger/go/httpwire"
	"github.com/cplieger/seadex-scout/internal/wire"
)

func TestOverrideRoutes(t *testing.T) {
	t.Parallel()
	up := newUpstreamFakes(t)
	p := newPassHarness(t, up, harnessOptions{})
	_, movie, _, _ := triageFixture(t, p)
	owner := p.ownerSession(t, time.Now())
	target := "/api/overrides/" + strconv.Itoa(movie.AniListID)
	body := `{"record":` + movieOverride(movie.AniListID, movedTMDB(movie.AniListID)) + `}`
	copyID := strconv.Itoa(movie.AniListID) + ":" + movie.Arr
	listed := func(t *testing.T) bool {
		t.Helper()
		return slices.ContainsFunc(p.libraryCopies(t, owner), func(c wire.LibraryCopy) bool { return c.ID == copyID })
	}

	t.Run("a preview judges the draft in memory and writes nothing", func(t *testing.T) {
		w := p.call(t, owner, http.MethodPost, target+"/preview", []byte(body))
		got := decodeAnswer[wire.OverridePreview](t, "POST "+target+"/preview", w, http.StatusOK)
		want := wire.Arr(movie.Arr)
		if len(got.Copies) != 1 || got.Copies[0].Arr != want || got.Copies[0].Before == nil || got.Copies[0].After != nil {
			t.Errorf("preview = %+v, want the %s copy routed away", got.Copies, want)
		}
		if _, found := p.storedOverride(t, movie.AniListID); found || !listed(t) {
			t.Errorf("after the preview: override stored %t, copy listed %t; want nothing written", found, listed(t))
		}
	})

	t.Run("a save re-judges the entry's copies in its own transaction", func(t *testing.T) {
		saved := decodeAnswer[wire.OverrideSaved](t, "PUT "+target, p.putVersioned(t, owner, target, 0, body), http.StatusOK)
		if saved.Version != 1 || saved.Seq == nil || *saved.Seq == 0 || listed(t) {
			t.Errorf("saved = %+v, want version 1 and the movie's copy routed away by the re-judge", saved)
		}
		if o, found := p.storedOverride(t, movie.AniListID); !found || o.Version != 1 {
			t.Errorf("stored override = %+v, %t, want version 1", o, found)
		}
	})

	t.Run("of two saves loaded at one version, one answers 409 stale_version", func(t *testing.T) {
		const id = 4242
		codes := make([]int, 2)
		var wg sync.WaitGroup
		for i := range codes {
			next := `{"record":` + movieOverride(id, 5+i) + `}` // two people's
			r := p.request(t, owner, http.MethodPut, "/api/overrides/"+strconv.Itoa(id), []byte(next))
			r.Header.Set("If-Match", strconv.Quote(p.tagOf(t, r.URL.Path, 0)))
			wg.Go(func() { codes[i] = p.serveDaemon(t, r).Code })
		}
		wg.Wait()
		slices.Sort(codes)
		if !slices.Equal(codes, []int{http.StatusOK, http.StatusPreconditionFailed}) {
			t.Errorf("concurrent saves = %v, want one 200 and one 412", codes)
		}
	})

	t.Run("a removal re-judges, and the import puts the override back", func(t *testing.T) {
		r := p.request(t, owner, http.MethodDelete, target, nil)
		r.Header.Set("If-Match", strconv.Quote(p.tagOf(t, r.URL.Path, 1)))
		if w := p.serveDaemon(t, r); w.Code != http.StatusNoContent || !listed(t) {
			t.Errorf("DELETE %s = %d %s, copy listed %t; want 204 and the movie's copy judged again", target, w.Code, w.Body, listed(t))
		}
		file := `[` + movieOverride(movie.AniListID, movedTMDB(movie.AniListID)) + `]`
		w := p.call(t, owner, http.MethodPost, "/api/overrides/import", []byte(`{"overrides":`+file+`,"replace":false,"dry_run":false}`))
		got := decodeAnswer[wire.OverridesImported](t, "POST /api/overrides/import", w, http.StatusOK)
		if got.Added != 1 || got.Seq == 0 || listed(t) {
			t.Errorf("imported = %+v, want one added and the movie's copy routed away", got)
		}
	})
}

// An import refuses each record it cannot take by its place in the file, a key
// of the older app's file too.
func TestOverrideImportRefusals(t *testing.T) {
	t.Parallel()
	file := `[{"anilist_id": 21, "tvdb_id": 81797, "season_kind": "present", "season_tvdb": 1},
		{"anilist_id": 7, "imdb_ids": ["tt1"]},
		{"anilist_id": 9, "type": "tv", "tvdb_id": 76885},
		{"anilist_id": 0},
		"not a record"]`
	body, err := json.Marshal(wire.OverridesImport{Overrides: json.RawMessage(file)})
	if err != nil {
		t.Fatal(err)
	}
	p := newPassHarness(t, newUpstreamFakes(t), harnessOptions{})
	w := p.call(t, p.ownerSession(t, time.Now()), http.MethodPost, "/api/overrides/import", body)
	var env httpwire.Envelope
	if err := json.Unmarshal(w.Body.Bytes(), &env); err != nil || w.Code != http.StatusBadRequest || env.Code != wire.CodeOverridesInvalid {
		t.Fatalf("import = %d %s, want 400 overrides_invalid", w.Code, w.Body)
	}
	var refused []string
	for _, f := range env.Fields {
		refused = append(refused, f.Path+" "+string(f.Code))
	}
	slices.Sort(refused)
	want := []string{
		"overrides[1].imdb_ids " + string(errcode.FieldUnknown), "overrides[2].type " + string(errcode.FieldUnknown),
		"overrides[3].anilist_id " + string(errcode.FieldRequired), "overrides[4] " + string(errcode.FieldMalformed),
	}
	if !slices.Equal(refused, want) {
		t.Errorf("the import refused %v, want %v", refused, want)
	}
}
