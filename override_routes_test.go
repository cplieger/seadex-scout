package main

import (
	"encoding/json"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/cplieger/go/errcode"
	"github.com/cplieger/go/httpwire"
	"github.com/cplieger/go/slogx/capture"
	"github.com/cplieger/seadex-scout/internal/mapping"
	"github.com/cplieger/seadex-scout/internal/seedv2"
	"github.com/cplieger/seadex-scout/internal/wire"
)

func TestOverrideRoutes(t *testing.T) {
	up := newUpstreamFakes(t)
	p := newPassHarness(t, up, harnessOptions{})
	_, movie, _, _ := triageFixture(t, p)
	owner := p.ownerSession(t, time.Now())
	target := "/api/v1/overrides/" + strconv.Itoa(movie.AniListID)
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
		if saved.Version != 1 || saved.Seq == 0 || listed(t) {
			t.Errorf("saved = %+v, want version 1 and the movie's copy routed away by the re-judge", saved)
		}
		if o, found := p.storedOverride(t, movie.AniListID); !found || o.Version != 1 {
			t.Errorf("stored override = %+v, %t, want version 1", o, found)
		}
	})

	t.Run("of two saves loaded at one version, one answers 409 stale_version", func(t *testing.T) {
		const id = 4242
		next := `{"record":` + movieOverride(id, 5) + `}`
		codes := make([]int, 2)
		var wg sync.WaitGroup
		for i := range codes {
			r := p.request(t, owner, http.MethodPut, "/api/v1/overrides/"+strconv.Itoa(id), []byte(next))
			r.Header.Set("If-Match", strconv.Quote(p.tagAt(0)))
			wg.Go(func() { codes[i] = p.serveDaemon(r).Code })
		}
		wg.Wait()
		slices.Sort(codes)
		if !slices.Equal(codes, []int{http.StatusOK, http.StatusPreconditionFailed}) {
			t.Errorf("concurrent saves = %v, want one 200 and one 412", codes)
		}
	})

	t.Run("a removal re-judges, and the import puts the override back", func(t *testing.T) {
		r := p.request(t, owner, http.MethodDelete, target, nil)
		r.Header.Set("If-Match", strconv.Quote(p.tagAt(1)))
		removed := decodeAnswer[wire.OverrideRemoved](t, "DELETE "+target, p.serveDaemon(r), http.StatusOK)
		if removed.Changed != 1 || removed.Seq == 0 || !listed(t) {
			t.Errorf("removed = %+v, want the movie's copy judged again", removed)
		}
		file := `[` + movieOverride(movie.AniListID, movedTMDB(movie.AniListID)) + `]`
		w := p.call(t, owner, http.MethodPost, "/api/v1/overrides/import", []byte(`{"overrides":`+file+`,"replace":false,"dry_run":false}`))
		got := decodeAnswer[wire.OverridesImported](t, "POST /api/v1/overrides/import", w, http.StatusOK)
		if got.Added != 1 || got.Seq == 0 || listed(t) {
			t.Errorf("imported = %+v, want one added and the movie's copy routed away", got)
		}
	})
}

// asOwner is a pass harness over v's daemon and a session of its owner,
// whom it sets up through the composed service.
func (v *v2Daemon) asOwner(t harnessT) (*passHarness, credential) {
	t.Helper()
	p := &passHarness{c: v.c}
	return p, p.ownerSession(t, time.Now())
}

// The seed reads overrides.json as v2 did and refuses with its own two codes,
// while an import of the same file answers the editor's strict refusals.
func TestOverrideImportAndSeedRefusals(t *testing.T) {
	file := `[{"anilist_id": 21, "tvdb_id": 81797, "season_kind": "present", "season_tvdb": 1},
		{"anilist_id": 7, "imdb_ids": ["tt1"]},
		{"anilist_id": 9, "type": "tv", "tvdb_id": 76885},
		{"anilist_id": 0},
		"not a record"]`
	dir, up := t.TempDir(), newUpstreamFakes(t)
	v2Dir(t, dir, up, map[string]string{"config.yaml": v2Config(up.prowlarr.URL), "overrides.json": file})
	lines := capture.Default(t)
	v := startV2(t, dir, up, map[string]string{"SONARR_URL": up.sonarr.URL}, harnessOptions{})
	defer v.close(t)

	refused, _ := lines.AttrValueExact("v2 seed applied", "refused")
	for _, want := range []string{
		"overrides[1].imdb_ids:" + seedv2.CodeRetiredKey, "overrides[2].season_kind:" + seedv2.CodeSeasonRequired,
		"overrides[3].anilist_id:" + mapping.OverrideInvalid, "overrides[4]:" + mapping.OverrideMalformed,
	} {
		if !strings.Contains(refused, want) {
			t.Errorf("the seed's line refused %s, want it to name %s", refused, want)
		}
	}

	body, err := json.Marshal(wire.OverridesImport{Overrides: json.RawMessage(file)})
	if err != nil {
		t.Fatal(err)
	}
	p, owner := v.asOwner(t)
	w := p.call(t, owner, http.MethodPost, "/api/v1/overrides/import", body)
	var env httpwire.Envelope
	if err := json.Unmarshal(w.Body.Bytes(), &env); err != nil || w.Code != http.StatusBadRequest || env.Code != wire.CodeOverridesInvalid {
		t.Fatalf("import = %d %s, want 400 overrides_invalid", w.Code, w.Body)
	}
	var imported []string
	for _, f := range env.Fields {
		imported = append(imported, f.Path+" "+string(f.Code))
	}
	slices.Sort(imported)
	malformed := string(errcode.FieldMalformed)
	wantImported := []string{
		"overrides[1].imdb_ids " + malformed, "overrides[2].type " + malformed,
		"overrides[3].anilist_id " + malformed, "overrides[4] " + malformed,
	}
	if !slices.Equal(imported, wantImported) {
		t.Errorf("the import refused %v, want %v", imported, wantImported)
	}

	t.Run("the seeded override carries no mark of the seed", func(t *testing.T) {
		w := p.call(t, owner, http.MethodGet, "/api/v1/overrides", nil)
		var got wire.Overrides
		if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil || w.Code != http.StatusOK {
			t.Fatalf("GET /api/v1/overrides = %d %s", w.Code, w.Body)
		}
		if len(got.Overrides) != 1 || got.Overrides[0].ALID != 21 {
			t.Errorf("overrides = %+v, want AniList 21's", got.Overrides)
		}
		if strings.Contains(w.Body.String(), "from_seed") {
			t.Errorf("GET /api/v1/overrides = %s, want no from_seed field", w.Body)
		}
	})
}
