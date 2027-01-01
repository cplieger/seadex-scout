package store

import (
	"context"
	"log/slog"
	"time"
)

// opCarePrune is the op of each retention function's writes.
var opCarePrune = Op{Name: "care.prune"}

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
			err := st.Write(ctx, opCarePrune, func(tx *Tx) (err error) {
				more, err = r.fn(tx, now)
				return err
			})
			beat()
			if err != nil {
				if ctx.Err() == nil && !NoSaves(err) {
					slog.Warn("store.retention.failed", "rows", r.name, "error", err)
				}
				break
			}
			if !more {
				break
			}
		}
	}
}

// Expired answers which rows of a table are too old at now: those of a time after from and
// before to, none for a zero to. While it cannot say it, nothing goes.
type Expired func(r *ReadTx, now time.Time) (from, to time.Time, err error)

// Prune is the RetainFunc of statement, a delete of rows topics name, that takes the two
// times of by, 0 for no from, and the most rows it may delete.
func Prune(statement string, by Expired, topics ...string) RetainFunc {
	return func(tx *Tx, now time.Time) (bool, error) {
		from, to, err := by(tx.Read(), now)
		if err != nil || to.IsZero() {
			return false, err
		}
		n, err := tx.ExecFor(topics, statement, MillisOrZero(from), MillisOf(to), pruneBatch)
		return n == pruneBatch, err
	}
}

// pruneBatch is the most rows one retention write deletes.
const pruneBatch = 1000
