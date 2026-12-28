//go:build functional

package functional

import (
	"bytes"
	"context"
	"encoding/base32"
	"encoding/json"
	"io"
	"maps"
	"net"
	"net/http"
	"net/http/cookiejar"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/cplieger/access"
	"github.com/cplieger/access/accesshttp"
	"github.com/cplieger/access/accesstest"
	"github.com/cplieger/access/account"
	"github.com/cplieger/access/totp"
	"github.com/cplieger/go/errcode"
	"github.com/cplieger/go/httpwire"
	"github.com/cplieger/seadex-scout/internal/settings"
)

const ownerPassword = "functional suite owner passphrase"

// authSite is the daemon as browsers reach it at its public URL, with every
// answer they were given.
type authSite struct {
	d       *daemon
	env     []string
	public  string
	dir     string
	mu      sync.Mutex
	answers []string
	reasons []string
	// totpKey is the owner's authenticator key, "" until an enrolment
	// binds one; totpStep is the step of its last code spent.
	totpKey  string
	totpStep int64
}

// mfaIdP is an identity provider whose tokens carry amr mfa, the
// multi-factor evidence startAuthSite's part names.
func mfaIdP(t *testing.T) *accesstest.IdP {
	t.Helper()
	return accesstest.NewIdP(t, accesstest.IdPOptions{Claims: map[string]any{"amr": []string{"mfa"}}})
}

// startAuthSite starts a daemon with no account whose public URL is
// https://localhost:<port>, reached through the TLS proxy stand-in
// (tlsProxy) it lists as trusted, and whose OIDC provider is idp.
func startAuthSite(t *testing.T, idp *accesstest.IdP) *authSite {
	t.Helper()
	return startAuthSiteOver(t, startUpstream(t), idp)
}

// startAuthSiteOver is startAuthSite over u's fakes, with vars added to
// the daemon's environment.
func startAuthSiteOver(t *testing.T, u *upstream, idp *accesstest.IdP, vars ...string) *authSite {
	t.Helper()
	addr := freeAddr(t)
	_, port, err := net.SplitHostPort(addr)
	if err != nil {
		t.Fatal(err)
	}
	public := "https://localhost:" + port
	security, err := json.Marshal(map[string]any{
		"public_url": public,
		"oidc": map[string]any{
			"enabled": true, "issuer": idp.Issuer(), "client_id": idp.ClientID(), "label": "IdP",
			"multi_factor_claim": "amr", "multi_factor_values": []string{"mfa"},
		},
		// Over the single sign-on cap of 24 hours, so a password session
		// outlives an OIDC one.
		"session_absolute_minutes": 2 * 24 * 60,
	})
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	env := u.env(dir, append([]string{
		"SEADEX_SCOUT_TEST_SECURITY=" + string(security),
		testSecret(settings.SecretOIDCClientSecret, idp.ClientSecret()), "SEADEX_SCOUT_TRUSTED_PROXIES=127.0.0.1/32",
	}, vars...)...)
	return &authSite{d: startDaemonAt(t, env, addr), env: env, public: public, dir: dir}
}

// setupToken reads the token the daemon wrote for its first account.
func (s *authSite) setupToken(t *testing.T) string {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join(s.dir, "run", "setup-token"))
	if err != nil {
		t.Fatalf("read the setup token file: %v", err)
	}
	return strings.TrimSuffix(string(raw), "\n")
}

// browser is one user agent: its own cookies, every request on the
// daemon's listener whatever host the URL names.
type browser struct {
	site   *authSite
	client *http.Client
}

func (s *authSite) browser(t *testing.T) *browser {
	t.Helper()
	jar, err := cookiejar.New(nil)
	if err != nil {
		t.Fatal(err)
	}
	host := strings.TrimPrefix(s.public, "https://")
	dialer := &net.Dialer{Timeout: 10 * time.Second}
	transport := &http.Transport{DialContext: func(ctx context.Context, network, addr string) (net.Conn, error) {
		if addr == host {
			addr = s.d.addr
		}
		return dialer.DialContext(ctx, network, addr)
	}}
	t.Cleanup(transport.CloseIdleConnections)
	return &browser{site: s, client: &http.Client{
		Jar: jar, Transport: tlsProxy{host: host, next: transport}, Timeout: 30 * time.Second,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}}
}

