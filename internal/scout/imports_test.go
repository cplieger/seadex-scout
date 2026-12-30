package scout

import (
	"context"
	"errors"
	"testing"
	"testing/synctest"
	"time"

	"github.com/cplieger/arrapi/v4/radarr"
	"github.com/cplieger/arrapi/v4/sonarr"
	"github.com/cplieger/go/core/slogx/capture"
	"github.com/cplieger/seadex-scout/internal/arrwalk"
	"github.com/cplieger/seadex-scout/internal/library"
	"github.com/cplieger/seadex-scout/internal/match"
	"github.com/cplieger/seadex-scout/internal/seadex"
)

const quickInterval = 15 * time.Minute

// importFixture is a scout after its first full pass, which found that SeaDex
// lists SubsPlease as Frieren's best while Sonarr holds another group's file.
type importFixture struct {
	s   *Scout
	sea *fakeSeaDex
	fs  *fakeSonarr
	fr  *fakeRadarr
	rec *capture.Recorder
}

func newImportFixture(t *testing.T) *importFixture {
	t.Helper()
	logger, rec := capture.New()
	f := &importFixture{rec: rec, sea: &fakeSeaDex{entries: seadexFrierenEntry()}, fr: &fakeRadarr{}}
	deps, _ := tickDeps(logger, f.sea, nil, nil, 96)
	f.fs = &fakeSonarr{
		series: []sonarr.Series{
			{ID: 7, Title: "Frieren", IDs: sonarr.ExternalIDs{TVDB: 123}, Year: 2023},
			{ID: 8, Title: "Not listed", IDs: sonarr.ExternalIDs{TVDB: 456}, Year: 2020},
		},
		files:   map[int][]sonarr.EpisodeFile{7: {{ID: 1, Season: 1, ReleaseGroup: "Other", Path: "Frieren S01E01 [Other].mkv", Size: 2}}},
		history: []sonarr.HistoryRecord{{ID: 10, SeriesID: 7, Date: time.Now().Add(-time.Hour), EventType: sonarr.EventDownloadImported}},
	}
	deps.Library = arrwalk.NewWalker(&arrwalk.Config{Sonarr: onePass{f.fs}, Radarr: f.fr, Logger: scoutTestLogger()})
	f.s = New(deps)
	if full, findings := f.check(t); !full || findings != 1 {
		t.Fatalf("the first pass: full %v with %d findings, want a full pass with 1", full, findings)
	}
	return f
}

// check runs one pass and reports whether it was a full one and how many
// findings its own summary names.
func (f *importFixture) check(t *testing.T) (full bool, findings int64) {
	t.Helper()
	passes, reports := f.rec.Count("reconcile started"), f.rec.Count("findings reported")
	if !f.s.Cycle(t.Context()) {
		t.Fatalf("the pass is unhealthy: %v", f.rec.Messages())
	}
	if f.rec.Count("findings reported") == reports {
		t.Fatalf("the pass reported no findings line: %v", f.rec.Messages())
	}
	findings, _ = lastSummaryCounter(t, f.rec, "total")
	return f.rec.Count("reconcile started") > passes, findings
}

// quickChecks lets n intervals pass, each with its check, and reports how many
// of the checks were full passes.
func (f *importFixture) quickChecks(t *testing.T, n int) (full int, findings int64) {
	t.Helper()
	for range n {
		time.Sleep(quickInterval)
		wasFull, left := f.check(t)
		if findings = left; wasFull {
			full++
		}
	}
	return full, findings
}

func (f *importFixture) imported(record, series int) {
	f.fs.history = append(f.fs.history, sonarr.HistoryRecord{ID: record, SeriesID: series, Date: time.Now(), EventType: sonarr.EventDownloadImported})
}

// importBest is Sonarr importing SubsPlease's file of Frieren.
func (f *importFixture) importBest() {
	f.fs.files[7] = []sonarr.EpisodeFile{{ID: 2, Season: 1, ReleaseGroup: "SubsPlease", Path: "Frieren S01E01 [SubsPlease].mkv", Size: 1}}
	f.imported(11, 7)
}

func TestAnImportBringsTheFullPassForward(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := newImportFixture(t)
		if full, findings := f.quickChecks(t, 5); full != 0 || findings != 1 {
			t.Fatalf("without an import: %d full passes and %d findings, want 0 and 1", full, findings)
		}
		f.importBest()
		if full, findings := f.quickChecks(t, 1); full != 1 || findings != 0 {
			t.Fatalf("the check after the import: %d full passes and %d findings, want 1 and 0", full, findings)
		}
		if full, _ := f.quickChecks(t, 8); full != 0 {
			t.Errorf("the same import ran %d more full passes, want none", full)
		}
	})
}

// TestImportsShareOneFullPassAnHour keeps the load on SeaDex bounded.
func TestImportsShareOneFullPassAnHour(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := newImportFixture(t)
		var full int
		for i := range 12 {
			f.imported(20+i, 7)
			n, _ := f.quickChecks(t, 1)
			full += n
		}
		if full != 3 {
			t.Errorf("an import before each check of three hours ran %d full passes, want 3", full)
		}
	})
}

func TestAnImportThatNoFindingCanNameWaitsForTheDay(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := newImportFixture(t)
		f.imported(11, 8)
		f.fr.history = []radarr.HistoryRecord{{ID: 99, MovieID: 7, Date: time.Now(), EventType: radarr.EventDownloadImported}}
		if full, _ := f.quickChecks(t, 8); full != 0 {
			t.Errorf("imports of titles SeaDex does not list ran %d full passes, want none", full)
		}
	})
}

