package main

import (
	"context"
	"errors"
	"slices"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/cplieger/go/core/slogx/capture"
	"github.com/cplieger/seadex-scout/internal/arrwatch"
	"github.com/cplieger/seadex-scout/internal/passes"
	"github.com/cplieger/seadex-scout/internal/settings"
	"github.com/cplieger/seadex-scout/internal/store"
)

// passesStopped is the pass executor loop's health sentence.
const passesStopped = "the pass executor has stopped finishing passes"

// newCadenceHarness composes the daemon inside the caller's synctest bubble
// with no arr and quick checks at interval minutes.
func newCadenceHarness(t *testing.T, interval settings.Minutes) (*passHarness, harnessOptions) {
	t.Helper()
	o := harnessOptions{inBubble: true, seed: []any{
		&settings.Connections{}, &settings.Checks{QuickIntervalMinutes: interval},
	}}
	return openPassHarness(t, t.TempDir(), newMemoryFakes(t), o), o
}

// runLoops runs the composed executor, the timer starting with first, and
// the health status's owner, as the daemon's start does; stop ends them and
// waits, and the test's end calls it.
func (p *passHarness) runLoops(t *testing.T, first passes.Kind) (stop func()) {
	t.Helper()
	ex, marks := p.c.ex, p.deps.marks
	marks.Ready()
	ctx, cancel := context.WithCancel(context.Background())
	ran := make(chan struct{})
	go func() {
		defer close(ran)
		ex.Run(ctx)
	}()
	var loops sync.WaitGroup
	loops.Go(func() { p.c.runTimer(ctx, passes.Request{Kind: first, Source: passes.SourceTimer}) })
	loops.Go(func() { _ = marks.Run(ctx) })
	stop = sync.OnceFunc(func() {
		cancel()
		loops.Wait()
		ex.Close()
		<-ran
	})
	t.Cleanup(stop)
	return stop
}

// The composed daemon's arr watch, store care and feed watch loops each beat
// their own health loop: they hold past the store care lease, and stopping
// only the arr watch fails /healthz naming that loop alone once its lease
// passes.
func TestWorkLoopsBeatTheirOwnHealthLoop(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		capture.Default(t)
		o := harnessOptions{inBubble: true, seed: []any{
			&settings.Connections{}, &settings.Checks{QuickIntervalMinutes: 15},
			&settings.Indexer{NyaaTorznabURL: settings.TorznabAddress("http://" + memoryProwlarr + "/1/api")},
		}}
		p := openPassHarness(t, t.TempDir(), newMemoryFakes(t), o)
		c := p.c
		ctx, cancel := context.WithCancel(t.Context())
		watchCtx, stopWatch := context.WithCancel(ctx)
		var loops sync.WaitGroup
		t.Cleanup(func() { cancel(); loops.Wait() })
		ownHealth(ctx, p.deps.marks)
		loops.Go(func() { runWatch(watchCtx, c) })
		loops.Go(func() { runCare(ctx, c) })
		loops.Go(func() { runFeedWatch(ctx, c) })
		p.deps.marks.Ready()
		minutes(70, func(m int) {
			if got := failingHealth(p.deps.marks); len(got) != 0 {
				t.Fatalf("minute %d with every loop running: failing checks %v, want none", m, got)
			}
		})

		stopWatch()
		within := int(arrwatch.Lease.Duration()/time.Minute) - 1
		minutes(within, func(m int) {
			if got := failingHealth(p.deps.marks); len(got) != 0 {
				t.Fatalf("minute %d after the arr watch stopped, within its lease: failing checks %v, want none", m, got)
			}
		})
		minutes(2, func(int) {})
		if got, want := failingHealth(p.deps.marks), []string{"the arr watch loop has stopped"}; !slices.Equal(got, want) {
			t.Errorf("past the arr watch's lease with only it stopped: failing checks %v, want %v", got, want)
		}
	})
}

// minutes steps the bubble's clock n minutes, calling each after every
// minute once the daemon is idle.
func minutes(n int, each func(minute int)) {
	for minute := 1; minute <= n; minute++ {
		time.Sleep(time.Minute)
		synctest.Wait()
		each(minute)
	}
}

// wantUnmarked fails t once /healthz names the pass executor loop.
func (p *passHarness) wantUnmarked(t *testing.T, when string) {
	t.Helper()
	if slices.Contains(failingHealth(p.deps.marks), passesStopped) {
		t.Fatalf("%s: the pass executor loop read stale (deadline %v)", when, p.c.ex.Deadline(p.c.cadence))
	}
}

// firstFinish waits, a second at a time, for the start's pass to finish.
func (p *passHarness) firstFinish(t *testing.T) {
	t.Helper()
	for range 600 {
		synctest.Wait()
		if !p.latest(t).Finished.IsZero() {
			return
		}
		time.Sleep(time.Second)
	}
	t.Fatal("the start's pass did not finish within 10 minutes")
}

