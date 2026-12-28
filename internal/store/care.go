package store

import (
	"context"
	"log/slog"
	"time"
)

// OpCarePrune is the op of each retention function's writes.
var OpCarePrune = Op{Name: "care.prune"}

// RetainFunc deletes at most 1,000 of its table's expired rows and reports
// whether more remain, so a person's save never waits long.
type RetainFunc func(tx *Tx, now time.Time) (more bool, err error)

type retention struct {
	fn   RetainFunc
	name string
}

// Retain registers fn as the retention function of the rows name says, which
// RunCare runs. Call it before the first RunCare.
func (st *Store) Retain(name string, fn RetainFunc) {
	st.care = append(st.care, retention{name: name, fn: fn})
}

// RunCare runs every retention function, each in writes of its own,
// repeated while it answers more and ctx is live, and calls beat after each
// of those writes returns. A function that fails is logged and the others
// still run.
func (st *Store) RunCare(ctx context.Context, now time.Time, beat func()) {
	for _, r := range st.care {
		for ctx.Err() == nil {
			var more bool
			err := st.Write(ctx, OpCarePrune, func(tx *Tx) (err error) {
				more, err = r.fn(tx, now)
				return err
			})
			beat()
			if err != nil {
				if ctx.Err() == nil {
					slog.Error("store retention failed", "rows", r.name, "error", err)
				}
				break
			}
			if !more {
				break
			}
		}
	}
}

// Prune is the RetainFunc of statement, a delete of rows topics name, that
// takes the oldest time kept and the most rows it may delete.
func Prune(statement string, kept time.Duration, topics ...string) RetainFunc {
	return func(tx *Tx, now time.Time) (bool, error) {
		n, err := tx.ExecFor(topics, statement, MillisOf(now.Add(-kept)), pruneBatch)
		return n == pruneBatch, err
	}
}

// pruneBatch is the most rows one retention write deletes.
const pruneBatch = 1000

// Check reads the whole file and answers each fault found in it, logged
// too; one makes Damaged true.
func (st *Store) Check(ctx context.Context) (faults []string, err error) {
	if faults, err = st.db.Check(ctx); err != nil {
		st.noteDamage("check", err)
		return nil, err
	}
	for _, f := range faults {
		slog.Error("the store's check found a fault", "fault", f)
	}
	if len(faults) > 0 && st.damaged.CompareAndSwap(false, true) {
		st.factsChanged()
	}
	return faults, nil
}