// tlsProxy stands in for the TLS proxy in front of the daemon: a request
// for https://host leaves as plain HTTP with X-Forwarded-Proto: https, as a
// listed proxy terminating TLS sends it. The cookie jar sees the https URL,
// so it keeps and sends the Secure session cookie.
type tlsProxy struct {
	next http.RoundTripper
	host string
}

func (p tlsProxy) RoundTrip(r *http.Request) (*http.Response, error) {
	if r.URL.Scheme != "https" || r.URL.Host != p.host {
		return p.next.RoundTrip(r)
	}
	out := r.Clone(r.Context())
	out.URL.Scheme = "http"
	out.Header.Set("X-Forwarded-Proto", "https")
	resp, err := p.next.RoundTrip(out)
	if resp != nil {
		resp.Request = r
	}
	return resp, err
}

// answer is what the daemon or the IdP answered one request.
type answer struct {
	Header     http.Header
	request    *http.Request
	StatusCode int
}

// location is the answer's Location resolved against its request's URL.
func (a answer) location() (*url.URL, error) {
	return a.request.URL.Parse(a.Header.Get("Location"))
}

// send sends method target, a path on the public URL or an absolute URL,
// as a browser on the app's page does: an unsafe request names the page's
// Origin. It keeps the answer for the site's checks, and fails the test on
// an error answer outside the app's envelope or with a reason access does
// not list.
func (b *browser) send(t *testing.T, method, target string, body []byte, header http.Header) (answer, []byte) {
	t.Helper()
	if strings.HasPrefix(target, "/") {
		target = b.site.public + target
	}
	var rd io.Reader = http.NoBody
	if body != nil {
		rd = bytes.NewReader(body)
	}
	req, err := http.NewRequestWithContext(t.Context(), method, target, rd)
	if err != nil {
		t.Fatal(err)
	}
	maps.Copy(req.Header, header)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if method != http.MethodGet && strings.HasPrefix(target, b.site.public) {
		req.Header.Set("Origin", b.site.public)
	}
	resp, err := b.client.Do(req)
	if err != nil {
		t.Fatalf("%s %s: %v", method, target, err)
	}
	defer func() { _ = resp.Body.Close() }()
	got, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatalf("%s %s: %v", method, target, err)
	}
	a := answer{Header: resp.Header, request: req, StatusCode: resp.StatusCode}
	if strings.HasPrefix(target, b.site.public) {
		b.site.keep(t, a, got)
	}
	return a, got
}

// keep records an answer of the daemon's, and checks an error answer is
// the app's envelope with a remediation and, when it names a reason, one of
// access's fixed reasons.
func (s *authSite) keep(t *testing.T, resp answer, body []byte) {
	t.Helper()
	var text strings.Builder
	for k, vs := range resp.Header {
		text.WriteString(k + ": " + strings.Join(vs, ", ") + "\n")
	}
	text.Write(body)
	s.mu.Lock()
	s.answers = append(s.answers, text.String())
	s.mu.Unlock()
	if resp.StatusCode < http.StatusBadRequest {
		return
	}
	var env httpwire.Envelope
	if err := json.Unmarshal(body, &env); err != nil || env.Code == "" || env.Remediation == "" {
		t.Errorf("%s %s = %d %s, want the app's error envelope", resp.request.Method, resp.request.URL.Path, resp.StatusCode, body)
		return
	}
	if env.Reason != "" {
		s.mu.Lock()
		s.reasons = append(s.reasons, env.Reason)
		s.mu.Unlock()
		if !slices.Contains(accesshttp.Reasons(), env.Reason) {
			t.Errorf("%s %s answered reason %q, which accesshttp.Reasons does not list", resp.request.Method, resp.request.URL.Path, env.Reason)
		}
	}
}

// leaked names where secret appears: an answer the daemon gave, or its
// output.
func (s *authSite) leaked(secret string) []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	var where []string
	for i, a := range s.answers {
		if strings.Contains(a, secret) {
			where = append(where, "answer "+strconv.Itoa(i))
		}
	}
	if strings.Contains(s.d.logs.output(), secret) {
		where = append(where, "the daemon's output")
	}
	return where
}

