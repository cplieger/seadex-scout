package wirespec

import (
	"context"
	"errors"
	"log/slog"

	"github.com/cplieger/access/accesswire"
	"github.com/cplieger/go/core/sealed"
	"github.com/cplieger/go/httpserver/v3"
	"github.com/cplieger/go/httpwire"
	"github.com/cplieger/seadex-scout/internal/settings"
	"github.com/cplieger/seadex-scout/internal/signin"
	"github.com/cplieger/seadex-scout/internal/store"
)

// Product answers the derived product table, for the generator and the tests.
// The sign-in's rows come from a running account service, so it is asked for
// over a new store in dir, which is closed again before Product returns.
func Product(ctx context.Context, dir string) (d *httpwire.Table, err error) {
	silent := slog.New(slog.DiscardHandler)
	signIn := signin.NewSettings()
	files, err := store.NewFiles(dir, store.Options{Build: "wirespec", SignIn: signIn})
	if err != nil {
		return nil, err
	}
	nobody := func(context.Context) string { return "" }
	sections := settings.New(sealed.NewEphemeral())
	backups, err := Backups(&BackupsBehind{Files: files, Section: sections.Backups, Place: dir, Who: nobody, Restart: func() {}})
	if err != nil {
		return nil, err
	}
	st, err := files.Open(ctx, backups.Found)
	if err != nil {
		return nil, err
	}
	defer func() { err = errors.Join(err, st.Close()) }()
	db, err := st.People()
	if err != nil {
		return nil, err
	}
	people, err := signin.Open(ctx, &signin.Options{DB: db, Settings: signIn, Keys: sealed.NewEphemeral(), Log: silent})
	if err != nil {
		return nil, err
	}
	defer func() { err = errors.Join(err, people.Close(ctx)) }()
	guard, err := accesswire.New(accesswire.Config{Accounts: people.Service, Logger: silent})
	if err != nil {
		return nil, err
	}
	rate, err := httpserver.NewKeyedRateLimiter(httpserver.KeyedRate{})
	if err != nil {
		return nil, err
	}
	t, err := Table(guard, rate, &SettingsBehind{
		Sections: sections, People: people, File: st.File, Who: nobody, Backups: backups,
	})
	if err != nil {
		return nil, err
	}
	return httpwire.Derive(t, guard.Codes)
}
