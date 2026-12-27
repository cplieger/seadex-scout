package server

import (
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/url"
	"time"

	"github.com/cplieger/access"
	"github.com/cplieger/access/accesshttp"
	"github.com/cplieger/go/errcode"
	"github.com/cplieger/go/httpwire"
	"github.com/cplieger/seadex-scout/internal/accounts/authmount"
	"github.com/cplieger/seadex-scout/internal/logattr"
	"github.com/cplieger/seadex-scout/internal/wirespec"
)

// AuthTree is the account side: access's routes and the error writer they
// were built with, and what the product API's guard admits each request
// through.
type AuthTree struct {
	// Errors is the writer access was given.
	Errors access.ErrorWriter
	// Authenticator decides each product request's principal.
	Authenticator *access.Authenticator
	// Audit takes each refusal of a presented credential.
	Audit func(*access.AuditEvent)
	// Origins is what a product write carrying the session cookie and no
	// Sec-Fetch-Site may name in Origin: account's Service.Origins, asked
	// per request so a saved address applies to the next one.
	Origins func() []access.Origin
	Routes  []accesshttp.Route
	// RecentAuth is the window a sign-in counts as recent in, the account
	// routes' own.
	RecentAuth time.Duration
}

// mountAuth registers on mux each route authmount lists as mounted at its
// descriptor's method and path, with no guard in front: access's class guard
// inside each handler admits it, and a second check would authenticate
// outside access.Passive. It registers nothing when access serves a route
// the table does not list or lacks one the table mounts, and its error lists
// every case. With no tree, every /api/v1/auth/ path answers 503
// auth_unavailable.
func mountAuth(mux *http.ServeMux, t *AuthTree) error {
	if t == nil {
		mux.Handle(authmount.Prefix+"/", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			writeError(w, r, &httpwire.Error{Code: errcode.Code(access.CodeUnavailable), Message: "Sign-in is not available."})
		}))
		return nil
	}
	var errs []error
	var mount []*accesshttp.Route
	served := make(map[string]bool, len(t.Routes))
	for i := range t.Routes {
		route := &t.Routes[i]
		served[route.Name] = true
		switch authmount.Of(route.Name) {
		case authmount.Mounted:
			mount = append(mount, route)
		case authmount.Unlisted:
			errs = append(errs, fmt.Errorf("%s: access serves a route the mount table does not list", route.Name))
		case authmount.NotMounted:
		}
	}
	for _, name := range authmount.Names(authmount.Mounted) {
		if !served[name] {
			errs = append(errs, fmt.Errorf("%s: mounted, but access serves no such route", name))
		}
	}
	if err := errors.Join(errs...); err != nil {
		return err
	}
	for _, route := range mount {
		mux.Handle(route.Method+" "+route.Path, route.Handler)
	}
	return nil
}

// SignInPath is the page a refused browser navigation lands on.
const SignInPath = "/login"

// AuthErrorWriter is access's ErrorWriter: each refusal in the app's
// envelope through the catalog, at the catalog's status; a code it does not
// hold answers internal_error, and either mismatch logs ERROR. A refusal on
// a redirect route, a browser navigation, answers 303 to the sign-in page
// with auth_error=<code> instead. Err is logged, never sent.
func AuthErrorWriter(log *slog.Logger) access.ErrorWriter {
	redirects := map[string]bool{}
	ds := accesshttp.Descriptors(wirespec.AuthDescriptorConfig())
	for i := range ds {
		if ds[i].Kind == accesshttp.KindRedirect {
			redirects[ds[i].Method+" "+ds[i].Path] = true
		}
	}
	return func(w http.ResponseWriter, r *http.Request, e access.Error) {
		level := slog.LevelDebug
		if e.Status >= http.StatusInternalServerError {
			level = slog.LevelWarn
		}
		if e.Err != nil {
			log.Log(r.Context(), level, "auth request refused", "path", logattr.Text(r.URL.Path), "code", e.Code, "reason", e.Reason, "err", e.Err)
		}
		if redirects[r.Pattern] {
			http.Redirect(w, r, SignInPath+"?"+url.Values{"auth_error": {string(e.Code)}}.Encode(), http.StatusSeeOther)
			return
		}
		code := errcode.Code(e.Code)
		switch spec, ok := wirespec.Catalog.Lookup(code); {
		case !ok:
			log.Error("access answered a code the catalog does not hold, answered internal_error", "code", e.Code, "status", e.Status)
		case spec.Status != e.Status:
			log.Error("access answered a code at another status than the catalog", "code", e.Code, "status", e.Status, "want", spec.Status)
		}
		writeError(w, r, &httpwire.Error{Code: code, Message: e.Detail, Reason: e.Reason, RetryAfter: e.RetryAfter})
	}
}
