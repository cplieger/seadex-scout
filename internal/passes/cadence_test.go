package passes_test

import (
	"context"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"slices"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/cplieger/go/core/slogx/capture"
	"github.com/cplieger/go/health/v2"
	"github.com/cplieger/seadex-scout/internal/healthmark"
	"github.com/cplieger/seadex-scout/internal/passes"
)

func finishPass(t *testing.T, ex *passes.Executor, kind passes.Kind) time.Time {
	t.Helper()
	tk := submit(t, ex, kind)
	synctest.Wait()
	result(t, tk)
	return time.Now()
}

func instantExecutor(t *testing.T) *passes.Executor {
	t.Helper()
	ex := newExecutor(t, func(context.Context, passes.Request) passes.Outcome { return passed })
	startExecutor(t, ex)
	return ex
}

// The Scheduled rows are v2's watchdog lease table, three intervals floored at
// the 3-hour cold full-check allowance, until the daily full check's 27 hours
// come first.
func TestDeadline_Scheduled(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ex := instantExecutor(t)
		lastFull := finishPass(t, ex, passes.KindFull)
		time.Sleep(11 * time.Hour)
		lastFinished := finishPass(t, ex, passes.KindQuick)
		for name, tc := range map[string]struct {
			interval time.Duration
			want     time.Time
		}{
			"the shipped 15-minute cadence takes the floor": {15 * time.Minute, lastFinished.Add(3 * time.Hour)},
			"the crossover point":                           {time.Hour, lastFinished.Add(3 * time.Hour)},
			"just above the crossover scales":               {time.Hour + time.Minute, lastFinished.Add(3*time.Hour + 3*time.Minute)},
			"a 3-hour interval keeps three intervals":       {3 * time.Hour, lastFinished.Add(9 * time.Hour)},
			"a 12-hour interval takes the full check's":     {12 * time.Hour, lastFull.Add(27 * time.Hour)},
			"a 48-hour interval takes the full check's":     {48 * time.Hour, lastFull.Add(27 * time.Hour)},
			"an interval under the minimum is raised to it": {5 * time.Minute, lastFinished.Add(3 * time.Hour)},
		} {
			got := ex.Deadline(passes.NewCadenceSource(passes.Scheduled(tc.interval), time.Time{}))
			if !got.Equal(tc.want) {
				t.Errorf("%s: Deadline(Scheduled{%v}) = %v, want %v (last full check %v, last pass %v)", name, tc.interval, got, tc.want, lastFull, lastFinished)
			}
		}
	})
}

func TestDeadline_TriggerOnly(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ex := instantExecutor(t)
		lastFull := finishPass(t, ex, passes.KindFull)
		want := lastFull.Add(27 * time.Hour)
		if got := ex.Deadline(passes.NewCadenceSource(passes.TriggerOnly(), time.Time{})); !got.Equal(want) {
			t.Errorf("the full check was the last pass: Deadline(TriggerOnly) = %v, want %v (last full check + 27h)", got, want)
		}
		time.Sleep(20 * time.Hour)
		finishPass(t, ex, passes.KindQuick)
		if got := ex.Deadline(passes.NewCadenceSource(passes.TriggerOnly(), time.Time{})); !got.Equal(want) {
			t.Errorf("a triggered quick check since: Deadline(TriggerOnly) = %v, want %v (last full check + 27h)", got, want)
		}
	})
}

// Before a pass finishes there is no last pass to count from, so the deadline
// counts from the executor's start, for every caller.
func TestDeadline_BeforeAnyPassCountsFromTheStart(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		start := time.Now()
		ex := newExecutor(t, func(context.Context, passes.Request) passes.Outcome { return passed })
		time.Sleep(time.Hour)
		for name, tc := range map[string]struct {
			cadence passes.Cadence
			want    time.Duration
		}{
			"scheduled":    {passes.Scheduled(15 * time.Minute), 3 * time.Hour},
			"trigger-only": {passes.TriggerOnly(), 27 * time.Hour},
		} {
			if got, want := ex.Deadline(passes.NewCadenceSource(tc.cadence, time.Time{})), start.Add(tc.want); !got.Equal(want) {
				t.Errorf("%s: Deadline before any pass = %v, want %v (the start + %v)", name, got, want, tc.want)
			}
		}
	})
}

