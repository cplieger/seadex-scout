// Package cycle owns running seadex-scout's compare cycle safely: the
// cross-process coalescing that serializes every entry point on one lock, and
// the shutdown-interruption contract that governs what each entry point
// reports.
//
// Two entry points share the lock and this package.
package cycle

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"runtime/debug"
	"time"

	"github.com/cplieger/go/scheduler/v3"
	"github.com/cplieger/seadex-scout/internal/shutdown"
)

// --- Cycle coalescing: the cross-process lock shared by poll and the daemon ---

// dirMode is applied when creating the cycle-lock's parent directory (normally
// /config, which already exists as the mounted volume holding the config and
// state files this lock guards). The report dir's mode is reportfs's own,
// pinned by reportfs.MakeDir for both of that directory's creators.
const dirMode = 0o700

// NewExclusive builds the cross-process cycle coalescer shared by every
// cycle entry point: the daemon's RunLoop ticks (skip mode) and exec'd `poll`
// subcommands (queue mode) serialize on dir/cycle.lock, closing the
// last-writer-wins race two concurrent cycles run on state.json (AniList memo
// and finding-dedupe loss, duplicate alerts) and feed.json.
func NewExclusive(ctx context.Context, dir string) (*scheduler.Exclusive, error) {
	if err := os.MkdirAll(dir, dirMode); err != nil {
		return nil, fmt.Errorf("create cycle lock dir %s: %w", dir, err)
	}
	return scheduler.NewExclusive(dir, scheduler.WithLogger(slog.Default()),
		scheduler.WithGate(ctx.Done())), nil
}

// runOnce is one execution of RunOnce's cycle body under the cycle lock: run the
// cycle and apply the interruption contract (a cancellation observed at any
// point - even when the cycle still managed to complete healthy, e.g. the
// signal landed during the end-of-cycle save - is reported as an interruption,
// since an interrupted run's outcome is not a trustworthy health verdict).
func runOnce(ctx context.Context, sc Cycler) (healthy bool, err error) {
	healthy, panicked := runCycle(ctx, sc)
	if ctx.Err() != nil {
		return healthy, shutdown.Interrupted(ctx)
	}
	if !healthy {
		if panicked {
			// A recovered panic is a code fault, not an arr/ingest fault: the
			// remediation the operator reads must not point at the arr config.
			return healthy, errors.New("compare cycle panicked")
		}
		return healthy, errors.New("compare cycle failed (library ingest)")
	}
	return healthy, nil
}

// executeRuns runs the cycle body under the cycle lock and captures the
// first execution's outcome - this invocation's own run - plus the run count.
// Each execution commits its OWN health verdict inside the locked body
// (recordRunHealth), so no verdict outlives the lock that ordered the cycle
// producing it.
func executeRuns(ctx context.Context, ex *scheduler.Exclusive, sc Cycler, record func(healthy bool)) (outcome scheduler.Outcome, runs int, own, exErr error) {
	outcome, exErr = ex.Run(func() error {
		healthy, err := runOnce(ctx, sc)
		runs++
		err = recordRunHealth(ctx, record, healthy, err)
		if runs == 1 {
			own = err
		} else if err != nil {
			slog.Warn("queued rerun cycle reported an error", "error", err)
		}
		return nil
	})
	return outcome, runs, own, exErr
}

// recordRunHealth commits ONE cycle's health verdict to the shared marker, and
// only when the result is trustworthy. It is called from inside Exclusive's
// locked job body, because the lock must cover the write.
func recordRunHealth(ctx context.Context, record func(healthy bool), healthy bool, cycleErr error) error {
	if ctx.Err() != nil {
		if shutdown.Is(ctx, cycleErr) {
			return cycleErr
		}
		return shutdown.Interrupted(ctx)
	}
	record(healthy)
	return cycleErr
}

// warnCoordinationError logs the coordination-infrastructure diagnostic for an
// invocation whose run still stands despite the error (Ran/RanQueued/Skipped),
// or for one Exclusive failed before recording its demand (anything else -
// reachable only from RunOnce's shutdown branch).
func warnCoordinationError(outcome scheduler.Outcome, err error) {
	switch outcome {
	case scheduler.OutcomeRan, scheduler.OutcomeRanQueued, scheduler.OutcomeSkipped:
		slog.Warn("cycle coordination error after run", "outcome", outcome.String(), "error", err)
	default:
		slog.Warn("cycle coordination failed during shutdown", "outcome", outcome.String(), "error", err)
	}
}

