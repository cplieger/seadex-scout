//go:build !noui

package webui

import (
	"cmp"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io/fs"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/cplieger/go/httpserver/v3"
	"github.com/cplieger/go/httpserver/v3/httpservertest"
)

const (
	builtApp      = "assets/app-5WQ3RUJN.js"
	builtStyle    = "assets/app-JD2QMK7C.css"
	builtPrepaint = "assets/prepaint-LM2P6Q4X.js"
	// olderApp is an earlier build's module, still in the tree and in a
	// legacy assets.json but not in bundle.json.
	olderApp = "assets/app-OLDBUILD.js"
)

const builtIndex = `<!doctype html><html class="cp" lang="en"><head><meta charset="utf-8"><title>seadex-scout</title>` +
	`<script src="/` + builtPrepaint + `"></script><link rel="stylesheet" href="/` + builtStyle + `">` +
	`<script type="module" src="/` + builtApp + `"></script></head><body></body></html>`

const builtLogin = `<!doctype html><html class="cp" lang="en"><head><meta charset="utf-8"><title>Sign in · seadex-scout</title>` +
	`<script src="/` + builtPrepaint + `"></script><link rel="stylesheet" href="/` + builtStyle + `">` +
	`<script type="module" src="/` + builtApp + `"></script></head><body></body></html>`

// builtTree is a webbundle output tree: bundle.json listing the shells and
// this build's assets, beside an older build's file it does not list.
func builtTree(t *testing.T) fstest.MapFS {
	t.Helper()
	files := map[string]string{
		"index.html":   builtIndex,
		"sign-in.html": builtLogin,
		builtApp:       "export {};\n",
		builtStyle:     ":root{color-scheme:light dark}\n",
		builtPrepaint:  "document.documentElement.dataset.theme=\"light\";\n",
		olderApp:       "export const old = 1;\n",
		".gitignore":   "*\n!.gitignore\n",
		"assets.json":  `{"app.js":"` + olderApp + `"}`,
	}
	tree := fstest.MapFS{}
	for name, body := range files {
		tree[name] = &fstest.MapFile{Data: []byte(body)}
	}
	b := httpserver.Bundle{
		Files: map[string]string{},
		Entries: []httpserver.BundleEntry{
			{Name: "app", Kind: httpserver.BundleModule, Path: builtApp},
			{Name: "app", Kind: httpserver.BundleStyle, Path: builtStyle},
			{Name: "prepaint", Kind: httpserver.BundleClassic, Path: builtPrepaint},
		},
	}
	for _, name := range []string{"index.html", "sign-in.html", builtApp, builtStyle, builtPrepaint} {
		sum := sha256.Sum256([]byte(files[name]))
		b.Files[name] = hex.EncodeToString(sum[:])
	}
	raw, err := json.Marshal(b)
	if err != nil {
		t.Fatal(err)
	}
	tree[httpserver.BundlePath] = &fstest.MapFile{Data: raw}
	return tree
}

func quietLog() *slog.Logger { return slog.New(slog.DiscardHandler) }

func uiHandler(t *testing.T, tree fs.FS) http.Handler {
	t.Helper()
	c := spaConfig(tree, testResponder, quietLog())
	return configHandler(t, &c)
}

func configHandler(t *testing.T, c *httpserver.SPAConfig) http.Handler {
	t.Helper()
	h, err := newHandler(c)
	if err != nil {
		t.Fatalf("newHandler: %v", err)
	}
	return h
}

func get(h http.Handler, method, target string, header ...string) *httptest.ResponseRecorder {
	r := httptest.NewRequest(method, target, http.NoBody)
	for i := 0; i+1 < len(header); i += 2 {
		r.Header.Set(header[i], header[i+1])
	}
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	return w
}

func TestOlderBuildAssetIsNotFound(t *testing.T) {
	w := get(uiHandler(t, builtTree(t)), http.MethodGet, "/"+olderApp)
	wantResponderRefusal(t, "GET /"+olderApp, w, http.StatusNotFound, "not_found")
}

