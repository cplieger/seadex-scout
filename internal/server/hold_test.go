package server

import (
	"net/http"
	"strings"
	"testing"

	"github.com/cplieger/seadex-scout/internal/healthmark"
	"github.com/cplieger/seadex-scout/internal/store"
	"github.com/cplieger/seadex-scout/internal/wire"
)

var holdClasses = []store.Reason{store.ReasonUnreadable, store.ReasonFormat, store.ReasonUpdateFailed}

// holdServer is a server in the hold state for class, admitting allowed
// beside the host check's built-in arms.
func holdServer(t *testing.T, class store.Reason, allowed ...string) *Server {
	t.Helper()
	marks := healthmark.New()
	marks.SetStoreUnavailable(healthmark.OpenClass(class))
	marks.Ready()
	s, _ := hostsServer(t, &Config{Hold: class, Deps: Deps{Health: marks.Checks()}}, HostsConfig{Allowed: allowed})
	return s
}

func TestHoldAnswersEveryPathWithOneText(t *testing.T) {
	for _, class := range holdClasses {
		t.Run(string(class), func(t *testing.T) {
			s := holdServer(t, class, "nas.lan")
			h := s.Handler()
			var text string
			for _, tc := range []struct{ method, host, target string }{
				{http.MethodGet, "192.0.2.10:9118", "/"},
				{http.MethodGet, "192.0.2.10:9118", "/library"},
				{http.MethodGet, "192.0.2.10:9118", "/api/library"},
				{http.MethodPost, "192.0.2.10:9118", "/api/passes"},
				{http.MethodGet, "192.0.2.10:9118", "/api?t=caps"},
				{http.MethodGet, "nas.lan", "/library"},
				{http.MethodGet, "192.0.2.10:9118", "/nyaa/api?t=caps&apikey=k"},
				{http.MethodGet, "nas.lan", "/nyaa/api?t=caps&apikey=k"},
			} {
				w := serve(h, tc.method, tc.host, tc.target, nil)
				where := tc.method + " " + tc.host + tc.target
				if w.Code != http.StatusServiceUnavailable {
					t.Errorf("%s = %d, want 503", where, w.Code)
				}
				for header, want := range map[string]string{
					"Content-Type": "text/plain; charset=utf-8", "Cache-Control": "no-store", "Retry-After": "60",
				} {
					if got := w.Header().Get(header); got != want {
						t.Errorf("%s %s = %q, want %q", where, header, got, want)
					}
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
			for _, banned := range []string{"<html", "<!doctype", "{", ".db", "/config/"} {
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
		store.ReasonUpdateFailed: "Free space on /config and restart",
	} {
		s := holdServer(t, class)
		if body := serve(s.Handler(), http.MethodGet, "192.0.2.10:9118", "/", nil).Body.String(); !strings.Contains(body, want) {
			t.Errorf("%s: the hold text lacks %q:\n%s", class, want, body)
		}
	}
}

// TestHoldKeepsTheFeedHostCheck: in the hold state the Torznab tree still
// refuses an unlisted name with its own error, naming no settings page,
// and answers a listed one with the hold text.
func TestHoldKeepsTheFeedHostCheck(t *testing.T) {
	s := holdServer(t, store.ReasonUnreadable, "nas.lan")
	w := serve(s.Handler(), http.MethodGet, "rebind.example", "/nyaa/api?t=caps&apikey=k", nil)
	if w.Code != http.StatusOK || w.Body.String() != torznabError(900, feedHostNotAllowedMessage) {
		t.Errorf("GET /nyaa/api with Host rebind.example in the hold state = %d %q, want 200 with the feed's host refusal", w.Code, w.Body)
	}
	if w := serve(s.Handler(), http.MethodGet, "nas.lan", "/nyaa/api?t=caps&apikey=k", nil); w.Code != http.StatusServiceUnavailable {
		t.Errorf("GET /nyaa/api with Host nas.lan in the hold state = %d, want the hold's 503", w.Code)
	}
}

func TestHoldKeepsTheUIHostCheck(t *testing.T) {
	s := holdServer(t, store.ReasonUnreadable, "nas.lan")
	for _, target := range []string{"/", "/library", "/api/library"} {
		w := serve(s.Handler(), http.MethodGet, "rebind.example", target, nil)
		env := decodeEnvelope(t, w.Body)
		if w.Code != http.StatusForbidden || env.Code != wire.CodeHostNotAllowed || env.Message != holdHostNotAllowedMessage {
			t.Errorf("GET %s with Host rebind.example = %d %s %q, want 403 host_not_allowed with the hold refusal", target, w.Code, env.Code, env.Message)
		}
		if !strings.Contains(env.Message, "IP address") || !strings.Contains(env.Message, wire.AllowedHostsVar) || strings.Contains(env.Message, "Settings") {
			t.Errorf("the hold refusal %q, want it to name the IP address and %s and no settings remedy", env.Message, wire.AllowedHostsVar)
		}
	}
}
