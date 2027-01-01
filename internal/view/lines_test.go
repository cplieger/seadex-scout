package view_test

import (
	"log/slog"
	"maps"
	"strings"
	"testing"

	"github.com/cplieger/go/core/slogx/capture"
	"github.com/cplieger/seadex-scout/internal/store"
	"github.com/cplieger/seadex-scout/internal/store/storetest"
	"github.com/cplieger/seadex-scout/internal/view"
)

// lineOf is the one record named msg, with its level and attributes; it
// fails the test when there is not exactly one.
func lineOf(t *testing.T, rec *capture.Recorder, msg string) (slog.Level, map[string]string) {
	t.Helper()
	var found []slog.Record
	for _, r := range rec.Records() {
		if r.Message == msg {
			found = append(found, r)
		}
	}
	if len(found) != 1 {
		t.Fatalf("%d %q lines, want 1 (lines: %v)", len(found), msg, rec.Messages())
	}
	attrs := map[string]string{}
	found[0].Attrs(func(a slog.Attr) bool {
		attrs[a.Key] = a.Value.String()
		return true
	})
	return found[0].Level, attrs
}

func season(c view.Copy, n int) view.Copy {
	c.Judged.Scope = view.Scope{Kind: "season", Season: n}
	return c
}

func TestCopyLines(t *testing.T) {
	t.Run("an added copy is DEBUG with its state", func(t *testing.T) {
		rec := capture.Default(t)
		f := openStore(t)
		c := season(judged("have_alt", "better_release", "f1", "k1"), 2)
		c.Judged.Offers = []view.Offer{
			{Group: "Erai-raws", Pos: 2, Best: true},
			{Group: "LostYears", Pos: 0},
			{Group: "SubsPlease", Pos: 1, Best: true},
		}
		c.Judged.Holds.Groups = []string{"Judas", "ASW"}
		f.put(t, frieren, c, view.PutOptions{Now: t0})
		level, attrs := lineOf(t, rec, "library.copy.changed")
		want := map[string]string{
			"change": "added", "al_id": "154587", "arr": "sonarr", "season": "2", "title": "Frieren",
			"action": "better_release", "recommended_group": "SubsPlease", "held_groups": "ASW, Judas",
		}
		if level != slog.LevelDebug || !maps.Equal(attrs, want) {
			t.Errorf("line = %v %v, want DEBUG %v", level, attrs, want)
		}
	})
	t.Run("a found finding is INFO", func(t *testing.T) {
		f := openStore(t)
		f.put(t, frieren, judged("have_best", "none_at_best", "", "k1"), view.PutOptions{Now: t0})
		rec := capture.Default(t)
		f.put(t, frieren, judged("have_alt", "better_release", "f1", "k2"), view.PutOptions{Now: t1})
		level, attrs := lineOf(t, rec, "library.copy.changed")
		if level != slog.LevelInfo || attrs["change"] != "found" || attrs["action"] != "better_release" {
			t.Errorf("line = %v %v, want INFO change=found action=better_release", level, attrs)
		}
		if _, ok := attrs["season"]; ok {
			t.Errorf("a copy judged with no season names season %q", attrs["season"])
		}
	})
	t.Run("resolved, cleared and verdict are INFO", func(t *testing.T) {
		f := openStore(t)
		f.put(t, frieren, judged("have_alt", "better_release", "f1", "k1"), view.PutOptions{Now: t0})
		for _, step := range []struct {
			c      view.Copy
			change string
		}{
			{judged("have_best", "none_at_best", "", "k1"), "resolved"},
			{judged("have_alt", "better_release", "f2", "k1"), "found"},
			{judged("have_alt", "none_unobtainable", "", "k1"), "cleared"},
			{judged("unlisted", "none_unobtainable", "", "k1"), "verdict"},
		} {
			rec := capture.Default(t)
			f.put(t, frieren, step.c, view.PutOptions{Now: t1})
			if level, attrs := lineOf(t, rec, "library.copy.changed"); level != slog.LevelInfo || attrs["change"] != step.change {
				t.Errorf("line = %v change=%s, want INFO change=%s", level, attrs["change"], step.change)
			}
		}
	})
	t.Run("hidden and kept are DEBUG", func(t *testing.T) {
		f := openStore(t)
		f.put(t, frieren, judged("have_alt", "better_release", "f1", "k1"), view.PutOptions{Now: t0})
		kept := judged("have_alt", "better_release", "f1", "k1")
		kept.Shape, kept.KeptReason, kept.KeptFrom = view.ShapeKept, "walk_failed", t0
		hidden := view.Copy{Shape: view.ShapeHidden, Item: 42, Title: "Frieren", HiddenReason: "ignored"}
		for _, step := range []struct {
			c      view.Copy
			change string
		}{{kept, "kept"}, {hidden, "hidden"}} {
			rec := capture.Default(t)
			f.put(t, frieren, step.c, view.PutOptions{Now: t1})
			if level, attrs := lineOf(t, rec, "library.copy.changed"); level != slog.LevelDebug || attrs["change"] != step.change {
				t.Errorf("line = %v change=%s, want DEBUG change=%s", level, attrs["change"], step.change)
			}
		}
	})
	t.Run("a write that keeps the state logs nothing", func(t *testing.T) {
		f := openStore(t)
		f.put(t, frieren, judged("have_alt", "better_release", "f1", "k1"), view.PutOptions{Now: t0})
		rec := capture.Default(t)
		renamed := judged("have_alt", "better_release", "f1", "k1")
		renamed.Title = "Sousou no Frieren"
		f.put(t, frieren, renamed, view.PutOptions{Now: t1})
		f.put(t, frieren, renamed, view.PutOptions{Now: t2})
		if n := rec.CountExact("library.copy.changed"); n != 0 {
			t.Errorf("%d library.copy.changed lines, want none for a write that keeps the state", n)
		}
	})
	t.Run("a baseline put logs no copy line", func(t *testing.T) {
		rec := capture.Default(t)
		f := openStore(t)
		f.put(t, frieren, judged("have_alt", "better_release", "f1", "k1"), view.PutOptions{Now: t0, Baseline: true})
		if n := rec.CountExact("library.copy.changed"); n != 0 {
			t.Errorf("%d copy state changed lines at a baseline, want none: the publish logs one baseline judged", n)
		}
	})
	t.Run("upstream text is single-line", func(t *testing.T) {
		rec := capture.Default(t)
		f := openStore(t)
		c := judged("have_alt", "better_release", "f1", "k1")
		c.Title = "Frieren\nlevel=ERROR msg=forged"
		c.Judged.Offers = []view.Offer{{Group: "Sub\u202esPlease", Best: true}}
		c.Judged.Holds.Groups = []string{strings.Repeat("g", 600)}
		f.put(t, frieren, c, view.PutOptions{Now: t0})
		_, attrs := lineOf(t, rec, "library.copy.changed")
		if attrs["title"] != "Frieren level=ERROR msg=forged" || attrs["recommended_group"] != "Sub sPlease" || len(attrs["held_groups"]) > 512 {
			t.Errorf("title %q, recommended_group %q, held_group %d bytes; want single-line text at most 512 bytes",
				attrs["title"], attrs["recommended_group"], len(attrs["held_groups"]))
		}
	})
	t.Run("a removed copy is INFO", func(t *testing.T) {
		f := openStore(t)
		c := judged("have_alt", "better_release", "f1", "k1")
		c.Title = "Frieren\r\n"
		f.put(t, frieren, c, view.PutOptions{Now: t0})
		rec := capture.Default(t)
		del := func() {
			storetest.Write(t, f.st, func(tx *store.Tx) error {
				_, err := f.v.Delete(tx, frieren)
				return err
			})
		}
		del()
		level, attrs := lineOf(t, rec, "library.copy.removed")
		want := map[string]string{"al_id": "154587", "arr": "sonarr", "title": "Frieren  "}
		if level != slog.LevelInfo || !maps.Equal(attrs, want) {
			t.Errorf("line = %v %v, want INFO %v", level, attrs, want)
		}
		del()
		if n := rec.CountExact("library.copy.removed"); n != 1 {
			t.Errorf("%d copy removed lines after deleting a missing copy, want still 1", n)
		}
	})
}

func TestRecommendedGroup(t *testing.T) {
	bests := []view.Offer{{Group: "C", Pos: 2, Best: true}, {Group: "A", Pos: 0}, {Group: "B", Pos: 1, Best: true}}
	for name, tc := range map[string]struct {
		want     string
		headline view.Headline
		offers   []view.Offer
	}{
		"the finding's headline":       {"C", view.Headline{Release: "r3", Group: "C"}, bests},
		"first best in SeaDex's order": {"B", view.Headline{}, bests},
		"no best":                      {"", view.Headline{}, []view.Offer{{Group: "A", Pos: 0}}},
		"none":                         {"", view.Headline{}, nil},
	} {
		t.Run(name, func(t *testing.T) {
			j := view.Judged{Offers: tc.offers, Headline: tc.headline}
			if got := j.RecommendedGroup(); got != tc.want {
				t.Errorf("RecommendedGroup = %q, want %q", got, tc.want)
			}
		})
	}
}
