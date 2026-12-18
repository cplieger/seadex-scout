package indexer

import (
	"context"
	"encoding/base64"
	"errors"
	"log/slog"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	"github.com/cplieger/go/httpclient"
	"github.com/cplieger/go/textsafe"
	"github.com/cplieger/go/urlform"
	"github.com/cplieger/seadex-scout/internal/appinfo"
	"github.com/cplieger/seadex-scout/internal/credname"
	"github.com/cplieger/seadex-scout/internal/displaylink"
)

const (
	// upstreamMaxAttempts bounds the per-query retry.
	upstreamMaxAttempts = 3
	// upstreamMaxBytes bounds a single Torznab response before decode.
	upstreamMaxBytes = 8 << 20
	// minEmbeddedSecretLen is the length from which a query VALUE on the configured
	// feed URL is treated as a credential by upstreamSecrets even though its parameter
	// NAME says nothing about credentials.
	minEmbeddedSecretLen = 16
)

// upstreamAttemptTimeout bounds ONE Prowlarr Torznab attempt: fetch passes it to the
// retry loop (httpclient.WithAttemptTimeout), so the package enforces its own retry
// arithmetic instead of relying on the composition root to wire an http.Client.Timeout
// that matches.
var upstreamAttemptTimeout = 60 * time.Second

// upstreamBaseDelay bounds the per-query retry's backoff. A var, not a const,
// for the same reason upstreamAttemptTimeout is one: the package's retry-
// exhaustion tests would otherwise spend the real backoff in wall-clock time
// (TestMain shortens it, exactly as it does the harvest's politeness gap).
// Production reads the unchanged one-second value.
var upstreamBaseDelay = time.Second

// upstreamRateLimitWait bounds the wait before a 429 is retried, a Retry-After
// included: on the request path an arr's search timeout is running, and the
// harvest shares the cap because Prowlarr answers its 429s itself and an
// exhausted one latches the scope. A var for the same reason upstreamBaseDelay
// is one.
var upstreamRateLimitWait = 5 * time.Second

// upstream is one Prowlarr per-indexer Torznab endpoint (Nyaa or AnimeBytes).
// The feed proxies these to source real release data (title, seeders, size,
// Prowlarr-proxied download URL) and never talks to the trackers directly.
type upstream struct {
	http   *http.Client
	log    *slog.Logger
	name   string
	feed   string
	apiKey string
	// dropWarned / displayWarned bound the two filterDownloadURLs diagnostics to one
	// WARN per onset (plus one recovery INFO), so a SYSTEMATIC condition - a Prowlarr
	// endpoint whose emitted download links sit on a different origin than the
	// configured Torznab URL, or an upstream emitting non-tracker display URLs - cannot
	// WARN once per query.
	dropWarned    atomic.Bool
	displayWarned atomic.Bool
}

// newUpstream builds one Prowlarr per-indexer Torznab endpoint. It is the ONE
// construction site for the type, and wireUpstreams is its only caller, so
// every consumer's upstreams are built the same way from the same fields.
func newUpstream(client *http.Client, log *slog.Logger, name, feed, apiKey string) *upstream {
	return &upstream{http: client, log: log, name: name, feed: feed, apiKey: apiKey}
}

// search queries the Torznab endpoint with the forwarded params and returns the
// items that pass filterDownloadURLs' origin check.
func (u *upstream) search(ctx context.Context, params url.Values) ([]item, error) {
	items, feedURL, err := u.fetch(ctx, params)
	if err != nil {
		return nil, err
	}
	return u.filterDownloadURLs(items, feedURL), nil
}

// requestURL returns the Torznab request URL for params on the configured feed.
// The Prowlarr API key is sent as the X-Api-Key header (not a query param), so
// it never appears in a logged request URL.
func (u *upstream) requestURL(params url.Values) (*url.URL, error) {
	parsed, err := url.Parse(u.feed)
	if err != nil {
		// Deliberately NOT wrapped: a *url.Error echoes the raw configured URL, which
		// may carry a username-only userinfo token (validateHTTPURL accepts one), and
		// this error reaches the callers' warnings - the same redaction stance the
		// StatusError path below applies (CWE-532).
		return nil, errors.New("invalid upstream feed URL")
	}
	// Merge the Torznab params into RawQuery component-wise: appending to the
	// raw string would land them after any fragment on the configured
	// endpoint, where net/http strips them before sending.
	if enc := params.Encode(); enc != "" {
		if parsed.RawQuery != "" {
			parsed.RawQuery += "&"
		}
		parsed.RawQuery += enc
	}
	return parsed, nil
}

