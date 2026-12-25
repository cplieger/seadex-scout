package indexer

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/url"
	"os"
	"strings"

	"github.com/cplieger/go/httpserver"
	"github.com/cplieger/go/textsafe"
	"github.com/cplieger/seadex-scout/internal/secretref"
)

// unusableFeedKey reports whether the configured feed_api_key cannot be trusted as
// the feed's authentication gate: it is absent, or it still holds an unexpanded
// environment-variable reference in EITHER spelling. The second case matters
// because this key IS the gate - a placeholder is guessable from the public
// config.example, and the /ab RSS body's download links carry the operator's
// AnimeBytes passkey. The reference test is internal/secretref's, shared with
// internal/config, so the two cannot disagree about which spellings count.
func unusableFeedKey(key string) bool { return secretref.Unusable(key) }

// unusableABPasskey reports whether indexer.ab_passkey can build a grabbable
// AnimeBytes link: it cannot when absent, and it cannot when it still holds an
// environment-variable reference - url.PathEscape would mint that placeholder into
// every AB download link, so every arr grab fails at the tracker while the feed
// reports success. Both take the documented empty-passkey path instead.
func unusableABPasskey(passkey string) bool { return secretref.Unusable(passkey) }

// torznabErrorResponder is the httpserver Recoverer ErrorResponder for the Torznab
// feed: it renders a recovered panic's 500 as a Torznab <error> document on the XML
// content type the arrs expect. Recoverer already logged the panic and only calls
// this when the response has not been committed.
func torznabErrorResponder(w http.ResponseWriter, _ *http.Request, status int, _ httpserver.ErrorCode, msg string) {
	noCacheHeaders(w.Header())
	w.Header().Set("Content-Type", "application/xml; charset=utf-8")
	w.WriteHeader(status)
	_, _ = io.WriteString(w, renderError(errCodeUnknown, msg))
}

// noCacheHeaders marks a Torznab response as non-cacheable. The authenticated
// /ab RSS body embeds the operator's AnimeBytes passkey in its download links,
// so no cache may retain the representation beyond the request lifetime.
func noCacheHeaders(h http.Header) {
	h.Set("Cache-Control", "private, no-store, max-age=0")
	h.Set("Pragma", "no-cache")
}

// rejectTorznab renders a Torznab <error> rejection and logs one INFO line naming
// the reason. The implicit HTTP 200 is deliberate: Torznab error documents ride
// 200 and the arrs classify by the <error> body, which is what surfaces the
// description on Prowlarr's save-test. Only a recovered panic writes a real 5xx.
func (ix *Indexer) rejectTorznab(w http.ResponseWriter, scope, reason string, code int, msg string) {
	w.Header().Set("Content-Type", "application/xml; charset=utf-8")
	_, _ = io.WriteString(w, renderError(code, msg))
	ix.log.Info("indexer request rejected", "scope", scope, "reason", reason)
}

// logParam bounds and cleans an untrusted string (a request's path, Host or Torznab
// params, a stored item's guid, a snapshot decode error) before it reaches a log
// line: single-line rune safety, then a 256-byte cap on a rune boundary, so a long
// value logs as a legible field.
func logParam(s string) string { return textsafe.SanitizeSingleLineBounded(s, 256) }

// Serve takes the feed as it was saved last and answers /nyaa/api and /ab/api.
// Who listens is the caller's part.
func (ix *Indexer) Serve(ctx context.Context) (http.Handler, error) {
	return ix.front(), ix.cache.load(ctx, ix.db, ix.memory)
}

// Empty reports whether there is no feed yet to answer from.
func (ix *Indexer) Empty() bool { return ix.cache.unavailable() }

// front is the feed's handler with what every answer passes through.
func (ix *Indexer) front() http.Handler {
	return httpserver.Chain(ix.handler(),
		httpserver.Recoverer(httpserver.WithRecoverLogger(ix.log), httpserver.WithRecoverResponder(torznabErrorResponder)),
		httpserver.Gzip(httpserver.WithGzipTypes("application/xml", "+xml")),
	)
}

// Refuse answers a request in Torznab's words.
func Refuse(w http.ResponseWriter, why string) {
	noCacheHeaders(w.Header())
	w.Header().Set("Content-Type", "application/xml; charset=utf-8")
	_, _ = io.WriteString(w, renderError(errCodeUnknown, why))
}

// handler builds the HTTP mux (a single Torznab endpoint).
func (ix *Indexer) handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("/", ix.serve)
	return mux
}

