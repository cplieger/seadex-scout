package indexer

import (
	"bufio"
	"bytes"
	"encoding/json"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"testing"
)

// TestFeedNamesTheCallerOverTheTrustedProxies: behind a trusted proxy, the
// request log, the bad-key refusal line and the request record all name the
// client the proxy forwarded, as the UI tree does; an untrusted peer's
// forwarding header names nobody, so all three name the peer.
func TestFeedNamesTheCallerOverTheTrustedProxies(t *testing.T) {
	const proxy, client, other = "192.0.2.1", "198.51.100.7", "203.0.113.9"
	var buf bytes.Buffer
	sink := &sinkRecorder{}
	ix := New(&Config{
		Keys: envKey("k"), Feed: servedEmpty(), Requests: sink, Live: live(nyaaOnly),
		TrustedProxies: []netip.Prefix{netip.MustParsePrefix(proxy + "/32")},
	}, slog.New(slog.NewJSONHandler(&buf, nil)), nil)
	for peer, want := range map[string]string{proxy: client, other: other} {
		buf.Reset()
		r := httptest.NewRequest(http.MethodGet, "http://192.0.2.10:9118/nyaa?t=caps&apikey=wrong", nil)
		r.RemoteAddr = peer + ":40000"
		r.Header.Set("X-Forwarded-For", client)
		ix.Handler().ServeHTTP(httptest.NewRecorder(), r)
		recs := sink.records()
		if len(recs) == 0 || recs[len(recs)-1].Client != want {
			t.Errorf("from %s, the request records are %+v, want the last naming %s", peer, recs, want)
		}
		named := map[string]string{}
		for sc := bufio.NewScanner(&buf); sc.Scan(); {
			var line struct {
				Msg      string `json:"msg"`
				ClientIP string `json:"client_ip"`
			}
			if json.Unmarshal(sc.Bytes(), &line) == nil && line.ClientIP != "" {
				named[line.Msg] = line.ClientIP
			}
		}
		for _, msg := range []string{"http", "indexer request rejected"} {
			if named[msg] != want {
				t.Errorf("from %s, the %q line names %q, want %s (lines naming a client: %v)", peer, msg, named[msg], want, named)
			}
		}
	}
}
