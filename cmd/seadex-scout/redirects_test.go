package main

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/cplieger/arrapi/v4/radarr"
	"github.com/cplieger/arrapi/v4/sonarr"
	"github.com/cplieger/go/callgate"
	"github.com/cplieger/go/httpclient/v2"
	"github.com/cplieger/seadex-scout/internal/feedscope"
	"github.com/cplieger/seadex-scout/internal/gates"
	"github.com/cplieger/seadex-scout/internal/settings"
)

// keyLog records the X-Api-Key of each request a fake receives, by path.
type keyLog chan string

func (k keyLog) take() string {
	select {
	case key := <-k:
		return key
	default:
		return ""
	}
}

// arrBehindPath is an arr mounted under base (for example "/sonarr") whose
// read path answers 307 to hop. The key a followed hop carries lands in
// inside when hop is under base and in outside when it is not.
func arrBehindPath(t *testing.T, routes map[string]arrRoute, base, read, hop string) (srv *httptest.Server, inside, outside keyLog) {
	t.Helper()
	inside, outside = make(keyLog, 1), make(keyLog, 1)
	version := routes["/api"].version
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-Application-Version", version)
		switch p := r.URL.Path; {
		case p == base+read:
			http.Redirect(w, r, hop, http.StatusTemporaryRedirect)
		case p == hop && strings.HasPrefix(hop, base+"/"):
			inside <- r.Header.Get("X-Api-Key")
			_, _ = io.WriteString(w, "[]")
		case p == hop:
			outside <- r.Header.Get("X-Api-Key")
			_, _ = io.WriteString(w, "[]")
		default:
			rt, ok := routes[strings.TrimPrefix(p, base)]
			if !ok || !strings.HasPrefix(p, base+"/") {
				http.NotFound(w, r)
				return
			}
			w.WriteHeader(rt.code)
			_, _ = io.WriteString(w, rt.body)
		}
	}))
	t.Cleanup(srv.Close)
	return srv, inside, outside
}

// TestArrClientKeepsItsBasePath pins that an arr's API key, which net/http
// forwards on every followed hop, stays under the arr's stored base URL: its
// gate follows a hop inside it and refuses one to another path on the same
// origin before it is sent.
func TestArrClientKeepsItsBasePath(t *testing.T) {
	t.Parallel()
	arrs := []struct {
		routes func() map[string]arrRoute
		conn   func(url string) *settings.Connections
		read   func(ctx context.Context, s *sonarr.Client, r *radarr.Client) error
		name   string
		base   string
		path   string
	}{
		{
			name: "sonarr", base: "/sonarr", path: "/api/v3/series", routes: sonarr4Routes,
			conn: func(url string) *settings.Connections {
				return &settings.Connections{Sonarr: settings.ArrConnection{Enabled: true, URL: settings.Address(url)}}
			},
			read: func(ctx context.Context, s *sonarr.Client, _ *radarr.Client) error {
				_, err := s.Series(ctx)
				return err
			},
		},
		{
			name: "radarr", base: "/radarr", path: "/api/v3/movie", routes: radarrRoutes,
			conn: func(url string) *settings.Connections {
				return &settings.Connections{Radarr: settings.ArrConnection{Enabled: true, URL: settings.Address(url)}}
			},
			read: func(ctx context.Context, _ *sonarr.Client, r *radarr.Client) error {
				_, err := r.Movies(ctx)
				return err
			},
		},
	}
	hops := []struct {
		name   string
		hop    func(base, path string) string
		follow bool
	}{
		{name: "inside the base path", hop: func(base, path string) string { return base + path + "/moved" }, follow: true},
		{name: "another path", hop: func(_, path string) string { return "/other" + path }},
		{name: "a sibling sharing the prefix", hop: func(base, path string) string { return base + "x" + path }},
	}
	for _, arr := range arrs {
		for _, h := range hops {
			t.Run(arr.name+"/"+h.name, func(t *testing.T) {
				t.Parallel()
				srv, inside, outside := arrBehindPath(t, arr.routes(), arr.base, arr.path, h.hop(arr.base, arr.path))
				a := newTestArrSet(t, arr.conn(srv.URL+arr.base+"/"), &harnessKeys)
				err := arr.read(t.Context(), a.sonarr, a.radarr)
				if h.follow {
					if err != nil {
						t.Fatalf("read = %v, want the hop followed", err)
					}
					if key := inside.take(); key != "test-key" {
						t.Errorf("hop target X-Api-Key = %q, want the arr's key", key)
					}
					return
				}
				if !errors.Is(err, callgate.ErrDestinationRefused) {
					t.Errorf("read = %v, want the hop refused destination_refused", err)
				}
				if key := outside.take(); key != "" {
					t.Errorf("hop target outside %s/ received X-Api-Key %q, want no request", arr.base, key)
				}
			})
		}
	}
}

