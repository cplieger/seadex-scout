package main

import (
	"context"
	"fmt"
	"log/slog"
	"net/http"
	"net/netip"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/cplieger/access/account"
	"github.com/cplieger/arrapi/v4/radarr"
	"github.com/cplieger/arrapi/v4/sonarr"
	"github.com/cplieger/go/callgate"
	"github.com/cplieger/go/envx"
	"github.com/cplieger/go/httpserver/v3"
	"github.com/cplieger/go/masked"
	"github.com/cplieger/seadex-scout/internal/accounts"
	"github.com/cplieger/seadex-scout/internal/arrwalk"
	"github.com/cplieger/seadex-scout/internal/arrwatch"
	"github.com/cplieger/seadex-scout/internal/feedkeys"
	"github.com/cplieger/seadex-scout/internal/feedscope"
	"github.com/cplieger/seadex-scout/internal/gates"
	"github.com/cplieger/seadex-scout/internal/healthstate"
	"github.com/cplieger/seadex-scout/internal/indexer"
	"github.com/cplieger/seadex-scout/internal/inputs"
	"github.com/cplieger/seadex-scout/internal/library"
	"github.com/cplieger/seadex-scout/internal/overrides"
	"github.com/cplieger/seadex-scout/internal/passes"
	"github.com/cplieger/seadex-scout/internal/scout"
	"github.com/cplieger/seadex-scout/internal/server"
	"github.com/cplieger/seadex-scout/internal/settings"
	"github.com/cplieger/seadex-scout/internal/store"
	"github.com/cplieger/seadex-scout/internal/wire"
)

// The daemon's fixed paths under /config. Vars only so the functional and
// e2e builds' applyTestHooks can move them.
var (
	defaultDataDir           = "/config"
	defaultTriggerSocketPath = "/config/run/trigger.sock"
	defaultAdminSocketPath   = "/config/run/admin.sock"
	defaultSetupTokenPath    = "/config/run/setup-token" //nolint:gosec // G101: the file's path, not a credential
	defaultKeyPath           = "/config/keys/seadex-scout.key"
)

// envKeyPath names the key file's path; unset, it is defaultKeyPath.
const envKeyPath envx.Key = "SEADEX_SCOUT_KEY_PATH"

// readKeyPath reads the key file's path once at start, edge-trimmed. A path
// that is not absolute is an error naming the variable.
func readKeyPath() (string, error) {
	path := strings.TrimSpace(envx.String(envKeyPath))
	if path == "" {
		path = defaultKeyPath
	}
	if !filepath.IsAbs(path) {
		return "", fmt.Errorf("%s must be an absolute path", envKeyPath)
	}
	return path, nil
}

// healthProbeAddr is the ops listener's address, as the daemon reads it.
func healthProbeAddr() string { return server.OpsAddr(envx.String(server.OpsListenVar)) }

// envTrustedProxies lists the reverse proxies whose X-Forwarded-For names
// the client.
const envTrustedProxies envx.Key = "SEADEX_SCOUT_TRUSTED_PROXIES"

const proxyRefusedLine = "ignored a trusted proxy entry that is not one IP address"

// listenEnv is the listeners' environment, read once at start.
type listenEnv struct {
	// addr is the product port's address; "" is the server's own.
	addr string
	// ops is OPS_LISTEN_ADDR's raw value, which the server parses.
	ops     string
	hosts   []string
	proxies []netip.Prefix
}

// readListenEnv reads the ops listener's address and the host check's extra
// host names, which the server parses and filters itself, and the trusted
// proxies. A proxy entry that is not one address, a range included, is
// dropped with an ERROR naming its position, never its text, which may be a
// miswired credential: dropping one stops reading that proxy's
// X-Forwarded-For and X-Forwarded-Proto, so requests through it read as plain
// HTTP.
func readListenEnv() listenEnv {
	var proxies []netip.Prefix
	for i, e := range strings.Split(envx.String(envTrustedProxies), ",") {
		p, invalid := httpserver.ParseCIDRs([]string{e})
		proxies = append(proxies, p...)
		if len(invalid) > 0 {
			slog.Error(proxyRefusedLine,
				"variable", string(envTrustedProxies), "position", i+1)
		}
	}
	return listenEnv{
		ops:     envx.String(server.OpsListenVar),
		hosts:   httpserver.SplitHostSetting(envx.String(wire.AllowedHostsVar)),
		proxies: proxies,
	}
}

// fetchParts are the settings parts a pass's fetch half, the feed's
// upstreams and the listener's public URL are built from, as the start read
// gives them.
type fetchParts struct {
	// connectionsAt is when connections was saved.
	connectionsAt time.Time
	connections   settings.Connections
	indexer       settings.Indexer
	filters       settings.Filters
	security      settings.Security
	checks        settings.Checks
	// connectionsVersion and filtersVersion are the parts' stored versions.
	connectionsVersion, filtersVersion uint64
}

