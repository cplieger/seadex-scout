package server

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/cplieger/go/core/errcode"
	"github.com/cplieger/go/httpserver/v3"
	"github.com/cplieger/go/httpwire"
	"github.com/cplieger/seadex-scout/internal/store/storetest"
	"github.com/cplieger/seadex-scout/internal/wire"
	"github.com/cplieger/seadex-scout/internal/wirespec"
)

// With no UI handler, as the noui build passes, every path off the API is
// the app tree's unmatched route.
func TestNoUIAnswersNotFoundOffTheAPI(t *testing.T) {
	s, _ := testServer(t, &Config{})
	for _, target := range []string{"/", "/sign-in", "/library/42", "/assets/app-5WQ3RUJN.js"} {
		w := serve(secure(t, s), http.MethodGet, "127.0.0.1:29300", target, nil)
		if env := decodeEnvelope(t, w.Body); w.Code != http.StatusNotFound || env.Code != wire.CodeNotFound {
			t.Errorf("GET %s = %d %s, want 404 not_found", target, w.Code, env.Code)
		}
	}
}

func TestUIHandlerAnswersOnlyOffTheAPI(t *testing.T) {
	ui := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("X-Test-Ui", "served")
		w.WriteHeader(http.StatusTeapot)
	})
	s, _ := testServer(t, &Config{UI: ui})
	for _, target := range []string{"/", "/sign-in", "/library/42", "/assets/app-5WQ3RUJN.js"} {
		w := serve(secure(t, s), http.MethodGet, "127.0.0.1:29300", target, nil)
		if w.Code != http.StatusTeapot || w.Header().Get("X-Test-Ui") != "served" {
			t.Errorf("GET %s = %d, want the UI handler's answer", target, w.Code)
		}
	}
	if w := serve(secure(t, s), http.MethodGet, "127.0.0.1:29300", "/api/openapi.json", nil); w.Code != http.StatusOK {
		t.Errorf("GET /api/openapi.json = %d, want the API's 200", w.Code)
	}
	w := serve(secure(t, s), http.MethodGet, "127.0.0.1:29300", "/api/no-such-route", nil)
	if env := decodeEnvelope(t, w.Body); w.Code != http.StatusNotFound || env.Code != wire.CodeNotFound || w.Header().Get("X-Test-Ui") != "" {
		t.Errorf("GET /api/no-such-route = %d %s, want the API's 404 not_found, not the UI", w.Code, env.Code)
	}
}

// A cross-site write off the API reaches the UI handler, which answers only
// GET and HEAD; one under /api/ never does, and one to a row carrying the
// session cookie is refused cross_origin_refused.
func TestCrossSiteWritesMeetTheGuardOnlyOnTheAPI(t *testing.T) {
	ui := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("X-Test-Ui", "served")
		w.WriteHeader(http.StatusTeapot)
	})
	creds := newCredentials(t, storetest.Open(t))
	s, _ := testServer(t, &Config{UI: ui, People: creds.people})
	cross := http.Header{"Sec-Fetch-Site": {"cross-site"}}
	if w := serve(secure(t, s), http.MethodPost, "127.0.0.1:29300", "/library", cross); w.Code != http.StatusTeapot || w.Header().Get("X-Test-Ui") != "served" {
		t.Errorf("cross-site POST /library = %d %q, want the UI handler's answer", w.Code, w.Body)
	}
	for _, target := range []string{"/api", "/api/no-such-route", "/api/auth/logout", "/api/store/verify"} {
		w := serve(secure(t, s), http.MethodPost, "127.0.0.1:29300", target, cross)
		if w.Header().Get("X-Test-Ui") != "" {
			t.Errorf("cross-site POST %s = %d %q, want an answer of the app tree, not the UI's", target, w.Code, w.Body)
		}
	}
	t.Run("a row's write with the session cookie", func(t *testing.T) {
		r := httptest.NewRequest(http.MethodPost, "https://127.0.0.1:29300/api/store/verify", nil)
		r.Header.Set("Sec-Fetch-Site", "cross-site")
		creds.ownerCaller(t)(r)
		w := httptest.NewRecorder()
		secure(t, s).ServeHTTP(w, r)
		if env := decodeEnvelope(t, w.Body); w.Code != http.StatusForbidden || env.Code != codeCrossOriginRefused {
			t.Errorf("= %d %s, want 403 cross_origin_refused", w.Code, env.Code)
		}
	})
}

// A refusal go/httpserver's SPA raises answers as the API's own: the envelope
// at the status go/httpserver declares for the code, with v3's remediation.
func TestResponderAnswersInTheEnvelope(t *testing.T) {
	respond := Responder()
	declared := httpserver.CodeSpecs()
	for _, code := range []errcode.Code{wire.CodeNotFound, httpwire.CodeMethodNotAllowed, wire.CodeUIUnbuilt, "precondition_failed"} {
		want, ok := declared[code]
		if !ok {
			t.Errorf("%s: go/httpserver declares no such code", code)
			continue
		}
		w := httptest.NewRecorder()
		respond(w, httptest.NewRequest(http.MethodGet, "/library", http.NoBody), http.StatusTeapot, code, "refused")
		env := decodeEnvelope(t, w.Body)
		spec, _ := wirespec.Catalog.Lookup(code)
		if w.Code != want.Status || env.Code != code || env.Message != "refused" || env.Remediation == "" || env.Remediation != spec.Remediation || env.RequestID == "" {
			t.Errorf("%s = %d %+v, want %d in the envelope with the catalog remediation", code, w.Code, env, want.Status)
		}
	}
	w := httptest.NewRecorder()
	respond(w, httptest.NewRequest(http.MethodGet, "/", http.NoBody), http.StatusForbidden, "no_such_code", "refused")
	if env := decodeEnvelope(t, w.Body); w.Code != http.StatusInternalServerError || env.Code != wire.CodeInternal {
		t.Errorf("a code with no catalog row = %d %s, want 500 internal_error", w.Code, env.Code)
	}
}
