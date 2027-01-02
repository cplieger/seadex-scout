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

// ConditionCodes are what can be wrong with the store's files, with their backups and with
// the settings in them.
func ConditionCodes() health.Codes {
	files := sqlitestore.ConditionCodes()
	for i := range files {
		switch files[i].Name {
		case sqlitestore.CondUnreadable: // each reason has words of its own (Helps)
			files[i].Meaning = "The store could not be opened, so no check runs. The web page and the line store.file.open_failed in the log say why and what helps."
		case sqlitestore.CondGone: // the one message for the key file in the same folder, too
			files[i].Meaning = "A file of the store is no longer in its place, so nothing can be saved, and without the file of the accounts nobody can sign in. Bring the disk or the folder back before you restart seadex-scout. " +
				"The key file usually lies there too: after a restart without it, the saved passwords cannot be read any more, not even those in your backups."
		}
	}
	return slices.Concat(files, backup.ConditionCodes(), settingsCodes())
}

func settingsCodes() health.Codes {
	return slices.Concat(settingsapi.ConditionCodes(), settings.ConditionCodes())
}

// notAsked is a store that does not say all of how it is, told once an hour.
var notAsked = slogx.NewLimited(time.Hour, 4)

// Conditions are what is wrong now with the files, the backups and the settings. What nobody
// can tell now, such as the room on a disk that does not answer, is as the last call had it.
// Of the people's file it leaves out that it did not open or is damaged, which the sign-in tells
// (PeopleLostAt), and a loss, which is of both files.
func (st *Store) Conditions(ctx context.Context) []health.Condition {
	all, unknown, err := st.files.Set().Conditions(ctx)
	if err != nil && ctx.Err() == nil {
		notAsked.Log(ctx, slog.Default(), slog.LevelWarn, "", "store.conditions.unread", "detail", "not all of what can be wrong with the store could be looked at", "unknown", unknown, "error", err)
	}
	all = slices.DeleteFunc(all, func(c health.Condition) bool {
		return c.ID == peopleName && slices.Contains([]string{sqlitestore.CondUnreadable, sqlitestore.CondDamaged, sqlitestore.CondLost}, c.Code)
	})
	if at := st.damagedAt.Load(); at != nil && !slices.ContainsFunc(all, isDamage) {
		all = append(all, health.Condition{Code: sqlitestore.CondDamaged, ID: FileName, Level: health.LevelProblem, Since: at.UTC().Truncate(time.Second)})
	}
	all = append(all, st.files.Backups.State(time.Now()).Conditions...)
	var wait, invalid []health.Condition
	all = append(all, st.ofSignIn(ctx)...)
	err = st.View(ctx, func(r *ReadTx) (err error) {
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

// SavesHeld reports that something is wrong with the app's file which has an alert of its own and can
// keep saves from it, such as a disk that is full for two minutes.
func (st *Store) SavesHeld(ctx context.Context) bool {
	if st.damagedAt.Load() != nil {
		return true
	}
	db, err := st.files.Set().DB(FileName)
	if err != nil {
		return false
	}
	s, _ := db.State(ctx) // what it cannot tell now, such as the size of the file, keeps no save away
	return slices.ContainsFunc(s.Conditions, func(c health.Condition) bool { return c.Level == health.LevelProblem })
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

func isGone(c health.Condition) bool { return c.Code == sqlitestore.CondGone }

// PeopleLostAt is since when the people's file is damaged, or was taken away while the app
// runs, so that nobody can sign in, and gone that it was taken away. It is zero for a sound one,
// and for one that did not open, which the start has told.
func (st *Store) PeopleLostAt() (at time.Time, gone bool) {
	db, err := st.People()
	if err != nil {
		return time.Time{}, false
	}
	s, _ := db.State(context.Background()) // what is known stands beside the error
	if i := slices.IndexFunc(s.Conditions, func(c health.Condition) bool { return isDamage(c) || isGone(c) }); i >= 0 {
		return s.Conditions[i].Since, isGone(s.Conditions[i])
	}
	return time.Time{}, false
}

// Gone reports that the app's file was taken away while the app runs, for which store_gone stands.
func (st *Store) Gone() bool {
	db, err := st.files.Set().DB(FileName)
	if err != nil {
		return false
	}
	s, _ := db.State(context.Background())
	return slices.ContainsFunc(s.Conditions, isGone)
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