// unreadEffect is what the daemon does while a part cannot be read.
var unreadEffect = map[settings.PartName]string{
	settings.PartConnections: "every check fails",
	settings.PartFilters:     "every check fails",
	settings.PartChecks:      "the default schedule applies",
	settings.PartIndexer:     "every check fails and the Torznab feed is not served",
	settings.PartSecurity:    "every check fails and the host check admits no public URL, so the web UI, /healthz and /metrics refuse that name",
}

// readFetchParts reads the parts in one read; a part with no row is its
// default. A part that cannot be read is logged and holds its default: the
// start goes on, and a check reads the part again and fails.
func readFetchParts(ctx context.Context, db *store.Store, t *settings.Tables) fetchParts {
	var f fetchParts
	err := db.View(ctx, func(r *store.ReadTx) error {
		f = fetchParts{}
		readPart(settings.PartConnections, &f.connections, t.Connections, r)
		if m, err := t.Meta(r, settings.PartConnections); err == nil {
			f.connectionsVersion, f.connectionsAt = m.Version, m.SavedAt
		}
		if m, err := t.Meta(r, settings.PartFilters); err == nil {
			f.filtersVersion = m.Version
		}
		readPart(settings.PartChecks, &f.checks, t.Checks, r)
		readPart(settings.PartFilters, &f.filters, t.Filters, r)
		readPart(settings.PartIndexer, &f.indexer, t.Indexer, r)
		readPart(settings.PartSecurity, &f.security, t.Security, r)
		return nil
	})
	if err != nil {
		f = fetchParts{}
		for _, name := range []settings.PartName{settings.PartConnections, settings.PartChecks, settings.PartFilters, settings.PartIndexer, settings.PartSecurity} {
			unreadPart(name, err)
		}
	}
	return f
}

func readPart[P any, PP interface {
	*P
	settings.Part
}](name settings.PartName, dst *P, read func(*store.ReadTx) (P, error), r *store.ReadTx) {
	p, err := read(r)
	if err != nil {
		*dst = settings.DefaultOf[P, PP]()
		unreadPart(name, err)
		return
	}
	*dst = p
}

func unreadPart(name settings.PartName, err error) {
	slog.Error("settings part unreadable; "+unreadEffect[name]+" until it is restored",
		"table", "settings", "part", string(name), "error", err)
}

// cadenceOf is the timer's cadence under c.
func cadenceOf(c *settings.Checks) passes.Cadence {
	if interval, ok := c.Interval(); ok {
		return passes.Scheduled(interval)
	}
	return passes.TriggerOnly()
}

// pollInterval is c's quick-check interval, zero when trigger-only.
func pollInterval(c *settings.Checks) time.Duration {
	interval, _ := c.Interval()
	return interval
}

// arrTags are the arr tags the walk keeps and drops.
type arrTags struct {
	include []string
	exclude []string
}

func arrTagsOf(f *settings.Filters) arrTags {
	return arrTags{include: f.ArrTagsInclude, exclude: f.ArrTagsExclude}
}

// arrSet is one configuration of the arr clients and the walk over them.
// Each client sends through its arr's gate, and each of its calls runs on
// its binding.
type arrSet struct {
	// keys are the API keys the clients were built with.
	keys       outboundKeys
	walker     *arrwalk.Walker
	sonarr     *sonarr.Client
	radarr     *radarr.Client
	sonarrBind *callgate.Binding
	radarrBind *callgate.Binding
	conn       settings.Connections
	tags       arrTags
}

// outboundKeys are the keys the fetch configuration sends.
type outboundKeys struct {
	sonarr, radarr, prowlarr, passkey masked.Secret
}

// heldKeys are the outbound keys held now.
func heldKeys(held *heldSecrets) (k outboundKeys) {
	for _, name := range settings.SecretNames() {
		if key := k.of(name); key != nil {
			*key = held.get(name)
		}
	}
	return k
}

// of is name's key in k, nil for a secret that is no outbound key.
func (k *outboundKeys) of(name settings.SecretName) *masked.Secret {
	switch name {
	case settings.SecretSonarrAPIKey:
		return &k.sonarr
	case settings.SecretRadarrAPIKey:
		return &k.radarr
	case settings.SecretProwlarrKey:
		return &k.prowlarr
	case settings.SecretABPasskey:
		return &k.passkey
	default:
		return nil
	}
}

