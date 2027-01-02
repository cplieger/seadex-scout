package main

import (
	"context"
	"slices"
	"time"

	"github.com/cplieger/go/health/v2"
	"github.com/cplieger/seadex-scout/internal/status"
	"github.com/cplieger/seadex-scout/internal/store"
)

// What stands is told again while it does, for alerts/logql.yaml: conditions twice within the
// 25 minutes that its rules look back, and findings twice within their 12 hours, each with room
// for a line that gets lost.
const (
	repeatConditions = 10 * time.Minute
	repeatFindings   = 5 * time.Hour
)

func newConditionLog() *health.ConditionLog {
	codes := status.Codes()
	l, err := health.NewConditionLog(codes, health.ConditionLogOptions{Detail: meaningOf(codes), Repeat: repeatConditions})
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
// call, and what stands again when it is time. Only one loop may call it. That checks are late is told once one since the start is:
// the server can have been off, and the first check is under way.
func (c *composed) tell(ctx context.Context) {
	c.ex.Weigh(ctx)
	wrong, unknown := c.reads.Wrong(ctx)
	for i := range wrong {
		wrong[i].Unhealthy = wrong[i].Unhealthy || wrong[i].Code == status.DeadlinePassed
	}
	if !c.ex.Overdue(c.cadence, c.clock.Now()) {
		wrong = slices.DeleteFunc(wrong, func(w health.Condition) bool {
			return w.Code == status.DeadlinePassed || w.Code == status.FullCheckStale
		})
	}
	c.conditions.Record(wrong, unknown...)
	if now := c.clock.Now(); now.Sub(c.toldOpen) >= repeatFindings {
		if err := c.db.db.ViewAlone(ctx, func(r *store.ReadTx) error { return c.schema.alerts.Repeat(r, now) }); err == nil { // else the store's own condition is told
			c.toldOpen = now
		}
	}
}
