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
	"github.com/cplieger/bolttable"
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
	"github.com/cplieger/seadex-scout/internal/library"
	"github.com/cplieger/seadex-scout/internal/overrides"
	"github.com/cplieger/seadex-scout/internal/passes"
	"github.com/cplieger/seadex-scout/internal/scout"
	"github.com/cplieger/seadex-scout/internal/server"
	"github.com/cplieger/seadex-scout/internal/settings"
	"github.com/cplieger/seadex-scout/internal/store"
	"github.com/cplieger/seadex-scout/internal/telemetry"
	"github.com/cplieger/seadex-scout/internal/wire"
)

// The daemon's fixed paths under /config. Vars only so the functional and
// e2e builds' applyTestHooks can move them.
var (
	defaultStorePath         = "/config/seadex-scout.db"
	defaultBackupDir         = "/config/backups"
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
	connections settings.Connections
	indexer     settings.Indexer
	// unread are the parts the start read could not read; each holds its
	// default.
	unread   []settings.PartName
	filters  settings.Filters
	security settings.Security
	checks   settings.Checks
	// connectionsVersion is the stored version of connections, 0 while it
	// is unread.
	connectionsVersion uint64
}

// unreadEffect is what the daemon does while a part cannot be read.
var unreadEffect = map[settings.PartName]string{
	settings.PartConnections: "every arr is skipped and keeps its last library",
	settings.PartFilters:     "every check fails as store-corrupt",
	settings.PartChecks:      "the default schedule applies",
	settings.PartIndexer:     "the Torznab feed is not served",
	settings.PartSecurity:    "the host check admits no public URL, so the web UI, /healthz and /metrics refuse that name",
}

// readFetchParts reads the parts in one read; a part with no row is its
// default. A part that cannot be read is logged, holds its default and is
// named in unread, so a corrupt row never fails boot.
func readFetchParts(ctx context.Context, db *store.Store, t *settings.Tables) fetchParts {
	var f fetchParts
	err := db.View(ctx, func(r *bolttable.ReadTx) error {
		f = fetchParts{}
		readPart(&f, settings.PartConnections, &f.connections, t.Connections, r)
		// Meta decodes the row Connections read, so it fails only where that
		// read did, which unread names.
		if m, err := t.Meta(r, settings.PartConnections); err == nil {
			f.connectionsVersion = m.Version
		}
		readPart(&f, settings.PartChecks, &f.checks, t.Checks, r)
		readPart(&f, settings.PartFilters, &f.filters, t.Filters, r)
		readPart(&f, settings.PartIndexer, &f.indexer, t.Indexer, r)
		readPart(&f, settings.PartSecurity, &f.security, t.Security, r)
		return nil
	})
	if err != nil {
		f = fetchParts{}
		for _, name := range []settings.PartName{settings.PartConnections, settings.PartChecks, settings.PartFilters, settings.PartIndexer, settings.PartSecurity} {
			unreadPart(&f, name, err)
		}
	}
	return f
}

func readPart[P any, PP interface {
	*P
	settings.Part
}](f *fetchParts, name settings.PartName, dst *P, read func(*bolttable.ReadTx) (P, error), r *bolttable.ReadTx) {
	p, err := read(r)
	if err != nil {
		*dst = settings.DefaultOf[P, PP]()
		unreadPart(f, name, err)
		return
	}
	*dst = p
}