func TestFullCheckDue(t *testing.T) {
	last := time.Date(2026, 11, 4, 3, 0, 0, 0, time.UTC)
	for name, tc := range map[string]struct {
		last   time.Time
		now    time.Time
		failed int
		want   bool
	}{
		"no full check yet":                 {time.Time{}, last, 0, true},
		"one minute short of a day":         {last, last.Add(24*time.Hour - time.Minute), 0, false},
		"a day after the last":              {last, last.Add(24 * time.Hour), 0, true},
		"well past a day after it":          {last, last.Add(30 * time.Hour), 0, true},
		"14 minutes after the first failed": {last, last.Add(14 * time.Minute), 1, false},
		"15 minutes after the first failed": {last, last.Add(15 * time.Minute), 1, true},
		"15 minutes after the fourth":       {last, last.Add(15 * time.Minute), 4, true},
		"59 minutes after the fifth":        {last, last.Add(59 * time.Minute), 5, false},
		"an hour after the fifth":           {last, last.Add(time.Hour), 5, true},
		"3 hours after the sixth":           {last, last.Add(3 * time.Hour), 6, false},
		"4 hours after the sixth":           {last, last.Add(4 * time.Hour), 6, true},
		"23 hours after the seventh":        {last, last.Add(23 * time.Hour), 7, false},
		"a day after the hundredth":         {last, last.Add(24 * time.Hour), 100, true},
	} {
		t.Run(name, func(t *testing.T) {
			if got := passes.FullCheckDue(tc.last, tc.now, tc.failed); got != tc.want {
				t.Errorf("FullCheckDue(%v, %v, %d) = %t, want %t", tc.last, tc.now, tc.failed, got, tc.want)
			}
		})
	}
}

func TestGuaranteedInterval(t *testing.T) {
	for name, tc := range map[string]struct {
		quick time.Duration
		want  time.Duration
	}{
		"Scheduled(15m)":                 {15 * time.Minute, 15 * time.Minute},
		"Scheduled(5m), raised":          {5 * time.Minute, passes.MinInterval},
		"Scheduled(48h), the daily full": {48 * time.Hour, passes.FullCheckInterval},
		"trigger-only":                   {0, passes.FullCheckInterval},
	} {
		t.Run(name, func(t *testing.T) {
			if got := passes.GuaranteedInterval(tc.quick); got != tc.want {
				t.Errorf("GuaranteedInterval(%v) = %v, want %v", tc.quick, got, tc.want)
			}
		})
	}
}

// daemon runs an executor, its timer and the health owner with the
// executor's per-pass loop inside a synctest bubble until stop is called.
// fullDue is the timer's due rule.
type daemon struct {
	ex      *passes.Executor
	cadence *passes.CadenceSource
	marks   *healthmark.Status
	log     *runLog
	stop    func()
}

// healthy reports whether /healthz, which the image HEALTHCHECK asks,
// answers 200.
func (d *daemon) healthy() bool {
	rec := httptest.NewRecorder()
	health.CheckHandler(d.marks.Checks()...).ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/healthz", nil))
	return rec.Code == http.StatusOK
}

// failing lists the sentences of the daemon's failing health checks.
func (d *daemon) failing() []string {
	var out []string
	for _, c := range d.marks.Checks() {
		if !c.Signal.Healthy() {
			out = append(out, c.Reason)
		}
	}
	return out
}

// passed is the outcome of a pass that finished; refused is that of a pass
// whose every arr refused the connection.
var (
	passed  = passes.Outcome{OK: true}
	refused = passes.Outcome{Reason: "library walk failed: connection refused"}
)

