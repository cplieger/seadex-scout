package indexer

import (
	"context"
	"errors"
	"maps"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/cplieger/seadex-scout/internal/telemetry"
)

const (
	xmlDecl    = `<?xml version="1.0" encoding="UTF-8"?>` + "\n"
	badKeyBody = xmlDecl + `<error code="100" description="Incorrect user credentials"/>`
	limitBody  = xmlDecl + `<error code="900" description="Request limit reached"/>`
)

// unreadableKeys is a key table that cannot be read.
type unreadableKeys struct{}

func (unreadableKeys) Verify(context.Context, string) (telemetry.Key, error) {
	return telemetry.Key{}, errors.New("the key table could not be read")
}

// panicsOnServe verifies for the limiter's call and panics on the handler's,
// the second Verify of a request.
type panicsOnServe struct{ calls int }

func (p *panicsOnServe) Verify(context.Context, string) (telemetry.Key, error) {
	p.calls++
	if p.calls%2 == 0 {
		panic("boom")
	}
	return telemetry.Key{Env: true}, nil
}

func refusalIndexer(cfg *Config) *Indexer {
	if cfg.Feed == nil {
		cfg.Feed = servedEmpty()
	}
	if cfg.NyaaTorznabURL == "" {
		cfg.NyaaTorznabURL = "http://prowlarr/1/api"
	}
	return New(cfg, nil, nil)
}

func handle(ix *Indexer, target string, hdr http.Header) *httptest.ResponseRecorder {
	rec := httptest.NewRecorder()
	r := httptest.NewRequest(http.MethodGet, target, nil)
	maps.Copy(r.Header, hdr)
	ix.Handler().ServeHTTP(rec, r)
	return rec
}

// wantRefusal checks one Torznab refusal: its status, the XML content type,
// the declaration and the <error> element's code and description prefix.
func wantRefusal(t *testing.T, what string, rec *httptest.ResponseRecorder, status int, code, descPrefix string) {
	t.Helper()
	if rec.Code != status {
		t.Errorf("%s status = %d, want %d; body %q", what, rec.Code, status, rec.Body.String())
	}
	if ct := rec.Header().Get("Content-Type"); ct != "application/xml; charset=utf-8" {
		t.Errorf("%s content type = %q, want application/xml; charset=utf-8", what, ct)
	}
	body := rec.Body.String()
	want := xmlDecl + `<error code="` + code + `" description="` + descPrefix
	if !strings.HasPrefix(body, want) || !strings.HasSuffix(body, `"/>`) {
		t.Errorf("%s body = %q, want a document starting %q", what, body, want)
	}
}

