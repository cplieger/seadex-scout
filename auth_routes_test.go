package main

import (
	"crypto/tls"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"strings"
	"testing"
	"time"

	"github.com/cplieger/access"
	"github.com/cplieger/access/accesshttp"
	"github.com/cplieger/go/errcode"
	"github.com/cplieger/go/httpwire"
	"github.com/cplieger/seadex-scout/internal/accounts/authmount"
	"github.com/cplieger/seadex-scout/internal/wire"
	"github.com/cplieger/seadex-scout/internal/wirespec"
)

// authDescriptors are access's descriptors at the pinned tag, split by how
// the mount table lists them.
func authDescriptors(t *testing.T) (mounted, unmounted []accesshttp.Descriptor) {
	t.Helper()
	for _, d := range accesshttp.Descriptors(wirespec.AuthDescriptorConfig()) {
		switch authmount.Of(d.Name) {
		case authmount.Mounted:
			mounted = append(mounted, d)
		case authmount.NotMounted:
			unmounted = append(unmounted, d)
		default:
			t.Fatalf("the mount table does not list %s", d.Name)
		}
	}
	return mounted, unmounted
}

// serveDaemon sends r through the composed daemon's whole listener.
func (p *passHarness) serveDaemon(r *http.Request) *httptest.ResponseRecorder {
	w := httptest.NewRecorder()
	p.c.server.Handler().ServeHTTP(w, r)
	return w
}

func envelopeOf(w *httptest.ResponseRecorder) httpwire.Envelope {
	var env httpwire.Envelope
	_ = json.Unmarshal(w.Body.Bytes(), &env)
	return env
}

// TestAuthRoutesThroughTheDaemon sends each of access's routes through the
// composed daemon's listener over TLS with no credential: a mounted route is
// answered by access, a session route with its own 401, and an unmounted
// one is the mux's 404.
func TestAuthRoutesThroughTheDaemon(t *testing.T) {
	p := newPassHarness(t, newUpstreamFakes(t), harnessOptions{})
	mounted, unmounted := authDescriptors(t)
	for _, d := range mounted {
		t.Run(d.Name, func(t *testing.T) {
			r := httptest.NewRequest(d.Method, "https://192.0.2.10:9118"+pathField.ReplaceAllString(d.Path, "1"), nil)
			r.Header.Set("Sec-Fetch-Site", "same-origin")
			w := p.serveDaemon(r)
			env := envelopeOf(w)
			if w.Code == http.StatusNotFound && env.Code == wire.CodeNotFound {
				t.Fatalf("%s %s is not mounted: %s", d.Method, d.Path, w.Body)
			}
			if d.Class == accesshttp.ClassPublic {
				return
			}
			if w.Code != http.StatusUnauthorized || env.Code != wire.CodeAuthRequired || w.Header().Get("WWW-Authenticate") == "" {
				t.Errorf("= %d %s, WWW-Authenticate %q; want access's 401 auth_required", w.Code, w.Body, w.Header().Get("WWW-Authenticate"))
			}
		})
	}
	for _, d := range unmounted {
		t.Run(d.Name+" is not mounted", func(t *testing.T) {
			w := p.serveDaemon(httptest.NewRequest(d.Method, "http://192.0.2.10:9118"+pathField.ReplaceAllString(d.Path, "1"), nil))
			if env := envelopeOf(w); w.Code != http.StatusNotFound || env.Code != wire.CodeNotFound {
				t.Errorf("%s %s = %d %s, want 404 not_found", d.Method, d.Path, w.Code, w.Body)
			}
		})
	}
	t.Run("the user list answers 404", func(t *testing.T) {
		w := p.serveDaemon(httptest.NewRequest(http.MethodGet, "http://192.0.2.10:9118/api/v1/auth/users", nil))
		if env := envelopeOf(w); w.Code != http.StatusNotFound || env.Code != wire.CodeNotFound {
			t.Errorf("GET /api/v1/auth/users = %d %s, want 404 not_found", w.Code, w.Body)
		}
	})
}