// newArrSet builds the clients of every arr conn enables, each sending once
// through its gate in gs, its key bound there under ctx. An enabled arr with
// no API key, or one its client refuses, is logged and gets no client, so a bad
// connection never fails boot; its walks fail (arrwalk.Config.Keyless).
func newArrSet(ctx context.Context, conn *settings.Connections, tags arrTags, keys outboundKeys, gs *gates.Gates, now func() time.Time) arrSet {
	a := arrSet{conn: *conn, tags: tags, keys: keys}
	if key, ok := arrKey(library.ArrSonarr, &conn.Sonarr, keys.sonarr); ok {
		g := gs.Gate(gates.Sonarr)
		c, err := sonarr.New(conn.Sonarr.URL, key,
			sonarr.WithMaxAttempts(1), sonarr.WithHTTPClient(arrHTTP(g)))
		if err != nil {
			slog.Error("sonarr client refused its URL or API key; sonarr is not walked")
		} else {
			a.sonarr, a.sonarrBind = c, g.Bind(ctx, key)
		}
	}
	if key, ok := arrKey(library.ArrRadarr, &conn.Radarr, keys.radarr); ok {
		g := gs.Gate(gates.Radarr)
		c, err := radarr.New(conn.Radarr.URL, key,
			radarr.WithMaxAttempts(1), radarr.WithHTTPClient(arrHTTP(g)))
		if err != nil {
			slog.Error("radarr client refused its URL or API key; radarr is not walked")
		} else {
			a.radarr, a.radarrBind = c, g.Bind(ctx, key)
		}
	}
	a.walker = arrwalk.NewWalker(&arrwalk.Config{
		Sonarr:      sonarrClient(a.sonarr, a.sonarrBind),
		Radarr:      radarrClient(a.radarr, a.radarrBind),
		Logger:      slog.Default(),
		Now:         now,
		SonarrURL:   webBase(&conn.Sonarr),
		RadarrURL:   webBase(&conn.Radarr),
		Keyless:     a.keyless(),
		IncludeTags: tags.include,
		ExcludeTags: tags.exclude,
	})
	return a
}

// keyless are the arrs turned on that have no client.
func (a *arrSet) keyless() (arrs []string) {
	if a.conn.Sonarr.Enabled && a.sonarr == nil {
		arrs = append(arrs, library.ArrSonarr)
	}
	if a.conn.Radarr.Enabled && a.radarr == nil {
		arrs = append(arrs, library.ArrRadarr)
	}
	return arrs
}

// arrHTTP is an arr's client: a pool sized for one server, as arrapi's own
// default is, under g's Wrap, which keeps every attempt and redirect hop
// inside the arr's saved URL. It sets no Timeout because arrapi bounds each
// attempt by its context.
func arrHTTP(g *callgate.Gate) *http.Client {
	pool := &http.Transport{MaxIdleConns: 20, MaxIdleConnsPerHost: 5, IdleConnTimeout: 90 * time.Second}
	return &http.Client{Transport: g.Wrap(pool)}
}

// arrKey is arr's API key when the arr is enabled with a URL and its key is
// set.
func arrKey(arr string, a *settings.Arr, key masked.Secret) (masked.Secret, bool) {
	if !a.Enabled || a.URL == "" {
		return masked.Secret{}, false
	}
	if key.IsZero() {
		slog.Error(arr+" is enabled but its API key is not set; "+arr+" is not walked until one is saved in Settings, Connections", "secret", arr+".api_key")
		return masked.Secret{}, false
	}
	return key, true
}

// webBase is the arr's browser URL for deep links.
func webBase(a *settings.Arr) string {
	if a.PublicURL != "" {
		return a.PublicURL
	}
	return a.URL
}

// same reports whether conn, tags and keys configure the arrs as a does.
func (a *arrSet) same(conn *settings.Connections, tags arrTags, keys *outboundKeys) bool {
	return a.conn == *conn && reflect.DeepEqual(a.tags, tags) && a.keys.sonarr.Equal(keys.sonarr) && a.keys.radarr.Equal(keys.radarr)
}

// close releases the clients' idle connections; a pass still using them
// opens new ones.
func (a *arrSet) close() {
	if a.sonarr != nil {
		a.sonarr.Close()
	}
	if a.radarr != nil {
		a.radarr.Close()
	}
}

// configured is what a fetch configuration is built from: the parts as saved
// and the keys they send.
type configured struct {
	keys outboundKeys
	fetchParts
}

func (c *configured) urls() gates.URLs { return gateURLs(&c.connections, &c.indexer) }

// address is the entered URL gate sends to.
func (c *configured) address(gate string) string {
	u := c.urls()
	return map[string]string{
		gates.Sonarr: u.Sonarr, gates.Radarr: u.Radarr, gates.ProwlarrNyaa: u.NyaaTorznab, gates.ProwlarrAB: u.ABTorznab,
	}[gate]
}

// fetchConfig owns the scout's fetch configuration, the timer's cadence and
// the live Indexer configuration: it builds them from the parts read at
// start and then from each committed save's part, so it never reads the
// store and a failed read never reconfigures anything.
type fetchConfig struct {
	scout   *scout.Scout
	cadence *passes.CadenceSource
	// now is the daemon's clock, each arr walk's.
	now func() time.Time
	// root is the composition root's context, each Bind's.
	root  context.Context
	gates *gates.Gates
	// prowlarr is the client every Prowlarr call dials through, and calls
	// what those calls are recorded in.
	prowlarr *http.Client
	calls    *indexer.ScopeCalls
	// live is the Indexer configuration every Prowlarr caller captures now
	// (upstream), replaced whole.
	live atomic.Pointer[indexer.UpstreamConfig]
	// arrs are the arr clients of applied.
	arrs arrSet
	// saved is what the saves so far committed, applied what is in force.
	saved, applied configured
	// mu guards saved, applied and arrs. Nothing waits while it is held.
	mu sync.Mutex
	// applying is held for a whole apply.
	applying sync.Mutex
}

