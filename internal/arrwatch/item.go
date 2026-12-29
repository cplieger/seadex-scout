package arrwatch

import (
	"context"
	"errors"
	"slices"
	"time"

	"github.com/cplieger/seadex-scout/internal/grablog"
)

// itemTimeout bounds ItemHistory, as the open check bounds its read of a copy.
const itemTimeout = 10 * time.Second

// ErrUnheard is ItemHistory's refusal while arr is turned off or its last tick
// failed: without its queue nobody can tell how a download stands.
var ErrUnheard = errors.New("arrwatch: the arr did not answer the last time it was read")

// heardQueue is the queue a tick read, and when the tick started.
type heardQueue struct {
	at    time.Time
	items []grablog.QueueItem
}

// ItemHistory is every download arr, one of targets, knows of its series or
// movie item, from its history there for good, each in its state against the
// queue the last tick read and with a tick's joins. It asks arr on each call,
// writes nothing, and takes at most itemTimeout.
func (w *Watch) ItemHistory(ctx context.Context, targets []Target, arr string, item int) ([]grablog.Download, error) {
	w.mu.Lock()
	queue, heard := w.queues[arr]
	w.mu.Unlock()
	i := slices.IndexFunc(targets, func(t Target) bool { return t.Name == arr })
	if i < 0 || !heard {
		return nil, ErrUnheard
	}
	ctx, cancel := context.WithTimeout(ctx, itemTimeout)
	defer cancel()
	a := targets[i].Arr
	history, err := a.ItemHistory(ctx, item)
	if err != nil {
		return nil, err
	}
	queued := slices.DeleteFunc(slices.Clone(queue.items), func(q grablog.QueueItem) bool { return q.Item != item })
	ds := grablog.Downloads(queue.at, history, queued)
	if er, ok := a.(episodeReader); ok {
		var failed error
		err := w.readEpisodes(ctx, arr, er, ds, func(fn func() error) bool {
			failed = fn()
			return failed == nil
		})
		if err != nil || failed != nil {
			return nil, errors.Join(err, failed)
		}
	}
	return ds, w.join(ctx, arr, ds)
}
