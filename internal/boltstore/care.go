package boltstore

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"time"
)

// Schedule is when the care driver runs a retention function.
type Schedule string

// The care schedules.
const (
	Hourly Schedule = "hourly"
	Daily  Schedule = "daily"
)

// OpCarePrune is the op of each retention function's transaction.
var OpCarePrune = Op{Name: "care.prune", Kind: KindCare}

// RetainFunc deletes at most 1,000 of its table's expired rows and reports
// whether more remain.
type RetainFunc func(tx *Tx, now time.Time) (more bool, err error)

type retention struct {
	fn    RetainFunc
	table string
	sched Schedule
}

// Retain registers fn as the retention function of table t, run on sched.
// It refuses a registration after Open, an unknown schedule and a table s
// does not declare.
func Retain(s *Schema, t TableSpec, sched Schedule, fn RetainFunc) error {
	if s.sealed {
		return errSealed
	}
	if sched != Hourly && sched != Daily {
		return fmt.Errorf("store: unknown care schedule %q", sched)
	}
	if fn == nil {
		return errors.New("store: nil retention function")
	}
	qname := t.Namespace.Name + "." + t.Name
	if s.names[t.Prefix] != qname {
		return fmt.Errorf("store: retention for undeclared table %s", qname)
	}
	s.care = append(s.care, retention{table: qname, sched: sched, fn: fn})
	return nil
}

// RunCare runs every retention function registered for sched, each in its
// own care.prune writes, repeated while it answers more and ctx is live,
// and calls beat after each of those writes returns. A function that fails
// is logged and the others still run; the driver deletes nothing itself.
func (st *Store) RunCare(ctx context.Context, sched Schedule, now time.Time, beat func()) {
	for _, r := range st.schema.care {
		if r.sched != sched {
			continue
		}
		for ctx.Err() == nil {
			var more bool
			err := st.Write(ctx, OpCarePrune, func(tx *Tx) error {
				var err error
				more, err = r.fn(tx, now)
				return err
			})
			beat()
			if err != nil {
				if ctx.Err() == nil {
					slog.Error("store retention failed", "table", r.table, "error", err)
				}
				break
			}
			if !more {
				break
			}
		}
	}
}
