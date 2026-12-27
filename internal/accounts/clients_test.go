package accounts

import (
	"context"
	"crypto/tls"
	"net/http"
	"net/netip"
	"testing"

	"github.com/cplieger/access"
	"github.com/cplieger/go/httpserver/v3"
)

var caddy = netip.MustParsePrefix("172.20.0.5/32")

// testClients is the resolver over caddy, off the middleware.
func testClients() *clients {
	return newClients([]netip.Prefix{caddy}, func(context.Context) (httpserver.ClientResolution, bool) {
		return httpserver.ClientResolution{}, false
	})
}

func request(t *testing.T, remote string, header ...string) *http.Request {
	t.Helper()
	r, err := http.NewRequestWithContext(t.Context(), http.MethodPost, "http://localhost:9118/api/v1/auth/setup", http.NoBody)
	if err != nil {
		t.Fatal(err)
	}
	r.RemoteAddr = remote
	for i := 0; i+1 < len(header); i += 2 {
		r.Header.Set(header[i], header[i+1])
	}
	return r
}

// TestClientVia drives clientAddr over each peer shape.
func TestClientVia(t *testing.T) {
	cases := []struct {
		name string
		req  []string
		want access.Via
	}{
		{"direct loopback", []string{"127.0.0.1:50000"}, access.ViaDirect},
		{"direct IPv6 loopback", []string{"[::1]:50000"}, access.ViaDirect},
		{"direct LAN peer", []string{"192.168.1.50:50000"}, access.ViaDirect},
		{"public peer", []string{"203.0.113.9:50000"}, access.ViaDirect},
		{"unlisted peer sending X-Forwarded-For", []string{"192.168.1.60:50000", "X-Forwarded-For", "192.168.1.50"}, access.ViaUntrustedForwarding},
		{"listed proxy sending no forwarding header", []string{"172.20.0.5:50000"}, access.ViaProxyNoClient},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := testClients().clientAddr(request(t, tc.req[0], tc.req[1:]...)).Via; got != tc.want {
				t.Errorf("Via = %v, want %v", got, tc.want)
			}
		})
	}
}

func TestClientAddr(t *testing.T) {
	t.Run("off the middleware it resolves the request", func(t *testing.T) {
		c := testClients()
		got := c.clientAddr(request(t, "172.20.0.5:50000", "X-Forwarded-For", "192.168.1.50"))
		want := access.ClientAddr{Forwarded: netip.MustParseAddr("192.168.1.50"), Peer: netip.MustParseAddr("172.20.0.5"), Via: access.ViaProxy}
		if got != want {
			t.Errorf("clientAddr = %+v, want %+v", got, want)
		}
	})
	t.Run("an unlisted forwarder is untrusted forwarding", func(t *testing.T) {
		c := testClients()
		got := c.clientAddr(request(t, "192.168.1.60:50000", "X-Real-IP", "192.168.1.50"))
		want := access.ClientAddr{Peer: netip.MustParseAddr("192.168.1.60"), Via: access.ViaUntrustedForwarding}
		if got != want {
			t.Errorf("clientAddr = %+v, want %+v", got, want)
		}
	})
	t.Run("a listed proxy forwarding no client names none", func(t *testing.T) {
		c := testClients()
		got := c.clientAddr(request(t, "172.20.0.5:50000", "X-Forwarded-For", "172.20.0.5"))
		want := access.ClientAddr{Peer: netip.MustParseAddr("172.20.0.5"), Via: access.ViaProxyNoClient}
		if got != want {
			t.Errorf("clientAddr = %+v, want %+v", got, want)
		}
	})
	t.Run("a peer sending no forwarding header is direct", func(t *testing.T) {
		c := testClients()
		got := c.clientAddr(request(t, "[::ffff:192.168.1.50]:50000"))
		want := access.ClientAddr{Peer: netip.MustParseAddr("192.168.1.50"), Via: access.ViaDirect}
		if got != want {
			t.Errorf("clientAddr = %+v, want %+v", got, want)
		}
	})
	t.Run("a plain client behind a proxy reaching the app over TLS is not secure", func(t *testing.T) {
		c := testClients()
		r := request(t, "172.20.0.5:50000", "X-Forwarded-For", "192.168.1.50", "X-Forwarded-Proto", "http")
		r.TLS = &tls.ConnectionState{}
		if got := c.clientAddr(r); got.Secure {
			t.Errorf("clientAddr.Secure = true, want false: the proxy says the client spoke plain HTTP")
		}
	})
	t.Run("an HTTPS client behind a proxy reaching the app over plain HTTP is secure", func(t *testing.T) {
		c := testClients()
		r := request(t, "172.20.0.5:50000", "X-Forwarded-For", "192.168.1.50", "X-Forwarded-Proto", "https")
		if got := c.clientAddr(r); !got.Secure {
			t.Errorf("clientAddr.Secure = false, want true: the proxy says the client spoke HTTPS")
		}
	})
	t.Run("a direct client is secure only over its own TLS", func(t *testing.T) {
		c := testClients()
		r := request(t, "192.168.1.50:50000", "X-Forwarded-Proto", "https")
		if got := c.clientAddr(r); got.Secure {
			t.Errorf("clientAddr.Secure = true, want false: a direct peer's X-Forwarded-Proto is not trusted")
		}
		r.TLS = &tls.ConnectionState{}
		if got := c.clientAddr(r); !got.Secure {
			t.Errorf("clientAddr.Secure = false, want true: a direct peer over TLS")
		}
	})
	t.Run("on the middleware it reads the stored resolution", func(t *testing.T) {
		stored := httpserver.ClientResolution{IP: netip.MustParseAddr("192.0.2.7"), Peer: netip.MustParseAddr("172.20.0.5"), Forwarded: true}
		c := newClients([]netip.Prefix{caddy}, func(context.Context) (httpserver.ClientResolution, bool) { return stored, true })
		got := c.clientAddr(request(t, "127.0.0.1:50000"))
		want := access.ClientAddr{Forwarded: stored.IP, Peer: stored.Peer, Via: access.ViaProxy}
		if got != want {
			t.Errorf("clientAddr = %+v, want %+v", got, want)
		}
	})
}

// TestClientAddrSecure pins the transport the resolver answers: TLS at
// this server, or https said by a listed proxy, and nothing else.
func TestClientAddrSecure(t *testing.T) {
	cases := []struct {
		name   string
		remote string
		tls    bool
		header []string
		want   bool
	}{
		{name: "a plain request", remote: "192.168.1.50:50000"},
		{name: "TLS ended at this server", remote: "192.168.1.50:50000", tls: true, want: true},
		{name: "a listed proxy saying https", remote: "172.20.0.5:50000", header: []string{"X-Forwarded-For", "192.168.1.50", "X-Forwarded-Proto", "https"}, want: true},
		{name: "a listed proxy saying http", remote: "172.20.0.5:50000", header: []string{"X-Forwarded-For", "192.168.1.50", "X-Forwarded-Proto", "http"}},
		{name: "an unlisted peer saying https", remote: "192.168.1.60:50000", header: []string{"X-Forwarded-Proto", "https"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			c := testClients()
			r := request(t, tc.remote, tc.header...)
			if tc.tls {
				r.TLS = &tls.ConnectionState{}
			}
			if got := c.clientAddr(r).Secure; got != tc.want {
				t.Errorf("Secure = %v, want %v", got, tc.want)
			}
		})
	}
}
