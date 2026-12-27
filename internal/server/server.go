// Package server owns the two listeners. The product port (:9118) splits
// each request at the top into the Torznab tree (a request naming a feed
// scope) and the UI tree, which serves the product API under /api/v1/,
// access's routes under /api/v1/auth/ and the web UI behind the host check.
// The ops listener (OPS_LISTEN_ADDR) serves /healthz, /readyz and /metrics
// alone.
package server

import (
	"log/slog"
	"net/http"
	"net/netip"
	"sync/atomic"
	"time"

	"github.com/cplieger/go/errcode"
	"github.com/cplieger/go/health/v2"
	"github.com/cplieger/go/httpserver/v3"
	"github.com/cplieger/go/httpwire"
	"github.com/cplieger/seadex-scout/internal/feedscope"
	"github.com/cplieger/seadex-scout/internal/indexer"
	"github.com/cplieger/seadex-scout/internal/live"
	"github.com/cplieger/seadex-scout/internal/store"
	"github.com/cplieger/seadex-scout/internal/wire"
	"github.com/cplieger/seadex-scout/internal/wirespec"
)

// Config is what [New] builds the server from.
type Config struct {
	// Log receives the access logs, the bind lines and every refusal the
	// server logs; nil is slog.Default().
	Log *slog.Logger
	// Torznab is the feed's handler; nil answers the Torznab tree's admitted
	// requests "API Disabled" until a Prowlarr Torznab URL is set.
	Torznab http.Handler
	// Hold, when set, is why the store could not open: the product port
	// answers every request with its fixed text instead of the feed and the
	// UI routes, and /readyz stays 503.
	Hold store.Reason
	// UI answers every app-tree path outside /api/; nil answers them 404
	// not_found.
	UI http.Handler
	// Addr is the product port's address; "" is [DefaultAddr].
	Addr string
	// OpsAddr is OPS_LISTEN_ADDR's raw value, read through [OpsAddr].
	OpsAddr string
	// Auth is the account side; nil answers every path under /api/v1/auth/
	// and every product row that is not public 503 auth_unavailable.
	Auth *AuthTree
	Deps Deps
	// Hosts is what the host check admits; nil admits IP literals and
	// localhost alone.
	Hosts *Hosts
	// TrustedProxies is SEADEX_SCOUT_TRUSTED_PROXIES' prefixes.
	TrustedProxies []netip.Prefix
	// TorznabWriteTimeout is the Torznab tree's write deadline; 0 is the UI
	// tree's.
	TorznabWriteTimeout time.Duration
}

// Server is the two listeners' handlers and their binding.
type Server struct {
	log     *slog.Logger
	hosts   *Hosts
	handler http.Handler
	// metrics, healthz and readyz are the ops listener's three routes.
	metrics, healthz, readyz http.Handler
	live                     *live.Live
	addr                     string
	opsAddr                  string
	// ready holds from the start of serving to the pre-drain hook, and
	// never in the hold state, whose stores did not open.
	ready atomic.Bool
	hold  bool
}

// routeWriteTimeout is the UI tree's write deadline. A var so a test can
// shorten it.
var routeWriteTimeout = 30 * time.Second

// DefaultAddr is the product port's address.
const DefaultAddr = ":9118"

// notReadyReason is /readyz's reason while the product port is not serving.
const notReadyReason = "seadex-scout is not serving its web UI and Torznab port: it is starting, stopping or held"

// New builds the server over the product table. It fails only when the
// table, its bindings and access's routes do not fit, which it logs at
// ERROR; main exits on it, because a partial route set would serve routes
// the table lacks or lack routes it lists.
func New(cfg *Config) (*Server, error) {
	log := cfg.Log
	if log == nil {
		log = slog.Default()
	}
	s := &Server{log: log, addr: cfg.Addr, opsAddr: OpsAddr(cfg.OpsAddr), hosts: cfg.Hosts, live: cfg.Deps.Live, hold: cfg.Hold != ""}
	if s.hosts == nil {
		s.hosts = NewHosts(HostsConfig{Log: log, Hold: s.hold})
	}
	if s.addr == "" {
		s.addr = DefaultAddr
	}
	routes, err := s.routes(cfg)
	if err != nil {
		return nil, err
	}
	s.handler = s.split(cfg, routes)
	s.metrics = cfg.Deps.Metrics
	if s.metrics == nil {
		s.metrics = http.NotFoundHandler()
	}
	s.metrics = withAPIPolicy(s.metrics)
	s.healthz = withAPIPolicy(health.CheckHandler(cfg.Deps.Health...))
	s.readyz = withAPIPolicy(health.CheckHandler(health.Check{Signal: health.SignalFunc(s.ready.Load), Reason: notReadyReason}))
	return s, nil
}

// routes is the UI tree's mux: the product API under its prefix, access's
// routes under theirs, a 404 for any other /api/ path, and the web UI. The
// hold state answers every path with its fixed text instead.
func (s *Server) routes(cfg *Config) (http.Handler, error) {
	if s.hold {
		return holdHandler(cfg.Hold), nil
	}
	api, err := newAPI(cfg, s.log)
	if err != nil {
		s.log.Error("the product table does not bind", "err", err)
		return nil, err
	}
	mux := http.NewServeMux()
	mux.Handle(wirespec.Prefix+"/", api)
	if err := mountAuth(mux, cfg.Auth); err != nil {
		s.log.Error("access's routes do not match the mount table", "err", err)
		return nil, err
	}
	mux.Handle("/api/", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		writeError(w, r, &httpwire.Error{Code: wire.CodeNotFound, Message: "no such route"})
	}))
	mux.Handle("/", pages(cfg.UI))
	return mux, nil
}