// newFetchConfig is the fetch configuration of the parts p and the outbound
// keys read at start, whose arr walks stamp their snapshots with now, whose
// keys are bound under ctx and whose Prowlarr calls dial through prowlarr and
// are recorded in calls; bind hands it to the scout.
func newFetchConfig(ctx context.Context, p *fetchParts, keys outboundKeys, now func() time.Time, gs *gates.Gates, prowlarr *http.Client, calls *indexer.ScopeCalls) *fetchConfig {
	c := configured{fetchParts: *p, keys: keys}
	f := &fetchConfig{
		cadence: passes.NewCadenceSource(cadenceOf(&p.checks), p.checks.ChangedAt()),
		now:     now, root: ctx, gates: gs, prowlarr: prowlarr, calls: calls, saved: c, applied: c,
		arrs: newArrSet(ctx, &p.connections, arrTagsOf(&p.filters), keys, gs, now),
	}
	live := c.upstream()
	f.bindProwlarr(live, &indexer.UpstreamConfig{})
	f.live.Store(live)
	return f
}

// bind installs f in sc; every later apply reconfigures sc.
func (f *fetchConfig) bind(sc *scout.Scout) {
	f.scout = sc
	f.reconfigureScout()
}

func (f *fetchConfig) reconfigureScout() {
	f.scout.Reconfigure(scout.Fetch{
		Library: f.arrs.walker, PollInterval: pollInterval(&f.applied.checks),
		ConnectionsVersion: f.applied.connectionsVersion, FiltersVersion: f.applied.filtersVersion,
	})
}

// committed notes part p, committed at version with secrets, for the apply
// its save makes. A save's after-commit calls it, so in the order of the
// saves, and it does no more: the store runs no other write meanwhile.
func (f *fetchConfig) committed(p settings.Part, version uint64, secrets []settings.SecretOutcome) {
	f.mu.Lock()
	defer f.mu.Unlock()
	switch v := p.(type) {
	case *settings.Connections:
		f.saved.connections, f.saved.connectionsVersion, f.saved.connectionsAt = *v, version, f.now()
	case *settings.Indexer:
		f.saved.indexer = *v
	case *settings.Filters:
		f.saved.filters, f.saved.filtersVersion = *v, version
	case *settings.Checks:
		f.saved.checks = *v
	}
	for _, o := range secrets {
		if key := f.saved.keys.of(o.Name); key != nil {
			*key = o.Secret.Value
		}
	}
}

// apply puts in force what the saves so far committed. Each save calls it
// once its write has returned and before it answers, so a save's own part is
// in force by then, and every earlier one's. It binds and forgets keys, which
// takes a gate's records lock, and that lock's holder may be waiting for the
// store: never call it from inside a write. It reports whether what the feed
// offers changed.
func (f *fetchConfig) apply() (offers bool) {
	f.applying.Lock()
	defer f.applying.Unlock()
	f.mu.Lock()
	next, old, arrs := f.saved, f.applied, f.arrs
	f.mu.Unlock()

	if next.urls() != old.urls() {
		// It fails only on a gate configuration the code built wrong, so the
		// save stands and the line names the fault.
		if err := f.gates.Reconfigure(next.urls()); err != nil {
			slog.Error("the upstream gates kept their destinations after a settings save", "error", err)
		}
	}
	oldArrs := arrs
	if tags := arrTagsOf(&next.filters); !arrs.same(&next.connections, tags, &next.keys) {
		arrs = newArrSet(f.root, &next.connections, tags, next.keys, f.gates, f.now)
		// Its bindings stay unreleased: a walk or a watch still on them would
		// read the refusal as the arr's.
		defer oldArrs.close()
	}
	live, fresh := f.live.Load(), next.upstream()
	replaced := f.bindProwlarr(fresh, live)
	defer f.retireProwlarr(replaced)

	f.mu.Lock()
	f.applied, f.arrs = next, arrs
	f.mu.Unlock()
	f.live.Store(fresh)
	f.cadence.Store(cadenceOf(&next.checks), next.checks.ChangedAt())
	f.reconfigureScout()
	f.forget(&old, &next)
	return fresh.Switches() != live.Switches()
}

// gateURLs are the entered URLs of conn and ix the gates' destinations
// follow, an arr's whether or not it is enabled.
func gateURLs(conn *settings.Connections, ix *settings.Indexer) gates.URLs {
	return gates.URLs{
		Sonarr: conn.Sonarr.URL, Radarr: conn.Radarr.URL,
		NyaaTorznab: ix.NyaaTorznabURL, ABTorznab: ix.ABTorznabURL,
	}
}

// bindProwlarr gives each scope of next its gate and binding: live's own while
// the scope's Torznab URL and key stand, so the work on it goes on, else a new
// one, for which the scope's last verdict starts anew. It returns the bindings
// of live that next replaces.
func (f *fetchConfig) bindProwlarr(next, live *indexer.UpstreamConfig) (replaced []*callgate.Binding) {
	next.Gates = make(map[string]indexer.ScopeGate, len(feedscope.Names()))
	for _, scope := range feedscope.Names() {
		sg, bound := live.Gates[scope]
		if bound && next.SameTarget(live, scope) {
			next.Gates[scope] = sg
			continue
		}
		if bound {
			replaced = append(replaced, sg.Binding)
		}
		g := f.gates.Gate(gates.Prowlarr(scope))
		sg = indexer.ScopeGate{Gate: g, Binding: g.Bind(f.root, masked.NewSecret(next.ProwlarrAPIKey))}
		f.calls.Bind(scope, sg.Binding)
		next.Gates[scope] = sg
	}
	return replaced
}

