// Package indexer serves a Torznab feed of SeaDex releases for Sonarr/Radarr.
package indexer

import (
	"log/slog"
	"net/http"
	"slices"
	"sync/atomic"

	"github.com/cplieger/bolttable/v2"
	"github.com/cplieger/go/httpserver"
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

	// upstreamNyaa / upstreamAB name the two proxied Prowlarr indexers. They double
	// as the per-tracker path segments the feed serves and as the scope values.
	upstreamNyaa = "nyaa"
	upstreamAB   = "ab"
)

// feedScopes is the closed, ordered set of tracker scopes the feed serves. It is
// the ONE enumeration: every site that iterates the scopes, tests membership or
// keys a per-scope map reads it, so adding SeaDex's third tracker is one entry
// here plus one arm in each per-scope FIELD switch.
var feedScopes = []string{upstreamNyaa, upstreamAB}

// validScope reports whether s is one of the feed's tracker scopes.
func validScope(s string) bool { return slices.Contains(feedScopes, s) }

// newScopeLatches builds one once-per-process WARN latch per feed scope.
func newScopeLatches() map[string]*atomic.Bool {
	m := make(map[string]*atomic.Bool, len(feedScopes))
	for _, scope := range feedScopes {
		m[scope] = new(atomic.Bool)
	}
	return m
}

// UpstreamConfig is the Prowlarr upstream wiring shared by the feed server
// (search proxying) and the feed writer (ask.go). ProwlarrAPIKey and
// ABPasskey are secrets and are never logged. An empty Nyaa/AnimeBytes URL
// disables that upstream. ABPasskey is appended to synthesized AB RSS download
// links (search links go through Prowlarr); empty DROPS the AB RSS feed entirely
// and makes a configured /ab feed answer with a Torznab <error> naming the
// missing passkey, so Prowlarr's save-test fails with a reason.
type UpstreamConfig struct {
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
func (c UpstreamConfig) torznabURL(scope string) string {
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
func (c UpstreamConfig) enabled(scope string) bool {
	return c.torznabURL(scope) != ""
}

// enablementOnly returns the ENABLEMENT half of c: the per-tracker off switches
// plus the AB passkey gate, with ProwlarrAPIKey dropped so neither constructor
// retains the Prowlarr credential (that field is REACHABILITY, consumed only
// inside the wired upstreams). Stated as an exclusion, not a keep-list, so a
// third tracker's URL is carried by both halves automatically.
func (c UpstreamConfig) enablementOnly() UpstreamConfig {
	c.ProwlarrAPIKey = ""
	return c
}

// Config is what the feed's server needs: the shared connections, APIKey (the
// feed's own secret, never logged), and the store the checks save the feed in.
type Config struct {
	APIKey string
	DB     *bolttable.DB
	Memory *Memory
	UpstreamConfig
}

// wireUpstreams builds one upstream per configured Prowlarr per-indexer Torznab
// URL, for the server (search proxying) or the feed writer (ask.go), so
// both query the exact tracker set the operator configured with the same client,
// headers and retry discipline. It is called by New and NewFeedWriter from the
// SAME UpstreamConfig those constructors read their enablement from, which is
// what binds enablement (which trackers may be served) and reachability (where
// they are queried) to one operator input.
func wireUpstreams(client *http.Client, log *slog.Logger, cfg UpstreamConfig) []*upstream {
	if client == nil {
		return nil
	}
	if log == nil {
		log = slog.Default()
	}
	var ups []*upstream
	for _, scope := range feedScopes {
		if !cfg.enabled(scope) {
			continue
		}
		ups = append(ups, newUpstream(client, log, scope, cfg.torznabURL(scope), cfg.ProwlarrAPIKey))
	}
	return ups
}

// Indexer answers searches with Prowlarr's results, filtered to what SeaDex
// lists, and the periodic RSS requests from the two feeds the checks make. It
// reads the store once, when it starts serving; after that each check hands
// its feed over once it is saved. No request reads the store or SeaDex.
type Indexer struct {
	cache  *served
	db     *bolttable.DB
	memory *Memory
	// log is set once in New and read per request without a lock, like enablement
	// and keyUnusable below: none is ever written after construction.
	log *slog.Logger
	// Field order below is govet fieldalignment's (pointers, then non-pointer
	// tails, then pointer-free values).
	noUpstreamWarned map[string]*atomic.Bool
	// enablement is the per-tracker off switch (a non-empty Torznab URL) plus the AB
	// passkey gate the request path reads - the same narrowing FeedWriter applies, so
	// the server retains no ProwlarrAPIKey.
	enablement UpstreamConfig
	// upstreams is wired once in New; immutable afterwards.
	upstreams []*upstream
	// searchReads is the read budget of one search reply (searchReadBudget),
	// set once in New.
	searchReads readBudget
	// verifyKey is the pre-hashed feed_api_key verifier, built once in New so
	// per-request verification hashes only the presented value. Immutable.
	verifyKey httpserver.StaticTokenVerifier
	// keyUnusable is the precomputed answer to the only question the serving path
	// asks about indexer.feed_api_key - is the gate usable at all - decided once in
	// New. The plaintext key is deliberately NOT retained: verification goes
	// through verifyKey, which holds only a digest. Immutable after New.
	keyUnusable bool
}

// New builds the feed's server and starts nothing: Serve reads the store. A nil
// client serves the feeds without searches. The connections come from cfg's own
// UpstreamConfig, so what is switched on and what is reached are one input.
func New(cfg *Config, log *slog.Logger, client *http.Client) *Indexer {
	if log == nil {
		log = slog.Default()
	}
	ix := &Indexer{
		log:              log,
		db:               cfg.DB,
		memory:           cfg.Memory,
		enablement:       cfg.enablementOnly(),
		verifyKey:        httpserver.NewStaticTokenVerifier(cfg.APIKey),
		keyUnusable:      unusableFeedKey(cfg.APIKey),
		cache:            &served{log: log, abPasskey: cfg.ABPasskey},
		upstreams:        wireUpstreams(client, log, cfg.UpstreamConfig),
		noUpstreamWarned: newScopeLatches(),
		searchReads:      searchReadBudget,
	}
	return ix
}
