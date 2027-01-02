package main

import (
	"cmp"
	"context"
	"fmt"
	"log/slog"
	"maps"
	"net/http"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/cplieger/arrapi/v4/radarr"
	"github.com/cplieger/arrapi/v4/sonarr"
	"github.com/cplieger/go/callgate"
	"github.com/cplieger/go/core/envx"
	"github.com/cplieger/go/core/masked"
	"github.com/cplieger/go/httpserver/v3"
	"github.com/cplieger/go/httpwire"
	"github.com/cplieger/go/sqlitestore"
	libsettings "github.com/cplieger/go/sqlitestore/settings"
	"github.com/cplieger/go/storewire/backupapi"
	"github.com/cplieger/go/storewire/settingsapi"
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
	"github.com/cplieger/seadex-scout/internal/wire"
	"github.com/cplieger/seadex-scout/internal/wirespec"
)

// defaultDataDir is the data folder of the image. Everything the app keeps lies in the
// data folder, so no other path stands in the code.
const defaultDataDir = "/data"

// The variables of the data folder, the key file and the admin socket.
var (
	envDataDir     = envx.K("DATA_DIR")
	envKeyPath     = envx.K("KEY_PATH")
	envAdminSocket = envx.K("ADMIN_SOCKET")
)

// relativePathError is a variable that holds a path which is not absolute.
type relativePathError struct{ variable string }

func (e *relativePathError) Error() string { return e.variable + " must be an absolute path" }

// readPath is the absolute path k holds, edge-trimmed, or unset while it holds none.
func readPath(k envx.Key, unset string) (string, error) {
	path := cmp.Or(strings.TrimSpace(envx.String(k)), unset)
	if !filepath.IsAbs(path) {
		return "", &relativePathError{variable: k.String()}
	}
	return path, nil
}

// readDataDir is the data folder.
func readDataDir() (string, error) { return readPath(envDataDir, defaultDataDir) }

// readKeyPath is the key file's path, by default in a folder of its own in dir.
func readKeyPath(dir string) (string, error) {
	return readPath(envKeyPath, filepath.Join(dir, "keys", "seadex-scout.key"))
}

// The variables of the ports.
var (
	envListen      = envx.K(server.ListenVar)
	envPlainListen = envx.K(server.PlainListenVar)
	envOpsListen   = envx.K(server.OpsListenVar)
	envAllowed     = envx.K(wire.AllowedHostsVar)
)

// adminSocketPath is the admin socket of the daemon and of its client, by default in a
// folder of its own in dir, the data folder, which the start makes.
func adminSocketPath(dir string) string {
	return cmp.Or(strings.TrimSpace(envx.String(envAdminSocket)), filepath.Join(dir, "admin", "admin.sock"))
}

// pollSocketPath is the socket of poll, beside the admin socket.
func pollSocketPath(dir string) string {
	return filepath.Join(filepath.Dir(adminSocketPath(dir)), "poll.sock")
}

// healthProbeAddr is the ops listener's address, as the daemon reads it.
func healthProbeAddr() string { return server.OpsAddr(envx.String(envOpsListen)) }

// envTrustedProxies lists the reverse proxies whose X-Forwarded-For names
// the client.
var envTrustedProxies = envx.K("TRUSTED_PROXIES")

// listenEnv is the listeners' environment, read once at start. An address left
// empty is the server's own, and an entry of the two lists that is none is
// named by its position when they are opened (openReach).
type listenEnv struct {
	addr, plain, ops string
	hosts, proxies   []string
}

func readListenEnv() listenEnv {
	return listenEnv{
		addr: envx.String(envListen), plain: envx.String(envPlainListen), ops: envx.String(envOpsListen),
		hosts:   httpserver.SplitHostSetting(envx.String(envAllowed)),
		proxies: httpserver.SplitHostSetting(envx.String(envTrustedProxies)),
	}
}

// stored is what the app takes from the settings, as one moment of the store has it.
type stored struct {
	secrets map[settings.SecretName]settings.Secret
	// unread are the sections that cannot be read, and why. Their values are those from
	// before: the ones in force, or the defaults at a start.
	unread map[string]error
	fetchParts
	log     settings.Log
	general settingsapi.GeneralSettings
	// read says that they were read before, so what cannot be read now has a good value.
	read bool
}

