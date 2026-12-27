package server

import (
	"bytes"
	"log/slog"
	"net/http"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/cplieger/access"
	"github.com/cplieger/access/accesshttp"
	"github.com/cplieger/seadex-scout/internal/accounts/authmount"
	"github.com/cplieger/seadex-scout/internal/wire"
	"github.com/cplieger/seadex-scout/internal/wirespec"
)

const routeHeader = "X-Fixture-Route"

var pathField = regexp.MustCompile(`\{[^}]+\}`)

// fixtureAuthTree is access's descriptors at the pinned tag, each served by
// a handler that names its route, with errs as the error writer.
func fixtureAuthTree(errs access.ErrorWriter) *AuthTree {
	ds := accesshttp.Descriptors(wirespec.AuthDescriptorConfig())
	t := &AuthTree{Errors: errs}
	for i := range ds {
		name := ds[i].Name
		t.Routes = append(t.Routes, accesshttp.Route{Descriptor: ds[i], Handler: http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set(routeHeader, name)
			w.WriteHeader(http.StatusNoContent)
		})})
	}
	return t
}

// target is p with every path field filled.
func target(p string) string { return pathField.ReplaceAllString(p, "1") }

func TestMountAuth(t *testing.T) {
	tree := fixtureAuthTree(AuthErrorWriter(slog.New(slog.DiscardHandler)))
	s, _ := testServer(t, &Config{Auth: tree})
	var mounted, unmounted []accesshttp.Route
	for _, r := range tree.Routes {
		switch authmount.Of(r.Name) {
		case authmount.Mounted:
			mounted = append(mounted, r)
		case authmount.NotMounted:
			unmounted = append(unmounted, r)
		case authmount.Unlisted:
		}
	}
	if len(mounted) != 47 || len(unmounted) != 26 {
		t.Fatalf("access lists %d mounted and %d unmounted routes, want 47 and 26", len(mounted), len(unmounted))
	}

	t.Run("each mounted route reaches its own handler with no app gate", func(t *testing.T) {
		for _, r := range mounted {
			w := serve(s.Handler(), r.Method, "192.0.2.10:9118", target(r.Path), nil)
			if got := w.Header().Get(routeHeader); got != r.Name {
				t.Errorf("%s %s reached %q (%d %s), want %s", r.Method, r.Path, got, w.Code, w.Body, r.Name)
			}
		}
	})
	t.Run("an unmounted route answers 404", func(t *testing.T) {
		for _, r := range unmounted {
			w := serve(s.Handler(), r.Method, "192.0.2.10:9118", target(r.Path), nil)
			env := decodeEnvelope(t, w.Body)
			if w.Code != http.StatusNotFound || env.Code != wire.CodeNotFound || w.Header().Get(routeHeader) != "" {
				t.Errorf("%s (%s %s) = %d %s, want 404 not_found", r.Name, r.Method, r.Path, w.Code, env.Code)
			}
		}
	})
	for _, path := range []string{"/invite", "/recover", "/api/v1/auth/users"} {
		t.Run(strings.ReplaceAll(path, "/", "_")+" answers 404", func(t *testing.T) {
			w := serve(s.Handler(), http.MethodGet, "192.0.2.10:9118", path, nil)
			if env := decodeEnvelope(t, w.Body); w.Code != http.StatusNotFound || env.Code != wire.CodeNotFound {
				t.Errorf("GET %s = %d %s, want 404 not_found", path, w.Code, env.Code)
			}
		})
	}
}

func TestMountAuthRefusesEveryCase(t *testing.T) {
	tree := fixtureAuthTree(AuthErrorWriter(slog.New(slog.DiscardHandler)))
	tree.Routes = slices.DeleteFunc(tree.Routes, func(r accesshttp.Route) bool { return r.Name == "authMe" })
	tree.Routes = append(tree.Routes, accesshttp.Route{
		Name: "authLater", Method: http.MethodGet, Path: "/api/v1/auth/later", Handler: http.NotFoundHandler(),
	})
	var buf bytes.Buffer
	_, err := New(&Config{Log: slog.New(slog.NewTextHandler(&buf, nil)), Auth: tree, Deps: Deps{}})
	if err == nil {
		t.Fatal("New mounted a route set the table does not match")
	}
	for _, name := range []string{"authMe", "authLater"} {
		if !strings.Contains(err.Error(), name) {
			t.Errorf("the refusal %q does not name %s", err, name)
		}
	}
	if !strings.Contains(buf.String(), "level=ERROR") {
		t.Errorf("the refusal was not logged at ERROR: %s", buf.String())
	}
}

func TestNoAuthTreeAnswersUnavailable(t *testing.T) {
	s, _ := testServer(t, &Config{})
	for _, target := range []string{"/api/v1/auth/me", "/api/v1/auth/state"} {
		w := serve(s.Handler(), http.MethodGet, "192.0.2.10:9118", target, nil)
		env := decodeEnvelope(t, w.Body)
		if w.Code != http.StatusServiceUnavailable || env.Code != wire.CodeAuthUnavailable || w.Header().Get("Retry-After") == "" {
			t.Errorf("GET %s = %d %s, Retry-After %q; want 503 auth_unavailable with a Retry-After", target, w.Code, env.Code, w.Header().Get("Retry-After"))
		}
	}
}

func TestAuthTreeIgnoresAnIdempotencyKey(t *testing.T) {
	tree := fixtureAuthTree(AuthErrorWriter(slog.New(slog.DiscardHandler)))
	s, _ := testServer(t, &Config{Auth: tree})
	key := http.Header{"Idempotency-Key": {"k-1"}}
	for _, r := range tree.Routes {
		if authmount.Of(r.Name) != authmount.Mounted {
			continue
		}
		if w := serve(s.Handler(), r.Method, "192.0.2.10:9118", target(r.Path), key); w.Header().Get(routeHeader) != r.Name {
			t.Errorf("%s %s with an Idempotency-Key = %d %s, want it to reach %s", r.Method, r.Path, w.Code, w.Body, r.Name)
		}
	}
}
