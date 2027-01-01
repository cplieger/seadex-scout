package store

import (
	"context"
	"errors"
	"path/filepath"

	"github.com/cplieger/go/sqlitestore"
	"github.com/cplieger/go/sqlitestore/backup"
	"github.com/cplieger/go/sqlitestore/settings"
)

// BackupsDir is the backups' folder below dir.
func BackupsDir(dir string) string { return filepath.Join(dir, "backups") }

// BackupConfig is what makes, lists and takes back the backups of the store
// in dir, for the running app and for the command `store` of a stopped one.
func BackupConfig(dir string, o *Options) backup.Config {
	return backup.Config{
		Store: config(dir, o), App: FileName, Dir: BackupsDir(dir),
		Open:    func() *sqlitestore.Set { return nil },
		Changed: o.OnFactsChanged, KeepAll: o.KeepAll,
		Settings: map[string]*settings.Settings{FileName: o.sections().All},
	}
}

// MakeMissing puts a new, empty file in the place of each that is not there at
// all beside another that is, as after a restore of one on a new server, and
// answers their names. It makes none in a folder without a store.
// A file whose log is still there is left to a person.
func MakeMissing(ctx context.Context, dir string, o *Options) ([]string, error) {
	conf := config(dir, o)
	all, err := sqlitestore.Examine(ctx, conf)
	if err != nil {
		return nil, err
	}
	var missing []string
	for i := range all {
		if errors.Is(all[i].Err, sqlitestore.ErrMissing) && !errors.Is(all[i].Err, sqlitestore.ErrLogAlone) {
			missing = append(missing, all[i].File)
		}
	}
	if len(missing) == 0 || len(missing) == len(all) {
		return nil, nil
	}
	return missing, sqlitestore.Reset(ctx, conf, missing...)
}