// fetchParts are the settings a pass's fetch half and the feed's upstreams are built from.
type fetchParts struct {
	// connectionsAt is when the connections were saved, arrTagsAt when a save last changed
	// the arr tags, and cadenceAt when one last gave the quick checks other times.
	connectionsAt, arrTagsAt, cadenceAt time.Time
	filtersTag                          string
	connections                         settings.Connections
	indexer                             settings.Indexer
	filters                             settings.Filters
	checks                              settings.Checks
}

const checksFail = "every check fails"

// unreadEffect is what the daemon does while a section cannot be read since its start.
var unreadEffect = map[string]string{
	settings.SectionSonarr:  checksFail,
	settings.SectionRadarr:  checksFail,
	settings.SectionFilters: checksFail,
	settings.SectionChecks:  "the default schedule applies and a keep_days that cannot be read deletes nothing",
	settings.SectionIndexer: checksFail + " and the Torznab feed is not served",
	settings.SectionLog:     "the log says as much as before",
	settings.SectionGeneral: "the clock of the container counts",
}

// readStored reads the settings over from, whose values stay for what cannot be read, as
// Sections.Hold keeps them for the checks and the pages. It says of a section that it can no
// longer be read, or can be again, once.
func readStored(ctx context.Context, db *store.Store, t *settings.Sections, from stored) (stored, error) { //nolint:gocritic // hugeParam: it is changed and answered
	var s stored
	err := db.View(ctx, func(r *store.ReadTx) (err error) {
		s = from
		s.unread = map[string]error{}
		s.takeSections(r, t)
		if s.cadenceAt, err = passes.CadenceAt(r); err != nil {
			return err
		}
		if s.arrTagsAt, err = passes.ArrTagsAt(r); err != nil {
			return err
		}
		if s.secrets, err = t.Secrets(r.SQL()); err != nil {
			return err
		}
		return t.Hold(r.SQL())
	})
	if err != nil {
		return from, err
	}
	sayRead(ctx, &from, s.unread)
	s.read = true
	return s, nil
}

// takeSections puts what r has of each section into s, or notes that it cannot be read.
func (s *stored) takeSections(r *store.ReadTx, t *settings.Sections) {
	for _, a := range []struct {
		section *libsettings.Section[settings.ArrConnection]
		is      *settings.ArrConnection
		tag     *string
	}{{t.Sonarr, &s.connections.Sonarr, &s.connections.SonarrTag}, {t.Radarr, &s.connections.Radarr, &s.connections.RadarrTag}} {
		v, err := a.section.Get(r.SQL())
		st, _ := a.section.Stored(r.SQL()) // Get has said what is wrong
		if take(s, a.section.Name, a.is, v, err) {
			*a.tag = st.Tag
		}
		if st.At.After(s.connectionsAt) {
			s.connectionsAt = st.At
		}
	}
	ix, err := t.Indexer.Get(r.SQL())
	take(s, settings.SectionIndexer, &s.indexer, ix, err)
	filters, err := t.Filters.Get(r.SQL())
	if take(s, settings.SectionFilters, &s.filters, filters, err) {
		st, _ := t.Filters.Stored(r.SQL())
		s.filtersTag = st.Tag
	}
	checks, err := t.Checks.Get(r.SQL())
	take(s, settings.SectionChecks, &s.checks, checks, err)
	log, err := t.Log.Get(r.SQL())
	take(s, settings.SectionLog, &s.log, log, err)
	general, err := t.General.Get(r.SQL())
	take(s, settings.SectionGeneral, &s.general, general, err)
}

// sayRead writes which sections could be read before and cannot now, and the other way
// round.
func sayRead(ctx context.Context, before *stored, now map[string]error) {
	for _, name := range slices.Sorted(maps.Keys(unreadEffect)) {
		was, is := before.unread[name], now[name]
		switch {
		case is != nil && was == nil && before.read:
			slog.WarnContext(ctx, "settings.section.unread", "detail", "the values from before count until they are saved again", "section", name, "error", is)
		case is != nil && was == nil:
			sayUnread(ctx, name, is)
		case is == nil && was != nil:
			slog.InfoContext(ctx, "settings.section.readable", "detail", "settings can be read again and are in force", "section", name)
		}
	}
}