// passesSentence is the pass executor loop's /healthz sentence.
const passesSentence = "the pass executor has stopped finishing passes"

// unreadableSentence is /healthz's sentence for a store that cannot open as
// store_unreadable.
const unreadableSentence = "the store cannot be opened (store_unreadable); stop the container and run " +
	"seadex-scout store restore <backup> or seadex-scout store reset seadex-scout"

func startDaemon(t *testing.T, c passes.Cadence, passTime map[passes.Kind]time.Duration, fullDue func(*passes.Executor, time.Time) bool, out passes.Outcome) *daemon {
	t.Helper()
	d := &daemon{log: &runLog{}, cadence: passes.NewCadenceSource(c, time.Time{})}
	d.marks = healthmark.New()
	beat, err := d.marks.Loop(healthmark.LoopPasses, passes.BeatLease)
	if err != nil {
		t.Fatalf("Loop(passes, BeatLease): %v", err)
	}
	f := openRuns(t)
	d.ex = passes.NewExecutor(func(_ context.Context, req passes.Request) passes.Outcome {
		d.log.add(req)
		time.Sleep(passTime[req.Kind])
		return out
	}, f.st, f.runs, passes.WithBeat(beat.Beat))
	ctx, cancel := context.WithCancel(t.Context())
	ran, owned := make(chan struct{}), make(chan struct{})
	go func() {
		defer close(owned)
		_ = d.marks.Run(ctx)
	}()
	d.marks.Ready()
	go func() {
		defer close(ran)
		d.ex.Run(ctx)
	}()
	// The start's choice asks the test's fullDue, as every later wake does.
	first := passes.KindQuick
	if fullDue(d.ex, time.Now()) {
		first = passes.KindFull
	}
	go passes.RunTimer(ctx, d.cadence, d.ex, func(now time.Time) bool { return fullDue(d.ex, now) }, func() passes.Kind { return first })
	// A pass mid-sleep is durably blocked, so synctest.Wait alone can return
	// before Run does and leave the bubble with a goroutine still asleep.
	d.stop = func() {
		cancel()
		d.ex.Close()
		<-ran
		<-owned
		synctest.Wait()
	}
	return d
}

func dueByAge(ex *passes.Executor, now time.Time) bool {
	return passes.FullCheckDue(ex.LastFullFinished(), now, ex.FailedFulls())
}

func TestTriggerOnly_DailyFullChecksKeepTheContainerHealthy(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		rec := capture.Default(t)
		d := startDaemon(t, passes.TriggerOnly(), map[passes.Kind]time.Duration{passes.KindFull: 50 * time.Second}, dueByAge, passed)
		for minute := range 72 * 60 {
			time.Sleep(time.Minute)
			if !d.healthy() {
				t.Errorf("container unhealthy %d minutes into a trigger-only run with daily full checks", minute+1)
				break
			}
		}
		d.stop()

		kinds := d.log.kinds()
		if len(kinds) < 3 {
			t.Errorf("%d full checks in 72 hours, want one a day (got %v)", len(kinds), kinds)
		}
		for i, k := range kinds {
			if k != passes.KindFull {
				t.Errorf("pass %d is %s, want the timer to submit only full checks when trigger-only", i, k)
			}
		}
		for _, r := range d.log.all() {
			if r.Source != passes.SourceTimer {
				t.Errorf("request %+v, want source timer", r)
			}
		}
		if n := rec.CountLevel(slog.LevelError, ""); n != 0 {
			t.Errorf("%d ERROR lines, want 0: %v", n, rec.Messages())
		}
	})
}

