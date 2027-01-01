package arrwatch

import (
	"context"
	"log/slog"
	"time"

	"github.com/cplieger/go/health/v2"
	"github.com/cplieger/seadex-scout/internal/store"
)

// callBudget is the longest one arr call may take: the arr clients send it
// once, and arrapi's attempt timeout is 120 seconds (arrapi
// internal/transport/config.go). A gate that holds the arr refuses at once.
const callBudget = 120 * time.Second

// Lease is the health lease of the loop of one arr: a tick, then the longest
// gap between two beats in a round, since a round beats after every call of the
// arr answers as well as after its wake.
var Lease = health.Lease{Interval: Interval, Cycles: 1, Timeout: callBudget, Attempts: 1}

// Target is one enabled arr a round of the watch reads, with the tag of the
// settings Arr was made from.
type Target struct {
	Arr  Arr
	Name string
	Tag  string
}

// Loop is what Run reads the rounds of one arr from. Ticks is its ticker,
// which the caller owns; Beat records a turn of the loop's health lease;
// Target is that arr as it is now, on false while it is turned off. After hears of each round
// that is over, and when it began.
type Loop struct {
	Ticks  <-chan time.Time
	Beat   func()
	Target func() (tg Target, on bool)
	After  func(ctx context.Context, began time.Time)
}

// Run asks arr at once, then on each of l.Ticks, until ctx ends; it returns
// once the round in flight has. It calls l.Beat before every round and after every call one
// makes. Each arr has a Run of its own, so one that does not answer holds up no other.
func (w *Watch) Run(ctx context.Context, arr string, l Loop) {
	for {
		l.Beat()
		began := w.now()
		w.round(ctx, arr, &l)
		if l.After != nil {
			l.After(ctx, began)
		}
		select {
		case <-ctx.Done():
			return
		case <-l.Ticks:
		}
	}
}

// round ticks arr while it is turned on, and else forgets what it once said.
func (w *Watch) round(ctx context.Context, arr string, l *Loop) {
	tg, on := l.Target()
	if !on {
		w.heard(arr, heardQueue{}, nil)
		return
	}
	if err := w.Tick(ctx, w.now(), tg, l.Beat); err != nil && ctx.Err() == nil && !store.NoSaves(err) {
		slog.Warn("arr.watch.store_failed", "detail", "the arr watch could not use its store", "arr", arr, "error", err)
	}
}