// fetch sends one Torznab query with the retry policy and returns the parsed
// items BEFORE filterDownloadURLs, with the request URL whose origin that filter
// checks them against.
func (u *upstream) fetch(ctx context.Context, params url.Values) ([]item, *url.URL, error) {
	parsed, err := u.requestURL(params)
	if err != nil {
		return nil, nil, err
	}
	reqURL := parsed.String()

	items, err := httpclient.Do(ctx,
		func(ctx context.Context) ([]item, error) {
			return u.fetchAndParse(ctx, reqURL)
		},
		httpclient.WithMaxAttempts(upstreamMaxAttempts),
		httpclient.WithBaseDelay(upstreamBaseDelay),
		httpclient.WithLabel("torznab "+u.name),
		// Without it the loop's Debug lines miss component=indexer.
		httpclient.WithLogger(u.log),
		// The callers (classifyHarvestError, fetchRaw) log a failed query with more
		// context, so the loop's own terminal WARN would double it.
		httpclient.WithExhaustedLevel(slog.LevelDebug),
		// The loop's bound, not a callback context: only the loop marks the expiry
		// of its own bound retryable.
		httpclient.WithAttemptTimeout(upstreamAttemptTimeout),
		// httpclient.IsTransient never retries a 429, whatever wraps it, so a
		// rate limit is retried here. The wait is capped well below
		// RetryAfterCap because an arr's Torznab search is waiting on this call.
		httpclient.WithRateLimitRetry(upstreamRateLimitWait))
	if err != nil {
		return nil, nil, err
	}
	return items, parsed, nil
}

// fetchOnce sends one Torznab query in a single attempt with no retry, bounded
// by ctx, and returns the parsed items before filterDownloadURLs.
func (u *upstream) fetchOnce(ctx context.Context, params url.Values) ([]item, error) {
	parsed, err := u.requestURL(params)
	if err != nil {
		return nil, err
	}
	return u.fetchAndParse(ctx, parsed.String())
}

// fetchAndParse performs ONE search attempt: a single bounded HTTP fetch followed by
// the Torznab decode.
func (u *upstream) fetchAndParse(ctx context.Context, reqURL string) ([]item, error) {
	// GetBytes owns the one-attempt HTTP mechanics: request construction, header
	// injection, transport-error reduction, non-2xx drain + *StatusError, the
	// Retry-After parse, and the bounded body read.
	body, err := httpclient.GetBytes(ctx, u.http, reqURL,
		httpclient.WithMaxAttempts(1),
		httpclient.WithHeaders(u.setHeaders),
		httpclient.WithMaxBodyBytes(upstreamMaxBytes),
		httpclient.WithLogger(u.log))
	if err != nil {
		return nil, attemptError(err)
	}
	if ctx.Err() != nil {
		// A body that arrived as ctx ended is not decoded: decoding up to
		// upstreamMaxBytes would outlast the caller's deadline.
		return nil, ctx.Err()
	}
	items, err := parseTorznab(body)
	if err != nil {
		return nil, u.classifyParseError(err)
	}
	return items, nil
}

// attemptError maps a GetBytes failure onto the retry taxonomy the enclosing
// Do reads. GetBytes runs with WithMaxAttempts(1), so its every failure exit
// arrives here and this function decides whether the search spends another of
// its upstreamMaxAttempts, except for a 429, which search's rate-limit option
// retries.
func attemptError(err error) error {
	if statusErr, ok := errors.AsType[*httpclient.StatusError](err); ok {
		// StatusError.IsTransient is GetBytes's own verdict less 429, which
		// search's rate-limit option retries.
		if !statusErr.IsTransient() {
			return statusErr
		}
		// Unwrap to the status itself: GetBytes's "retries exhausted after 0s"
		// prefix is noise for a budget the app deliberately set to one attempt.
		return &transientUpstreamError{err: statusErr, retryAfter: retryAfterHint(err)}
	}
	// A per-attempt deadline is NOT classified here: the enclosing Do installed the
	// bound (WithAttemptTimeout) and marks its expiry, which is the only place that can
	// tell the attempt's deadline from the caller's.
	return httpclient.LogSafeError(err)
}

