package main

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/cplieger/access/accesshttp"
	"github.com/cplieger/access/accesstest"
	"github.com/cplieger/seadex-scout/internal/settings"
	"github.com/cplieger/seadex-scout/internal/wire"
)

// idpPart is the default Security part behind publicURL with OIDC on
// against idp.
func idpPart(idp *accesstest.IdP, publicURL string) *settings.Security {
	sec := settings.DefaultOf[settings.Security]()
	sec.PublicURL = publicURL
	sec.OIDC = settings.OIDC{
		Enabled: true, Issuer: idp.Issuer(), ClientID: idp.ClientID(), Label: "IdP",
		MultiFactorClaim: "amr", MultiFactorValues: []string{"mfa"},
	}
	return &sec
}

// discoveries counts the OIDC discovery requests it carries: one per
// provider build.
type discoveries struct {
	rt http.RoundTripper
	n  atomic.Int64
}

func (d *discoveries) RoundTrip(r *http.Request) (*http.Response, error) {
	if r.URL.Path == "/.well-known/openid-configuration" {
		d.n.Add(1)
	}
	return d.rt.RoundTrip(r)
}

// oidcProvider is GET /api/v1/auth/state's oidc_provider: the built provider's
// name, "" while none is built.
func (p *passHarness) oidcProvider(t *testing.T) string {
	t.Helper()
	w := p.serveDaemon(httptest.NewRequestWithContext(t.Context(), http.MethodGet, "https://localhost:9118/api/v1/auth/state", nil))
	var st accesshttp.StateResponse
	if err := json.Unmarshal(w.Body.Bytes(), &st); err != nil || w.Code != http.StatusOK {
		t.Fatalf("GET /api/v1/auth/state = %d %s", w.Code, w.Body)
	}
	return st.OIDCProvider
}

// waitOIDCProvider waits for a built provider named want.
func (p *passHarness) waitOIDCProvider(t *testing.T, want string) {
	t.Helper()
	waitFor(t, "the OIDC provider "+strconv.Quote(want), func() bool { return p.oidcProvider(t) == want })
}

// signInRedirectURI is the redirect_uri the next OIDC sign-in start sends
// the browser to the IdP with, through the daemon's listener.
func (p *passHarness) signInRedirectURI(t *testing.T) string {
	t.Helper()
	w := p.serveDaemon(httptest.NewRequestWithContext(t.Context(), http.MethodGet, "https://localhost:9118/api/v1/auth/oidc/start/signin", nil))
	if w.Code != http.StatusFound {
		t.Fatalf("the OIDC start answered %d: %s", w.Code, w.Body)
	}
	loc, err := url.Parse(w.Header().Get("Location"))
	if err != nil {
		t.Fatalf("Location: %v", err)
	}
	return loc.Query().Get("redirect_uri")
}

// TestSecuritySaveOIDCProvider pins which Security saves rebuild the OIDC
// provider: one that moves the public URL does, so the next sign-in names
// the new redirect URL, and one of any other field keeps the built one. A
// rebuild drops the provider in the save and fetches discovery again, so a
// built provider with no new discovery fetch was kept.
func TestSecuritySaveOIDCProvider(t *testing.T) {
	idp := accesstest.NewIdP(t, accesstest.IdPOptions{})
	disc := &discoveries{rt: idp.Client().Transport}
	p := newPassHarness(t, newUpstreamFakes(t), harnessOptions{oidc: disc})
	sec := idpPart(idp, localURL)
	p.saveSettings(t, sec)
	p.owner(t)
	p.waitOIDCProvider(t, "IdP")
	if got, want := p.signInRedirectURI(t), localURL+"/api/v1/auth/oidc/callback"; got != want {
		t.Errorf("redirect_uri = %q, want %q", got, want)
	}

	builds := disc.n.Load()
	sec = with(sec, func(s *settings.Security) { s.SessionIdleMinutes = 90 })
	p.saveSettings(t, sec)
	if got := p.oidcProvider(t); got != "IdP" || disc.n.Load() != builds {
		t.Errorf("after a save of the session timeouts, provider %q with %d discovery fetches, want IdP with none", got, disc.n.Load()-builds)
	}

	p.saveSettings(t, with(sec, func(s *settings.Security) { s.PublicURL = domainURL }))
	waitFor(t, "a provider rebuild", func() bool { return disc.n.Load() > builds })
	p.waitOIDCProvider(t, "IdP")
	if got, want := p.signInRedirectURI(t), domainURL+"/api/v1/auth/oidc/callback"; got != want {
		t.Errorf("after a public-URL-only save, redirect_uri = %q, want %q", got, want)
	}
}

