package store

import (
	"context"
	"errors"
	"log/slog"
	"time"

	"github.com/cplieger/go/sqlitestore"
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
	return PruneBy(statement, func(*ReadTx) (time.Duration, error) { return kept, nil }, topics...)
}

// PruneBy is Prune where a setting says how long a row is kept. While that cannot be
// read nothing goes.
func PruneBy(statement string, by func(*ReadTx) (time.Duration, error), topics ...string) RetainFunc {
	return func(tx *Tx, now time.Time) (bool, error) {
		kept, err := by(tx.Read())
		if err != nil {
			return false, err
		}
		n, err := tx.ExecFor(topics, statement, MillisOf(now.Add(-kept)), pruneBatch)
		return n == pruneBatch, err
	}
}

// pruneBatch is the most rows one retention write deletes.
const pruneBatch = 1000

// Check reads both files whole and answers each fault found, logged too. One in
// the app's makes Damaged true, one in the people's sets PeopleDamagedAt.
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
	people, err := st.checkPeople(ctx)
	return append(faults, people...), err
}

// checkPeople checks the people's file, unless it did not open, which the
// start has told.
func (st *Store) checkPeople(ctx context.Context) (faults []string, err error) {
	db, err := st.People()
	if err != nil {
		return nil, nil
	}
	faults, err = db.Check(ctx)
	if errors.Is(err, sqlitestore.ErrDamaged) {
		faults, err = []string{err.Error()}, nil
	}
	if err != nil || len(faults) == 0 {
		return nil, err
	}
	for i, f := range faults {
		faults[i] = peopleName + ".db: " + f
	}
	at := st.opts.now()
	if st.peopleDamagedAt.CompareAndSwap(nil, &at) {
		slog.Error("the accounts are damaged, so signing in and API keys can fail; stop the container and run `store check`, which says what helps", "faults", len(faults), "fault", faults[0])
		st.factsChanged()
	}
	return faults, nil
}

// PeopleDamagedAt is when Check found damage in the people's file, zero for
// never.
func (st *Store) PeopleDamagedAt() time.Time {
	if at := st.peopleDamagedAt.Load(); at != nil {
		return *at
	}
	return time.Time{}
}
