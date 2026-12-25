package app

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"net/http"

	"github.com/cplieger/access/door"
	"github.com/cplieger/bolttable/v2"
	"github.com/cplieger/bolttable/v2/copies"
	"github.com/cplieger/go/core/sealed"
	"github.com/cplieger/go/parts/stopped"
	"github.com/cplieger/go/process/command"
)

// Commands are the program's commands on its server: every call of the
// running app, or of the stopped one, and what only the stopped one can do.
func Commands(conf Config, in io.Reader, out, words io.Writer) command.Env {
	set := &copies.Set{App: appName, Folder: conf.copies()}
	return command.Env{
		In: in, Out: out, Err: words, Describe: conf.Description, Socket: conf.socket(),
		Open: func(ctx context.Context) (http.Handler, func() error, error) {
			a, err := Open(ctx, conf)
			if err != nil {
				return nil, nil, err
			}
			ctx, stop := context.WithCancel(ctx)
			ended := make(chan error, 1)
			go func() { ended <- a.Work(ctx) }()
			return a.Commands(), func() error {
				stop()
				return errors.Join(<-ended, a.Close())
			}, nil
		},
		Stopped: []command.Stopped{
			stopped.Restore("restore", "Replaces the data by a copy; the accounts stay.", set, stopped.File{Name: "app.db", Restore: func(ctx context.Context, from string) error {
				_, err := bolttable.Restore(ctx, conf.store(), from, schema, bolttable.Options{Name: "app"})
				return err
			}}),
			stopped.Restore("restore-accounts", "Replaces everybody's accounts by those of a copy; afterwards everybody sleeps.", set, stopped.File{Name: "accounts.db", Restore: func(ctx context.Context, from string) error {
				key, err := sealed.OpenKeyFile(conf.key())
				if err != nil {
					return err
				}
				return door.RestoreFile(ctx, conf.accounts(), from, key.Sealer(), slog.Default())
			}}),
			stopped.GoBack("go-back", "Goes back to the data from before the last update.", conf.store()),
			stopped.NewKey("new-key", "Gives the app a new key for what the accounts file seals.", conf.key(), stopped.Sealed{Path: conf.accounts(), Change: func(ctx context.Context, both, fresh *sealed.Sealer) error {
				return door.ChangeKey(ctx, conf.accounts(), both, fresh, slog.Default())
			}}),
		},
	}
}
