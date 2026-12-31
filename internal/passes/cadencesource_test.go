package passes_test

import (
	"testing"
	"testing/synctest"
	"time"

	"github.com/cplieger/go/core/slogx/capture"
	"github.com/cplieger/seadex-scout/internal/passes"
)

// quickTimes reports when each quick check the daemon ran was started.
func quickTimes(d *daemon) []time.Time {
	var out []time.Time
	for i, k := range d.log.kinds() {
		if k == passes.KindQuick {
			out = append(out, d.log.at(i))
		}
	}
	return out
}

// sleepHealthy sleeps for span a minute at a time and fails the test the first
// minute the container reads unhealthy.
func sleepHealthy(t *testing.T, d *daemon, span time.Duration) {
	t.Helper()
	for end := time.Now().Add(span); time.Now().Before(end); {
		time.Sleep(time.Minute)
		if !d.healthy() {
			t.Fatalf("container unhealthy at %v, deadline %v", time.Now(), d.ex.Deadline(d.cadence))
		}
	}
}

func TestCadenceSwapMovesTimerAndDeadline(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		capture.Default(t)
		d := startDaemon(t, passes.Scheduled(6*time.Hour), map[passes.Kind]time.Duration{
			passes.KindFull:  time.Minute,
			passes.KindQuick: time.Minute,
		}, dueByRule, passed)
		time.Sleep(4 * time.Hour)
		if n := len(quickTimes(d)); n != 0 {
			t.Fatalf("%d quick checks in the first 4 hours of a 6-hour cadence, want 0", n)
		}

		swapped := time.Now()
		d.cadence.Store(passes.Scheduled(15*time.Minute), time.Now())
		if got, want := d.ex.Deadline(d.cadence), swapped.Add(3*time.Hour); !got.Equal(want) {
			t.Errorf("Deadline right after the swap = %v, want %v (the swap + the 3-hour floor)", got, want)
		}
		sleepHealthy(t, d, 4*time.Hour)
		d.stop()

		quick := quickTimes(d)
		if len(quick) == 0 {
			t.Fatal("no quick check in the 4 hours after the swap to a 15-minute cadence")
		}
		if limit := swapped.Add(15*time.Minute + 15*time.Minute/10); quick[0].After(limit) {
			t.Errorf("first quick check after the swap at %v, want by %v (15 minutes plus jitter)", quick[0].Sub(swapped), limit.Sub(swapped))
		}
		if len(quick) < 12 {
			t.Errorf("%d quick checks in 4 hours at the new 15-minute cadence, want one per interval", len(quick))
		}
	})
}

// A Checks save that leaves the cadence as it was is not a change, so it does
// not reset the timer's wait: saves every 10 minutes on a 1-hour cadence still
// let the hourly quick checks through.
func TestCadenceStoreOfTheSameCadenceKeepsTheWait(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		capture.Default(t)
		cadence := passes.Scheduled(time.Hour)
		d := startDaemon(t, cadence, map[passes.Kind]time.Duration{
			passes.KindFull:  time.Minute,
			passes.KindQuick: time.Minute,
		}, dueByRule, passed)
		for range 30 {
			time.Sleep(10 * time.Minute)
			d.cadence.Store(cadence, time.Now())
		}
		d.stop()
		if n := len(quickTimes(d)); n < 4 {
			t.Errorf("%d quick checks in 5 hours of unchanged saves every 10 minutes at a 1-hour cadence, want one per interval", n)
		}
	})
}

func TestCadenceSwapFromTriggerOnlyStartsQuickChecks(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		capture.Default(t)
		d := startDaemon(t, passes.TriggerOnly(), map[passes.Kind]time.Duration{
			passes.KindFull:  time.Minute,
			passes.KindQuick: time.Minute,
		}, dueByRule, passed)
		time.Sleep(2 * time.Hour)
		if n := len(quickTimes(d)); n != 0 {
			t.Fatalf("%d quick checks while trigger-only, want 0", n)
		}

		swapped := time.Now()
		d.cadence.Store(passes.Scheduled(15*time.Minute), time.Now())
		sleepHealthy(t, d, 2*time.Hour)
		quick := quickTimes(d)
		if len(quick) == 0 || quick[0].After(swapped.Add(15*time.Minute+15*time.Minute/10)) {
			t.Fatalf("quick checks after the swap to 15 minutes = %v, want the first within 15 minutes plus jitter of %v", quick, swapped)
		}

		d.cadence.Store(passes.TriggerOnly(), time.Now())
		n := len(quickTimes(d))
		sleepHealthy(t, d, 2*time.Hour)
		if got := len(quickTimes(d)); got != n {
			t.Errorf("%d quick checks after the swap back to trigger-only, want 0", got-n)
		}
		d.stop()
	})
}

