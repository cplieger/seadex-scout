package server

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/cplieger/go/health/v2"
	"github.com/cplieger/seadex-scout/internal/store"
	"github.com/cplieger/seadex-scout/internal/store/storetest"
	"github.com/cplieger/seadex-scout/internal/wire"
)

var holdClasses = []store.Reason{store.ReasonUnreadable, store.ReasonFormat, store.ReasonUpdateFailed}

// holdServer is a server in the hold state for class, over people whose own
// file opened, which answers to the name nas.lan too.
func holdServer(t *testing.T, class store.Reason) (*Server, *credentials) {
	t.Helper()
	creds := newCredentials(t, storetest.Open(t))
	wrong := []health.Condition{{Code: string(class), ID: "seadex-scout", Level: health.LevelProblem, Since: readsT0}}
	s, _ := testServer(t, &Config{
		Hold: class, Hosts: []string{"nas.lan"}, People: creds.people, Deps: Deps{Health: failing(class)}, Version: "v3.0.0-test",
		Held: func(context.Context) (stored, access []health.Condition) { return wrong, nil },
	})
	return s, creds
}

// failing is a check of /healthz that gives class as its reason.
func failing(class store.Reason) []health.Check {
	return []health.Check{{Name: string(class), Reason: string(class) + ": made-up", Signal: health.SignalFunc(func() bool { return false })}}
}

func TestHoldAnswersEveryPageAndTheFeedWithOneText(t *testing.T) {
	for _, class := range holdClasses {
		t.Run(string(class), func(t *testing.T) {
			s, _ := holdServer(t, class)
			var text string
			for _, tc := range []struct {
				h            http.Handler
				host, target string
			}{
				{secure(t, s), "192.0.2.10:29300", "/"},
				{secure(t, s), "192.0.2.10:29300", "/library"},
				{secure(t, s), "nas.lan", "/library"},
				{secure(t, s), "nas.lan", "/nyaa/api?t=caps&apikey=k"},
				{plainPort(t, s), "192.0.2.10:29302", "/nyaa/api?t=caps&apikey=k"},
				{plainPort(t, s), "nas.lan", "/ab/api?t=caps&apikey=k"},
			} {
				w := serve(tc.h, http.MethodGet, tc.host, tc.target, nil)
				where := tc.host + tc.target
				if w.Code != http.StatusServiceUnavailable {
					t.Errorf("%s = %d %q, want 503", where, w.Code, w.Body)
				}
				for header, want := range map[string]string{"Content-Type": "text/plain; charset=utf-8", "Retry-After": "60"} {
					if got := w.Header().Get(header); got != want {
						t.Errorf("%s %s = %q, want %q", where, header, got, want)
					}
				}
				if !strings.Contains(w.Header().Get("Cache-Control"), "no-store") {
					t.Errorf("%s Cache-Control = %q, want no-store", where, w.Header().Get("Cache-Control"))
				}
				body := w.Body.String()
				if text == "" {
					text = body
				} else if body != text {
					t.Errorf("%s answers %q, want the same text as every other path, %q", where, body, text)
				}
			}
			for _, want := range []string{
				"Stop the container", "seadex-scout store restore <backup>", "seadex-scout store reset seadex-scout", string(class),
			} {
				if !strings.Contains(text, want) {
					t.Errorf("the hold text lacks %q:\n%s", want, text)
				}
			}
			for _, banned := range []string{"<html", "<!doctype", "{", ".db", "/data"} {
				if strings.Contains(text, banned) {
					t.Errorf("the hold text holds %q, which no fixed text carries:\n%s", banned, text)
				}
			}
		})
	}
}

func TestHoldTextNamesEachClassRemedy(t *testing.T) {
	for class, want := range map[store.Reason]string{
		store.ReasonUnreadable:   "Restore a backup or reset the store",
		store.ReasonFormat:       "Start the build of seadex-scout that wrote the file",
		store.ReasonUpdateFailed: "Free space in the data folder and restart",
	} {
		s, _ := holdServer(t, class)
		if body := serve(secure(t, s), http.MethodGet, "192.0.2.10:29300", "/", nil).Body.String(); !strings.Contains(body, want) {
			t.Errorf("%s: the hold text lacks %q:\n%s", class, want, body)
		}
	}
}

// TestHoldOfAWholeStoreNamesNoCommandThatReplacesIt: for a cause that somebody puts right outside of
// the store, the page and the calls say that, and neither how to restore nor how to reset.
func TestHoldOfAWholeStoreNamesNoCommandThatReplacesIt(t *testing.T) {
	for why, want := range map[string]string{store.WhyFull: "Make room", store.WhyNoAccess: "Give the files to the user", store.WhyReadOnly: "Mount it without :ro"} {
		t.Run(why, func(t *testing.T) {
			text, call := holdText(store.ReasonUnreadable, why), holdRefusal(store.ReasonUnreadable, why).Message
			for where, said := range map[string]string{"the page": text, "a call": call} {
				if !strings.Contains(said, want) || strings.Contains(said, "restore") || strings.Contains(said, "reset") {
					t.Errorf("%s says %q, want %q and nothing that replaces the store", where, said, want)
				}
			}
			if !strings.Contains(text, "store_unreadable, "+why) {
				t.Errorf("the page does not say why: %q", text)
			}
		})
	}
}

