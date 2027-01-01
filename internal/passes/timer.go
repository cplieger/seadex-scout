package passes

import (
	"context"
	"log/slog"
	"sync"
	"time"

	"github.com/cplieger/go/scheduler/v3"
)

const (
	// timerJitter spreads each scheduled quick check across ±10% of the interval.
	timerJitter = 0.10
	// fullLook is how often RunTimer looks whether a full check is due.
	fullLook = time.Minute
)

// RunTimer submits the timer's passes to ex until ctx is done: at once first, unless that is
// a quick check and the cadence is TriggerOnly, then a full check whenever due answers so,
// asked every fullLook, and on a Scheduled cadence a quick check at each interval. A wake
// while ex is busy submits nothing, so a long pass is never queued twice. A change in src
// restarts the wait of the quick checks on the new cadence, with none at the change itself.
func RunTimer(ctx context.Context, src *CadenceSource, ex *Executor, due func() (due, repeat bool), first Request) {
	var mu sync.Mutex
	submit := func(kind Kind, repeat bool) {
		if _, err := ex.Submit(Request{Kind: kind, Source: SourceTimer, Repeat: repeat}); err != nil {
			slog.Warn("scan.pass.unqueued", "detail", "the timer asks again at its next turn", "kind", kind, "reason", err)
		}
	}
	wakes := func(ctx context.Context, every time.Duration, jitter float64, wake func()) {
		scheduler.RunLoop(ctx, func(context.Context) {
			mu.Lock()
			defer mu.Unlock()
			if !ex.busy() {
				wake()
			}
		}, scheduler.LoopOptions{Cadence: scheduler.Scheduled(every), Last: time.Now(), Jitter: jitter})
	}
	if _, scheduled := src.Load().Interval(); scheduled || first.Kind != KindQuick {
		submit(first.Kind, first.Repeat)
	}
	var wg sync.WaitGroup
	wg.Go(func() {
		wakes(ctx, fullLook, 0, func() {
			if ok, repeat := due(); ok {
				submit(KindFull, repeat)
			}
		})
	})
	for ctx.Err() == nil {
		onCadence(ctx, src, func(ctx context.Context, every time.Duration) {
			wakes(ctx, every, timerJitter, func() { submit(KindQuick, false) })
		})
	}
	wg.Wait()
}

// onCadence runs quick with src's interval until src changes or ctx ends, and nothing on a
// TriggerOnly cadence.
func onCadence(ctx context.Context, src *CadenceSource, quick func(ctx context.Context, every time.Duration)) {
	c, _, changed := src.watch()
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	go func() {
		select {
		case <-changed:
			cancel()
		case <-ctx.Done():
		}
	}()
	if interval, scheduled := c.Interval(); scheduled {
		quick(ctx, interval)
	}
	<-ctx.Done()
}