// TestPassiveAuthRoutes sends each mounted passive route that
// authenticates, then a session route that is not passive, on a session
// last active two minutes ago, past the activity throttle: only the second
// moves its stored activity.
func TestPassiveAuthRoutes(t *testing.T) {
	p := newPassHarness(t, newUpstreamFakes(t), harnessOptions{})
	at := time.Now().Add(-2 * time.Minute).Truncate(time.Second)
	cred := p.ownerSession(t, at)
	activity := func(t *testing.T) time.Time {
		t.Helper()
		s, found, err := p.c.accounts.SessionByHash(t.Context(), cred.hash)
		if err != nil || !found {
			t.Fatalf("SessionByHash = found %v, %v", found, err)
		}
		return s.LastActivity
	}
	send := func(t *testing.T, method, path string) {
		t.Helper()
		r := httptest.NewRequest(method, "https://192.0.2.10:9118"+path, nil)
		cred.apply(p, r)
		if w := p.serveDaemon(r); w.Code != http.StatusOK {
			t.Fatalf("%s %s = %d %s", method, path, w.Code, w.Body)
		}
	}
	mounted, _ := authDescriptors(t)
	passive := 0
	for _, d := range mounted {
		if !d.Passive || d.Class == accesshttp.ClassPublic {
			continue
		}
		passive++
		t.Run(d.Name+" leaves the activity", func(t *testing.T) {
			send(t, d.Method, d.Path)
			if got := activity(t); !got.Equal(at) {
				t.Errorf("LastActivity = %v after %s, want %v", got, d.Name, at)
			}
		})
	}
	if passive == 0 {
		t.Fatal("no mounted route is passive")
	}
	t.Run("a route that is not passive moves it", func(t *testing.T) {
		send(t, http.MethodGet, authmount.Prefix+"/passkeys")
		if got := activity(t); !got.After(at) {
			t.Errorf("LastActivity = %v after GET /api/v1/auth/passkeys, want after %v", got, at)
		}
	})
}

// TestSignInNeedsHTTPS signs the owner in over TLS, behind a listed proxy
// saying https, and in each way that reads plain: a listed proxy over TLS
// saying http, a listed proxy saying nothing, an unlisted peer saying https
// and plain HTTP. Only the first two sign in, with the __Host- cookie once
// the owner's authenticator code completes the step; the rest answer 403
// auth_https_required and set no cookie, while GET /api/v1/auth/state answers
// every one of them.
func TestSignInNeedsHTTPS(t *testing.T) {
	p := newPassHarness(t, newUpstreamFakes(t), harnessOptions{trustedProxies: []netip.Prefix{netip.MustParsePrefix("192.0.2.1/32")}})
	p.owner(t)
	body := `{"username":"owner","password":"` + harnessOwnerPassword + `"}`
	for _, tc := range []struct {
		prepare func(*http.Request)
		name    string
		secure  bool
	}{
		{name: "over TLS", prepare: func(r *http.Request) {
			r.RemoteAddr = "198.51.100.8:1234"
			r.TLS = &tls.ConnectionState{}
		}, secure: true},
		{name: "behind a listed TLS proxy", prepare: func(r *http.Request) { r.Header.Set("X-Forwarded-Proto", "https") }, secure: true},
		{name: "behind a listed proxy over TLS saying http", prepare: func(r *http.Request) {
			r.TLS = &tls.ConnectionState{}
			r.Header.Set("X-Forwarded-Proto", "http")
		}},
		{name: "behind a listed proxy saying nothing", prepare: func(*http.Request) {}},
		{name: "from an unlisted peer saying https", prepare: func(r *http.Request) {
			r.RemoteAddr = "198.51.100.7:1234"
			r.Header.Set("X-Forwarded-Proto", "https")
		}},
		{name: "over plain HTTP", prepare: func(r *http.Request) { r.RemoteAddr = "198.51.100.8:1234" }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			state := httptest.NewRequest(http.MethodGet, "http://192.0.2.10:9118/api/v1/auth/state", http.NoBody)
			tc.prepare(state)
			if w := p.serveDaemon(state); w.Code != http.StatusOK {
				t.Errorf("GET /api/v1/auth/state = %d %s", w.Code, w.Body)
			}
			post := func(path, body string) *httptest.ResponseRecorder {
				r := httptest.NewRequest(http.MethodPost, "http://192.0.2.10:9118"+path, strings.NewReader(body))
				r.Header.Set("Content-Type", "application/json")
				r.Header.Set("Sec-Fetch-Site", "same-origin")
				tc.prepare(r)
				return p.serveDaemon(r)
			}
			w := post("/api/v1/auth/login/password", body)
			var step struct {
				Pending *struct {
					Ticket string `json:"ticket"`
				} `json:"pending"`
			}
			if w.Code == http.StatusOK && json.Unmarshal(w.Body.Bytes(), &step) == nil && step.Pending != nil {
				w = post("/api/v1/auth/login/code", `{"ticket":"`+step.Pending.Ticket+`","code":"`+p.nextCode(t)+`"}`)
			}
			var got *http.Cookie
			for _, c := range w.Result().Cookies() {
				if strings.HasSuffix(c.Name, "ssc_session") {
					got = c
				}
			}
			if !tc.secure {
				if w.Code != http.StatusForbidden || !strings.Contains(w.Body.String(), `"auth_https_required"`) || got != nil {
					t.Errorf("sign-in = %d %s, cookie %+v; want 403 auth_https_required and no cookie", w.Code, w.Body, got)
				}
				return
			}
			if w.Code != http.StatusOK {
				t.Fatalf("sign-in = %d %s", w.Code, w.Body)
			}
			if got == nil || got.Name != "__Host-ssc_session" || !got.Secure || !got.HttpOnly || got.Path != "/" || got.Domain != "" {
				t.Errorf("session cookie = %+v, want __Host-ssc_session, Secure, HttpOnly, Path=/, no Domain", got)
			}
		})
	}
}

