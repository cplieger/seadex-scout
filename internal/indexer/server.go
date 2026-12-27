package indexer

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/url"
	"os"
	"time"

	"github.com/cplieger/go/errcode"
	"github.com/cplieger/go/httpserver/v3"
	"github.com/cplieger/seadex-scout/internal/feedkeys"
	"github.com/cplieger/seadex-scout/internal/feedscope"
	"github.com/cplieger/seadex-scout/internal/settings"
	"github.com/cplieger/seadex-scout/internal/telemetry"
)

// WriteTimeout is the Torznab tree's write deadline, which bounds a stalled
// response consumer. It is armed when the request is routed, so it must
// cover everything the handler can spend before writing the body: the
// Prowlarr query's one attempt plus a one-minute render margin.
func WriteTimeout() time.Duration {
	return upstreamAttemptTimeout + time.Minute
}

// feedKeyNotSet is the API Disabled answer's and its log line's reason.
var feedKeyNotSet = "no feed key set: create one in Settings → Indexer or set " + string(settings.SecretFeedKey)

// notSetUp is the API Disabled reason while no Prowlarr Torznab URL is set.
const notSetUp = "the Torznab feed is not set up; set a Prowlarr Torznab URL in Settings → Indexer"

// UnusableABPasskey reports whether ab_passkey cannot build a grabbable
// AnimeBytes link, which takes the documented empty-passkey path and leaves
// the ab scope not configured. Only emptiness is checked: the passkey
// arrives by its fixed variable name.
func UnusableABPasskey(passkey string) bool { return passkey == "" }

// limitReached is the limiter's description, the one the arrs' Newznab parsers
// read as a request limit.
const limitReached = "Request limit reached"

// logParam bounds and cleans a request-controlled string (URL path, Host, Torznab
// query params) before it reaches a log line - the same emit-boundary policy
// sanitizeUpstreamText applies: single-line rune safety, then a 256-byte cap on a
// rune boundary. The listener's header limit already refuses the megabyte shape,
// so this is the SECOND bound: it cuts a param that is legal at 16 KiB down to a
// legible field.
func logParam(s string) string { return capLogText(s, 256) }

// mux builds the HTTP mux (a single Torznab endpoint).
func (ix *Indexer) mux() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("/", ix.serve)
	return mux
}

// Handler is the feed: the endpoint with its middleware stack, outermost
// first. The product port's Torznab tree (internal/server) runs it inside the
// host check and the one header wrapper every Torznab answer carries. The
// Recoverer is outermost, so a panic anywhere, the key's verification
// included, is answered in Torznab's own error; admit then captures the
// request's configuration and verifies its key once, which the limiter and
// authorizeRequest both read.
func (ix *Indexer) Handler() http.Handler {
	return httpserver.Chain(ix.mux(),
		httpserver.Recoverer(
			httpserver.WithRecoverLogger(ix.log),
			httpserver.WithRecoverResponder(func(w http.ResponseWriter, _ *http.Request, _ int, _ errcode.Code, msg string) {
				WriteError(w, msg)
			}),
		),
		ix.admit,
		ix.authFailureLimiter(),
		httpserver.Logging(httpserver.WithLogger(ix.log), httpserver.WithClientIPFunc(ix.clientIP)),
		// The feed renders up to maxRenderedFeedBytes of RSS; "+xml" covers rss+xml.
		httpserver.Gzip(httpserver.WithGzipTypes("application/xml", "+xml")),
	)
}

// admission is what one request runs on: the Indexer configuration captured
// for it and its key's verdict.
type admission struct {
	cfg *UpstreamConfig
	err error
	key telemetry.Key
}

type admissionKey struct{}

// admit answers API Disabled while no scope is on, before any key is read,
// and otherwise hands the request on with its admission.
func (ix *Indexer) admit(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		cfg := ix.wire.ups.capture()
		if !cfg.Configured() {
			WriteDisabled(w, notSetUp)
			return
		}
		next.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), admissionKey{}, ix.admitted(r, cfg))))
	})
}

// admitted is r's admission under cfg, its key verified.
func (ix *Indexer) admitted(r *http.Request, cfg *UpstreamConfig) *admission {
	a := &admission{cfg: cfg}
	a.key, a.err = ix.verifyKey(r.Context(), r.URL.Query().Get("apikey"))
	return a
}

