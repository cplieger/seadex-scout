//go:build !noui

package main

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/cplieger/go/httpserver/v3"
)

// A page of the composed daemon carries the app tree's frame and referrer
// headers and go/httpserver's SPA policy as its one Content-Security-Policy.
func TestUIPageCarriesTheChainsHeaders(t *testing.T) {
	p := newPassHarness(t, newUpstreamFakes(t), harnessOptions{})
	w := httptest.NewRecorder()
	p.c.server.Handler().ServeHTTP(w, httptest.NewRequest(http.MethodGet, "http://192.0.2.10:9118/library", nil))
	policy, err := httpserver.SPAPolicy(nil)
	if err != nil {
		t.Fatal(err)
	}
	h := w.Header()
	if got := h.Get("Referrer-Policy"); got != "same-origin" {
		t.Errorf("Referrer-Policy = %q, want same-origin", got)
	}
	if got := h.Get("X-Frame-Options"); got != "DENY" {
		t.Errorf("X-Frame-Options = %q, want DENY", got)
	}
	if got := h.Values("Content-Security-Policy"); len(got) != 1 || got[0] != policy {
		t.Errorf("Content-Security-Policy = %q, want exactly %q", got, policy)
	}
}
