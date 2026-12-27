package main

import (
	"log/slog"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/cplieger/go/slogx/capture"
	"github.com/cplieger/seadex-scout/internal/passes"
	"github.com/cplieger/seadex-scout/internal/settings"
	"github.com/cplieger/seadex-scout/internal/wire"
)

func connectionTestPath(arr string) string { return "/api/v1/settings/connections/" + arr + "/test" }

// testConnection is a connection test of arr as c with body.
func (p *passHarness) testConnection(t *testing.T, c credential, arr, body string) (int, wire.ConnectionCheck, gateEnvelope) {
	t.Helper()
	w := p.gated(t, c, http.MethodPost, connectionTestPath(arr), []byte(body), http.Header{"Content-Type": {"application/json"}})
	if w.Code != http.StatusOK {
		return w.Code, wire.ConnectionCheck{}, gateEnvelopeOf(w)
	}
	return w.Code, decodeAnswer[wire.ConnectionCheck](t, "the connection test", w, http.StatusOK), gateEnvelope{}
}

// keyVerdict is the named secret's line in GET /api/v1/health/credentials.
func (p *passHarness) keyVerdict(t *testing.T, c credential, name settings.SecretName) wire.CredentialSecret {
	t.Helper()
	var d wire.HealthDetail
	p.readAPI(t, c, "/api/v1/health/credentials", &d)
	if d.Credentials != nil {
		for i := range d.Credentials.Secrets {
			if s := d.Credentials.Secrets[i]; isSecret(&s, name) {
				return s
			}
		}
	}
	t.Fatalf("the credentials detail lists no %s: %+v", name, d.Credentials)
	return wire.CredentialSecret{}
}

// TestConnectionTestOfTheSavedURL: an admin key tests an arr's saved
// connection and reads what the arr answered; a second test of the same arr
// within 10 seconds is refused and sends nothing; a URL a save would refuse
// is refused on url.
func TestConnectionTestOfTheSavedURL(t *testing.T) {
	up := newUpstreamFakes(t)
	p := newPassHarness(t, up, harnessOptions{})
	key, _ := p.mintKey(t, "admin")
	owner := p.ownerSession(t, time.Now())

	status, got, _ := p.testConnection(t, key, "sonarr", `{}`)
	if status != http.StatusOK || got.Outcome != wire.ConnectionConnected || got.Arr != wire.ArrSonarr ||
		got.Version != fakeSonarrVersion || got.API != wire.ArrAPIv3 || got.Items == nil || got.Failure != nil {
		t.Fatalf("the admin key's test = %d %+v, want connected to Sonarr %s on v3 with a count", status, got, fakeSonarrVersion)
	}
	if n := int(*got.Items); n != len(up.series) {
		t.Errorf("items = %d, want the fake's %d series", n, len(up.series))
	}

	t.Run("a second test within 10 seconds is refused and sends nothing", func(t *testing.T) {
		before := up.fakeCalls(fakeSonarr)
		status, _, env := p.testConnection(t, key, "sonarr", `{}`)
		if status != http.StatusTooManyRequests || env.Code != "cooldown_active" || env.RetryAfterMS <= 0 || up.fakeCalls(fakeSonarr) != before {
			t.Errorf("the second test = %d %+v with %d requests at Sonarr, want 429 cooldown_active with its wait and none", status, env, up.fakeCalls(fakeSonarr)-before)
		}
	})
	t.Run("a URL a save refuses is refused on url", func(t *testing.T) {
		status, _, env := p.testConnection(t, owner, "radarr", `{"url":"radarr:7878"}`)
		if status != http.StatusUnprocessableEntity || env.Code != "settings_invalid" || len(env.Fields) != 1 || env.Fields[0].Path != "url" {
			t.Errorf("the test = %d %+v, want 422 settings_invalid on url", status, env)
		}
	})
}