// retryAfterHint returns the capped Retry-After an upstream asked for, or zero
// when it named none. The hint rides the error chain as an
// httpclient.RetryAfterHint implementer (GetBytes attaches it to the exhaustion
// error), and it is already bounded by httpclient.RetryAfterCap at the parse, so it
// satisfies the interface's pre-capped contract on the way back out.
func retryAfterHint(err error) time.Duration {
	if h, ok := errors.AsType[httpclient.RetryAfterHint](err); ok {
		return h.RetryAfterHint()
	}
	return 0
}

// upstreamSecrets returns every credential the app TRANSMITS to this upstream and must
// therefore keep out of an error message or log line (CWE-532): the X-Api-Key header
// value, plus any credential embedded in the CONFIGURED feed URL.
func (u *upstream) upstreamSecrets() []string {
	secrets := []string{u.apiKey}
	parsed, err := url.Parse(u.feed)
	if err != nil {
		return withQuotedForms(secrets)
	}
	if parsed.User != nil {
		secrets = append(secrets, userinfoSecrets(parsed.User)...)
	}
	for _, pair := range strings.FieldsFunc(parsed.RawQuery, isRawQuerySeparator) {
		name, value, hasValue := strings.Cut(pair, "=")
		if !hasValue {
			// A pair with no '=' carries no name/value split at all: the whole
			// token is what rides the outgoing request, so treat it as an
			// UNLABELLED value (credentialParamName has no name to judge, so the
			// minEmbeddedSecretLen floor alone decides - a structural flag like
			// "?rss" stays out, a bare token does not).
			name, value = "", name
		}
		if value == "" {
			continue
		}
		if !credentialParamName(name) && len(value) < minEmbeddedSecretLen {
			continue
		}
		secrets = append(secrets, value)
		if decoded, err := url.QueryUnescape(value); err == nil && decoded != value {
			secrets = append(secrets, decoded)
		}
	}
	return withQuotedForms(secrets)
}

// withQuotedForms adds each secret's strconv.Quote escaping where it differs from
// the secret: a generic decode error quotes the reflected value (strconv.NumError).
func withQuotedForms(secrets []string) []string {
	for _, secret := range secrets {
		if q := strconv.Quote(secret); q[1:len(q)-1] != secret {
			secrets = append(secrets, q[1:len(q)-1])
		}
	}
	return secrets
}

// userinfoSecrets returns every wire representation of a credential embedded in the
// configured feed URL's userinfo.
func userinfoSecrets(user *url.Userinfo) []string {
	username := user.Username()
	password, _ := user.Password()
	token := base64.StdEncoding.EncodeToString([]byte(username + ":" + password))
	return []string{username, password, "Basic " + token, token}
}

// isRawQuerySeparator reports whether r separates two raw query pairs. ';' is
// included because config's own credential scan treats it as a separator
// (urlform.RawQueryNames): net/url discards such a pair wholesale while the raw
// query - credential and all - still rides the outgoing request.
func isRawQuerySeparator(r rune) bool {
	return r == '&' || r == ';'
}

// credentialParamName reports whether a query-parameter name (possibly
// percent-encoded) names a credential, so its value is a secret regardless of
// length. The name vocabulary is internal/credname's - the same leaf
// internal/config's operator warning reads its exact-match list from - and this
// consumer takes the deliberately BROADER ContainsWord policy over it: a name
// config adds later is already covered here rather than silently unredacted.
func credentialParamName(name string) bool {
	decoded, err := url.QueryUnescape(name)
	if err != nil {
		decoded = name
	}
	return credname.ContainsWord(decoded)
}

// classifyParseError maps a parseTorznab failure onto the retry taxonomy. Every
// redaction caps at upstreamTextMaxBytes with the marker counted inside it, so
// upstreamDocError.Error()'s own sanitize pass is a no-op on its output.
func (u *upstream) classifyParseError(err error) error {
	secrets := u.upstreamSecrets()
	if docErr, ok := errors.AsType[*upstreamDocError](err); ok {
		// The document's code/description are attacker-influenced text and the request
		// carried the Prowlarr API key: a compromised upstream could reflect the key
		// into the error message, which httpclient.Do's retry logger and the harvest WARN
		// would then expand into the log stream (CWE-532).
		terminal := terminalTorznabCode(docErr.codeNum)
		docErr.code, _ = textsafe.RedactSingleLineCapped(docErr.code, upstreamTextMaxBytes, "...", secrets...)
		docErr.description, _ = textsafe.RedactSingleLineCapped(docErr.description, upstreamTextMaxBytes, "...", secrets...)
		if terminal {
			return docErr
		}
		return &transientUpstreamError{err: err}
	}
	if limitErr, ok := errors.AsType[*torznabLimitError](err); ok {
		// App-controlled message; keep it verbatim.
		return &transientUpstreamError{err: limitErr, malformedBody: true}
	}
	// A generic decode failure can quote body text verbatim (encoding/xml's strconv
	// errors), and the request carried the Prowlarr API key: redact any reflection of
	// it before the error reaches a log line, as the upstreamDocError path does.
	msg, _ := textsafe.RedactSingleLineCapped(err.Error(), upstreamTextMaxBytes, "...", secrets...)
	return &transientUpstreamError{err: errors.New(msg), malformedBody: true}
}

