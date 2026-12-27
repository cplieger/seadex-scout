package store

import (
	"cmp"
	"context"
	"errors"
	"log/slog"
	"slices"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/cplieger/bolttable"
	"github.com/cplieger/go/slogx"
)

// WriteAllowance is the time one write may take, its wait for the writer
// included: the health lease of a loop that writes between beats. It is an
// allowance the store does not enforce.
const WriteAllowance = 5 * time.Minute

// Kind is a write's transaction kind.
type Kind string

// The transaction kinds.
const (
	KindPublish  Kind = "publish"
	KindProgress Kind = "progress"
	KindAction   Kind = "action"
	KindObserve  Kind = "observe"
	KindCare     Kind = "care"
)

// Op is one domain operation, declared once by the slice that owns it.
// Batch groups the op's concurrent calls into one commit.
type Op struct {
	Name  string
	Kind  Kind
	Batch bool
}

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
	ActorSeed  = "seed"
)

type runKey struct{}

// WithActor names who the writes made on ctx act for: scout, owner, seed,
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
// write on ctx queued; a line logged directly about such a write, as when its
// commit failed, carries them too.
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

// Tx is the transaction a Write body runs in. Tx.AfterCommit is
// bolttable's: it runs only after this transaction committed.
type Tx struct {
	*bolttable.Tx
	meta    *metaTables
	lines   []line
	op      Op
	seq     uint64
	stamped bool
}

type line struct {
	log   *slog.Logger
	msg   string
	args  []any
	level slog.Level
}

// Op returns the op this transaction runs.
func (tx *Tx) Op() Op { return tx.op }

// Seq returns this transaction's change sequence value, one above the head
// the transaction started from; every call in one transaction returns the
// same value.
func (tx *Tx) Seq() (uint64, error) {
	if tx.stamped {
		return tx.seq, nil
	}
	row, _, err := tx.meta.seq.Get(tx.Read(), metaKey)
	if err != nil {
		return 0, err
	}
	row.Head++
	if err := tx.meta.seq.Put(tx.Tx, metaKey, &row); err != nil {
		return 0, err
	}
	tx.seq, tx.stamped = row.Head, true
	return tx.seq, nil
}

// Head returns the change sequence's head as this transaction sees it: the
// value Seq stamped when it did, else the committed head. It stamps nothing.
func (tx *Tx) Head() (uint64, error) {
	if tx.stamped {
		return tx.seq, nil
	}
	row, _, err := tx.meta.seq.Get(tx.Read(), metaKey)
	return row.Head, err
}

// Line queues a diagnostics line, written only once this transaction
// committed.
func (tx *Tx) Line(level slog.Level, msg string, args ...any) {
	tx.lines = append(tx.lines, line{level: level, msg: msg, args: args})
}

// LineTo is Line through log rather than the default logger, for a
// component that logs through its own.
func (tx *Tx) LineTo(log *slog.Logger, level slog.Level, msg string, args ...any) {
	tx.lines = append(tx.lines, line{log: log, level: level, msg: msg, args: args})
}

// ErrStopping is every Write's answer once a commit's outcome was unknown:
// the process is shutting down, and the write ran nothing.
var ErrStopping = errors.New("store: stopping after an unknown commit")

// Write runs fn in one transaction for op and returns the transaction's
// error unchanged. A write fault (bolttable.ErrCommit) leaves the commit's
// outcome unknown: the first logs one ERROR and calls
// Options.OnCommitUnknown, and every Write starting after that returns
// ErrStopping without a transaction. bolttable v1 frees the writer before
// Write sees the fault, so a Write that started before it still runs fn,
// and can commit once. A corrupt row marks its table corrupt; anything else is the caller's
// refusal.
func (st *Store) Write(ctx context.Context, op Op, fn func(*Tx) error) error {
	if st.stopping.Load() {
		return ErrStopping
	}
	ctx = context.WithValue(ctx, opKey{}, op)
	var last *Tx
	run := func(btx *bolttable.Tx) error {
		tx := &Tx{Tx: btx, op: op, meta: &st.schema.meta}
		last = tx
		if err := st.ensureCreated(btx, OriginFresh); err != nil {
			return err
		}
		return fn(tx)
	}
	var err error
	if op.Batch {
		err = st.db.Batch(ctx, run)
	} else {
		err = st.db.Update(ctx, run)
	}
	if err != nil {
		st.classify(ctx, op, err)
		return err
	}
	st.created.Store(true)
	if st.opts.BeforeLines != nil {
		st.opts.BeforeLines(ctx)
	}
	common := LineAttrs(ctx)
	for _, l := range last.lines {
		log := cmp.Or(l.log, slog.Default())
		log.Log(ctx, l.level, l.msg, append(slices.Clip(common), l.args...)...)
	}
	return nil
}

