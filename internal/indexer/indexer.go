// Package indexer serves a Torznab feed of SeaDex releases for Sonarr/Radarr.
package indexer

import (
	"cmp"
	"context"
	"log/slog"
	"net/http"
	"net/netip"
	"slices"
	"sync/atomic"
	"time"

	"github.com/cplieger/go/callgate"
	"github.com/cplieger/go/httpclient"
	"github.com/cplieger/seadex-scout/internal/feedscope"
	"github.com/cplieger/seadex-scout/internal/telemetry"
)

const (
	// dvfBest / dvfAlt are the download-volume-factor markers: 0.75 -> Freeleech25
	// (SeaDex best), 0.25 -> Freeleech75 (SeaDex alt).
	dvfBest = "0.75"
	dvfAlt  = "0.25"
	// markerTag rides on every marked item, so the arrs flag it Scene beside the
	// tier: best is Freeleech25 + Scene, alt Freeleech75 + Scene. Real trackers
	// emit 0.75 and 0.25 for partial freeleech, but no Cardigann or Jackett
	// definition can emit the scene tag, so the pair is unique to this feed.
	// https://github.com/Sonarr/Sonarr/blob/cab419ade8ac7fcab5bf80394ee492abd35d5f5a/src/NzbDrone.Core/Indexers/Torznab/TorznabRssParser.cs#L235-L280
	markerTag = "scene"

	// upstreamNyaa / upstreamAB name the two proxied Prowlarr indexers by their
	// feed scope; feedscope owns the closed set, so a third tracker is one
	// entry there plus one arm in each per-scope FIELD switch here.
	upstreamNyaa = feedscope.Nyaa
	upstreamAB   = feedscope.AB
)

// newScopeLatches builds one once-per-process WARN latch per feed scope.
func newScopeLatches() map[string]*atomic.Bool {
	scopes := feedscope.Names()
	m := make(map[string]*atomic.Bool, len(scopes))
	for _, scope := range scopes {
		m[scope] = new(atomic.Bool)
	}
	return m
}

// UpstreamConfig is one Indexer configuration as a save applies it: both
// Prowlarr Torznab URLs, the Prowlarr key, the AnimeBytes passkey and each
// scope's gate with the key's binding there. It is never changed once
// published: a request or a pass captures one (Upstreams.capture) and runs on
// it to its end. ProwlarrAPIKey and ABPasskey are secrets;
// TestSearchLogsNoSecretOrRejectedValue holds that a search logs neither. An
// empty Torznab URL turns its scope off. ABPasskey builds the AnimeBytes RSS
// download links (search links go through Prowlarr); while it is empty a
// configured /ab feed answers a Torznab <error> naming the missing passkey,
// so Prowlarr's save-test fails with a reason.
type UpstreamConfig struct {
	// Gates is each scope's gate and the key's binding on it, which every
	// query of that scope goes through; a scope with none sends ungated.
	Gates          map[string]ScopeGate
	NyaaTorznabURL string
	ABTorznabURL   string
	ProwlarrAPIKey string
	ABPasskey      string
}

// torznabURL returns the Prowlarr per-indexer Torznab URL configured for scope,
// or "" when that tracker is off (an unknown scope is off). It is the scope ->
// config-field half of the per-tracker vocabulary whose other half is
// match.go's trackerScope, so a third tracker is one case rather than five
// switches, and a site missed there fails asymmetrically.
func (c *UpstreamConfig) torznabURL(scope string) string {
	switch scope {
	case upstreamNyaa:
		return c.NyaaTorznabURL
	case upstreamAB:
		return c.ABTorznabURL
	}
	return ""
}

// Enabled reports whether scope may be wired, queried or served: an empty
// per-tracker Torznab URL is the documented off switch, and an unknown scope is
// never enabled.
func (c *UpstreamConfig) Enabled(scope string) bool {
	return c.torznabURL(scope) != ""
}

// Configured reports whether any scope is on: with none, the Torznab tree
// answers API Disabled.
func (c *UpstreamConfig) Configured() bool {
	return slices.ContainsFunc(feedscope.Names(), c.Enabled)
}

// Upstreams is how the feed server and the feed writer reach Prowlarr: the
// live configuration and the hooks every call reports to.
type Upstreams struct {
	// Live is the Indexer configuration now; nil, or a nil answer, turns
	// every scope off.
	Live func() *UpstreamConfig
	// Calls takes every Prowlarr call's outcome; nil records none.
	Calls *ScopeCalls
	// Observer is the httpclient observer of a scope's Prowlarr calls; nil
	// observes none.
	Observer func(scope string) httpclient.Observer
	// Redact is the rule every upstream text is logged and stored through:
	// the text with every secret the process holds and extra, an upstream's
	// own wire credentials, replaced, as one line. nil replaces extra only.
	Redact func(text string, extra ...string) string
}

// noUpstream is the configuration with every scope off.
var noUpstream = &UpstreamConfig{}

// capture is the configuration one request or pass runs on.
func (u *Upstreams) capture() *UpstreamConfig {
	if u.Live != nil {
		if c := u.Live(); c != nil {
			return c
		}
	}
	return noUpstream
}

// scopeWarns are one scope's onset latches, shared by every upstream wired
// for that scope, so a WARN marks the onset of a condition across requests
// and saves rather than once per wiring.
type scopeWarns struct {
	// drop and display bound filterDownloadURLs' two diagnostics to one WARN
	// per onset (plus one recovery INFO): a SYSTEMATIC condition - a Prowlarr
	// endpoint whose download links sit on another origin than the configured
	// Torznab URL, or an upstream emitting non-tracker display URLs - cannot
	// WARN once per query.
	drop, display atomic.Bool
}