// serve handles the Torznab endpoint. Every request must address a specific tracker
// feed - /nyaa or /ab by path, or a nyaa.*/ab.* host; an unscoped request is 404.
// t=caps returns capabilities, everything else proxies that tracker's Prowlarr
// endpoint filtered to SeaDex's curation. Each response policy lives in a helper.
func (ix *Indexer) serve(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeoutCause(r.Context(), searchReplyBudget, errReplyBudget)
	defer cancel()
	r = r.WithContext(ctx)
	q := r.URL.Query()
	if !ix.authorizeRequest(w, r, q) {
		return
	}
	// Every authenticated caps/error/feed response is marked non-cacheable up front:
	// the /ab RSS body embeds the operator's AnimeBytes passkey in its download
	// links, and no cache may retain that body beyond the request.
	noCacheHeaders(w.Header())
	scope, ok := ix.requireScope(w, r)
	if !ok {
		return
	}
	if ix.serveCaps(w, q, scope) {
		return
	}
	if ix.rejectMissingABPasskey(w, q, scope) {
		return
	}
	ix.serveQuery(w, r, q, scope)
}

// authorizeRequest applies serve's authentication policy and reports whether
// the request may proceed; on rejection the response has been written.
func (ix *Indexer) authorizeRequest(w http.ResponseWriter, r *http.Request, q url.Values) bool {
	if ix.keyUnusable {
		// Fail closed at the handler too: run already refuses to bind with an empty or
		// unresolved feed_api_key, but a second independent guard keeps a future
		// construction path from serving the passkey-bearing feed behind an absent or
		// guessable gate - and it distinguishes "auth not configured" (this 503) from
		// "wrong key" (the 401 below).
		ix.log.Error("indexer request rejected", "reason", "feed_api_key not configured", "path", logParam(r.URL.Path))
		http.Error(w, "service unavailable: feed_api_key not configured", http.StatusServiceUnavailable)
		return false
	}
	// Constant-time verification, with the length side-channel (CWE-208) closed by
	// comparing fixed-length SHA-256 digests rather than raw strings, lives in the
	// shared library; the verifier is built once in New.
	if !ix.verifyKey.Verify(q.Get("apikey")) {
		// Volume is bounded upstream: authFailureLimiter 429s over-budget bad-key
		// requests before the access logger, so this line is capped at its rate.
		ix.log.Info("indexer request rejected", "reason", "bad apikey", "path", logParam(r.URL.Path), "client_ip", httpserver.ClientIP(r))
		http.Error(w, "unauthorized", http.StatusUnauthorized)
		return false
	}
	return true
}

// requireScope resolves the request's tracker scope and reports whether one
// was addressed; an unscoped request has been answered with the 404.
func (ix *Indexer) requireScope(w http.ResponseWriter, r *http.Request) (string, bool) {
	scope := scopeFor(r.Host, r.URL.Path)
	if scope == "" {
		ix.log.Info("indexer request rejected", "reason", "no tracker scope", "path", logParam(r.URL.Path), "host", logParam(r.Host), "client_ip", httpserver.ClientIP(r))
		http.Error(w, "not found: address a tracker feed at /nyaa or /ab", http.StatusNotFound)
		return "", false
	}
	return scope, true
}

// serveCaps answers a t=caps capabilities request, reporting whether it
// handled the request.
func (ix *Indexer) serveCaps(w http.ResponseWriter, q url.Values, scope string) bool {
	if !strings.EqualFold(strings.TrimSpace(q.Get("t")), "caps") {
		return false
	}
	w.Header().Set("Content-Type", "application/xml; charset=utf-8")
	_, _ = io.WriteString(w, renderCaps())
	ix.log.Info("indexer request", "scope", scope, "t", "caps")
	return true
}

// rejectMissingABPasskey applies serve's AB configuration guard, reporting whether
// it rejected the request. The AnimeBytes RSS feed needs the operator's passkey to
// build grabbable links, so without it a configured /ab feed has nothing to serve
// an RSS check. Answer with a Torznab error rather than an empty feed, so
// Prowlarr's save-test fails with a reason. An AB search is unaffected (it proxies
// Prowlarr), and an UNCONFIGURED AB tracker is not nudged at all.
func (ix *Indexer) rejectMissingABPasskey(w http.ResponseWriter, q url.Values, scope string) bool {
	if scope != upstreamAB || !ix.enablement.enabled(upstreamAB) || !unusableABPasskey(ix.enablement.ABPasskey) || !isFeedRequest(q) {
		return false
	}
	ix.rejectTorznab(w, scope, "ab passkey not configured", errCodeIncorrectCredentials,
		"AnimeBytes passkey not configured: set indexer.ab_passkey in seadex-scout to serve the AnimeBytes feed")
	return true
}

