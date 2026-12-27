//go:build seadex_scout_e2e && !noui

package webui

import (
	"bytes"
	"html/template"
	"net/http"

	"github.com/cplieger/go/httpserver/v3"
)

// e2eEmptyPath is the e2e build's empty page: the shell's head over the
// embedded bundle and an empty main, for a spec that needs a page and no
// screen.
const e2eEmptyPath = "/e2e/empty"

var e2eEmptyPage = template.Must(template.New("empty").Parse(`<!doctype html>
<html class="cp" lang="en">
<head>
<meta charset="utf-8">
<meta name="viewport" content="width=device-width, initial-scale=1">
<title>seadex-scout</title>
<script src="/{{.Prepaint}}"></script>
<link rel="stylesheet" href="/{{.Style}}">
</head>
<body>
<main></main>
</body>
</html>
`))

// withTestPage answers e2eEmptyPath's GET and HEAD with no principal under
// the policy spa answers c's pages with, and passes every other request to
// spa. It needs a bundle naming the prepaint script and the app stylesheet;
// without one, /e2e/empty is no page: SPA answers it as any path no page
// matches.
func withTestPage(spa http.Handler, c *httpserver.SPAConfig) (http.Handler, error) {
	b, found, err := httpserver.ReadBundle(c.Assets)
	if err != nil || !found {
		return spa, err
	}
	prepaint, style := pageEntries(&b)
	if prepaint == "" || style == "" {
		return spa, nil
	}
	policy, err := httpserver.SPAPolicy(c.CSPAdd)
	if err != nil {
		return nil, err
	}
	var page bytes.Buffer
	if err := e2eEmptyPage.Execute(&page, struct{ Prepaint, Style string }{prepaint, style}); err != nil {
		return nil, err
	}
	body := page.Bytes()
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != e2eEmptyPath || (r.Method != http.MethodGet && r.Method != http.MethodHead) {
			spa.ServeHTTP(w, r)
			return
		}
		h := w.Header()
		h.Set("Content-Security-Policy", policy)
		h.Set("Content-Type", "text/html; charset=utf-8")
		h.Set("Cache-Control", "no-store")
		if r.Method == http.MethodGet {
			_, _ = bytes.NewReader(body).WriteTo(w)
		}
	}), nil
}

// pageEntries is b's prepaint script and app stylesheet paths, each empty
// when b names none.
func pageEntries(b *httpserver.Bundle) (prepaint, style string) {
	for _, e := range b.Entries {
		switch {
		case e.Name == "prepaint" && e.Kind == httpserver.BundleClassic:
			prepaint = e.Path
		case e.Name == "app" && e.Kind == httpserver.BundleStyle:
			style = e.Path
		}
	}
	return prepaint, style
}
