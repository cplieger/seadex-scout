package main

import (
	"log/slog"
	"maps"
	"slices"
	"testing"
	"time"

	"github.com/cplieger/go/core/slogx/capture"
	"github.com/cplieger/seadex-scout/internal/passes"
	"github.com/cplieger/seadex-scout/internal/settings"
	"github.com/cplieger/seadex-scout/internal/store"
	"github.com/cplieger/seadex-scout/internal/view"
)

// TestAFullCheckSumsUpTheLibrary: one INFO line with the copies at each judgement, the
// titles, what there is to do without what the owner put aside, what each feed offers, how
// SeaDex's entries reached the arrs, and which titles came, went and changed.
// A quick check and one that compared nothing write none.
func TestAFullCheckSumsUpTheLibrary(t *testing.T) {
	const line = "library summary"
	rec := capture.Default(t)
	up := newUpstreamFakes(t)
	p := newPassHarness(t, up, harnessOptions{feed: true})
	serveFactsLibrary(t, up, p.clock.now(), false)
	sum := func() map[string]string {
		t.Helper()
		for _, r := range slices.Backward(rec.Records()) {
			if r.Message != line {
				continue
			}
			if r.Level != slog.LevelInfo {
				t.Errorf("the line is at %v, want INFO", r.Level)
			}
			got := map[string]string{}
			r.Attrs(func(a slog.Attr) bool {
				if v := a.Value.String(); v != "0" && a.Key != "actor" && a.Key != "run_id" {
					got[a.Key] = v
				}
				return true
			})
			return got
		}
		return nil
	}
	want := map[string]string{
		"have_best": "1", "have_unlisted": "2", "withheld": "1", "not_on_seadex": "1",
		"anime": "5", "all_best": "1", "all_best_or_alt": "1", "upgrades": "1", "manual_review": "1",
		"mapped": "4", "sonarr_mapped": "4", "added": "5",
	}

	p.runExecuted(t, passes.KindFull)
	if got := sum(); !maps.Equal(got, want) {
		t.Errorf("the summary = %v, want %v", got, want)
	}
	p.clock.advance(time.Hour)
	p.runExecuted(t, passes.KindQuick)
	if n := rec.CountExact(line); n != 1 {
		t.Errorf("%d summaries after a quick check, want the full check's one", n)
	}

	p.saveSettings(t, &settings.Filters{Ignore: settings.Ignored{2}})
	p.write(t, func(tx *store.Tx) error {
		mixed := view.Key{Arr: "sonarr", AniListID: 3}
		c, _, err := p.deps.schema.view.Get(tx.Read(), mixed)
		if err != nil {
			return err
		}
		return p.deps.schema.triage.Dismiss(tx, mixed, c.ReleaseKey(), p.clock.now())
	})
	p.clock.advance(time.Hour)
	series := slices.Clone(up.series)
	series[1].Files = slices.Clone(series[1].Files)
	series[1].Files[0].Group = "someone else"
	up.setSeries(append(series[1:], fakeSeries{Title: "New here", ID: 90, TVDBID: 9000, Files: []fakeFile{{Path: "New here - 01.mkv", Group: "new", Season: 1, Episodes: []int{1}, Size: gib}}})...)
	p.runExecuted(t, passes.KindFull)
	want["added"], want["removed"], want["changed"], want["anime"] = "1", "1", "1", "4"
	for _, gone := range []string{"have_best", "all_best", "all_best_or_alt"} {
		delete(want, gone)
	}
	delete(want, "upgrades")
	delete(want, "manual_review")
	if got := sum(); !maps.Equal(got, want) {
		t.Errorf("the summary once the two are put aside = %v, want %v", got, want)
	}

	up.failLists(500, 500, 500)
	p.clock.advance(time.Hour)
	p.runExecuted(t, passes.KindFull)
	if n := rec.CountExact(line); n != 2 {
		t.Errorf("%d summaries after a check that compared nothing, want still two", n)
	}
}
