//go:build noui

package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/cplieger/go/httpwire"
	"github.com/cplieger/seadex-scout/internal/wire"
)

// The composed daemon of a noui build mounts no web UI: every path off the
// API is the app tree's unmatched route, and the API and the ops listener
// answer as they do with a UI.
func TestNoUIDaemonServesNoPage(t *testing.T) {
	p := newPassHarness(t, newUpstreamFakes(t), harnessOptions{})
	get := func(target string) *httptest.ResponseRecorder {
		w := httptest.NewRecorder()
		p.c.server.Handler().ServeHTTP(w, httptest.NewRequest(http.MethodGet, "http://192.0.2.10:9118"+target, nil))
		return w
	}
	for _, target := range []string{"/", "/login", "/entry/42", "/settings/display", "/library/42", "/assets/app-X.js"} {
		w := get(target)
		var body httpwire.Envelope
		if err := json.Unmarshal(w.Body.Bytes(), &body); err != nil || w.Code != http.StatusNotFound || body.Code != wire.CodeNotFound {
			t.Errorf("GET %s = %d %q, want 404 not_found in the envelope", target, w.Code, w.Body)
		}
	}
	if w := get("/api/v1/openapi.json"); w.Code != http.StatusOK {
		t.Errorf("GET /api/v1/openapi.json = %d, want 200", w.Code)
	}
	p.scrape(t)
	if code, body := getHealthz(t, p.c.server); code != http.StatusOK && code != http.StatusServiceUnavailable {
		t.Errorf("GET /healthz on the ops listener = %d %s, want the health answer", code, body)
	}
}
