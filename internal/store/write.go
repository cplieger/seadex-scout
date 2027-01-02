package store

import (
	"context"
	"errors"
	"log/slog"
	"maps"
	"slices"
	"time"

	"github.com/cplieger/go/core/slogx"
	"github.com/cplieger/go/sqlitestore"
)

// Op is one domain operation, declared once by the package that owns it.
type Op struct{ Name string }

type actorKey struct{}

// ActorScout is the app itself, which a write acts for that no person's or
// key's request makes.
const ActorScout = "scout"

type runKey struct{}

// WithActor names who the writes made on ctx act for: scout, arr-watch
// or whoever sent the request. Write puts it on every line they queued.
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

// runOf returns the run WithRun set on ctx.
func runOf(ctx context.Context) (uint64, bool) {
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
	if id, ok := runOf(ctx); ok {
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

// NoSaves reports that err is of a store that takes no save now and says so by itself: its
// folder is gone, no room is left, or its disk refuses it. Work that would fetch something to save
// does not begin.
func NoSaves(err error) bool {
	return errors.Is(err, sqlitestore.ErrGone) || errors.Is(err, sqlitestore.ErrFull) || errors.Is(err, sqlitestore.ErrDisk)
}

// full is the line of a store without room and failing that of a disk that takes nothing, each told
// once an hour: each save would write it.
var full, failing = slogx.NewLimited(time.Hour, 1), slogx.NewLimited(time.Hour, 1)

// ErrStopping is every Write's and View's answer after an ErrUnknown.
var ErrStopping = errors.New("store: stopping after a write whose end nobody knows")

// Write runs fn in one transaction for op and returns nil once it is on the
// disk. An error of fn is returned unchanged and nothing is saved. The first
// write whose end nobody knows (ErrUnknown) logs one ERROR and calls
// Options.OnUnknown. Neither fn nor what it leaves for AfterCommit may write:
// that write would wait for this one.
func (st *Store) Write(ctx context.Context, op Op, fn func(*Tx) error) error {
	if st.stopping.Load() {
		return ErrStopping
	}
	tx, err := st.save(ctx, op, fn)
	if err != nil {
		return err
	}
	st.writeLines(ctx, tx)
	return nil
}

// save runs fn in its transaction and then what it left for AfterCommit, one
// write at a time, so these run in the order of the writes.
func (st *Store) save(ctx context.Context, op Op, fn func(*Tx) error) (*Tx, error) {
	done, err := st.takeTurn(ctx)
	if err != nil {
		return nil, err
	}
	defer done()
	var tx *Tx
	err = st.db.Save(ctx, func(ctx context.Context, sq *sqlitestore.Tx) error {
		tx = &Tx{r: ReadTx{ctx: ctx, tx: sq}, op: op}
		return st.run(tx, fn)
	})
	if err != nil {
		st.classify(ctx, op, err)
		return nil, err
	}
	st.landed(tx)
	return tx, nil
}

// takeTurn waits until no write is under way, and lets none begin until done.
func (st *Store) takeTurn(ctx context.Context) (done func(), err error) {
	select {
	case st.turn <- struct{}{}:
		return func() { <-st.turn }, nil
	case <-ctx.Done():
		return nil, context.Cause(ctx)
	}
}

// ViewAlone is View with no write until fn has ended, for a fn that tells the log what it reads:
// the line that ends something comes after it then, or its end is read.
func (st *Store) ViewAlone(ctx context.Context, fn func(*ReadTx) error) error {
	done, err := st.takeTurn(ctx)
	if err != nil {
		return err
	}
	defer done()
	return st.View(ctx, fn)
}

// run is fn in tx.
func (st *Store) run(tx *Tx, fn func(*Tx) error) error {
	if err := fn(tx); err != nil {
		return err
	}
	if st.opts.Refuse != nil {
		return st.opts.Refuse(tx.op.Name)
	}
	return nil
}

// landed does what tx, which is on the disk, left for after it.
func (st *Store) landed(tx *Tx) {
	topics := slices.Sorted(maps.Keys(tx.topics))
	if st.opts.Told != nil && len(topics) > 0 {
		st.opts.Told(topics)
	}
	for _, fn := range tx.after {
		fn()
	}
	if st.opts.OnSaved != nil {
		for _, topic := range topics {
			st.opts.OnSaved(topic, tx.topics[topic])
		}
	}
}

// OpSettings is a save of the settings with all that follows from it.
var OpSettings = Op{Name: "settings.save"}

// kindJoined numbers the saves of Join: a save that was taken back gives its number to
// the next one, so whatever stands under a number the file has reached is on the disk.
const kindJoined = "joined"

// Join runs fn in sq, a save of the app's file that the settings' calls make. What fn
// leaves for after the commit waits for Settle.
func (st *Store) Join(ctx context.Context, sq *sqlitestore.Tx, op Op, fn func(*Tx) error) error {
	tx := &Tx{r: ReadTx{ctx: ctx, tx: sq}, op: op}
	if err := st.run(tx, fn); err != nil {
		return err
	}
	n, err := sq.Changed(ctx, kindJoined)
	if err != nil {
		return err
	}
	st.joinedMu.Lock()
	defer st.joinedMu.Unlock()
	st.joined[n] = func() {
		st.landed(tx)
		st.writeLines(ctx, tx)
	}
	return nil
}

// Settle does what the joined saves left that are on the disk, in their order.
func (st *Store) Settle(ctx context.Context) error {
	var n map[string]uint64
	err := st.View(ctx, func(r *ReadTx) (err error) {
		_, n, err = r.tx.Numbers(ctx, kindJoined)
		return err
	})
	if err != nil {
		return err
	}
	done, err := st.takeTurn(ctx)
	if err != nil {
		return err
	}
	defer done()
	st.joinedMu.Lock()
	var left []func()
	for _, k := range slices.Sorted(maps.Keys(st.joined)) {
		if k <= n[kindJoined] {
			left = append(left, st.joined[k])
			delete(st.joined, k)
		}
	}
	st.joinedMu.Unlock()
	for _, do := range left {
		do()
	}
	return nil
}

func (st *Store) writeLines(ctx context.Context, tx *Tx) {
	if st.opts.BeforeLines != nil {
		st.opts.BeforeLines(ctx)
	}
	common := LineAttrs(ctx)
	for i := range tx.lines {
		l := &tx.lines[i]
		rec := slog.NewRecord(l.rec.Time, l.rec.Level, l.rec.Message, l.rec.PC)
		rec.Add(common...)
		l.rec.Attrs(func(a slog.Attr) bool { rec.AddAttrs(a); return true })
		_ = l.to.Handle(ctx, rec) // as slog itself does
	}
}

func (st *Store) classify(ctx context.Context, op Op, err error) {
	switch {
	case errors.Is(err, sqlitestore.ErrUnknown):
		if !st.stopping.CompareAndSwap(false, true) {
			return
		}
		slog.Error("store.write.failed", append(LineAttrs(ctx), "op", op.Name, "error", err)...)
		if st.opts.OnUnknown != nil {
			st.opts.OnUnknown()
		}
	case errors.Is(err, sqlitestore.ErrFull):
		full.Log(ctx, slog.Default(), slog.LevelError, "", "store.write.no_room", append(LineAttrs(ctx), "op", op.Name, "detail", "nothing was saved")...)
	case errors.Is(err, sqlitestore.ErrDisk):
		failing.Log(ctx, slog.Default(), slog.LevelError, "", "store.write.disk_failed", append(LineAttrs(ctx), "op", op.Name, "detail", "the disk takes nothing, so nothing was saved: it can only be read, or it is failing", "error", err)...)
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
