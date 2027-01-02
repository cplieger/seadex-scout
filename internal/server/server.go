// Package server owns the app's ports. The HTTPS port and the plain one share
// one handler behind httpserver's two gates: the Torznab tree for a request
// that names a feed scope, the product API with access's routes under /api/,
// and the web UI. The plain port serves a direct caller the feed's paths alone
// and leads everything else to HTTPS. The ops listener (OPS_LISTEN_ADDR)
// serves /healthz, /readyz and /metrics alone.
package server

import (
	"bytes"
	"cmp"
	"context"
	"errors"
	"log/slog"
	"maps"
	"net/http"
	"slices"
	"strings"
	"sync/atomic"
	"time"

	"github.com/cplieger/access"
	"github.com/cplieger/go/core/errcode"
	"github.com/cplieger/go/core/sealed"
	"github.com/cplieger/go/health/v2"
	"github.com/cplieger/go/httpserver/v3"
	"github.com/cplieger/go/httpwire"
	"github.com/cplieger/go/sqlitestore"
	"github.com/cplieger/go/storewire/backupapi"
	"github.com/cplieger/seadex-scout/internal/feedscope"
	"github.com/cplieger/seadex-scout/internal/indexer"
	"github.com/cplieger/seadex-scout/internal/settings"
	"github.com/cplieger/seadex-scout/internal/signin"
	"github.com/cplieger/seadex-scout/internal/wire"
	"github.com/cplieger/seadex-scout/internal/wirespec"
)

// Config is what [New] builds the server from.
type Config struct {
	// Log receives the access logs, the bind lines and every refusal the
	// server logs; nil is slog.Default().
	Log *slog.Logger
	// Torznab is the feed's handler, which the Torznab tree's admitted
	// requests reach.
	Torznab http.Handler
	// UI answers every app-tree path outside /api/; nil answers them 404
	// not_found.
	UI http.Handler
	// People is the sign-in; nil while its file cannot be read, and every call
	// of the API then answers 503 accounts_unavailable.
	People *signin.Service
	// Keys is the key file's sealer, which makes the lists' cursors and the
	// marks of a save sent again.
	Keys *sealed.Sealer
	// Sections are the settings, and File gives their open file.
	Sections *settings.Sections
	// Backups are the calls over the backups. In the hold state, too, somebody brings one back.
	Backups *backupapi.Calls
	File    func() (*sqlitestore.DB, error)
	// Certs are the HTTPS port's certificates, and Trusted the proxies whose
	// word on a client is taken.
	Certs   *httpserver.Certs
	Trusted *httpserver.TrustedProxies
	// KeyGone reports that the key file is not in its place and only the app's memory has its key.
	// nil is never.
	KeyGone func(ctx context.Context) bool
	// Hold, when set, is store.OpenError.Why of a store that could not open: the feed and the web
	// UI's paths answer its fixed text, each call that needs the store answers
	// 503, people still sign in, and /readyz stays 503.
	Hold string
	// Held is what is wrong in the hold state: with the store, and with how people reach the
	// app.
	Held func(ctx context.Context) (stored, access []health.Condition)
	// Version is this build, as the API's version call says it.
	Version string
	// Addr and PlainAddr are LISTEN_ADDR and PLAIN_LISTEN_ADDR, and OpsAddr is
	// OPS_LISTEN_ADDR, each "" for its default.
	Addr, PlainAddr, OpsAddr string
	// Hosts are the names of ALLOWED_HOSTS, for the ops listener.
	Hosts []string
	Deps  Deps
	// TorznabWriteTimeout is the Torznab tree's write deadline; 0 is the UI
	// tree's.
	TorznabWriteTimeout time.Duration
}

// Server is the ports' handlers and their binding.
type Server struct {
	handler http.Handler
	// api is nil while the people's file does not open.
	api *httpwire.API
	// metrics, healthz and readyz are the ops listener's three routes.
	metrics, healthz, readyz http.Handler
	log                      *slog.Logger
	cfg                      *Config
	errors                   httpserver.ErrorResponder
	names                    httpserver.CredentialNames
	// ready holds from the start of serving to the pre-drain hook, and never
	// in the hold state, whose store did not open.
	ready atomic.Bool
}

// routeWriteTimeout is the UI tree's write deadline. A var so a test can
// shorten it.
var routeWriteTimeout = 30 * time.Second

// notReadyReason is /readyz's reason while the ports are not serving.
const notReadyReason = "seadex-scout is not serving its web UI and Torznab ports: it is starting, stopping or held"