// sayInForce writes the one line with what the app goes by after its start: each setting,
// of each secret only whether it is there, and how many own mappings there are.
func (c *composed) sayInForce(ctx context.Context) {
	s := &c.inForce
	secrets := map[string]libsettings.SecretState{}
	for _, name := range settings.SecretNames() {
		secrets[string(name)] = cmp.Or(s.secrets[name].State, libsettings.NotSet)
	}
	var display settings.Display
	var backups backupapi.Settings
	var own []overrides.Override
	err := c.db.db.View(ctx, func(r *store.ReadTx) (err error) {
		if display, err = c.schema.settings.Display.Get(r.SQL()); err != nil {
			return err
		}
		if backups, err = c.schema.settings.Backups.Get(r.SQL()); err != nil {
			return err
		}
		own, err = c.schema.overrides.List(r)
		return err
	})
	if err != nil {
		slog.Warn("settings.start_line.cut", "detail", "the settings of the pages, of the backups and the own mappings could not be read for the line that lists them", "error", err)
	}
	slog.Info("settings.values.loaded",
		settings.SectionSonarr, s.connections.Sonarr, settings.SectionRadarr, s.connections.Radarr, settings.SectionIndexer, s.indexer,
		settings.SectionChecks, s.checks, settings.SectionFilters, s.filters, settings.SectionDisplay, display, settings.SectionLog, s.log,
		settings.SectionGeneral, s.general, settings.SectionBackups, backups,
		"secrets", secrets, "own_mappings", len(own), "unreadable", slices.Sorted(maps.Keys(s.unread)))
}

// sayUnread writes that section cannot be read: an ERROR where each check fails for it,
// which has an alert, else a WARN.
func sayUnread(ctx context.Context, section string, err error) {
	level := slog.LevelWarn
	if strings.Contains(unreadEffect[section], checksFail) {
		level = slog.LevelError
	}
	slog.Log(ctx, level, "settings.section.unread", "detail", unreadEffect[section]+" until they are saved again", "section", section, "error", err)
}

// take puts the value of a section into dst, or notes that it cannot be read.
func take[T any](s *stored, name string, dst *T, v T, err error) (read bool) {
	if err != nil {
		s.unread[name] = err
		return false
	}
	*dst = v
	return true
}

// atStart are the settings the daemon starts with. A store that cannot be read gives the
// defaults and no secret, and the stored ones are owed: a check reads again, and fails.
func atStart(ctx context.Context, db *store.Store, t *settings.Sections) (s stored, owed bool) {
	d := stored{log: t.Log.Default()}
	d.checks, d.filters = t.Checks.Default(), t.Filters.Default()
	s, err := readStored(ctx, db, t, d)
	if err != nil {
		slog.Error("settings.store.unread", "detail", "seadex-scout runs with the defaults and no key until the settings can be read, and tries every minute", "error", err)
	}
	return s, err != nil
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
	return arrTags{include: settings.Strings(f.ArrTagsInclude), exclude: settings.Strings(f.ArrTagsExclude)}
}

// arrSet is one configuration of the arr clients and the walk over them.
// Each client sends through its arr's gate, and each of its calls runs on
// its binding.
type arrSet struct {
	// keys are the API keys the clients were built with.
	keys       heldKeys
	walker     *arrwalk.Walker
	sonarr     *sonarr.Client
	radarr     *radarr.Client
	sonarrBind *callgate.Binding
	radarrBind *callgate.Binding
	conn       settings.Connections
	tags       arrTags
}

// heldKeys are the keys the fetch configuration sends. Nobody writes to one.
type heldKeys map[settings.SecretName]settings.Secret