func (st *Store) classify(ctx context.Context, op Op, err error) {
	switch {
	case errors.Is(err, bolttable.ErrCommit):
		// One Batch commit fails every caller it grouped: only the first stops the store.
		if !st.stopping.CompareAndSwap(false, true) {
			return
		}
		attrs := append(LineAttrs(ctx), "op", op.Name, "kind", string(op.Kind), "cause", causeOf(err))
		if reason := slogx.Reason(err); reason != "" {
			attrs = append(attrs, "reason", reason)
		}
		slog.Error("store write failed", append(attrs, "error", err)...)
		if st.opts.OnCommitUnknown != nil {
			st.opts.OnCommitUnknown()
		}
	case errors.Is(err, bolttable.ErrCorrupt):
		st.markCorrupt(op.Name, err)
	}
}

// causeOf names a write fault's errno from a fixed list, so the value stays a
// small closed set; the line's reason carries the system's own text. bbolt
// passes a failure to grow the file as text only
// (https://github.com/etcd-io/bbolt/blob/v1.5.0/db.go#L1245), so that one is
// "other".
func causeOf(err error) string {
	for _, c := range []struct {
		name  string
		errno syscall.Errno
	}{{"ENOSPC", syscall.ENOSPC}, {"EROFS", syscall.EROFS}, {"EIO", syscall.EIO}} {
		if errors.Is(err, c.errno) {
			return c.name
		}
	}
	return "other"
}

// factsChanged runs Options.OnFactsChanged.
func (st *Store) factsChanged() {
	if st.opts.OnFactsChanged != nil {
		st.opts.OnFactsChanged()
	}
}

// Kinds returns every transaction kind.
func Kinds() []Kind {
	return []Kind{KindPublish, KindProgress, KindAction, KindObserve, KindCare}
}

type corruptSet struct {
	tables map[string]bool
	mu     sync.Mutex
}

// note adds table and reports whether this is its first meeting.
func (c *corruptSet) note(table string) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.tables == nil {
		c.tables = map[string]bool{}
	}
	first := !c.tables[table]
	c.tables[table] = true
	return first
}

// Corrupt lists the tables a read or write found a corrupt row in, by
// "namespace.table".
func (st *Store) Corrupt() []string {
	st.corrupt.mu.Lock()
	defer st.corrupt.mu.Unlock()
	out := make([]string, 0, len(st.corrupt.tables))
	for t := range st.corrupt.tables {
		out = append(out, t)
	}
	slices.Sort(out)
	return out
}

// markCorrupt records the table ErrCorrupt names. A table logs ERROR at its
// first meeting only (an error naming no table, at each); nothing is
// written, since the next start's Verify resets a derived namespace.
func (st *Store) markCorrupt(op string, err error) {
	st.noteCorrupt(op, corruptTable(err), err)
}

// noteCorrupt is markCorrupt for a table already named.
func (st *Store) noteCorrupt(op, table string, err error) {
	if table == "" {
		slog.Error("store row does not decode", "op", op, "table", table, "error", err)
		return
	}
	if !st.corrupt.note(table) {
		return
	}
	attrs := []any{"op", op, "table", table, "error", err}
	if ns, _, _ := strings.Cut(table, "."); st.schema.class[ns] == Derived {
		attrs = append(attrs, "fix", "restart: the start-time check resets derived data")
	}
	slog.Error("store row does not decode", attrs...)
	st.factsChanged()
}

// corruptTable reads "namespace.table" out of ErrCorrupt's message, which
// bolttable formats as "...: table <ns>.<name>, key <fp>" or "...: index
// <ns>.<table>.<index>, key <fp>" (bolttable corrupt.go).
func corruptTable(err error) string {
	msg := err.Error()
	for _, kind := range []string{": table ", ": index "} {
		_, rest, ok := strings.Cut(msg, kind)
		if !ok {
			continue
		}
		name, _, _ := strings.Cut(rest, ",")
		parts := strings.SplitN(name, ".", 3)
		if len(parts) < 2 {
			return ""
		}
		return parts[0] + "." + parts[1]
	}
	return ""
}