// A cadence change restarts the deadline's count: the new cadence is measured
// from the later of the last finished pass and the change, so a swap to a
// shorter interval never finds the deadline already passed.
func TestDeadline_CountsFromTheLastCadenceChange(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ex := instantExecutor(t)
		src := passes.NewCadenceSource(passes.Scheduled(6*time.Hour), time.Time{})
		lastFull := finishPass(t, ex, passes.KindFull)
		if got, want := ex.Deadline(src), lastFull.Add(18*time.Hour); !got.Equal(want) {
			t.Errorf("Deadline before any change = %v, want %v (last pass + three 6-hour intervals)", got, want)
		}

		time.Sleep(4 * time.Hour)
		src.Store(passes.Scheduled(6*time.Hour), time.Now())
		if got, want := ex.Deadline(src), lastFull.Add(18*time.Hour); !got.Equal(want) {
			t.Errorf("Deadline after storing the same cadence = %v, want it unmoved at %v", got, want)
		}
		changed := time.Now()
		src.Store(passes.Scheduled(15*time.Minute), time.Now())
		if got, want := ex.Deadline(src), changed.Add(3*time.Hour); !got.Equal(want) {
			t.Errorf("Deadline after a swap to 15 minutes = %v, want %v (the change + the 3-hour floor)", got, want)
		}
		time.Sleep(time.Hour)
		lastQuick := finishPass(t, ex, passes.KindQuick)
		if got, want := ex.Deadline(src), lastQuick.Add(3*time.Hour); !got.Equal(want) {
			t.Errorf("Deadline after a pass finished past the change = %v, want %v (that pass + the floor)", got, want)
		}

		time.Sleep(time.Hour)
		changed = time.Now()
		src.Store(passes.TriggerOnly(), time.Now())
		if got, want := ex.Deadline(src), changed.Add(27*time.Hour); !got.Equal(want) {
			t.Errorf("Deadline after a swap to trigger-only = %v, want %v (the change + 27h)", got, want)
		}
	})
}

// The change time is the one the caller gives, the committed Checks part's,
// never the moment Store runs: a source built from a stored change, or a
// Store applied late, still counts the deadline from that change.
func TestDeadline_CountsFromTheGivenChangeTime(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ex := instantExecutor(t)
		lastFull := finishPass(t, ex, passes.KindFull)
		time.Sleep(time.Hour)
		changed := time.Now()
		src := passes.NewCadenceSource(passes.Scheduled(15*time.Minute), changed)
		if got, want := ex.Deadline(src), changed.Add(3*time.Hour); !got.Equal(want) {
			t.Errorf("Deadline of a source built with a change after the last pass = %v, want %v (the change + the floor)", got, want)
		}
		if got, want := ex.Deadline(passes.NewCadenceSource(passes.Scheduled(15*time.Minute), time.Time{})),
			lastFull.Add(3*time.Hour); !got.Equal(want) {
			t.Errorf("Deadline of a source that never changed = %v, want %v (the last pass + the floor)", got, want)
		}

		committed := time.Now()
		time.Sleep(10 * time.Minute)
		src.Store(passes.TriggerOnly(), committed)
		if got, want := ex.Deadline(src), committed.Add(27*time.Hour); !got.Equal(want) {
			t.Errorf("Deadline after a Store applied 10 minutes after its commit = %v, want %v (the commit + 27h)", got, want)
		}
	})
}

func TestCadenceSource_LoadReturnsTheLastStore(t *testing.T) {
	src := passes.NewCadenceSource(passes.TriggerOnly(), time.Time{})
	if _, ok := src.Load().Interval(); ok {
		t.Fatalf("Load = %v, want the trigger-only cadence it was built with", src.Load())
	}
	src.Store(passes.Scheduled(time.Hour), time.Now())
	if got, ok := src.Load().Interval(); !ok || got != time.Hour {
		t.Errorf("Load after Store(Scheduled(1h)) = %v, %t; want 1h, true", got, ok)
	}
}