// TestConnectionTestOfAnotherAddress: testing an address other than the
// saved one sends the arr's key there, so it takes what a save of that
// address takes. A key is refused with the field and nothing is sent, a
// session needs a recent full sign-in, and a recent session's test runs and
// logs the arr and the address, never the key.
func TestConnectionTestOfAnotherAddress(t *testing.T) {
	rec := capture.Default(t)
	up := newUpstreamFakes(t)
	p := newPassHarness(t, up, harnessOptions{})
	key, _ := p.mintKey(t, "admin")
	owner := p.ownerSession(t, time.Now())
	stale := p.staleSession(t, time.Time{})
	// The saved URL with a trailing slash: another address to compare, the
	// same fake to answer.
	other := `{"url":"` + up.radarr.URL + `/"}`

	t.Run("an admin key is refused and nothing is sent", func(t *testing.T) {
		before := up.fakeCalls(fakeRadarr)
		status, _, env := p.testConnection(t, key, "radarr", other)
		if status != http.StatusForbidden || env.Code != "person_required" || env.Reason != "secret_retarget" ||
			len(env.Fields) != 1 || env.Fields[0].Path != "url" || up.fakeCalls(fakeRadarr) != before {
			t.Errorf("the key's test = %d %+v with %d requests at Radarr, want 403 person_required secret_retarget on url and none",
				status, env, up.fakeCalls(fakeRadarr)-before)
		}
	})
	t.Run("a session without a recent full sign-in is refused and nothing is sent", func(t *testing.T) {
		before := up.fakeCalls(fakeRadarr)
		status, _, env := p.testConnection(t, stale, "radarr", other)
		if status != http.StatusForbidden || env.Code != "auth_recent_auth_required" || env.Reason != "full_sign_in" || up.fakeCalls(fakeRadarr) != before {
			t.Errorf("the stale session's test = %d %+v with %d requests at Radarr, want 403 auth_recent_auth_required full_sign_in and none",
				status, env, up.fakeCalls(fakeRadarr)-before)
		}
	})
	t.Run("a recent session tests it and the line names the address", func(t *testing.T) {
		before, from := up.fakeCalls(fakeRadarr), rec.Len()
		status, got, _ := p.testConnection(t, owner, "radarr", other)
		if status != http.StatusOK || got.Outcome != wire.ConnectionConnected || got.Version != fakeRadarrVersion || up.fakeCalls(fakeRadarr) == before {
			t.Fatalf("the session's test = %d %+v, want connected to the fake", status, got)
		}
		var lines []string
		for _, r := range rec.Records()[from:] {
			attrs := map[string]string{}
			r.Attrs(func(a slog.Attr) bool {
				attrs[a.Key] = a.Value.String()
				if strings.Contains(attrs[a.Key], harnessKeys.radarrKey) {
					t.Errorf("the line %q carries Radarr's key in %s", r.Message, a.Key)
				}
				return true
			})
			if r.Message == "connection test" {
				lines = append(lines, attrs["arr"]+" "+attrs["url"]+" "+attrs["saved"])
			}
		}
		want := "radarr " + up.radarr.URL + " false"
		if len(lines) != 1 || lines[0] != want {
			t.Errorf("connection test lines %q, want one %q", lines, want)
		}
	})
}

// TestConnectionPreTestCountsNowhere: a test of an address other than the
// saved one adds nothing to the saved arr's call history, which holds every
// other call the fake answered.
func TestConnectionPreTestCountsNowhere(t *testing.T) {
	up := newUpstreamFakes(t)
	p := newPassHarness(t, up, harnessOptions{})
	owner := p.ownerSession(t, time.Now())
	before := up.fakeCalls(fakeRadarr)
	if status, got, env := p.testConnection(t, owner, "radarr", `{"url":"`+up.radarr.URL+`/"}`); status != http.StatusOK || got.Outcome != wire.ConnectionConnected {
		t.Fatalf("the pre-test = %d %+v %+v, want connected", status, got, env)
	}
	pre := up.fakeCalls(fakeRadarr) - before
	if rep := p.run(t.Context(), passes.KindFull); rep.Failed {
		t.Fatalf("the full check failed: %+v", rep)
	}
	if got, want := p.calls(t, "arr:radarr"), int64(up.fakeCalls(fakeRadarr)-pre); pre == 0 || got != want {
		t.Errorf("Radarr's stored calls = %d after a pre-test of %d calls, want the %d other calls alone", got, pre, want)
	}
}

// TestConnectionTestTurnsAKeyBackOn: a full check whose Sonarr signs a 401
// turns the key off; a passing test of the saved URL turns it back on,
// leaving no disable, and the next check reaches Sonarr again.
func TestConnectionTestTurnsAKeyBackOn(t *testing.T) {
	up := newUpstreamFakes(t)
	p := newPassHarness(t, up, harnessOptions{})
	owner := p.ownerSession(t, time.Now())
	serveFactsLibrary(t, up, p.clock.now(), false)
	up.mu.Lock()
	up.sonarrStatus = http.StatusUnauthorized
	up.mu.Unlock()
	p.run(t.Context(), passes.KindFull)
	if v := p.keyVerdict(t, owner, settings.SecretSonarrAPIKey); v.Verdict != wire.KeyCredentialDisabled {
		t.Fatalf("Sonarr's key after the signed 401 = %+v, want credential_disabled", v)
	}
	up.mu.Lock()
	up.sonarrStatus = 0
	up.mu.Unlock()

	if status, got, env := p.testConnection(t, owner, "sonarr", `{}`); status != http.StatusOK || got.Outcome != wire.ConnectionConnected {
		t.Fatalf("the test = %d %+v %+v, want connected", status, got, env)
	}
	if v := p.keyVerdict(t, owner, settings.SecretSonarrAPIKey); v.Verdict != wire.KeyAccepted || v.DisabledAt != nil {
		t.Errorf("Sonarr's key after the passing test = %+v, want accepted with no rejection", v)
	}
	before := up.fakeCalls(fakeSonarr)
	p.clock.advance(time.Hour)
	if rep := p.run(t.Context(), passes.KindFull); rep.Failed || len(rep.Skipped) != 0 || up.fakeCalls(fakeSonarr) == before {
		t.Errorf("the next full check = %+v with %d requests at Sonarr, want a clean walk", rep, up.fakeCalls(fakeSonarr)-before)
	}
}

