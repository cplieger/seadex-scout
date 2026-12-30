package main

import (
	"encoding/json"
	"fmt"
	"maps"
	"net/http"
	"slices"
	"testing"

	"github.com/cplieger/seadex-scout/internal/library"
	"github.com/cplieger/seadex-scout/internal/passes"
	"github.com/cplieger/seadex-scout/internal/store"
	"github.com/cplieger/seadex-scout/internal/wire"
)

// secondSeasonID is an entry on season 2 of series 2.
const secondSeasonID = 7

// watchedFixture serves series 2 with its second season off and its special
// on, series 3 off, movie 1001 off and movie 1002 on, each held in a release
// SeaDex does not list.
func watchedFixture(t *testing.T, p *passHarness) {
	t.Helper()
	f := libraryFixture{entries: map[int]int64{2: 100, 3: 100, specialID: 100, secondSeasonID: 100, 1001: 100, 1002: 100}}
	up := p.up
	f.serve(t, up, p.clock.now())
	doc := fixtureDocument([]int{2, 3, 1001, 1002})
	up.setMapping(t, placedDocument(specialDocument(doc), secondSeasonID, 2))
	file := func(id, season int) fakeFile {
		c := fixtureCopy{ID: id, Group: otherGroup}
		return fakeFile{Path: fmt.Sprintf("%s - S%02dE01 [%s].mkv", c.title(), season, otherGroup), Group: otherGroup, Season: season, Episodes: []int{1}, Size: 70}
	}
	var eps []fakeEpisode
	for i, season := range []int{0, 1, 2} {
		eps = append(eps, fakeEpisode{ID: 20 + i, Season: season, Number: 1, FileID: fileID(2, i)})
	}
	up.setSeries(
		fakeSeries{ID: 2, TVDBID: 200, Title: "Series 2", OffSeasons: []int{2}, Files: []fakeFile{file(2, 0), file(2, 1), file(2, 2)}, Episodes: eps},
		fakeSeries{ID: 3, TVDBID: 300, Title: "Series 3", Off: true, Files: []fakeFile{file(3, 1)}},
	)
	off, on := file(1001, 0), file(1002, 0)
	up.setMovies(
		fakeMovie{ID: 1001, TMDBID: 10010, Title: "Movie 1001", File: &off, Off: true},
		fakeMovie{ID: 1002, TMDBID: 10020, Title: "Movie 1002", File: &on},
	)
}

// watched is each row of GET /api/library?query by its id: its monitored
// field as sent, "absent" without one.
func (p *passHarness) watched(t *testing.T, c credential, query string) map[string]string {
	t.Helper()
	lib := decodeAnswer[struct {
		Items []struct {
			Monitored json.RawMessage `json:"monitored"`
			ID        string          `json:"id"`
			Action    string          `json:"action"`
		} `json:"items"`
	}](t, query, p.call(t, c, http.MethodGet, "/api/library?"+query, nil), http.StatusOK)
	out := map[string]string{}
	for _, it := range lib.Items {
		if it.Action != "better_release" {
			t.Errorf("%s: %s is %s, want a better release whatever its switch says", query, it.ID, it.Action)
		}
		if out[it.ID] = string(it.Monitored); it.Monitored == nil {
			out[it.ID] = "absent"
		}
	}
	return out
}

// TestLibrarySaysWhatTheArrsWatch: each copy says whether its arr watches it,
// a switch turned in the arr reaches the copy with the next full check
// without starting its state anew, and a title read before the switches were
// is neither monitored nor not.
func TestLibrarySaysWhatTheArrsWatch(t *testing.T) {
	t.Parallel()
	p := newPassHarness(t, newUpstreamFakes(t), harnessOptions{})
	watchedFixture(t, p)
	if rep := p.run(t.Context(), passes.KindFull); rep.Failed || len(rep.Skipped) != 0 {
		t.Fatalf("the full check = %+v, want a clean pass", rep)
	}
	key := p.ownerKey(t, reading...)
	want := map[string]string{
		"2:sonarr": "true", "7:sonarr": "false", "6:sonarr": "true", "3:sonarr": "false", "1001:radarr": "false", "1002:radarr": "true",
	}
	check := func(what string) {
		t.Helper()
		if got := p.watched(t, key, ""); !maps.Equal(got, want) {
			t.Errorf("%s: monitored = %v, want %v", what, got, want)
		}
		counts := decodeAnswer[wire.LibraryCounts](t, "counts", p.call(t, key, http.MethodGet, "/api/library/counts", nil), http.StatusOK)
		for v, says := range map[wire.Flag]string{wire.FlagOn: "true", wire.FlagOff: "false"} {
			kept := maps.Clone(want)
			maps.DeleteFunc(kept, func(_, m string) bool { return m != says })
			if got := p.watched(t, key, "monitored="+string(v)); !maps.Equal(got, kept) || int(counts.Facets.Monitored[v]) != len(kept) {
				t.Errorf("%s: monitored=%s keeps %v and counts %d, want %v", what, v, got, counts.Facets.Monitored[v], kept)
			}
		}
	}
	check("first")
	entry := decodeAnswer[struct {
		Copies []struct {
			Monitored *bool `json:"monitored"`
		} `json:"copies"`
	}](t, "the entry", p.call(t, key, http.MethodGet, "/api/entries/7", nil), http.StatusOK)
	if len(entry.Copies) != 1 || entry.Copies[0].Monitored == nil || *entry.Copies[0].Monitored {
		t.Errorf("entry 7 = %+v, want one copy with monitored false", entry.Copies)
	}

	before := p.copies(t)
	p.up.mu.Lock()
	p.up.series[0].OffSeasons = []int{0}
	p.up.movies[0].Off = false
	p.up.mu.Unlock()
	if rep := p.run(t.Context(), passes.KindFull); rep.Failed {
		t.Fatalf("the second full check = %+v", rep)
	}
	want["7:sonarr"], want["6:sonarr"], want["1001:radarr"] = "true", "false", "true"
	check("after the switches were turned")
	for k, c := range p.copies(t) {
		if c.StateSeq != before[k].StateSeq || c.LastChange != before[k].LastChange {
			t.Errorf("%v began a new state, %s, with its switch", k, c.LastChange)
		}
	}

	for _, arr := range []string{library.ArrSonarr, library.ArrRadarr} {
		items := p.libraryItems(t, arr)
		p.write(t, func(tx *store.Tx) error {
			for _, id := range slices.Sorted(maps.Keys(items)) {
				it := items[id]
				it.Monitored = nil
				if err := p.deps.schema.inputs.PutLibraryItem(tx, &it); err != nil {
					return err
				}
			}
			return nil
		})
	}
	if rep := p.run(t.Context(), passes.KindReevaluate); rep.Failed {
		t.Fatalf("the re-evaluate = %+v", rep)
	}
	for id := range want {
		want[id] = "absent"
	}
	check("before the switches are read")
}