// newScopeWarns builds one scopeWarns per feed scope.
func newScopeWarns() map[string]*scopeWarns {
	m := make(map[string]*scopeWarns, len(feedscope.Names()))
	for _, scope := range feedscope.Names() {
		m[scope] = &scopeWarns{}
	}
	return m
}

// ScopeGate is one Prowlarr scope's gate and the binding its queries run on.
type ScopeGate struct {
	Gate    *callgate.Gate
	Binding *callgate.Binding
}

// KeyVerifier answers which feed key a presented key is. It refuses with
// feedkeys.ErrNoneSet while no key is set at all and feedkeys.ErrRefused for
// any other key; any other error is a read fault.
type KeyVerifier interface {
	Verify(ctx context.Context, presented string) (telemetry.Key, error)
}

// Config is the indexer server's runtime settings: Upstreams, the live
// Prowlarr wiring; Keys (the feed's own gate; nil sets no key); Feed, the
// snapshot the server serves; Requests, which takes each request's record
// (nil records nothing); and TrustedProxies, the listener's trusted reverse
// proxies.
type Config struct {
	Requests RequestSink
	Keys     KeyVerifier
	Feed     *Feed
	// Now ages the served items and stamps each request's record; it must be
	// the FeedWriterConfig.Now that stamps the items' first_seen. nil is
	// time.Now.
	Now func() time.Time
	Upstreams
	// TrustedProxies are the reverse proxies whose X-Forwarded-For names the
	// caller, the set the UI tree resolves its callers over.
	TrustedProxies []netip.Prefix
}

// wiring builds the upstreams one captured configuration queries, for the
// server (search proxying) or the feed writer (title harvesting), so both
// query the exact tracker set the operator configured with the same client,
// headers and retry discipline. Each query is one call of class on its
// scope's gate: an arr's search waits on it, the harvest does not.
type wiring struct {
	client *http.Client
	log    *slog.Logger
	now    func() time.Time
	warns  map[string]*scopeWarns
	ups    Upstreams
	class  callgate.Class
}

func newWiring(client *http.Client, log *slog.Logger, now func() time.Time, ups *Upstreams, class callgate.Class) *wiring {
	return &wiring{client: client, log: log, now: now, ups: *ups, class: class, warns: newScopeWarns()}
}

// upstream is scope's upstream under cfg, nil while the scope is off or no
// client is set.
func (wr *wiring) upstream(cfg *UpstreamConfig, scope string) *upstream {
	if wr.client == nil || !cfg.Enabled(scope) {
		return nil
	}
	u := newUpstream(wr.client, wr.log, wr.now, scope, cfg.torznabURL(scope), cfg.ProwlarrAPIKey, wr.ups.Calls)
	u.class, u.warns, u.redact = wr.class, wr.warns[scope], wr.ups.Redact
	if wr.ups.Observer != nil {
		u.observer = wr.ups.Observer(scope)
	}
	if g := cfg.Gates[scope]; g.Gate != nil {
		gated := *wr.client
		gated.Transport = g.Gate.Wrap(cmp.Or(wr.client.Transport, http.DefaultTransport))
		u.http, u.bind = &gated, g.Binding
	}
	return u
}

// upstreams are the upstreams of every scope cfg turns on, in scope order.
func (wr *wiring) upstreams(cfg *UpstreamConfig) []*upstream {
	var ups []*upstream
	for _, scope := range feedscope.Names() {
		if u := wr.upstream(cfg, scope); u != nil {
			ups = append(ups, u)
		}
	}
	return ups
}

// Indexer serves searches by proxying Prowlarr filtered to SeaDex's curation, and
// periodic RSS checks from the two synthesized per-tracker feeds. Both come from
// the Snapshot feed holds, which the publish transaction swaps after it commits
// and the daemon installs from the store before the listener accepts; nothing on
// the request path loads, and the server never fetches SeaDex. Each request
// captures the Indexer configuration once, in admit, and runs on it to its end.
type Indexer struct {
	feed *Feed
	// now is Config.Now.
	now func() time.Time
	// log is set once in New and read per request without a lock, like keys
	// and wire below: none is ever written after construction.
	log *slog.Logger
	// requests is set once in New, like log; nil records nothing.
	requests RequestSink
	// keys verifies each request's feed key; nil holds none.
	keys KeyVerifier
	// wire builds each request's upstream from its captured configuration.
	wire *wiring
	// Field order below is govet fieldalignment's (pointers, then non-pointer
	// tails, then pointer-free values).
	noUpstreamWarned map[string]*atomic.Bool
	// trusted is Config.TrustedProxies (clientIP).
	trusted []netip.Prefix
}

// New builds the Torznab feed server from cfg, log, and the HTTP client its
// Prowlarr search proxy dials with. It is pure assembly and starts no work. A
// nil log falls back to slog.Default(); a nil client serves the snapshot
// without proxying searches; a nil cfg panics; a nil cfg.Feed answers every
// feed request with the unavailable Torznab error.
func New(cfg *Config, log *slog.Logger, client *http.Client) *Indexer {
	if log == nil {
		log = slog.Default()
	}
	ix := &Indexer{
		log:              log,
		requests:         cfg.Requests,
		now:              cfg.Now,
		keys:             cfg.Keys,
		feed:             cfg.Feed,
		noUpstreamWarned: newScopeLatches(),
		trusted:          cfg.TrustedProxies,
	}
	if ix.now == nil {
		ix.now = time.Now
	}
	ix.wire = newWiring(client, log, ix.now, &cfg.Upstreams, callgate.Person)
	return ix
}