// TestCadenceSaveMovesTimerAndDeadline drives the composed daemon's timer,
// deadline and scan-deadline series through Checks saves: the saved
// cadence and its commit time reach all three at once, and the change time
// survives a restart.
func TestCadenceSaveMovesTimerAndDeadline(t *testing.T) {
	// The quick check's 15-minute interval with the timer's ±10% jitter.
	const quickBound = 15*time.Minute + 15*time.Minute/10

	t.Run("6 hours to 15 minutes moves the timer and the deadline at once", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			capture.Default(t)
			p, _ := newCadenceHarness(t, 360)
			p.runLoops(t, passes.KindFull)
			p.firstFinish(t)
			minutes(5*60, func(m int) { p.wantUnmarked(t, "before the save") })

			before := p.latest(t).FinishedRun
			p.saveSettings(t, &settings.Checks{QuickIntervalMinutes: 15})
			saved := time.Now()
			if got, want := p.c.ex.Deadline(p.c.cadence), saved.Add(3*time.Hour); !got.Equal(want) {
				t.Errorf("Deadline right after the save = %v, want %v (the save + 3h)", got, want)
			}
			minutes(int(quickBound/time.Minute)+1, func(m int) { p.wantUnmarked(t, "after the save") })
			// A full check follows within the minute, since SeaDex answered the quick one.
			first := p.runByID(t, before+1)
			if first.Kind != passes.KindQuick || first.At.IsZero() || first.At.Sub(saved) > quickBound {
				t.Fatalf("first pass after the save = %s, finished at %v, want a quick check within %v of the save at %v",
					first.Kind, first.At, quickBound, saved)
			}
			minutes(3*60, func(m int) { p.wantUnmarked(t, "on the 15-minute cadence") })
		})
	})

	t.Run("15 minutes to 6 hours keeps the scan-deadline series on the deadline", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			capture.Default(t)
			p, _ := newCadenceHarness(t, 15)
			p.runLoops(t, passes.KindFull)
			p.firstFinish(t)
			wantSeries := func(when string, m int) {
				t.Helper()
				p.wantUnmarked(t, when)
				want := p.c.ex.Deadline(p.c.cadence)
				if v, ok := p.scrape(t).value(seriesDeadline, nil); !ok || v != unixSeconds(want) {
					t.Fatalf("%s, minute %d: %s = %v (present %t), want the executor's deadline %v", when, m, seriesDeadline, v, ok, want)
				}
			}
			minutes(60, func(m int) { wantSeries("before the save", m) })
			p.saveSettings(t, &settings.Checks{QuickIntervalMinutes: 360})
			wantSeries("right after the save", 0)
			minutes(7*60, func(m int) { wantSeries("after the save", m) })
		})
	})

	t.Run("a restart after the save reads the change time back", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			capture.Default(t)
			p, o := newCadenceHarness(t, 360)
			stop := p.runLoops(t, passes.KindFull)
			p.firstFinish(t)
			minutes(5*60, func(m int) { p.wantUnmarked(t, "before the save") })
			p.saveSettings(t, &settings.Checks{QuickIntervalMinutes: 15})
			saved := time.Now()
			stop()

			o.noSeed = true
			p.reopen(t, o)
			if got, want := p.c.ex.Deadline(p.c.cadence), saved.Add(3*time.Hour); !got.Equal(want) {
				t.Errorf("Deadline after the restart = %v, want %v (the stored change + 3h)", got, want)
			}
			reached, release := p.up.hold(fakeSeaDex)
			t.Cleanup(release)
			p.runLoops(t, passes.KindQuick)
			synctest.Wait()
			select {
			case <-reached:
			default:
				t.Fatal("the restart's quick check did not ask SeaDex")
			}
			minutes(10, func(m int) { p.wantUnmarked(t, "while the restart's pass runs") })
			release()
			minutes(60, func(m int) { p.wantUnmarked(t, "after the restart's pass") })
		})
	})
}

// TestASaveThatCouldNotBeTakenOverIsWithinAMinute: the read after a committed save fails
// once, and nobody saves again. The feed's loop puts the new cadence in force, and the log
// says once that it was not.
func TestASaveThatCouldNotBeTakenOverIsWithinAMinute(t *testing.T) {
	const line = "the settings are saved but not in force; tried again every minute until they are"
	synctest.Test(t, func(t *testing.T) {
		rec := capture.Default(t)
		p, _ := newCadenceHarness(t, 360)
		if _, err := p.commitSettings(t.Context(), &settings.Checks{QuickIntervalMinutes: 15}); err != nil {
			t.Fatal(err)
		}
		gone, cancel := context.WithCancel(t.Context())
		cancel()
		for range 2 {
			if err := p.c.TakeOver(gone); err == nil {
				t.Fatal("the read of a caller who is gone worked, want it to fail")
			}
		}
		if got := p.c.cadence.Load(); got != passes.Scheduled(6*time.Hour) {
			t.Fatalf("the cadence before anything was read = %v, want the old one", got)
		}
		ctx, stop := context.WithCancel(t.Context())
		var loop sync.WaitGroup
		loop.Go(func() { runFeedWatch(ctx, p.c) })
		t.Cleanup(func() { stop(); loop.Wait() })
		minutes(1, func(int) {})
		if got := p.c.cadence.Load(); got != passes.Scheduled(15*time.Minute) {
			t.Errorf("the cadence a minute later = %v, want the saved 15 minutes", got)
		}
		if n := rec.Count(line); n != 1 {
			t.Errorf("%q logged %d times, want once", line, n)
		}
		if n := rec.Count("the saved settings are in force now"); n != 1 {
			t.Errorf("the end was logged %d times, want once", n)
		}
	})
}

