package main

import (
	"cmp"
	"log/slog"
	"net/http"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/cplieger/go/core/masked"
	"github.com/cplieger/go/core/slogx/capture"
	"github.com/cplieger/seadex-scout/internal/passes"
	"github.com/cplieger/seadex-scout/internal/settings"
	"github.com/cplieger/seadex-scout/internal/wire"
)

// testConnection tests the connection to arr as c: what is saved, or with url at another
// address, and with secrets by name and text in turn.
func (p *passHarness) testConnection(t *testing.T, c credential, arr, url string, secrets ...string) (int, wire.ConnectionCheck, gateEnvelope) {
	t.Helper()
	conn := p.c.inForce.connections
	is, _ := conn.Of(arr)
	is.URL = cmp.Or(settings.Address(url), is.URL)
	w := p.gated(t, c, http.MethodPost, "/api/settings/"+arr+"/test", sectionBody(t, is, secrets...), http.Header{"Content-Type": {"application/json"}})
	if w.Code != http.StatusOK {
		return w.Code, wire.ConnectionCheck{}, gateEnvelopeOf(w)
	}
	return w.Code, decodeAnswer[wire.ConnectionCheck](t, "the connection test", w, http.StatusOK), gateEnvelope{}
}

// keyVerdict is the named secret's line in GET /api/health/credentials.
func (p *passHarness) keyVerdict(t *testing.T, c credential, name settings.SecretName) wire.CredentialSecret {
	t.Helper()
	var d wire.HealthDetail
	p.readAPI(t, c, "/api/health/credentials", &d)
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
	t.Parallel()
	up := newUpstreamFakes(t)
	p := newPassHarness(t, up, harnessOptions{})
	key := p.ownerKey(t, allOfThe...)
	owner := p.ownerSession(t, time.Now())

	status, got, _ := p.testConnection(t, key, "sonarr", "")
	if status != http.StatusOK || got.Outcome != wire.ConnectionConnected || got.Arr != wire.ArrSonarr ||
		got.Version != fakeSonarrVersion || got.API != wire.ArrAPIv3 || got.Items == nil || got.Failure != nil {
		t.Fatalf("the admin key's test = %d %+v, want connected to Sonarr %s on v3 with a count", status, got, fakeSonarrVersion)
	}
	if n := int(*got.Items); n != len(up.series) {
		t.Errorf("items = %d, want the fake's %d series", n, len(up.series))
	}

	t.Run("a second test within 10 seconds is refused and sends nothing", func(t *testing.T) {
		before := up.fakeCalls(fakeSonarr)
		status, _, env := p.testConnection(t, key, "sonarr", "")
		if status != http.StatusTooManyRequests || env.Code != "cooldown_active" || env.RetryAfterMS <= 0 || up.fakeCalls(fakeSonarr) != before {
			t.Errorf("the second test = %d %+v with %d requests at Sonarr, want 429 cooldown_active with its wait and none", status, env, up.fakeCalls(fakeSonarr)-before)
		}
	})
	t.Run("an address a save refuses is refused at its field", func(t *testing.T) {
		status, _, env := p.testConnection(t, owner, "radarr", "radarr:7878")
		if status != http.StatusBadRequest || env.Code != "invalid_body" || len(env.Fields) != 1 || env.Fields[0].Path != "value.url" {
			t.Errorf("the test = %d %+v, want 400 invalid_body at value.url", status, env)
		}
	})
}

// TestConnectionTestOfAnotherAddress: testing an address other than the
// saved one takes what a save of that address takes, the right to the
// connections. Without it nothing is sent; with it the test runs and logs the
// arr and the address, never the key.
func TestConnectionTestOfAnotherAddress(t *testing.T) {
	rec := capture.Default(t)
	up := newUpstreamFakes(t)
	p := newPassHarness(t, up, harnessOptions{})
	key, owner := p.ownerKey(t, working...), p.ownerSession(t, time.Now())
	// Another address of the same fake.
	otherURL := strings.Replace(up.radarr.URL, "127.0.0.1", "localhost", 1)

	t.Run("a key without the right is refused and nothing is sent", func(t *testing.T) {
		before := up.fakeCalls(fakeRadarr)
		status, _, env := p.testConnection(t, key, "radarr", otherURL)
		if status != http.StatusForbidden || env.Code != "auth_right_required" || up.fakeCalls(fakeRadarr) != before {
			t.Errorf("the key's test = %d %+v with %d requests at Radarr, want 403 auth_right_required and none", status, env, up.fakeCalls(fakeRadarr)-before)
		}
	})
	t.Run("a person's test runs and the line names the address", func(t *testing.T) {
		before, from := up.fakeCalls(fakeRadarr), rec.Len()
		status, got, _ := p.testConnection(t, owner, "radarr", otherURL)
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
				lines = append(lines, attrs["section"]+" "+attrs["url"]+" "+attrs["saved"])
			}
		}
		want := "radarr " + otherURL + " false"
		if len(lines) != 1 || lines[0] != want {
			t.Errorf("connection test lines %q, want one %q", lines, want)
		}
	})
}

