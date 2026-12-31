package main

import (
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