func TestTriggerOnly_AWithheldFullCheckMarksUnhealthyAt27Hours(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		capture.Default(t)
		var fulls atomic.Int32
		const fullTime = 50 * time.Second
		d := startDaemon(t, passes.TriggerOnly(), map[passes.Kind]time.Duration{passes.KindFull: fullTime},
			func(ex *passes.Executor, now time.Time) bool {
				if fulls.Load() > 0 {
					return false
				}
				if dueByAge(ex, now) {
					fulls.Add(1)
					return true
				}
				return false
			}, passed)
		boot := time.Now()
		time.Sleep(27 * time.Hour)
		if !d.healthy() {
			t.Errorf("unhealthy at %v, before the 27-hour deadline after the last full check", time.Since(boot))
		}
		time.Sleep(fullTime + 2*time.Minute)
		if d.healthy() {
			t.Errorf("still healthy at %v, past the deadline of the full check that finished at %v", time.Since(boot), fullTime)
		}

		// A full check that finishes beats the loop, which holds again.
		if _, err := d.ex.Submit(passes.Request{Kind: passes.KindFull, Source: passes.SourcePoll}); err != nil {
			t.Fatalf("Submit(full) = %v", err)
		}
		time.Sleep(fullTime + 2*time.Minute)
		if !d.healthy() {
			t.Errorf("still unhealthy at %v, after a full check finished within the deadline", time.Since(boot))
		}
		d.stop()
	})
}

// A finished pass clears only the executor loop's sentence: a reason
// another owner set still stands.
func TestPassesLoop_ClearsOnlyItsOwnSentence(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		capture.Default(t)
		const fullTime = time.Minute
		d := startDaemon(t, passes.TriggerOnly(), map[passes.Kind]time.Duration{passes.KindFull: fullTime},
			func(*passes.Executor, time.Time) bool { return false }, passed)
		time.Sleep(27*time.Hour + 2*time.Minute)
		if got, want := d.failing(), []string{passesSentence}; !slices.Equal(got, want) {
			t.Fatalf("failing checks 27h2m into a trigger-only run with no pass finished = %v, want %v", got, want)
		}

		d.marks.SetStoreUnavailable(healthmark.ClassUnreadable)
		if _, err := d.ex.Submit(passes.Request{Kind: passes.KindFull, Source: passes.SourcePoll}); err != nil {
			t.Fatalf("Submit(full) = %v", err)
		}
		time.Sleep(fullTime + 2*time.Minute)
		if got, want := d.failing(), []string{unreadableSentence}; !slices.Equal(got, want) {
			t.Errorf("failing checks after a full check beat the loop = %v, want %v", got, want)
		}
		if d.healthy() {
			t.Error("container healthy while store_unreadable stands")
		}
		d.stop()
	})
}

// A wedged executor, its pass never returning, fails /healthz naming the
// executor once BeatLease passes from the start, the other checks holding.
func TestWedgedExecutorFailsOnceItsLeasePasses(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		capture.Default(t)
		d := startDaemon(t, passes.Scheduled(15*time.Minute), map[passes.Kind]time.Duration{
			passes.KindFull: 1000 * time.Hour,
		}, dueByAge, passed)
		boot := time.Now()
		time.Sleep(passes.BeatLease.Duration() - time.Minute)
		if !d.healthy() {
			t.Errorf("unhealthy at %v with a pass running, within the %v lease: %v", time.Since(boot), passes.BeatLease.Duration(), d.failing())
		}
		time.Sleep(2 * time.Minute)
		if got, want := d.failing(), []string{passesSentence}; !slices.Equal(got, want) {
			t.Errorf("failing checks at %v, past the lease with the pass still running = %v, want %v", time.Since(boot), got, want)
		}
		d.stop()
	})
}