// prowlarrRedirect sends one Torznab search, through the Nyaa scope's gate,
// to a Prowlarr fake whose feed is stored at path and whose search answers
// 302 to target. It returns the key a
// sink on another origin received, the key the hop target on the Prowlarr
// origin received, and the call's error.
func prowlarrRedirect(t *testing.T, path string, target func(sinkURL string) string) (sinkKey, hopKey string, err error) {
	t.Helper()
	sinkKeys := make(keyLog, 1)
	sink := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		sinkKeys <- r.Header.Get("X-Api-Key")
	}))
	defer sink.Close()
	hopKeys := make(keyLog, 1)
	prowlarr := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == path && r.URL.Query().Get("t") == "search" {
			http.Redirect(w, r, target(sink.URL), http.StatusFound)
			return
		}
		hopKeys <- r.Header.Get("X-Api-Key")
	}))
	defer prowlarr.Close()

	stored := &settings.Indexer{NyaaTorznabURL: settings.TorznabAddress(prowlarr.URL + path), ABTorznabURL: settings.TorznabAddress(prowlarr.URL + "/2/api")}
	req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, string(stored.NyaaTorznabURL)+"?t=search", http.NoBody)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("X-Api-Key", "prowlarr-key")
	client := newProwlarrClient(nil)
	client.Transport = testPartGates(t, &fetchParts{indexer: *stored}).Gate(gates.Prowlarr(feedscope.Nyaa)).Wrap(http.DefaultTransport)
	resp, err := client.Do(req)
	if err == nil {
		_ = resp.Body.Close()
	}
	return sinkKeys.take(), hopKeys.take(), err
}

// TestProwlarrClientRefusesAnotherOrigin pins that the X-Api-Key header, which
// net/http forwards on every followed hop, never leaves the Prowlarr origin.
func TestProwlarrClientRefusesAnotherOrigin(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name   string
		target func(sinkURL string) string
	}{
		{name: "another port on the same host", target: func(sinkURL string) string { return sinkURL + "/22/api" }},
		{name: "another spelling of the host", target: func(sinkURL string) string {
			return strings.Replace(sinkURL, "127.0.0.1", "localhost", 1) + "/22/api"
		}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			sinkKey, _, err := prowlarrRedirect(t, "/22/api", tt.target)
			if refused, ok := errors.AsType[*httpclient.RedirectRefusedError](err); !ok || refused.Reason != httpclient.RedirectOtherOrigin {
				t.Errorf("redirect error = %v, want a RedirectOtherOrigin refusal", err)
			}
			if sinkKey != "" {
				t.Errorf("redirect target received X-Api-Key %q, want no request", sinkKey)
			}
		})
	}
}

// TestProwlarrClientKeepsItsTorznabPath pins that a hop on the Prowlarr origin
// is followed only under the scope's stored Torznab URL, so its gate keeps the
// key from another Prowlarr path, the other feed's included.
func TestProwlarrClientKeepsItsTorznabPath(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name   string
		target string
		follow bool
	}{
		{name: "the feed's own path", target: "/22/api?t=tvsearch&offset=100", follow: true},
		{name: "below the feed's path", target: "/22/api/next", follow: true},
		{name: "the other stored feed", target: "/2/api?t=search"},
		{name: "another path", target: "/api/v1/indexer"},
		{name: "a sibling sharing the prefix", target: "/22/apix"},
		{name: "dot segments leaving the path", target: "/22/api/%2e%2e/%2e%2e/api/v1/indexer"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, hopKey, err := prowlarrRedirect(t, "/22/api", func(string) string { return tt.target })
			if tt.follow {
				if err != nil {
					t.Fatalf("hop to %s: %v, want it followed", tt.target, err)
				}
				if hopKey != "prowlarr-key" {
					t.Errorf("hop target X-Api-Key = %q, want %q", hopKey, "prowlarr-key")
				}
				return
			}
			if !errors.Is(err, callgate.ErrDestinationRefused) {
				t.Errorf("hop to %s: %v, want the gate refusing it destination_refused", tt.target, err)
			}
			if hopKey != "" {
				t.Errorf("hop target received X-Api-Key %q, want no request", hopKey)
			}
		})
	}
}

// RFC 4007 section 11.2 leaves zone-ID representation implementation-defined, so
// httpclient compares it byte-for-byte and treats a case change as another origin.
func TestProwlarrClientComparesIPv6ZonesExactly(t *testing.T) {
	t.Parallel()
	const feed = "http://[fe80::1%25eth0]:9696/api"
	via, err := http.NewRequestWithContext(t.Context(), http.MethodGet, feed, http.NoBody)
	if err != nil {
		t.Fatal(err)
	}
	req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, "http://[fe80::1%25ETH0]:9696/api", http.NoBody)
	if err != nil {
		t.Fatal(err)
	}
	err = newProwlarrClient(nil).CheckRedirect(req, []*http.Request{via})
	if refused, ok := errors.AsType[*httpclient.RedirectRefusedError](err); !ok || refused.Reason != httpclient.RedirectOtherOrigin {
		t.Errorf("redirect to a zone differing only in case: %v, want a RedirectOtherOrigin refusal", err)
	}
}