// TestAuthCrossOriginRefused sends each mounted unsafe route a cross-site
// request, through the daemon's chain and to access's own handler alone:
// both answer 403 auth_cross_origin in the app's envelope, uncached.
func TestAuthCrossOriginRefused(t *testing.T) {
	p := newPassHarness(t, newUpstreamFakes(t), harnessOptions{})
	routes := map[string]http.Handler{}
	for _, r := range p.c.auth.Routes() {
		routes[r.Name] = r.Handler
	}
	mounted, _ := authDescriptors(t)
	unsafe := 0
	for _, d := range mounted {
		if d.Method == http.MethodGet {
			continue
		}
		unsafe++
		for _, arm := range []struct {
			serve func(*http.Request) *httptest.ResponseRecorder
			name  string
		}{
			{name: "through the chain", serve: p.serveDaemon},
			{name: "at access's handler", serve: func(r *http.Request) *httptest.ResponseRecorder {
				w := httptest.NewRecorder()
				routes[d.Name].ServeHTTP(w, r)
				return w
			}},
		} {
			t.Run(d.Name+" "+arm.name, func(t *testing.T) {
				r := httptest.NewRequest(d.Method, "http://192.0.2.10:9118"+pathField.ReplaceAllString(d.Path, "1"), strings.NewReader("{}"))
				r.Header.Set("Content-Type", "application/json")
				r.Header.Set("Sec-Fetch-Site", "cross-site")
				w := arm.serve(r)
				env := envelopeOf(w)
				if w.Code != http.StatusForbidden || env.Code != errcode.Code(access.CodeCrossOrigin) || env.Remediation == "" {
					t.Errorf("= %d %s, want 403 auth_cross_origin in the app's envelope", w.Code, w.Body)
				}
				if got := w.Header().Get("Cache-Control"); got != "no-store" {
					t.Errorf("Cache-Control = %q, want no-store", got)
				}
			})
		}
	}
	if unsafe == 0 {
		t.Fatal("no mounted route is unsafe")
	}
}