// Handler is the product port's handler, as [Listeners.Serve] serves it.
func (s *Server) Handler() http.Handler { return s.handler }

// split routes each request to its tree before any middleware runs, and
// arms that tree's write deadline.
func (s *Server) split(cfg *Config, routes http.Handler) http.Handler {
	torznab, ui := s.torznabTree(cfg), s.uiTree(cfg, routes)
	torznabTimeout := cmpOr(cfg.TorznabWriteTimeout, routeWriteTimeout)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		tree, timeout := ui, routeWriteTimeout
		if feedscope.For(r.Host, r.URL.Path) != "" {
			tree, timeout = torznab, torznabTimeout
		}
		// A recorder or a hijacked writer has no deadline to set.
		_ = http.NewResponseController(w).SetWriteDeadline(time.Now().Add(timeout))
		tree.ServeHTTP(w, r)
	})
}

func cmpOr(d, fallback time.Duration) time.Duration {
	if d > 0 {
		return d
	}
	return fallback
}

// torznabNotSetUp is the API Disabled reason while no Prowlarr Torznab URL
// is set.
const torznabNotSetUp = "the Torznab feed is not set up; set a Prowlarr Torznab URL in Settings → Indexer, then restart seadex-scout"

// torznabTree is the Torznab tree's chain, outermost first. Every answer
// carries the API policy and no referrer, and every answer but the hold
// state's is private, no-store (the hold text sets its own no-store): an
// /ab feed answer embeds the AnimeBytes passkey, and every feed URL holds
// its key. The host check runs next, on the UI's admitted set, then the
// shared canonical-path check, so the feed's mux never redirects a request
// with its key in the query; both refuse in Torznab's own error, which the
// arrs read only at 200. Inside them: the hold state's text; API Disabled
// while no Prowlarr Torznab URL is set; or the feed.
func (s *Server) torznabTree(cfg *Config) http.Handler {
	feed := cfg.Torznab
	switch {
	case cfg.Hold != "":
		feed = holdHandler(cfg.Hold)
	case feed == nil:
		feed = http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			indexer.WriteDisabled(w, torznabNotSetUp)
		})
	}
	return httpserver.Chain(feed,
		httpserver.SecurityHeaders(httpserver.WithCSP(csp), httpserver.WithReferrerPolicy("no-referrer")),
		privateNoStore,
		s.hostCheck(refuseFeedHost),
		httpserver.CanonicalPaths(func(w http.ResponseWriter, _ *http.Request, _ int, _ errcode.Code, msg string) {
			indexer.WriteError(w, msg)
		}),
	)
}

// privateNoStore marks every answer private, no-store, as the httpserver
// gates mark theirs.
func privateNoStore(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "private, no-store")
		next.ServeHTTP(w, r)
	})
}

// csp is the API policy, which the app tree's and the ops listener's answers
// carry; the web UI's handler replaces it with go/httpserver's SPAPolicy on
// its own answers. No other answer is a page, so it gets no script, style or
// connect source: a browser that renders one as a document runs nothing.
const csp = "default-src 'none'; base-uri 'none'; object-src 'none'; frame-ancestors 'none'"

// setAPIPolicy sets w's one Content-Security-Policy to the API policy, replacing any policy already set.
func setAPIPolicy(w http.ResponseWriter) { w.Header().Set("Content-Security-Policy", csp) }

// withAPIPolicy is next with every answer on the API policy.
func withAPIPolicy(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		setAPIPolicy(w)
		next.ServeHTTP(w, r)
	})
}

// uiTree is the UI routes' chain, outermost first. The product API and
// access's routes each check a cross-origin write and answer no-store
// themselves.
func (s *Server) uiTree(cfg *Config, routes http.Handler) http.Handler {
	return httpserver.Chain(routes,
		clientAddress(cfg.TrustedProxies),
		httpserver.Logging(httpserver.WithLogger(s.log), httpserver.WithSkipPaths(wirespec.Prefix+"/events"),
			httpserver.WithClientIPFunc(func(r *http.Request) string {
				c, _ := ClientFrom(r.Context())
				return c.IP.String()
			}),
			httpserver.WithRecordRouteMetric(cfg.Deps.RecordHTTP)),
		httpserver.Recoverer(httpserver.WithRecoverLogger(s.log), httpserver.WithRecoverResponder(func(w http.ResponseWriter, r *http.Request, _ int, _ errcode.Code, _ string) {
			setAPIPolicy(w)
			writeError(w, r, &httpwire.Error{Code: wire.CodeInternal})
		})),
		s.hostCheck(s.refuseUIHost),
		httpserver.SecurityHeaders(httpserver.WithCSP(csp), httpserver.WithReferrerPolicy("same-origin")),
		httpserver.CanonicalPaths(Responder()),
	)
}

// pages answers every app-tree path outside /api/: ui, or 404 not_found
// with none. It reads no principal: the UI carries no app data.
func pages(ui http.Handler) http.Handler {
	if ui != nil {
		return ui
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		writeError(w, r, &httpwire.Error{Code: wire.CodeNotFound, Message: "no such page"})
	})
}
