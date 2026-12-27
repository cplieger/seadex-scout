package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"path/filepath"
	"slices"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/cplieger/arrapi/v4"
	"github.com/cplieger/bolttable"
	"github.com/cplieger/seadex-scout/internal/activity"
	"github.com/cplieger/seadex-scout/internal/arrwalk"
	"github.com/cplieger/seadex-scout/internal/arrwatch"
	"github.com/cplieger/seadex-scout/internal/grablog"
	"github.com/cplieger/seadex-scout/internal/healthstate"
	"github.com/cplieger/seadex-scout/internal/library"
	"github.com/cplieger/seadex-scout/internal/passes"
	"github.com/cplieger/seadex-scout/internal/store"
	"github.com/cplieger/seadex-scout/internal/view"
)

// benchRows fills the store so that one backup walk spans many point reads.
const benchRows = 200_000

// BenchmarkViewDuringBackup measures one point View read while Backup runs
// in a loop and a writer commits.
func BenchmarkViewDuringBackup(b *testing.B) {
	dir := b.TempDir()
	h := openHarness(b, filepath.Join(dir, "seadex-scout.db"), harnessOptions{backupDir: filepath.Join(dir, "backups")})
	ctx := context.Background()
	next := uint64(1)
	for range benchRows / 10_000 {
		if _, err := h.write(ctx, opTestPublish, keyRange(&next, 10_000)...); err != nil {
			b.Fatal(err)
		}
	}

	ctx, cancel := context.WithCancel(ctx)
	var (
		loops   sync.WaitGroup
		backups atomic.Int64
		errMu   sync.Mutex
		loopErr error
	)
	fail := func(err error) {
		if ctx.Err() != nil {
			return
		}
		errMu.Lock()
		loopErr = errors.Join(loopErr, err)
		errMu.Unlock()
		cancel()
	}
	// Timing starts after the first backup, so the loop's next walk is in
	// flight from the first read on, even at -benchtime 1x.
	started := make(chan struct{})
	loops.Go(func() {
		defer func() {
			select {
			case <-started:
			default:
				close(started)
			}
		}()
		for ctx.Err() == nil {
			if _, err := h.st.Backup(ctx, time.Now()); err != nil {
				fail(err)
				return
			}
			if backups.Add(1) == 1 {
				close(started)
			}
		}
	})
	loops.Go(func() {
		for k := uint64(1); ctx.Err() == nil; k = k%benchRows + 1 {
			if _, err := h.write(ctx, opTestProgress, k); err != nil {
				fail(err)
				return
			}
		}
	})
	<-started
	if ctx.Err() != nil {
		loops.Wait()
		b.Fatal(loopErr)
	}

	k := uint64(1)
	for b.Loop() {
		err := h.st.View(ctx, func(r *bolttable.ReadTx) error {
			_, _, err := h.derived.Get(r, k)
			return err
		})
		if err != nil && ctx.Err() == nil {
			b.Fatal(err)
		}
		k = k%benchRows + 1
	}
	b.StopTimer()
	cancel()
	loops.Wait()
	if loopErr != nil {
		b.Fatal(loopErr)
	}
	b.ReportMetric(float64(backups.Load()-1), "backups")
}

// benchCopies is the publish benchmark's library size.
const benchCopies = 2_000

// BenchmarkPublish runs a full check over the 2,000-copy fixture through the
// composed daemon, each iteration a restate of the last (tracked, never
// asserted). With a mapping release, each iteration serves a
// new animap tag whose benchCopies extra records replace the last release's,
// so its publish rewrites mapping rows too.
func BenchmarkPublish(b *testing.B) {
	for _, release := range []bool{false, true} {
		name := "restate"
		if release {
			name = "mapping release"
		}
		b.Run(name, func(b *testing.B) {
			prev := slog.Default()
			slog.SetDefault(slog.New(slog.DiscardHandler))
			b.Cleanup(func() { slog.SetDefault(prev) })
			up := newUpstreamFakes(b)
			p := newPassHarness(b, up, harnessOptions{})
			f := libraryFixture{entries: map[int]int64{}}
			ids := make([]int, 0, benchCopies)
			for i := range benchCopies {
				id := i + 1
				if i >= benchCopies/2 {
					id = movieIDBase + i
				}
				ids = append(ids, id)
				group := bestGroup
				if i%3 == 0 {
					group = otherGroup
				}
				f.copies = append(f.copies, fixtureCopy{ID: id, Group: group, Size: gib})
				f.entries[id] = gib
			}
			firstFullCheck(b, p, &f)
			b.ReportAllocs()
			n := 0
			for b.Loop() {
				if release {
					b.StopTimer()
					n++
					extra := make([]int, 0, benchCopies)
					for i := range benchCopies {
						extra = append(extra, 100_000+(n%2)*benchCopies+i)
					}
					next := fixtureDocument(append(slices.Clone(ids), extra...))
					up.setMappingRelease(b, next, time.Date(2026, 11, 1, 0, 0, 0, 0, time.UTC).AddDate(0, 0, n).Format("v2006.01.02"))
					b.StartTimer()
				}
				if rep := p.run(b.Context(), passes.KindFull); rep.Failed {
					b.Fatalf("the full check failed: %+v", rep)
				}
			}
		})
	}
}

