package server

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"strconv"
	"sync"
	"time"

	"github.com/cplieger/go/core/errcode"
	"github.com/cplieger/go/httpserver/v3"
	"github.com/cplieger/go/httpwire"
	"github.com/cplieger/seadex-scout/internal/wire"
)

// The product ports' limits. WriteTimeout stays 0 because a line of the
// live lists is long-lived; each tree sets its own write deadline instead.
const (
	readHeaderTimeout = 15 * time.Second
	readTimeout       = 30 * time.Second
	idleTimeout       = 120 * time.Second
	// maxHeaderBytes bounds the request line plus headers, the allocation a
	// caller can force before any authentication.
	maxHeaderBytes = 16 << 10
	// shutdownGrace is what a request has to end in once the shutdown starts,
	// and cutOffWait what one then cut off has: together well below the 10 s
	// Docker gives the whole stop.
	shutdownGrace = 3 * time.Second
	cutOffWait    = 2 * time.Second
	// hstsFor is the shortest time httpserver's gates take.
	hstsFor = 365 * 24 * time.Hour
)

// The listeners' settings, as a bind or clash error names them, and their
// defaults.
const (
	ListenVar      = "LISTEN_ADDR"
	PlainListenVar = "PLAIN_LISTEN_ADDR"
	OpsListenVar   = "OPS_LISTEN_ADDR"
	defaultAddr    = ":9119"
	defaultPlain   = ":9118"
	defaultOpsAddr = ":8119"
)

// OpsAddr is the ops listener's address from OPS_LISTEN_ADDR's raw value:
// edge spaces cut, and [defaultOpsAddr] for a blank one. The daemon and the
// health subcommand both read it here.
func OpsAddr(raw string) string { return httpserver.ListenAddr(raw, defaultOpsAddr) }

// Listeners are the bound ports, served by [Listeners.Serve].
type Listeners struct {
	s            *Server
	ops          *httpserver.Ops
	https, plain httpserver.Served
	// running is read-locked by each request of the product ports while it runs.
	running sync.RWMutex
}

// Listen binds the HTTPS port, the plain one and the ops listener, each by
// httpserver's bind rule: a port in use is retried for 5 s, any other failure
// returns at once. The error names the setting, or both settings when two
// would bind one socket. Nothing is left bound on an error.
func (s *Server) Listen(ctx context.Context) (l *Listeners, err error) {
	setting := func(name, addr, fallback string) httpserver.ListenSetting {
		return httpserver.ListenSetting{Name: name, Addr: httpserver.ListenAddr(addr, fallback)}
	}
	https, plain, ops := setting(ListenVar, s.cfg.Addr, defaultAddr), setting(PlainListenVar, s.cfg.PlainAddr, defaultPlain), setting(OpsListenVar, s.cfg.OpsAddr, defaultOpsAddr)
	if clash := httpserver.CheckListenAddrs(https, plain, ops); clash != nil {
		return nil, &PortError{Err: clash}
	}
	l = &Listeners{s: s}
	defer func() {
		if err != nil {
			err = errors.Join(err, l.close())
			l = nil
		}
	}()
	if l.https.Listener, err = httpserver.ListenTLS(ctx, https, s.cfg.Certs); err != nil {
		return l, &PortError{Err: err}
	}
	if l.plain.Listener, err = httpserver.Listen(ctx, plain); err != nil {
		return l, &PortError{Err: err}
	}
	port := l.https.Listener.Addr().(*net.TCPAddr).Port //nolint:errcheck // httpserver.ListenTLS listens on TCP
	secure, open, err := s.Handlers(port)
	if err != nil {
		return l, err
	}
	l.https.Server, l.plain.Server = productServer(l.counted(secure)), productServer(l.counted(open))
	s.log.Info("seadex-scout web UI and API listening", "addr", l.https.Listener.Addr().String(), "url", uiURL(https.Addr, port))
	s.log.Info("seadex-scout Torznab feed listening over plain HTTP", "addr", l.plain.Listener.Addr().String())
	l.ops, err = httpserver.ListenOps(ctx, httpserver.OpsConfig{
		Metrics: s.metrics, Healthz: s.healthz, Readyz: s.readyz, Errors: opsError, Logger: s.log,
		Setting: ops.Name, Addr: ops.Addr, Hosts: s.cfg.Hosts, HostsSetting: wire.AllowedHostsVar,
	})
	if err != nil {
		return l, &PortError{Err: err}
	}
	s.log.Info("seadex-scout /healthz, /readyz and /metrics listening", "addr", l.ops.Addr().String())
	return l, nil
}

// PortError is a port that does not open. Its text is the library's, which names the
// variable of the port and a fixed reason, never what stands in the variable.
type PortError struct{ Err error }

