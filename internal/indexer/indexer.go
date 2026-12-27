// Package indexer serves a Torznab feed of SeaDex releases for Sonarr/Radarr.
package indexer

import (
	"cmp"
	"context"
	"log/slog"
	"net/http"
	"net/netip"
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

// UpstreamConfig is the Prowlarr upstream wiring shared by the feed server
// (search proxying) and the feed writer (title harvesting). ProwlarrAPIKey and
// ABPasskey are secrets; TestSearchLogsNoSecretOrRejectedValue holds that a
// search logs neither. An empty Nyaa/AnimeBytes URL
// disables that upstream. ABPasskey is appended to synthesized AB RSS download
// links (search links go through Prowlarr); empty DROPS the AB RSS feed entirely
// and makes a configured /ab feed answer with a Torznab <error> naming the
// missing passkey, so Prowlarr's save-test fails with a reason.
type UpstreamConfig struct {
	// Calls takes every Prowlarr call's outcome; nil records none.
	Calls *ScopeCalls
	// Observer is the httpclient observer of a scope's Prowlarr calls; nil
	// observes none.
	Observer func(scope string) httpclient.Observer
	// Gate is a scope's gate and the Prowlarr key's binding on it, which
	// every query of that scope goes through; nil, or a zero ScopeGate, sends
	// ungated.
	Gate           func(scope string) ScopeGate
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

// enabled reports whether scope may be wired, queried or served: an empty
// per-tracker Torznab URL is the documented off switch, and an unknown scope is
// never enabled.
func (c *UpstreamConfig) enabled(scope string) bool {
	return c.torznabURL(scope) != ""
}

// enablementOnly returns the ENABLEMENT half of c: the per-tracker off switches
// plus the AB passkey gate, with ProwlarrAPIKey dropped so neither constructor
// retains the Prowlarr credential (that field is REACHABILITY, consumed only
// inside the wired upstreams). Stated as an exclusion, not a keep-list, so a
// third tracker's URL is carried by both halves automatically.
func (c *UpstreamConfig) enablementOnly() UpstreamConfig {
	e := *c
	e.ProwlarrAPIKey = ""
	return e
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

// Config is the indexer server's runtime settings: the embedded shared upstream
// wiring, Keys (the feed's own gate; nil sets no key), Feed, the snapshot the
// server serves, Requests, which takes each request's record (nil records
// nothing), and TrustedProxies, the listener's trusted reverse proxies.
type Config struct {
	Requests RequestSink
	Keys     KeyVerifier
	Feed     *Feed
	// Now ages the served items and stamps each request's record; it must be
	// the FeedWriterConfig.Now that stamps the items' first_seen. nil is
	// time.Now.
	Now func() time.Time
	UpstreamConfig
	// TrustedProxies are the reverse proxies whose X-Forwarded-For names the
	// caller, the set the UI tree resolves its callers over.
	TrustedProxies []netip.Prefix
}

// wireUpstreams builds one upstream per configured Prowlarr per-indexer Torznab
// URL, for the server (search proxying) or the feed writer (title harvesting), so
// both query the exact tracker set the operator configured with the same client,
// headers and retry discipline. It is called by New and NewFeedWriter from the
// SAME UpstreamConfig those constructors read their enablement from, which is
// what binds enablement (which trackers may be served) and reachability (where
// they are queried) to one operator input. Each query is one call of class on
// its scope's gate: an arr's search waits on it, the harvest does not.
func wireUpstreams(client *http.Client, log *slog.Logger, now func() time.Time, cfg *UpstreamConfig, class callgate.Class) []*upstream {
	if client == nil {
		return nil
	}
	if log == nil {
		log = slog.Default()
	}
	var ups []*upstream
	for _, scope := range feedscope.Names() {
		if !cfg.enabled(scope) {
			continue
		}
		u := newUpstream(client, log, now, scope, cfg.torznabURL(scope), cfg.ProwlarrAPIKey, cfg.Calls)
		u.class = class
		if cfg.Observer != nil {
			u.observer = cfg.Observer(scope)
		}
		if cfg.Gate != nil {
			if g := cfg.Gate(scope); g.Gate != nil {
				gated := *client
				gated.Transport = g.Gate.Wrap(cmp.Or(client.Transport, http.DefaultTransport))
				u.http, u.bind = &gated, g.Binding
			}
		}
		ups = append(ups, u)
	}
	return ups
}

// Indexer serves searches by proxying Prowlarr filtered to SeaDex's curation, and
// periodic RSS checks from the two synthesized per-tracker feeds. Both come from
// the Snapshot feed holds, which the publish transaction swaps after it commits
// and the daemon installs from the store before the listener accepts; nothing on
// the request path loads, and the server never fetches SeaDex.
type Indexer struct {
	feed *Feed
	// now is Config.Now.
	now func() time.Time
	// log is set once in New and read per request without a lock, like enablement
	// and keys below: none is ever written after construction.
	log *slog.Logger
	// requests is set once in New, like log; nil records nothing.
	requests RequestSink
	// keys verifies each request's feed key; nil holds none.
	keys KeyVerifier
	// Field order below is govet fieldalignment's (pointers, then non-pointer
	// tails, then pointer-free values).
	noUpstreamWarned map[string]*atomic.Bool
	// enablement is the per-tracker off switch (a non-empty Torznab URL) plus the AB
	// passkey gate the request path reads - the same narrowing FeedWriter applies, so
	// the server retains no ProwlarrAPIKey.
	enablement UpstreamConfig
	// upstreams is wired once in New; immutable afterwards.
	upstreams []*upstream
	// trusted is Config.TrustedProxies (clientIP).
	trusted []netip.Prefix
}

// New builds the Torznab feed server from cfg, log, and the HTTP client its
// Prowlarr search proxy dials with. It is pure assembly and starts no work. A
// nil log falls back to slog.Default(); a nil client serves the snapshot
// without proxying searches; a nil cfg panics; a nil cfg.Feed answers every
// feed request with the unavailable Torznab error. The upstreams are wired
// HERE, from cfg's own UpstreamConfig, so the server's enablement gates and its
// reachability can never describe different operator input.
func New(cfg *Config, log *slog.Logger, client *http.Client) *Indexer {
	if log == nil {
		log = slog.Default()
	}
	ix := &Indexer{
		log:              log,
		requests:         cfg.Requests,
		now:              cfg.Now,
		enablement:       cfg.enablementOnly(),
		keys:             cfg.Keys,
		feed:             cfg.Feed,
		noUpstreamWarned: newScopeLatches(),
		trusted:          cfg.TrustedProxies,
	}
	if ix.now == nil {
		ix.now = time.Now
	}
	ix.upstreams = wireUpstreams(client, log, ix.now, &cfg.UpstreamConfig, callgate.Person)
	return ix
}
