package server

import (
	"bytes"
	"errors"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/cplieger/access"
	"github.com/cplieger/go/errcode"
	"github.com/cplieger/seadex-scout/internal/wire"
	"github.com/cplieger/seadex-scout/internal/wirespec"
)

// serveAuthError answers e through AuthErrorWriter on a mux holding pattern,
// as a mounted access route reaches it, and returns the answer and the log.
func serveAuthError(t *testing.T, pattern, target string, e access.Error) (*httptest.ResponseRecorder, string) {
	t.Helper()
	var logs bytes.Buffer
	write := AuthErrorWriter(slog.New(slog.NewTextHandler(&logs, &slog.HandlerOptions{Level: slog.LevelDebug})))
	mux := http.NewServeMux()
	mux.HandleFunc(pattern, func(w http.ResponseWriter, r *http.Request) { write(w, r, e) })
	method, _, _ := strings.Cut(pattern, " ")
	w := httptest.NewRecorder()
	mux.ServeHTTP(w, httptest.NewRequest(method, target, nil))
	return w, logs.String()
}

func TestAuthErrorWriter(t *testing.T) {
	const login = "POST /api/v1/auth/login/password"
	t.Run("the refusal's line names the request path", func(t *testing.T) {
		_, logs := serveAuthError(t, login, "/api/v1/auth/login/password", access.Error{
			Status: http.StatusServiceUnavailable, Code: access.CodeUnavailable, Err: errors.New("store closed"),
		})
		if !strings.Contains(logs, "path=/api/v1/auth/login/password") {
			t.Errorf("the refusal's line = %q, want the request path", logs)
		}
	})
	t.Run("access's refusal in the envelope", func(t *testing.T) {
		e := access.Error{
			Status: http.StatusForbidden, Code: access.CodeRecentAuthRequired, Detail: "Confirm it is you to continue.",
			Reason: "full_sign_in", Err: errors.New("store said sk_live_secret"),
		}
		w, _ := serveAuthError(t, "POST /api/v1/auth/apikeys", "/api/v1/auth/apikeys", e)
		if w.Code != http.StatusForbidden {
			t.Errorf("status = %d, want access's 403", w.Code)
		}
		if strings.Contains(w.Body.String(), "sk_live_secret") {
			t.Errorf("the body carries Err: %s", w.Body)
		}
		env := decodeEnvelope(t, w.Body)
		if env.Code != errcode.Code(access.CodeRecentAuthRequired) || env.Message != "Confirm it is you to continue." {
			t.Errorf("code, message = %s, %q; want access's code and Detail", env.Code, env.Message)
		}
		if env.Reason != "full_sign_in" {
			t.Errorf("reason = %q, want access's", env.Reason)
		}
		if want := catalogRemediation(t, errcode.Code(access.CodeRecentAuthRequired)); env.Remediation != want {
			t.Errorf("remediation = %q, want AuthErrors' %q", env.Remediation, want)
		}
		if env.RequestID == "" || env.RequestID != w.Header().Get("X-Request-Id") {
			t.Errorf("request_id %q, X-Request-Id %q", env.RequestID, w.Header().Get("X-Request-Id"))
		}
		if got := w.Header().Get("Content-Type"); got != "application/json" {
			t.Errorf("Content-Type = %q", got)
		}
		if w.Header().Get("Link") != "" {
			t.Errorf("a 403 carries Link %q", w.Header().Get("Link"))
		}
	})
	t.Run("an empty reason is omitted", func(t *testing.T) {
		w, _ := serveAuthError(t, login, "/api/v1/auth/login/password", access.Error{
			Status: http.StatusUnauthorized, Code: access.CodeInvalidCredentials, Detail: "The credentials are not valid.",
		})
		body := w.Body.String()
		if env := decodeEnvelope(t, strings.NewReader(body)); env.Code != errcode.Code(access.CodeInvalidCredentials) {
			t.Errorf("code = %s", env.Code)
		}
		if strings.Contains(body, `"reason"`) {
			t.Errorf("body names a reason: %s", body)
		}
	})
	t.Run("retry after", func(t *testing.T) {
		w, _ := serveAuthError(t, login, "/api/v1/auth/login/password", access.Error{
			Status: http.StatusTooManyRequests, Code: access.CodeRateLimited, Detail: "Too many attempts. Try again later.",
			RetryAfter: 90 * time.Second,
		})
		if env := decodeEnvelope(t, w.Body); env.RetryAfterMS != 90000 {
			t.Errorf("retry_after_ms = %d, want 90000", env.RetryAfterMS)
		}
	})
	t.Run("the sign-in start redirects", func(t *testing.T) {
		w, _ := serveAuthError(t, "GET /api/v1/auth/oidc/start/signin", "/api/v1/auth/oidc/start/signin?redirect=/library", access.Error{
			Status: http.StatusBadRequest, Code: access.CodeOIDCUnavailable, Detail: "Single sign-on is not available.",
		})
		if w.Code != http.StatusSeeOther {
			t.Fatalf("status = %d, want 303", w.Code)
		}
		if got := w.Header().Get("Location"); got != "/login?auth_error=auth_oidc_unavailable" {
			t.Errorf("Location = %q", got)
		}
		if got := w.Header().Get("Content-Type"); got == "application/json" {
			t.Errorf("a redirect answers JSON")
		}
	})
	t.Run("a code with no row", func(t *testing.T) {
		w, logs := serveAuthError(t, login, "/api/v1/auth/login/password", access.Error{
			Status: http.StatusConflict, Code: "auth_new_in_access", Detail: "Something new.",
		})
		env := decodeEnvelope(t, w.Body)
		if w.Code != http.StatusInternalServerError || env.Code != wire.CodeInternal {
			t.Errorf("= %d %s, want 500 internal_error", w.Code, env.Code)
		}
		if !strings.Contains(logs, "level=ERROR") || !strings.Contains(logs, "auth_new_in_access") {
			t.Errorf("no ERROR naming the code:\n%s", logs)
		}
	})
	t.Run("a row whose status access no longer answers", func(t *testing.T) {
		w, logs := serveAuthError(t, login, "/api/v1/auth/login/password", access.Error{
			Status: http.StatusTeapot, Code: access.CodeInvalidCredentials, Detail: "The credentials are not valid.",
		})
		if w.Code != http.StatusUnauthorized {
			t.Errorf("status = %d, want the catalog's 401", w.Code)
		}
		if !strings.Contains(logs, "level=ERROR") || !strings.Contains(logs, "auth_invalid_credentials") {
			t.Errorf("no ERROR naming the code:\n%s", logs)
		}
	})
	t.Run("the cause is logged by the status", func(t *testing.T) {
		_, logs := serveAuthError(t, login, "/api/v1/auth/login/password", access.Error{
			Status: http.StatusServiceUnavailable, Code: access.CodeUnavailable, Detail: "The service is unavailable. Try again shortly.",
			RetryAfter: 5 * time.Second, Err: errors.New("bolt: disk full"),
		})
		if !strings.Contains(logs, "level=WARN") || !strings.Contains(logs, "bolt: disk full") {
			t.Errorf("a 503 cause not at WARN:\n%s", logs)
		}
		_, logs = serveAuthError(t, login, "/api/v1/auth/login/password", access.Error{
			Status: http.StatusUnauthorized, Code: access.CodeInvalidCredentials, Detail: "The credentials are not valid.",
			Err: errors.New("wrong password"),
		})
		if !strings.Contains(logs, "level=DEBUG") || strings.Contains(logs, "level=WARN") || strings.Contains(logs, "level=ERROR") {
			t.Errorf("a 401 cause not at DEBUG alone:\n%s", logs)
		}
	})
}

func catalogRemediation(t *testing.T, code errcode.Code) string {
	t.Helper()
	spec, ok := wirespec.Catalog.Lookup(code)
	if !ok {
		t.Fatalf("the catalog holds no %s", code)
	}
	return spec.Remediation
}