// upstream is c's Indexer configuration, its scopes not yet bound
// (bindProwlarr).
func (c *configured) upstream() *indexer.UpstreamConfig {
	return &indexer.UpstreamConfig{
		NyaaTorznabURL: c.indexer.NyaaTorznabURL, ABTorznabURL: c.indexer.ABTorznabURL,
		ProwlarrAPIKey: c.keys.prowlarr.Reveal(), ABPasskey: c.keys.passkey.Reveal(),
	}
}

// retireProwlarr releases replaced, so an operation still on one ends refused
// at its next call and a late refusal of the old key turns nothing off
// (callgate Binding.Release), and closes the idle connections to the old
// destinations.
func (f *fetchConfig) retireProwlarr(replaced []*callgate.Binding) {
	for _, b := range replaced {
		b.Release()
	}
	if len(replaced) > 0 {
		f.prowlarr.CloseIdleConnections()
	}
}

// forget forgets what each gate knows of a key of old that now replaces, or
// sends to another address: what refused it there says nothing of it here. A
// failure leaves only a record naming a key no binding uses, or one a passing
// call clears.
func (f *fetchConfig) forget(old, now *configured) {
	for name, on := range keyGates {
		key := old.keys.of(name)
		if key.IsZero() {
			continue
		}
		for _, kg := range on {
			if key.Equal(*now.keys.of(name)) && old.address(kg.gate) == now.address(kg.gate) {
				continue
			}
			if err := f.gates.Gate(kg.gate).Forget(f.root, *key); err != nil {
				slog.Warn("a replaced key's disable record was not forgotten; it names a key no longer sent", "gate", kg.gate, "error", err)
			}
		}
	}
}

// upstream is the live Indexer configuration.
func (f *fetchConfig) upstream() *indexer.UpstreamConfig { return f.live.Load() }

// fullCheckOwed reports whether the connections were saved since the last full
// check that ran, at lastFull: only a full check reads what is there now.
func (f *fetchConfig) fullCheckOwed(lastFull time.Time) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.applied.connectionsAt.After(lastFull)
}

// key is the key name's connection sends now, zero for a secret that is no
// outbound key.
func (f *fetchConfig) key(name settings.SecretName) masked.Secret {
	f.mu.Lock()
	defer f.mu.Unlock()
	if key := f.applied.keys.of(name); key != nil {
		return *key
	}
	return masked.Secret{}
}

// idle reports whether name is the key of an arr that is turned off, so nothing
// sends it.
func (f *fetchConfig) idle(name settings.SecretName) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	return name == settings.SecretSonarrAPIKey && f.arrs.sonarr == nil || name == settings.SecretRadarrAPIKey && f.arrs.radarr == nil
}

// close releases the arr clients.
func (f *fetchConfig) close() {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.arrs.close()
}

// Saved is arr's saved URL, the one its gate sends to, with arr's key, read
// together.
func (f *fetchConfig) Saved(arr string) server.ArrTarget {
	f.mu.Lock()
	defer f.mu.Unlock()
	if arr == library.ArrRadarr {
		return server.ArrTarget{Arr: arr, URL: f.applied.connections.Radarr.URL, Key: f.applied.keys.radarr}
	}
	return server.ArrTarget{Arr: arr, URL: f.applied.connections.Sonarr.URL, Key: f.applied.keys.sonarr}
}

// TestConnection checks saved's arr at url with saved's key. While saved is
// still the arr's saved URL and key, a check of that URL is a Probe on the
// arr's gate, so a pass turns a refused key back on. Any other check runs on
// a gate of url alone, which keeps every attempt and redirect hop inside it
// and keeps nothing it learns.
func (f *fetchConfig) TestConnection(ctx context.Context, saved server.ArrTarget, url string, budget time.Duration) (arrwalk.Connection, error) {
	name, check := gates.Sonarr, arrwalk.CheckSonarr
	if saved.Arr == library.ArrRadarr {
		name, check = gates.Radarr, arrwalk.CheckRadarr
	}
	g := f.gates.Gate(name)
	if now := f.Saved(saved.Arr); url != now.URL || !saved.Key.Equal(now.Key) {
		var err error
		if g, err = f.gates.Candidate(name, url); err != nil {
			return arrwalk.Connection{}, err
		}
	}
	return check(ctx, g, url, saved.Key, arrHTTP(g), budget)
}

var _ server.ConnectionTester = (*fetchConfig)(nil)

// watched is what the arr watch reads now: each arr the current arr set
// built a client for.
func (f *fetchConfig) watched() []arrwatch.Target {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []arrwatch.Target
	if f.arrs.sonarr != nil {
		out = append(out, arrwatch.Target{Name: library.ArrSonarr, Arr: arrwatch.Sonarr(f.arrs.sonarr, f.arrs.sonarrBind)})
	}
	if f.arrs.radarr != nil {
		out = append(out, arrwatch.Target{Name: library.ArrRadarr, Arr: arrwatch.Radarr(f.arrs.radarr, f.arrs.radarrBind)})
	}
	return out
}