func mustJSON(t *testing.T, v any) []byte {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func decodeAs[T any](t *testing.T, what string, body []byte) T {
	t.Helper()
	var v T
	if err := json.Unmarshal(body, &v); err != nil {
		t.Fatalf("%s: %v in %s", what, err, body)
	}
	return v
}

// sessionCookie is the session cookie b holds for the public URL, "" with
// none.
func (b *browser) sessionCookie(t *testing.T) string {
	t.Helper()
	u, err := url.Parse(b.site.public + "/")
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range b.client.Jar.Cookies(u) {
		if c.Name == "__Host-ssc_session" {
			return c.Value
		}
	}
	return ""
}

// signIn signs b in with the owner's password.
func (b *browser) signIn(t *testing.T) { b.signInWith(t, ownerPassword) }

// signInWith signs b in as the owner with password and the owner's next
// authenticator code.
func (b *browser) signInWith(t *testing.T, password string) {
	t.Helper()
	resp, body := b.send(t, http.MethodPost, "/api/v1/auth/login/password",
		mustJSON(t, accesshttp.LoginRequest{Username: "owner", Password: password}), nil)
	resp, body = b.complete(t, resp, body)
	if resp.StatusCode != http.StatusOK || b.sessionCookie(t) == "" {
		t.Fatalf("password sign-in = %d %s, session cookie %q", resp.StatusCode, body, b.sessionCookie(t))
	}
}

// complete finishes the pending step a sign-in answered, resp and body: a
// code step with the owner's next code, an enrolment by binding a new
// authenticator app. It answers that step's finish, or resp and body
// unchanged when nothing is pending.
func (b *browser) complete(t *testing.T, resp answer, body []byte) (answer, []byte) {
	t.Helper()
	var out accesshttp.SignInOutcome
	if resp.StatusCode != http.StatusOK || json.Unmarshal(body, &out) != nil || out.Pending == nil {
		return resp, body
	}
	ticket := out.Pending.Ticket
	switch out.Pending.Next {
	case account.NextSecondFactor:
		return b.send(t, http.MethodPost, "/api/v1/auth/login/code",
			mustJSON(t, accesshttp.CodeRequest{Ticket: ticket, Code: b.site.nextCode(t)}), nil)
	case account.NextEnrol:
		resp, begun := b.send(t, http.MethodPost, "/api/v1/auth/pending/totp/begin", mustJSON(t, accesshttp.TicketRequest{Ticket: ticket}), nil)
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("pending TOTP begin = %d %s", resp.StatusCode, begun)
		}
		s := b.site
		s.totpKey, s.totpStep = decodeAs[accesshttp.PendingTOTPBeginResponse](t, "pending TOTP begin", begun).Text, totp.Step(time.Now())-totp.Skew
		return b.send(t, http.MethodPost, "/api/v1/auth/pending/totp/finish",
			mustJSON(t, accesshttp.CodeRequest{Ticket: ticket, Code: s.code(t, s.totpStep)}), nil)
	default:
	}
	return resp, body
}

// nextCode is the owner's oldest unspent authenticator code still in the
// window. An enrolment spends the window's oldest step, so a test has two
// more codes per 30 s; it fails when the window holds none.
func (s *authSite) nextCode(t *testing.T) string {
	t.Helper()
	now := totp.Step(time.Now())
	s.totpStep = max(s.totpStep+1, now-totp.Skew)
	if s.totpStep > now+totp.Skew {
		t.Fatal("every authenticator code in the window is spent")
	}
	return s.code(t, s.totpStep)
}

func (s *authSite) code(t *testing.T, step int64) string {
	t.Helper()
	key, err := base32.StdEncoding.WithPadding(base32.NoPadding).DecodeString(s.totpKey)
	if err != nil {
		t.Fatalf("the enrolment key is not base32: %v", err)
	}
	return totp.Code(key, step)
}

// throughIdP follows authURL at the IdP and the daemon's callback, and
// returns the page the callback sends the browser to.
func (b *browser) throughIdP(t *testing.T, authURL string) *url.URL {
	t.Helper()
	target := authURL
	for range 4 {
		resp, body := b.send(t, http.MethodGet, target, nil, nil)
		if resp.StatusCode != http.StatusFound && resp.StatusCode != http.StatusSeeOther {
			t.Fatalf("GET %s = %d %s, want a redirect", target, resp.StatusCode, body)
		}
		loc, err := resp.location()
		if err != nil {
			t.Fatalf("GET %s: %v", target, err)
		}
		if loc.Host == strings.TrimPrefix(b.site.public, "https://") && loc.Path != "/api/v1/auth/oidc/callback" {
			return loc
		}
		target = loc.String()
	}
	t.Fatalf("the OIDC flow from %s did not reach an app page", authURL)
	return nil
}

