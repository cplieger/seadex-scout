package indexer

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/netip"
	"net/url"
	"os"
	"strconv"
	"strings"
	"time"
	"unicode"

	"github.com/cplieger/go/core/errcode"
	"github.com/cplieger/go/core/textsafe"
	"github.com/cplieger/go/httpserver/v3"
	"github.com/cplieger/seadex-scout/internal/feedkeys"
	"github.com/cplieger/seadex-scout/internal/feedscope"
	"github.com/cplieger/seadex-scout/internal/logattr"
)

// WriteTimeout is the Torznab tree's write deadline, which bounds a stalled
// response consumer. It is armed when the request is routed, so it must
// cover everything the handler can spend before writing the body: the
// search's budget plus a one-minute render margin.
func WriteTimeout() time.Duration {
	return searchReplyBudget + time.Minute
}

// feedKeyNotSet is the API Disabled answer's reason.
const feedKeyNotSet = "no feed key set: create one in Settings → Indexer"

// notSetUp is the API Disabled reason while no Prowlarr Torznab URL is set.
const notSetUp = "the Torznab feed is not set up; set a Prowlarr Torznab URL in Settings → Indexer"

// dataLost is the API Disabled reason while the data is gone, and the feed's settings with it.
const dataLost = "seadex-scout's data is gone, so it serves no feed; bring a backup back or set it up anew, as its log says"

// unusableABPasskey reports whether ab_passkey cannot build a grabbable
// AnimeBytes link, which takes the documented empty-passkey path and leaves
// the ab scope not configured. Only emptiness is checked: a save refuses a
// passkey of any other form.
func unusableABPasskey(passkey string) bool { return passkey == "" }

// limitReached is the limiters' description, the one the arrs' Newznab parsers
// read as a request limit.
const limitReached = "Request limit reached"

// shownWords is a search's s for a log line: its words in lower case and nothing between
// them, so no text of a caller can look like another field, an address or a new line.
func shownWords(s string) string {
	words := strings.FieldsFunc(strings.ToLower(s), func(r rune) bool { return !unicode.IsLetter(r) && !unicode.IsDigit(r) })
	text, _ := textsafe.SanitizeSingleLineCapped(strings.Join(words, " "), maxShownWords, logattr.TruncMarker)
	return text
}

// maxShownWords is longer than any title an arr searches for but the longest few.
const maxShownWords = 120

// shownNumber is a request's s for a log line, which names the tracker, the
// function, the numbers and the words a caller asks for and nothing else of its text.
func shownNumber(s string) string {
	if _, err := strconv.Atoi(s); err != nil && s != "" {
		return logattr.NotShown
	}
	return s
}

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
// request's configuration and verifies its key once, which the limiters and
// authorizeRequest read.
func (ix *Indexer) Handler() http.Handler {
	return httpserver.Chain(ix.mux(),
		httpserver.Recoverer(
			httpserver.WithRecoverLogger(ix.log),
			httpserver.WithRecoverResponder(func(w http.ResponseWriter, _ *http.Request, _ int, _ errcode.Code, msg string) {
				WriteError(w, msg)
			}),
		),
		ix.admit,
		missingKeyLimiter(),
		ix.authFailureLimiter(),
		httpserver.Logging(httpserver.WithLogger(ix.log), httpserver.WithClientIPFunc(ix.clientIP),
			// The path is the caller's text: a key pasted into it stands there.
			httpserver.WithPathFunc(func(r *http.Request) string { return "/" + feedscope.For(r.Host, r.URL.Path) })),
		// The feed renders up to maxRenderedFeedBytes of RSS; "+xml" covers rss+xml.
		httpserver.Gzip(httpserver.WithGzipTypes("application/xml", "+xml")),
	)
}

// admission is what one request runs on: the Indexer configuration captured
// for it and its key's verdict.
type admission struct {
	cfg *UpstreamConfig
	err error
	key uint64
}

type admissionKey struct{}

// KeyParam is the parameter that carries the feed's key.
const KeyParam = "apikey"

// admit answers API Disabled while the data is gone or no scope is on, before any key is read,
// and otherwise hands the request on with its admission.
func (ix *Indexer) admit(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if ix.lost != nil && ix.lost() { // no key of before opens then
			writeDisabled(w, dataLost)
			return
		}
		a := &admission{cfg: ix.wire.ups.Live()}
		if !a.cfg.configured() {
			writeDisabled(w, notSetUp)
			return
		}
		a.key, a.err = ix.verifyKey(r.Context(), r.URL.Query().Get(KeyParam))
		next.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), admissionKey{}, a)))
	})
}

// admissionOf is the admission admit gave r.
func admissionOf(r *http.Request) *admission {
	a, _ := r.Context().Value(admissionKey{}).(*admission)
	return a
}

