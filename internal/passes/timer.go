package passes

import (
	"context"
	"log/slog"
	"sync"
	"time"

	"github.com/cplieger/go/scheduler/v3"
)

// timerJitter spreads each scheduled wake across ±10% of the interval.
const timerJitter = 0.10

// RunTimer submits the timer's passes to ex until ctx is done: at start what first answers
// then (FirstPass's choice), then a full check when fullDue says one is due, asked
// every MinInterval on either cadence, and on a Scheduled cadence a quick
// check at each interval wake when no full check is due; a TriggerOnly start
// whose first is a quick check submits nothing. A wake while ex is busy
// submits nothing, so a long pass is never queued twice. A change in src
// restarts the wait from the change on the new cadence, with no fire at the
// change itself.
func RunTimer(ctx context.Context, src *CadenceSource, ex *Executor, fullDue func(now time.Time) bool, first func() Kind) {
	fireOnStart, firstPending := true, true
	pick := func(scheduled bool) (Kind, bool) {
		switch {
		case firstPending:
			firstPending = false
			kind := first()
			return kind, kind != KindQuick || scheduled
		case fullDue(ex.clock.Now()):
			return KindFull, true
		default:
			return KindQuick, scheduled
		}
	}
	for ctx.Err() == nil {
		c, _, changed := src.watch()
		loopCtx, cancel := context.WithCancel(ctx)
		go func() {
			select {
			case <-changed:
				cancel()
			case <-loopCtx.Done():
			}
		}()
		runTimerLoop(loopCtx, c, ex, pick, fireOnStart)
		cancel()
		fireOnStart = false
	}
}

// runTimerLoop runs the MinInterval full-check wake and, on a Scheduled
// cadence, the interval wake beside it. The interval wake alone would leave an
// interval over a day without its daily full check, and the executor's loop
// past BeatLease.
func runTimerLoop(ctx context.Context, c Cadence, ex *Executor, pick func(scheduled bool) (Kind, bool), fireOnStart bool) {
	interval, scheduled := c.Interval()
	var mu sync.Mutex
	wake := func(scheduledWake bool) func(context.Context) {
		return func(context.Context) {
			mu.Lock()
			defer mu.Unlock()
			if ex.busy() {
				return
			}
			kind, submit := pick(scheduledWake)
			if !submit {
				return
			}
			if _, err := ex.Submit(Request{Kind: kind, Source: SourceTimer}); err != nil {
				slog.Warn("timer could not queue a pass", "kind", kind, "reason", err)
			}
		}
	}
	// A loop with no last run runs at once.
	var last time.Time
	if !fireOnStart {
		last = time.Now()
	}
	hourly := scheduler.Scheduled(MinInterval)
	if !scheduled {
		scheduler.RunLoop(ctx, wake(false), scheduler.LoopOptions{Cadence: hourly, Last: last})
		return
	}
	var wg sync.WaitGroup
	wg.Go(func() {
		scheduler.RunLoop(ctx, wake(false), scheduler.LoopOptions{Cadence: hourly, Last: time.Now()})
	})
	scheduler.RunLoop(ctx, wake(true), scheduler.LoopOptions{Cadence: scheduler.Scheduled(interval), Last: last, Jitter: timerJitter})
	wg.Wait()
}