// admission is r's admission: the one admit took, else one taken now for a
// request served without it.
func (ix *Indexer) admission(r *http.Request) *admission {
	if a, ok := r.Context().Value(admissionKey{}).(*admission); ok {
		return a
	}
	return ix.admitted(r, ix.wire.ups.capture())
}

// configOf is the configuration a request whose context is ctx runs on: its
// admission's, else the configuration now.
func (ix *Indexer) configOf(ctx context.Context) *UpstreamConfig {
	if a, ok := ctx.Value(admissionKey{}).(*admission); ok {
		return a.cfg
	}
	return ix.wire.ups.capture()
}

// authFailureLimiter rate-limits bad-apikey requests through httpserver's failed-auth
// preset, which owns the tuning (a shared bucket of burst 10, one token every 6s),
// answering its 429 as a Torznab refusal beside the preset's Retry-After.
func (ix *Indexer) authFailureLimiter() httpserver.Middleware {
	return httpserver.FailedAuthRateLimit(func(r *http.Request) bool {
		return errors.Is(ix.admission(r).err, feedkeys.ErrRefused)
	}, limitReached, httpserver.WithRateLimitResponder(func(w http.ResponseWriter, _ *http.Request, status int, _ errcode.Code, msg string) {
		WriteRefusal(w, status, codeUnknown, msg)
	}))
}

// verifyKey is the presented key's verdict from ix.keys, or ErrNoneSet with
// no verifier.
func (ix *Indexer) verifyKey(ctx context.Context, presented string) (telemetry.Key, error) {
	if ix.keys == nil {
		return telemetry.Key{}, feedkeys.ErrNoneSet
	}
	return ix.keys.Verify(ctx, presented)
}

// serve handles the Torznab endpoint and hands the sink one record of how it
// answered, a panic included.
func (ix *Indexer) serve(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	rec := ix.startRecord(r, q)
	returned := false
	defer func() { ix.finishRecord(&rec, returned) }()
	ix.answer(w, r, q, &rec)
	returned = true
}

// answer applies serve's policies in order, filling rec as each decides.
// Every request must address a specific tracker feed - /nyaa or /ab by path,
// or a nyaa.*/ab.* host - and a function the caps offer. t=caps returns
// capabilities, everything else proxies that tracker's Prowlarr endpoint
// filtered to SeaDex's curation. Each response policy lives in a helper.
func (ix *Indexer) answer(w http.ResponseWriter, r *http.Request, q url.Values, rec *telemetry.Request) {
	a := ix.admission(r)
	if !ix.authorizeRequest(w, r, a, rec) {
		return
	}
	scope, ok := ix.requireScope(w, r)
	if !ok {
		reject(rec, telemetry.ReasonNoScope)
		return
	}
	rec.Scope = scope
	if refuseFunction(w, q) {
		reject(rec, telemetry.ReasonNoSuchFunction)
		return
	}
	if ix.serveCaps(w, q, scope) {
		return
	}
	if ix.rejectMissingABPasskey(w, q, scope, a.cfg) {
		reject(rec, telemetry.ReasonABPasskey)
		return
	}
	ix.serveQuery(w, r, q, scope, rec)
}

// authorizeRequest applies serve's authentication policy and reports whether
// the request may proceed; on rejection the response has been written.
func (ix *Indexer) authorizeRequest(w http.ResponseWriter, r *http.Request, a *admission, rec *telemetry.Request) bool {
	key, err := a.key, a.err
	switch {
	case errors.Is(err, feedkeys.ErrNoneSet):
		// Fail closed: the passkey-bearing feed is never served behind an absent
		// gate, and "API Disabled" stays distinct from the wrong-key answer, which
		// an arr shows as an invalid API key.
		ix.log.Error("indexer request rejected", "reason", feedKeyNotSet, "path", logParam(r.URL.Path))
		WriteDisabled(w, feedKeyNotSet)
		reject(rec, telemetry.ReasonFeedKeyNotSet)
		return false
	case errors.Is(err, feedkeys.ErrRefused):
		// Volume is bounded upstream: authFailureLimiter 429s over-budget bad-key
		// requests before the access logger, so this line is capped at its rate.
		ix.log.Info("indexer request rejected", "reason", "bad apikey", "path", logParam(r.URL.Path), "client_ip", ix.clientIP(r))
		WriteRefusal(w, http.StatusOK, codeBadCredentials, badCredentials)
		reject(rec, telemetry.ReasonBadKey)
		return false
	case err != nil:
		// A key the table cannot be read for is neither verified nor refused:
		// the bad-key answer would tell the arr its key is stale.
		ix.log.Error("indexer request failed: the feed keys could not be read", "path", logParam(r.URL.Path), "error", err)
		WriteRefusal(w, http.StatusServiceUnavailable, codeUnknown, "the feed keys could not be read")
		rec.Outcome, rec.Reason = telemetry.OutcomeFault, telemetry.ReasonFeedKeysUnreadable
		return false
	}
	rec.Key = key
	return true
}