// TestHoldLetsPeopleSignIn: while the store of the checks cannot be opened,
// the sign-in answers as ever, and a call that needs the store says so with
// the command that helps, to those who may make it alone.
func TestHoldLetsPeopleSignIn(t *testing.T) {
	s, creds := holdServer(t, store.ReasonFormat)
	owner := creds.ownerCaller(t)
	ask := func(method, target string, as caller) *httptest.ResponseRecorder {
		r := httptest.NewRequest(method, target, nil)
		r.Host = "192.0.2.10:29300"
		if as != nil {
			as(r)
		}
		w := httptest.NewRecorder()
		secure(t, s).ServeHTTP(w, r)
		return w
	}
	for target, as := range map[string]caller{"/api/auth/state": nil, "/api/auth/me": owner, "/api/openapi.json": nil} {
		if w := ask(http.MethodGet, target, as); w.Code != http.StatusOK {
			t.Errorf("GET %s = %d %s, want 200", target, w.Code, w.Body)
		}
	}
	for _, row := range []struct{ method, target string }{
		{http.MethodGet, "/api/library"},
		{http.MethodGet, "/api/status/components/arr:sonarr"},
		{http.MethodGet, "/api/library/export?format=csv"},
		{http.MethodPost, "/api/store/verify"},
		{http.MethodPost, "/api/entries/1/ignore"},
	} {
		w := ask(row.method, row.target, owner)
		env := decodeEnvelope(t, w.Body)
		if w.Code != http.StatusServiceUnavailable || env.Code != wire.CodeStoreUnavailable || env.Reason != string(store.ReasonFormat) ||
			!strings.Contains(env.Message, "seadex-scout store check") {
			t.Errorf("%s %s = %d %s %s %q, want 503 store_unavailable naming the class and the command", row.method, row.target, w.Code, env.Code, env.Reason, env.Message)
		}
	}
	reader, _ := creds.bearer(t, time.Time{}, reading...)
	for who, as := range map[string]caller{"the owner": owner, "a key": reader} {
		for target, want := range map[string]string{
			"/api/status":                  `{"id":"store","kind":"store","state":"failing","reason":"store_format"}`,
			"/api/status/components/store": `"conditions":[{"code":"store_format","id":"seadex-scout","level":"problem","since":"2026-11-09T12:00:00Z"}]`,
		} {
			if w := ask(http.MethodGet, target, as); w.Code != http.StatusOK || !strings.Contains(w.Body.String(), want) {
				t.Errorf("%s of %s = %d %s, want 200 with %s", target, who, w.Code, w.Body, want)
			}
		}
	}
	if w := ask(http.MethodGet, "/api/library", nil); w.Code != http.StatusUnauthorized {
		t.Errorf("GET /api/library with no sign-in = %d, want 401", w.Code)
	}
	if w := ask(http.MethodPost, "/api/entries/1/ignore", reader); w.Code != http.StatusForbidden {
		t.Errorf("a key without the right = %d, want 403", w.Code)
	}
}

// TestHoldKeepsTheHostCheck: in the hold state an unlisted name is refused as
// ever, by the feed in its own error.
func TestHoldKeepsTheHostCheck(t *testing.T) {
	s, _ := holdServer(t, store.ReasonUnreadable)
	for _, h := range []http.Handler{secure(t, s), plainPort(t, s)} {
		w := serve(h, http.MethodGet, "rebind.example", "/nyaa/api?t=caps&apikey=k", nil)
		if w.Code != http.StatusOK || w.Body.String() != torznabError(900, feedRefusal(wire.CodeHostNotAllowed)) {
			t.Errorf("the feed by an unlisted name = %d %q, want 200 with its host refusal", w.Code, w.Body)
		}
	}
	for _, target := range []string{"/", "/library", "/api/library"} {
		w := serve(secure(t, s), http.MethodGet, "rebind.example", target, nil)
		if env := decodeEnvelope(t, w.Body); w.Code != http.StatusForbidden || env.Code != wire.CodeHostNotAllowed || !strings.Contains(env.Remediation, wire.AllowedHostsVar) {
			t.Errorf("GET %s by an unlisted name = %d %s %q, want 403 naming %s", target, w.Code, env.Code, env.Remediation, wire.AllowedHostsVar)
		}
	}
}