// nonRunResult maps the coalescing outcomes that end a RunOnce WITHOUT an
// own run to its exit contract: Queued/Discarded log success and Gated applies
// the uniform interruption contract.
func nonRunResult(ctx context.Context, outcome scheduler.Outcome) (handled bool, err error) {
	switch outcome {
	case scheduler.OutcomeQueued, scheduler.OutcomeDiscarded:
		msg := "compare cycle already in flight; demand queued for the active runner"
		if outcome == scheduler.OutcomeDiscarded {
			msg = "compare cycle already in flight; demand already covered by the queued rerun"
		}
		slog.Info(msg, "outcome", outcome.String())
		return true, nil
	case scheduler.OutcomeGated:
		return true, shutdown.Interrupted(ctx)
	default:
		return false, nil
	}
}

// RunOnce runs ONE compare cycle under the cross-process cycle lock in QUEUE
// mode - the `poll` subcommand's entry point - and maps the coalescing outcome
// to the caller's exit contract:
//
//   - Ran (or ran plus queued reruns): the exit code reflects this
//     invocation's OWN (first) run - a healthy cycle exits 0, an unhealthy or
//     interrupted one non-zero (see runOnce).
//
// record commits each run's health verdict (OutsideDaemon).
func RunOnce(ctx context.Context, ex *scheduler.Exclusive, sc Cycler, record func(healthy bool)) error {
	// A pre-cancelled invocation must not enqueue demand: Exclusive's gate refuses the
	// RUN, not the queue insertion, so a cancelled poll would add work after shutdown.
	if ctx.Err() != nil {
		return shutdown.Interrupted(ctx)
	}
	outcome, runs, own, exErr := executeRuns(ctx, ex, sc, record)
	if ctx.Err() != nil {
		// Cancellation observed by the time Run returns wins over EVERY outcome, whether
		// it coordinated with a busy owner or serviced another process's queued rerun.
		if exErr != nil {
			warnCoordinationError(outcome, exErr)
		}
		if own != nil && !errors.Is(own, context.Canceled) {
			// The interruption replaces this invocation's own result, so the
			// own run's error has no exit code left to report through.
			slog.Warn("own cycle reported an error before shutdown", "error", own)
		}
		return shutdown.Interrupted(ctx)
	}
	if handled, err := nonRunResult(ctx, outcome); handled {
		return err
	}
	if runs == 0 {
		return fmt.Errorf("cycle coordination failed: %w", exErr)
	}
	if exErr != nil {
		// The run itself completed; a queue-file error only degrades the
		// demand-coalescing bookkeeping, so it is logged rather than failing
		// the cycle this invocation paid for.
		warnCoordinationError(outcome, exErr)
	}
	return own
}

// RunLoop runs a cycle on each tick of a POLL_INTERVAL timer with ±10%
// jitter until ctx is cancelled. The first iteration fires immediately so a
// cycle runs promptly on boot; record commits each cycle's health verdict.
func RunLoop(ctx context.Context, interval time.Duration, ex *scheduler.Exclusive, sc Cycler, record func(healthy bool)) {
	scheduler.RunLoop(ctx, func(ctx context.Context) {
		outcome, err := ex.RunOrSkip(func() error {
			healthy, _ := runCycle(ctx, sc)
			if !healthy && ctx.Err() != nil {
				return nil // shutdown mid-cycle: cancellation is not an ingest fault
			}
			record(healthy)
			return nil
		})
		switch {
		case err == nil:
		case outcome == scheduler.OutcomeNone:
			slog.Error("cycle coordination failed; tick did not run", "error", err)
		default:
			// The tick's cycle ran; a queue-file error only degrades the
			// demand-coalescing bookkeeping.
			warnCoordinationError(outcome, err)
		}
	}, scheduler.LoopOptions{Cadence: scheduler.Scheduled(interval), Jitter: 0.10})
}

// Cycler runs one compare cycle, reporting whether the library ingest was
// healthy. Satisfied by *scout.Scout; a consumer-side seam so the daemon's
// panic shield is testable without a real Scout.
type Cycler interface {
	Cycle(ctx context.Context) bool
}

// runCycle runs one cycle, recovering from a panic so a single bad cycle cannot
// crash the long-lived daemon. A panic is reported as an unhealthy cycle, and
// panicked distinguishes it from the other producer of healthy=false (a failed
// arr walk) so a caller naming the cause to an operator names the right one.
func runCycle(ctx context.Context, sc Cycler) (healthy, panicked bool) {
	defer func() {
		if r := recover(); r != nil {
			slog.Error("cycle panicked", "panic", r, "stack", string(debug.Stack()))
			healthy, panicked = false, true
		}
	}()
	return sc.Cycle(ctx), false
}