// terminalTorznabCode reports whether a Torznab <error> document's parsed code
// (upstreamDocError.codeNum, -1 for non-numeric) names a deterministic failure a retry
// cannot recover: the Newznab error ranges 100-199 (incorrect credentials, account
// problems) and 200-299 (missing or invalid request parameters) stay wrong on every
// attempt until the operator fixes configuration, so retrying only multiplies upstream
// load and warning noise while delaying the error.
func terminalTorznabCode(n int) bool {
	return n >= 100 && n < 300
}

// transientUpstreamError marks an upstream failure retryable for
// httpclient.Do (via the httpclient.Transient interface): a retryable
// status or a malformed successful body, neither of which IsTransient
// classifies on its own. retryAfter, when positive, is the upstream's parsed
// and capped Retry-After (httpclient parses it, so it can never exceed
// httpclient.RetryAfterCap), exposed through RetryAfterHint so Do
// waits the upstream-requested delay instead of its jittered backoff.
type transientUpstreamError struct {
	err           error
	retryAfter    time.Duration
	malformedBody bool
}

func (e *transientUpstreamError) Error() string                 { return e.err.Error() }
func (e *transientUpstreamError) Unwrap() error                 { return e.err }
func (*transientUpstreamError) IsTransient() bool               { return true }
func (e *transientUpstreamError) RetryAfterHint() time.Duration { return e.retryAfter }

var (
	_ httpclient.Transient      = (*transientUpstreamError)(nil)
	_ httpclient.RetryAfterHint = (*transientUpstreamError)(nil)
)

// malformedUpstreamBody reports whether err is (or wraps) the decode failure
// of a successful upstream response: the query reached the upstream and it
// answered 2xx, so the failure is scoped to the one result set that would not
// parse, not to the upstream's availability. Status failures (429/5xx,
// auth/config 4xx), transport errors, and a valid Torznab <error> document
// delivered with HTTP 200 (an upstream-scoped answer - see upstreamDocError)
// never carry the marker.
func malformedUpstreamBody(err error) bool {
	if tue, ok := errors.AsType[*transientUpstreamError](err); ok {
		return tue.malformedBody
	}
	// GetBytes reads the body only after its status check admitted a 2xx, so an
	// over-cap body is by construction the read failure of a SUCCESSFUL response - the
	// same class as a garbled or over-cardinality one, and scoped to the one result set
	// that came back too large rather than to the upstream's availability.
	_, tooLarge := errors.AsType[*httpclient.ResponseTooLargeError](err)
	return tooLarge
}

// filterDownloadURLs drops items whose download URL is not an absolute http(s)
// URL on the same origin as the configured Prowlarr Torznab endpoint. The
// curation lookup only proves an identifier is in the SeaDex snapshot; it does
// not bind the download target, so a tampered Prowlarr response could
// otherwise pair a curated id with an internal or attacker-controlled URL the
// arr then fetches as a curated release (SSRF / arbitrary download, CWE-918).
func (u *upstream) filterDownloadURLs(items []item, feedURL *url.URL) []item {
	return u.filterPages(feedURL, items)[0]
}

