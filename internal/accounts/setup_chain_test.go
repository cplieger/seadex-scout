package accounts_test

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"strings"
	"testing"
	"time"

	"github.com/cplieger/access"
	"github.com/cplieger/access/account"
	"github.com/cplieger/access/totp"
	"github.com/cplieger/seadex-scout/internal/accounts"
	"github.com/cplieger/seadex-scout/internal/server"
	"github.com/cplieger/seadex-scout/internal/settings"
)

// listedProxy is the one trusted proxy, and listedHost the one name
// SEADEX_SCOUT_ALLOWED_HOSTS admits, in every chain.
var listedProxy = netip.MustParsePrefix("172.20.0.5/32")

const listedHost = "scout.lan"

// chain is a composition behind the UI listener's whole chain: host check,
// client-address middleware, cross-origin protection and the mounted routes.
type chain struct {
	c   *composition
	srv *server.Server
}

// newChain composes behind the chain, with listedHost admitted and
// listedProxy trusted.
func newChain(t *testing.T) *chain {
	t.Helper()
	hosts := server.NewHosts(server.HostsConfig{Allowed: []string{listedHost}})
	ch := &chain{}
	ch.c = composeWith(t, settings.DefaultOf[settings.Security](), composeConfig{
		deps: func(d *accounts.Deps) {
			d.ClientFrom = server.ClientFrom
			d.Trusted = []netip.Prefix{listedProxy}
			d.Errors = server.AuthErrorWriter(d.Logger)
		},
	})
	srv, err := server.New(&server.Config{
		Log:            ch.c.deps.Logger,
		Auth:           &server.AuthTree{Errors: ch.c.deps.Errors, Routes: ch.c.auth.Routes()},
		Hosts:          hosts,
		TrustedProxies: []netip.Prefix{listedProxy},
	})
	if err != nil {
		t.Fatalf("server.New: %v", err)
	}
	ch.srv = srv
	return ch
}

// setup is POST /api/v1/auth/setup/password over TLS from remote naming host,
// its enrolment finished once it answers one,
// with token when it is not empty and each header as "Name: value".
func (ch *chain) setup(t *testing.T, remote, host, token string, header ...string) (int, string) {
	t.Helper()
	w := ch.enrol(t, ch.post(t, true, remote, host, token, header...), true, remote, host, header...)
	return w.Code, errorCode(w)
}

// post is the setup request, over TLS when secure.
func (ch *chain) post(t *testing.T, secure bool, remote, host, token string, header ...string) *httptest.ResponseRecorder {
	t.Helper()
	return ch.send(t, secure, "/api/v1/auth/setup/password", map[string]string{"token": token, "username": "owner", "password": ownerPassword}, remote, host, header...)
}

// enrol finishes the pending enrolment setup answered by binding an
// authenticator app through the routes, from the same client and
// transport, and answers the finish; any other answer comes back as it is.
func (ch *chain) enrol(t *testing.T, setup *httptest.ResponseRecorder, secure bool, remote, host string, header ...string) *httptest.ResponseRecorder {
	t.Helper()
	var out struct {
		Pending *struct {
			Ticket string `json:"ticket"`
		} `json:"pending"`
	}
	if setup.Code != http.StatusOK || json.Unmarshal(setup.Body.Bytes(), &out) != nil || out.Pending == nil {
		return setup
	}
	begin := ch.send(t, secure, "/api/v1/auth/pending/totp/begin", map[string]string{"ticket": out.Pending.Ticket}, remote, host, header...)
	var key struct {
		Text string `json:"text"`
	}
	if err := json.Unmarshal(begin.Body.Bytes(), &key); err != nil || begin.Code != http.StatusOK {
		t.Fatalf("pending TOTP begin: %d %s", begin.Code, begin.Body)
	}
	code := totpCode(t, access.NewSecret(key.Text), totp.Step(time.Now()))
	return ch.send(t, secure, "/api/v1/auth/pending/totp/finish", map[string]string{"ticket": out.Pending.Ticket, "code": code}, remote, host, header...)
}