// unconfigure is the settings hook that removes what a save took out of the
// configuration from health: each disabled arr's walk and watch, each tracker
// whose Prowlarr Torznab URL went, and the indexer listener once the last
// one went.
func unconfigure(h *healthstate.Tables, in *inputs.Tables) func(*store.Tx, settings.Removed, time.Time) error {
	return func(tx *store.Tx, r settings.Removed, now time.Time) error {
		for _, arr := range r.Moved {
			if err := in.ForgetReads(tx, arr); err != nil {
				return err
			}
		}
		return h.Unconfigure(tx, removedComponents(&r), now)
	}
}

// removedComponents are the components r takes out of the configuration:
// each disabled arr's walk and watch, each tracker whose URL went, and the
// indexer listener once the last one went.
func removedComponents(r *settings.Removed) []string {
	ids := make([]string, 0, 2*len(r.Arrs)+len(r.Trackers)+1)
	for _, arr := range r.Arrs {
		ids = append(ids, healthstate.ComponentID(healthstate.KindArr, arr), healthstate.ComponentID(healthstate.KindArrWatch, arr))
	}
	for _, tracker := range r.Trackers {
		ids = append(ids, healthstate.ComponentID(healthstate.KindProwlarr, tracker))
	}
	if r.Indexer {
		ids = append(ids, healthstate.ComponentID(healthstate.KindIndexer, ""))
	}
	return ids
}

// bindSaves binds the settings and overrides saves' hooks to sc's re-judge
// over st and to h.
func bindSaves(s *storeSchema, sc *scout.Scout, st *scout.StoreState, h *healthstate.Tables, held *heldSecrets) {
	s.settings.Bind(settings.Hooks{
		Holds: held.holds,
		Rejudge: func(tx *store.Tx) (settings.Rejudged, error) {
			rj, err := sc.Rejudge(tx, st)
			return settings.Rejudged(rj), err
		},
		Unconfigure: unconfigure(h, s.inputs),
	})
	s.overrides.Bind(overrides.Hooks{
		Rejudge: func(tx *store.Tx) (overrides.Rejudged, error) {
			rj, err := sc.Rejudge(tx, st)
			return overrides.Rejudged(rj), err
		},
	})
}

// saveBy is who makes a settings save, and what a Security save confirmed.
type saveBy struct {
	// guard, when set, refuses the save from the stored part, the
	// validated one and its secret edit, before any write.
	guard func(stored, next settings.Part, secrets *settings.SecretEdit) error
	// actor is who a Security save's security log entries name.
	actor account.Actor
	// confirmRPIDMove consents to ending the passkeys registered under the
	// relying party the stored public URL gives.
	confirmRPIDMove bool
}

// user is the saving principal's user, whose sign-in methods a Security
// save must leave working; 0 for an actor with no principal.
func (b *saveBy) user() int64 {
	if p, ok := b.actor.Principal(); ok && p.User != nil {
		return p.User.ID
	}
	return 0
}

// saveSettings commits p as its part's next version, refused with a
// *settings.StaleError unless loaded is the stored version and with a
// *settings.InvalidError when p does not validate. A Security save is also
// refused with an *accounts.LastMethodError or an *accounts.RPIDMoveError,
// decided in its own transaction, which also appends its security log
// entries and ends the sessions a raised limit would revive. A Security part
// is published as it commits, and the committed part is in force once
// saveSettings returns.
func (c *composed) saveSettings(ctx context.Context, p settings.Part, edit settings.SecretEdit, loaded uint64, by *saveBy) (settings.Saved, error) {
	p, cand, err := c.prepareSecurity(ctx, p, by)
	if err != nil {
		return settings.Saved{}, err
	}
	var saved settings.Saved
	save := func(accounts account.Tx) error {
		return c.db.db.Write(ctx, settings.OpSave, func(tx *store.Tx) (err error) {
			saved, err = c.applySave(ctx, tx, &partSave{part: p, secrets: edit, loaded: loaded, by: *by, cand: cand, accounts: accounts})
			return err
		})
	}
	if cand != nil {
		err = c.accounts.Update(ctx, save)
	} else {
		err = save(nil)
	}
	if err != nil {
		return settings.Saved{}, err
	}
	c.applySaved()
	if _, ok := saved.Part.(*settings.Checks); ok {
		c.observeSchedule()
	}
	return saved, nil
}

// applySaved puts the saves so far committed in force. A pass writes what the
// feed offers each copy, so it queues a re-evaluate when that changed; where
// the queue has no room, the next full check brings it.
func (c *composed) applySaved() {
	if c.fetch.apply() {
		c.ex.QueueReevaluate(passes.SourceUI)
	}
}