// TestASectionThatCanBeReadAgainIsInForceWithinAMinute: while it could not be read, the
// taking over of a save kept its old value, and nobody saves again.
func TestASectionThatCanBeReadAgainIsInForceWithinAMinute(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		rec := capture.Default(t)
		p, _ := newCadenceHarness(t, 360)
		if _, err := p.commitSettings(t.Context(), &settings.Checks{QuickIntervalMinutes: 15}); err != nil {
			t.Fatal(err)
		}
		var body string
		swap := func(to string) {
			p.write(t, func(tx *store.Tx) error {
				var err error
				if body == "" {
					body, err = store.Value[string](tx.Read(), "select body from settings_sections where name = ?", settings.SectionChecks)
				}
				_, uerr := tx.Exec("update settings_sections set body = ? where name = ?", to, settings.SectionChecks)
				return errors.Join(err, uerr)
			})
		}
		swap("[1]")
		if err := p.c.TakeOver(t.Context()); err != nil {
			t.Fatal(err)
		}
		ctx, stop := context.WithCancel(t.Context())
		var loop sync.WaitGroup
		loop.Go(func() { runFeedWatch(ctx, p.c) })
		t.Cleanup(func() { stop(); loop.Wait() })
		minutes(3, func(int) {})
		if got := p.c.cadence.Load(); got != passes.Scheduled(6*time.Hour) {
			t.Fatalf("the cadence while the section cannot be read = %v, want the old one", got)
		}
		swap(body)
		minutes(1, func(int) {})
		if got := p.c.cadence.Load(); got != passes.Scheduled(15*time.Minute) {
			t.Errorf("the cadence a minute after it could be read = %v, want the saved 15 minutes", got)
		}
		for _, line := range []string{"settings unreadable; the values from before count", "settings can be read again and are in force"} {
			if n := rec.Count(line); n != 1 {
				t.Errorf("%q logged %d times, want once", line, n)
			}
		}
	})
}

// TestOneSectionHealsWhileAnotherBreaks: what can be read is in force within a minute,
// whatever another section does, and each says once that it broke or is well.
func TestOneSectionHealsWhileAnotherBreaks(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		rec := capture.Default(t)
		p, _ := newCadenceHarness(t, 360)
		if _, err := p.commitSettings(t.Context(), &settings.Checks{QuickIntervalMinutes: 15}); err != nil {
			t.Fatal(err)
		}
		if _, err := p.commitSettings(t.Context(), &settings.Filters{Ignore: settings.Ignored{77}}); err != nil {
			t.Fatal(err)
		}
		bodies := map[string]string{}
		set := func(section, to string) {
			p.write(t, func(tx *store.Tx) error {
				_, err := tx.Exec("update settings_sections set body = ? where name = ?", to, section)
				return err
			})
		}
		for _, section := range []string{settings.SectionChecks, settings.SectionFilters} {
			p.read(t, func(r *store.ReadTx) (err error) {
				bodies[section], err = store.Value[string](r, "select body from settings_sections where name = ?", section)
				return err
			})
		}
		set(settings.SectionChecks, "[1]")
		if err := p.c.TakeOver(t.Context()); err != nil {
			t.Fatal(err)
		}
		// Both before the loop runs, or it can find nothing broken between the two.
		set(settings.SectionChecks, bodies[settings.SectionChecks])
		set(settings.SectionFilters, "[1]")
		ctx, stop := context.WithCancel(t.Context())
		var loop sync.WaitGroup
		loop.Go(func() { runFeedWatch(ctx, p.c) })
		t.Cleanup(func() { stop(); loop.Wait() })
		minutes(3, func(int) {})
		if got := p.c.cadence.Load(); got != passes.Scheduled(15*time.Minute) {
			t.Errorf("the cadence after its section healed = %v, want the saved 15 minutes", got)
		}
		set(settings.SectionFilters, bodies[settings.SectionFilters])
		minutes(3, func(int) {})
		broken := rec.AttrValuesExact("settings unreadable; the values from before count until they are saved again", "section")
		if want := []string{settings.SectionChecks, settings.SectionFilters}; !slices.Equal(broken, want) {
			t.Errorf("sections said to be broken: %v, want %v", broken, want)
		}
		healed := rec.AttrValuesExact("settings can be read again and are in force", "section")
		if want := []string{settings.SectionChecks, settings.SectionFilters}; !slices.Equal(healed, want) {
			t.Errorf("sections said to be well: %v, want %v", healed, want)
		}
	})
}