// Container health counts the app's own faults only: a Sonarr that refuses
// every connection fails each pass, and the container stays healthy.
func TestTriggerOnly_FailingFullChecksKeepTheContainerHealthy(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		capture.Default(t)
		d := startDaemon(t, passes.TriggerOnly(), map[passes.Kind]time.Duration{passes.KindFull: time.Second}, dueByAge, refused)
		for minute := range 72 * 60 {
			time.Sleep(time.Minute)
			if !d.healthy() {
				t.Errorf("container unhealthy %d minutes into a trigger-only run whose full checks all fail", minute+1)
				break
			}
		}
		d.stop()

		if n := countKind(d.log.kinds(), passes.KindFull); n != 9 {
			t.Errorf("%d full checks in 72 hours, want 9: seven in the first hours, then one a day", n)
		}
	})
}

func TestScheduled_FailingPassesKeepTheContainerHealthy(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		capture.Default(t)
		d := startDaemon(t, passes.Scheduled(15*time.Minute), map[passes.Kind]time.Duration{
			passes.KindFull:  time.Minute,
			passes.KindQuick: time.Second,
		}, dueByAge, refused)
		for minute := range 25 * 60 {
			time.Sleep(time.Minute)
			if !d.healthy() {
				t.Errorf("container unhealthy %d minutes into a scheduled run whose passes all fail", minute+1)
				break
			}
		}
		d.stop()

		if n := countKind(d.log.kinds(), passes.KindFull); n != 7 {
			t.Errorf("%d full checks in 25 hours, want 7 with growing waits between them", n)
		}
	})
}

func TestScheduled_TimerSubmitsQuickChecksAndADailyFullCheck(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		capture.Default(t)
		cadence := passes.Scheduled(15 * time.Minute)
		d := startDaemon(t, cadence, map[passes.Kind]time.Duration{
			passes.KindFull:  20 * time.Minute,
			passes.KindQuick: time.Minute,
		}, dueByAge, passed)
		time.Sleep(25 * time.Hour)
		if !d.healthy() {
			t.Error("container unhealthy on a schedule whose passes all finish")
		}
		d.stop()

		kinds := d.log.kinds()
		if len(kinds) == 0 || kinds[0] != passes.KindFull {
			t.Fatalf("passes = %v, want the first to be a full check", kinds)
		}
		if n := countKind(kinds, passes.KindFull); n != 2 {
			t.Errorf("%d full checks in 25 hours, want 2 (boot and a day later), never one per interval: %v", n, kinds)
		}
		if n := countKind(kinds, passes.KindQuick); n < 80 {
			t.Errorf("%d quick checks in 25 hours at a 15-minute cadence, want one per interval: %v", n, kinds)
		}
	})
}

// A Scheduled timer asks for the due full check between its own wakes, so an
// interval longer than a day, or a day with a long full check, still gets one
// full check a day and keeps the executor's loop inside BeatLease.
func TestScheduled_LongIntervalsKeepADailyFullCheck(t *testing.T) {
	for name, tc := range map[string]struct {
		interval, fullTime time.Duration
	}{
		"a 48-hour interval":                    {48 * time.Hour, 10 * time.Minute},
		"a 24-hour interval, a 40-minute check": {24 * time.Hour, 40 * time.Minute},
	} {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				capture.Default(t)
				d := startDaemon(t, passes.Scheduled(tc.interval), map[passes.Kind]time.Duration{
					passes.KindFull:  tc.fullTime,
					passes.KindQuick: time.Minute,
				}, dueByAge, passed)
				const days = 6
				for minute := range days * 24 * 60 {
					time.Sleep(time.Minute)
					if !d.healthy() {
						t.Errorf("container unhealthy %d minutes into a run whose passes all finish: %v", minute+1, d.failing())
						break
					}
				}
				d.stop()
				if n := countKind(d.log.kinds(), passes.KindFull); n < days || n > days+1 {
					t.Errorf("%d full checks in %d days, want one a day: %v", n, days, d.log.kinds())
				}
			})
		})
	}
}

func countKind(kinds []passes.Kind, k passes.Kind) int {
	return len(slices.DeleteFunc(slices.Clone(kinds), func(x passes.Kind) bool { return x != k }))
}
