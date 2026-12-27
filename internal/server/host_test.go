package server

import (
	"log/slog"
	"net/http"
	"testing"

	"github.com/cplieger/go/slogx/capture"
)

const hostRefusalLine = "httpserver: host not allowed"

func TestHostRefusalLogsOneWarn(t *testing.T) {
	plain := func(log *slog.Logger) *Server {
		s, _ := hostsServer(t, &Config{Log: log}, HostsConfig{PublicURL: "https://seadex.example.com"})
		return s
	}
	for _, tc := range []struct {
		name, target, remedy string
		server               func(*slog.Logger) *Server
	}{
		{"a UI route", "/library", hostNotAllowedMessage, plain},
		{"an API route", "/api/v1/openapi.json", hostNotAllowedMessage, plain},
	} {
		t.Run(tc.name, func(t *testing.T) {
			log, rec := capture.New()
			w := serve(tc.server(log).Handler(), http.MethodGet, "rebind.example", tc.target, nil)
			if w.Code != http.StatusForbidden {
				t.Fatalf("GET %s from rebind.example = %d, want 403", tc.target, w.Code)
			}
			if env := decodeEnvelope(t, w.Body); env.Message != tc.remedy {
				t.Errorf("refusal message = %q, want %q", env.Message, tc.remedy)
			}
			var refusals []slog.Record
			accessID := ""
			for _, r := range rec.Records() {
				switch r.Message {
				case hostRefusalLine:
					refusals = append(refusals, r)
				case "http":
					accessID = recordAttr(r, "request_id")
				}
			}
			if len(refusals) != 1 {
				t.Fatalf("GET %s logged %d %q lines, want 1: %v", tc.target, len(refusals), hostRefusalLine, rec.Messages())
			}
			got := refusals[0]
			if got.Level != slog.LevelWarn {
				t.Errorf("refusal level = %v, want WARN", got.Level)
			}
			for key, want := range map[string]string{
				"reason": "host not in allowlist",
				"host":   "rebind.example",
				"remote": "192.0.2.1:1234",
			} {
				if v := recordAttr(got, key); v != want {
					t.Errorf("refusal %s = %q, want %q", key, v, want)
				}
			}
			if id := recordAttr(got, "request_id"); id == "" || id != accessID {
				t.Errorf("refusal request_id = %q, want the access line's %q", id, accessID)
			}
		})
	}
	t.Run("the ops listener", func(t *testing.T) {
		log, rec := capture.New()
		_, ops, _ := serveListeners(t, &Config{Log: log, Hosts: NewHosts(HostsConfig{PublicURL: "https://seadex.example.com", Log: log})})
		if a := overTCP(t, ops, "rebind.example", http.MethodGet, "/metrics"); a.code != http.StatusForbidden {
			t.Fatalf("GET /metrics from rebind.example on the ops listener = %d, want 403", a.code)
		}
		if n := rec.CountExact(hostRefusalLine); n != 1 {
			t.Errorf("GET /metrics logged %d %q lines, want 1: %v", n, hostRefusalLine, rec.Messages())
		}
		if n := rec.CountLevel(slog.LevelWarn, hostRefusalLine); n != 1 {
			t.Errorf("WARN %q lines = %d, want 1: %v", hostRefusalLine, n, rec.Messages())
		}
	})
	t.Run("an admitted host logs no refusal", func(t *testing.T) {
		log, rec := capture.New()
		h := plain(log).Handler()
		for _, host := range []string{"192.0.2.10:9118", "localhost:9118", "seadex.example.com"} {
			serve(h, http.MethodGet, host, "/api/v1/openapi.json", nil)
		}
		if n := rec.CountExact(hostRefusalLine); n != 0 {
			t.Errorf("admitted requests logged %d refusals", n)
		}
	})
}

func recordAttr(r slog.Record, key string) string {
	v := ""
	r.Attrs(func(a slog.Attr) bool {
		if a.Key == key {
			v = a.Value.String()
			return false
		}
		return true
	})
	return v
}