// TestConnectionTestFailureCountsNothing: a test whose Sonarr refuses the
// key names the key as what to fix, runs no list, and leaves the key's
// verdict as it was: a failed probe learns only a rate limit.
func TestConnectionTestFailureCountsNothing(t *testing.T) {
	up := newUpstreamFakes(t)
	p := newPassHarness(t, up, harnessOptions{})
	owner := p.ownerSession(t, time.Now())
	up.mu.Lock()
	up.sonarrKey = "another-key"
	up.mu.Unlock()

	status, got, _ := p.testConnection(t, owner, "sonarr", `{}`)
	if status != http.StatusOK || got.Outcome != wire.ConnectionFailed || got.Reason != wire.ConnectionKey ||
		got.Failure == nil || got.Failure.Code != wire.ArrUnauthorized || got.Failure.Status != 401 || got.Items != nil || got.Version != "" {
		t.Fatalf("the test = %d %+v (failure %+v), want failed on the key with 401 and no list", status, got, got.Failure)
	}
	if v := p.keyVerdict(t, owner, settings.SecretSonarrAPIKey); v.Verdict != wire.KeyAccepted {
		t.Errorf("Sonarr's key after the failed test = %+v, want it untouched", v)
	}
}

// TestConnectionTestWithNothingToTest: an arr with no saved URL, tested with
// none, or with no API key set, answers 404 and sends nothing.
func TestConnectionTestWithNothingToTest(t *testing.T) {
	keys := harnessKeys
	keys.radarrKey = ""
	up := newUpstreamFakes(t)
	p := newPassHarness(t, up, harnessOptions{keys: &keys})
	owner := p.ownerSession(t, time.Now())
	before := up.fakeCalls(fakeRadarr)
	for range 2 {
		if status, _, env := p.testConnection(t, owner, "radarr", `{}`); status != http.StatusNotFound || env.Code != "not_found" || up.fakeCalls(fakeRadarr) != before {
			t.Errorf("the test with no Radarr key = %d %+v, want 404 not_found each time and nothing sent", status, env)
		}
	}
}

// TestConnectionTestSendsTheKeySavedWithItsURL: a test reads its arr's saved
// URL and key once, so a save that moves Sonarr to another address with a
// new key before the test sends puts the old address's own key on it, never
// the new one, and sends nothing to the new address.
func TestConnectionTestSendsTheKeySavedWithItsURL(t *testing.T) {
	const rotated = "rotated-sonarr-key"
	up, moved := newUpstreamFakes(t), newUpstreamFakes(t)
	p := newPassHarness(t, up, harnessOptions{})
	owner := p.ownerSession(t, time.Now())
	up.rotateSonarrKey(harnessKeys.sonarrKey)
	moved.rotateSonarrKey(rotated)
	read := p.c.fetch.Saved(string(wire.ArrSonarr))

	got := p.getPart(t, owner, settings.PartConnections)
	c := connectionsSave(got.Connections)
	c.Sonarr.URL, c.Sonarr.APIKey = moved.sonarr.URL, new(rotated)
	if w := p.putVersioned(t, owner, "/api/v1/settings/connections", uint64(got.Version), partBody(t, settings.PartConnections, c)); w.Code != http.StatusOK {
		t.Fatalf("the save = %d %s, want 200", w.Code, w.Body)
	}
	conn, err := p.c.fetch.TestConnection(t.Context(), read, read.URL, 5*time.Second)
	if err != nil || conn.Failure != nil {
		t.Fatalf("the test of the address it read = %+v, %v; want connected with the key read beside it", conn.Failure, err)
	}
	if n := moved.fakeCalls(fakeSonarr); n != 0 {
		t.Errorf("the new address got %d requests, want none", n)
	}
}
