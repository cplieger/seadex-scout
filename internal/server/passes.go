package server

import (
	"context"
	"fmt"

	"github.com/cplieger/go/httpwire"
	"github.com/cplieger/go/keylock"
	"github.com/cplieger/seadex-scout/internal/passes"
	"github.com/cplieger/seadex-scout/internal/wire"
)

// Passes is the executor the pass routes queue on and cancel through.
// Cancel reads the canceller from ctx's actor.
type Passes interface {
	Start(req passes.Request) (passes.Started, error)
	Cancel(ctx context.Context, id uint64) (stopping bool, err error)
}

var _ Passes = (*passes.Executor)(nil)

// passRoutes are passes.start, passes.cancel and entries.recheck.
type passRoutes struct {
	ex Passes
	// entries is the per-AniList-id lock set the override save shares.
	entries *keylock.Set[int]
	rd      *Reads
}

var startKinds = map[wire.StartKind]passes.Kind{
	wire.StartTick: passes.KindQuick, wire.StartReconcile: passes.KindFull, wire.StartReevaluate: passes.KindReevaluate,
}

func (pr *passRoutes) start(_ context.Context, c httpwire.Call[none, none, wire.PassStart, none]) (wire.PassStarted, error) {
	kind, ok := startKinds[c.Body.Kind]
	if !ok {
		// The binder refuses a kind outside StartKind's Values first.
		return wire.PassStarted{}, fmt.Errorf("server: start kind %q has no pass kind", c.Body.Kind)
	}
	return pr.queue(passes.Request{Kind: kind, Source: passes.SourceUI})
}

// recheck queues an entry pass under the AniList id's lock, which that id's
// override save also takes; the pass runs later, outside it.
func (pr *passRoutes) recheck(ctx context.Context, c httpwire.Call[wire.EntryParams, none, none, none]) (wire.PassStarted, error) {
	if _, err := pr.rd.storedEntry(ctx, int(c.Params.ALID), nil); err != nil {
		return wire.PassStarted{}, err
	}
	return pr.queueRecheck(ctx, int(c.Params.ALID))
}

// queueRecheck queues id's entry re-check under id's lock, the one rule
// entries.recheck and entries.verify queue it by.
func (pr *passRoutes) queueRecheck(ctx context.Context, id int) (wire.PassStarted, error) {
	unlock, err := pr.entries.Lock(ctx, id)
	if err != nil {
		return wire.PassStarted{}, err
	}
	defer unlock()
	return pr.queue(passes.Request{Kind: passes.KindEntry, Source: passes.SourceUI, AniListIDs: []int{id}})
}

func (pr *passRoutes) queue(req passes.Request) (wire.PassStarted, error) {
	s, err := pr.ex.Start(req)
	if err != nil {
		return wire.PassStarted{}, err
	}
	return wire.PassStarted{PassID: wire.FromStore[wire.PassID](s.ID), Position: wire.Count(s.Position)}, nil
}

func (pr *passRoutes) cancel(ctx context.Context, c httpwire.Call[wire.PassParams, none, none, none]) (wire.PassCancelled, error) {
	id := wire.ToStore(c.Params.ID)
	stopping, err := pr.ex.Cancel(ctx, id)
	if err != nil {
		return wire.PassCancelled{}, err
	}
	state := wire.CancelDropped
	if stopping {
		state = wire.CancelStopping
	}
	return wire.PassCancelled{PassID: wire.FromStore[wire.PassID](id), State: state}, nil
}
