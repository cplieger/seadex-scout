package main

import (
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/cplieger/go/core/slogx/capture"
	"github.com/cplieger/seadex-scout/internal/passes"
	"github.com/cplieger/seadex-scout/internal/seadex"
	"github.com/cplieger/seadex-scout/internal/settings"
	"github.com/cplieger/seadex-scout/internal/status"
	"github.com/cplieger/seadex-scout/internal/wire"
)

// TestPassJudgesTheProwlarrKey runs a full check whose Prowlarr answers
// every search 401. Prowlarr never signs its refusal, so the scope's gate
// makes the key wait: the scope and credentials turn Degraded, no series
// pages, the next check sends Prowlarr nothing while the key waits, and the
// key's value reaches no answer and no log line. The wait's end and the
// third refusal turning the key off are the gate's, internal/gates'
// TestProwlarrKeyLaddersOnItsScope.
func TestPassJudgesTheProwlarrKey(t *testing.T) {
	logs := &lockedBuffer{}
	capture.SwapDefault(t, slog.New(slog.NewJSONHandler(logs, &slog.HandlerOptions{Level: slog.LevelDebug})))
	keys := sentinelKeys
	keys.abPasskey = ""
	up := newUpstreamFakes(t)
	p := newPassHarness(t, up, harnessOptions{feed: true, abFeed: true, keys: &keys})
	owner := p.ownerSession(t, time.Now())
	serveFactsLibrary(t, up, p.clock.now(), false)
	keyName := string(settings.SecretProwlarrKey)
	keySeries := map[string]string{"code": "secret_rejected", "id": keyName}
	full := func(t *testing.T) {
		t.Helper()
		p.clock.advance(time.Hour)
		p.run(t.Context(), passes.KindFull)
	}
	prowlarrKey := func(t *testing.T) wire.CredentialSecret {
		t.Helper()
		var d wire.ComponentDetail
		p.readAPI(t, owner, "/api/status/components/credentials", &d)
		if d.Credentials == nil {
			t.Fatalf("GET /api/status/components/credentials carries no credentials detail: %+v", d)
		}
		for i := range d.Credentials.Secrets {
			if s := d.Credentials.Secrets[i]; isSecret(&s, settings.SecretName(keyName)) {
				return s
			}
		}
		t.Fatalf("the credentials detail lists no %s: %+v", keyName, d.Credentials.Secrets)
		return wire.CredentialSecret{}
	}

	full(t)
	// A best curated after the baseline is a title the feed's harvest asks
	// Prowlarr for.
	up.editEntry(1, p.clock.now(), func(e *seadex.Entry) {
		b := &e.Torrents[0]
		b.ReleaseGroup, b.URL = "Newer", "https://nyaa.si/view/9001"
		b.Files[0].Name = "Series 1 - 01 [Newer].mkv"
	})
	up.failProwlarr(http.StatusUnauthorized)
	full(t)

	t.Run("the scope and credentials wait on the key", func(t *testing.T) {
		p.stateIn(t, owner, "prowlarr:nyaa", wire.HealthDegraded, "credential_wait")
		p.stateIn(t, owner, "credentials", wire.HealthDegraded, "credential_wait")
		if s := prowlarrKey(t); s.State != "usable" || s.Verdict != wire.KeyCredentialWait || s.Until == nil || s.Upstream != "prowlarr:nyaa" {
			t.Errorf("%s = %+v, want set and waiting with its end, at prowlarr:nyaa's gate", keyName, s)
		}
	})

	t.Run("a waiting key pages nothing", func(t *testing.T) {
		pg := p.scrape(t)
		pg.want(t, "after the refused check", seriesCondition, keySeries, 0)
		for _, s := range pg {
			if s.name == seriesCondition && s.value == 1 {
				t.Errorf("condition series %v is at 1: a key that waits is no fault", s.labels)
			}
		}
	})

	t.Run("the key's value is in no answer or log line", func(t *testing.T) {
		var d wire.ComponentDetail
		p.readAPI(t, owner, "/api/status/components/prowlarr:nyaa", &d)
		if d.Prowlarr == nil || d.Prowlarr.LastError == "" {
			t.Fatalf("prowlarr:nyaa's detail = %+v, want the refused call's error", d.Prowlarr)
		}
		var answers []string
		for _, target := range []string{"/api/status", "/api/status/components/prowlarr:nyaa", "/api/status/components/credentials", "/api/settings/indexer"} {
			answers = append(answers, target+"\n"+p.call(t, owner, http.MethodGet, target, nil).Body.String())
		}
		r := httptest.NewRecorder()
		p.c.metrics.Handler().ServeHTTP(r, httptest.NewRequest(http.MethodGet, "http://192.0.2.10:29301/metrics", nil))
		answers = append(answers, "/metrics\n"+r.Body.String())
		for _, a := range answers {
			if strings.Contains(a, keys.prowlarrKey) {
				t.Errorf("the Prowlarr key appears in the answer to %s", strings.SplitN(a, "\n", 2)[0])
			}
		}
		if strings.Contains(string(logs.take()), keys.prowlarrKey) {
			t.Error("the Prowlarr key appears in a log record")
		}
	})

	t.Run("an unset AnimeBytes passkey is Not configured", func(t *testing.T) {
		var h status.Status
		p.readAPI(t, owner, "/api/status", &h)
		if c, ok := component(&h, "prowlarr:ab"); !ok || c.State != wire.HealthNotConfigured {
			t.Errorf("prowlarr:ab = %+v (found %t), want not_configured", c, ok)
		}
	})

	t.Run("a check inside the wait sends Prowlarr nothing", func(t *testing.T) {
		up.failProwlarr(0)
		before := up.fakeCalls(fakeProwlarr)
		full(t)
		if n := up.fakeCalls(fakeProwlarr) - before; n != 0 {
			t.Errorf("the check inside the wait sent Prowlarr %d requests, want none", n)
		}
		p.stateIn(t, owner, "credentials", wire.HealthDegraded, "credential_wait")
	})
}