// TestConnectionTestTurnsAKeyBackOn: a full check whose Sonarr signs a 401
// turns the key off; a passing test of the saved URL turns it back on,
// leaving no disable, and the next check reaches Sonarr again.
func TestConnectionTestTurnsAKeyBackOn(t *testing.T) {
	t.Parallel()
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
	} else if v.Disable != wire.DisableRefused || v.Status != http.StatusUnauthorized || v.DisabledAt == nil {
		t.Errorf("Sonarr's key after the signed 401 = %+v, want when, that it was refused and the 401", v)
	}
	up.mu.Lock()
	up.sonarrStatus = 0
	up.mu.Unlock()

	if status, got, env := p.testConnection(t, owner, "sonarr", ""); status != http.StatusOK || got.Outcome != wire.ConnectionConnected {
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
	t.Parallel()
	up := newUpstreamFakes(t)
	p := newPassHarness(t, up, harnessOptions{})
	owner := p.ownerSession(t, time.Now())
	up.mu.Lock()
	up.sonarrKey = "another-key"
	up.mu.Unlock()

	status, got, _ := p.testConnection(t, owner, "sonarr", "")
	if status != http.StatusOK || got.Outcome != wire.ConnectionFailed || got.Reason != wire.ConnectionKey ||
		got.Failure == nil || got.Failure.Code != wire.ArrUnauthorized || got.Failure.Status != 401 || got.Items != nil || got.Version != "" {
		t.Fatalf("the test = %d %+v (failure %+v), want failed on the key with 401 and no list", status, got, got.Failure)
	}
	if v := p.keyVerdict(t, owner, settings.SecretSonarrAPIKey); v.Verdict != wire.KeyAccepted {
		t.Errorf("Sonarr's key after the failed test = %+v, want it untouched", v)
	}
}

// TestConnectionTestWithNoKey: an arr with no key, or only one a person has to type
// again, is refused at the key each time and sends nothing. With a typed one it runs.
func TestConnectionTestWithNoKey(t *testing.T) {
	t.Parallel()
	keys := harnessKeys
	keys.radarrKey = ""
	up := newUpstreamFakes(t)
	p := newPassHarness(t, up, harnessOptions{keys: &keys})
	owner := p.ownerSession(t, time.Now())
	before := up.fakeCalls(fakeRadarr)
	for range 2 {
		status, _, env := p.testConnection(t, owner, "radarr", "")
		if status != http.StatusBadRequest || env.Code != "invalid_body" || len(env.Fields) != 1 || env.Fields[0].Path != "secrets.api_key" || up.fakeCalls(fakeRadarr) != before {
			t.Errorf("the test with no Radarr key = %d %+v, want it refused at the key and nothing sent", status, env)
		}
	}
	if status, got, env := p.testConnection(t, owner, "radarr", "", "api_key", harnessKeys.radarrKey); status != http.StatusOK || got.Outcome != wire.ConnectionConnected {
		t.Errorf("the test with a typed key = %d %+v %+v, want connected", status, got, env)
	}
	if held := p.c.secrets.held().Secrets[settings.SecretRadarrAPIKey]; !held.Value.IsZero() {
		t.Error("a test kept the key that was typed")
	}
}

// TestIndexerTest: a test asks Prowlarr at each address what its indexer can do, and
// answers for each. A key that Prowlarr refused is sent again once a test of exactly what
// is saved has passed, and not after a test of another key.
func TestIndexerTest(t *testing.T) {
	t.Parallel()
	up := newUpstreamFakes(t)
	keys := harnessKeys
	keys.feedKey = "test-key"
	p := newPassHarness(t, up, harnessOptions{feed: true, abFeed: true, keys: &keys})
	owner := p.ownerSession(t, time.Now())
	answer := func(status int) {
		up.mu.Lock()
		defer up.mu.Unlock()
		up.prowlarrStatus = status
	}
	verdict := func() wire.KeyVerdict { return p.keyVerdict(t, owner, settings.SecretProwlarrKey).Verdict }
	answer(http.StatusUnauthorized)
	p.torznabAnswer(t, nyaaSearch, "test-key")
	if verdict() == wire.KeyAccepted {
		t.Fatal("the key stands as accepted after Prowlarr refused it")
	}
	at := p.c.inForce.indexer
	w := p.gated(t, owner, http.MethodPost, "/api/settings/indexer/test", sectionBody(t, at, "prowlarr_key", "made-up-key"), http.Header{"Content-Type": {"application/json"}})
	got := decodeAnswer[wire.IndexerCheck](t, "the test", w, http.StatusOK)
	says := &wire.CallFailure{Sentence: "The server does not accept the key or the sign-in."}
	want := []wire.TrackerCheck{
		{Tracker: wire.TrackerNyaa, Outcome: wire.ConnectionFailed, Class: wire.ProwlarrCredentials, Status: http.StatusUnauthorized, Call: says},
		{Tracker: wire.TrackerAB, Outcome: wire.ConnectionFailed, Class: wire.ProwlarrCredentials, Status: http.StatusUnauthorized, Call: says},
	}
	if !reflect.DeepEqual(got.Checks, want) {
		t.Errorf("the test of a wrong key = %+v, want %+v", got.Checks, want)
	}
	up.mu.Lock()
	seen := up.prowlarrSeen[len(up.prowlarrSeen)-1]
	up.mu.Unlock()
	if seen.t != "caps" || seen.key != "made-up-key" {
		t.Errorf("Prowlarr was asked for %q, with the typed key %t; want its capabilities", seen.t, seen.key == "made-up-key")
	}

	answer(0)
	for _, tc := range []struct {
		key  string
		want bool
	}{{"made-up-key", false}, {harnessKeys.prowlarrKey, true}} {
		found, err := p.c.fetch.TestProwlarr(t.Context(), "nyaa", string(at.NyaaTorznabURL), masked.NewSecret(tc.key))
		if err != nil || found.Class != "" {
			t.Fatalf("a passing test = %+v, %v", found, err)
		}
		if on := verdict() == wire.KeyAccepted; on != tc.want {
			t.Errorf("after a passing test of the saved key (%t) it is sent again %t", tc.want, on)
		}
	}
}
