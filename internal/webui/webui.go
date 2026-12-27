//go:build !noui

// Package webui is the web UI: the embedded client bundle and its pages,
// served by go/httpserver's SPA. The client reaches the app only through the
// API's /api/ routes, and every refusal on a UI path answers through the
// responder the caller passes, so this package writes no error body itself.
package webui

import (
	"embed"
	"io/fs"
	"log/slog"
	"net/http"

	"github.com/cplieger/go/httpserver/v3"
)

//go:embed all:dist
var tree embed.FS

// embedded is the bundle this binary embeds; a build that ran no bundle
// embeds only the tree's keep file, and every page answers ui_unbuilt.
func embedded() fs.FS {
	sub, err := fs.Sub(tree, "dist")
	if err != nil {
		panic(err)
	}
	return sub
}

func spaConfig(assets fs.FS, errs httpserver.ErrorResponder, log *slog.Logger) httpserver.SPAConfig {
	return httpserver.SPAConfig{Assets: assets, Errors: errs, Logger: log, APIPrefix: APIPrefix, Pages: Pages}
}

func newHandler(c *httpserver.SPAConfig) (http.Handler, error) {
	spa, err := httpserver.SPA(*c)
	if err != nil {
		return nil, err
	}
	return withTestPage(spa, c)
}

// Handler serves the embedded bundle's pages and assets for the app tree's
// "/", answering every refusal on a UI path through errs. Its error is a
// bundle that does not read, a build defect the caller fails its start on.
func Handler(errs httpserver.ErrorResponder, log *slog.Logger) (http.Handler, error) {
	c := spaConfig(embedded(), errs, log)
	return newHandler(&c)
}