// newArrSet builds the clients of every arr conn enables, each sending once
// through its gate in gs, its key bound there under ctx. An enabled arr with
// no API key, or one its client refuses, is logged and gets no client, so a bad
// connection never fails boot; its walks fail (arrwalk.Config.Keyless).
func newArrSet(ctx context.Context, conn *settings.Connections, tags arrTags, keys heldKeys, gs *gates.Gates, now func() time.Time) arrSet {
	a := arrSet{conn: *conn, tags: tags, keys: keys}
	if key, ok := arrKey(library.ArrSonarr, &conn.Sonarr, keys[settings.SecretSonarrAPIKey]); ok {
		g := gs.Gate(gates.Sonarr)
		c, err := sonarr.New(string(conn.Sonarr.URL), key,
			sonarr.WithMaxAttempts(1), sonarr.WithHTTPClient(arrHTTP(g)))
		if err != nil {
			slog.Error("arr.client.refused", "detail", "the client refused its URL or API key; sonarr is not walked", "arr", library.ArrSonarr)
		} else {
			a.sonarr, a.sonarrBind = c, g.Bind(ctx, key)
		}
	}
	if key, ok := arrKey(library.ArrRadarr, &conn.Radarr, keys[settings.SecretRadarrAPIKey]); ok {
		g := gs.Gate(gates.Radarr)
		c, err := radarr.New(string(conn.Radarr.URL), key,
			radarr.WithMaxAttempts(1), radarr.WithHTTPClient(arrHTTP(g)))
		if err != nil {
			slog.Error("arr.client.refused", "detail", "the client refused its URL or API key; radarr is not walked", "arr", library.ArrRadarr)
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
func arrKey(arr string, a *settings.ArrConnection, key settings.Secret) (masked.Secret, bool) {
	switch {
	case !a.Enabled || a.URL == "":
	case key.State == libsettings.Again:
		slog.Error("arr.key.unopened", "detail", arr+" is enabled, but its API key of before does not open; "+arr+" is not walked until that key opens again or a new one is saved in Settings", "arr", arr, "secret", arr+".api_key")
	case key.Value.IsZero():
		slog.Error("arr.key.missing", "detail", arr+" is enabled but its API key is not set; "+arr+" is not walked until one is saved in Settings", "arr", arr, "secret", arr+".api_key")
	default:
		return key.Value, true
	}
	return masked.Secret{}, false
}

// webBase is the arr's browser URL for deep links.
func webBase(a *settings.ArrConnection) string { return string(cmp.Or(a.PublicURL, a.URL)) }

// same reports whether conn, tags and keys configure the arrs as a does.
func (a *arrSet) same(conn *settings.Connections, tags arrTags, keys heldKeys) bool {
	for _, name := range []settings.SecretName{settings.SecretSonarrAPIKey, settings.SecretRadarrAPIKey} {
		if !a.keys[name].Value.Equal(keys[name].Value) {
			return false
		}
	}
	return a.conn == *conn && reflect.DeepEqual(a.tags, tags)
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

// configured is what a fetch configuration is built from: the settings as saved
// and the keys they send.
type configured struct {
	keys heldKeys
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
// the live Indexer configuration. It builds them from the settings read at the
// start, and again from those read after each save.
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
	// applied is what is in force.
	applied configured
	// mu guards applied and arrs. Nothing waits while it is held.
	mu sync.Mutex
}

// newFetchConfig is the fetch configuration of p and the outbound keys read
// at start, whose arr walks stamp their snapshots with now, whose
// keys are bound under ctx and whose Prowlarr calls dial through prowlarr and
// are recorded in calls; bind hands it to the scout.
func newFetchConfig(ctx context.Context, p *fetchParts, keys heldKeys, now func() time.Time, gs *gates.Gates, prowlarr *http.Client, calls *indexer.ScopeCalls) *fetchConfig {
	c := configured{fetchParts: *p, keys: keys}
	f := &fetchConfig{
		cadence: passes.NewCadenceSource(cadenceOf(&p.checks), p.cadenceAt),
		now:     now, root: ctx, gates: gs, prowlarr: prowlarr, calls: calls, applied: c,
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
		ConnectionsTag: f.applied.connections.Tag(), FiltersTag: f.applied.filtersTag,
	})
}

// apply puts next in force and reports whether what the feed offers changed, and
// whether the quick checks come at other times. It binds and forgets keys, which
// takes a gate's records lock, and that lock's holder may be waiting for the
// store: never call it from inside a write, nor twice at once.
func (f *fetchConfig) apply(next configured) (offers, cadence bool) { //nolint:gocritic // hugeParam: it is kept
	f.mu.Lock()
	old, arrs := f.applied, f.arrs
	f.mu.Unlock()
	if next.connections.Tag() != old.connections.Tag() {
		next.connectionsAt = f.now()
	}

	if next.urls() != old.urls() {
		// It fails only on a gate configuration the code built wrong, so the
		// save stands and the line names the fault.
		if err := f.gates.Reconfigure(next.urls()); err != nil {
			slog.Error("connection.address.unchanged", "detail", "calls still go where they went before the save of the settings", "error", err)
		}
	}
	oldArrs := arrs
	if tags := arrTagsOf(&next.filters); !arrs.same(&next.connections, tags, next.keys) {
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
	f.cadence.Store(cadenceOf(&next.checks), next.cadenceAt)
	f.reconfigureScout()
	f.forget(&old, &next)
	return fresh.Switches() != live.Switches(), cadenceOf(&next.checks) != cadenceOf(&old.checks)
}

// gateURLs are the entered URLs of conn and ix the gates' destinations
// follow, an arr's whether or not it is enabled.
func gateURLs(conn *settings.Connections, ix *settings.Indexer) gates.URLs {
	return gates.URLs{
		Sonarr: string(conn.Sonarr.URL), Radarr: string(conn.Radarr.URL),
		NyaaTorznab: string(ix.NyaaTorznabURL), ABTorznab: string(ix.ABTorznabURL),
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
		NyaaTorznabURL: string(c.indexer.NyaaTorznabURL), ABTorznabURL: string(c.indexer.ABTorznabURL),
		ProwlarrAPIKey: c.keys[settings.SecretProwlarrKey].Value.Reveal(), ABPasskey: c.keys[settings.SecretABPasskey].Value.Reveal(),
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
		key := old.keys[name].Value
		if key.IsZero() {
			continue
		}
		for _, kg := range on {
			if key.Equal(now.keys[name].Value) && old.address(kg.gate) == now.address(kg.gate) {
				continue
			}
			if err := f.gates.Gate(kg.gate).Forget(f.root, key); err != nil {
				slog.Warn("connection.key_record.undeleted", "detail", "a replaced key's disable record was not forgotten; it names a key no longer sent", "gate", kg.gate, "error", err)
			}
		}
	}
}

// upstream is the live Indexer configuration.
func (f *fetchConfig) upstream() *indexer.UpstreamConfig { return f.live.Load() }

// fullAskedAt is when a save last changed the connections or the arr tags: only a full check
// reads what counts since then.
func (f *fetchConfig) fullAskedAt() time.Time {
	f.mu.Lock()
	defer f.mu.Unlock()
	if at := f.applied.arrTagsAt; at.After(f.applied.connectionsAt) {
		return at
	}
	return f.applied.connectionsAt
}

// key is the key name's connection sends now.
func (f *fetchConfig) key(name settings.SecretName) masked.Secret {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.applied.keys[name].Value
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

// TestArr checks t's arr at t's address with t's key. While these are what the
// app sends to, the check is a Probe on the arr's gate, so a pass turns a
// refused key back on. Any other check runs on a gate of the address alone,
// which keeps every attempt and redirect hop inside it and keeps nothing it
// learns.
func (f *fetchConfig) TestArr(ctx context.Context, t server.ArrTarget, budget time.Duration) (arrwalk.Connection, error) {
	name, check, secret := gates.Sonarr, arrwalk.CheckSonarr, settings.SecretSonarrAPIKey
	if t.Arr == library.ArrRadarr {
		name, check, secret = gates.Radarr, arrwalk.CheckRadarr, settings.SecretRadarrAPIKey
	}
	f.mu.Lock()
	inForce := t.URL == f.applied.address(name) && t.Key.Equal(f.applied.keys[secret].Value)
	f.mu.Unlock()
	g, err := f.gateFor(name, t.URL, inForce)
	if err != nil {
		return arrwalk.Connection{}, err
	}
	return check(ctx, g, t.URL, t.Key, arrHTTP(g), budget)
}

// TestProwlarr asks Prowlarr for what the indexer of scope at address can do, with
// key, as TestArr does. It asks no tracker.
func (f *fetchConfig) TestProwlarr(ctx context.Context, scope, address string, key masked.Secret) (indexer.Checked, error) {
	tried := &indexer.UpstreamConfig{NyaaTorznabURL: address, ABTorznabURL: address, ProwlarrAPIKey: key.Reveal()}
	g, err := f.gateFor(gates.Prowlarr(scope), address, tried.SameTarget(f.upstream(), scope))
	if err != nil {
		return indexer.Checked{}, err
	}
	return indexer.Check(ctx, g, f.prowlarr, scope, address, key)
}

func (f *fetchConfig) gateFor(name, address string, inForce bool) (*callgate.Gate, error) {
	if inForce {
		return f.gates.Gate(name), nil
	}
	return f.gates.Candidate(name, address)
}

var _ server.ConnectionTester = (*fetchConfig)(nil)

// watched is what the arr watch reads now: each arr the current arr set
// built a client for.
func (f *fetchConfig) watched() []arrwatch.Target {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []arrwatch.Target
	if f.arrs.sonarr != nil {
		out = append(out, arrwatch.Target{Name: library.ArrSonarr, Arr: arrwatch.Sonarr(f.arrs.sonarr, f.arrs.sonarrBind), Tag: f.applied.connections.SonarrTag})
	}
	if f.arrs.radarr != nil {
		out = append(out, arrwatch.Target{Name: library.ArrRadarr, Arr: arrwatch.Radarr(f.arrs.radarr, f.arrs.radarrBind), Tag: f.applied.connections.RadarrTag})
	}
	return out
}

// goneComponents are the components that f, what follows from a save, takes out of the
// configuration: an arr that was turned off, with its watch, the watch of one whose
// address changed, each tracker whose address went, and the feed once the last one went.
func goneComponents(f *settings.Follows) (ids []string) {
	if f.Off != "" {
		ids = append(ids, healthstate.ComponentID(healthstate.KindArr, f.Off))
	}
	if arr := cmp.Or(f.Off, f.Moved); arr != "" {
		ids = append(ids, healthstate.ComponentID(healthstate.KindArrWatch, arr))
	}
	for _, tracker := range f.Trackers {
		ids = append(ids, healthstate.ComponentID(healthstate.KindProwlarr, tracker))
	}
	if f.NoFeed {
		ids = append(ids, healthstate.ComponentID(healthstate.KindIndexer, ""))
	}
	return ids
}

// follow saves in tx what follows from a save of section, and answers how many copies
// have another state now.
func (c *composed) follow(tx *store.Tx, section string, changed []string, f *settings.Follows) (copies int, err error) {
	tx.Log().Info("settings.section.saved", "section", section, "changed", changed)
	now := c.clock.Now()
	if f.Moved != "" {
		err = c.schema.inputs.ForgetReads(tx, f.Moved)
	}
	for _, field := range changed {
		if gate := gates.OfAddress[section+"."+field]; err == nil && gate != "" {
			err = gates.ForgetDisables(tx, gate)
		}
	}
	if ids := goneComponents(f); err == nil && len(ids) > 0 {
		err = c.schema.health.Unconfigure(tx, ids, now)
	}
	if err == nil && f.Cadence {
		err = passes.NoteCadence(tx, now)
	}
	if err == nil && f.ArrTags {
		err = passes.NoteArrTags(tx, now)
	}
	if err != nil || !f.Rejudge {
		return 0, err
	}
	rj, err := c.scout.Rejudge(tx, c.db.state)
	return rj.Changed, err
}

// SettingsSaved is follow in a save that a settings call makes.
func (c *composed) SettingsSaved(ctx context.Context, sq *sqlitestore.Tx, section string, changed []string, f *settings.Follows) error {
	if err := c.refuseSecret(ctx, sq, section, changed); err != nil {
		return err
	}
	// An import saves every section before the first of them comes here, so one judging
	// has them all.
	once := *f
	once.Rejudge = f.Rejudge && c.judged != sq
	return c.db.db.Join(ctx, sq, store.OpSettings, func(tx *store.Tx) error {
		_, err := c.follow(tx, section, changed, &once)
		if err == nil && once.Rejudge {
			c.judged = sq
		}
		return err
	})
}

// refuseSecret refuses the save sq of section, whose fields changed, when somebody typed a secret
// while only the app's memory has the key of the key file: the next start could not open it. One
// that was cleared is none.
func (c *composed) refuseSecret(ctx context.Context, sq *sqlitestore.Tx, section string, changed []string) error {
	for _, n := range settings.SecretNames() {
		of, name := n.Place()
		if of != section || !slices.Contains(changed, "secrets."+name) {
			continue
		}
		stored, err := c.schema.settings.Secrets(ctx, sq)
		if err != nil {
			return err
		}
		if stored[n].State == libsettings.Usable && c.reach.key.gone.Load() != nil { // as the look before the save found it
			return &httpwire.Error{Code: wire.CodeSecretKeyFileGone, Message: wirespec.PutKeyFileBack}
		}
	}
	return nil
}

// SettingsLosses counts the finished checks that go once each stays for kept.
func (c *composed) SettingsLosses(ctx context.Context, q sqlitestore.Queryer, kept time.Duration) (loss settingsapi.Loss, err error) {
	loss.Count, loss.OldestAt, err = passes.Old(ctx, q, c.clock.Now().Add(-kept))
	return loss, err
}

// TakeOver puts in force what is stored now, and then tells the open pages. Where that
// fails the settings are owed, and the feed's loop takes them over (takeOwed).
func (c *composed) TakeOver(ctx context.Context) error {
	c.taking.Lock()
	defer c.taking.Unlock()
	return c.takeOver(ctx)
}

// takeOwed takes over the settings that TakeOver, or the start, could not, and each section
// that could not be read once it can.
func (c *composed) takeOwed(ctx context.Context) {
	c.taking.Lock()
	defer c.taking.Unlock()
	if c.owed {
		_ = c.takeOver(ctx) // it says so itself, once
		return
	}
	if len(c.inForce.unread) == 0 {
		return
	}
	if s, err := readStored(ctx, c.db.db, c.schema.settings, c.inForce); err == nil && !maps.EqualFunc(s.unread, c.inForce.unread, func(_, _ error) bool { return true }) {
		c.put(&s)
		c.open.moved(store.TopicSettings, nil)
	}
}

func (c *composed) takeOver(ctx context.Context) error {
	err := c.takeStored(ctx)
	switch {
	case err != nil && !c.owed:
		slog.Warn("settings.apply.failed", "detail", "the settings are saved but not in force; tried again every minute until they are", "error", err)
	case err == nil && c.owed:
		slog.Info("settings.apply.recovered", "detail", "the saved settings are in force now")
	}
	c.owed = err != nil
	return err
}

func (c *composed) takeStored(ctx context.Context) error {
	defer c.open.moved(store.TopicSettings, nil)
	if err := c.db.db.Settle(ctx); err != nil {
		return err
	}
	s, err := readStored(ctx, c.db.db, c.schema.settings, c.inForce)
	if err != nil {
		return err
	}
	c.put(&s)
	return c.copies.calls.Apply(ctx)
}

// put puts s in force.
func (c *composed) put(s *stored) {
	c.inForce = *s
	// The held secrets first: their Redactor has a new key before anything sends it.
	c.secrets.take(s.secrets)
	c.level.Set(s.log.Slog())
	c.form.Set(s.log.Form())
	c.copies.setZone(s.general.TimeZone)
	offers, cadence := c.fetch.apply(configured{fetchParts: s.fetchParts, keys: s.secrets})
	if offers {
		// A pass writes what the feed offers each copy. Where the queue has no room,
		// the next full check brings it.
		c.ex.QueueReevaluate(passes.SourceUI)
	}
	if cadence {
		c.observeSchedule()
	}
}

var _ server.SettingsBehind = (*composed)(nil)

// SetIgnored puts aniListID into the filters' ignore list, or takes it out, and answers
// how many copies have another state now. One that is there already changes nothing.
func (c *composed) SetIgnored(ctx context.Context, who string, aniListID int, ignored bool) (copies int, err error) {
	err = c.db.db.Write(ctx, store.OpSettings, func(tx *store.Tx) error {
		wctx, sq := tx.Read().SQL()
		st, cerr := c.schema.settings.Filters.Change(wctx, sq, who, func(f *settings.Filters) error {
			f.SetIgnored(aniListID, ignored)
			return nil
		})
		if cerr != nil || len(st.Changed) == 0 {
			return cerr
		}
		f := st.Value.Follows(st.Changed)
		copies, cerr = c.follow(tx, settings.SectionFilters, st.Changed, &f)
		return cerr
	})
	if err != nil {
		return 0, err
	}
	if err := c.TakeOver(context.WithoutCancel(ctx)); err != nil {
		// Not wrapped: the store's errors are answered as if nothing was saved.
		return copies, fmt.Errorf("the ignore list is saved, but not in force: %v", err) //nolint:errorlint // see above
	}
	return copies, nil
}

var _ server.Ignores = (*composed)(nil)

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

// SaveOverride commits s as its entry's override, under the entry's lock.
func (c *composed) SaveOverride(ctx context.Context, s *overrides.Save) (overrides.Saved, error) {
	unlock, err := c.entryLocks.Lock(ctx, s.AniListID)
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

// RemoveOverride deletes aniListID's override in the state tag names, under
// the entry's lock.
func (c *composed) RemoveOverride(ctx context.Context, aniListID int, tag string) error {
	unlock, err := c.entryLocks.Lock(ctx, aniListID)
	if err != nil {
		return err
	}
	defer unlock()
	return c.db.db.Write(ctx, overrides.OpRemove, func(tx *store.Tx) error {
		_, err := c.schema.overrides.Remove(tx, aniListID, tag)
		return err
	})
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
	unlock, err := c.entryLocks.LockAll(ctx, ids)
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
