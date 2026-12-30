package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/cplieger/go/sqlitestore/backup"
	"github.com/cplieger/seadex-scout/internal/activity"
	"github.com/cplieger/seadex-scout/internal/grablog"
	"github.com/cplieger/seadex-scout/internal/library"
	"github.com/cplieger/seadex-scout/internal/passes"
	"github.com/cplieger/seadex-scout/internal/store"
	"github.com/cplieger/seadex-scout/internal/store/storetest"
	"github.com/cplieger/seadex-scout/internal/view"
)

// benchRows fills the store so that one backup spans many point reads.
const benchRows = 200_000

// quiet discards the log until b ends.
func quiet(b *testing.B) {
	prev := slog.Default()
	slog.SetDefault(slog.New(slog.DiscardHandler))
	b.Cleanup(func() { slog.SetDefault(prev) })
}

// BenchmarkViewDuringBackup measures one point View read while backups run
// in a loop and a writer commits.
func BenchmarkViewDuringBackup(b *testing.B) {
	quiet(b)
	st := storetest.Open(b)
	storetest.Write(b, st, func(tx *store.Tx) error {
		_, err := tx.Exec(`with recursive n(i) as (select 1 union all select i + 1 from n where i < ?)
			insert into overrides (al_id, record, version, saved_at, tag, from_tag, attempt) select i, '{"title":"Series ' || i || '"}', 1, 1, 'tag-' || i, '', '' from n`, benchRows)
		return err
	})

	ctx, cancel := context.WithCancel(b.Context())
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
	// Timing starts after the first backup, so the loop's next one is in
	// flight from the first read on, even at -benchtime 1x.
	started := make(chan struct{})
	loops.Go(func() {
		first := sync.OnceFunc(func() { close(started) })
		defer first()
		for ctx.Err() == nil {
			if _, err := st.Backups().Run(ctx, backup.ByHand, ""); err != nil {
				fail(err)
				return
			}
			backups.Add(1)
			first()
		}
	})
	loops.Go(func() {
		for k := 1; ctx.Err() == nil; k = k%benchRows + 1 {
			if err := st.Write(ctx, opHarness, func(tx *store.Tx) error {
				_, err := tx.Exec("update overrides set version = version + 1 where al_id = ?", k)
				return err
			}); err != nil {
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

	k := 1
	for b.Loop() {
		err := st.View(ctx, func(r *store.ReadTx) error {
			_, err := store.Value[string](r, "select record from overrides where al_id = ?", k)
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
			quiet(b)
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

// The activity benchmark's history: every run the store keeps, one an hour,
// and a busy week of grabs.
const (
	benchRunDays   = 90
	benchGrabsADay = 100
)

// BenchmarkActivity pages the read GET /api/activity serves, from the head
// to the end at the default limit, over the history above (tracked, never
// asserted).
func BenchmarkActivity(b *testing.B) {
	quiet(b)
	now := time.Date(2026, 11, 1, 0, 0, 0, 0, time.UTC)
	same := func(s string) string { return s }
	clock := func() time.Time { return now }
	runs, grabs, st := passes.New(clock, same), grablog.New(same, clock), storetest.Open(b)
	storetest.Write(b, st, func(tx *store.Tx) error {
		for hour := range benchRunDays * 24 {
			at := now.Add(-time.Duration(hour) * time.Hour)
			if err := finishedRun(tx, runs, startedRun(passes.KindQuick, passes.SourceTimer, at), &passes.Finish{At: at, Result: passes.ResultOK}); err != nil {
				return err
			}
		}
		return nil
	})
	var history []grablog.HistoryRecord
	for i := range 7 * benchGrabsADay {
		name := fmt.Sprintf("d%04d", i)
		history = append(history, grablog.HistoryRecord{
			Date: now.Add(-time.Duration(i) * 24 * time.Hour / benchGrabsADay), Event: grablog.EventGrabbed, ID: i + 1,
			GUID: "guid-" + name, DownloadID: "dl-" + name, Title: "Title " + name, Item: 1 + i, Episode: 1,
		})
	}
	ds := grablog.Downloads(now, history, nil)
	for i := range ds {
		ds[i].Copy = view.Key{Arr: library.ArrSonarr, AniListID: 1 + i}
	}
	grabs.Heard(library.ArrSonarr, ds)

	log := activity.New(runs, grabs)
	b.ReportAllocs()
	rows := 0
	for b.Loop() {
		rows = 0
		for q := (activity.Query{Limit: 50}); ; {
			var page activity.Page
			storetest.Read(b, st, func(r *store.ReadTx) (err error) { page, err = log.Read(r, &q); return err })
			rows += len(page.Rows)
			if q.At = page.Next(); q.At == nil {
				break
			}
		}
	}
	b.ReportMetric(float64(rows), "rows")
}
