package indexer

import (
	"context"
	"encoding/base64"
	"errors"
	"log/slog"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/cplieger/go/callgate"
	"github.com/cplieger/go/core/urlform"
	"github.com/cplieger/go/httpclient/v2"
	"github.com/cplieger/seadex-scout/internal/appinfo"
	"github.com/cplieger/seadex-scout/internal/credname"
	"github.com/cplieger/seadex-scout/internal/displaylink"
)

const (
	// upstreamMaxBytes bounds a single Torznab response before decode.
	upstreamMaxBytes = 8 << 20
	// minEmbeddedSecretLen is the length from which a query VALUE on the configured
	// feed URL is treated as a credential by upstreamSecrets even though its parameter
	// NAME says nothing about credentials.
	minEmbeddedSecretLen = 16
)

// upstreamAttemptTimeout bounds a Prowlarr Torznab query's one attempt
// (httpclient.WithAttemptTimeout), so the package owns the bound instead of
// relying on the composition root to wire an http.Client.Timeout that matches.
var upstreamAttemptTimeout = 60 * time.Second

// upstream is one Prowlarr per-indexer Torznab endpoint (Nyaa or AnimeBytes).
// The feed proxies these to source real release data (title, seeders, size,
// Prowlarr-proxied download URL) and never talks to the trackers directly.
type upstream struct {
	http *http.Client
	// bind is the scope's gate binding each query is one call on, of class;
	// nil sends ungated.
	bind  *callgate.Binding
	log   *slog.Logger
	calls *ScopeCalls
	now   func() time.Time
	// warns are the scope's onset latches (scopeWarns).
	warns *scopeWarns
	// redact is Upstreams.Redact (text).
	redact func(text string, extra ...string) string
	name   string
	feed   string
	apiKey string
	class  callgate.Class
}

// text is s, upstream-written text, as a log line or a stored row may carry
// it: through the one rule for such text, with u's own wire credentials
// replaced too.
func (u *upstream) text(s string) string { return u.redact(s, u.upstreamSecrets()...) }

// quoted reports whether s, upstream-written text, holds one of u's own wire
// credentials or an address, which can hold another.
func (u *upstream) quoted(s string) bool {
	return strings.Contains(s, "://") || slices.ContainsFunc(u.upstreamSecrets(), func(secret string) bool { return secret != "" && strings.Contains(s, secret) })
}

// call runs fn once, as a call of u's class on its binding when it has one.
func (u *upstream) call(ctx context.Context, fn func(context.Context) error) error {
	if u.bind == nil {
		return fn(ctx)
	}
	return u.bind.Call(ctx, u.class, fn)
}

// search queries the Torznab endpoint with the forwarded params and returns the
// parsed items. The Prowlarr API key is sent as the X-Api-Key header (not a
// query param), so it never appears in a logged request URL
// (TestUpstreamSearchPreservesExistingQuery). It returns the
// filtered items plus the RAW parsed-item count of the response (before
// filterDownloadURLs), so the request log line's upstream_fetched reports what
// the upstream actually returned, not what survived the origin
// filter.
func (u *upstream) search(ctx context.Context, params url.Values) ([]item, int, error) {
	parsed, err := u.target(params)
	if err != nil {
		return nil, 0, err
	}
	reqURL := parsed.String()

	// The send time is the daemon's clock, the latency the monotonic one.
	sent, start := u.now(), time.Now()
	var items []item
	err = u.call(ctx, func(ctx context.Context) error {
		items, err = httpclient.Do(ctx,
			func(ctx context.Context) ([]item, error) {
				return u.fetchAndParse(ctx, reqURL)
			},
			httpclient.WithMaxAttempts(1),
			httpclient.WithLabel("torznab "+u.name),
			httpclient.WithLogger(u.log),
			// Both callers of search log the failed query with more context (the
			// harvest names the show, the request path the upstream).
			httpclient.WithExhaustedLevel(slog.LevelDebug),
			// The attempt's bound is Do's, which marks its expiry apart from the
			// caller's own deadline (httpclient.AttemptTimeout).
			httpclient.WithAttemptTimeout(upstreamAttemptTimeout))
		return err
	})
	u.record(sent, time.Since(start), err, err != nil && ctx.Err() != nil)
	if err != nil {
		return nil, 0, err
	}
	return u.filterDownloadURLs(items, parsed), len(items), nil
}

