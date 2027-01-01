package main

import (
	"context"
	"slices"

	"github.com/cplieger/go/health/v2"
	"github.com/cplieger/seadex-scout/internal/status"
)

func newConditionLog() *health.ConditionLog {
	codes := status.Codes()
	l, err := health.NewConditionLog(codes, health.ConditionLogOptions{Detail: meaningOf(codes)})
	if err != nil {
		panic(err) // it refuses a negative Repeat alone
	}
	return l
}

// meaningOf answers what each of codes means.
func meaningOf(codes health.Codes) func(code string) string {
	return func(code string) string {
		if at := slices.IndexFunc(codes, func(c health.Code) bool { return c.Name == code }); at >= 0 {
			return codes[at].Meaning
		}
		return ""
	}
}

// tell writes what of GET /api/status's conditions has begun, changed or ended since the last
// call. Only one loop may call it. That checks are late is told once one since the start is:
// the server can have been off, and the first check is under way.
func (c *composed) tell(ctx context.Context) {
	wrong, unknown := c.reads.Wrong(ctx)
	if !c.ex.Overdue(c.cadence, c.clock.Now()) {
		wrong = slices.DeleteFunc(wrong, func(w health.Condition) bool {
			return w.Code == status.DeadlinePassed || w.Code == status.FullCheckStale
		})
	}
	c.conditions.Record(wrong, unknown...)
}
