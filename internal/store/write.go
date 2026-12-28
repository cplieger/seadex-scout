package store

import (
	"cmp"
	"context"
	"errors"
	"log/slog"
	"maps"
	"slices"

	"github.com/cplieger/go/sqlitestore"
)

// Op is one domain operation, declared once by the package that owns it.
type Op struct{ Name string }

type opKey struct{}

// OpOf returns the op of the write whose context ctx is.
func OpOf(ctx context.Context) (string, bool) {
	op, ok := ctx.Value(opKey{}).(Op)
	return op.Name, ok
}

type actorKey struct{}

// The actors a write acts for besides an API key, which acts under its name.
const (
	ActorScout = "scout"
	ActorOwner = "owner"
)

type runKey struct{}

// WithActor names who the writes made on ctx act for: scout, owner,
// arr-watch or an API key's name. Write puts it on every line they queued.
// An empty actor names none.
func WithActor(ctx context.Context, actor string) context.Context {
	return context.WithValue(ctx, actorKey{}, actor)
}

// WithRun names the run row the writes made on ctx belong to. Write puts it
// on every line they queued as run_id; run 0 names none.
func WithRun(ctx context.Context, id uint64) context.Context {
	return context.WithValue(ctx, runKey{}, id)
}

// ActorOf returns the actor WithActor set on ctx.
func ActorOf(ctx context.Context) (string, bool) {
	a, _ := ctx.Value(actorKey{}).(string)
	return a, a != ""
}

// RunOf returns the run WithRun set on ctx.
func RunOf(ctx context.Context) (uint64, bool) {
	id, _ := ctx.Value(runKey{}).(uint64)
	return id, id != 0
}

// LineAttrs is what Write puts before the own attributes of every line a
// write on ctx queued; a line logged directly about such a write, as when it
// failed, carries them too.
func LineAttrs(ctx context.Context) []any {
	var out []any
	if a, ok := ActorOf(ctx); ok {
		out = append(out, slog.String("actor", a))
	}
	if id, ok := RunOf(ctx); ok {
		out = append(out, slog.Uint64("run_id", id))
	}
	return out
}

// ErrUnknown is a write nobody knows the end of; the process is shutting
// down, and every later write and read is refused.
var ErrUnknown = sqlitestore.ErrUnknown

// ErrDamaged is a read or a write that met damage in the file.
var ErrDamaged = sqlitestore.ErrDamaged

// ErrFull is a write there was no room for; nothing was saved.
var ErrFull = sqlitestore.ErrFull

// ErrStopping is every Write's and View's answer after an ErrUnknown.
var ErrStopping = errors.New("store: stopping after a write whose end nobody knows")

// revKind is the kind whose number grows with every write that changed a
// topic, so an answer and a change can be put in order.
const revKind = "rev"

// Write runs fn in one transaction for op and returns nil once it is on the
// disk. An error of fn is returned unchanged and nothing is saved. The first
// write whose end nobody knows (ErrUnknown) logs one ERROR and calls
// Options.OnUnknown. Neither fn nor what it leaves for AfterCommit may write:
// that write would wait for this one.
func (st *Store) Write(ctx context.Context, op Op, fn func(*Tx) error) error {
	if st.stopping.Load() {
		return ErrStopping
	}
	ctx = context.WithValue(ctx, opKey{}, op)
	tx, err := st.save(ctx, op, fn)
	if err != nil {
		st.classify(ctx, op, err)
		return err
	}
	if st.opts.BeforeLines != nil {
		st.opts.BeforeLines(ctx)
	}
	tx.writeLines(ctx)
	return nil
}

// save runs fn in its transaction and then what it left for AfterCommit, one
// write at a time, so these run in the order of the writes.
func (st *Store) save(ctx context.Context, op Op, fn func(*Tx) error) (*Tx, error) {
	select {
	case st.turn <- struct{}{}:
		defer func() { <-st.turn }()
	case <-ctx.Done():
		return nil, context.Cause(ctx)
	}
	var tx *Tx
	err := st.db.Save(ctx, func(ctx context.Context, sq *sqlitestore.Tx) error {
		tx = &Tx{r: ReadTx{ctx: ctx, tx: sq}, op: op}
		if err := fn(tx); err != nil {
			return err
		}
		if st.opts.Refuse != nil {
			if err := st.opts.Refuse(op.Name); err != nil {
				return err
			}
		}
		return tx.number(ctx)
	})
	if err != nil {
		return nil, err
	}
	for _, fn := range tx.after {
		fn()
	}
	return tx, nil
}

// number raises the number of each topic the write changed, and Rev with
// them.
func (tx *Tx) number(ctx context.Context) error {
	if len(tx.topics) == 0 {
		return nil
	}
	for _, t := range append(slices.Sorted(maps.Keys(tx.topics)), revKind) {
		if _, err := tx.r.tx.Changed(ctx, t); err != nil {
			return err
		}
	}
	return nil
}

func (tx *Tx) writeLines(ctx context.Context) {
	common := LineAttrs(ctx)
	for _, l := range tx.lines {
		log := cmp.Or(l.log, slog.Default())
		log.Log(ctx, l.level, l.msg, append(slices.Clip(common), l.args...)...)
	}
}

func (st *Store) classify(ctx context.Context, op Op, err error) {
	switch {
	case errors.Is(err, sqlitestore.ErrUnknown):
		if !st.stopping.CompareAndSwap(false, true) {
			return
		}
		slog.Error("store write failed", append(LineAttrs(ctx), "op", op.Name, "error", err)...)
		if st.opts.OnUnknown != nil {
			st.opts.OnUnknown()
		}
	case errors.Is(err, sqlitestore.ErrFull):
		slog.Error("the store has no room to save; nothing was saved", append(LineAttrs(ctx), "op", op.Name)...)
	default:
		st.noteDamage(op.Name, err)
	}
}

// View runs fn on one moment of the file. It has 30 seconds: read what is
// needed and return.
func (st *Store) View(ctx context.Context, fn func(*ReadTx) error) error {
	if st.stopping.Load() {
		return ErrStopping
	}
	err := st.db.Read(ctx, func(ctx context.Context, tx *sqlitestore.Tx) error {
		return fn(&ReadTx{ctx: ctx, tx: tx})
	})
	if err != nil {
		st.noteDamage("read", err)
	}
	return err
}
