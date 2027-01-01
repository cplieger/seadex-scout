package main

import (
	"log/slog"
	"maps"
	"net/http"
	"slices"
	"testing"
	"time"

	"github.com/cplieger/animap/mapread"
	"github.com/cplieger/go/core/slogx/capture"
	"github.com/cplieger/seadex-scout/internal/passes"
	"github.com/cplieger/seadex-scout/internal/settings"
	"github.com/cplieger/seadex-scout/internal/store"
	"github.com/cplieger/seadex-scout/internal/view"
)

const summaryLine = "library.summary.counted"

// lastSummary is the last summary's fields that are not 0.
func lastSummary(t *testing.T, rec *capture.Recorder) map[string]string {
	t.Helper()
	for _, r := range slices.Backward(rec.Records()) {
		if r.Message != summaryLine {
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

// TestAFullCheckSumsUpTheLibrary: one INFO line with the copies at each judgement, the
// titles, what there is to do without what the owner put aside, what each feed offers, how
// SeaDex's entries reached the arrs, and which titles came, went and changed.
// A quick check and one that compared nothing write none.
func TestAFullCheckSumsUpTheLibrary(t *testing.T) {
	rec := capture.Default(t)
	up := newUpstreamFakes(t)
	p := newPassHarness(t, up, harnessOptions{feed: true})
	serveFactsLibrary(t, up, p.clock.now(), false)
	sum := func() map[string]string { t.Helper(); return lastSummary(t, rec) }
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
	if n := rec.CountExact(summaryLine); n != 1 {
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
	if n := rec.CountExact(summaryLine); n != 2 {
		t.Errorf("%d summaries after a check that compared nothing, want still two", n)
	}
}

// TestTheSummaryHoldsATitleAgainstItsLastWholeReading: a title counts as changed since the
// last full check that read it, whatever a check that failed or one of a person did between,
// and an entry of a film that Sonarr has too is one mapped entry.
func TestTheSummaryHoldsATitleAgainstItsLastWholeReading(t *testing.T) {
	rec := capture.Default(t)
	up := newUpstreamFakes(t)
	p := newPassHarness(t, up, harnessOptions{})
	serveFactsLibrary(t, up, p.clock.now(), false)
	doc := fixtureDocument([]int{1, 2, 3, 4})
	doc.Anime = append(doc.Anime, mapread.Anime{AniDBID: 7, TVDBID: 700, Last: mapread.Last{Regular: 1}, Episodes: []mapread.Run{
		{Kind: mapread.Regular, Start: 1, End: 1, TMDBMovies: []int{7000}, TVDB: &[]mapread.Target{{Season: 0, Episode: 1}}},
	}})
	doc.Entries = append(doc.Entries, mapread.Entry{AniListID: 7, Parts: []mapread.Part{{AniDBID: 7, Kind: mapread.Regular}}})
	up.setMapping(t, doc)
	up.setCatalogue(p.clock.now(), fixtureEntry(1, gib), fixtureEntry(2, gib), fixtureEntry(3, gib), fixtureEntry(4, gib), fixtureEntry(7, gib))
	regroup := func(series int, group string) {
		all := slices.Clone(up.series)
		all[series-1].Files = slices.Clone(all[series-1].Files)
		all[series-1].Files[0].Group = group
		up.setSeries(all...)
	}
	full := func(when string, want map[string]string) {
		t.Helper()
		p.clock.advance(time.Hour)
		submit(t, p.c.ex, passes.KindFull)
		got := lastSummary(t, rec)
		maps.DeleteFunc(got, func(k, _ string) bool { return !slices.Contains([]string{"added", "removed", "changed"}, k) })
		if !maps.Equal(got, want) {
			t.Errorf("%s: the titles = %v, want %v", when, got, want)
		}
	}
	p.runComposedExecutor(t)
	full("the first check", map[string]string{"added": "5"})
	if got := lastSummary(t, rec); got["mapped"] != "5" || got["sonarr_mapped"] != "5" || got["radarr_mapped"] != "1" {
		t.Errorf("%s entries are mapped, %s to Sonarr and %s to Radarr; want 5, 5 and 1", got["mapped"], got["sonarr_mapped"], got["radarr_mapped"])
	}
	up.failEpisodes(http.StatusInternalServerError, 1)
	full("one could not be read", map[string]string{})
	up.failEpisodes(0, 1)
	full("it came back as it was", map[string]string{})
	up.failEpisodes(http.StatusInternalServerError, 1)
	full("it could not be read again", map[string]string{})
	up.failEpisodes(0, 1)
	regroup(1, "other files")
	full("it came back with other files", map[string]string{"changed": "1"})

	checkAgain := func(id int) {
		submitAny(t, p.c.ex, passes.Request{Kind: passes.KindEntry, AniListIDs: []int{id}, Source: passes.SourceUI})
	}
	regroup(2, "other files too")
	checkAgain(2)
	full("somebody had checked one again", map[string]string{"changed": "1"})
	up.setSeries(up.series[1:]...)
	checkAgain(1)
	full("somebody had checked one again that is gone", map[string]string{"removed": "1"})
	full("nothing moved", map[string]string{})
}