// target is u's address with params added to its query.
func (u *upstream) target(params url.Values) (*url.URL, error) {
	parsed, err := url.Parse(u.feed)
	if err != nil {
		// Not wrapped: a *url.Error echoes the configured URL, which may carry a
		// userinfo token (TestSearchRejectsUnparseableUpstreamURLs; CWE-532).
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

// searchTries is how often a search is sent at most, and longestPause the longest pause
// Prowlarr may ask for that is waited out, since Sonarr waits for the answer.
const (
	searchTries  = 3
	longestPause = 5 * time.Second
)

// searchAgain is search, sent again after a failure that can pass by itself. Each send is
// a call of its own at the gate, and a gate that refuses one ends it.
func (u *upstream) searchAgain(ctx context.Context, params url.Values) (items []item, fetched int, err error) {
	backoff := time.Second
	for try := 1; ; try++ {
		got, n, failed := u.search(ctx, params)
		if _, refused := errors.AsType[*callgate.RefusedError](failed); refused && err != nil {
			return nil, 0, err
		}
		items, fetched, err = got, n, failed
		pause, again := pauseAfter(err)
		if !again || try == searchTries || againWait(ctx, max(pause, httpclient.JitteredBackoff(backoff))) != nil {
			return items, fetched, err
		}
		backoff = httpclient.SafeDouble(backoff)
	}
}

// againWait is searchAgain's wait, a variable for the tests that fail a search on the
// real clock.
var againWait = httpclient.SleepCtx

// pauseAfter reports whether a search that failed with err is sent again, and the pause
// Prowlarr asked for. A gate holds a 429 that names none for a minute at least, and after
// a search that ran into its time limit there is too little time left for another.
func pauseAfter(err error) (pause time.Duration, again bool) {
	status, pause := statusOf(err)
	return pause, pause <= longestPause && !httpclient.IsAttemptTimeout(err) && (httpclient.IsTransient(err) || status == http.StatusTooManyRequests && pause > 0)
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
		// Its line about a slow answer names the server, which both trackers share.
		httpclient.WithLogger(u.log.With("upstream", u.name)))
	if err != nil {
		return nil, attemptError(err)
	}
	items, err := parseTorznab(body)
	if err != nil {
		return nil, u.classifyParseError(err)
	}
	return items, nil
}

// attemptError marks a GetBytes failure transient where its status is, so
// the query's observed outcome reads it so; GetBytes runs one attempt and
// leaves that verdict to its caller.
func attemptError(err error) error {
	if statusErr, ok := errors.AsType[*httpclient.StatusError](err); ok {
		if !statusErr.IsTransient() {
			return statusErr
		}
		// Unwrap to the status itself: GetBytes's "retries exhausted after 0s"
		// prefix is noise for a budget the app deliberately set to one attempt.
		return &transientUpstreamError{err: statusErr}
	}
	// A per-attempt deadline is NOT classified here: the enclosing Do installed the
	// bound (WithAttemptTimeout) and marks its expiry, which is the only place that can
	// tell the attempt's deadline from the caller's.
	return httpclient.LogSafeError(err)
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
// included as urlform.RawQueryNames includes it: net/url discards such a pair
// wholesale while the raw query - credential and all - still rides the
// outgoing request.
func isRawQuerySeparator(r rune) bool {
	return r == '&' || r == ';'
}

// credentialParamName reports whether a query-parameter name (possibly
// percent-encoded) names a credential, so its value is a secret regardless of
// length. It takes the broader ContainsWord match, because a missed name leaks
// a secret and an extra one costs nothing.
func credentialParamName(name string) bool {
	decoded, err := url.QueryUnescape(name)
	if err != nil {
		decoded = name
	}
	return credname.ContainsWord(decoded)
}

// classifyParseError maps a parseTorznab failure onto the transient taxonomy,
// with every upstream-written text in it through u.text.
func (u *upstream) classifyParseError(err error) error {
	if docErr, ok := errors.AsType[*upstreamDocError](err); ok {
		// A compromised upstream can reflect a secret into the document's code or
		// description, and a Prowlarr error can quote a tracker link holding the
		// AnimeBytes passkey; the scope's stored last error keeps this text
		// (TestUpstreamSearchRedactsAPIKeyInTorznabErrorDoc; CWE-532).
		terminal := terminalTorznabCode(docErr.codeNum)
		docErr.code, docErr.description = u.text(docErr.code), u.text(docErr.description)
		if terminal {
			return docErr
		}
		return &transientUpstreamError{err: err}
	}
	if limitErr, ok := errors.AsType[*torznabLimitError](err); ok {
		// App-controlled message; keep it verbatim.
		return &transientUpstreamError{err: limitErr, malformedBody: true}
	}
	// A generic decode failure can echo body text verbatim (encoding/xml quotes the
	// unparsed <size>/length value), and the scope's stored last error keeps it
	// (TestUpstreamSearchRedactsAndBoundsGenericDecodeError).
	return &transientUpstreamError{err: errors.New(u.text(err.Error())), malformedBody: true}
}

// terminalTorznabCode reports whether a Torznab <error> document's parsed code
// (upstreamDocError.codeNum, -1 for non-numeric) names a deterministic failure: the
// Newznab error ranges 100-199 (incorrect credentials, account problems) and 200-299
// (missing or invalid request parameters) stay wrong until the operator fixes
// configuration, so they are never marked transient.
func terminalTorznabCode(n int) bool {
	return n >= 100 && n < 300
}

// transientUpstreamError marks an upstream failure transient (the
// httpclient.Transient interface) for the query's observed outcome: a
// self-healing status or a malformed successful body, neither of which
// IsTransient classifies on its own.
type transientUpstreamError struct {
	err           error
	malformedBody bool
}

func (e *transientUpstreamError) Error() string   { return e.err.Error() }
func (e *transientUpstreamError) Unwrap() error   { return e.err }
func (*transientUpstreamError) IsTransient() bool { return true }

var _ httpclient.Transient = (*transientUpstreamError)(nil)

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
	out := make([]item, 0, len(items))
	dropped := 0
	blankedDisplay := 0
	// observedDisplay counts the display-URL fields actually INSPECTED on the surviving
	// items.
	observedDisplay := 0
	for i := range items {
		if !sameHTTPOrigin(items[i].DownloadURL, feedURL) {
			dropped++
			continue
		}
		observed, blanked := u.sanitizeItemDisplayURLs(&items[i])
		observedDisplay += observed
		blankedDisplay += blanked
		out = append(out, items[i])
	}
	if len(items) == 0 {
		// An empty page observes nothing: neither an onset nor a recovery.
		return out
	}
	u.reportDroppedDownloadURLs(dropped, len(out), feedURL)
	if observedDisplay > 0 {
		// The display gate's observation set is the display-URL FIELDS actually
		// inspected, not the input page and not the surviving item count: when every
		// item is dropped for an off-origin download URL, or when the survivors carry
		// neither an InfoURL nor a GUID, no display URL was inspected at all.
		u.reportBlankedDisplayURLs(blankedDisplay, len(out))
	}
	return out
}

// sanitizeItemDisplayURLs sanitizes one surviving item's two passthrough
// display-URL fields in place, returning how many of them were INSPECTED and
// how many were blanked (the counts filterDownloadURLs' onset ladder reads).
// An admitted field is rewritten to the gate's vouched spelling, which is not a
// blanking and must not be counted as one. A magnet GUID is cleared without
// being inspected or counted.
func (u *upstream) sanitizeItemDisplayURLs(it *item) (observed, blanked int) {
	// Prowlarr fills an empty Guid with the tracker's download URL, else the
	// magnet URL, else the page URL
	// (https://github.com/Prowlarr/Prowlarr/blob/26a605e41f6156b959bc8f3ae5db4bec252106c5/src/NzbDrone.Core/Indexers/IndexerBase.cs#L111-L124);
	// the recorded Nyaa answer carries a magnet on every item. A magnet is an
	// identifier, not a display link, so it is cleared. The GUID a curated
	// result is served under is never this field: markAndDedupe rebuilds it
	// from the identity curation accepted (searchIdentity).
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
// The rejected URL is not logged (TestSearchLogsNoSecretOrRejectedValue).
func (u *upstream) reportDroppedDownloadURLs(dropped, kept int, feedURL *url.URL) {
	if dropped == 0 {
		if u.warns.drop.CompareAndSwap(true, false) {
			u.log.Info("feed.download_urls.recovered", "detail", "the download URLs are on the address of Prowlarr again", "upstream", u.name)
		}
		return
	}
	level := slog.LevelDebug
	if u.warns.drop.CompareAndSwap(false, true) {
		level = slog.LevelWarn
	}
	u.log.Log(context.Background(), level, "feed.download_urls.foreign", "detail", "results were dropped, because their download URL is not on the address of Prowlarr", "upstream", u.name, "dropped", dropped, "kept", kept,
		"expected_origin", feedURL.Scheme+"://"+feedURL.Host)
}

// reportBlankedDisplayURLs logs the display-URL sanitization outcome on the
// same first-transition-WARN ladder as reportDroppedDownloadURLs. It logs
// counts only, never the rejected value (TestSearchLogsNoSecretOrRejectedValue).
func (u *upstream) reportBlankedDisplayURLs(blanked, kept int) {
	if blanked == 0 {
		if u.warns.display.CompareAndSwap(true, false) {
			u.log.Info("feed.display_urls.recovered", "detail", "the page URLs are on the tracker's own host again", "upstream", u.name)
		}
		return
	}
	level := slog.LevelDebug
	if u.warns.display.CompareAndSwap(false, true) {
		level = slog.LevelWarn
	}
	u.log.Log(context.Background(), level, "feed.display_urls.foreign", "detail", "page URLs were left out, because they are not on the tracker's own host", "upstream", u.name, "blanked", blanked, "kept_items", kept)
}

// isHTTPScheme reports whether scheme is http or https, case-insensitively.
func isHTTPScheme(scheme string) bool {
	s := strings.ToLower(scheme)
	return s == "http" || s == "https"
}

// httpNoUserinfoURL parses raw and returns it when it is an absolute
// http or https URL free of userinfo. Its one consumer is sameHTTPOrigin,
// which gates a FETCH target and therefore stays on net/url (the parser of
// record for what the HTTP client will dial); the DISPLAY gate,
// sanitizeDisplayURL, reads its structural facts from urlform instead, because
// a browser is its parser of record. Anything else returns nil, false.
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
// Form.Trimmed, the string the gate judged. It is a host and syntax gate only:
// an admitted URL keeps its whole path, query and fragment, so it is curation
// evidence and never served (searchIdentity rebuilds the GUID and comments
// link). On refusal the caller blanks the field and the item survives, to be
// matched by its other signals.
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
