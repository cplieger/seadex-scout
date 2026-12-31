package main

import (
	"context"
	"slices"

	"github.com/cplieger/go/health/v2"
	"github.com/cplieger/seadex-scout/internal/healthstate"
	"github.com/cplieger/seadex-scout/internal/store"
)

// toldCodes are what the log tells the beginning and the end of beside the components'
// problems: what is wrong with the store and with how people reach the app.
func toldCodes() health.Codes {
	return slices.Concat(store.ConditionCodes(), healthstate.AccessCodes())
}

func newConditionLog() *health.ConditionLog {
	codes := toldCodes()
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

// tell writes what of toldCodes has begun, changed or ended since the last call. Only one loop
// may call it.
func (c *composed) tell(ctx context.Context) {
	c.conditions.Record(slices.Concat(c.db.db.Conditions(ctx), c.reach.conditions(ctx)))
}