// filterPages is filterDownloadURLs over the pages one search fetched, returning
// each page's survivors in order. The pages are one observation, so the onset
// diagnostics move once per search, however many queries it sent.
func (u *upstream) filterPages(feedURL *url.URL, pages ...[]item) [][]item {
	out := make([][]item, len(pages))
	fetched, kept, dropped := 0, 0, 0
	blankedDisplay := 0
	// observedDisplay counts the display-URL fields actually INSPECTED on the surviving
	// items.
	observedDisplay := 0
	for p, items := range pages {
		out[p] = make([]item, 0, len(items))
		for i := range items {
			if !sameHTTPOrigin(items[i].DownloadURL, feedURL) {
				dropped++
				continue
			}
			observed, blanked := u.sanitizeItemDisplayURLs(&items[i])
			observedDisplay += observed
			blankedDisplay += blanked
			out[p] = append(out[p], items[i])
		}
		fetched += len(items)
		kept += len(out[p])
	}
	if fetched == 0 {
		// An empty page observes nothing: neither an onset nor a recovery.
		return out
	}
	u.reportDroppedDownloadURLs(dropped, kept, feedURL)
	if observedDisplay > 0 {
		// The display gate's observation set is the display-URL FIELDS actually
		// inspected, not the input page and not the surviving item count: when every
		// item is dropped for an off-origin download URL, or when the survivors carry
		// neither an InfoURL nor a GUID, no display URL was inspected at all.
		u.reportBlankedDisplayURLs(blankedDisplay, kept)
	}
	return out
}

// sanitizeItemDisplayURLs sanitizes one surviving item's two passthrough
// display-URL fields in place, returning how many of them were INSPECTED and
// how many were blanked (the counts filterDownloadURLs' onset ladder reads).
// An admitted field is rewritten to the gate's vouched spelling, which is not a
// blanking and must not be counted as one - the same accounting
// sanitizeSnapshotInfoURLs applies on the persisted side. A magnet GUID is
// cleared without being inspected or counted.
func (u *upstream) sanitizeItemDisplayURLs(it *item) (observed, blanked int) {
	// Prowlarr fills an empty Guid with the magnet URL
	// (https://github.com/Prowlarr/Prowlarr/blob/26a605e41f6156b959bc8f3ae5db4bec252106c5/src/NzbDrone.Core/Indexers/IndexerBase.cs#L111-L124),
	// and the Nyaa definition's prefer_magnet_links defaults on, leaving no
	// download URL. It is an identifier, not a display link, and item.guid()
	// falls back to the same torrent's InfoHash.
	if urlform.Classify(it.GUID).Scheme == "magnet" {
		it.GUID = ""
	}
	for _, field := range []*string{&it.InfoURL, &it.GUID} {
		if *field == "" {
			continue
		}
		observed++
		cleaned, ok := sanitizeDisplayURL(u.name, *field)
		if !ok {
			blanked++
		}
		*field = cleaned
	}
	return observed, blanked
}

// reportDroppedDownloadURLs logs the origin-filter outcome: the first
// transition into dropping items WARNs, subsequent dropping rounds stay at
// Debug, and the first clean round after a dropping one logs the recovery.
// The rejected URL itself is never logged.
func (u *upstream) reportDroppedDownloadURLs(dropped, kept int, feedURL *url.URL) {
	const msg = "upstream items dropped: download URL not on the Prowlarr endpoint origin"
	if dropped == 0 {
		if u.dropWarned.CompareAndSwap(true, false) {
			u.log.Info("upstream download URLs back on the Prowlarr endpoint origin", "upstream", u.name)
		}
		return
	}
	log := u.log.Debug
	if u.dropWarned.CompareAndSwap(false, true) {
		log = u.log.Warn
	}
	log(msg, "upstream", u.name, "dropped", dropped, "kept", kept,
		"expected_origin", feedURL.Scheme+"://"+feedURL.Host)
}

// reportBlankedDisplayURLs logs the display-URL sanitization outcome on the
// same first-transition-WARN ladder as reportDroppedDownloadURLs. Counts only:
// the rejected value is never logged (it can be attacker-shaped text).
func (u *upstream) reportBlankedDisplayURLs(blanked, kept int) {
	const msg = "upstream display URLs blanked: not the tracker's own canonical http(s) page URL"
	if blanked == 0 {
		if u.displayWarned.CompareAndSwap(true, false) {
			u.log.Info("upstream display URLs back on the tracker's canonical host", "upstream", u.name)
		}
		return
	}
	log := u.log.Debug
	if u.displayWarned.CompareAndSwap(false, true) {
		log = u.log.Warn
	}
	log(msg, "upstream", u.name, "blanked", blanked, "kept_items", kept)
}

// isHTTPScheme reports whether scheme is http or https, case-insensitively.
func isHTTPScheme(scheme string) bool {
	s := strings.ToLower(scheme)
	return s == "http" || s == "https"
}

