package main

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/cplieger/access"
	"github.com/cplieger/go/errcode"
	"github.com/cplieger/seadex-scout/internal/settings"
)

// originWrite is a session write of the owner's sending Origin and no
// Sec-Fetch-Site, as a browser without Fetch Metadata sends it.
func (p *passHarness) originWrite(t *testing.T, origin string) *httptest.ResponseRecorder {
	t.Helper()
	r := p.request(t, p.ownerSession(t, time.Now()), http.MethodPut, "/api/v1/log-level", []byte(`{"level":"debug"}`))
	r.Header.Del("Sec-Fetch-Site")
	r.Header.Set("Origin", origin)
	return p.serveDaemon(r)
}

// TestPublicURLOriginFollowsTheSecuritySave: the origin a session write may
// name is the stored public URL's, from the request after the save.
func TestPublicURLOriginFollowsTheSecuritySave(t *testing.T) {
	p, sec := securityHarness(t, localURL, harnessOptions{})
	if w := p.originWrite(t, localURL); w.Code/100 != 2 {
		t.Fatalf("the public URL's origin = %d %s, want it served", w.Code, w.Body)
	}
	p.saveSettings(t, with(sec, func(s *settings.Security) { s.PublicURL = domainURL }))
	if w := p.originWrite(t, domainURL); w.Code/100 != 2 {
		t.Errorf("the saved public URL's origin = %d %s, want it served", w.Code, w.Body)
	}
	w := p.originWrite(t, localURL)
	if env := gateEnvelopeOf(w); w.Code != http.StatusForbidden || env.Code != "cross_origin_refused" {
		t.Errorf("the old public URL's origin = %d %s, want 403 cross_origin_refused", w.Code, w.Body)
	}
	if got := w.Header().Get("Cache-Control"); got != "no-store" {
		t.Errorf("the refusal's Cache-Control = %q, want no-store", got)
	}
}

// TestPasswordSignInNamesItsOrigin: a sign-in sending neither Sec-Fetch-Site
// nor Origin is refused before its credential is read.
func TestPasswordSignInNamesItsOrigin(t *testing.T) {
	p := newPassHarness(t, newUpstreamFakes(t), harnessOptions{})
	p.owner(t)
	r := httptest.NewRequest(http.MethodPost, "https://192.0.2.10:9118/api/v1/auth/login/password",
		strings.NewReader(`{"username":"owner","password":"`+harnessOwnerPassword+`"}`))
	r.Header.Set("Content-Type", "application/json")
	w := p.serveDaemon(r)
	if env := envelopeOf(w); w.Code != http.StatusForbidden || env.Code != errcode.Code(access.CodeCrossOrigin) {
		t.Errorf("= %d %s, want 403 auth_cross_origin", w.Code, w.Body)
	}
	if got := w.Header().Get("Cache-Control"); got != "no-store" {
		t.Errorf("Cache-Control = %q, want no-store", got)
	}
	if cookies := w.Result().Cookies(); len(cookies) != 0 {
		t.Errorf("the refusal set cookies %v", cookies)
	}
}
