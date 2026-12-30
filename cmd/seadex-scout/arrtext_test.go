package main

import (
	"bytes"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/cplieger/go/core/slogx/capture"
	"github.com/cplieger/seadex-scout/internal/settings"
)

// TestArrTextStaysOutOfTheLog walks each arr through the clients newArrSet
// configures, against a fake arr whose list read answers 503 with a marker
// in its body: arrapi's retry records reach the log, by their error class,
// and no record carries the arr's text. Serial (swaps slog.Default).
func TestArrTextStaysOutOfTheLog(t *testing.T) {
	const marker = "Indexer failed: https://tracker.example/rss/pk-0d1e/feed"
	for _, tc := range []struct {
		routes func() map[string]arrRoute
		conn   func(url string) *settings.Connections
		name   string
		path   string
	}{
		{
			name: "sonarr", routes: sonarr4Routes, path: "/api/v3/series",
			conn: func(url string) *settings.Connections {
				return &settings.Connections{Sonarr: settings.ArrConnection{Enabled: true, URL: settings.Address(url)}}
			},
		},
		{
			name: "radarr", routes: radarrRoutes, path: "/api/v3/movie",
			conn: func(url string) *settings.Connections {
				return &settings.Connections{Radarr: settings.ArrConnection{Enabled: true, URL: settings.Address(url)}}
			},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var out bytes.Buffer
			capture.SwapDefault(t, slog.New(slog.NewJSONHandler(&out, &slog.HandlerOptions{Level: slog.LevelDebug})))
			routes := tc.routes()
			fake := newFakeArr(t, routes)
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path != tc.path {
					fake.Config.Handler.ServeHTTP(w, r)
					return
				}
				w.Header().Set("X-Application-Version", routes["/api"].version)
				w.Header().Set("Retry-After", "1")
				w.WriteHeader(http.StatusServiceUnavailable)
				_, _ = io.WriteString(w, marker)
			}))
			t.Cleanup(srv.Close)
			a := newTestArrSet(t, tc.conn(srv.URL), &harnessKeys)

			_, failures, err := a.walker.WalkSides(t.Context(), nil)
			if err != nil || len(failures) != 1 {
				t.Fatalf("WalkSides = %v, %v; want one failed side", failures, err)
			}
			if strings.Contains(out.String(), "pk-0d1e") || strings.Contains(out.String(), "Indexer failed") {
				t.Errorf("a record carries the arr's text:\n%s", out.String())
			}
			exhausted := false
			for line := range strings.Lines(out.String()) {
				var r map[string]any
				if err := json.Unmarshal([]byte(line), &r); err != nil {
					t.Fatalf("%v in %q", err, line)
				}
				if r["msg"] == "arrapi retries exhausted" && r["error"] == "transient" && r["status"] == 503.0 {
					exhausted = true
				}
			}
			if !exhausted {
				t.Errorf("no arrapi retries exhausted record with its class and status 503:\n%s", out.String())
			}
		})
	}
}