// oidcSignIn starts an OIDC sign-in and returns the page it lands on.
func (b *browser) oidcSignIn(t *testing.T) *url.URL {
	t.Helper()
	resp, body := b.send(t, http.MethodGet, "/api/v1/auth/oidc/start/signin", nil, nil)
	if resp.StatusCode != http.StatusFound {
		t.Fatalf("OIDC sign-in start = %d %s, want 302", resp.StatusCode, body)
	}
	return b.throughIdP(t, resp.Header.Get("Location"))
}

// oidcSessionFlow starts the link or step-up flow at start and returns the
// page it lands on.
func (b *browser) oidcSessionFlow(t *testing.T, start string) *url.URL {
	t.Helper()
	resp, body := b.send(t, http.MethodPost, start, mustJSON(t, accesshttp.RedirectRequest{Redirect: "/settings/account"}), nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("POST %s = %d %s", start, resp.StatusCode, body)
	}
	return b.throughIdP(t, decodeAs[accesshttp.OIDCStartResponse](t, start, body).URL)
}

// ceremony runs one passkey ceremony: begin with beginBody, the device's
// answer to its options, and finish, whose status and body it returns.
func (b *browser) ceremony(t *testing.T, begin, finish string, beginBody []byte, answer func([]byte) []byte) (int, []byte) {
	t.Helper()
	resp, body := b.send(t, http.MethodPost, begin, beginBody, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("POST %s = %d %s", begin, resp.StatusCode, body)
	}
	c := decodeAs[accesshttp.CeremonyResponse](t, begin, body)
	resp, body = b.send(t, http.MethodPost, finish, answer(c.PublicKey), http.Header{"X-Auth-Ceremony": {c.Ceremony}})
	return resp.StatusCode, body
}

func wantMarker(t *testing.T, page *url.URL, path, key, value string) {
	t.Helper()
	if page.Path != path || page.Query().Get(key) != value {
		t.Errorf("landed on %s, want %s with %s=%s", page, path, key, value)
	}
}