func unreadPart(f *fetchParts, name settings.PartName, err error) {
	f.unread = append(f.unread, name)
	slog.Error("settings part unreadable; "+unreadEffect[name]+" until it is restored",
		"table", settings.TableName, "part", string(name), "error", err)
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

// indexerKeys are the Indexer part's two secrets, which its configuration
// sends.
type indexerKeys struct {
	prowlarr, passkey masked.Secret
}

// heldIndexerKeys are the Indexer part's keys held now.
func heldIndexerKeys(held *heldSecrets) indexerKeys {
	return indexerKeys{prowlarr: held.get(settings.SecretProwlarrKey), passkey: held.get(settings.SecretABPasskey)}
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
	keys       arrKeys
	walker     *arrwalk.Walker
	sonarr     *sonarr.Client
	radarr     *radarr.Client
	sonarrBind *callgate.Binding
	radarrBind *callgate.Binding
	conn       settings.Connections
	tags       arrTags
}

// arrKeys are the arrs' API keys an arr set is built with.
type arrKeys struct {
	sonarr, radarr masked.Secret
}

// heldArrKeys are the arrs' API keys held now.
func heldArrKeys(held *heldSecrets) arrKeys {
	return arrKeys{sonarr: held.get(settings.SecretSonarrAPIKey), radarr: held.get(settings.SecretRadarrAPIKey)}
}

// of is name's key in k and the gate it is bound on, nil for a secret that
// is no arr key.
func (k *arrKeys) of(name settings.SecretName) (key *masked.Secret, gate string) {
	switch name {
	case settings.SecretSonarrAPIKey:
		return &k.sonarr, gates.Sonarr
	case settings.SecretRadarrAPIKey:
		return &k.radarr, gates.Radarr
	default:
		return nil, ""
	}
}

// newArrSet builds the clients of every arr conn enables, each sending once
// through its gate in gs, its key bound there under ctx, and reporting its
// calls to folder. An enabled arr with no API key, or one its client refuses,
// is logged and left off, so a bad connection never fails boot.
func newArrSet(ctx context.Context, conn *settings.Connections, tags arrTags, keys arrKeys, gs *gates.Gates, folder *telemetry.Folder, now func() time.Time) arrSet {
	a := arrSet{conn: *conn, tags: tags, keys: keys}
	if key, ok := arrKey(library.ArrSonarr, &conn.Sonarr, keys.sonarr); ok {
		g := gs.Gate(gates.Sonarr)
		c, err := sonarr.New(conn.Sonarr.URL, key,
			sonarr.WithMaxAttempts(1), sonarr.WithHTTPClient(arrHTTP(folder, g, library.ArrSonarr)))
		if err != nil {
			slog.Error("sonarr client refused its URL or API key; sonarr is not walked")
		} else {
			a.sonarr, a.sonarrBind = c, g.Bind(ctx, key)
		}
	}
	if key, ok := arrKey(library.ArrRadarr, &conn.Radarr, keys.radarr); ok {
		g := gs.Gate(gates.Radarr)
		c, err := radarr.New(conn.Radarr.URL, key,
			radarr.WithMaxAttempts(1), radarr.WithHTTPClient(arrHTTP(folder, g, library.ArrRadarr)))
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
		IncludeTags: tags.include,
		ExcludeTags: tags.exclude,
	})
	return a
}

