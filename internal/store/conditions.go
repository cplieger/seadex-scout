package store

import (
	"context"
	"errors"
	"log/slog"
	"slices"
	"sync"
	"time"

	"github.com/cplieger/go/core/slogx"
	"github.com/cplieger/go/health/v2"
	"github.com/cplieger/go/sqlitestore"
	"github.com/cplieger/go/sqlitestore/backup"
	"github.com/cplieger/go/storewire/settingsapi"
)

// CondLost is a new store in the place of one that is gone, while nobody has set the app up in
// it: a backup, or the key file of the one before, is still there.
const CondLost = "store_lost"

// ConditionCodes are what can be wrong with the store's files, with their backups and with
// the settings in them.
func ConditionCodes() health.Codes {
	own := func(name, meaning string) health.Code {
		return health.Code{Name: name, Level: health.LevelProblem, Urgent: true, Meaning: meaning}
	}
	return slices.Concat(health.Codes{
		own(string(ReasonUnreadable), "the store could not be opened, because its file is gone, damaged or not readable"),
		own(string(ReasonFormat), "the store could not be opened, because another version wrote it"),
		own(string(ReasonUpdateFailed), "the store could not be opened, because an update of it did not go through"),
		own(CondLost, "the store is gone, and a backup or the key file of it is still there"),
	}, sqlitestore.ConditionCodes(), backup.ConditionCodes(), settingsapi.ConditionCodes())
}

// lastConditions are what the last call of Conditions answered.
type lastConditions struct {
	of []health.Condition
	mu sync.Mutex
}

// unasked is a store that does not say all of how it is, told once an hour.
var unasked = slogx.NewLimited(time.Hour, 4)

// Conditions are what is wrong now with the files, the backups and the settings. What nobody
// can tell now, such as the room on a disk that does not answer, is as the last call had it.
// Damage of the people's file is left out: PeopleDamagedAt.
func (st *Store) Conditions(ctx context.Context) []health.Condition {
	st.last.mu.Lock()
	defer st.last.mu.Unlock()
	var all []health.Condition
	if at := st.lostAt.Load(); at != nil {
		all = append(all, health.Condition{Code: CondLost, Level: health.LevelProblem, Since: at.UTC().Truncate(time.Second)})
	}
	all = append(all, slices.Concat(st.ofFile(ctx, FileName), st.ofFile(ctx, peopleName))...)
	if at := st.damagedAt.Load(); at != nil && !slices.ContainsFunc(all, isDamage) {
		all = append(all, health.Condition{Code: sqlitestore.CondDamaged, ID: FileName, Level: health.LevelProblem, Since: at.UTC().Truncate(time.Second)})
	}
	all = append(all, st.files.Backups.State(time.Now()).Conditions...)
	err := st.View(ctx, func(r *ReadTx) error {
		wait, err := settingsapi.Conditions(r.ctx, r.tx)
		all = append(all, wait...)
		return err
	})
	if err != nil {
		all = append(all, st.asWas(func(c *health.Condition) bool { return slices.Contains(settingsapi.ConditionCodes().Names(), c.Code) })...)
	}
	st.last.of = all
	return slices.Clone(all)
}

func isDamage(c health.Condition) bool { return c.Code == sqlitestore.CondDamaged }

// ofFile are those of the file name, none for one that is not open: the sign-in tells that.
func (st *Store) ofFile(ctx context.Context, name string) []health.Condition {
	db, err := st.files.Set().DB(name)
	if err != nil {
		return nil
	}
	s, err := db.State(ctx)
	if err != nil && ctx.Err() == nil {
		unasked.Log(ctx, slog.Default(), slog.LevelWarn, name, "not all of what can be wrong with the store could be looked at", "file", name, "unknown", s.Unasked, "error", err)
	}
	all := slices.Concat(s.Conditions, st.asWas(func(c *health.Condition) bool { return c.ID == name && slices.Contains(s.Unasked, c.Code) }))
	if name == peopleName {
		all = slices.DeleteFunc(all, isDamage)
	}
	return all
}

// asWas are those of the last call that is picks. The caller holds last.mu.
func (st *Store) asWas(is func(*health.Condition) bool) (all []health.Condition) {
	for i := range st.last.of {
		if is(&st.last.of[i]) {
			all = append(all, st.last.of[i])
		}
	}
	return all
}

// PeopleDamagedAt is since when the people's file is damaged, zero for a sound one and for
// one that did not open, which the start has told.
func (st *Store) PeopleDamagedAt() time.Time {
	db, err := st.People()
	if err != nil {
		return time.Time{}
	}
	s, _ := db.State(context.Background()) // what is known stands beside the error
	return s.DamagedSince
}

// Check reads both files whole and answers each fault found, which the library logs.
func (st *Store) Check(ctx context.Context) (faults []string, err error) {
	if faults, err = st.db.Check(ctx); err != nil {
		st.noteDamage("check", err)
		return nil, err
	}
	if people, perr := st.People(); perr == nil {
		found, cerr := people.Check(ctx)
		if errors.Is(cerr, sqlitestore.ErrDamaged) {
			found, cerr = []string{cerr.Error()}, nil
		}
		for _, f := range found {
			faults = append(faults, peopleName+".db: "+f)
		}
		err = cerr
	}
	st.factsChanged()
	return faults, err
}
