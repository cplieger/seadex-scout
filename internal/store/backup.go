package store

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"time"

	"github.com/cplieger/go/sqlitestore"
	"github.com/cplieger/go/sqlitestore/backup"
)

// BackupsDir is the backups' folder below dir.
func BackupsDir(dir string) string { return filepath.Join(dir, "backups") }

// BackupConfig is what makes, lists and takes back the backups of the store
// in dir, for the running app and for the command `store` of a stopped one.
func BackupConfig(dir string, o *Options) backup.Config {
	return backup.Config{
		Store: config(dir, o), App: FileName, Dir: BackupsDir(dir),
		Open:    func() *sqlitestore.Set { return nil },
		Changed: o.OnFactsChanged,
	}
}

// hasBackup reports whether a backup lies in the store's folder.
func (st *Store) hasBackup(ctx context.Context) (bool, error) {
	f, err := st.backups.List(ctx)
	return len(f.Backups) > 0, err
}

// madeByPeople are the store's tables that hold what a person set up or
// decided.
var madeByPeople = []string{"settings_sections", "overrides", "feed_keys", "dismissals"}

// MadeByPeople reports whether the store, or a backup in its folder, holds
// something a person made. A backup that this build cannot read counts as one
// that does. The people of today are not asked for: who calls knows them.
func (st *Store) MadeByPeople(ctx context.Context) (made bool, err error) {
	err = st.View(ctx, func(r *ReadTx) error {
		for _, table := range madeByPeople {
			some, verr := Value[bool](r, "select exists (select 1 from "+table+")")
			if verr != nil {
				return verr
			}
			made = made || some
		}
		return nil
	})
	if err != nil || made {
		return made, err
	}
	f, err := st.backups.List(ctx)
	for i := range f.Backups {
		rows := f.Backups[i].Rows
		made = made || rows == nil
		for _, table := range append([]string{"access_users"}, madeByPeople...) {
			made = made || rows[table] > 0
		}
	}
	return made, err
}

// Backups are the store's backups.
func (st *Store) Backups() *backup.Backups { return st.backups }

// BackupFault is what is wrong with the backups now, one of
// backup.Conditions, "" for nothing.
func (st *Store) BackupFault() string {
	all := st.backups.State(time.Now()).Conditions
	if len(all) == 0 {
		return ""
	}
	return all[0].Code
}

// Snapshot makes a backup of the app's file for a download, which is none of
// the kept ones. Its file is gone from the folder when Snapshot returns; the
// caller closes it.
func (st *Store) Snapshot(ctx context.Context) (*os.File, error) {
	c := st.conf
	// Other backup programs leave out names that begin with ".partial-".
	c.Dir = filepath.Join(c.Dir, ".partial-download")
	if err := os.RemoveAll(c.Dir); err != nil { // of a download a crash cut short
		return nil, err
	}
	defer func() { _ = os.RemoveAll(c.Dir) }()
	b, err := backup.New(c)
	if err != nil {
		return nil, err
	}
	made, err := b.Run(ctx, backup.ByHand, "")
	if err != nil {
		return nil, err
	}
	i := slices.IndexFunc(made, func(b backup.Backup) bool { return b.File == FileName })
	if i < 0 {
		return nil, errors.New("store: the backup has none of the app's file")
	}
	return os.Open(filepath.Join(c.Dir, made[i].Name))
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
