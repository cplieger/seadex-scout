package server

import (
	"log/slog"
	"maps"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/cplieger/access"
	"github.com/cplieger/seadex-scout/internal/wirespec"
)

// TestExactOriginCheck: a write carrying the session cookie proves its
// origin by Sec-Fetch-Site: same-origin alone, or, with no Sec-Fetch-Site,
// by an Origin equal in scheme, host and port to one access lists. Its own
// Host's origin is not listed, so neither scheme of it passes on the plain
// port. A key's write carries no cookie and is not checked.
func TestExactOriginCheck(t *testing.T) {
	f := newReadsFixture(t)
	listed, err := access.ParseOrigin("https://scout.example.com")
	if err != nil {
		t.Fatal(err)
	}
	tree := f.creds.tree()
	tree.Origins = func() []access.Origin { return []access.Origin{listed} }
	f.srv, _ = testServer(t, &Config{Log: slog.New(slog.DiscardHandler), Deps: Deps{Reads: f.rd}, Auth: tree})
	session := f.creds.ownerCaller(t)
	key, _ := f.creds.bearer(t, time.Time{}, "admin")
	for _, tc := range []struct {
		hdr     http.Header
		name    string
		as      []caller
		tls     bool
		refused bool
	}{
		{name: "same-origin", as: []caller{session}, tls: true, hdr: http.Header{"Sec-Fetch-Site": {"same-origin"}}},
		{name: "the listed origin", as: []caller{session}, tls: true, hdr: http.Header{"Origin": {"https://scout.example.com"}}},
		{name: "neither header", as: []caller{session}, tls: true, refused: true},
		{name: "its own Host over http on the plain port", as: []caller{session}, hdr: http.Header{"Origin": {"http://192.0.2.10:9118"}}, refused: true},
		{name: "its own Host over https on the plain port", as: []caller{session}, hdr: http.Header{"Origin": {"https://192.0.2.10:9118"}}, refused: true},
		{name: "another LAN address", as: []caller{session}, tls: true, hdr: http.Header{"Origin": {"https://192.0.2.20:9118"}}, refused: true},
		{name: "the listed origin over http", as: []caller{session}, tls: true, hdr: http.Header{"Origin": {"http://scout.example.com"}}, refused: true},
		{name: "same-site", as: []caller{session}, tls: true, hdr: http.Header{"Sec-Fetch-Site": {"same-site"}}, refused: true},
		{name: "none", as: []caller{session}, tls: true, hdr: http.Header{"Sec-Fetch-Site": {"none"}}, refused: true},
		{name: "cross-site with the listed origin", as: []caller{session}, tls: true, hdr: http.Header{"Sec-Fetch-Site": {"cross-site"}, "Origin": {"https://scout.example.com"}}, refused: true},
		{name: "a key with neither header", as: []caller{key}, tls: true},
		{name: "a key with the session cookie and neither header", as: []caller{key, session}, tls: true, refused: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := httptest.NewRequest(http.MethodPost, wirespec.Prefix+"/store/verify", nil)
			r.Host = "192.0.2.10:9118"
			if tc.tls {
				overTLS(r)
			}
			for _, as := range tc.as {
				as(r)
			}
			r.Header.Del("Sec-Fetch-Site")
			maps.Copy(r.Header, tc.hdr)
			w := httptest.NewRecorder()
			f.srv.Handler().ServeHTTP(w, r)
			if !tc.refused {
				if w.Code != http.StatusOK {
					t.Errorf("= %d %s, want 200", w.Code, w.Body)
				}
				return
			}
			if env := decodeEnvelope(t, w.Body); w.Code != http.StatusForbidden || env.Code != codeCrossOriginRefused {
				t.Errorf("= %d %s, want 403 cross_origin_refused", w.Code, env.Code)
			}
			if got := w.Header().Get("Cache-Control"); got != "no-store" {
				t.Errorf("the refusal's Cache-Control = %q, want no-store", got)
			}
		})
	}
}
