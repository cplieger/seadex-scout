//go:build !seadex_scout_e2e && !noui

package webui

import (
	"net/http"
	"testing"
)

// The release build serves no test page: its path is no page, so it answers
// the default shell with 404.
func TestNoE2EPageInTheReleaseBuild(t *testing.T) {
	w := get(uiHandler(t, builtTree(t)), http.MethodGet, "/e2e/empty")
	if w.Code != http.StatusNotFound || w.Body.String() != builtIndex {
		t.Errorf("GET /e2e/empty = %d %q, want 404 with index.html", w.Code, w.Body)
	}
}