// requireScope resolves the request's tracker scope and reports whether one
// was addressed; an unscoped request has been answered with code 300. The
// product port's split sends the feed only requests feedscope.For scopes, so
// that answer is the handler's own when it is served alone.
func (ix *Indexer) requireScope(w http.ResponseWriter, r *http.Request) (string, bool) {
	scope := feedscope.For(r.Host, r.URL.Path)
	if scope == "" {
		ix.log.Info("indexer request rejected", "reason", "no tracker scope", "path", logParam(r.URL.Path), "host", logParam(r.Host), "client_ip", ix.clientIP(r))
		WriteRefusal(w, http.StatusOK, codeNoSuchItem, "No such item: address a tracker feed at /nyaa or /ab")
		return "", false
	}
	return scope, true
}

// serveCaps answers a t=caps capabilities request, reporting whether it
// handled the request.
func (ix *Indexer) serveCaps(w http.ResponseWriter, q url.Values, scope string) bool {
	if !isCaps(q) {
		return false
	}
	w.Header().Set("Content-Type", "application/xml; charset=utf-8")
	_, _ = io.WriteString(w, renderCaps())
	ix.log.Debug("indexer request", "scope", scope, "t", "caps")
	return true
}

// rejectMissingABPasskey applies serve's AB configuration guard, reporting whether
// it rejected the request. The AnimeBytes RSS feed needs the operator's passkey to
// build grabbable links, so without it a configured /ab feed has nothing to serve
// an RSS check. Answer with a Torznab error rather than an empty feed, so
// Prowlarr's save-test fails with a reason. An AB search is unaffected (it proxies
// Prowlarr), and an UNCONFIGURED AB tracker is not nudged at all.
func (ix *Indexer) rejectMissingABPasskey(w http.ResponseWriter, q url.Values, scope string, cfg *UpstreamConfig) bool {
	if scope != upstreamAB || !cfg.Enabled(upstreamAB) || !UnusableABPasskey(cfg.ABPasskey) || !isFeedRequest(q) {
		return false
	}
	WriteError(w, "AnimeBytes passkey not configured: set indexer.ab_passkey in seadex-scout to serve the AnimeBytes feed")
	ix.log.Info("indexer request rejected", "scope", scope, "reason", "ab passkey not configured")
	return true
}

// serveQuery runs the tracker query and renders the feed, translating the two
// local-fault outcomes (snapshot unavailable, total upstream failure) into Torznab
// errors, then logs the one DEBUG line per request and fills rec's counts.
func (ix *Indexer) serveQuery(w http.ResponseWriter, r *http.Request, q url.Values, scope string, rec *telemetry.Request) {
	items, stats, fault := ix.query(r.Context(), q, scope)
	// A request that could not answer with a feed at all arrives as a fault carrying
	// its own Torznab error text: an empty 200 feed would read as a clean no-match,
	// silently recording the fault as a successful search. One arm here means a new
	// fault cannot be forgotten into a false-empty feed.
	if fault != nil {
		WriteRefusal(w, fault.status, codeUnknown, fault.detail)
		ix.log.Info("indexer request rejected", "scope", scope, "reason", fault.summary)
		rec.Outcome, rec.Reason = telemetry.OutcomeFault, fault.reason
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
				"write_timeout", WriteTimeout(), "error", err)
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
	rec.Returned, rec.Truncated = rendered, rendered < len(items)
	rec.Curated, rec.Catalogue = stats.curated, stats.catalogue
	rec.Placeholder, rec.IdentityConflicts = stats.placeholder, stats.identityConflicts
	// The record is the request's store; this line is its debug trace.
	ix.log.Debug("indexer request",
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
		"returned", rendered)
}