// New builds the server over the product table. It fails only when the table
// and its bindings do not fit, which it logs at ERROR; main exits on it,
// because a partial route set would serve routes the table lacks or lack
// routes it lists.
func New(cfg *Config) (*Server, error) {
	s := &Server{log: cmp.Or(cfg.Log, slog.Default()), cfg: cfg, errors: httpwire.ListenerResponder(wirespec.Catalog)}
	routes, err := s.routes()
	if err != nil {
		s.log.Error("app.api.unbound", "error", err)
		return nil, err
	}
	s.handler = s.split(routes)
	s.metrics = cfg.Deps.Metrics
	if s.metrics == nil {
		s.metrics = http.NotFoundHandler()
	}
	s.metrics = withAPIPolicy(s.metrics)
	s.healthz = withAPIPolicy(health.CheckHandler(cfg.Deps.Health...))
	s.readyz = withAPIPolicy(health.CheckHandler(health.Check{Signal: health.SignalFunc(s.ready.Load), Reason: notReadyReason}))
	return s, nil
}

// routes is the UI tree's mux: the API, with the addresses password managers
// and agents look for, and the web UI.
func (s *Server) routes() (http.Handler, error) {
	mux := http.NewServeMux()
	api := http.Handler(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		writeError(w, r, &httpwire.Error{Code: wire.CodeAccountsUnavailable, Message: "the accounts cannot be read; the log says why"})
	}))
	if s.cfg.People != nil {
		a, names, err := newAPI(s.cfg, s.log)
		if err != nil {
			return nil, err
		}
		api, s.api, s.names, s.errors = s.keyFileFirst(a), a, names, httpwire.ListenerResponder(wirespec.Catalog, a)
	}
	s.names.QueryParams = append(s.names.QueryParams, indexer.KeyParam)
	mux.Handle(wirespec.Prefix+"/", api)
	mux.Handle("/.well-known/", api)
	if s.cfg.Hold != "" {
		mux.Handle("/", holdHandler(s.cfg.Hold))
	} else {
		mux.Handle("/", pages(s.cfg.UI))
	}
	return mux, nil
}

// newApps are the calls that begin a new authenticator app, which the next start could not open
// while only the app's memory has the key of the key file.
var newApps = []string{"/auth/totp/begin", "/auth/pending/totp/begin"}

// keyFileFirst has api begin no new authenticator app while KeyGone, and say why. Whoever may not
// begin one hears only that.
func (s *Server) keyFileFirst(api http.Handler) http.Handler {
	if s.cfg.KeyGone == nil {
		return api
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		path, _ := strings.CutPrefix(r.URL.Path, wirespec.Prefix)
		if !slices.Contains(newApps, path) || !s.cfg.KeyGone(r.Context()) {
			api.ServeHTTP(w, r)
			return
		}
		would := answer{header: http.Header{}, status: http.StatusOK}
		api.ServeHTTP(&would, r)
		if would.status < 300 {
			writeError(w, r, &httpwire.Error{Code: access.CodeTOTPDisabled, Message: wirespec.PutKeyFileBack})
			return
		}
		maps.Copy(w.Header(), would.header)
		w.WriteHeader(would.status)
		_, _ = w.Write(would.body.Bytes()) // whoever asked may be gone
	})
}

// answer is an answer that nobody has got yet.
type answer struct {
	header http.Header
	body   bytes.Buffer
	status int
}

func (a *answer) Header() http.Header         { return a.header }
func (a *answer) Write(b []byte) (int, error) { return a.body.Write(b) }
func (a *answer) WriteHeader(status int)      { a.status = status }

// Moved says that part has changed, a topic of the store or one of wirespec's
// lists, so that each open page reads again what shows it. persons are who
// alone may see the change; none is everybody.
func (s *Server) Moved(part string, persons ...string) {
	if s.api == nil {
		return
	}
	for _, list := range wirespec.ListsOf(part) {
		s.api.Moved(list, persons...)
	}
}

// Handlers are what the HTTPS port and the plain one answer, the plain one
// leading to httpsPort.
func (s *Server) Handlers(httpsPort int) (https, plain http.Handler, err error) {
	gates := s.gates()
	secure, err1 := httpserver.HTTPSGate(gates)
	open, err2 := httpserver.HTTPGate(gates, httpsPort)
	if err := errors.Join(err1, err2); err != nil {
		return nil, nil, err
	}
	return s.port(secure), s.port(open), nil
}

// isFeed reports a request of the Torznab tree.
func isFeed(r *http.Request) bool { return feedscope.For(r.Host, r.URL.Path) != "" }

