//go:build functional

package functional

import (
	"bytes"
	"crypto/tls"
	"crypto/x509"
	"encoding/base32"
	"encoding/json"
	"io"
	"maps"
	"net/http"
	"net/http/cookiejar"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/cplieger/access"
	"github.com/cplieger/access/accesshttp"
	"github.com/cplieger/access/account"
	"github.com/cplieger/access/totp"
	"github.com/cplieger/go/core/errcode"
	"github.com/cplieger/go/httpwire"
	"github.com/cplieger/seadex-scout/internal/wire"
)

const (
	ownerName     = "anna@example.com"
	ownerPassword = "functional suite made-up passphrase"
)

// authSite is the daemon as browsers reach it at its own HTTPS address, with
// every answer they were given.
type authSite struct {
	d       *daemon
	env     []string
	public  string
	dir     string
	mu      sync.Mutex
	answers []string
	// totpKey is the owner's authenticator key, "" until an enrolment
	// binds one; totpStep is the step of its last code spent.
	totpKey  string
	totpStep int64
}

// startAuthSite starts a daemon with no account over u's fakes.
func startAuthSite(t *testing.T, u *upstream) *authSite {
	t.Helper()
	dir := t.TempDir()
	env := u.env(dir)
	d := startDaemon(t, env)
	return &authSite{d: d, env: env, public: "https://" + d.addr, dir: dir}
}

// browser is one user agent, which trusts the app's own root and keeps its
// own cookies and the Account-Hint it was last answered.
type browser struct {
	site   *authSite
	client *http.Client
	hint   string
}

func (s *authSite) browser(t *testing.T) *browser {
	t.Helper()
	jar, err := cookiejar.New(nil)
	if err != nil {
		t.Fatal(err)
	}
	root, err := os.ReadFile(filepath.Join(s.dir, "tls-public", "bundle.pem"))
	if err != nil {
		t.Fatal(err)
	}
	roots := x509.NewCertPool()
	if !roots.AppendCertsFromPEM(root) {
		t.Fatal("the app's trust bundle holds no certificate")
	}
	transport := &http.Transport{TLSClientConfig: &tls.Config{RootCAs: roots}, ForceAttemptHTTP2: true}
	t.Cleanup(transport.CloseIdleConnections)
	return &browser{site: s, client: &http.Client{
		Jar: jar, Transport: transport, Timeout: 30 * time.Second,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}}
}

// answer is what the daemon answered one request.
type answer struct {
	Header     http.Header
	request    *http.Request
	StatusCode int
}

// send sends method path as a browser on the app's page does: an unsafe
// request names the page's Origin and the account its view was read for. It
// keeps the answer for the site's checks, and fails the test on an error
// answer outside the app's envelope.
func (b *browser) send(t *testing.T, method, path string, body []byte, header http.Header) (answer, []byte) {
	t.Helper()
	var rd io.Reader = http.NoBody
	if body != nil {
		rd = bytes.NewReader(body)
	}
	req, err := http.NewRequestWithContext(t.Context(), method, b.site.public+path, rd)
	if err != nil {
		t.Fatal(err)
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if method != http.MethodGet {
		req.Header.Set("Origin", b.site.public)
		req.Header.Set("Sec-Fetch-Site", "same-origin")
		if b.hint != "" {
			req.Header.Set("Account-Expect", b.hint)
		}
	}
	maps.Copy(req.Header, header)
	keyed := req.Header.Get("Authorization") != ""
	if keyed {
		req.Header.Del("Account-Expect") // which a script does not send
	}
	resp, err := b.client.Do(req)
	if err != nil {
		t.Fatalf("%s %s: %v", method, path, err)
	}
	defer func() { _ = resp.Body.Close() }()
	got, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatalf("%s %s: %v", method, path, err)
	}
	if hint, sent := resp.Header["Account-Hint"]; sent && !keyed {
		b.hint = hint[0]
	}
	a := answer{Header: resp.Header, request: req, StatusCode: resp.StatusCode}
	b.site.keep(t, a, got)
	return a, got
}

// keep records an answer of the daemon's, and checks that an error answer is
// the app's envelope with a remediation.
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

// sessionCookie is the session cookie b holds, "" with none.
func (b *browser) sessionCookie(t *testing.T) string {
	t.Helper()
	u, err := url.Parse(b.site.public + "/")
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range b.client.Jar.Cookies(u) {
		if c.Name == "__Host-seadex_scout_session" {
			return c.Value
		}
	}
	return ""
}

// credentials is a sign-in's body.
func credentials(t *testing.T, user, password string) []byte {
	t.Helper()
	return mustJSON(t, map[string]string{"username": user, "password": password})
}

// setUp makes the owner in a new browser, which nobody at home is asked a
// code for, and returns it signed in.
func (s *authSite) setUp(t *testing.T) *browser {
	t.Helper()
	b := s.browser(t)
	resp, body := b.send(t, http.MethodPost, "/api/auth/setup/password", credentials(t, ownerName, ownerPassword), nil)
	resp, body = b.complete(t, resp, body)
	if resp.StatusCode != http.StatusOK || b.sessionCookie(t) == "" {
		t.Fatalf("setup = %d %s", resp.StatusCode, body)
	}
	return b
}

