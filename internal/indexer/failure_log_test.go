package indexer

import (
	"fmt"
	"log/slog"
	"maps"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"github.com/cplieger/go/core/slogx/capture"
	"github.com/cplieger/seadex-scout/internal/seadex"
)

// refusing answers every query with a Torznab error document that repeats the
// Prowlarr key as its code and the search in its description.
func refusing(code string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/xml")
		_, _ = fmt.Fprintf(w, `<?xml version="1.0" encoding="UTF-8"?><error code="%s" description="%s %s"/>`,
			code, r.Header.Get("X-Api-Key"), r.URL.Query().Get("q"))
	}
}

// failureLine is the one line of rec with msg, as its attributes; every line of rec is
// held to carry none of the texts.
func failureLine(t *testing.T, rec *capture.Recorder, msg string, texts ...string) map[string]string {
	t.Helper()
	var out map[string]string
	for _, r := range rec.Records() {
		attrs := map[string]string{}
		r.Attrs(func(a slog.Attr) bool {
			attrs[a.Key] = a.Value.String()
			return true
		})
		for _, text := range texts {
			if line := fmt.Sprint(r.Message, attrs); strings.Contains(line, text) {
				t.Errorf("a line holds the upstream's %q: %s", text, line)
			}
		}
		if r.Message == msg {
			if out != nil {
				t.Errorf("%q is logged more than once", msg)
			}
			out = attrs
		}
	}
	return out
}

// TestAFailedSearchIsLoggedByItsKind: what Prowlarr writes about a failed search can
// repeat the search or a key, so no line at any level holds it; the kind of the failure
// takes its place.
func TestAFailedSearchIsLoggedByItsKind(t *testing.T) {
	const key = "201"
	status := func(code int) http.HandlerFunc {
		return func(w http.ResponseWriter, _ *http.Request) { http.Error(w, "Michiko and Hatchin "+key, code) }
	}
	for name, tc := range map[string]struct {
		season http.HandlerFunc
		msg    string
		want   map[string]string
	}{
		"a refused search":   {refusing(key), "upstream query failed", map[string]string{"class": ClassRejected, "cause": "torznab_error"}},
		"a refused key":      {refusing("100"), "upstream query failed", map[string]string{"class": ClassCredentials, "cause": "torznab_error"}},
		"another error":      {refusing("900"), "upstream query failed", map[string]string{"class": ClassUnavailable, "cause": "torznab_error"}},
		"a status":           {status(http.StatusBadGateway), "upstream query failed", map[string]string{"class": ClassUnavailable, "status": "502"}},
		"no feed":            {func(w http.ResponseWriter, _ *http.Request) { _, _ = fmt.Fprint(w, "<rss><Hatchin") }, "upstream query failed", map[string]string{"class": ClassMalformed}},
		"without the season": {nil, "search without the season failed", map[string]string{"class": ClassRejected, "cause": "torznab_error"}},
	} {
		t.Run(name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch {
				case tc.season == nil && r.URL.Query().Has("season"):
					packUnder(searchSeasonPick, searchPackURL)(w, r)
				case tc.season == nil:
					refusing(key)(w, r)
				default:
					tc.season(w, r)
				}
			}))
			defer srv.Close()
			log, rec := capture.New()
			ix := New(&Config{Feed: servedEmpty(), Keys: envKey("k"), Upstreams: on(UpstreamConfig{NyaaTorznabURL: srv.URL, ProwlarrAPIKey: key})}, log, srv.Client())
			serveRaw(ix, "/nyaa", "t=tvsearch&q=Michiko+and+Hatchin&season=1&cat=5070")
			got := failureLine(t, rec, tc.msg, "Hatchin", " "+key, key+" ")
			delete(got, "upstream")
			if !maps.Equal(got, tc.want) {
				t.Errorf("%q has %v, want %v", tc.msg, got, tc.want)
			}
		})
	}
}

// TestAFailedHarvestIsLoggedByItsKind is the same for the title harvest's three lines.
func TestAFailedHarvestIsLoggedByItsKind(t *testing.T) {
	const key, title = "201", "Michiko and Hatchin"
	for name, tc := range map[string]struct {
		answer http.HandlerFunc
		msg    string
		want   map[string]string
	}{
		"rejected":  {refusing(key), "indexer title harvest request rejected; show keeps its synthesized title this rebuild", map[string]string{"class": ClassRejected, "cause": "torznab_error"}},
		"failed":    {refusing("900"), "indexer title harvest query failed; skipping this upstream's remaining shows this rebuild", map[string]string{"class": ClassUnavailable, "cause": "torznab_error"}},
		"malformed": {func(w http.ResponseWriter, _ *http.Request) { _, _ = fmt.Fprint(w, "<rss><Hatchin") }, "indexer title harvest response malformed; show keeps its synthesized title this rebuild", map[string]string{"class": ClassMalformed}},
	} {
		t.Run(name, func(t *testing.T) {
			srv := httptest.NewServer(tc.answer)
			defer srv.Close()
			log, rec := capture.New()
			path := filepath.Join(t.TempDir(), "feed")
			seedLedgerWithCursor(t, path, "")
			w := NewFeedWriter(onStore(t, path, &FeedWriterConfig{Upstreams: on(UpstreamConfig{NyaaTorznabURL: srv.URL, ProwlarrAPIKey: key})}), log, srv.Client())
			info := func(int) EntryInfo { return EntryInfo{TvdbID: routedTvdbID, Title: title} }
			if err := w.rebuild(t.Context(), []seadex.Entry{nyaaEntry(1000, 500, true, "a.mkv")}, FeedInfo{Entry: info}); err != nil {
				t.Fatal(err)
			}
			got := failureLine(t, rec, tc.msg, "Hatchin", " "+key, key+" ")
			for _, at := range []string{"upstream", "al_id", "query_type"} {
				delete(got, at)
			}
			if !maps.Equal(got, tc.want) {
				t.Errorf("%q has %v, want %v", tc.msg, got, tc.want)
			}
		})
	}
}