func TestAnImportDuringAnOutageCountsOnceTheArrIsBack(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := newImportFixture(t)
		f.fs.historyErr = errors.New("sonarr is restarting")
		f.importBest()
		if full, findings := f.quickChecks(t, 8); full != 0 || findings != 1 {
			t.Fatalf("with no history: %d full passes and %d findings, want 0 and 1", full, findings)
		}
		if n := f.rec.Count("import history could not be read; each check tries again"); n != 1 {
			t.Errorf("%d warnings, want one for the whole outage", n)
		}
		f.fs.historyErr = nil
		if full, findings := f.quickChecks(t, 1); full != 1 || findings != 0 {
			t.Errorf("with the history back: %d full passes and %d findings, want 1 and 0", full, findings)
		}
	})
}

// TestNoFullPassIsBroughtForwardAfterADegradedOne: the degradation streaks
// count daily passes, and an outage must not cost SeaDex a full read an hour.
func TestNoFullPassIsBroughtForwardAfterADegradedOne(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := newImportFixture(t)
		f.quickChecks(t, 4)
		f.importBest()
		f.sea.err = errors.New("down")
		if full, findings := f.quickChecks(t, 1); full != 1 || findings != 1 {
			t.Fatalf("the check after the import: %d full passes and %d findings, want 1 and 1", full, findings)
		}
		f.sea.err, f.sea.windowEntries = nil, []seadex.Entry{windowEntry(1001, 501)}
		if full, _ := f.quickChecks(t, 8); full != 0 {
			t.Errorf("%d full passes were brought forward after a degraded one, want none", full)
		}
		if full, findings := f.quickChecks(t, 95-8); full != 0 || findings != 1 {
			t.Errorf("before the day after it is over: %d full passes and %d findings, want 0 and 1", full, findings)
		}
		if full, findings := f.quickChecks(t, 1); full != 1 || findings != 0 {
			t.Errorf("the daily pass: %d full passes and %d findings, want 1 and 0", full, findings)
		}
	})
}

// TestAnImportWaitsUntilAFullPassCanWork: a full pass reads both arrs and
// SeaDex, so one brought forward while either is away would fail, mark the
// container unhealthy and put the next one off by a day.
func TestAnImportWaitsUntilAFullPassCanWork(t *testing.T) {
	down := errors.New("down")
	for name, set := range map[string]func(*importFixture, error){
		"Sonarr": func(f *importFixture, err error) { f.fs.listErr, f.fs.historyErr = err, err },
		"Radarr": func(f *importFixture, err error) { f.fr.listErr = err },
		"SeaDex": func(f *importFixture, err error) {
			f.sea.err = err
			f.sea.countFn = func(context.Context, time.Time) (int, error) { return 0, err }
		},
	} {
		t.Run(name+" is away", func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				f := newImportFixture(t)
				f.s.watch.listed["radarr:3"] = true
				f.quickChecks(t, 3)
				set(f, down)
				f.quickChecks(t, 1)
				f.importBest()
				f.fr.history = []radarr.HistoryRecord{{ID: 1, MovieID: 3, Date: time.Now(), EventType: radarr.EventDownloadImported}}
				if full, findings := f.quickChecks(t, 6); full != 0 || findings != 1 {
					t.Fatalf("while it is away: %d full passes and %d findings, want 0 and 1", full, findings)
				}
				set(f, nil)
				if full, findings := f.quickChecks(t, 2); full != 1 || findings != 0 {
					t.Errorf("once it is back: %d full passes and %d findings, want 1 and 0", full, findings)
				}
			})
		})
	}
}

// TestAFilmsCopyWithNoFileIsWatched: only one arr had a file of the film to
// compare, and the first import of the other's copy counts.
func TestAFilmsCopyWithNoFileIsWatched(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := newImportFixture(t)
		f.s.watch = newImportWatch(f.s.watch.start, []match.Match{{
			Item:       &library.Item{Arr: library.ArrSonarr, ArrID: 7},
			Uncompared: &library.Item{Arr: library.ArrRadarr, ArrID: 3},
		}})
		f.quickChecks(t, 4)
		f.fr.history = []radarr.HistoryRecord{{ID: 1, MovieID: 3, Date: time.Now(), EventType: radarr.EventDownloadImported}}
		if full, _ := f.quickChecks(t, 1); full != 1 {
			t.Errorf("Radarr's import ran %d full passes, want 1", full)
		}
	})
}

// TestATitleListedSinceTheFullPassIsWatched: SeaDex lists the title in a
// window, the feed offers it, and its import counts like any other.
func TestATitleListedSinceTheFullPassIsWatched(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := newImportFixture(t)
		clear(f.s.watch.listed)
		f.s.watch.listed["sonarr:99"] = true
		f.sea.windowEntries = seadexFrierenEntry()
		f.quickChecks(t, 4)
		f.importBest()
		if full, findings := f.quickChecks(t, 1); full != 1 || findings != 0 {
			t.Errorf("the check after the import: %d full passes and %d findings, want 1 and 0", full, findings)
		}
	})
}

// TestTheDayCountsFromAnEarlyFullPass: a degradation streak alerts after two
// full passes, so none may follow an early one before a day is over.
func TestTheDayCountsFromAnEarlyFullPass(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := newImportFixture(t)
		f.quickChecks(t, 93)
		f.importBest()
		if full, _ := f.quickChecks(t, 1); full != 1 {
			t.Fatalf("the check after the import ran %d full passes, want 1", full)
		}
		if full, _ := f.quickChecks(t, 95); full != 0 {
			t.Errorf("%d full passes within a day of the early one, want none", full)
		}
		if full, _ := f.quickChecks(t, 1); full != 1 {
			t.Errorf("a day after the early full pass %d ran, want 1", full)
		}
	})
}
