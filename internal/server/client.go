package server

import (
	"context"
	"net/http"
	"net/netip"

	"github.com/cplieger/go/httpserver/v3"
)

type clientKey struct{}

// clientAddress resolves the caller once per request over the trusted
// proxies, so every later reader of the client address reads one answer.
func clientAddress(trusted []netip.Prefix) httpserver.Middleware {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			c := httpserver.ResolveClient(r, trusted...)
			next.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), clientKey{}, c)))
		})
	}
}

// ClientFrom is the request's resolved client address, and false off the
// UI tree's chain.
func ClientFrom(ctx context.Context) (httpserver.ClientResolution, bool) {
	c, ok := ctx.Value(clientKey{}).(httpserver.ClientResolution)
	return c, ok
}
