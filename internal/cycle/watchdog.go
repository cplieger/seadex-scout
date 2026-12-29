package cycle

import (
	"context"
	"log/slog"
	"os"
	"time"

	"github.com/cplieger/go/health/v2"
)

// healthLeaseFactor is how many poll intervals of silence the health marker
// tolerates before the probe calls the compare loop wedged.
const healthLeaseFactor = 3

// coldReconcileAllowance is the floor on the marker freshness lease: the time a
// FULL pass is allowed to take before the probe may call the loop wedged.
//
// It is a measured allowance, not a guess.
const coldReconcileAllowance = 3 * time.Hour

// WatchdogLease is the freshness lease the DAEMON arms against its own interval:
// 0 (no watchdog) in external mode, else healthLeaseFactor intervals, floored at
// coldReconcileAllowance. The arithmetic - including the non-positive-interval
// disarm and the saturation a wrapped deadline would otherwise turn into a
// silent disarm - is health.Lease's.
func WatchdogLease(interval time.Duration) time.Duration {
	return health.Lease{
		Interval: interval,
		Cycles:   healthLeaseFactor,
		Floor:    coldReconcileAllowance,
	}.Duration()
}

// watchdogPollDivisor sets how often the watchdog re-checks the marker's age,
// as a fraction of the lease. Checking at a fraction rather than at the lease
// itself bounds how long a wedge stays unreported to lease + lease/divisor.
const watchdogPollDivisor = 6

// StartWedgeWatchdog marks the container unhealthy when no pass has completed
// within lease. It returns a func that stops the watchdog and waits for its
// goroutine to exit; calling it more than once is safe.
func StartWedgeWatchdog(ctx context.Context, status *health.Status, path string, lease time.Duration) func() {
	if lease <= 0 {
		return func() {}
	}
	// The watchdog runs on its OWN cancellable child of ctx, so the returned func can
	// STOP it rather than only wait for it: ctx also drives the cycle loop, so stopping
	// the watchdog earlier would otherwise block forever.
	watchCtx, stop := context.WithCancel(ctx)
	done := make(chan struct{})
	go func() {
		defer close(done)
		watchMarker(watchCtx, status, path, lease)
	}()
	return func() {
		stop()
		<-done
	}
}

// watchMarker is StartWedgeWatchdog's loop body: it re-checks the marker's age
// every lease/watchdogPollDivisor and marks unhealthy once the lease is past.
func watchMarker(ctx context.Context, status *health.Status, path string, lease time.Duration) {
	tick := time.NewTicker(lease / watchdogPollDivisor)
	defer tick.Stop()
	warned := false
	for {
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
			warned = checkMarkerAge(status, path, lease, warned)
		}
	}
}

// checkMarkerAge marks the container unhealthy when the marker is older than
// lease, returning the new warned state so the diagnostic is emitted once per
// wedge rather than once per tick (a wedged loop stays wedged, and this line
// exists to name the cause, not to count it). It reads the file's age, not
// status.Fresh, because a `poll` process refreshes the file too. A marker it
// cannot read already probes unhealthy.
func checkMarkerAge(status *health.Status, path string, lease time.Duration, warned bool) bool {
	info, err := os.Stat(path)
	if err != nil {
		return warned
	}
	age := time.Since(info.ModTime())
	if age <= lease {
		return false
	}
	if !warned {
		slog.Error("no cycle has completed within the health lease; marking unhealthy",
			"age", age.Round(time.Second), "lease", lease)
	}
	status.Set(false)
	return true
}