// httpNoUserinfoURL parses raw and returns it when it is an absolute
// http or https URL free of userinfo. Its one consumer is sameHTTPOrigin,
// which gates a FETCH target and therefore stays on net/url (the parser of
// record for what the HTTP client will dial); the two DISPLAY gates -
// sanitizeDisplayURL here and snapshotInfoURLAllowed in reload.go - read
// their structural facts from urlform instead, because a browser is their
// parser of record. Anything else returns nil, false.
func httpNoUserinfoURL(raw string) (*url.URL, bool) {
	u, err := url.Parse(raw)
	if err != nil || u.User != nil {
		return nil, false
	}
	if !isHTTPScheme(u.Scheme) {
		return nil, false
	}
	return u, true
}

// sameHTTPOrigin reports whether raw is an absolute http or https URL, free of
// userinfo, whose ORIGIN matches origin's: scheme and hostname compared
// case-insensitively, port compared after defaulting an omitted one to the
// scheme's (80/443).
// Both comparisons fold ASCII-only, deliberately not strings.EqualFold: full
// Unicode folding has non-ASCII-to-ASCII mappings that move with the toolchain's
// fold table (U+0390, U+03B0 and U+FB05 gained them between Unicode 15 and 17),
// so it could launder a homograph host into a canonical one.
func sameHTTPOrigin(raw string, origin *url.URL) bool {
	parsed, ok := httpNoUserinfoURL(raw)
	if !ok {
		return false
	}
	if !urlform.EqualASCIIFold(parsed.Scheme, origin.Scheme) {
		return false
	}
	if urlform.FoldHostASCII(parsed.Hostname()) != urlform.FoldHostASCII(origin.Hostname()) {
		return false
	}
	return effectiveHTTPPort(parsed) == effectiveHTTPPort(origin)
}

// effectiveHTTPPort returns u's explicit port, or its http(s) scheme default
// when the authority omits one. Any other scheme yields the empty string, which
// still compares equal to itself - sameHTTPOrigin has already required an
// http(s) scheme on both sides.
func effectiveHTTPPort(u *url.URL) string {
	if port := u.Port(); port != "" {
		return port
	}
	switch strings.ToLower(u.Scheme) {
	case "http":
		return "80"
	case "https":
		return "443"
	default:
		return ""
	}
}

// httpDisplayForm admits a raw URL as a browser-destined DISPLAY link and
// returns its classified form: an absolute http(s) form, free of userinfo and of
// the smuggling shapes a browser reads differently from net/url. It is the shared
// admission prefix of BOTH sanitizeDisplayURL and trackerKeyFromURL (match.go,
// the curation IDENTITY gate), so relaxing it changes what mints a curation key
// too. Both consumers read f.Trimmed, the preprocessed string the vouch step
// judged, so admission, id extraction and the emitted link read one string.
func httpDisplayForm(raw string) (f urlform.Form, ok bool) {
	f = urlform.Classify(raw)
	if !displaylink.VouchForm(&f) || f.Host == "" {
		return urlform.Form{}, false
	}
	return f, true
}

// sanitizeDisplayURL reports whether raw is a display-admissible URL
// (httpDisplayForm) whose host belongs to the scope's own tracker (scopeOfHost),
// and returns the VOUCHED spelling to emit - urlform's WHATWG-preprocessed
// Form.Trimmed, the string the gate judged. On refusal the caller blanks the field
// and the item survives (writeItem omits an empty <comments>; item.guid() falls
// back to InfoHash/DownloadURL). Emitting the original would hand the arr UI a
// link net/url refuses to parse ("http://nyaa.si  " is vouched on the browser's
// reading) and key the GUID off a spelling trackerKeyFromURL does not.
func sanitizeDisplayURL(scope, raw string) (cleaned string, ok bool) {
	f, ok := httpDisplayForm(raw)
	if !ok {
		return "", false
	}
	if scope == "" || scopeOfHost(f.Host) != scope {
		return "", false
	}
	return f.Trimmed, true
}

// setHeaders sets the User-Agent, Accept, and the Prowlarr API key header.
func (u *upstream) setHeaders(req *http.Request) {
	req.Header.Set("User-Agent", appinfo.UserAgent)
	req.Header.Set("Accept", "application/rss+xml, application/xml")
	if u.apiKey != "" {
		req.Header.Set("X-Api-Key", u.apiKey)
	}
}