// authFailureLimiter answers an address that sent ten wrong keys within 15 minutes with
// 429 until the oldest is that old, and with the right key too: an answer that let that
// one through would tell a guesser which key it is.
func (ix *Indexer) authFailureLimiter() httpserver.Middleware {
	limiter, err := httpserver.NewFailureLimiter(httpserver.FailureLimits{
		PerKey: 10, PerKeyWindow: 15 * time.Minute, MaxKeys: 4096,
	})
	if err != nil {
		panic("indexer: the limits of the wrong feed keys: " + err.Error())
	}
	return limiter.Middleware(
		func(r *http.Request) netip.Addr { return httpserver.ResolveClient(r, ix.proxies()...).IP },
		func(r *http.Request) (presented, valid bool) {
			return r.URL.Query().Get(KeyParam) != "", !errors.Is(admissionOf(r).err, feedkeys.ErrRefused)
		},
		refuseLimit,
	)
}

// missingKeyLimiter bounds the log lines of the requests without a key, of all callers
// together: ten at once, and one more every six seconds. They guess nothing, so they
// count against no address.
func missingKeyLimiter() httpserver.Middleware {
	return httpserver.RateLimiter(10, 6*time.Second,
		httpserver.WithRateLimitWhen(func(r *http.Request) bool {
			return r.URL.Query().Get(KeyParam) == "" && errors.Is(admissionOf(r).err, feedkeys.ErrRefused)
		}),
		httpserver.WithRateLimitResponder(refuseLimit))
}

// refuseLimit is both limiters' Torznab refusal.
func refuseLimit(w http.ResponseWriter, _ *http.Request, status int, _ errcode.Code, _ string) {
	writeRefusal(w, status, codeUnknown, limitReached)
}

// verifyKey is the id of the presented key from ix.keys, or ErrNoneSet with
// no verifier.
func (ix *Indexer) verifyKey(ctx context.Context, presented string) (uint64, error) {
	if ix.keys == nil {
		return 0, feedkeys.ErrNoneSet
	}
	return ix.keys.Verify(ctx, presented)
}

// clientIP is r's caller resolved over the trusted proxies, the one answer
// the request log and the refusal lines carry.
func (ix *Indexer) clientIP(r *http.Request) string {
	return httpserver.ClientIP(r, ix.proxies()...)
}

// proxies are the listener's trusted reverse proxies.
func (ix *Indexer) proxies() []netip.Prefix {
	if ix.trusted == nil {
		return nil
	}
	return ix.trusted()
}

// serve handles the Torznab endpoint, applying its policies in order.
// Every request must address a specific tracker feed - /nyaa or /ab by path,
// or a nyaa.*/ab.* host - and a function the caps offer. t=caps returns
// capabilities, everything else proxies that tracker's Prowlarr endpoint
// filtered to SeaDex's curation. Each response policy lives in a helper.
func (ix *Indexer) serve(w http.ResponseWriter, r *http.Request) {
	q, a := r.URL.Query(), admissionOf(r)
	if !ix.authorizeRequest(w, r, a) {
		return
	}
	scope, ok := ix.requireScope(w, r)
	if !ok || refuseFunction(w, q) || ix.serveCaps(w, q, scope) || ix.rejectMissingABPasskey(w, q, scope, a.cfg) {
		return
	}
	ix.serveQuery(w, r, q, scope, a.cfg)
}

// authorizeRequest applies serve's authentication policy, notes the key's use and
// reports whether the request may proceed; on rejection the response has been
// written.
func (ix *Indexer) authorizeRequest(w http.ResponseWriter, r *http.Request, a *admission) bool {
	key, err := a.key, a.err
	switch {
	case errors.Is(err, feedkeys.ErrNoneSet):
		// Fail closed: the passkey-bearing feed is never served behind an absent
		// gate, and "API Disabled" stays distinct from the wrong-key answer, which
		// an arr shows as an invalid API key.
		ix.log.Error("feed.request.refused", "code", "no_feed_key", "scope", feedscope.For(r.Host, r.URL.Path))
		writeDisabled(w, feedKeyNotSet)
		return false
	case errors.Is(err, feedkeys.ErrRefused):
		// The two limiters answer before this line and the access logger, so it is
		// capped for each address and for the requests without a key.
		ix.log.Info("feed.request.refused", "code", "bad_apikey", "scope", feedscope.For(r.Host, r.URL.Path), "client_ip", ix.clientIP(r))
		writeRefusal(w, http.StatusOK, codeBadCredentials, badCredentials)
		ix.facts.refuse(ix.now())
		return false
	case err != nil:
		// A key the table cannot be read for is neither verified nor refused:
		// the bad-key answer would tell the arr its key is stale.
		ix.log.Warn("feed.request.failed", "detail", "the feed keys could not be read", "scope", feedscope.For(r.Host, r.URL.Path), "error", err)
		writeRefusal(w, http.StatusServiceUnavailable, codeUnknown, "the feed keys could not be read")
		return false
	}
	ix.facts.use(key, ix.now())
	return true
}

