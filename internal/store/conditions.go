package store

import (
	"context"
	"errors"
	"log/slog"
	"slices"
	"time"

	"github.com/cplieger/go/core/slogx"
	"github.com/cplieger/go/health/v2"
	"github.com/cplieger/go/sqlitestore"
	"github.com/cplieger/go/sqlitestore/backup"
	"github.com/cplieger/go/sqlitestore/settings"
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
	}, sqlitestore.ConditionCodes(), backup.ConditionCodes(), settingsCodes())
}

func settingsCodes() health.Codes {
	return slices.Concat(settingsapi.ConditionCodes(), settings.ConditionCodes())
}

// notAsked is a store that does not say all of how it is, told once an hour.
var notAsked = slogx.NewLimited(time.Hour, 4)

// Conditions are what is wrong now with the files, the backups and the settings. What nobody
// can tell now, such as the room on a disk that does not answer, is as the last call had it.
// Damage of the people's file is left out: PeopleLostAt.
func (st *Store) Conditions(ctx context.Context) []health.Condition {
	var all []health.Condition
	var unknown []string
	if at := st.lostAt.Load(); at != nil {
		all = append(all, health.Condition{Code: CondLost, Level: health.LevelProblem, Since: at.UTC().Truncate(time.Second)})
	}
	for _, name := range []string{FileName, peopleName} {
		is, unasked := st.ofFile(ctx, name)
		all, unknown = append(all, is...), append(unknown, unasked...)
	}
	if at := st.damagedAt.Load(); at != nil && !slices.ContainsFunc(all, isDamage) {
		all = append(all, health.Condition{Code: sqlitestore.CondDamaged, ID: FileName, Level: health.LevelProblem, Since: at.UTC().Truncate(time.Second)})
	}
	all = append(all, st.files.Backups.State(time.Now()).Conditions...)
	var wait, invalid []health.Condition
	all = append(all, st.ofSignIn(ctx)...)
	err := st.View(ctx, func(r *ReadTx) (err error) {
		if wait, err = settingsapi.Conditions(r.ctx, r.tx); err != nil {
			return err
		}
		invalid, err = st.opts.Settings.All.Conditions(r.ctx, r.tx)
		return err
	})
	if err != nil {
		return st.known.Fill(all, append(unknown, settingsCodes().Names()...)...)
	}
	return st.known.Fill(slices.Concat(all, wait, invalid), unknown...)
}

// ofSignIn are those of the settings beside the people. They have a memory of their own: while
// that file is not open, a setting of the app that is right again is no longer wrong.
func (st *Store) ofSignIn(ctx context.Context) []health.Condition {
	is, err := st.opts.SignIn.Conditions(ctx)
	if err != nil {
		return st.knownSignIn.Fill(nil, settings.ConditionCodes().Names()...)
	}
	return st.knownSignIn.Fill(is)
}

func isDamage(c health.Condition) bool { return c.Code == sqlitestore.CondDamaged }

// ofFile are those of the file name, and the codes that nobody can ask it now. One that is not
// open has none: the sign-in tells that.
func (st *Store) ofFile(ctx context.Context, name string) (is []health.Condition, unasked []string) {
	db, err := st.files.Set().DB(name)
	if err != nil {
		return nil, nil
	}
	s, err := db.State(ctx)
	if err = errors.Join(s.Why, err); err != nil && ctx.Err() == nil {
		notAsked.Log(ctx, slog.Default(), slog.LevelWarn, name, "store.conditions.unread", "detail", "not all of what can be wrong with the store could be looked at", "file", name, "unknown", s.Unasked, "error", err)
	}
	if name == peopleName {
		s.Conditions = slices.DeleteFunc(s.Conditions, isDamage)
	}
	return s.Conditions, s.Unasked
}

// PeopleLostAt is since when the people's file is damaged, or was taken away while the app
// runs, so that nobody can sign in. It is zero for a sound one, and for one that did not open,
// which the start has told.
func (st *Store) PeopleLostAt() time.Time {
	db, err := st.People()
	if err != nil {
		return time.Time{}
	}
	s, _ := db.State(context.Background()) // what is known stands beside the error
	if i := slices.IndexFunc(s.Conditions, func(c health.Condition) bool { return isDamage(c) || c.Code == sqlitestore.CondGone }); i >= 0 {
		return s.Conditions[i].Since
	}
	return time.Time{}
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