// TestFeedRefusals drives the feed's refusals through Handler.
func TestFeedRefusals(t *testing.T) {
	t.Run("a bad credential answers the pinned bad-key body at 200", func(t *testing.T) {
		ix := refusalIndexer(&Config{Keys: envKey("k")})
		for what, c := range map[string]struct {
			target string
			hdr    http.Header
		}{
			"missing key":         {"/nyaa?t=caps", nil},
			"wrong key":           {"/nyaa?t=caps&apikey=wrong", nil},
			"owner API key":       {"/nyaa?t=caps&apikey=ssc_0123456789abcdef", nil},
			"bearer only":         {"/nyaa?t=caps", http.Header{"Authorization": {"Bearer k"}}},
			"session cookie only": {"/nyaa?t=search", http.Header{"Cookie": {"__Host-ssc_session=a-session"}}},
		} {
			rec := handle(ix, c.target, c.hdr)
			if rec.Code != http.StatusOK || rec.Body.String() != badKeyBody {
				t.Errorf("%s = %d %q, want 200 %q", what, rec.Code, rec.Body.String(), badKeyBody)
			}
			wantRefusal(t, what, rec, http.StatusOK, "100", "Incorrect user credentials")
		}
	})

	t.Run("no feed key answers API Disabled", func(t *testing.T) {
		rec := handle(refusalIndexer(&Config{}), "/nyaa?t=caps", nil)
		wantRefusal(t, "no feed key", rec, http.StatusOK, "910", "API Disabled: ")
		if !strings.Contains(rec.Body.String(), "Settings → Indexer") {
			t.Errorf("no feed key body = %q, want the step to take", rec.Body.String())
		}
	})

	t.Run("t decides the function before any tracker query", func(t *testing.T) {
		ix := refusalIndexer(&Config{Keys: envKey("k")})
		wantRefusal(t, "no t", handle(ix, "/nyaa?apikey=k", nil), http.StatusOK, "200", "Missing parameter: t")
		wantRefusal(t, "empty t", handle(ix, "/nyaa?t=&apikey=k", nil), http.StatusOK, "200", "Missing parameter: t")
		for _, fn := range []string{"register", "music", "book", "details", "getnfo", "get", "cartadd", "cartdel", "comments", "commentadd", "user", "DETAILS"} {
			wantRefusal(t, "t="+fn, handle(ix, "/nyaa?t="+fn+"&apikey=k", nil), http.StatusOK, "203", "Function not available")
		}
		wantRefusal(t, "t=bogus", handle(ix, "/nyaa?t=bogus&apikey=k", nil), http.StatusOK, "202", "No such function")
		for _, fn := range []string{"search", "tvsearch", "movie", "tv-search", "movie-search", "moviesearch", "TVSearch"} {
			rec := handle(ix, "/nyaa?t="+fn+"&apikey=k", nil)
			if body := rec.Body.String(); rec.Code != http.StatusOK || strings.Contains(body, "<error") || !strings.Contains(body, "<rss") {
				t.Errorf("t=%s = %d %q, want its feed", fn, rec.Code, body)
			}
		}
		if rec := handle(ix, "/nyaa?t=caps&apikey=k", nil); !strings.Contains(rec.Body.String(), "<caps>") {
			t.Errorf("t=caps = %q, want the caps document", rec.Body.String())
		}
		wantRefusal(t, "t=details with a bad key", handle(ix, "/nyaa?t=details&apikey=wrong", nil), http.StatusOK, "100", "Incorrect user credentials")
	})

	t.Run("an unserved function records a rejection with its reason", func(t *testing.T) {
		sink := &sinkRecorder{}
		ix := refusalIndexer(&Config{Keys: envKey("k"), Requests: sink})
		for _, target := range []string{"/nyaa?t=bogus&apikey=k", "/nyaa?t=details&apikey=k"} {
			got := one(t, ix, sink, target)
			if got.Outcome != telemetry.OutcomeRejected || got.Reason != telemetry.ReasonNoSuchFunction {
				t.Errorf("GET %s recorded %q, reason %q; want rejected, %q", target, got.Outcome, got.Reason, telemetry.ReasonNoSuchFunction)
			}
		}
	})

	t.Run("no tracker scope answers code 300", func(t *testing.T) {
		rec := handle(refusalIndexer(&Config{Keys: envKey("k")}), "/?t=caps&apikey=k", nil)
		wantRefusal(t, "no scope", rec, http.StatusOK, "300", "No such item: address a tracker feed at /nyaa or /ab")
	})

	t.Run("an AnimeBytes RSS request with no passkey answers code 900", func(t *testing.T) {
		ix := refusalIndexer(&Config{Keys: envKey("k"), ABTorznabURL: "http://prowlarr/2/api"})
		wantRefusal(t, "ab without passkey", handle(ix, "/ab?t=search&apikey=k", nil), http.StatusOK, "900", "AnimeBytes passkey not configured")
	})

	t.Run("a recovered panic answers code 900 at 200", func(t *testing.T) {
		rec := handle(refusalIndexer(&Config{Keys: &panicsOnServe{}}), "/nyaa?t=caps&apikey=k", nil)
		wantRefusal(t, "panic", rec, http.StatusOK, "900", "")
	})

	t.Run("unreadable feed keys answer 503 with Retry-After", func(t *testing.T) {
		rec := handle(refusalIndexer(&Config{Keys: unreadableKeys{}}), "/nyaa?t=caps&apikey=k", nil)
		wantRefusal(t, "unreadable keys", rec, http.StatusServiceUnavailable, "900", "the feed keys could not be read")
		if got := rec.Header().Get("Retry-After"); got != "5" {
			t.Errorf("unreadable keys Retry-After = %q, want 5", got)
		}
	})

	t.Run("an unreadable snapshot answers 503 with Retry-After", func(t *testing.T) {
		rec := handle(refusalIndexer(&Config{Keys: envKey("k"), Feed: &Feed{}}), "/nyaa?t=search&apikey=k", nil)
		wantRefusal(t, "unreadable snapshot", rec, http.StatusServiceUnavailable, "900", "feed snapshot unavailable")
		if got := rec.Header().Get("Retry-After"); got != "5" {
			t.Errorf("unreadable snapshot Retry-After = %q, want 5", got)
		}
	})

	t.Run("the eleventh bad key in a burst answers 429 with the limit body", func(t *testing.T) {
		h := refusalIndexer(&Config{Keys: envKey("k")}).Handler()
		for range 10 {
			h.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "/nyaa?t=caps&apikey=wrong", nil))
		}
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/nyaa?t=caps&apikey=wrong", nil))
		if rec.Code != http.StatusTooManyRequests || rec.Body.String() != limitBody {
			t.Errorf("eleventh bad key = %d %q, want 429 %q", rec.Code, rec.Body.String(), limitBody)
		}
		if ct := rec.Header().Get("Content-Type"); ct != "application/xml; charset=utf-8" {
			t.Errorf("429 content type = %q, want application/xml; charset=utf-8", ct)
		}
		if rec.Header().Get("Retry-After") == "" {
			t.Error("429 carries no Retry-After")
		}
	})
}