// The activity benchmark's history: Sonarr's first read of 90 days, then a
// year of grab records, and runs and problem episodes over its last 90 days.
const (
	benchFirstReadDays = 90
	benchGrabDays      = 365
	benchGrabsADay     = 10
	benchRunDays       = 90
)

// BenchmarkActivity pages the read GET /api/v1/activity serves, from the head
// to the end at the default limit, over the history above: the first read's
// records folded into one row, hourly runs and a Sonarr problem episode
// opened and ended every other day (tracked, never asserted).
func BenchmarkActivity(b *testing.B) {
	prev := slog.Default()
	slog.SetDefault(slog.New(slog.DiscardHandler))
	b.Cleanup(func() { slog.SetDefault(prev) })
	h := newHarness(b, harnessOptions{})
	rd := h.reads()
	ctx := context.Background()
	start := time.Date(2025, 11, 1, 0, 0, 0, 0, time.UTC)
	err := h.st.Write(ctx, opTestPublish, func(tx *store.Tx) error {
		return h.app.watch.Commit(tx, library.ArrSonarr, benchFirstRead(start))
	})
	if err != nil {
		b.Fatal(err)
	}
	for day := range benchGrabDays {
		at := start.AddDate(0, 0, day)
		err := h.st.Write(ctx, opTestPublish, func(tx *store.Tx) error {
			if err := benchGrabs(tx, h.app.grabs, day, at); err != nil {
				return err
			}
			if day < benchGrabDays-benchRunDays {
				return nil
			}
			return benchRunsAndProblem(tx, &h.app, day, at)
		})
		if err != nil {
			b.Fatal(err)
		}
	}
	b.ReportAllocs()
	rows := 0
	for b.Loop() {
		rows = 0
		q := activity.Query{Limit: 50}
		for {
			var page activity.Page
			err := h.st.View(ctx, func(r *bolttable.ReadTx) (err error) {
				page, err = rd.Activity.Read(r, &q)
				return err
			})
			if err != nil {
				b.Fatal(err)
			}
			rows += len(page.Rows)
			if page.Next() == nil {
				break
			}
			q.At = page.Next()
		}
	}
	b.ReportMetric(float64(rows), "rows")
}

// benchFirstRead is a Sonarr first read at start whose history holds
// benchGrabsADay grabs a day over the benchFirstReadDays before it.
func benchFirstRead(start time.Time) *arrwatch.Reads {
	rd := &arrwatch.Reads{Start: start}
	from := start.AddDate(0, 0, -benchFirstReadDays)
	for i := range benchFirstReadDays * benchGrabsADay {
		name := fmt.Sprintf("b%04d", i)
		rd.History = append(rd.History, arrwatch.HistoryRecord{
			Date: from.Add(time.Duration(i) * 24 * time.Hour / benchGrabsADay), GUID: "guid-" + name, DownloadID: "dl-" + name,
			Title: "Title " + name, Source: arrapi.SourceRSS, Event: arrwatch.EventGrabbed, ID: i + 1, Item: 1 + i%benchGrabsADay, Episode: 1,
		})
	}
	return rd
}

// benchGrabs writes day's grab records, each of its own copy.
func benchGrabs(tx *store.Tx, g *grablog.Tables, day int, at time.Time) error {
	for i := range benchGrabsADay {
		name := fmt.Sprintf("d%03d-%d", day, i)
		_, err := g.Apply(tx, grablog.HistoryGrab{
			Date: at, TickStart: at, Arr: "sonarr", Copy: view.Key{Arr: "sonarr", AniListID: 1 + day*benchGrabsADay + i},
			GUID: "guid-" + name, DownloadID: "dl-" + name, Title: "Title " + name, Release: "release-" + name,
		})
		if err != nil {
			return err
		}
	}
	return nil
}

// benchRunsAndProblem writes day's 24 hourly runs, and opens Sonarr's problem
// episode on an even day and ends it on an odd one.
func benchRunsAndProblem(tx *store.Tx, s *storeSchema, day int, at time.Time) error {
	for hour := range 24 {
		t := at.Add(time.Duration(hour) * time.Hour)
		if err := finishedRun(tx, s.runs, startedRun(passes.KindQuick, passes.SourceTimer, t), &passes.Finish{At: t, Result: passes.ResultOK}); err != nil {
			return err
		}
	}
	facts := healthstate.ArrFacts{Configured: true, Walk: healthstate.WalkComplete}
	var fail *arrwalk.ArrFailure
	if day%2 == 0 {
		facts.Walk = healthstate.WalkFailed
		fail = &arrwalk.ArrFailure{Code: arrwalk.FailureUnreachable}
	}
	_, err := s.health.ObserveArr(tx, "sonarr", facts, fail, at)
	return err
}
