package server

import (
	"context"

	"github.com/cplieger/go/httpserver/v3"
)

// The variables of the ports' addresses, and what one that is not set means.
const (
	ListenVar      = "LISTEN_ADDR"
	PlainListenVar = "PLAIN_LISTEN_ADDR"
	OpsListenVar   = "OPS_LISTEN_ADDR"
	defaultAddr    = ":29300"
	defaultPlain   = ":29302"
	defaultOpsAddr = ":29301"
)

// Addrs are the ports' addresses from the raw values of the variables.
func Addrs(https, plain, ops string) httpserver.PortAddrs {
	return httpserver.PortAddrs{HTTPS: httpserver.ListenAddr(https, defaultAddr), Plain: httpserver.ListenAddr(plain, defaultPlain), Ops: OpsAddr(ops)}
}

// OpsAddr is the ops port's address from OPS_LISTEN_ADDR's raw value, which the health subcommand
// reads here too.
func OpsAddr(raw string) string { return httpserver.ListenAddr(raw, defaultOpsAddr) }

// Ops has c answer with s on the ops port.
func (s *Server) Ops(c *httpserver.PortsConfig) {
	c.Metrics, c.Healthz, c.Readyz = s.metrics, s.healthz, s.readyz
}

// Serve answers on ports until ctx ends or a port fails, and returns when no request runs any
// more. /readyz answers ready from now to the drain, outside the hold state.
func (s *Server) Serve(ctx context.Context, ports *httpserver.Ports) error {
	s.ready.Store(s.cfg.Hold == "")
	defer s.ready.Store(false)
	return ports.Run(ctx, s.Site())
}

// drain ends the lines of the live lists, which never go idle.
func (s *Server) drain(ctx context.Context) {
	s.ready.Store(false)
	if s.api == nil {
		return
	}
	if err := s.api.Shutdown(ctx); err != nil {
		s.log.Warn("live.lists.timed_out", "detail", "the lines of the live lists did not end within the time of the stop", "error", err)
	}
}