// securityRead is GET /api/v1/settings/security as the owner's session sees
// it, below the gate.
func (p *passHarness) securityRead(t *testing.T) *wire.SecuritySettings {
	t.Helper()
	w := p.call(t, p.ownerSession(t, time.Now()), http.MethodGet, "/api/v1/settings/security", nil)
	if w.Code != http.StatusOK {
		t.Fatalf("GET /api/v1/settings/security = %d: %s", w.Code, w.Body)
	}
	var got wire.Settings
	if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil || got.Security == nil {
		t.Fatalf("decoding the Security part: %v\n%s", err, w.Body)
	}
	return got.Security
}

// TestOIDCErrorOnTheSecurityRead pins that a configuration the OIDC
// provider refuses is the Security part's oidc_error until a save corrects
// it.
func TestOIDCErrorOnTheSecurityRead(t *testing.T) {
	p, sec := securityHarness(t, localURL, harnessOptions{})
	if got := p.securityRead(t).OIDCError; got != "" {
		t.Errorf("oidc_error = %q with a normal client id", got)
	}
	p.saveSettings(t, with(sec, func(s *settings.Security) { s.OIDC.ClientID = strings.Repeat("c", 4096) }))
	deadline := time.Now().Add(5 * time.Second)
	for p.securityRead(t).OIDCError == "" {
		if time.Now().After(deadline) {
			t.Fatal("oidc_error stayed empty for a client id the provider refuses")
		}
		time.Sleep(5 * time.Millisecond)
	}
	p.saveSettings(t, sec)
	if got := p.securityRead(t).OIDCError; got != "" {
		t.Errorf("after a save with a normal client id, oidc_error = %q", got)
	}
}

// TestOIDCButtonLabel pins the Security save's button label: one the
// sign-in button cannot show commits nothing, and a valid one is stored in
// its enforced form and is the sign-in page's oidc_provider.
func TestOIDCButtonLabel(t *testing.T) {
	idp := accesstest.NewIdP(t, accesstest.IdPOptions{})
	p := newPassHarness(t, newUpstreamFakes(t), harnessOptions{oidc: idp.Client().Transport})
	sec := idpPart(idp, localURL)
	p.saveSettings(t, sec)
	p.owner(t)
	version := p.settingsMeta(t, settings.PartSecurity).Version
	for label, code := range map[string]string{"": settings.CodeRequired, "Id\u202eP": settings.CodeInvalid} {
		_, err := p.trySaveSettings(t, with(sec, func(s *settings.Security) { s.OIDC.Label = label }))
		var inv *settings.InvalidError
		if !errors.As(err, &inv) || len(inv.Fields) != 1 || inv.Fields[0].Path != "oidc.label" || inv.Fields[0].Code != code {
			t.Errorf("label %q: save = %v, want oidc.label %s", label, err, code)
		}
	}
	if got := p.settingsMeta(t, settings.PartSecurity).Version; got != version {
		t.Errorf("a refused label committed: version %d, want %d", got, version)
	}
	p.waitOIDCProvider(t, "IdP")
	p.saveSettings(t, with(sec, func(s *settings.Security) { s.OIDC.Label = "  Pocket\u00a0ID  " }))
	if got := p.securityRead(t).OIDC.Label; got != "Pocket ID" {
		t.Errorf("stored label = %q, want %q", got, "Pocket ID")
	}
	p.waitOIDCProvider(t, "Pocket ID")
}