func (e *PortError) Error() string { return e.Err.Error() }
func (e *PortError) Unwrap() error { return e.Err }

func (l *Listeners) close() error {
	var errs []error
	for _, s := range []httpserver.Served{l.https, l.plain} {
		if s.Listener != nil {
			errs = append(errs, s.Listener.Close())
		}
	}
	return errors.Join(errs...)
}

func productServer(h http.Handler) *http.Server {
	srv := httpserver.New(h)
	srv.ReadHeaderTimeout, srv.ReadTimeout, srv.WriteTimeout = readHeaderTimeout, readTimeout, 0
	srv.IdleTimeout, srv.MaxHeaderBytes = idleTimeout, maxHeaderBytes
	return srv
}

// Addr is the HTTPS port's bound address.
func (l *Listeners) Addr() net.Addr { return l.https.Listener.Addr() }

// PlainAddr is the plain port's bound address.
func (l *Listeners) PlainAddr() net.Addr { return l.plain.Listener.Addr() }

// OpsAddr is the ops listener's bound address.
func (l *Listeners) OpsAddr() net.Addr { return l.ops.Addr() }

// Serve serves the ports until ctx ends, then drains the product ports
// within their grace and stops the ops listener last, so /healthz answers
// through the drain. /readyz answers ready from now to the drain, outside
// the hold state. It returns once all have stopped and no request runs any
// more: one that outlasts the grace is cut off.
func (l *Listeners) Serve(ctx context.Context) error {
	// The lines of the live lists never go idle, so Shutdown would wait out its
	// grace on them unless they end as the shutdown starts.
	if l.s.api != nil {
		l.https.Server.RegisterOnShutdown(l.s.endLines)
	}
	l.s.ready.Store(l.s.cfg.Hold == "")
	options := []httpserver.RunOption{
		httpserver.WithShutdownGrace(shutdownGrace),
		httpserver.WithPreDrain(func(context.Context) { l.s.ready.Store(false) }),
	}
	l.https.Options, l.plain.Options = options, options
	err := httpserver.RunWithOps(ctx, l.ops, l.https, l.plain)
	if err != nil {
		err = fmt.Errorf("server: %w", err)
		for _, s := range []*http.Server{l.https.Server, l.plain.Server} {
			_ = s.Close() // ends each request's context
		}
	}
	idle := make(chan struct{})
	go func() {
		l.running.Lock()
		close(idle)
	}()
	select {
	case <-idle:
	case <-time.After(cutOffWait):
		l.s.log.Warn("a request still runs after it was cut off; the shutdown goes on")
	}
	return err
}

func (l *Listeners) counted(h http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		l.running.RLock()
		defer l.running.RUnlock()
		h.ServeHTTP(w, r)
	})
}

// OpsHandler answers the ops listener's three routes as ListenOps routes
// them, without the listener's host check, logging and recoverer.
func (s *Server) OpsHandler() http.Handler {
	mux := http.NewServeMux()
	mux.Handle("GET /healthz", s.healthz)
	mux.Handle("GET /readyz", s.readyz)
	mux.Handle("GET /metrics", s.metrics)
	return mux
}

// opsError answers the ops listener's own refusals in the error envelope.
func opsError(w http.ResponseWriter, r *http.Request, _ int, code errcode.Code, _ string) {
	setAPIPolicy(w)
	switch code {
	case wire.CodeNotFound:
		writeError(w, r, &httpwire.Error{Code: wire.CodeNotFound, Message: "no such route"})
	case wire.CodeMethodNotAllowed:
		writeError(w, r, &httpwire.Error{Code: wire.CodeMethodNotAllowed, Message: "this method is not allowed here"})
	case wire.CodeHostNotAllowed:
		writeError(w, r, &httpwire.Error{Code: wire.CodeHostNotAllowed, Message: "seadex-scout does not answer on this address"})
	default:
		writeError(w, r, &httpwire.Error{Code: wire.CodeInternal})
	}
}

func (s *Server) endLines() {
	ctx, cancel := context.WithTimeout(context.Background(), shutdownGrace)
	defer cancel()
	if err := s.api.Shutdown(ctx); err != nil {
		s.log.Warn("the lines of the live lists did not end within the shutdown grace", "err", err)
	}
}

// uiURL is the address a browser opens, for the start line: addr's host with
// the bound port, and localhost for an address with no host, which listens on
// every interface. addr is one Listen bound, so it splits.
func uiURL(addr string, port int) string {
	host, _, _ := net.SplitHostPort(addr)
	if host == "" {
		host = "localhost"
	}
	return "https://" + net.JoinHostPort(host, strconv.Itoa(port)) + "/"
}