// send posts body as JSON to path from remote naming host, over TLS when
// secure.
func (ch *chain) send(t *testing.T, secure bool, path string, body map[string]string, remote, host string, header ...string) *httptest.ResponseRecorder {
	t.Helper()
	raw, err := json.Marshal(body)
	if err != nil {
		t.Fatal(err)
	}
	r := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "https://"+host+path, strings.NewReader(string(raw)))
	r.RemoteAddr, r.Host = remote, host
	if !secure {
		r.TLS = nil
	}
	r.Header.Set("Content-Type", "application/json")
	r.Header.Set("Sec-Fetch-Site", "same-origin")
	for _, h := range header {
		name, value, _ := strings.Cut(h, ": ")
		r.Header.Set(name, value)
	}
	w := httptest.NewRecorder()
	ch.srv.Handler().ServeHTTP(w, r)
	return w
}

// errorCode is an error envelope's code; empty for any other body.
func errorCode(w *httptest.ResponseRecorder) string {
	var env struct {
		Code string `json:"code"`
	}
	_ = json.Unmarshal(w.Body.Bytes(), &env)
	return env.Code
}

// setupRequired is GET /api/v1/auth/state's setup_required, asked from
// loopback.
func (ch *chain) setupRequired(t *testing.T) bool {
	t.Helper()
	r := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/api/v1/auth/state", nil)
	r.RemoteAddr, r.Host = "127.0.0.1:50000", "127.0.0.1:9118"
	w := httptest.NewRecorder()
	ch.srv.Handler().ServeHTTP(w, r)
	var st struct {
		SetupRequired *bool `json:"setup_required"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &st); err != nil || st.SetupRequired == nil {
		t.Fatalf("GET /api/v1/auth/state = %d %s", w.Code, w.Body)
	}
	return *st.SetupRequired
}

// relayedHost is the Host an internet client relayed over IPv6 by
// docker-proxy sends.
const relayedHost = "[2001:db8::10]:9118"

// TestEverySetupNeedsToken pins that no address sets up without the token:
// a direct loopback or LAN peer, a client the listed proxy forwards and the
// docker-proxy gateway are all asked for it.
func TestEverySetupNeedsToken(t *testing.T) {
	for name, tc := range map[string]struct {
		remote, host string
		header       []string
	}{
		"a direct loopback peer naming an IP literal":  {remote: "127.0.0.1:50000", host: "127.0.0.1:9118"},
		"a direct IPv6 loopback peer naming localhost": {remote: "[::1]:50000", host: "localhost:9118"},
		"a direct LAN peer naming the listed host":     {remote: "192.168.1.50:50000", host: listedHost + ":9118"},
		"a LAN client the listed proxy forwards": {
			remote: "172.20.0.5:50000", host: listedHost + ":9118",
			header: []string{"X-Forwarded-For: 192.168.1.50", "X-Forwarded-Proto: https"},
		},
		"the docker-proxy gateway": {remote: "172.17.0.1:40000", host: relayedHost},
	} {
		t.Run(name, func(t *testing.T) {
			ch := newChain(t)
			if st, code := ch.setup(t, tc.remote, tc.host, "", tc.header...); st != http.StatusUnauthorized || code != "auth_setup_token_required" {
				t.Errorf("no token: %d %s, want 401 auth_setup_token_required", st, code)
			}
			if !ch.setupRequired(t) {
				t.Fatal("an account exists after the token-free setup")
			}
			if _, code := ch.setup(t, tc.remote, tc.host, strings.Repeat("0", 64), tc.header...); code != "auth_token_invalid" {
				t.Errorf("a wrong token: %s, want auth_token_invalid", code)
			}
			token := readToken(t, ch.c.setupPath)
			if st, code := ch.setup(t, tc.remote, tc.host, token, tc.header...); st != http.StatusOK {
				t.Fatalf("the file's token: %d %s, want 200", st, code)
			}
			if ch.setupRequired(t) {
				t.Error("setup still required after the file's token")
			}
			if _, code := ch.setup(t, tc.remote, tc.host, token, tc.header...); code != "auth_setup_complete" {
				t.Errorf("the spent token again: %s, want auth_setup_complete", code)
			}
		})
	}
	t.Run("a local client naming another host", func(t *testing.T) {
		ch := newChain(t)
		if st, code := ch.setup(t, "127.0.0.1:50000", "evil.example", ""); st != http.StatusForbidden || code != "host_not_allowed" {
			t.Errorf("through the chain: %d %s, want the host check's 403 host_not_allowed", st, code)
		}
		loop := netip.MustParseAddr("127.0.0.1")
		_, err := ch.c.auth.Service().SetupWithPassword(t.Context(), account.Client{Host: "evil.example", Peer: loop, Via: access.ViaDirect, Secure: true},
			account.SetupPassword{Username: "owner", Password: access.NewSecret(ownerPassword)})
		if !errors.Is(err, account.ErrSetupTokenRequired) {
			t.Errorf("the setup rule on its own: %v, want ErrSetupTokenRequired", err)
		}
		if !ch.setupRequired(t) {
			t.Error("an account exists after the refused setups")
		}
	})
}

// TestSetupNeedsHTTPS pins the cookie posture through the chain: setup and
// its cookie cross HTTPS only, as the client's own scheme reads it.
func TestSetupNeedsHTTPS(t *testing.T) {
	for name, tc := range map[string]struct {
		remote string
		header []string
	}{
		"a plain direct request":                 {remote: "127.0.0.1:50000"},
		"an unlisted peer forwarding https":      {remote: "172.17.0.9:50000", header: []string{"X-Forwarded-For: 192.168.1.20", "X-Forwarded-Proto: https"}},
		"the listed proxy sending no proto":      {remote: "172.20.0.5:50000", header: []string{"X-Forwarded-For: 192.168.1.20"}},
		"the listed proxy forwarding plain http": {remote: "172.20.0.5:50000", header: []string{"X-Forwarded-For: 192.168.1.20", "X-Forwarded-Proto: http"}},
	} {
		t.Run(name, func(t *testing.T) {
			ch := newChain(t)
			w := ch.post(t, false, tc.remote, "127.0.0.1:9118", readToken(t, ch.c.setupPath), tc.header...)
			if w.Code != http.StatusForbidden || errorCode(w) != "auth_https_required" {
				t.Errorf("setup: %d %s, want 403 auth_https_required", w.Code, errorCode(w))
			}
			if c := w.Result().Cookies(); len(c) != 0 {
				t.Errorf("setup set cookies %v", c)
			}
			if !ch.setupRequired(t) {
				t.Error("an account exists after the plain setup")
			}
		})
	}
	t.Run("the listed proxy forwarding https", func(t *testing.T) {
		ch := newChain(t)
		header := []string{"X-Forwarded-For: 192.168.1.20", "X-Forwarded-Proto: https"}
		w := ch.post(t, false, "172.20.0.5:50000", "127.0.0.1:9118", readToken(t, ch.c.setupPath), header...)
		if w.Code != http.StatusOK {
			t.Fatalf("setup: %d %s, want 200", w.Code, errorCode(w))
		}
		w = ch.enrol(t, w, false, "172.20.0.5:50000", "127.0.0.1:9118", header...)
		if w.Code != http.StatusOK {
			t.Fatalf("setup: %d %s, want 200", w.Code, errorCode(w))
		}
		var session *http.Cookie
		for _, c := range w.Result().Cookies() {
			if c.Name == "__Host-ssc_session" {
				session = c
			}
		}
		if session == nil || !session.Secure || session.Path != "/" || session.Domain != "" {
			t.Errorf("session cookie %+v, want __Host-ssc_session, Secure, Path=/, no Domain", session)
		}
	})
}
