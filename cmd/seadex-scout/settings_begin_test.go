package main

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/cplieger/go/sqlitestore/backup"
	"github.com/cplieger/go/sqlitestore/storecmd"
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

// TestStoreBackupsListsThoseOfAnotherFolder: on a new server the backups lie on a share, and the
// app's own folder is empty.
func TestStoreBackupsListsThoseOfAnotherFolder(t *testing.T) {
	t.Parallel()
	place := t.TempDir()
	p := newPassHarness(t, newUpstreamFakes(t), harnessOptions{noSeed: true})
	made, err := p.c.db.db.Files().Backups.Run(t.Context(), backup.ByHand, "")
	if err != nil {
		t.Fatal(err)
	}
	nas := filepath.Join(place, "nas")
	if err := errors.Join(os.CopyFS(nas, os.DirFS(store.BackupsDir(p.dir))), os.Mkdir(filepath.Join(place, "empty"), 0o700)); err != nil {
		t.Fatal(err)
	}
	p.close(t)
	tell := func(dir string) string {
		var out strings.Builder
		o := offline(dir, place)
		if code := storecmd.Run(t.Context(), store.BackupConfig(dir, &o), []string{"backups"}, &out, t.Output()); code != storecmd.Done {
			t.Errorf("store backups exits %d", code)
		}
		return out.String()
	}
	for where, said := range map[string]string{"with no backup of its own": tell(t.TempDir()), "beside backups of its own": tell(p.dir)} {
		if !strings.Contains(said, made[0].Name) || strings.Contains(said, nas) != (where == "with no backup of its own") {
			t.Errorf("%s it says %q, want %s, and %s where it has none itself", where, said, made[0].Name, nas)
		}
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