// signInWith signs b in as the owner with password and the owner's next
// authenticator code.
func (b *browser) signInWith(t *testing.T, password string) {
	t.Helper()
	resp, body := b.send(t, http.MethodPost, "/api/auth/login/password", credentials(t, ownerName, password), nil)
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
	code := func(path, code string) (answer, []byte) {
		return b.send(t, http.MethodPost, path, mustJSON(t, map[string]string{"ticket": ticket, "code": code}), nil)
	}
	switch out.Pending.Next {
	case account.NextSecondFactor:
		return code("/api/auth/login/code", b.site.nextCode(t))
	case account.NextEnrol:
		resp, begun := b.send(t, http.MethodPost, "/api/auth/pending/totp/begin", mustJSON(t, map[string]string{"ticket": ticket}), nil)
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("pending TOTP begin = %d %s", resp.StatusCode, begun)
		}
		u, err := url.Parse(decodeAs[struct {
			URI string `json:"uri"`
		}](t, "pending TOTP begin", begun).URI)
		if err != nil {
			t.Fatal(err)
		}
		s := b.site
		s.totpKey, s.totpStep = u.Query().Get("secret"), totp.Step(time.Now())-totp.Skew
		return code("/api/auth/pending/totp/finish", s.code(t, s.totpStep))
	default:
	}
	return resp, body
}

// nextCode is the owner's oldest unspent authenticator code still in the
// window. An enrolment spends the window's oldest step, so a test has two
// more codes per 30 s; once the window holds none, it waits for the next.
func (s *authSite) nextCode(t *testing.T) string {
	t.Helper()
	s.totpStep = max(s.totpStep+1, totp.Step(time.Now())-totp.Skew)
	for s.totpStep > totp.Step(time.Now())+totp.Skew {
		time.Sleep(time.Second)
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

// TestAuthFlows sets the owner up over HTTPS with the app's own certificate,
// signs them in again and takes a session through a restart.
func TestAuthFlows(t *testing.T) {
	site := startAuthSite(t, startUpstream(t))

	t.Run("the start says how the first person gets in", func(t *testing.T) {
		site.d.logs.wait(t, "the line on the first account", 1, func(r logRecord) bool {
			return r.level() == "INFO" && strings.HasPrefix(r.msg(), "nobody has an account yet") &&
				strings.Contains(r.msg(), "docker exec <container> /seadex-scout admin setup-token")
		})
	})
	owner := site.setUp(t)
	t.Run("a second setup is refused", func(t *testing.T) {
		resp, body := site.browser(t).send(t, http.MethodPost, "/api/auth/setup/password", credentials(t, "bob@example.com", ownerPassword), nil)
		if env := decodeAs[httpwire.Envelope](t, "second setup", body); env.Code != errcode.Code(access.CodeSetupComplete) {
			t.Errorf("a second setup = %d %s, want auth_setup_complete", resp.StatusCode, body)
		}
	})
	t.Run("signing in again takes the password and a code", func(t *testing.T) {
		b := site.browser(t)
		b.signInWith(t, ownerPassword)
		if got := b.me(t); got != http.StatusOK {
			t.Errorf("GET /api/auth/me = %d, want 200", got)
		}
	})
	t.Run("a wrong password is refused in the app's envelope", func(t *testing.T) {
		resp, body := site.browser(t).send(t, http.MethodPost, "/api/auth/login/password", credentials(t, ownerName, "not the made-up passphrase"), nil)
		if resp.StatusCode != http.StatusUnauthorized {
			t.Errorf("a wrong password = %d %s, want 401", resp.StatusCode, body)
		}
	})
	t.Run("a key over plain HTTP is refused, and everything else there leads to HTTPS", func(t *testing.T) {
		key := owner.mintKey(t, "plain", access.RightView)
		code, body := site.d.plainGet(t, "/api/library", bearer(key))
		if env := decodeAs[httpwire.Envelope](t, "a key over plain HTTP", body); code != http.StatusForbidden || env.Code != wire.CodeAuthHTTPSRequired {
			t.Errorf("a key over plain HTTP = %d %s, want 403 auth_https_required", code, body)
		}
		if code, _ := site.d.plainGet(t, "/", nil); code != http.StatusPermanentRedirect {
			t.Errorf("GET / over plain HTTP = %d, want 308", code)
		}
	})
	t.Run("the session counts after a restart", func(t *testing.T) {
		site.d.stop(t)
		site.d = startDaemonAt(t, site.env, site.d.addr)
		if got := owner.me(t); got != http.StatusOK {
			t.Errorf("GET /api/auth/me after a restart = %d, want 200", got)
		}
	})
	t.Run("no secret leaves", func(t *testing.T) {
		for name, secret := range map[string]string{"password": ownerPassword, "session": owner.sessionCookie(t)} {
			site.mu.Lock()
			out := site.d.logs.output()
			site.mu.Unlock()
			if strings.Contains(out, secret) {
				t.Errorf("the %s appears in the daemon's output", name)
			}
		}
	})
}