func TestBundleManifestDecidesWhatIsServed(t *testing.T) {
	h := uiHandler(t, builtTree(t))
	w := get(h, http.MethodGet, "/"+builtApp)
	if w.Code != http.StatusOK || w.Body.String() != "export {};\n" {
		t.Errorf("GET /%s = %d %q, want 200 with the listed file", builtApp, w.Code, w.Body)
	}
	if got := w.Header().Get("Cache-Control"); got != "public, max-age=31536000, immutable" {
		t.Errorf("GET /%s Cache-Control = %q, want immutable", builtApp, got)
	}
	if w := get(h, http.MethodGet, "/assets.json"); w.Code != http.StatusNotFound || strings.Contains(w.Body.String(), olderApp) {
		t.Errorf("GET /assets.json = %d %q, want 404: only bundle.json decides what is served", w.Code, w.Body)
	}
}

// wildcard is a page pattern's {name} segment; samplePath fills each with one
// value, so every row of Pages is requested.
var wildcard = regexp.MustCompile(`\{[^}]+\}`)

func samplePath(pattern string) string {
	return wildcard.ReplaceAllString(strings.TrimSuffix(pattern, "{$}"), "x")
}

func TestClientPathAnswersItsShell(t *testing.T) {
	h := uiHandler(t, builtTree(t))
	shells := map[string]string{"index.html": builtIndex, "sign-in.html": builtLogin}
	targets := map[string]string{"/library?need=any": "index.html", "/sign-in?next=%2F": "sign-in.html"}
	for _, p := range Pages {
		targets[samplePath(p.Pattern)] = cmp.Or(p.Shell, "index.html")
	}
	for target, shell := range targets {
		w := get(h, http.MethodGet, target)
		if w.Code != http.StatusOK || w.Body.String() != shells[shell] {
			t.Errorf("GET %s = %d %q, want 200 with %s", target, w.Code, w.Body, shell)
		}
	}
}

func TestRefusalsAnswerThroughThePassedResponder(t *testing.T) {
	h := uiHandler(t, builtTree(t))
	wantResponderRefusal(t, "GET /assets/app-MISSING0.js", get(h, http.MethodGet, "/assets/app-MISSING0.js"), http.StatusNotFound, "not_found")
	wantResponderRefusal(t, "POST /library", get(h, http.MethodPost, "/library"), http.StatusMethodNotAllowed, "method_not_allowed")
	wantResponderRefusal(t, "same-origin POST /library", get(h, http.MethodPost, "/library", "Sec-Fetch-Site", "same-origin"),
		http.StatusMethodNotAllowed, "method_not_allowed")
	wantResponderRefusal(t, "cross-site POST /library", get(h, http.MethodPost, "/library", "Sec-Fetch-Site", "cross-site"),
		http.StatusMethodNotAllowed, "method_not_allowed")
	wantResponderRefusal(t, "GET /"+builtApp+" If-Match another tag", get(h, http.MethodGet, "/"+builtApp, "If-Match", `"another"`),
		http.StatusPreconditionFailed, "precondition_failed")

	unbuilt := uiHandler(t, fstest.MapFS{".gitignore": {Data: []byte("*\n!.gitignore\n")}})
	wantResponderRefusal(t, "GET /library unbuilt", get(unbuilt, http.MethodGet, "/library"), http.StatusServiceUnavailable, "ui_unbuilt")
}

func TestServesTheBundleAsSPAMust(t *testing.T) {
	c := spaConfig(builtTree(t), nil, quietLog())
	httpservertest.CheckSPA(t, configHandler(t, &c), c)
}

// Every page the binary embeds, and every shell webbundle builds them from,
// holds no inline script, style or event handler, so the fixed SPA policy
// admits it.
func TestEveryPagePassesTheShellCheck(t *testing.T) {
	built, err := fs.Glob(embedded(), "*.html")
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range built {
		body, err := fs.ReadFile(embedded(), name)
		if err != nil {
			t.Fatal(err)
		}
		if err := httpserver.CheckShell(body); err != nil {
			t.Errorf("embedded %s: %v", name, err)
		}
	}
	sources, err := filepath.Glob(filepath.Join("..", "..", "web", "*.html"))
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, p := range sources {
		names = append(names, filepath.Base(p))
		body, err := os.ReadFile(p)
		if err != nil {
			t.Fatal(err)
		}
		if err := httpserver.CheckShell(body); err != nil {
			t.Errorf("web/%s: %v", filepath.Base(p), err)
		}
	}
	if want := []string{"index.html", "sign-in.html"}; !slices.Equal(names, want) {
		t.Errorf("web shells = %q, want %q", names, want)
	}
}
