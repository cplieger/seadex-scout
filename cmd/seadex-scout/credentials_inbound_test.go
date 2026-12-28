package main

import (
	"crypto/tls"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/cplieger/go/callgate"
	"github.com/cplieger/go/slogx/capture"
	"github.com/cplieger/seadex-scout/internal/arrwatch"
	"github.com/cplieger/seadex-scout/internal/gates"
	"github.com/cplieger/seadex-scout/internal/healthstate"
	"github.com/cplieger/seadex-scout/internal/settings"
	"github.com/cplieger/seadex-scout/internal/store"
	"github.com/cplieger/seadex-scout/internal/wire"
)

// TestTurningAnArrOffAndOnKeepsItsKeyOff: a key Sonarr's gate turned off
// stays off when Connections saves turn Sonarr off and on again, since
// neither replaces the key: the next tick sends Sonarr nothing. While Sonarr is
// off its key is nobody's problem.
func TestTurningAnArrOffAndOnKeepsItsKeyOff(t *testing.T) {
	up := newUpstreamFakes(t)
	p := newPassHarness(t, up, harnessOptions{})
	up.setReads(fakeSonarr, nil)
	up.setReads(fakeRadarr, nil)
	tick := func(t *testing.T) {
		t.Helper()
		p.clock.advance(arrwatch.Interval)
		p.watchRound(t)
	}
	conn := settings.Connections{
		Sonarr: settings.Arr{Enabled: true, URL: up.sonarr.URL},
		Radarr: settings.Arr{Enabled: true, URL: up.radarr.URL},
	}
	up.rotateSonarrKey("test-key-2")
	tick(t)
	if got := p.c.gates.State(gates.Sonarr); got.Code != callgate.StateCredentialDisabled {
		t.Fatalf("sonarr's gate after an attributed 401 = %+v, want credential_disabled", got)
	}

	owner := p.ownerSession(t, time.Now())
	wantKey := func(when string, inUse bool) {
		t.Helper()
		if s := p.keyVerdict(t, owner, settings.SecretSonarrAPIKey); s.Verdict != wire.KeyCredentialDisabled || s.NotInUse == inUse {
			t.Errorf("%s: Sonarr's key = %+v, want it turned off, in use %t", when, s, inUse)
		}
		var d wire.HealthDetail
		p.readAPI(t, owner, "/api/health/credentials", &d)
		if failing := d.Component.State == wire.HealthFailing; failing != inUse {
			t.Errorf("%s: credentials = %s %s, want a problem %t", when, d.Component.State, d.Component.Reason, inUse)
		}
	}
	wantKey("with Sonarr on", true)
	off := conn
	off.Sonarr.Enabled = false
	p.saveSettings(t, &off)
	wantKey("with Sonarr off", false)
	up.rotateSonarrKey("")
	p.saveSettings(t, &conn)
	before := up.fakeCalls(fakeSonarr)
	tick(t)
	if got := p.c.gates.State(gates.Sonarr); got.Code != callgate.StateCredentialDisabled {
		t.Errorf("sonarr's gate after Sonarr was turned off and on = %+v, want credential_disabled", got)
	}
	wantKey("with Sonarr on again", true)
	if got := up.fakeCalls(fakeSonarr) - before; got != 0 {
		t.Errorf("the tick after Sonarr was turned back on sent Sonarr %d requests, want none", got)
	}
}

// TestStartLeavesAnUnsetKeysDisableUnbound: a start that read no value for
// the Sonarr key binds none, so the stored disable of the key it replaced
// never turns Sonarr's gate off.
func TestStartLeavesAnUnsetKeysDisableUnbound(t *testing.T) {
	up := newUpstreamFakes(t)
	p := newPassHarness(t, up, harnessOptions{})
	up.setReads(fakeSonarr, nil)
	up.setReads(fakeRadarr, nil)
	up.rotateSonarrKey("test-key-2")
	p.clock.advance(arrwatch.Interval)
	p.watchRound(t)
	if got := p.c.gates.State(gates.Sonarr); got.Code != callgate.StateCredentialDisabled {
		t.Fatalf("sonarr's gate after an attributed 401 = %+v, want credential_disabled", got)
	}
	keys := harnessKeys
	keys.sonarrKey = ""
	p.reopen(t, harnessOptions{keys: &keys})
	if got := p.c.gates.State(gates.Sonarr); got.Health != callgate.HealthOK {
		t.Errorf("sonarr's gate after a start without the Sonarr key = %+v, want ok", got)
	}
}

