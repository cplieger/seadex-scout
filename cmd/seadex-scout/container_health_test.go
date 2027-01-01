package main

import (
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/cplieger/go/apptest/alertrules"
	"github.com/cplieger/go/health/v2"
	"github.com/cplieger/go/health/v2/healthtest"
	"github.com/cplieger/go/sqlitestore/backup"
	"github.com/cplieger/seadex-scout/internal/passes"
	"github.com/cplieger/seadex-scout/internal/status"
	"github.com/cplieger/seadex-scout/internal/store"
)

// TestWhatTurnsTheContainerUnhealthy: what seadex-scout cannot do its own work without does, such
// as a folder that is mounted for it and that it cannot write to, until it is back. What stands
// around the app, such as Sonarr, does not. Each of both is a condition that an alert tells. The
// rest of the table is elsewhere: a loop that hangs in package passes, a store that does not open
// in TestHoldState, accounts that do not in TestNothingGoesWhileTheAccountsAreLost, a store that is
// gone at a start in TestALostStoreIsNoFirstStart, a key file that is wrong in
// TestAStartWithoutItsKeyFile and TestNewKey, and no folder at the start, which ends the app, in
// TestStartFailures.
func TestWhatTurnsTheContainerUnhealthy(t *testing.T) {
	t.Parallel()
	answers := func(status int) func(*testing.T, *passHarness) {
		return func(_ *testing.T, p *passHarness) { p.up.failSonarrList(status, "") }
	}
	takenAway := func(what func(p *passHarness) string) (away, back func(*testing.T, *passHarness)) {
		move := func(t *testing.T, from, to string) {
			if err := os.Rename(from, to); err != nil {
				t.Fatal(err)
			}
		}
		return func(t *testing.T, p *passHarness) { move(t, what(p), filepath.Join(p.dir, "taken-away")) },
			func(t *testing.T, p *passHarness) { move(t, filepath.Join(p.dir, "taken-away"), what(p)) }
	}
	dataAway, dataBack := takenAway(func(p *passHarness) string { return store.LiveDir(p.dir) })
	keyAway, keyBack := takenAway(func(p *passHarness) string { return p.deps.keyPath })
	nasAway, nasBack := takenAway(func(p *passHarness) string { return filepath.Join(p.deps.backupPlace, "nas") })
	backUp := func(t *testing.T, p *passHarness) {
		_, _ = p.c.db.db.Files().Backups.Run(t.Context(), backup.ByHand, "anna") // what came of it is a condition
	}
	for name, tc := range map[string]struct {
		begins, ends func(*testing.T, *passHarness)
		code, rule   string
		red          []string // the codes at /healthz
	}{
		"Sonarr does not answer":               {begins: answers(http.StatusBadGateway), code: "arr_unavailable", rule: "SeadexScoutArrUnavailable"},
		"Sonarr refuses the key":               {begins: answers(http.StatusUnauthorized), code: "walk_failed", rule: "SeadexScoutFault"},
		"the key file is taken away":           {begins: keyAway, ends: keyBack, code: "key_file_gone", rule: "SeadexScoutAccessFault"}, // the app still has its key
		"the folder of the data is taken away": {begins: dataAway, ends: dataBack, code: "store_gone", rule: "SeadexScoutStoreFault", red: []string{"store_gone", "accounts_unavailable"}},
		"the folder of the backups is asleep":  {begins: nasAway},
		"a backup finds its folder taken away": {
			begins: func(t *testing.T, p *passHarness) { nasAway(t, p); backUp(t, p) },
			ends:   func(t *testing.T, p *passHarness) { nasBack(t, p); backUp(t, p) },
			code:   "backup_folder_gone", rule: "SeadexScoutStoreFault", red: []string{"backup_folder_gone"},
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			place := t.TempDir()
			if err := os.Mkdir(filepath.Join(place, "nas"), 0o700); err != nil {
				t.Fatal(err)
			}
			p := newPassHarness(t, newUpstreamFakes(t), harnessOptions{place: place})
			p.backupCall(t, p.ownerSession(t, time.Now()), http.MethodPost, "move", `{"folder":"nas"}`, http.StatusNoContent, nil)
			f := skipFixture()
			firstFullCheck(t, p, &f)
			p.c.ex = p.liveExecutor(t)
			submit(t, p.c.ex, passes.KindFull)
			want := func(when string, red ...string) {
				t.Helper()
				got := slices.DeleteFunc(p.unhealthy(), func(r string) bool { return strings.HasSuffix(r, " loop has stopped") }) // which no test runs
				if !slices.EqualFunc(got, red, func(said, code string) bool { return strings.HasPrefix(said, code+": ") }) {
					t.Errorf("%s /healthz says %q, want %q", when, got, red)
				}
			}
			want("before it")
			tc.begins(t, p)
			for range 3 { // a day and a half, in which each check has its deadline
				p.clock.advance(12 * time.Hour)
				submit(t, p.c.ex, passes.KindFull)
				p.c.reach.key.look(t.Context()) // which the loop does each minute
				want("while it lasts", tc.red...)
			}
			if tc.code != "" {
				if wrong, _ := p.c.reads.Wrong(t.Context()); !slices.ContainsFunc(wrong, func(c health.Condition) bool { return c.Code == tc.code }) {
					t.Errorf("the conditions = %+v, want %s", wrong, tc.code)
				}
				for _, file := range []string{"promql.yaml", "logql.yaml"} {
					if !slices.ContainsFunc(alertrules.Load(t, filepath.Join(alertsDir, file)), func(r alertrules.Rule) bool {
						return r.Alert == tc.rule && strings.Contains(r.Expr, tc.code)
					}) {
						t.Errorf("%s in %s does not read %s", tc.rule, file, tc.code)
					}
				}
			}
			if tc.ends != nil {
				tc.ends(t, p)
				want("once it is over")
			}
		})
	}
}

// TestTheHealthSaysNothingOfTheInstallation: /healthz answers everybody who reaches its port, so
// the sentence of each code says what helps, without a folder, an address or a name of this server.
func TestTheHealthSaysNothingOfTheInstallation(t *testing.T) {
	t.Parallel()
	codes := status.Codes()
	healthtest.CheckDetail(t, codes, meaningOf(codes))
	place := regexp.MustCompile(`(^|[\s` + "`" + `"(])/[a-z]|://|\b\d+\.\d+\.\d+|[a-z]\.(lan|local|com|net)\b`)
	for _, c := range codes {
		if said := meaningOf(codes)(c.Name); place.MatchString(said) {
			t.Errorf("%s says %q, which names a place", c.Name, said)
		}
	}
}

// TestNotHealthyBeforeTheFirstLook: a start whose key file is missing has never been healthy.
func TestNotHealthyBeforeTheFirstLook(t *testing.T) {
	t.Parallel()
	p := newPassHarness(t, newUpstreamFakes(t), harnessOptions{})
	p.owner(t)
	p.close(t)
	if err := os.Remove(p.deps.keyPath); err != nil {
		t.Fatal(err)
	}
	p.compose(t, harnessOptions{noSeed: true})
	if code, body := getHealthz(t, p.c.checks); code != http.StatusServiceUnavailable || !strings.Contains(body, "starting or stopping") {
		t.Errorf("before the first look /healthz = %d %s, want 503 for the start", code, body)
	}
	p.c.tell(t.Context())
	p.deps.marks.Ready()
	if code, body := getHealthz(t, p.c.checks); code != http.StatusServiceUnavailable || !strings.Contains(body, "key_file_missing: ") {
		t.Errorf("after it /healthz = %d %s, want 503 for the key file", code, body)
	}
}
