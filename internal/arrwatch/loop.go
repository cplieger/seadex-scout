package arrwatch

import (
	"context"
	"log/slog"
	"sync"
	"time"

	"github.com/cplieger/go/health/v2"
)

// callBudget is the longest one arr call may take: the arr clients send it
// once, and arrapi's attempt timeout is 120 seconds (arrapi
// internal/transport/config.go). A gate that holds the arr refuses at once.
const callBudget = 120 * time.Second

// Lease is the watch loop's health lease: a tick, then the longest gap
// between two beats in a round, since a round beats after every arr call
// answers as well as after its wake.
var Lease = health.Lease{Interval: Interval, Cycles: 1, Timeout: callBudget, Attempts: 1}

// Target is one enabled arr a round of the watch reads.
type Target struct {
	Arr  Arr
	Name string
}

// Loop is what Run reads its rounds from. Ticks is the watch's ticker,
// which the caller owns; Beat records a turn of the loop's health lease;
// Targets are the arrs enabled now; Ready is whether a full check has
// completed, before which no round reads, so a first read's records can
// join the copies that check judged.
type Loop struct {
	Ticks   <-chan time.Time
	Beat    func()
	Targets func() []Target
	Ready   func() bool
}

// Run starts a round on each of l.Ticks and after each commit grablog's
// Answered signals, until ctx ends; it returns once the round in flight
// has. It calls l.Beat after every wake and after every arr call a round
// makes. A round ticks every target at once, each from its own start time,
// and logs a tick it could not store.
func (w *Watch) Run(ctx context.Context, l Loop) {
	for {
		select {
		case <-ctx.Done():
			return
		case <-l.Ticks:
		case <-w.t.src.Grabs.Answered():
		}
		l.Beat()
		w.round(ctx, &l)
	}
}

func (w *Watch) round(ctx context.Context, l *Loop) {
	if !l.Ready() {
		return
	}
	var wg sync.WaitGroup
	for _, tg := range l.Targets() {
		wg.Go(func() {
			if err := w.Tick(ctx, w.now(), tg.Name, tg.Arr, l.Beat); err != nil && ctx.Err() == nil {
				slog.Error("arr watch tick not stored", "arr", tg.Name, "error", err)
			}
		})
	}
	wg.Wait()
}
