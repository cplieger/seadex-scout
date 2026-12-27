//go:build !seadex_scout_e2e && !noui

package webui

import (
	"net/http"

	"github.com/cplieger/go/httpserver/v3"
)

// withTestPage serves no test page in this build.
func withTestPage(spa http.Handler, _ *httpserver.SPAConfig) (http.Handler, error) { return spa, nil }
