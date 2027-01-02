package main

import (
	"context"
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/cplieger/go/sqlitestore/backup"
	"github.com/cplieger/go/storewire/backupapi"
	"github.com/cplieger/seadex-scout/internal/passes"
	"github.com/cplieger/seadex-scout/internal/settings"
	"github.com/cplieger/seadex-scout/internal/store"
)

// unhealthy are the reasons that /healthz gives now, but that the test's daemon never says
// that its start is over.
func (p *passHarness) unhealthy() (reasons []string) {
	p.c.tell(context.Background())
	for _, c := range p.c.checks {
		if !c.Signal.Healthy() && c.Reason != "seadex-scout is starting or stopping" {
			reasons = append(reasons, c.Reason)
		}
	}
	return reasons
}

// TestNothingGoesWhileTheAccountsAreLost: the good accounts are then only in the old backups,
// and nobody can sign in to change how long something stays. So neither a finished check nor
// a backup goes, and the container is unhealthy. Once somebody can sign in again no backup goes for
// a day more, also over a restart, since nobody may have had the time to look. Nothing goes either
// without the key file, which opens the authenticator app, while it is away or since a start, nor
// after a start that could not look whether somebody has confirmed the settings.
func TestNothingGoesWhileTheAccountsAreLost(t *testing.T) {
	t.Parallel()
	for name, how := range map[string]struct{ lost, running, notLooked, noKey, keyAway bool }{
		"with the accounts": {}, "without them": {lost: true}, "taken away while it runs": {lost: true, running: true},
		"after a start that could not look": {notLooked: true}, "without the key file": {noKey: true}, "the key file goes away while it runs": {keyAway: true, running: true},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			lost := how.lost
			p := newPassHarness(t, newUpstreamFakes(t), harnessOptions{})
			owner := p.ownerSession(t, time.Now())
			is := section[backupapi.Settings](t, p, owner, settings.SectionBackups)
			if w := p.putSection(t, owner, settings.SectionBackups, is.Tag, backupapi.Settings{Hour: 4, Nightly: 1, ByHand: 1, ByKey: 1}); w.Code != http.StatusOK {
				t.Fatalf("fewer backups = %d %s", w.Code, w.Body)
			}
			old := p.clock.now().AddDate(-1, 0, 0)
			p.write(t, func(tx *store.Tx) error {
				if _, err := tx.Exec("update settingsapi_shorter set saved_at = ?, again_at = ?", old.UnixMilli(), old.UnixMilli()); err != nil { // the days to think it over have passed
					return err
				}
				rec := passes.Record{ID: 1, Kind: passes.KindQuick, Trigger: passes.SourceTimer, Started: old}
				rec.At, rec.Result = old, passes.ResultOK
				if how.notLooked {
					if _, err := tx.Exec("create trigger refused before update on settingsapi_confirmed begin select raise(abort, 'made-up'); end"); err != nil {
						return err
					}
				}
				_, err := p.deps.schema.runs.Finish(tx, &rec)
				return err
			})
			away := filepath.Join(p.dir, "away.db")
			if how.running {
				p.reopen(t, harnessOptions{noSeed: true})
				from := peopleFile(p.dir)
				if how.keyAway {
					from = p.deps.keyPath
				}
				if err := os.Rename(from, away); err != nil {
					t.Fatal(err)
				}
				p.c.reach.key.look(t.Context())
			} else {
				p.close(t)
				if lost {
					losePeopleFile(t, p.dir)
				}
				if how.noKey {
					if err := os.Rename(p.deps.keyPath, away); err != nil {
						t.Fatal(err)
					}
				}
				p.compose(t, harnessOptions{noSeed: true})
			}

			reason := func(r string) bool { // for what was taken away one code speaks
				return strings.HasPrefix(r, "accounts_unavailable: ") && !how.running || strings.HasPrefix(r, "store_gone: ") && how.running
			}
			if got := p.unhealthy(); slices.ContainsFunc(got, reason) != lost {
				t.Errorf("/healthz says %q, want the accounts among it: %t", got, lost)
			}
			lookAtBackups(t.Context(), p.c.db.db.Files()) // as the nights do each minute
			for range 3 {
				p.write(t, func(tx *store.Tx) error { _, err := tx.Seq(); return err })
				if _, err := p.c.db.db.Files().Backups.Run(t.Context(), backup.ByHand, "anna"); (err != nil) != lost {
					t.Fatalf("the backup answers %v, want an error for the file that is gone: %t", err, lost)
				}
				time.Sleep(1100 * time.Millisecond) // the time in a name has whole seconds
			}
			p.c.db.db.RunCare(t.Context(), p.clock.now(), func() {})
			runs, backups := len(p.runRows(t)), 0
			for _, name := range p.backupFiles(t) {
				if !strings.Contains(name, "seadex-scout-accounts-") {
					backups++
				}
			}
			if want := map[bool][2]int{false: {0, 1}, true: {1, 3}}[lost || how.notLooked || how.noKey || how.keyAway]; runs != want[0] || backups != want[1] {
				t.Errorf("%d finished checks and %d backups are left, want %v", runs, backups, want)
			}
			if hour, _ := p.c.copies.calls.Night(); hour != 4 {
				t.Errorf("the nightly backup is at %d, want the saved 4", hour)
			}
			switch { // and then it is over
			case how.noKey:
				p.close(t)
				if err := os.Rename(away, p.deps.keyPath); err != nil {
					t.Fatal(err)
				}
				p.compose(t, harnessOptions{noSeed: true})
			case how.running:
				to := peopleFile(p.dir)
				if how.keyAway {
					to = p.deps.keyPath
				}
				if err := os.Rename(away, to); err != nil {
					t.Fatal(err)
				}
				p.c.reach.key.look(t.Context())
			default:
				return
			}
			if got := p.unhealthy(); slices.ContainsFunc(got, reason) {
				t.Errorf("once it is over /healthz says %q", got)
			}
			care := func() (runs, files int) {
				t.Helper()
				lookAtBackups(t.Context(), p.c.db.db.Files())
				time.Sleep(1100 * time.Millisecond)
				if _, err := p.c.db.db.Files().Backups.Run(t.Context(), backup.ByHand, "anna"); err != nil {
					t.Errorf("a backup once it is over: %v", err)
				}
				p.c.db.db.RunCare(t.Context(), p.clock.now(), func() {})
				return len(p.runRows(t)), len(p.backupFiles(t))
			}
			stay := func(when string) {
				t.Helper()
				files := len(p.backupFiles(t))
				if r, f := care(); r != 0 || f != files+2 {
					t.Errorf("%s %d finished checks and %d backup files are left, want none, and all %d", when, r, f, files+2)
				}
			}
			stay("right after it was over")
			p.reopen(t, harnessOptions{noSeed: true})
			stay("after one more restart")
			p.close(t)
			over, err := json.Marshal(map[string]time.Time{"over": time.Now().Add(-25 * time.Hour)})
			if err == nil { // the library counts the day by the clock of the system
				err = os.WriteFile(filepath.Join(store.LiveDir(p.dir), "keep-all.json"), over, 0o600)
			}
			if err != nil {
				t.Fatal(err)
			}
			p.compose(t, harnessOptions{noSeed: true})
			if checks, files := care(); checks != 0 || files != 2 {
				t.Errorf("a day after it was over %d finished checks and %d backup files are left, want none and one of each file", checks, files)
			}
		})
	}
}

