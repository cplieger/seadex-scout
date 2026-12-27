package server

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"strconv"
	"time"

	"github.com/cplieger/go/errcode"
	"github.com/cplieger/go/httpserver/v3"
	"github.com/cplieger/go/httpwire"
	"github.com/cplieger/seadex-scout/internal/wire"
)

// The product port's limits. WriteTimeout stays 0 because the event stream
// is long-lived; each tree sets its own write deadline instead.
const (
	readHeaderTimeout = 15 * time.Second
	readTimeout       = 30 * time.Second
	idleTimeout       = 120 * time.Second
	// maxHeaderBytes bounds the request line plus headers, the allocation a
	// caller can force before any authentication.
	maxHeaderBytes = 16 << 10
	shutdownGrace  = 10 * time.Second
)

// The listeners' settings, as a bind or clash error names them.
const (
	OpsListenVar    = "OPS_LISTEN_ADDR"
	DefaultOpsAddr  = ":8119"
	productPortName = "the web UI and Torznab port"
)

// OpsAddr is the ops listener's address from OPS_LISTEN_ADDR's raw value:
// edge spaces cut, and [DefaultOpsAddr] for a blank one. The daemon and the
// health subcommand both read it here.
func OpsAddr(raw string) string { return httpserver.ListenAddr(raw, DefaultOpsAddr) }

// Listeners are the bound product port and ops listener, served by
// [Listeners.Serve].
type Listeners struct {
	s       *Server
	product net.Listener
	ops     *httpserver.Ops
}

// Listen binds the product port, then the ops listener, each by httpserver's
// bind rule: a port in use is retried for 5 s, any other failure returns at
// once. The ops listener checks each Host against the app tree's policy in
// force, so a Security save reaches both listeners. The error names the
// setting and the address, or both settings when they would bind one socket.
// Nothing is left bound on an error.
func (s *Server) Listen(ctx context.Context) (*Listeners, error) {
	product := httpserver.ListenSetting{Name: productPortName, Addr: s.addr}
	if err := httpserver.CheckListenAddrs(product, httpserver.ListenSetting{Name: OpsListenVar, Addr: s.opsAddr}); err != nil {
		return nil, err
	}
	ln, err := httpserver.Listen(ctx, product)
	if err != nil {
		return nil, err
	}
	s.log.Info("seadex-scout web UI and Torznab feed listening", "addr", ln.Addr().String(), "url", uiURL(s.addr, ln.Addr().(*net.TCPAddr))) //nolint:errcheck // httpserver.Listen listens on TCP
	ops, err := httpserver.ListenOps(ctx, httpserver.OpsConfig{
		Metrics:      s.metrics,
		Healthz:      s.healthz,
		Readyz:       s.readyz,
		Errors:       s.opsError,
		HostPolicy:   func() *httpserver.HostPolicy { return s.hosts.cur.Load().policy },
		Logger:       s.log,
		Setting:      OpsListenVar,
		HostsSetting: wire.AllowedHostsVar,
		Addr:         s.opsAddr,
	})
	if err != nil {
		return nil, errors.Join(err, ln.Close())
	}
	s.log.Info("seadex-scout /healthz, /readyz and /metrics listening", "addr", ops.Addr().String())
	return &Listeners{s: s, product: ln, ops: ops}, nil
}

// ProductAddr is the product port's bound address.
func (l *Listeners) ProductAddr() net.Addr { return l.product.Addr() }

// OpsAddr is the ops listener's bound address.
func (l *Listeners) OpsAddr() net.Addr { return l.ops.Addr() }

// Serve serves both listeners until ctx ends, then drains the product port
// within its grace and stops the ops listener last, so /healthz answers
// through the drain. /readyz answers ready from now to the drain, outside
// the hold state. It returns once both have stopped.
func (l *Listeners) Serve(ctx context.Context) error {
	srv := httpserver.New(l.s.handler)
	srv.ReadHeaderTimeout = readHeaderTimeout
	srv.ReadTimeout = readTimeout
	srv.IdleTimeout = idleTimeout
	srv.MaxHeaderBytes = maxHeaderBytes
	// The open event streams never go idle, so Shutdown would wait out its
	// grace on them unless the feed ends them as the shutdown starts.
	if l.s.live != nil {
		srv.RegisterOnShutdown(l.s.stopLive)
	}
	l.s.ready.Store(!l.s.hold)
	notReady := httpserver.WithPreDrain(func(context.Context) { l.s.ready.Store(false) })
	err := httpserver.RunWithOps(ctx, l.ops, httpserver.Served{
		Server: srv, Listener: l.product, Options: []httpserver.RunOption{httpserver.WithShutdownGrace(shutdownGrace), notReady},
	})
	if err != nil {
		return fmt.Errorf("server: %w", err)
	}
	return nil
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

// opsError answers the ops listener's own refusals in the error envelope,
// a host refusal with the app tree's remedy for this mode.
func (s *Server) opsError(w http.ResponseWriter, r *http.Request, _ int, code errcode.Code, _ string) {
	setAPIPolicy(w)
	switch code {
	case wire.CodeNotFound:
		writeError(w, r, &httpwire.Error{Code: wire.CodeNotFound, Message: "no such route"})
	case wire.CodeMethodNotAllowed:
		writeError(w, r, &httpwire.Error{Code: wire.CodeMethodNotAllowed, Message: r.Method + " is not allowed here"})
	case wire.CodeHostNotAllowed:
		writeError(w, r, &httpwire.Error{Code: wire.CodeHostNotAllowed, Message: s.hosts.refusal})
	default:
		writeError(w, r, &httpwire.Error{Code: wire.CodeInternal})
	}
}

func (s *Server) stopLive() {
	ctx, cancel := context.WithTimeout(context.Background(), shutdownGrace)
	defer cancel()
	if err := s.live.Shutdown(ctx); err != nil {
		s.log.Warn("the event streams did not end within the shutdown grace", "err", err)
	}
}

// uiURL is the address a browser opens, for the start line: addr's host with
// the bound port, and localhost for an address with no host, which listens on
// every interface. addr is one Listen bound, so it splits.
func uiURL(addr string, bound *net.TCPAddr) string {
	host, _, _ := net.SplitHostPort(addr)
	if host == "" {
		host = "localhost"
	}
	return "http://" + net.JoinHostPort(host, strconv.Itoa(bound.Port)) + "/"
}