// TestAuthFlows runs the owner's setup, OIDC and passkey flows over HTTP
// against the daemon's mounted auth routes, with access's IdP and passkey
// device as the outside parties.
func TestAuthFlows(t *testing.T) {
	idp := mfaIdP(t)
	site := startAuthSite(t, idp)
	owner := site.browser(t)
	token := site.setupToken(t)

	t.Run("setup with the file's token", func(t *testing.T) {
		resp, body := owner.send(t, http.MethodGet, "/api/v1/auth/state", nil, nil)
		if st := decodeAs[accesshttp.StateResponse](t, "state", body); resp.StatusCode != http.StatusOK || !st.SetupRequired || st.OIDCProvider == "" {
			t.Fatalf("GET /api/v1/auth/state = %d %s, want setup required with OIDC", resp.StatusCode, body)
		}
		resp, body = owner.send(t, http.MethodPost, "/api/v1/auth/setup/password",
			mustJSON(t, accesshttp.SetupPasswordRequest{Username: "owner", Password: ownerPassword}), nil)
		if env := decodeAs[httpwire.Envelope](t, "token-free setup", body); resp.StatusCode != http.StatusUnauthorized ||
			env.Code != errcode.Code(access.CodeSetupTokenRequired) || owner.sessionCookie(t) != "" {
			t.Errorf("a token-free setup = %d %s, want 401 auth_setup_token_required and no session", resp.StatusCode, body)
		}
		unclaimed := site.d.logs.all(func(r logRecord) bool { return strings.HasPrefix(r.msg(), "no account exists yet") })
		if len(unclaimed) != 1 || unclaimed[0].level() != "INFO" ||
			!strings.Contains(unclaimed[0].msg(), "docker exec <container> seadex-scout admin setup-token") ||
			unclaimed[0].str("setup_token_file") != filepath.Join(site.dir, "run", "setup-token") {
			t.Errorf("unclaimed lines = %v, want one INFO naming the docker exec command and the file", unclaimed)
		}
		resp, body = owner.send(t, http.MethodPost, "/api/v1/auth/setup/password",
			mustJSON(t, accesshttp.SetupPasswordRequest{Token: token, Username: "owner", Password: ownerPassword}), nil)
		resp, body = owner.complete(t, resp, body)
		if resp.StatusCode != http.StatusOK || owner.sessionCookie(t) == "" {
			t.Fatalf("setup = %d %s, session cookie %q", resp.StatusCode, body, owner.sessionCookie(t))
		}
		resp, body = site.browser(t).send(t, http.MethodPost, "/api/v1/auth/setup/password",
			mustJSON(t, accesshttp.SetupPasswordRequest{Token: token, Username: "second", Password: ownerPassword}), nil)
		if env := decodeAs[httpwire.Envelope](t, "second setup", body); env.Code != errcode.Code(access.CodeSetupComplete) {
			t.Errorf("a second setup = %d %s, want auth_setup_complete", resp.StatusCode, body)
		}
	})

	t.Run("an unlinked identity is refused", func(t *testing.T) {
		b := site.browser(t)
		wantMarker(t, b.oidcSignIn(t), "/login", "auth_error", "auth_invalid_credentials")
		if b.sessionCookie(t) != "" {
			t.Error("an unlinked identity got a session")
		}
	})

	t.Run("link, linked sign-in and step-up", func(t *testing.T) {
		wantMarker(t, owner.oidcSessionFlow(t, "/api/v1/auth/oidc/start/link"), "/settings/account", "oidc", "linked")
		b := site.browser(t)
		page := b.oidcSignIn(t)
		if page.Query().Has("auth_error") || page.Query().Has("oidc") || b.sessionCookie(t) == "" {
			t.Fatalf("linked sign-in landed on %s with session cookie %q", page, b.sessionCookie(t))
		}
		resp, body := b.send(t, http.MethodGet, "/api/v1/auth/me", nil, nil)
		me := decodeAs[accesshttp.MeResponse](t, "me", body)
		if resp.StatusCode != http.StatusOK || me.User.Username != "owner" || me.Session.Method != access.MethodOIDC {
			t.Errorf("GET /api/v1/auth/me = %d %s, want the owner signed in by OIDC", resp.StatusCode, body)
		}
		if left := time.Until(me.Session.AbsoluteDeadline); left > 24*time.Hour || left < 23*time.Hour {
			t.Errorf("a single sign-on session ends in %v, want 24 hours", left)
		}
		_, body = owner.send(t, http.MethodGet, "/api/v1/auth/me", nil, nil)
		if left := time.Until(decodeAs[accesshttp.MeResponse](t, "me", body).Session.AbsoluteDeadline); left < 25*time.Hour {
			t.Errorf("the owner's password session ends in %v, want the Security part's longer limit", left)
		}
		wantMarker(t, b.oidcSessionFlow(t, "/api/v1/auth/oidc/start/stepup"), "/settings/account", "oidc", "stepped_up")
	})

	device := accesstest.NewPasskeyDevice(t)
	device.Origin = site.public
	t.Run("passkey registration, sign-in and step-up", func(t *testing.T) {
		proof := mustJSON(t, accesshttp.SecondFactorProof{Code: site.nextCode(t)})
		status, body := owner.ceremony(t, "/api/v1/auth/passkeys/begin", "/api/v1/auth/passkeys/finish", proof, device.Register)
		if status != http.StatusCreated {
			t.Fatalf("passkey registration = %d %s", status, body)
		}
		b := site.browser(t)
		status, body = b.ceremony(t, "/api/v1/auth/login/passkey/begin", "/api/v1/auth/login/passkey/finish", nil, device.Assert)
		if signed := decodeAs[accesshttp.SignedInResponse](t, "passkey sign-in", body); status != http.StatusOK || signed.User.Username != "owner" || b.sessionCookie(t) == "" {
			t.Fatalf("passkey sign-in = %d %s", status, body)
		}
		if status, body = b.ceremony(t, "/api/v1/auth/stepup/passkey/begin", "/api/v1/auth/stepup/passkey/finish", nil, device.Assert); status != http.StatusNoContent {
			t.Errorf("passkey step-up = %d %s", status, body)
		}
	})

	t.Run("a wrong password is refused in the app's envelope", func(t *testing.T) {
		resp, body := site.browser(t).send(t, http.MethodPost, "/api/v1/auth/login/password",
			mustJSON(t, accesshttp.LoginRequest{Username: "owner", Password: "not the owner's passphrase"}), nil)
		if resp.StatusCode != http.StatusUnauthorized {
			t.Errorf("a wrong password = %d %s, want 401", resp.StatusCode, body)
		}
	})

	t.Run("no secret leaves", func(t *testing.T) {
		for name, secret := range map[string]string{"setup token": token, "OIDC client secret": idp.ClientSecret(), "password": ownerPassword} {
			if where := site.leaked(secret); len(where) > 0 {
				t.Errorf("the %s appears in %v", name, where)
			}
		}
	})
}