// SetIgnored adds aniListID to the Filters part's ignore list, or removes
// it, as a save against the version it reads in the same transaction, so it
// never refuses as stale; a list that already says so commits nothing new
// and answers the stored version.
func (c *composed) SetIgnored(ctx context.Context, aniListID int, ignored bool) (settings.Saved, error) {
	var saved settings.Saved
	err := c.db.db.Write(ctx, settings.OpSave, func(tx *store.Tx) error {
		f, err := c.schema.settings.Filters(tx.Read())
		if err != nil {
			return err
		}
		meta, err := c.schema.settings.Meta(tx.Read(), settings.PartFilters)
		if err != nil {
			return err
		}
		if slices.Contains(f.Ignore, aniListID) == ignored {
			saved = settings.Saved{Part: &f, Version: meta.Version, SavedAt: meta.SavedAt}
			return nil
		}
		if ignored {
			f.Ignore = append(f.Ignore, aniListID)
		} else {
			f.Ignore = slices.DeleteFunc(f.Ignore, func(id int) bool { return id == aniListID })
		}
		saved, err = c.applySave(ctx, tx, &partSave{part: &f, loaded: meta.Version})
		return err
	})
	if err == nil {
		c.applySaved()
	}
	return saved, err
}

var _ server.Ignores = (*composed)(nil)

// SaveSettings is saveSettings for a route, acting for s.By.
func (c *composed) SaveSettings(ctx context.Context, s *server.PartSave) (settings.Saved, error) {
	return c.saveSettings(ctx, s.Part, s.Secrets, s.Loaded, &saveBy{
		guard: s.Guard, actor: account.As(s.By), confirmRPIDMove: s.ConfirmRPIDMove,
	})
}

var _ server.SettingsWriter = (*composed)(nil)

// CreateFeedKey stores k as a new feed key.
func (c *composed) CreateFeedKey(ctx context.Context, k *feedkeys.New, read server.FeedKeyRead) error {
	return c.db.db.Write(ctx, feedkeys.OpWrite, func(tx *store.Tx) error {
		id, err := c.schema.feedKeys.Create(tx, k, c.clock.Now())
		if err != nil {
			return err
		}
		return read(tx.Read(), id)
	})
}

// RenameFeedKey sets feed key id's name.
func (c *composed) RenameFeedKey(ctx context.Context, id uint64, name string, read server.FeedKeyRead) error {
	return c.db.db.Write(ctx, feedkeys.OpWrite, func(tx *store.Tx) error {
		if err := c.schema.feedKeys.Rename(tx, id, name); err != nil {
			return err
		}
		return read(tx.Read(), id)
	})
}

// RevokeFeedKey is feedkeys.Tables.Revoke in its own write.
func (c *composed) RevokeFeedKey(ctx context.Context, id uint64, read server.FeedKeyRead) error {
	return c.db.db.Write(ctx, feedkeys.OpWrite, func(tx *store.Tx) error {
		if err := c.schema.feedKeys.Revoke(tx, id, c.clock.Now()); err != nil {
			return err
		}
		return read(tx.Read(), id)
	})
}

var _ server.FeedKeyWriter = (*composed)(nil)

// partSave is one settings save's request inside its transaction.
type partSave struct {
	part    settings.Part
	secrets settings.SecretEdit
	cand    *accounts.SecuritySave
	// accounts is the write of the accounts a Security save is part of.
	accounts account.Tx
	by       saveBy
	loaded   uint64
}

// applySave writes s in tx and registers what follows its commit. A
// Security save reads the stored part first, since its row is the
// candidate once written, then checks and logs after the write.
func (c *composed) applySave(ctx context.Context, tx *store.Tx, s *partSave) (settings.Saved, error) {
	var prior settings.Security
	if s.cand != nil {
		var err error
		if prior, err = c.schema.settings.Security(tx.Read()); err != nil {
			return settings.Saved{}, err
		}
	}
	if err := c.guardSave(tx, s); err != nil {
		return settings.Saved{}, err
	}
	saved, err := c.schema.settings.ApplySave(tx, &settings.Save{Part: s.part, Secrets: s.secrets, Loaded: s.loaded}, c.clock.Now())
	if err != nil {
		return settings.Saved{}, err
	}
	if s.cand != nil {
		if err := c.securityWritten(ctx, s, &prior); err != nil {
			return settings.Saved{}, err
		}
	}
	if _, ok := saved.Part.(*settings.Security); ok {
		if err := c.schema.health.ObserveSecondFactor(tx, c.clock.Now()); err != nil {
			return settings.Saved{}, err
		}
	}
	cand := s.cand
	tx.AfterCommit(func() {
		// The held copy first, so its Redactor holds a new key before the
		// fetch configuration can send it.
		c.secrets.commit(saved.Secrets)
		c.fetch.committed(saved.Part, saved.Version, saved.Secrets)
		if p, ok := saved.Part.(*settings.Security); ok {
			c.publishSecurity(p, saved.Version, cand)
		}
	})
	return saved, nil
}

// securityWritten is a Security save's work after its row is written over
// prior: the account checks and the security log entries.
func (c *composed) securityWritten(ctx context.Context, s *partSave, prior *settings.Security) error {
	if err := c.auth.CheckSecurity(ctx, s.accounts, s.by.user(), prior, s.cand, s.by.confirmRPIDMove); err != nil {
		return err
	}
	return c.auth.LogSecurity(ctx, s.accounts, &s.by.actor, prior, s.cand)
}

