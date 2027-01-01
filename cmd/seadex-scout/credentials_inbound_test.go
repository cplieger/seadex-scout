package main

import (
	"crypto/tls"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/cplieger/go/callgate"
	"github.com/cplieger/go/core/slogx/capture"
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
	t.Parallel()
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
		Sonarr: settings.ArrConnection{Enabled: true, URL: settings.Address(up.sonarr.URL)},
		Radarr: settings.ArrConnection{Enabled: true, URL: settings.Address(up.radarr.URL)},
	}
	p.startWithSonarrsKeyOff(t)

	owner := p.ownerSession(t, time.Now())
	wantKey := func(when string, inUse bool) {
		t.Helper()
		if s := p.keyVerdict(t, owner, settings.SecretSonarrAPIKey); s.Verdict != wire.KeyCredentialDisabled || s.NotInUse == inUse {
			t.Errorf("%s: Sonarr's key = %+v, want it turned off, in use %t", when, s, inUse)
		}
		var d wire.ComponentDetail
		p.readAPI(t, owner, "/api/status/components/credentials", &d)
		if failing := d.Component.State == wire.HealthFailing; failing != inUse {
			t.Errorf("%s: credentials = %s %s, want a problem %t", when, d.Component.State, d.Component.Reason, inUse)
		}
	}
	wantKey("with Sonarr on", true)
	off := conn
	off.Sonarr.Enabled = false
	p.saveSettings(t, &off)
	wantKey("with Sonarr off", false)
	p.saveSettings(t, &conn)
	before := up.fakeCalls(fakeSonarr)
	tick(t)
	if got := p.c.fetch.gates.State(gates.Sonarr); got.Code != callgate.StateCredentialDisabled {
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
	t.Parallel()
	p := newPassHarness(t, newUpstreamFakes(t), harnessOptions{})
	p.startWithSonarrsKeyOff(t)
	keys := harnessKeys
	keys.sonarrKey = ""
	p.reopen(t, harnessOptions{keys: &keys})
	if got := p.c.fetch.gates.State(gates.Sonarr); got.Health != callgate.HealthOK {
		t.Errorf("sonarr's gate after a start without the Sonarr key = %+v, want ok", got)
	}
}

// TestSignInRefusalsLeaveCredentialsOK: the limiter refuses the eleventh
// failed sign-in from one address within its window and the refusal has a
// line of its own, while the credentials component is neither written nor judged.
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
		r := httptest.NewRequest(http.MethodPost, "https://192.0.2.10:29300/api/auth/login/password",
			strings.NewReader(passwordBody(harnessOwner, "not the password", "")))
		r.Header.Set("Content-Type", "application/json")
		r.Header.Set("Sec-Fetch-Site", "same-origin")
		r.RemoteAddr = "198.51.100.8:1234"
		r.TLS = &tls.ConnectionState{}
		return p.serveDaemon(t, r)
	}
	for i := 1; i <= 10; i++ {
		if w := attempt(); w.Code != http.StatusUnauthorized {
			t.Fatalf("failed sign-in %d = %d %s, want 401", i, w.Code, w.Body)
		}
	}
	if w := attempt(); w.Code != http.StatusTooManyRequests || envelopeOf(w).Code != "rate_limited" {
		t.Fatalf("the eleventh failed sign-in = %d %s, want 429 rate_limited", w.Code, w.Body)
	}
	if n := rec.Count("auth.sign_in.refused"); n != 11 || !rec.HasAttr("auth.sign_in.refused", "reason", "rate_limited") || !rec.HasAttr("auth.sign_in.refused", "client_ip", "198.51.100.8") {
		t.Fatalf("%d lines about refused sign-ins, want 11 with the address, the last for the limit: %v", n, rec.Messages())
	}
	after, foundAfter := condition()
	if foundAfter != foundBefore || after != before || (foundAfter && after.Verdict.State != healthstate.OK) {
		t.Errorf("credentials after the refusals = %+v (stored %t), want it unwritten from %+v (stored %t) and OK",
			after, foundAfter, before, foundBefore)
	}
}