// requireScope resolves the request's tracker scope and reports whether one
// was addressed; an unscoped request has been answered with code 300. The
// product port's split sends the feed only requests feedscope.For scopes, so
// that answer is the handler's own when it is served alone.
func (ix *Indexer) requireScope(w http.ResponseWriter, r *http.Request) (string, bool) {
	scope := feedscope.For(r.Host, r.URL.Path)
	if scope == "" {
		ix.log.Info("feed.request.refused", "code", "no_tracker_scope", "client_ip", ix.clientIP(r))
		writeRefusal(w, http.StatusOK, codeNoSuchItem, "No such item: address a tracker feed at /nyaa or /ab")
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
	ix.log.Info("feed.request.answered", "scope", scope, "t", "caps")
	return true
}

// rejectMissingABPasskey applies serve's AB configuration guard, reporting whether
// it rejected the request. The AnimeBytes RSS feed needs the operator's passkey to
// build grabbable links, so without it a configured /ab feed has nothing to serve
// an RSS check. Answer with a Torznab error rather than an empty feed, so
// Prowlarr's save-test fails with a reason. An AB search is unaffected (it proxies
// Prowlarr), and an UNCONFIGURED AB tracker is not nudged at all.
func (ix *Indexer) rejectMissingABPasskey(w http.ResponseWriter, q url.Values, scope string, cfg *UpstreamConfig) bool {
	if scope != upstreamAB || !cfg.Enabled(upstreamAB) || !unusableABPasskey(cfg.ABPasskey) || !isFeedRequest(q) {
		return false
	}
	WriteError(w, "AnimeBytes passkey not set: save it in Settings → Indexer to serve the AnimeBytes feed")
	ix.log.Info("feed.request.refused", "scope", scope, "code", "ab_passkey_not_set")
	return true
}

// serveQuery runs the tracker query and renders the feed, translating the two
// local-fault outcomes (snapshot unavailable, total upstream failure) into Torznab
// errors, then logs the one INFO line per request and notes the read.
func (ix *Indexer) serveQuery(w http.ResponseWriter, r *http.Request, q url.Values, scope string, cfg *UpstreamConfig) {
	items, stats, fault := ix.query(r.Context(), q, scope, cfg)
	// A request that could not answer with a feed at all arrives as a fault carrying
	// its own Torznab error text: an empty 200 feed would read as a clean no-match,
	// silently recording the fault as a successful search. One arm here means a new
	// fault cannot be forgotten into a false-empty feed.
	if fault != nil {
		writeRefusal(w, fault.status, codeUnknown, fault.detail)
		ix.log.Info("feed.request.refused", "scope", scope, "code", fault.code)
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
			ix.log.Warn("feed.answer.timed_out", "detail", "the arr received a partial feed",
				"scope", scope, "rendered_items", rendered,
				"write_timeout", WriteTimeout(), "error", err)
		} else {
			ix.log.Debug("feed.answer.unsent", "detail", "the client received a partial feed",
				"scope", scope, "rendered_items", rendered, "error", err)
		}
	}
	if rendered < len(items) {
		// renderFeed degraded to a truncated-but-valid document (the byte budget);
		// without this WARN the request log would falsely report the full result count
		// while the arr received a partial feed. Counts only.
		ix.log.Warn("feed.answer.cut",
			"scope", scope,
			"requested_items", len(items),
			"rendered_items", rendered,
			"max_bytes", maxRenderedFeedBytes)
	}
	if rendered < len(items) {
		ix.facts.cut(ix.now())
	}
	// A tracker that is off answers an empty feed, and a request the feed does
	// not serve an empty list: neither shows that the arr gets releases.
	if err == nil && stats.answered && cfg.Enabled(scope) {
		ix.facts.read(requesterOf(q).class(), ix.now())
	}
	ix.log.Info("feed.request.answered",
		"scope", scope,
		"t", tFunction(q),
		"q", shownWords(q.Get("q")),
		"has_q", strings.TrimSpace(q.Get("q")) != "",
		"season", shownNumber(q.Get("season")),
		"ep", shownNumber(q.Get("ep")),
		"class", string(requesterOf(q).class()),
		"answered", stats.answered,
		"complete", err == nil,
		"feed", stats.feed,
		"upstream_fetched", stats.upstreamFetched,
		"upstream", stats.upstream,
		"curated", stats.curated,
		"catalogue", stats.catalogue,
		"placeholder", stats.placeholder,
		"identity_conflicts", stats.identityConflicts,
		"returned", rendered)
}
