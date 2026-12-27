//go:build seadex_scout_e2e && !noui

package webui

import (
	"io/fs"
	"net/http"
	"os"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/cplieger/go/httpserver/v3"
)

const requireBundleEnv = "SEADEX_SCOUT_REQUIRE_BUNDLE"

func TestE2EEmptyPage(t *testing.T) {
	w := get(uiHandler(t, builtTree(t)), http.MethodGet, e2eEmptyPath)
	if w.Code != http.StatusOK {
		t.Fatalf("GET %s = %d %s, want 200", e2eEmptyPath, w.Code, w.Body)
	}
	body := w.Body.String()
	for _, want := range []string{
		`<html class="cp" lang="en"`,
		`<title>`,
		`<main`,
		`<script src="/` + builtPrepaint + `"></script>`,
		`<link rel="stylesheet" href="/` + builtStyle + `">`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("page lacks %s:\n%s", want, body)
		}
	}
	if strings.Index(body, builtPrepaint) > strings.Index(body, builtStyle) {
		t.Error("the prepaint script must come before the stylesheet")
	}
	for header, want := range map[string]string{"Content-Type": "text/html; charset=utf-8", "Cache-Control": "no-store"} {
		if got := w.Header().Get(header); got != want {
			t.Errorf("%s = %q, want %q", header, got, want)
		}
	}
	policy, err := httpserver.SPAPolicy(nil)
	if err != nil {
		t.Fatal(err)
	}
	if got := w.Header().Get("Content-Security-Policy"); got != policy {
		t.Errorf("CSP = %q, want the SPA policy %q", got, policy)
	}
	if err := httpserver.CheckShell(w.Body.Bytes()); err != nil {
		t.Error(err)
	}
}

func TestE2EEmptyPageRefusesAnotherMethodThroughTheResponder(t *testing.T) {
	w := get(uiHandler(t, builtTree(t)), http.MethodPost, e2eEmptyPath)
	wantResponderRefusal(t, "POST "+e2eEmptyPath, w, http.StatusMethodNotAllowed, "method_not_allowed")
}

func TestE2EEmptyPageTakesThePagesPolicy(t *testing.T) {
	c := spaConfig(builtTree(t), testResponder, quietLog())
	c.CSPAdd = map[string][]string{"media-src": {"blob:"}}
	h := configHandler(t, &c)
	page := get(h, http.MethodGet, "/library").Header().Get("Content-Security-Policy")
	if !strings.Contains(page, "media-src 'self' blob:") {
		t.Fatalf("/library CSP = %q, want CSPAdd's media-src in it", page)
	}
	if got := get(h, http.MethodGet, e2eEmptyPath).Header().Get("Content-Security-Policy"); got != page {
		t.Errorf("%s CSP = %q, want /library's %q", e2eEmptyPath, got, page)
	}
}

// /e2e/empty is no page pattern, so an unbuilt bundle answers it 404
// not_found, where a page path answers 503 ui_unbuilt.
func TestE2EEmptyPageWithoutABundle(t *testing.T) {
	h := uiHandler(t, fstest.MapFS{".gitignore": {Data: []byte("*\n!.gitignore\n")}})
	wantResponderRefusal(t, "GET "+e2eEmptyPath+" unbuilt", get(h, http.MethodGet, e2eEmptyPath), http.StatusNotFound, "not_found")
}

// TestE2EEmptyPageOverTheEmbeddedBundle runs over the tree go:embed shipped.
// A clean checkout embeds no bundle, so the test skips there. The image build
// runs it after go generate with requireBundleEnv set, which turns a missing
// bundle into a failure.
func TestE2EEmptyPageOverTheEmbeddedBundle(t *testing.T) {
	b, found, err := httpserver.ReadBundle(embedded())
	if err != nil {
		t.Fatal(err)
	}
	if !found {
		if os.Getenv(requireBundleEnv) != "" {
			t.Fatalf("the e2e build embeds no bundle, and %s makes it mandatory: run go generate ./internal/webui/... first", requireBundleEnv)
		}
		t.Skipf("no bundle embedded: run go generate ./internal/webui/... first; the image build runs this test with %s=1", requireBundleEnv)
	}
	w := get(uiHandler(t, embedded()), http.MethodGet, e2eEmptyPath)
	if w.Code != http.StatusOK {
		t.Fatalf("GET %s = %d", e2eEmptyPath, w.Code)
	}
	for _, e := range b.Entries {
		if (e.Name == "prepaint" && e.Kind == httpserver.BundleClassic) || (e.Name == "app" && e.Kind == httpserver.BundleStyle) {
			if !strings.Contains(w.Body.String(), `"/`+e.Path+`"`) {
				t.Errorf("the page does not name %s %s as /%s", e.Kind, e.Name, e.Path)
			}
			if _, err := fs.Stat(embedded(), e.Path); err != nil {
				t.Error(err)
			}
		}
	}
}