// guardSave runs s's guard, if any, on the stored part and s's part
// validated over it, which refuses an invalid part as Apply would.
func (c *composed) guardSave(tx *store.Tx, s *partSave) error {
	if s.by.guard == nil {
		return nil
	}
	stored, err := c.schema.settings.Part(tx.Read(), s.part.PartName())
	if err != nil {
		return err
	}
	next, err := settings.ValidateOver(stored, s.part)
	if err != nil {
		return err
	}
	return s.by.guard(stored, next, &s.secrets)
}

// prepareSecurity is a Security save's work before its commit: p validated
// over the part as stored now and the candidate the account composition
// publishes after it, prepared over that part for by's principal. Any other
// part, or a Security part with no composition, comes back as given.
func (c *composed) prepareSecurity(ctx context.Context, p settings.Part, by *saveBy) (settings.Part, *accounts.SecuritySave, error) {
	if _, ok := p.(*settings.Security); !ok || c.auth == nil {
		return p, nil, nil
	}
	var prior settings.Security
	err := c.db.db.View(ctx, func(r *store.ReadTx) (err error) {
		prior, err = c.schema.settings.Security(r)
		return err
	})
	if err != nil {
		return nil, nil, err
	}
	v, err := settings.ValidateOver(&prior, p)
	if err != nil {
		return nil, nil, err
	}
	principal, _ := by.actor.Principal()
	valid, _ := v.(*settings.Security)
	cand, err := c.auth.PrepareSecurity(ctx, valid, &prior, principal)
	return v, cand, err
}

// outsideSignIn is the account composition's report of username signing in
// from outside the LAN, written to the credentials component in its own
// write; healthstate decides whether it counts.
func outsideSignIn(db *store.Store, h *healthstate.Tables, now func() time.Time) func(username string) {
	return func(username string) {
		err := db.Write(context.Background(), healthstate.OpOutsideSignIn, func(tx *store.Tx) error {
			return h.ObserveOutsideSignIn(tx, username, now())
		})
		if err != nil {
			slog.Warn("a sign-in from outside the LAN was not recorded", "error", err)
		}
	}
}

// publishSecurity is the one list of what a committed Security save swaps:
// the account composition's rules, relying party, session timeouts and OIDC
// spec, then the host check's admitted names.
func (c *composed) publishSecurity(sec *settings.Security, version uint64, cand *accounts.SecuritySave) {
	if cand != nil {
		c.auth.PublishSecurity(cand, c.secrets.get(settings.SecretOIDCClientSecret))
	}
	c.hosts.SetPublicURL(sec.PublicURL, version)
}

// SaveOverride commits s as its entry's override, under the entry's lock.
func (c *composed) SaveOverride(ctx context.Context, s *overrides.Save) (overrides.Saved, error) {
	unlock, err := c.locks.entries.Lock(ctx, s.AniListID)
	if err != nil {
		return overrides.Saved{}, err
	}
	defer unlock()
	var saved overrides.Saved
	err = c.db.db.Write(ctx, overrides.OpSave, func(tx *store.Tx) (err error) {
		saved, err = c.schema.overrides.Apply(tx, s)
		return err
	})
	return saved, err
}

// RemoveOverride deletes aniListID's override loaded at version loaded,
// under the entry's lock.
func (c *composed) RemoveOverride(ctx context.Context, aniListID int, loaded uint64) (overrides.Rejudged, error) {
	unlock, err := c.locks.entries.Lock(ctx, aniListID)
	if err != nil {
		return overrides.Rejudged{}, err
	}
	defer unlock()
	var rj overrides.Rejudged
	err = c.db.db.Write(ctx, overrides.OpRemove, func(tx *store.Tx) (err error) {
		rj, err = c.schema.overrides.Remove(tx, aniListID, loaded)
		return err
	})
	return rj, err
}

// ImportOverrides commits im under the lock of every entry it may write:
// each id the file names and, for a replace, each id stored before it.
func (c *composed) ImportOverrides(ctx context.Context, im *overrides.Import) (overrides.Imported, error) {
	ids := make([]int, 0, len(im.File.Records))
	for i := range im.File.Records {
		ids = append(ids, im.File.Records[i].AniListID)
	}
	if im.Replace {
		err := c.db.db.View(ctx, func(r *store.ReadTx) error {
			stored, err := c.schema.overrides.List(r)
			for i := range stored {
				ids = append(ids, stored[i].Record.AniListID)
			}
			return err
		})
		if err != nil {
			return overrides.Imported{}, err
		}
	}
	unlock, err := c.locks.entries.LockAll(ctx, ids)
	if err != nil {
		return overrides.Imported{}, err
	}
	defer unlock()
	var done overrides.Imported
	err = c.db.db.Write(ctx, overrides.OpImport, func(tx *store.Tx) (err error) {
		done, err = c.schema.overrides.Import(tx, im)
		return err
	})
	return done, err
}

var _ server.OverrideWriter = (*composed)(nil)
