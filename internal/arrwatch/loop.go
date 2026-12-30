package arrwatch

import (
	"context"
	"log/slog"
	"slices"
	"sync"
	"time"

	"github.com/cplieger/go/health/v2"
	"github.com/cplieger/seadex-scout/internal/library"
	"github.com/cplieger/seadex-scout/internal/store"
)

// callBudget is the longest one arr call may take: the arr clients send it
// once, and arrapi's attempt timeout is 120 seconds (arrapi
// internal/transport/config.go). A gate that holds the arr refuses at once.
const callBudget = 120 * time.Second

// Lease is the watch loop's health lease: a tick, then the longest gap
// between two beats in a round, since a round beats after every arr call
// answers as well as after its wake.
var Lease = health.Lease{Interval: Interval, Cycles: 1, Timeout: callBudget, Attempts: 1}

// Target is one enabled arr a round of the watch reads, at the version of the
// connections Arr was made from.
type Target struct {
	Arr     Arr
	Name    string
	Version uint64
}

// Loop is what Run reads its rounds from. Ticks is the watch's ticker,
// which the caller owns; Beat records a turn of the loop's health lease;
// Targets are the arrs enabled now. After hears of each round that is over, and when it
// began.
type Loop struct {
	Ticks   <-chan time.Time
	Beat    func()
	Targets func() []Target
	After   func(ctx context.Context, began time.Time)
}

// Run makes a round at once, then on each of l.Ticks and after each stored
// answer to an attempt, until ctx ends; it returns once the round in flight
// has. It calls l.Beat before every round and after every arr call one
// makes.
func (w *Watch) Run(ctx context.Context, l Loop) {
	for {
		l.Beat()
		began := w.now()
		w.round(ctx, &l)
		if l.After != nil {
			l.After(ctx, began)
		}
		select {
		case <-ctx.Done():
			return
		case <-l.Ticks:
		case <-w.src.Grabs.Answered():
		}
	}
}

// round ticks every target at once, each from its own start time, forgets
// what an arr that is no target any more once said, and tells of the attempts
// the clock alone moved on.
func (w *Watch) round(ctx context.Context, l *Loop) {
	targets := l.Targets()
	for _, arr := range []string{library.ArrSonarr, library.ArrRadarr} {
		if !slices.ContainsFunc(targets, func(t Target) bool { return t.Name == arr }) {
			w.heard(arr, heardQueue{}, nil)
		}
	}
	var wg sync.WaitGroup
	for _, tg := range targets {
		wg.Go(func() {
			if err := w.Tick(ctx, w.now(), tg, l.Beat); err != nil && ctx.Err() == nil {
				slog.Error("the arr watch could not use its store", "arr", tg.Name, "error", err)
			}
		})
	}
	wg.Wait()
	w.tellLapsed(ctx)
}

// tellLapsed tells of an attempt whose CallWindow ended since the round
// before: no write and no answer of an arr does.
func (w *Watch) tellLapsed(ctx context.Context) {
	now := w.now()
	if w.lapsed.IsZero() {
		w.lapsed = now
	}
	var lapsed bool
	if err := w.st.View(ctx, func(r *store.ReadTx) (err error) {
		lapsed, err = w.src.Grabs.Lapsed(r, w.lapsed, now)
		return err
	}); err != nil {
		if ctx.Err() == nil {
			slog.Error("the arr watch could not use its store", "error", err)
		}
		return
	}
	w.lapsed = now
	if lapsed && w.src.Changed != nil {
		w.src.Changed()
	}
}
