package app

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"testing"

	"github.com/cplieger/go/api"
	"github.com/cplieger/seadex-scout/internal/mapping"
	"github.com/cplieger/seadex-scout/internal/seadex"
)

func (h *house) save(t *testing.T, c correction) judged {
	t.Helper()
	j, err := h.changeCorrections(t.Context(), []mapping.Record{c.record()}, nil)
	if err != nil {
		t.Fatal(err)
	}
	return j
}

func verdictsOf(list []Title) []string {
	out := []string{}
	for i := range list {
		out = append(out, list[i].Name+" "+string(list[i].Verdict))
	}
	return out
}

func refusal(err error) string {
	if e, ok := errors.AsType[*api.Error](err); ok {
		return e.Code.Name
	}
	return ""
}

// TestACorrectionCountsAtOnce: entry 2 is said to be Show 01, whose files are
// SeaDex's best for entry 1 alone. Trying it changes nothing; saving it changes
// the line of the entry at once, and a full check and a restart keep it.
func TestACorrectionCountsAtOnce(t *testing.T) {
	h := newHouse(t)
	fix := correction{AniListID: 2, TvdbID: 1001, SeasonTvdb: 1, SeasonKind: "present"}
	before, after := []string{"Show 02 have_unlisted"}, []string{"Show 01 have_unlisted"}

	if _, err := h.tryCorrection(t.Context(), fix.record()); refusal(err) != noEntry.Name {
		t.Errorf("tried before the first check: %v", err)
	}
	h.check(t, "")
	tried, err := h.tryCorrection(t.Context(), fix.record())
	if err != nil || !slices.Equal(verdictsOf(tried.Before), before) || !slices.Equal(verdictsOf(tried.After), after) {
		t.Errorf("tried: %q to %q, %v; want %q to %q", verdictsOf(tried.Before), verdictsOf(tried.After), err, before, after)
	}
	now := func(when string, want []string) {
		t.Helper()
		var got []Title
		for _, x := range h.list(t, 50, "").Items {
			if x.AniListID == 2 || x.Name == "Show 02" {
				got = append(got, x)
			}
		}
		if !slices.Equal(verdictsOf(got), want) {
			t.Errorf("%s: %q, want %q", when, verdictsOf(got), want)
		}
	}
	now("after a try", before)
	if j := h.save(t, fix); !slices.Equal(verdictsOf(j.After), after) {
		t.Errorf("saved: %q", verdictsOf(j.After))
	}
	now("after the save", after)
	h.check(t, "")
	now("after a full check", after)
	h.reopen(t)
	now("after a restart", after)
	if _, err := h.changeCorrections(t.Context(), nil, []int{2}); err != nil {
		t.Fatal(err)
	}
	now("taken back", before)
	if _, err := h.changeCorrections(t.Context(), nil, []int{2}); refusal(err) != noCorrection.Name {
		t.Errorf("taken back twice: %v", err)
	}
}

// TestACheckBeforeACorrectionDoesNotCount: it would put the old line back.
func TestACheckBeforeACorrectionDoesNotCount(t *testing.T) {
	h := newHouse(t)
	h.check(t, "")
	real := h.outside.seadex
	h.outside.seadex = func(ctx context.Context) ([]seadex.Entry, error) {
		h.save(t, correction{AniListID: 2, TvdbID: 1001, SeasonTvdb: 1})
		return real(ctx)
	}
	h.check(t, missSettings)
	h.outside.seadex = real
	h.check(t, "")
}

// TestCorrectionsComeInAsTheyGoOut: what the list gives, the import takes, and
// so it does the file of version 2.
func TestCorrectionsComeInAsTheyGoOut(t *testing.T) {
	h := newHouse(t)
	h.check(t, "")
	old := `[{"anilist_id":2,"tvdb_id":1001,"season_tvdb":1,"season_kind":"present"},{"anilist_id":77,"tmdb_movies":[5]}]`
	var in []correction
	if err := json.Unmarshal([]byte(old), &in); err != nil {
		t.Fatal(err)
	}
	put := func(from []correction) {
		t.Helper()
		var records []mapping.Record
		for i := range from {
			records = append(records, from[i].record())
		}
		if _, err := h.changeCorrections(t.Context(), records, nil); err != nil {
			t.Fatal(err)
		}
	}
	put(in)
	out, err := h.listCorrections(t.Context(), struct{}{})
	if err != nil || len(out.Items) != 2 {
		t.Fatalf("list = %+v, %v", out.Items, err)
	}
	if m := out.Items[0].Map; m == nil || m.TvdbID != 1002 || out.Items[1].Map != nil {
		t.Errorf("the map says %+v and %+v, want TVDB 1002 and nothing", m, out.Items[1].Map)
	}
	var again []correction
	for i := range out.Items {
		again = append(again, out.Items[i].correction)
	}
	if a, _ := json.Marshal(again); string(a) != old {
		t.Errorf("given out as %s, want %s", a, old)
	}
	put(again)
	if err := (&correction{AniListID: 3, SeasonTvdb: 1}).check(""); err == nil {
		t.Error("a correction that names no series and no film was taken")
	}
}
