package store

import (
	"context"
	"os"
	"path/filepath"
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
		Store: config(dir, o), App: fileName, Dir: BackupsDir(dir),
		Open: func() *sqlitestore.Set { return nil },
	}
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
	// Of several the first is that one is late, and the last says why.
	return all[len(all)-1]
}

// Snapshot makes a backup for a download, which is none of the kept ones. Its
// file is gone from the folder when Snapshot returns; the caller closes it.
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
	return os.Open(filepath.Join(c.Dir, made[0].Name))
}