// TestUnhealthyPastTheDeadline: no check has finished for three hours, so the container is
// unhealthy. A start counts them anew, since the server can have been off.
func TestUnhealthyPastTheDeadline(t *testing.T) {
	t.Parallel()
	overdue := func(r string) bool { return strings.HasPrefix(r, "deadline_passed: ") }
	p := newPassHarness(t, newUpstreamFakes(t), harnessOptions{})
	p.runExecuted(t, passes.KindFull)
	for _, step := range []struct {
		after time.Duration
		want  bool
	}{{2*time.Hour + 59*time.Minute, false}, {2 * time.Minute, true}} {
		p.clock.advance(step.after)
		if got := p.unhealthy(); slices.ContainsFunc(got, overdue) != step.want {
			t.Errorf("%v later /healthz says %q, want the deadline among it: %t", step.after, got, step.want)
		}
	}
	p.clock.advance(12 * time.Hour)
	p.reopen(t, harnessOptions{noSeed: true})
	if got := p.unhealthy(); slices.ContainsFunc(got, overdue) {
		t.Errorf("right after a start /healthz says %q", got)
	}
}

// TestTheHourOfTheNightIsOfTheZone: the saved zone gives the hour of the nightly backup.
func TestTheHourOfTheNightIsOfTheZone(t *testing.T) {
	t.Parallel()
	p := newPassHarness(t, newUpstreamFakes(t), harnessOptions{})
	zone := func() string { _, z := p.c.copies.calls.Night(); return z.String() }
	if got := zone(); got != time.Local.String() {
		t.Errorf("before a save the zone is %q, want that of the container", got)
	}
	owner := p.ownerSession(t, time.Now())
	is := p.call(t, owner, http.MethodGet, "/api/settings/general", nil)
	if is.Code != http.StatusOK {
		t.Fatal(is.Body)
	}
	tag := decodeAnswer[struct {
		Tag string `json:"tag"`
	}](t, "general", is, http.StatusOK).Tag
	if w := p.putSection(t, owner, settings.SectionGeneral, tag, map[string]string{"time_zone": "Asia/Tokyo"}); w.Code != http.StatusOK {
		t.Fatalf("the zone = %d %s", w.Code, w.Body)
	}
	if got := zone(); got != "Asia/Tokyo" {
		t.Errorf("after the save the zone is %q, want Asia/Tokyo", got)
	}
	p.reopen(t, harnessOptions{noSeed: true})
	if got := zone(); got != "Asia/Tokyo" {
		t.Errorf("after a restart the zone is %q, want Asia/Tokyo", got)
	}
}