// arrHTTP is arr's client: a pool sized for one server, as arrapi's own
// default is, under the folder's transport and g's Wrap, which keeps every
// attempt and redirect hop inside the arr's saved URL. It sets no Timeout
// because arrapi bounds each attempt by its context.
func arrHTTP(folder *telemetry.Folder, g *callgate.Gate, arr string) *http.Client {
	pool := &http.Transport{MaxIdleConns: 20, MaxIdleConnsPerHost: 5, IdleConnTimeout: 90 * time.Second}
	return &http.Client{Transport: g.Wrap(folder.Transport(healthstate.ComponentID(healthstate.KindArr, arr), pool))}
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
func (a *arrSet) same(conn *settings.Connections, tags arrTags, keys arrKeys) bool {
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

// fetchConfig owns the scout's fetch configuration, the timer's cadence and
// the live Indexer configuration: it builds them from the parts read at
// start and then from each committed save's part, so it never reads the
// store and a failed read never reconfigures anything.
type fetchConfig struct {
	scout   *scout.Scout
	cadence *passes.CadenceSource
	// conn and tags are what the arrs are built from; each is nil while the
	// start read could not read its part.
	conn *settings.Connections
	tags *arrTags
	// calls is where each arr set's clients report their calls.
	calls *telemetry.Folder
	// applied is the version of each part last applied.
	applied map[settings.PartName]uint64
	// now is the daemon's clock, each arr walk's.
	now func() time.Time
	// root is the composition root's context, each Bind's.
	root context.Context
	// gates follow urls, the entered URLs of the parts last applied.
	gates *gates.Gates
	// live is the Indexer configuration every Prowlarr caller captures now
	// (upstream), replaced whole by each Indexer save; ix are the keys it
	// sends, which change with it under mu.
	live atomic.Pointer[indexer.UpstreamConfig]
	// prowlarr is the client every Prowlarr call dials through.
	prowlarr *http.Client
	urls     gates.URLs
	ix       indexerKeys
	// keys are the arr keys of the Connections part applied, each sent only
	// to its arr's URL in urls; both change together under mu.
	keys arrKeys
	arrs arrSet
	poll time.Duration
	// forgets are the gate forgets of replaced keys still running.
	forgets sync.WaitGroup
	mu      sync.Mutex
}

// newFetchConfig is the fetch configuration of the parts p and the arr and
// Indexer keys read at start, whose arr walks stamp their snapshots with now,
// whose keys are bound under ctx and whose Prowlarr calls dial through
// prowlarr; bind hands it to the scout.
func newFetchConfig(ctx context.Context, p *fetchParts, keys arrKeys, ix indexerKeys, folder *telemetry.Folder, now func() time.Time, gs *gates.Gates, prowlarr *http.Client) *fetchConfig {
	f := &fetchConfig{
		cadence: passes.NewCadenceSource(cadenceOf(&p.checks), p.checks.ChangedAt()),
		applied: map[settings.PartName]uint64{settings.PartConnections: p.connectionsVersion},
		keys:    keys, ix: ix, poll: pollInterval(&p.checks), calls: folder, now: now,
		root: ctx, gates: gs, urls: gateURLs(&p.connections, &p.indexer), prowlarr: prowlarr,
	}
	f.publishIndexer(true)
	tags := arrTagsOf(&p.filters)
	f.arrs = newArrSet(ctx, &p.connections, tags, keys, gs, folder, now)
	if !slices.Contains(p.unread, settings.PartConnections) {
		conn := p.connections
		f.conn = &conn
	}
	if !slices.Contains(p.unread, settings.PartFilters) {
		f.tags = &tags
	}
	return f
}

// bind installs f in sc; every later committed part reconfigures sc.
func (f *fetchConfig) bind(sc *scout.Scout) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.scout = sc
	f.install()
}

// committed applies part p, committed at version with secrets: a
// Connections part, its URLs and arr keys together, or the Filters part's
// arr tags swap the arr walk in for the next pass, a Checks part the
// cadence at once, a Connections or Indexer part the gates' destinations,
// and an Indexer part, its URLs and keys together, the live Indexer
// configuration before the save answers. A save's after-commit calls it,
// after the held secrets took the save's (applySave); bolttable runs those
// one at a time in commit order, and a version at or below the one applied
// is ignored.
func (f *fetchConfig) committed(p settings.Part, version uint64, secrets []settings.SecretOutcome) {
	f.mu.Lock()
	defer f.mu.Unlock()
	name := p.PartName()
	if version <= f.applied[name] {
		return
	}
	f.applied[name] = version
	switch v := p.(type) {
	case *settings.Connections:
		c := *v
		f.conn = &c
		f.urls.Sonarr, f.urls.Radarr = v.Sonarr.URL, v.Radarr.URL
		f.takeKeys(secrets)
		f.reconfigureGates()
	case *settings.Indexer:
		moved := f.urls.NyaaTorznab != v.NyaaTorznabURL || f.urls.ABTorznab != v.ABTorznabURL
		f.urls.NyaaTorznab, f.urls.ABTorznab = v.NyaaTorznabURL, v.ABTorznabURL
		rekeyed := f.takeIndexerKeys(secrets)
		f.reconfigureGates()
		f.publishIndexer(moved || rekeyed)
		return
	case *settings.Filters:
		tags := arrTagsOf(v)
		f.tags = &tags
	case *settings.Checks:
		f.poll = pollInterval(v)
		f.cadence.Store(cadenceOf(v), v.ChangedAt())
	default:
		return
	}
	f.install()
}

// reconfigureGates moves the gates onto f's URLs. It fails only on a gate
// configuration the code built wrong, so the save stands and the line names
// the fault.
func (f *fetchConfig) reconfigureGates() {
	if err := f.gates.Reconfigure(f.urls); err != nil {
		slog.Error("the upstream gates kept their destinations after a settings save", "error", err)
	}
}

// gateURLs are the entered URLs of conn and ix the gates' destinations
// follow, an arr's whether or not it is enabled.
func gateURLs(conn *settings.Connections, ix *settings.Indexer) gates.URLs {
	return gates.URLs{
		Sonarr: conn.Sonarr.URL, Radarr: conn.Radarr.URL,
		NyaaTorznab: ix.NyaaTorznabURL, ABTorznab: ix.ABTorznabURL,
	}
}

// takeKeys takes in a Connections save's arr keys; each key it replaced with
// another value, or cleared, is forgotten on its gate.
func (f *fetchConfig) takeKeys(secrets []settings.SecretOutcome) {
	for _, o := range secrets {
		key, gate := f.keys.of(o.Name)
		if key == nil {
			continue
		}
		if !key.IsZero() && !key.Equal(o.Secret.Value) {
			f.forget(o.Name, gate, *key)
		}
		*key = o.Secret.Value
	}
}

// takeIndexerKeys takes in an Indexer save's keys, reporting whether the
// Prowlarr key changed; a Prowlarr key it replaced with another value, or
// cleared, is forgotten on every scope's gate.
func (f *fetchConfig) takeIndexerKeys(secrets []settings.SecretOutcome) bool {
	changed := false
	for _, o := range secrets {
		if o.Name == settings.SecretABPasskey {
			f.ix.passkey = o.Secret.Value
		}
		if o.Name != settings.SecretProwlarrKey || f.ix.prowlarr.Equal(o.Secret.Value) {
			continue
		}
		if !f.ix.prowlarr.IsZero() {
			for _, scope := range feedscope.Names() {
				f.forget(o.Name, gates.Prowlarr(scope), f.ix.prowlarr)
			}
		}
		f.ix.prowlarr, changed = o.Secret.Value, true
	}
	return changed
}

// publishIndexer makes the Indexer configuration of f's URLs and keys the
// live one. With rebind (a moved URL or another Prowlarr key) it binds the
// key afresh on every scope's gate, then releases the bindings the old
// configuration's operations hold, so one still running ends refused at its
// next call and a late refusal of the old key turns nothing off (callgate
// Binding.Release), and it closes the idle connections to the old
// destinations; otherwise the bindings carry over.
func (f *fetchConfig) publishIndexer(rebind bool) {
	old := f.live.Load()
	next := &indexer.UpstreamConfig{
		NyaaTorznabURL: f.urls.NyaaTorznab, ABTorznabURL: f.urls.ABTorznab,
		ProwlarrAPIKey: f.ix.prowlarr.Reveal(), ABPasskey: f.ix.passkey.Reveal(),
		Gates: make(map[string]indexer.ScopeGate, len(feedscope.Names())),
	}
	for _, scope := range feedscope.Names() {
		if old != nil && !rebind {
			next.Gates[scope] = old.Gates[scope]
			continue
		}
		g := f.gates.Gate(gates.Prowlarr(scope))
		next.Gates[scope] = indexer.ScopeGate{Gate: g, Binding: g.Bind(f.root, f.ix.prowlarr)}
	}
	f.live.Store(next)
	if old == nil || !rebind {
		return
	}
	for _, sg := range old.Gates {
		sg.Binding.Release()
	}
	f.prowlarr.CloseIdleConnections()
}

// upstream is the live Indexer configuration.
func (f *fetchConfig) upstream() *indexer.UpstreamConfig { return f.live.Load() }

// forget forgets key, no longer name's, on gate's records in its own
// goroutine, since a forget writes the store and a save's after-commit must
// not start a write (bolttable Options.OnCommit). A key saved as name again
// before it runs keeps its records; a failure leaves only a record naming a
// key no binding uses.
func (f *fetchConfig) forget(name settings.SecretName, gate string, key masked.Secret) {
	f.forgets.Go(func() {
		if f.key(name).Equal(key) {
			return
		}
		if err := f.gates.Gate(gate).Forget(f.root, key); err != nil {
			slog.Warn("a replaced key's disable record was not forgotten; it names a key no longer sent", "gate", gate, "error", err)
		}
	})
}

// key is the key name the arr walk, the connection test or the live Indexer
// configuration sends now, zero for a secret that is no outbound key.
func (f *fetchConfig) key(name settings.SecretName) masked.Secret {
	f.mu.Lock()
	defer f.mu.Unlock()
	if name == settings.SecretProwlarrKey {
		return f.ix.prowlarr
	}
	if key, _ := f.keys.of(name); key != nil {
		return *key
	}
	return masked.Secret{}
}

// install hands the scout the configuration f holds; the arr walk is
// rebuilt only when its parts or keys changed.
func (f *fetchConfig) install() {
	unread := f.conn == nil || f.tags == nil
	if !unread && !f.arrs.same(f.conn, *f.tags, f.keys) {
		old := f.arrs
		f.arrs = newArrSet(f.root, f.conn, *f.tags, f.keys, f.gates, f.calls, f.now)
		old.close()
	}
	f.scout.Reconfigure(scout.Fetch{
		Library: f.arrs.walker, ConnectionsVersion: f.applied[settings.PartConnections], PollInterval: f.poll, ArrsUnread: unread,
	})
}

// close releases the arr clients once the running forgets end.
func (f *fetchConfig) close() {
	f.forgets.Wait()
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
		return server.ArrTarget{Arr: arr, URL: f.urls.Radarr, Key: f.keys.radarr}
	}
	return server.ArrTarget{Arr: arr, URL: f.urls.Sonarr, Key: f.keys.sonarr}
}

