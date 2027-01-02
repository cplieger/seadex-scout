// Package porttest opens the ports of httpserver for a test and asks a site as they serve it, without
// a connection, so that a test says from which address a request comes.
package porttest

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"testing"
	"time"

	"github.com/cplieger/go/httpserver/v3"
)

// Loopback are addresses that no other listener has.
var Loopback = httpserver.PortAddrs{HTTPS: "127.0.0.1:0", Plain: "127.0.0.1:0"}

// Open opens the two product ports by open, such as httpserver.OpenPorts with set, until t ends.
// Nobody reaches them, and a synctest bubble bears them.
func Open(t testing.TB, open func(context.Context, *httpserver.PortsConfig) (*httpserver.Ports, error), set *httpserver.PortSettings) *httpserver.Ports {
	t.Helper()
	ports, err := open(context.Background(), &httpserver.PortsConfig{
		Name: "seadex-scout", DataDir: t.TempDir(), Addrs: Loopback, Logger: slog.New(slog.DiscardHandler), Settings: *set,
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ports.Close() })
	if err := ports.TrustedProxies().Close(); err != nil { // its watch of the routes waits on a socket
		t.Fatal(err)
	}
	return ports
}

// Direct is who r comes from where no proxy is trusted.
func Direct(r *http.Request) httpserver.Visitor {
	c := httpserver.ResolveClient(r)
	return httpserver.Visitor{Peer: c.Peer, Direct: !c.ForwardingSeen, Secure: httpserver.CountsAsHTTPS(r.Context()) || r.TLS != nil}
}

// Handlers are what site answers on the two product ports, the plain one leading to 29300. The
// library builds the same chain and hands it to its servers alone.
func Handlers(ports *httpserver.Ports, site *httpserver.Site, log *slog.Logger) (https, plain http.Handler, err error) {
	c := httpserver.GateConfig{
		Certs: ports.Certs(), Trusted: ports.TrustedProxies(), CredentialNames: site.CredentialNames, Errors: site.Errors, Surfaces: site.Surfaces, Logger: log,
		Security: []httpserver.SecurityOption{httpserver.WithReferrerPolicy("no-referrer"), httpserver.WithCSP(site.PagePolicy), httpserver.WithCOOP("same-origin")},
		HSTS:     httpserver.HSTS{MaxAge: 365 * 24 * time.Hour},
	}
	secure, err1 := httpserver.HTTPSGate(c)
	open, err2 := httpserver.HTTPGate(c, 29300)
	behind := func(gate httpserver.Middleware) http.Handler {
		return httpserver.Chain(site.Handler,
			httpserver.Logging(append([]httpserver.LogOption{httpserver.WithLogger(log), httpserver.WithClientIPFunc(func(r *http.Request) string {
				v := ports.Visitor(r)
				if v.Forwarded.IsValid() {
					return v.Forwarded.String()
				}
				return v.Peer.String()
			})}, site.Log...)...),
			httpserver.Recoverer(append([]httpserver.RecoverOption{httpserver.WithRecoverLogger(log), httpserver.WithRecoverResponder(site.Errors)}, site.Recover...)...),
			gate)
	}
	return behind(secure), behind(open), errors.Join(err1, err2)
}