// serveQuery runs the tracker query and renders the feed, translating the two
// local-fault outcomes (snapshot unavailable, total upstream failure) into Torznab
// errors, then logs the one INFO line per request.
func (ix *Indexer) serveQuery(w http.ResponseWriter, r *http.Request, q url.Values, scope string) {
	items, stats, fault := ix.query(r.Context(), q, scope)
	// A request that could not answer with a feed at all arrives as a fault carrying
	// its own Torznab error text: an empty 200 feed would read as a clean no-match,
	// silently recording the fault as a successful search. One arm here means a new
	// fault cannot be forgotten into a false-empty feed.
	if fault != nil {
		ix.rejectTorznab(w, scope, fault.summary, fault.code, fault.detail)
		return
	}
	doc, rendered := renderFeed(items)
	w.Header().Set("Content-Type", "application/rss+xml; charset=utf-8")
	_, err := io.WriteString(w, doc)
	if err == nil && w.Header().Get("Content-Encoding") == "gzip" {
		// Gzip writes its held deflate block after the handler returns and drops that
		// error; flushing here reports a deadline that fires on the tail. Only the
		// compressed path flushes: a flush drops net/http's own Content-Length.
		err = http.NewResponseController(w).Flush()
		if errors.Is(err, http.ErrNotSupported) {
			// Write already accepted the bytes; no writer below buffers them.
			err = nil
		}
	}
	if err != nil {
		// The client went away or the write deadline fired mid-body: the request log's
		// `returned` count describes what was RENDERED, not what the arr received.
		if errors.Is(err, os.ErrDeadlineExceeded) {
			ix.log.Warn("indexer feed write deadline expired mid-body; the arr received a partial feed",
				"scope", scope, "rendered_items", rendered,
				"error", err)
		} else {
			ix.log.Debug("indexer feed write failed; client received a partial feed",
				"scope", scope, "rendered_items", rendered, "error", err)
		}
	}
	if rendered < len(items) {
		// renderFeed degraded to a truncated-but-valid document (the byte budget);
		// without this WARN the request log would falsely report the full result count
		// while the arr received a partial feed. Counts only.
		ix.log.Warn("indexer feed truncated by the render byte budget",
			"scope", scope,
			"requested_items", len(items),
			"rendered_items", rendered,
			"max_bytes", maxRenderedFeedBytes)
	}
	// One INFO line per request: the incoming Torznab params plus a result summary.
	ix.log.Info("indexer request",
		"scope", scope,
		"t", logParam(q.Get("t")),
		"q", logParam(q.Get("q")),
		"season", logParam(q.Get("season")),
		"ep", logParam(q.Get("ep")),
		"cat", logParam(q.Get("cat")),
		"answered", stats.answered,
		"feed", stats.feed,
		"upstream_fetched", stats.upstreamFetched,
		"upstream", stats.upstream,
		"curated", stats.curated,
		"catalogue", stats.catalogue,
		"placeholder", stats.placeholder,
		"identity_conflicts", stats.identityConflicts,
		"title_reads_skipped", stats.readsSkipped,
		"title_reads_interrupted", stats.readsInterrupted,
		"returned", rendered)
}

// scopeFor resolves which tracker's results a request targets: the URL path first,
// the Host subdomain as a fallback, or "" when neither names a tracker - which
// serve treats as 404, since there is no combined feed. Serving per-tracker lets an
// arr treat the feed as two indexers and gate each tracker's RSS/search use with
// that indexer's own flags. Two addressing styles are supported so it works
// whether seadex-scout shares a host with the arrs or sits behind a proxy.
func scopeFor(host, path string) string {
	if s := scopeFromPath(path); s != "" {
		return s
	}
	return scopeFromHost(host)
}

// scopeFromPath maps the URL path to a tracker via its first segment: "/nyaa..."
// -> nyaa, "/ab..." -> ab, anything else (including "/" and a bare "/api") -> ""
// (no tracker; serve 404s it).
func scopeFromPath(p string) string { return scopeFromToken(firstSegment(p)) }

// scopeFromHost maps a request Host to a tracker via its leading DNS label:
// nyaa.example.com -> nyaa, ab.example.com -> ab, anything else -> "". This lets a
// reverse proxy route per-tracker subdomains to the one port with no path rewrite;
// the Host must reach the app unmodified.
func scopeFromHost(host string) string {
	canonical := httpserver.CanonicalHost(host)
	if canonical == "" {
		return ""
	}
	label, _, _ := strings.Cut(canonical, ".")
	return scopeFromToken(label)
}

// scopeFromToken maps a lowercased tracker token (a path segment or DNS
// label) to its feed scope, or "" for any non-tracker token.
func scopeFromToken(s string) string {
	if validScope(s) {
		return s
	}
	return ""
}

// firstSegment returns the first non-empty path segment, lowercased.
func firstSegment(p string) string {
	p = strings.TrimLeft(p, "/")
	if i := strings.IndexByte(p, '/'); i >= 0 {
		p = p[:i]
	}
	return strings.ToLower(p)
}