// split routes each request to its tree and arms that tree's write deadline.
func (s *Server) split(routes http.Handler) http.Handler {
	torznab := s.cfg.Torznab
	if s.cfg.Hold != "" {
		torznab = holdHandler(s.cfg.Hold)
	}
	torznab = noStore(torznab)
	torznabTimeout := s.cfg.TorznabWriteTimeout
	if torznabTimeout <= 0 {
		torznabTimeout = routeWriteTimeout
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		tree, timeout := routes, routeWriteTimeout
		if isFeed(r) {
			tree, timeout = torznab, torznabTimeout
		}
		// A recorder or a hijacked writer has no deadline to set.
		_ = http.NewResponseController(w).SetWriteDeadline(time.Now().Add(timeout))
		tree.ServeHTTP(w, r)
	})
}

// noStore marks every answer of the feed private, no-store and sends no
// referrer, as the gates mark those under its two paths: an /ab answer embeds
// the AnimeBytes passkey, and a feed named by its host has no such path.
func noStore(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "private, no-store")
		w.Header().Set("Referrer-Policy", "no-referrer")
		next.ServeHTTP(w, r)
	})
}

// gates is the one configuration of both ports' gates. What a gate refuses of
// the feed is Torznab's own error, which the arrs read only at 200.
func (s *Server) gates() httpserver.GateConfig {
	surfaces := make([]httpserver.ProtocolSurface, 0, 2)
	for _, scope := range feedscope.Names() {
		surfaces = append(surfaces, httpserver.ProtocolSurface{
			Prefix: "/" + scope, Credentials: []string{indexer.KeyParam},
			Refuse: func(w http.ResponseWriter, _ *http.Request, code errcode.Code) {
				indexer.WriteError(w, feedRefusal(code))
			},
		})
	}
	return httpserver.GateConfig{
		Certs: s.cfg.Certs, Trusted: s.cfg.Trusted, Surfaces: surfaces, Logger: s.log,
		CredentialNames: func() httpserver.CredentialNames { return s.names },
		Security:        []httpserver.SecurityOption{httpserver.WithCSP(csp), httpserver.WithReferrerPolicy("same-origin")},
		HSTS:            httpserver.HSTS{MaxAge: hstsFor},
		Errors: func(w http.ResponseWriter, r *http.Request, status int, code errcode.Code, msg string) {
			if isFeed(r) {
				indexer.WriteError(w, feedRefusal(code))
				return
			}
			s.errors(w, r, status, code, msg)
		},
	}
}

// feedRefusal words a gate's refusal for the one who set the feed's address
// up in Sonarr or Radarr.
func feedRefusal(code errcode.Code) string {
	switch code {
	case wire.CodeHostNotAllowed:
		return "seadex-scout does not answer on this address. Use its IP address in the feed URL, or add this host name to " + wire.AllowedHostsVar + " and restart."
	case wire.CodeAuthHTTPSRequired:
		return "seadex-scout answers the feed over plain HTTP only to another machine of the home network. A program on the same server takes the container's name in one Docker network, or https:// and the port of the web UI."
	}
	return "seadex-scout refuses this feed address: " + string(code)
}

// port is the chain of one port behind gate.
func (s *Server) port(gate httpserver.Middleware) http.Handler {
	return httpserver.Chain(s.handler,
		httpserver.Logging(httpserver.WithLogger(s.log), httpserver.WithSkipPaths(wirespec.Prefix+"/lists/live", wirespec.Prefix+"/lists/now"),
			httpserver.WithSkipFunc(isFeed), httpserver.WithPathFunc(routeOf),
			httpserver.WithClientIPFunc(func(r *http.Request) string {
				return httpserver.ResolveClient(r, s.cfg.Trusted.Live()...).IP.String()
			}),
			httpserver.WithRecordRouteMetric(s.cfg.Deps.RecordHTTP)),
		httpserver.Recoverer(httpserver.WithRecoverLogger(s.log), httpserver.WithRecoverResponder(func(w http.ResponseWriter, r *http.Request, _ int, _ errcode.Code, _ string) {
			setAPIPolicy(w)
			writeError(w, r, &httpwire.Error{Code: wire.CodeInternal})
		})),
		gate)
}

// routeOf names a request by the path of the pattern it matched, never by what
// the caller typed.
func routeOf(r *http.Request) string {
	return cmp.Or(r.Pattern[strings.IndexByte(r.Pattern, ' ')+1:], "(no route)")
}

// csp is the API policy, which every answer but the web UI's own carries; the
// web UI's handler replaces it with go/httpserver's SPAPolicy. No other answer
// is a page, so it gets no script, style or connect source.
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
