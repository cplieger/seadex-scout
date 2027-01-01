package main

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/cplieger/go/sqlitestore/backup"
	"github.com/cplieger/go/storewire/settingsapi"
	"github.com/cplieger/seadex-scout/internal/store"
	"github.com/cplieger/seadex-scout/internal/store/storetest"
)

// confirmed reports whether the settings of p count as looked at.
func (p *passHarness) confirmed(t *testing.T) (is bool) {
	t.Helper()
	storetest.Read(t, p.c.db.db, func(r *store.ReadTx) (err error) {
		ctx, sq := r.SQL()
		is, err = settingsapi.Confirmed(ctx, sq, settingsapi.Deletes)
		return err
	})
	return is
}

// TestStoreBackupsNamesTheFoldersThatHaveSome: on a new server the backups lie on a share, and
// the app's own folder is empty.
func TestStoreBackupsNamesTheFoldersThatHaveSome(t *testing.T) {
	t.Parallel()
	place := t.TempDir()
	p := newPassHarness(t, newUpstreamFakes(t), harnessOptions{noSeed: true})
	if _, err := p.c.db.db.Files().Backups.Run(t.Context(), backup.ByHand, ""); err != nil {
		t.Fatal(err)
	}
	if err := errors.Join(os.CopyFS(filepath.Join(place, "nas"), os.DirFS(store.BackupsDir(p.dir))), os.Mkdir(filepath.Join(place, "empty"), 0o700)); err != nil {
		t.Fatal(err)
	}
	tell := func(dir string) string {
		var out strings.Builder
		tellFolders(t.Context(), store.BackupConfig(dir, &store.Options{Signs: signs(filepath.Join(dir, "keys", "seadex-scout.key"), place)}), &out)
		return out.String()
	}
	const want = "2 backups of seadex-scout lie in %[1]s: store backups --from=%[1]s lists them, and store restore --from=%[1]s NAME takes one back.\n"
	if got := tell(t.TempDir()); got != fmt.Sprintf(want, filepath.Join(place, "nas")) {
		t.Errorf("with no backup of its own it says %q", got)
	}
	if got := tell(p.dir); got != "" {
		t.Errorf("beside backups of its own it says %q, want nothing", got)
	}
}

// TestSettingsBesideOlderDataWaitForAYes: a store that was just made has no finished check, and
// its start values count as looked at only where nothing older lies there that they could
// delete.
func TestSettingsBesideOlderDataWaitForAYes(t *testing.T) {
	t.Parallel()
	t.Run("a new app", func(t *testing.T) {
		if p := newPassHarness(t, newUpstreamFakes(t), harnessOptions{noSeed: true}); !p.confirmed(t) {
			t.Error("the settings of a new app wait for a yes")
		}
	})
	t.Run("a restore of the accounts alone", func(t *testing.T) {
		if p := fromBackups(t, []string{"accounts"}); p.confirmed(t) {
			t.Error("the start values count beside the backups of another store")
		}
	})
	t.Run("backups of its own and no finished check", func(t *testing.T) {
		p := newPassHarness(t, newUpstreamFakes(t), harnessOptions{noSeed: true})
		if _, err := p.c.db.db.Files().Backups.Run(t.Context(), backup.ByHand, ""); err != nil {
			t.Fatal(err)
		}
		p.write(t, func(tx *store.Tx) error { _, err := tx.Exec("delete from settingsapi_confirmed"); return err })
		p.reopen(t, harnessOptions{noSeed: true})
		if p.confirmed(t) {
			t.Error("the start values count beside backups that nobody was asked about")
		}
	})
}