// TestConnection checks saved's arr at url with saved's key. While saved is
// still the arr's saved URL and key, a check of that URL is a Probe on the
// arr's gate, so a pass turns a refused key back on. Any other check runs on
// a gate of url alone, which keeps every attempt and redirect hop inside it
// and keeps nothing it learns, and its calls count in no arr's telemetry.
func (f *fetchConfig) TestConnection(ctx context.Context, saved server.ArrTarget, url string, budget time.Duration) (arrwalk.Connection, error) {
	name, check := gates.Sonarr, arrwalk.CheckSonarr
	if saved.Arr == library.ArrRadarr {
		name, check = gates.Radarr, arrwalk.CheckRadarr
	}
	g, calls := f.gates.Gate(name), f.calls
	if now := f.Saved(saved.Arr); url != now.URL || !saved.Key.Equal(now.Key) {
		var err error
		if g, err = f.gates.Candidate(name, url); err != nil {
			return arrwalk.Connection{}, err
		}
		calls = nil
	}
	return check(ctx, g, url, saved.Key, arrHTTP(calls, g, saved.Arr), budget)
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
// configuration from health: each disabled arr's walk and watch and the
// indexer pairs and expected callers of its class, each removed expected
// caller's pair, each tracker whose Prowlarr Torznab URL went, and the
// indexer listener once the last one went. The forgets run first, so the
// indexer's unconfigure deletes everything they wrote.
func unconfigure(h *healthstate.Tables) func(*store.Tx, settings.Removed, time.Time) error {
	return func(tx *store.Tx, r settings.Removed, now time.Time) error {
		for _, arr := range r.Arrs {
			if err := h.ForgetClass(tx, string(arrClass(arr)), now); err != nil {
				return err
			}
		}
		for i := range r.Callers {
			if err := h.ForgetPair(tx, pairID(callerPair(&r.Callers[i])), now); err != nil {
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
		Unconfigure: unconfigure(h),
		PruneTags:   s.inputs.PruneTags,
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
// entries and ends the sessions a raised limit would revive. Once it
// committed, the committed part reconfigures the fetch, and a Security part
// is published.
func (c *composed) saveSettings(ctx context.Context, p settings.Part, edit settings.SecretEdit, loaded uint64, by *saveBy) (settings.Saved, error) {
	p, cand, err := c.prepareSecurity(ctx, p, by)
	if err != nil {
		return settings.Saved{}, err
	}
	var saved settings.Saved
	err = c.db.db.Write(ctx, settings.OpSave, func(tx *store.Tx) (err error) {
		saved, err = c.applySave(ctx, tx, &partSave{part: p, secrets: edit, loaded: loaded, by: *by, cand: cand})
		return err
	})
	if err != nil {
		return settings.Saved{}, err
	}
	return saved, nil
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

// RevokeFeedKey is storeSchema.revokeFeedKey in its own write.
func (c *composed) RevokeFeedKey(ctx context.Context, id uint64, read server.FeedKeyRead) error {
	return c.db.db.Write(ctx, feedkeys.OpWrite, func(tx *store.Tx) error {
		if err := c.schema.revokeFeedKey(tx, id, c.clock.Now()); err != nil {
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
	by      saveBy
	loaded  uint64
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
		if err := c.securityWritten(ctx, tx, s, &prior); err != nil {
			return settings.Saved{}, err
		}
	}
	if _, ok := saved.Part.(*settings.Security); ok {
		if _, err := c.schema.health.ObserveSecondFactor(tx, c.clock.Now()); err != nil {
			return settings.Saved{}, err
		}
	}
	cand := s.cand
	tx.AfterCommit(func() {
		// The held copy first, so its Redactor holds a new key before the
		// fetch configuration can send it.
		c.secrets.commit(saved.Secrets)
		c.fetch.committed(saved.Part, saved.Version, saved.Secrets)
		switch p := saved.Part.(type) {
		case *settings.Security:
			c.publishSecurity(p, saved.Version, cand)
		case *settings.Checks:
			c.metrics.SetScanDeadline(c.ex.Deadline(c.cadence))
		}
	})
	return saved, nil
}

// securityWritten is a Security save's work in tx after its row is
// written over prior: the account checks and the security log entries.
func (c *composed) securityWritten(ctx context.Context, tx *store.Tx, s *partSave, prior *settings.Security) error {
	if err := c.auth.CheckSecurity(ctx, tx, s.by.user(), prior, s.cand, s.by.confirmRPIDMove); err != nil {
		return err
	}
	return c.auth.LogSecurity(ctx, tx, &s.by.actor, prior, s.cand)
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
	err := c.db.db.View(ctx, func(r *bolttable.ReadTx) (err error) {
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
			_, err := h.ObserveOutsideSignIn(tx, username, now())
			return err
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