// TestSignInRefusalsLeaveCredentialsOK: the limiter refuses the eleventh
// failed sign-in from one address within its window and the refusal is a
// WARN line, while the credentials component is neither written nor judged.
func TestSignInRefusalsLeaveCredentialsOK(t *testing.T) {
	rec := capture.Default(t)
	p := newPassHarness(t, newUpstreamFakes(t), harnessOptions{})
	p.owner(t)
	condition := func() (healthstate.Condition, bool) {
		t.Helper()
		var c healthstate.Condition
		var found bool
		err := p.c.db.db.View(t.Context(), func(r *store.ReadTx) (err error) {
			c, found, err = p.deps.schema.health.Condition(r, healthstate.ComponentID(healthstate.KindCredentials, ""), p.clock.now())
			return err
		})
		if err != nil {
			t.Fatal(err)
		}
		return c, found
	}
	before, foundBefore := condition()
	attempt := func() *httptest.ResponseRecorder {
		r := httptest.NewRequest(http.MethodPost, "https://192.0.2.10:9118/api/auth/login/password",
			strings.NewReader(`{"username":"owner","password":"not the password"}`))
		r.Header.Set("Content-Type", "application/json")
		r.Header.Set("Sec-Fetch-Site", "same-origin")
		r.RemoteAddr = "198.51.100.8:1234"
		r.TLS = &tls.ConnectionState{}
		return p.serveDaemon(r)
	}
	for i := 1; i <= 10; i++ {
		if w := attempt(); w.Code != http.StatusUnauthorized {
			t.Fatalf("failed sign-in %d = %d %s, want 401", i, w.Code, w.Body)
		}
	}
	if w := attempt(); w.Code != http.StatusTooManyRequests || envelopeOf(w).Code != "auth_rate_limited" {
		t.Fatalf("the eleventh failed sign-in = %d %s, want 429 auth_rate_limited", w.Code, w.Body)
	}
	refusals := func() int {
		n := 0
		for _, r := range rec.Records() {
			kind := ""
			r.Attrs(func(a slog.Attr) bool {
				if a.Key == "kind" {
					kind = a.Value.String()
				}
				return true
			})
			if r.Level == slog.LevelWarn && r.Message == "auth request" && kind == "login.rate_limited" {
				n++
			}
		}
		return n
	}
	if n := refusals(); n != 1 {
		t.Fatalf("WARN auth request kind=login.rate_limited lines = %d when the refusal answered, want 1: %v", n, rec.Messages())
	}
	after, foundAfter := condition()
	if foundAfter != foundBefore || after != before || (foundAfter && after.Verdict.State != healthstate.OK) {
		t.Errorf("credentials after the refusals = %+v (stored %t), want it unwritten from %+v (stored %t) and OK",
			after, foundAfter, before, foundBefore)
	}
}

// TestCredentialsReadTheStoredSwitch: every credentials judgement reads the
// Security part's switch, so one the health facts never heard of, as after a
// restore, counts at the next observation of any kind.
func TestCredentialsReadTheStoredSwitch(t *testing.T) {
	now := time.Date(2026, 12, 10, 12, 0, 0, 0, time.UTC)
	f := openFeed(t)
	observe := func(at time.Time) {
		t.Helper()
		if err := observeFeed(t.Context(), &f.ss, f.db.db, f.feed.facts, at); err != nil {
			t.Fatal(err)
		}
	}
	outside := func() string {
		t.Helper()
		var username string
		err := f.db.db.View(t.Context(), func(r *store.ReadTx) (err error) {
			username, err = f.ss.health.OutsideSignIn(r)
			return err
		})
		if err != nil {
			t.Fatal(err)
		}
		return username
	}

	f.save(t, securityOff(""))
	observe(now.Add(time.Minute))
	if got := f.condition(t, healthstate.KindCredentials); got != (healthstate.Verdict{State: healthstate.Degraded, Reason: "second_factor_off"}) {
		t.Errorf("credentials with the stored switch off = %+v, want Degraded second_factor_off", got)
	}
	outsideSignIn(f.db.db, f.ss.health, func() time.Time { return now.Add(2 * time.Minute) })("owner")
	if got := f.condition(t, healthstate.KindCredentials); got != (healthstate.Verdict{State: healthstate.Degraded, Reason: "second_factor_off_public"}) || outside() != "owner" {
		t.Errorf("credentials after an outside sign-in = %+v naming %q, want Degraded second_factor_off_public naming owner", got, outside())
	}
	on := settings.DefaultOf[settings.Security]()
	f.save(t, &on)
	observe(now.Add(4 * time.Minute))
	if got := f.condition(t, healthstate.KindCredentials); got.State != healthstate.OK || outside() != "" {
		t.Errorf("credentials with the stored switch on = %+v naming %q, want OK naming no account", got, outside())
	}
}
