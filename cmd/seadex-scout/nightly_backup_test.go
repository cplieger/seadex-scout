package main

import (
	"context"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/cplieger/go/core/slogx/capture"
	"github.com/cplieger/go/sqlitestore/backup"
	"github.com/cplieger/seadex-scout/internal/settings"
	"github.com/cplieger/seadex-scout/internal/store"
	"github.com/cplieger/seadex-scout/internal/store/storetest"
	"github.com/cplieger/seadex-scout/internal/wire"
)

// blockBackups puts a file in the place of the backups' folder until unblock.
func (p *passHarness) blockBackups(t harnessT) (unblock func()) {
	t.Helper()
	dir := p.backups(t).Dir
	for _, err := range []error{os.MkdirAll(dir, 0o700), os.Rename(dir, dir+".aside"), os.WriteFile(dir, nil, 0o600)} {
		if err != nil {
			t.Fatal(err)
		}
	}
	return func() {
		for _, err := range []error{os.Remove(dir), os.Rename(dir+".aside", dir)} {
			if err != nil {
				t.Fatal(err)
			}
		}
	}
}

// backups is the list of the store's backups.
func (p *passHarness) backups(t harnessT) backup.Folder {
	t.Helper()
	f, err := p.c.db.db.Files().Backups.List(t.Context())
	if err != nil {
		t.Fatalf("list the backups: %v", err)
	}
	return f
}

// TestNightlyBackup runs the daemon's nights: the first backup is made at
// once and the next at the hour, a failed one is told on the status page and
// to the alert rules, and a quarter of an hour later it is made again.
func TestNightlyBackup(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		p := openPassHarness(t, t.TempDir(), newMemoryFakes(t), harnessOptions{inBubble: true, seed: []any{&settings.Connections{}}})
		ctx, cancel := context.WithCancel(t.Context())
		var loop sync.WaitGroup
		defer func() { cancel(); loop.Wait() }()
		loop.Go(func() { p.c.db.db.Files().Backups.Nights(ctx, p.c.copies.calls.Night) })
		hour, _ := p.c.copies.calls.Night()
		tonight := time.Date(time.Now().Year(), time.Now().Month(), time.Now().Day()+1, hour, 0, 0, 0, time.Local)
		change := func(tx *store.Tx) error { _, err := tx.Seq(); return err }
		at := func(when time.Time, what string, backups int, state wire.HealthState, reason string, more ...string) {
			t.Helper()
			time.Sleep(time.Until(when.Add(time.Minute)))
			synctest.Wait()
			wantAPIStore(t, p.c.reads, what, state, reason)
			page := p.scrape(t)
			for _, code := range backup.ConditionCodes() {
				active := 0.0
				if code.Name == reason || slices.Contains(more, code.Name) {
					active = 1
				}
				page.want(t, what, seriesCondition, map[string]string{"code": code.Name}, active)
			}
			if state != wire.HealthOK {
				return
			}
			// The people's file has backups of its own beside these.
			n := 0
			for _, b := range p.backups(t).Backups {
				if !strings.HasPrefix(b.Name, "seadex-scout-accounts-") {
					n++
				}
			}
			if n != backups {
				t.Errorf("%s: %d backups, want %d", what, n, backups)
			}
		}

		at(time.Now(), "after the start", 1, wire.HealthOK, "")
		time.Sleep(time.Until(tonight.Add(-time.Hour))) // the first night may be the date of the start
		p.write(t, change)
		at(tonight, "after the first night", 2, wire.HealthOK, "")
		unblock := p.blockBackups(t)
		night := tonight.AddDate(0, 0, 1)
		at(night, "while the folder is a file", 0, wire.HealthFailing, "backup_failed")
		at(night.Add(150*time.Minute), "when the night's backup is late too", 0, wire.HealthFailing, "backup_failed", "backup_late")
		unblock()
		p.write(t, change)
		at(night.Add(166*time.Minute), "a quarter of an hour after the last failed try", 3, wire.HealthOK, "")
	})
}

// TestBackupFaultReachesAnOpenPage: a backup is told outside any write, and
// the open pages hear of it at once.
func TestBackupFaultReachesAnOpenPage(t *testing.T) {
	capture.Default(t)
	p := newPassHarness(t, newUpstreamFakes(t), harnessOptions{})
	s := p.openStream(t, p.ownerSession(t, time.Now()))
	unblock := p.blockBackups(t)
	defer unblock()
	if _, err := p.c.db.db.Files().Backups.Run(t.Context(), backup.ByHand, ""); err == nil {
		t.Fatal("a backup into a file was made")
	}
	ctx, cancel := context.WithCancel(t.Context())
	var loop sync.WaitGroup
	defer func() { cancel(); loop.Wait() }()
	loop.Go(func() { runFeedWatch(ctx, p.c) })
	s.wantStoreHealth(t, "a failed backup")
}

// TestABackupByCommandRemovesNone: the command does not know how many backups the owner wants
// to keep, so it leaves every older one.
func TestABackupByCommandRemovesNone(t *testing.T) {
	t.Parallel()
	p := newPassHarness(t, newUpstreamFakes(t), harnessOptions{noSeed: true})
	files := p.c.db.db.Files()
	many := map[string]backup.Keep{}
	for _, f := range files.Config().Files {
		many[f.Name] = backup.Keep{Nightly: 50, ByHand: 50, ByKey: 50}
	}
	if err := files.Backups.SetKeep(many); err != nil {
		t.Fatal(err)
	}
	for range 10 { // more than any number that counts at the first start
		storetest.Backup(t, p.c.db.db)
	}
	before := p.backupFiles(t)
	p.close(t)
	if code := runStoreCommand([]string{"backup"}, p.dir, io.Discard, t.Output()); code != 0 {
		t.Fatalf("store backup exits %d", code)
	}
	after := p.backupFiles(t)
	if len(before) != 20 || len(after) != 22 {
		t.Errorf("%d files of backups before the command and %d after it, want the 20 of ten and the 22 of eleven", len(before), len(after))
	}
	for _, f := range before {
		if !slices.Contains(after, f) {
			t.Errorf("%s is gone", filepath.Base(f))
		}
	}
}
