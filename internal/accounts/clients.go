package accounts

import (
	"context"
	"net/http"
	"net/netip"

	"github.com/cplieger/access"
	"github.com/cplieger/go/httpserver/v3"
)

// clients is the one resolver of a request's client address.
type clients struct {
	// from reads the resolution the UI chain's client-address middleware
	// stored on the request context.
	from    func(context.Context) (httpserver.ClientResolution, bool)
	trusted []netip.Prefix
}

// newClients returns the resolver over the trusted proxy prefixes.
func newClients(trusted []netip.Prefix, from func(context.Context) (httpserver.ClientResolution, bool)) *clients {
	return &clients{trusted: trusted, from: from}
}

// clientAddr is access's Config.ClientAddr: the middleware's answer, or the
// same resolution of r off the middleware.
func (c *clients) clientAddr(r *http.Request) access.ClientAddr {
	res, ok := c.from(r.Context())
	if !ok {
		res = httpserver.ResolveClient(r, c.trusted...)
	}
	// Behind a trusted proxy the client's scheme is the proxy's
	// X-Forwarded-Proto: the proxy's own TLS to this app says nothing about it.
	a := access.ClientAddr{Peer: res.Peer, Secure: r.TLS != nil}
	switch {
	case res.Forwarded:
		a.Forwarded, a.Via, a.Secure = res.IP, access.ViaProxy, res.ForwardedHTTPS
	case res.PeerTrusted:
		a.Via, a.Secure = access.ViaProxyNoClient, res.ForwardedHTTPS
	case res.UntrustedForwarding:
		a.Via = access.ViaUntrustedForwarding
	default:
		a.Via = access.ViaDirect
	}
	return a
}
