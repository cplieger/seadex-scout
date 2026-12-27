//go:build noui

// Package webui is the web UI; this headless build compiles none of it.
package webui

import (
	"log/slog"
	"net/http"

	"github.com/cplieger/go/httpserver/v3"
)

// Handler is nil in a noui build, so the app tree mounts nothing at "/" and
// every path off the API answers its unmatched-route 404.
func Handler(httpserver.ErrorResponder, *slog.Logger) (http.Handler, error) { return nil, nil }
