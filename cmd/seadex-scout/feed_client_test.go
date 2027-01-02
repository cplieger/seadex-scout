package main

import (
	"bufio"
	"bytes"
	"encoding/json"
	"encoding/xml"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"slices"
	"testing"

	"github.com/cplieger/go/core/slogx/capture"
	"github.com/cplieger/go/httpserver/v3"
)

// TestFeedNamesTheCallerBehindATrustedProxy: with the listener's trusted
// proxy in front, every feed log line that names a client names the one the
// proxy forwarded, as the UI tree's lines do.
func TestFeedNamesTheCallerBehindATrustedProxy(t *testing.T) {
	const proxy, client = "192.0.2.1", "198.51.100.7"
	logs := &lockedBuffer{}
	capture.SwapDefault(t, slog.New(slog.NewJSONHandler(logs, nil)))
	keys := harnessKeys
	keys.feedKey = "test-feed-key"
	p := newPassHarness(t, newUpstreamFakes(t), harnessOptions{
		feed: true, keys: &keys, ways: &httpserver.PortSettings{TrustedProxies: []string{proxy}},
	})
	logs.take()
	r := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "http://192.0.2.10:29302/nyaa/api?t=caps&apikey=wrong", nil)
	r.RemoteAddr = proxy + ":40000"
	r.Header.Set("X-Forwarded-For", client)
	r.Header.Set("X-Forwarded-Proto", "https")
	p.serve(t, httptest.NewRecorder(), r)

	named := 0
	for sc := bufio.NewScanner(bytes.NewReader(logs.take())); sc.Scan(); {
		var line struct {
			Msg       string `json:"msg"`
			Component string `json:"component"`
			ClientIP  string `json:"client_ip"`
		}
		if json.Unmarshal(sc.Bytes(), &line) != nil || line.Component != "indexer" || line.ClientIP == "" {
			continue
		}
		named++
		if line.ClientIP != client {
			t.Errorf("the feed's %q line names %s, want the forwarded client %s", line.Msg, line.ClientIP, client)
		}
	}
	if named < 2 {
		t.Errorf("%d feed lines name a client, want the request line and the bad-key line", named)
	}
}

// TestFeedRSSAnswerCarriesTheTreeHeaders: a keyed RSS read the daemon
// answers from its snapshot, after a check published a new best, serves that
// release and carries the Torznab tree's headers: the API policy, no
// referrer and private, no-store.
func TestFeedRSSAnswerCarriesTheTreeHeaders(t *testing.T) {
	t.Parallel()
	keys := harnessKeys
	keys.feedKey = "test-feed-key"
	p := newPassHarness(t, newUpstreamFakes(t), harnessOptions{feed: true, keys: &keys})
	f := skipFixture()
	firstFullCheck(t, p, &f)
	curateNewer(t, p)
	w := httptest.NewRecorder()
	p.serve(t, w, httptest.NewRequestWithContext(t.Context(), http.MethodGet,
		"http://192.0.2.10:29302/nyaa/api?t=search&cat=2000&apikey="+keys.feedKey, nil))
	res := w.Result()
	var rss struct {
		Items []rssItem `xml:"channel>item"`
	}
	if res.StatusCode != http.StatusOK || xml.Unmarshal(w.Body.Bytes(), &rss) != nil ||
		!slices.ContainsFunc(rss.Items, func(it rssItem) bool { return it.GUID == newerTracker }) {
		t.Fatalf("the RSS read = %d %q, want an RSS answer serving %s", res.StatusCode, w.Body, newerTracker)
	}
	for k, want := range map[string]string{
		"Content-Security-Policy": "default-src 'none'; base-uri 'none'; object-src 'none'; frame-ancestors 'none'",
		"Referrer-Policy":         "no-referrer",
		"Cache-Control":           "private, no-store",
	} {
		if got := res.Header.Values(k); len(got) != 1 || got[0] != want {
			t.Errorf("%s = %q, want exactly %q", k, got, want)
		}
	}
}
