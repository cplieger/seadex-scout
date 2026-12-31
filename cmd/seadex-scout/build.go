package main

import (
	"cmp"
	"context"
	"errors"
	"io/fs"
	"log/slog"
	"maps"
	"net/http"
	"net/netip"
	"os"
	"runtime/debug"
	"slices"
	"sync"
	"sync/atomic"
	"time"

	"github.com/cplieger/animap/mapread"
	"github.com/cplieger/arrapi/v4/radarr"
	"github.com/cplieger/arrapi/v4/sonarr"
	"github.com/cplieger/go/callgate"
	"github.com/cplieger/go/core/keylock"
	"github.com/cplieger/go/core/masked"
	"github.com/cplieger/go/core/sealed"
	"github.com/cplieger/go/health/v2"
	"github.com/cplieger/go/httpclient/v2"
	"github.com/cplieger/go/sqlitestore"
	"github.com/cplieger/go/sqlitestore/backup"
	libsettings "github.com/cplieger/go/sqlitestore/settings"
	"github.com/cplieger/seadex-scout/internal/activity"
	"github.com/cplieger/seadex-scout/internal/alerting"
	"github.com/cplieger/seadex-scout/internal/anilist"
	"github.com/cplieger/seadex-scout/internal/arrcmd"
	"github.com/cplieger/seadex-scout/internal/arrwalk"
	"github.com/cplieger/seadex-scout/internal/arrwatch"
	"github.com/cplieger/seadex-scout/internal/feedkeys"
	"github.com/cplieger/seadex-scout/internal/feedscope"
	"github.com/cplieger/seadex-scout/internal/gates"
	"github.com/cplieger/seadex-scout/internal/grablog"
	"github.com/cplieger/seadex-scout/internal/healthmark"
	"github.com/cplieger/seadex-scout/internal/healthstate"
	"github.com/cplieger/seadex-scout/internal/indexer"
	"github.com/cplieger/seadex-scout/internal/inputs"
	"github.com/cplieger/seadex-scout/internal/library"
	"github.com/cplieger/seadex-scout/internal/logattr"
	"github.com/cplieger/seadex-scout/internal/mapping"
	"github.com/cplieger/seadex-scout/internal/match"
	"github.com/cplieger/seadex-scout/internal/obs"
	"github.com/cplieger/seadex-scout/internal/overrides"
	"github.com/cplieger/seadex-scout/internal/passes"
	"github.com/cplieger/seadex-scout/internal/scout"
	"github.com/cplieger/seadex-scout/internal/seadex"
	"github.com/cplieger/seadex-scout/internal/seadexapi"
	"github.com/cplieger/seadex-scout/internal/server"
	"github.com/cplieger/seadex-scout/internal/settings"
	"github.com/cplieger/seadex-scout/internal/signin"
	"github.com/cplieger/seadex-scout/internal/store"
	"github.com/cplieger/seadex-scout/internal/triage"
	"github.com/cplieger/seadex-scout/internal/view"
	"github.com/cplieger/seadex-scout/internal/webui"
	"github.com/cplieger/seadex-scout/internal/wire"
	"github.com/cplieger/seadex-scout/internal/wirespec"
)

// Outbound HTTP timeouts, sized to each upstream's payload.
const (
	seadexTimeout  = 90 * time.Second  // large paged responses
	mappingTimeout = 180 * time.Second // multi-MB animap file
	anilistTimeout = 30 * time.Second  // small GraphQL replies
	// prowlarrTimeout is a transport BACKSTOP on the shared Prowlarr client,
	// not the per-attempt budget: internal/indexer derives each Torznab
	// attempt's own deadline and sizes its retry tree and HTTP write deadline
	// against it, so this only bounds a request the package's own deadline
	// somehow outlives. It is deliberately generous for that reason - a value
	// tightened here would silently cut the indexer's attempts short.
	prowlarrTimeout = 2 * time.Minute
)

// storeSchema is each slice's tables over the daemon's store.
type storeSchema struct {
	inputs  *inputs.Tables
	feed    *indexer.Tables
	view    *view.Tables
	triage  *triage.Tables
	runs    *passes.Tables
	health  *healthstate.Tables
	grabs   *grablog.Log
	batches *arrcmd.Tables
	// settings, overrides and feedKeys are what the owner edits.
	settings  *settings.Sections
	overrides *overrides.Tables
	feedKeys  *feedkeys.Tables
	alerts    *alerting.Tables
	// arrText is the one rule arr-written text is stored through, bound to
	// the held secrets once the store is open.
	arrText *arrTextRule
}

// newStoreSchema builds each slice's tables. The runs, the attempts and the
// grab batches stamp their times from now, which in the daemon is its
// clock's Now (daemonDeps).
func newStoreSchema(now func() time.Time) storeSchema {
	s := storeSchema{
		inputs: &inputs.Tables{}, feed: &indexer.Tables{}, view: &view.Tables{}, settings: settings.New(nil),
		overrides: &overrides.Tables{}, feedKeys: &feedkeys.Tables{}, arrText: &arrTextRule{},
	}
	s.triage = triage.New(s.view)
	s.runs = passes.New(now, s.arrText.redact)
	s.health = healthstate.New(s.arrText.redact)
	s.grabs = grablog.New(s.arrText.redact, now)
	s.batches = arrcmd.New(s.grabs, now, s.arrText.redact)
	s.alerts = alerting.New(alerting.Sources{View: s.view, Inputs: s.inputs})
	return s
}

// alertLedger is the alert ledger the scout's copy writes end with.
func alertLedger(a *alerting.Tables) scout.AlertLedger {
	return scout.AlertLedger{
		Gate: func(tx *store.Tx, s scout.AlertScope) error {
			return a.Gate(tx, alerting.Scope{Now: s.Now, Ignore: s.Ignore, Copies: s.Copies, FullCheck: s.FullCheck})
		},
		MarkGone: a.MarkGone,
	}
}

// dismissalGate is the alert ledger call a dismissal or Show again makes
// with its copy, under the ignore set the passes judge under.
func dismissalGate(a *alerting.Tables, st *scout.StoreState) func(*store.Tx, view.Key, time.Time) error {
	return func(tx *store.Tx, k view.Key, now time.Time) error {
		ignore, err := st.IgnoreSet(tx)
		if err != nil {
			return err
		}
		return a.Gate(tx, alerting.Scope{Now: now, Ignore: ignore, Copies: []view.Key{k}})
	}
}

// grabItem is the watch's feed join over feed's items.
func grabItem(feed *indexer.Tables) func(*store.ReadTx, string, *grablog.Download) (string, error) {
	return func(r *store.ReadTx, arr string, d *grablog.Download) (string, error) {
		return feed.GrabItem(r, &indexer.Grabbed{GUID: d.GUID, InfoURL: d.InfoURL, Title: d.Title, Sonarr: arr == library.ArrSonarr})
	}
}

// startTransaction closes what the previous process left open, the
// attempts before the batches that look at them.
func startTransaction(ctx context.Context, st *store.Store, s *storeSchema) error {
	return st.Start(store.WithActor(ctx, store.ActorScout), s.runs.CloseInterrupted, s.grabs.Interrupt, s.batches.CloseInterrupted)
}

// buildVersion is the release tag the image build stamps with -X; an image
// build has no VCS stamp, so its module version is "(devel)".
var buildVersion string

// buildName is this binary's build: the stamped tag, else the module version.
// The animap refusal record compares it, so each release retries a tag an earlier one refused.
func buildName() string {
	if buildVersion != "" {
		return buildVersion
	}
	if bi, ok := debug.ReadBuildInfo(); ok {
		return bi.Main.Version
	}
	return ""
}

// upstreams are the origins compose's upstream clients call. The arrs' URLs
// are settings, so they are not here.
type upstreams struct {
	// transport, when non-nil, carries every SeaDex, AniList and animap
	// request; nil keeps net/http's default.
	transport http.RoundTripper
	// prowlarr, when non-nil, carries every Prowlarr request; nil keeps
	// net/http's default.
	prowlarr http.RoundTripper
	seadex   string
	anilist  string
	mapping  mapread.Source
	// seadexSpacing and aniListSpacing space each gate's background
	// starts; zero spaces none, so a test's passes over its fakes run back
	// to back.
	seadexSpacing  time.Duration
	aniListSpacing time.Duration
}

// composeDeps is what compose takes from outside the process: the secrets,
// the schema from newStoreSchema, the store file with its open hooks, the
// upstreams, the listener's environment and the clock. daemonDeps fills it
// for the daemon.
type composeDeps struct {
	marks *healthmark.Status
	// wrapFeed, when set, wraps a configured feed writer before the scout
	// drives it.
	wrapFeed func(scout.FeedWriter) scout.FeedWriter
	// wrapPass, when set, wraps the pass the executor runs.
	wrapPass func(passes.RunFunc) passes.RunFunc
	// seed, when set, writes to the store after it opens.
	seed func(ctx context.Context, st *store.Store, t *settings.Sections) error
	// clock is the passes' time.
	clock passes.Clock
	// schema has settings that open no secret until compose has the key file.
	schema storeSchema
	// level is the log's, which the settings say.
	level *slog.LevelVar
	// dir is the folder everything the daemon keeps lies in.
	dir string
	// keyPath is the key file's path.
	keyPath  string
	listen   listenEnv
	open     store.Options
	upstream upstreams
	// keyWait bounds the wait for another holder's key file lease; zero is
	// keyFileWait.
	keyWait time.Duration
}

func (d *composeDeps) runSeed(ctx context.Context, st *store.Store) error {
	if d.seed == nil {
		return nil
	}
	return d.seed(ctx, st, d.schema.settings)
}

// daemonDeps is the daemon's composeDeps: the environment's secrets and
// listener settings, the paths in the data folder dir, the public upstreams, clock,
// and the schema, whose tables stamp from clock too.
func daemonDeps(marks *healthmark.Status, clock passes.Clock, dir string) (composeDeps, error) {
	keyPath, err := readKeyPath(dir)
	if err != nil {
		return composeDeps{}, err
	}
	d := composeDeps{
		keyPath: keyPath,
		marks:   marks,
		clock:   clock,
		level:   logLevel,
		listen:  readListenEnv(),
		schema:  newStoreSchema(clock.Now),
		dir:     dir,
		open:    store.Options{Build: buildName()},
		upstream: upstreams{
			seadex:  seadex.DefaultBaseURL,
			anilist: anilist.DefaultURL,
			mapping: mapread.Source{Repo: mapping.DefaultRepo},
			// SeaDex asks for a politeness gap; AniList meters a minute's calls.
			seadexSpacing:  seadexapi.DefaultPageDelay,
			aniListSpacing: time.Minute / anilist.DefaultRate,
		},
	}
	if testDeps != nil {
		testDeps(&d)
	}
	return d, nil
}

// testDeps, set only by the functional and e2e builds' applyTestHooks,
// points the daemon's listener and upstreams at the test's fakes.
var testDeps func(*composeDeps)

// testClock, set only by the e2e build's applyE2EHooks, is the daemon's
// clock in place of the wall clock.
var testClock passes.Clock

// daemonClock is the clock run hands daemonDeps. It is chosen before
// anything is built: the schema's tables capture it in daemonDeps, so a
// clock swapped in later would leave them stamping from another source.
func daemonClock() passes.Clock {
	if testClock != nil {
		return testClock
	}
	return passes.WallClock{}
}

// composed is the daemon assembled by compose, with nothing started: the
// caller runs server with the indexer's request sink (startListener, which
// owns indexer.cleanup) and runs ex, which runs pass at cadence. report is
// pass with the pass's report.
type composed struct {
	// started is when this process was composed, and quietUntil the time before which no
	// full check begins by itself (passes.HoldOff). It is set before the loops start.
	started, quietUntil time.Time
	clock               passes.Clock
	ex                  *passes.Executor
	scout               *scout.Scout
	server              *server.Server
	reads               *server.Reads
	report              func(context.Context, passes.Request) scout.Report
	pass                passes.RunFunc
	cleanup             func()
	// metrics is /metrics' registry, which the store's writes, the
	// executor's finishes and the problem loop move.
	metrics *obs.Metrics
	fetch   *fetchConfig
	cadence *passes.CadenceSource
	watch   *arrwatch.Watch
	schema  storeSchema
	db      openedStore
	indexer builtIndexer
	locks   lockSets
	// reach is how people and programs reach the app.
	reach *reach
	// keyFile is the key file every sealed value opens under; the caller
	// closes it with closeKeyFile after db.
	keyFile *sealed.KeyFile
	// gates are the upstream gates every client sends through.
	gates *gates.Gates
	// secrets are the stored secrets as the app holds them.
	secrets *heldSecrets
	// inForce are the settings the app goes by, and taking is held while a save's
	// are taken over. owed says that what is stored is not in force yet.
	inForce stored
	owed    bool
	taking  sync.Mutex
	// judged is the last save SettingsSaved judged the copies in. Only a save touches it.
	judged *sqlitestore.Tx
	level  *slog.LevelVar
	loops  workLoops
	// open tells the open pages, and told is what feedRound told them last.
	open *pages
	told feedNews
}

// workLoops are the daemon's work loops on /healthz.
type workLoops struct {
	passes, watch, care, feed *health.Loop
}

// addWorkLoops registers the daemon's work loops on marks.
func addWorkLoops(marks *healthmark.Status) (workLoops, error) {
	var w workLoops
	var err error
	add := func(lp **health.Loop, id healthmark.LoopID, lease health.Lease) {
		if err == nil {
			*lp, err = marks.Loop(id, lease)
		}
	}
	add(&w.passes, healthmark.LoopPasses, passes.BeatLease)
	add(&w.watch, healthmark.LoopArrWatch, arrwatch.Lease)
	add(&w.care, healthmark.LoopStoreCare, careLease)
	add(&w.feed, healthmark.LoopFeed, feedLease)
	return w, err
}

// lockSets are the app's three keylock sets. Each is built once, here, and
// handed to every user: a second set over the same keys would let two holders
// of one key's lock run at once.
type lockSets struct {
	// items is per arr item, for rescan and search.
	items *keylock.Set[arrwalk.ItemRef]
	// copies is per copy, for the grab.
	copies *keylock.Set[view.Key]
	// entries is per AniList id, for the override save and the entry re-check.
	entries *keylock.Set[int]
}

// entryVerifier is the entry open check over the daemon's scout and store.
type entryVerifier struct {
	scout *scout.Scout
	state *scout.StoreState
}

func (v entryVerifier) VerifyEntry(ctx context.Context, aniListID int) ([]scout.CopyCheck, error) {
	return v.scout.VerifyEntry(ctx, v.state, aniListID)
}

var _ server.EntryVerifier = entryVerifier{}

// overridePreviewer is the override preview over the daemon's scout and
// store.
type overridePreviewer struct {
	scout *scout.Scout
	state *scout.StoreState
}

func (p overridePreviewer) PreviewOverride(ctx context.Context, draft *mapping.Record) (scout.Preview, error) {
	return p.scout.PreviewOverride(ctx, p.state, draft)
}

var _ server.OverridePreviewer = overridePreviewer{}

func newLockSets() lockSets {
	return lockSets{
		items:   keylock.New(compareItemRefs),
		copies:  keylock.New(compareCopyKeys),
		entries: keylock.New(cmp.Compare[int]),
	}
}

func compareItemRefs(a, b arrwalk.ItemRef) int {
	return cmp.Or(cmp.Compare(a.Arr, b.Arr), cmp.Compare(a.ID, b.ID))
}

func compareCopyKeys(a, b view.Key) int {
	return cmp.Or(cmp.Compare(a.Arr, b.Arr), cmp.Compare(a.AniListID, b.AniListID))
}

// pages tells the open pages which lists moved, once there is a server, which
// is after the store opens. No page is open before.
type pages struct {
	s atomic.Pointer[server.Server]
}

func (p *pages) moved(part string, persons []string) {
	if s := p.s.Load(); s != nil {
		s.Moved(part, persons...)
	}
}

// on is the hook of a list whose facts live in memory.
func (p *pages) on(list string) func() { return func() { p.moved(list, nil) } }

// storeOptions are d's open hooks plus the composition root's own: each
// write and each change of the store's facts to the open pages.
func storeOptions(d *composeDeps, open *pages) store.Options {
	o := d.open
	o.Settings = d.schema.settings
	o.OnSaved = open.moved
	o.OnFactsChanged = open.on(wirespec.ListStoreHealth)
	return o
}

// errUnknownCommit is run's cause and error once a store commit's outcome
// was unknown: main exits 1 after the drain, and the restart reopens the file.
var errUnknownCommit = errors.New("a store commit's outcome is unknown")

// stopOnUnknownCommit sets d's store to end the daemon through cancel with
// errUnknownCommit at the first unknown commit, which happened reports. A
// commit during a stop comes after ctx has its cause.
func stopOnUnknownCommit(d *composeDeps, cancel context.CancelCauseFunc) (happened *atomic.Bool) {
	happened = &atomic.Bool{}
	d.open.OnUnknown = func() {
		happened.Store(true)
		cancel(errUnknownCommit)
	}
	return happened
}

// compose runs the start steps: the key file, the store open or its hold
// state, the start transaction, the seed, the settings read, the work loops,
// the feed, the scout, the pass executor, the listener and the saves' hooks.
// An open that fails answers its *store.OpenError with nothing left open but
// the file's lock, which the error keeps, and a listener whose endpoint table
// does not bind is an error. On success the caller calls cleanup, which
// releases the upstream clients, then closes db, then closeKeyFile(keyFile)
// last.
func compose(ctx context.Context, d *composeDeps) (*composed, *store.OpenError, error) {
	metrics := obs.New(d.open.Build)
	open := &pages{}
	kctx, cancel := context.WithTimeout(ctx, cmp.Or(d.keyWait, keyFileWait))
	kf, kerr := sealed.OpenKeyFile(kctx, d.keyPath)
	cancel()
	built := false
	defer func() {
		if !built {
			closeKeyFile(kf)
		}
	}()
	d.schema.settings = settings.New(kf.Sealer())
	hooked := *d
	hooked.open = storeOptions(d, open)
	db, held, err := openOrHold(ctx, &hooked)
	if err != nil || held != nil {
		return nil, held, err
	}
	keys := settleKeys(ctx, db.db, d.keyPath, kf, kerr)
	if err = d.runSeed(ctx, db.db); err != nil {
		_ = db.Close()
		return nil, nil, err
	}
	inForce, owed := atStart(ctx, db.db, d.schema.settings)
	level := cmp.Or(d.level, new(slog.LevelVar))
	level.Set(inForce.log.Slog())
	secrets := newHeldSecrets(inForce.secrets)
	d.schema.arrText.bind(secrets)
	parts := inForce.fetchParts
	loops, err := addWorkLoops(d.marks)
	if err != nil {
		_ = db.Close()
		return nil, nil, err
	}
	al := &aniListBudget{}
	gs, err := newGates(d, db.db, &parts, al.pools, open.on(wirespec.ListGateState))
	if err != nil {
		_ = db.Close()
		return nil, nil, err
	}
	prowlarr := newProwlarrClient(d.upstream.prowlarr)
	calls := indexer.NewScopeCalls()
	fetch := newFetchConfig(ctx, &parts, keysOf(inForce.secrets), d.clock.Now, gs, prowlarr, calls)
	ups := indexer.Upstreams{Live: fetch.upstream, Calls: calls, Redact: secrets.text}
	var re *reach // opened below, before a port serves
	bi := buildIndexer(&db, &d.schema, &ups, prowlarr, d.clock.Now, func() []netip.Prefix { return re.trusted.Live() })
	b := buildScout(ctx, d, db, bi.feed, &parts, gs, al, fetch, &ups, prowlarr)
	cadence := fetch.cadence
	report := reportPass(b.scout, func(ctx context.Context) { checkStore(ctx, db.db) })
	c := &composed{
		inForce: inForce,
		owed:    owed,
		level:   level,
		started: d.clock.Now(),
		clock:   d.clock,
		db:      db,
		scout:   b.scout,
		report:  report,
		pass:    runPass(report),
		cleanup: b.cleanup,
		metrics: metrics,
		fetch:   fetch,
		cadence: cadence,
		schema:  d.schema,
		indexer: bi,
		open:    open,
		locks:   newLockSets(),
		keyFile: kf,
		loops:   loops,
		gates:   gs,
		secrets: secrets,
	}
	if d.wrapPass != nil {
		c.pass = d.wrapPass(c.pass)
	}
	// Built before the reads, so every read the listener serves has the
	// executor's deadline.
	ex := newPassExecutor(c, cadence, open.on(wirespec.ListRunProgress))
	c.ex = ex
	c.observeSchedule()
	c.watch = arrwatch.New(db.db, arrwatch.Sources{
		Grabs: d.schema.grabs, Copies: d.schema.view, Health: d.schema.health, FeedItem: grabItem(d.schema.feed),
		Current: func(r *store.ReadTx, arr, tag string) (bool, error) {
			conn, cerr := d.schema.settings.Connections(r.SQL())
			now, nowTag := conn.Of(arr)
			return nowTag == tag && now.Enabled, cerr
		},
		Changed: open.on(store.TopicGrabs), ReadTimes: d.schema.inputs.ReadTimes,
		Recheck: func(ids []int) bool {
			_, serr := ex.Submit(passes.Request{Kind: passes.KindEntry, Source: passes.SourceTimer, AniListIDs: ids})
			return serr == nil
		},
	}, d.clock.Now)
	deadline := func(l *passes.Latest) time.Time { return ex.DeadlineAt(l, cadence) }
	gr := &gateReader{gates: gs, bound: fetch.key, idle: fetch.idle, live: fetch.upstream}
	reads := newReads(&d.schema, db.db, &readSources{
		feed: bi.feed, requests: bi.facts, held: secrets, deadline: deadline, work: ex.Work, gates: gr.read, now: d.clock.Now, build: d.open.Build,
	})
	reads.History = func(ctx context.Context, arr string, item int) ([]grablog.Download, error) {
		return c.watch.ItemHistory(ctx, fetch.watched(), arr, item)
	}
	tables := &obs.Tables{Health: d.schema.health, Settings: d.schema.settings, KeysOff: gr.keysOff, Now: d.clock.Now}
	if err = watchMetrics(metrics, tables, &d.schema, db.db, bi.facts, d.clock.Now); err != nil {
		b.cleanup()
		bi.cleanup()
		_ = db.Close()
		return nil, nil, err
	}
	fail := func(err error) (*composed, *store.OpenError, error) {
		b.cleanup()
		bi.cleanup()
		_ = db.Close()
		return nil, nil, err
	}
	people, perr := db.db.People()
	if re, err = openReach(ctx, d, &reachInputs{
		db: people, err: perr, keys: keys, copy: madeByPeople(db.db), damaged: db.db.PeopleDamagedAt,
	}); err != nil {
		return fail(err)
	}
	c.reach, reads.Access, tables.Access = re, re.conditions, re.conditions
	c.cleanup = func() {
		if cerr := c.reach.close(); cerr != nil {
			slog.Error("the sign-in did not stop cleanly", "error", cerr)
		}
		b.cleanup()
	}
	srv, err := buildServer(d, &bi, &listenerParts{
		reads: reads, metrics: metrics, reach: c.reach, keys: keys,
		passes: ex, entries: c.locks.entries, ignores: c, settings: c, file: db.db.File, keyRW: c, overrides: c,
		verify:     entryVerifier{scout: b.scout, state: db.state},
		preview:    overridePreviewer{scout: b.scout, state: db.state},
		dismissals: d.schema.triage.Commands(db.db, d.clock.Now),
		conn:       fetch,
	})
	if err != nil {
		c.cleanup()
		bi.cleanup()
		_ = db.Close()
		return nil, nil, err
	}
	c.server, c.reads = srv, reads
	open.s.Store(srv)
	d.schema.overrides.Bind(overrides.Hooks{
		Rejudge: func(tx *store.Tx) (overrides.Rejudged, error) {
			rj, err := b.scout.Rejudge(tx, db.state)
			return overrides.Rejudged(rj), err
		},
	})
	installStartSnapshot(ctx, db, bi.feed)
	built = true
	return c, nil, nil
}

func watchMetrics(m *obs.Metrics, t *obs.Tables, s *storeSchema, db *store.Store, facts *indexer.Facts, now func() time.Time) error {
	m.WatchConditions(db, t)
	if err := m.WatchFeed(db, t, func() map[string]time.Time { return feedReads(facts) }); err != nil {
		return err
	}
	return m.Register(s.alerts.Collector(db, now))
}

// openedStore is the daemon's open store and the scout's state over it.
type openedStore struct {
	db    *store.Store
	state *scout.StoreState
}

// Close closes the store.
func (o *openedStore) Close() error { return o.db.Close() }

// openStore opens the store in dir with opts and runs the start
// transaction, whose failure is logged and does not stop the daemon. The
// caller closes what it answers.
func openStore(ctx context.Context, s *storeSchema, dir string, opts store.Options) (openedStore, error) { //nolint:gocritic // hugeParam: store.Options by value, like store.Open
	db, err := store.Open(ctx, dir, opts)
	if err != nil {
		return openedStore{}, err
	}
	runs := passes.Prune(func(r *store.ReadTx) (time.Duration, error) {
		checks, err := settings.Valid(s.settings.Checks.Get(r.SQL()))
		return checks.Kept(), err
	})
	for name, prune := range map[string]store.RetainFunc{"runs": runs, "grab attempts": grablog.Prune, "grab batches": arrcmd.Prune} {
		db.Retain(name, prune)
	}
	if err := startTransaction(ctx, db, s); err != nil {
		slog.Warn("start transaction failed; the next start closes what it left open", "error", err)
	}
	state := scout.NewStoreState(db, scout.StoreTables{
		Inputs: s.inputs, View: s.view, Health: s.health, Runs: s.runs, Triage: s.triage,
		Settings: s.settings, Overrides: s.overrides, Alerts: alertLedger(s.alerts),
	})
	s.triage.Bind(triage.Hooks{Gate: dismissalGate(s.alerts, state)})
	return openedStore{db: db, state: state}, nil
}

// settleKeys settles the key file once the store is open: on a first start,
// with nothing at path and no value sealed in either file, it creates the key
// file, and it never makes a new key otherwise, since a new key opens none of
// the stored values. A key file that did not open is one ERROR naming path,
// and the returned Sealer then holds no key.
func settleKeys(ctx context.Context, db *store.Store, path string, kf *sealed.KeyFile, openErr error) *sealed.Sealer {
	keys := kf.Sealer()
	if openErr != nil {
		slog.Error("key file unreadable; sign-in and every stored secret are unavailable until it is fixed", "path", path, "error", openErr)
		return keys
	}
	if keys.KeyIDs().Current != "" {
		return keys
	}
	held, err := holdsSealed(ctx, db)
	switch {
	case err != nil:
		slog.Error("key file missing and the sealed values unreadable; no key file is made", "path", path, "error", err)
	case held:
		slog.Error("key file missing beside sealed values; restore it from your copy", "path", path, "error", sealed.ErrNoKey)
	default:
		if err := kf.Create(ctx); err != nil {
			slog.Error("key file not created; sign-in is unavailable until it is", "path", path, "error", err)
			return keys
		}
		slog.Info("key file created; copy it to a separate place now, because losing every copy loses every stored secret", "path", path)
	}
	return keys
}

// holdsSealed reports whether the people's file or the settings hold a value
// that only their key file opens.
func holdsSealed(ctx context.Context, db *store.Store) (bool, error) {
	people, err := db.People()
	if err != nil {
		return false, err
	}
	key, err := signin.SealedKey(ctx, people)
	if err != nil || key != "" {
		return key != "", err
	}
	var held bool
	err = db.View(ctx, func(r *store.ReadTx) (err error) {
		held, err = store.Value[bool](r, "select exists (select 1 from settings_secrets where text is not null)")
		return err
	})
	return held, err
}

// keyFileWait is how long a start waits for another process's key file
// lease before it runs without a key, so a second holder costs sign-in, not
// the whole start.
const keyFileWait = 10 * time.Second

// closeKeyFile closes kf, nil when it did not open. Call it after the
// stores that use its Sealer.
func closeKeyFile(kf *sealed.KeyFile) {
	if kf == nil {
		return
	}
	if err := kf.Close(); err != nil {
		slog.Error("key file close failed", "error", err)
	}
}

// startFacts are the facts of the first pass after this start: whether the
// store holds no catalogue, as after a restore, whether another build judged
// the copies and whether the last full check was whole. Unreadable, they say none of it.
func startFacts(ctx context.Context, db *store.Store, s *storeSchema, now, completedFull time.Time, build string) passes.StartFacts {
	f := passes.StartFacts{Now: now, CompletedFull: completedFull}
	err := db.View(ctx, func(r *store.ReadTx) error {
		fetched, err := s.inputs.CatalogueFetchedAt(r)
		if err != nil {
			return err
		}
		m, err := s.view.Meta(r)
		if err != nil {
			return err
		}
		f.NoCatalogue, f.BuildChanged = fetched.IsZero() && !completedFull.IsZero(), m.Build != "" && m.Build != build
		fulls, err := s.runs.LastFulls(r)
		if err != nil {
			return err
		}
		f.Whole = len(fulls) > 0 && fulls[0].Result == passes.ResultOK
		f.CutShort, err = s.runs.CutShort(r)
		return err
	})
	if err != nil {
		slog.Warn("the store's start facts are unreadable; the first pass goes by the clock alone", "error", err)
	}
	return f
}

// firstPass is the first pass after this start, which build makes. Before a quick check the
// scout takes the stored library for read, and after full checks that were cut short none
// begins by itself for a while (quietUntil).
func (c *composed) firstPass(ctx context.Context, build string) passes.Kind {
	facts := startFacts(ctx, c.db.db, &c.schema, c.clock.Now(), c.ex.LastCompletedFull(), build)
	facts.Whole = facts.Whole && !c.fetch.fullCheckOwed(facts.CompletedFull)
	c.quietUntil = facts.Now.Add(passes.HoldOff(facts))
	first := passes.FirstPass(facts)
	if first == passes.KindQuick {
		c.scout.Resume()
	}
	return first
}

var opSchedule = store.Op{Name: "scout.schedule"}

// observeSchedule tells the metrics and the scout component what the pass
// clocks run against now: at a start, and when a save changed the cadence.
func (c *composed) observeSchedule() {
	deadline, full := c.ex.Deadline(c.cadence), c.ex.LastCompletedFull()
	c.metrics.SetScanDeadline(deadline)
	c.metrics.SetLastFullCheck(full)
	err := c.db.db.Write(context.Background(), opSchedule, func(tx *store.Tx) error {
		return c.schema.health.ObserveSchedule(tx, c.started, deadline, full, c.clock.Now())
	})
	if err != nil {
		slog.Warn("the scout's schedule was not stored; the next finished pass stores it", "error", err)
	}
}

// newPassExecutor is the executor that runs c's passes on c's clock, whose
// every stored finish observes the scout component on cadence, which calls
// progress on each change of its queue or running pass, and which beats c's
// passes loop.
func newPassExecutor(c *composed, cadence *passes.CadenceSource, progress func()) *passes.Executor {
	ex := passes.NewExecutor(c.pass, c.db.db, c.schema.runs,
		passes.WithClock(c.clock), passes.WithProgress(progress), passes.WithBeat(c.loops.passes.Beat))
	ex.OnFinish(observeFinish(c.schema.health, c.scout, ex, cadence, c.metrics, c.started))
	return ex
}

// observeFinish is the executor's finish hook: the scout component from the
// finish and the last runs it leaves, with the executor's deadline on
// cadence, and SeaDex's stored facts with the quick check's latches as sc
// holds them. A skipped or cancelled request did no work and observes
// nothing. Once the finish commits, m's clocks follow the last runs it
// left.
func observeFinish(h *healthstate.Tables, sc *scout.Scout, ex *passes.Executor, cadence *passes.CadenceSource, m *obs.Metrics, started time.Time) passes.FinishHook {
	return func(tx *store.Tx, l *passes.Latest, f *passes.Finish) error {
		latest := *l
		tx.AfterCommit(func() {
			m.SetScanDeadline(ex.DeadlineAt(&latest, cadence))
			m.SetLastFullCheck(latest.CompletedFull)
		})
		if f.Result == passes.ResultSkipped || f.Result == passes.ResultCancelled {
			return nil
		}
		err := h.ObserveScout(tx, &healthstate.ScoutFacts{
			Started: started, Deadline: ex.DeadlineAt(l, cadence),
			LastCompletedFull: l.CompletedFull, LastRun: healthstate.RunResult(f.Result),
		}, f.At)
		if err != nil {
			return err
		}
		stored, err := h.SeaDexFacts(tx.Read())
		if err != nil {
			return err
		}
		return h.ObserveSeaDex(tx, sc.SeaDexLatches(stored), f.At)
	}
}

// built holds the assembled compare-cycle runtime and the resources to release
// on shutdown.
type built struct {
	scout   *scout.Scout
	cleanup func()
}

// scoutCore is the scout's inputs: the mapping loader, the SeaDex client and
// the matcher, plus the cleanup releasing the HTTP clients it opened.
type scoutCore struct {
	log     *slog.Logger
	mapping scout.MappingSource
	seadex  scout.SeaDexSource
	matcher *match.Matcher
	anilist *anilist.Client
	cleanup func()
}

// upstreamClient is an outbound client over up's transport.
func upstreamClient(timeout time.Duration, up *upstreams) *http.Client {
	c := httpclient.New(timeout)
	if up.transport != nil {
		c.Transport = up.transport
	}
	return c
}

// newGates builds the upstream gates over db, their destinations from the
// parts read at start and d's fixed upstreams, and the anilist gate's pool
// from aniList; onState hears each change of a gate's state.
func newGates(d *composeDeps, db *store.Store, parts *fetchParts, aniList func() []callgate.Pool, onState func()) (*gates.Gates, error) {
	return gates.New(&gates.Options{
		Store: db, Logger: slog.Default(), OnState: func(string, callgate.State) { onState() },
		Bases: gateBases(&d.upstream), URLs: gateURLs(&parts.connections, &parts.indexer),
		SeaDexSpacing: d.upstream.seadexSpacing, AniListSpacing: d.upstream.aniListSpacing, AniListBudget: aniList,
	})
}

// aniListBudget is the anilist gate's pool, read from the AniList client
// buildCore builds after the gates; none until then.
type aniListBudget struct {
	client atomic.Pointer[anilist.Client]
}

func (b *aniListBudget) pools() []callgate.Pool {
	if c := b.client.Load(); c != nil {
		return c.Pools()
	}
	return nil
}

// gateBases are the fixed upstreams' bases in up, so a test build's fakes
// move each client and its gate together.
func gateBases(up *upstreams) gates.Bases {
	// "" is github.com in mapread.Source, whose release records mapread reads
	// from api.github.com, and any other origin's from its /api/v3.
	origin := cmp.Or(up.mapping.Base, "https://github.com")
	api := origin + "/api/v3"
	if origin == "https://github.com" {
		api = "https://api.github.com"
	}
	return gates.Bases{
		SeaDex: up.seadex, AniList: up.anilist,
		AnimapReleases: origin + "/" + up.mapping.Repo + "/releases/",
		AnimapRecords:  api + "/repos/" + up.mapping.Repo + "/releases/tags/",
	}
}

// gatedClient is upstreamClient with every attempt sent through g's Wrap.
func gatedClient(timeout time.Duration, up *upstreams, g *callgate.Gate) *http.Client {
	c := upstreamClient(timeout, up)
	c.Transport = g.Wrap(cmp.Or(c.Transport, http.DefaultTransport))
	return c
}

// buildCore wires the scout's upstream inputs, each sending through its gate
// in gs, bound under ctx, and gives al the AniList client.
func buildCore(ctx context.Context, d *composeDeps, gs *gates.Gates, al *aniListBudget) scoutCore {
	log := slog.Default()
	up := &d.upstream
	sdGate, mapGate, alGate := gs.Gate(gates.SeaDex), gs.Gate(gates.GitHub), gs.Gate(gates.AniList)
	seadexHTTP := gatedClient(seadexTimeout, up, sdGate)
	mappingHTTP := upstreamClient(mappingTimeout, up)
	mappingHTTP.Transport = mapGate.Wrap(cmp.Or(mappingHTTP.Transport, http.DefaultTransport))
	anilistHTTP := gatedClient(anilistTimeout, up, alGate)
	anilistClient := anilist.NewClient(anilistHTTP, up.anilist,
		anilist.WithRate(anilist.DefaultRate), anilist.WithLogger(log),
		anilist.WithBinding(alGate.Bind(ctx, masked.Secret{})))
	al.client.Store(anilistClient)
	return scoutCore{
		log: log,
		mapping: mapping.NewLoader(mappingHTTP, up.mapping,
			mapping.WithRefresh(mapping.DefaultRefresh), mapping.WithLogger(log), mapping.WithClock(d.clock.Now),
			mapping.WithBinding(mapGate.Bind(ctx, masked.Secret{})), mapping.WithBuild(buildName())),
		seadex: seadexapi.NewClient(seadexHTTP, up.seadex,
			seadexapi.WithBinding(sdGate.Bind(ctx, masked.Secret{})), seadexapi.WithLogger(log)),
		matcher: match.New(match.Config{AniList: anilistClient, Logger: log, Now: d.clock.Now}),
		anilist: anilistClient,
		cleanup: func() {
			seadexHTTP.CloseIdleConnections()
			mappingHTTP.CloseIdleConnections()
			anilistHTTP.CloseIdleConnections()
		},
	}
}

// buildScout wires d's upstreams and the stored parts into the compare-cycle
// components over db and returns the runnable scout, which later saves
// reconfigure through fetch, and a cleanup func that releases the HTTP and arr
// clients. served is the feed the daemon's Torznab server serves; each
// committed publish swaps its snapshot in. The feed writer reaches Prowlarr
// through ups and prowlarr.
func buildScout(ctx context.Context, d *composeDeps, db openedStore, served *indexer.Feed, parts *fetchParts, gs *gates.Gates, al *aniListBudget, fetch *fetchConfig, ups *indexer.Upstreams, prowlarr *http.Client) built {
	c := buildCore(ctx, d, gs, al)
	reportArrs(ctx, &fetch.arrs)
	feed := feedWriter(ups, prowlarr, c.log, db, served, d.clock.Now)
	if d.wrapFeed != nil {
		feed = d.wrapFeed(feed)
	}
	anilistClient := c.anilist
	sc := scout.New(&scout.Deps{
		Logger:         c.log,
		Store:          db.state,
		Library:        fetch.arrs.walker,
		ConnectionsTag: parts.connections.Tag(), FiltersTag: parts.filtersTag,
		Mapping: c.mapping,
		SeaDex:  c.seadex,
		Matcher: c.matcher,
		Build:   d.open.Build,
		AniListStats: func() scout.AniListStats {
			st := anilistClient.Stats()
			return scout.AniListStats{Calls: st.Calls, RateLimitWaits: st.RateLimitWaits}
		},
		Feed:         feed,
		Now:          d.clock.Now,
		PollInterval: pollInterval(&parts.checks),
		Calls:        ups.Calls,
	})
	fetch.bind(sc)
	cleanup := func() {
		c.cleanup()
		fetch.close()
	}
	return built{scout: sc, cleanup: cleanup}
}

// failedPassReason is a failed pass's result reason; the daemon's own lines
// name the cause.
const failedPassReason = "the pass failed; the daemon's log names the cause"

// reportPass runs each pass kind on sc, and care after each full check,
// inside the pass so the long reads never overlap one.
func reportPass(sc *scout.Scout, care func(context.Context)) func(context.Context, passes.Request) scout.Report {
	return func(ctx context.Context, req passes.Request) scout.Report {
		rep := sc.Run(ctx, req)
		if req.Kind == passes.KindFull {
			care(ctx)
		}
		return rep
	}
}

// runPass is report's answer to the executor.
func runPass(report func(context.Context, passes.Request) scout.Report) passes.RunFunc {
	return func(ctx context.Context, req passes.Request) passes.Outcome {
		rep := report(ctx, req)
		return outcomeOf(&rep)
	}
}

// outcomeOf is rep as the executor reads it.
func outcomeOf(rep *scout.Report) passes.Outcome {
	if rep.Failed {
		return passes.Outcome{Reason: cmp.Or(rep.Reason, failedPassReason)}
	}
	return passes.Outcome{OK: true, Reason: rep.Degraded, Reevaluate: rep.Reevaluate}
}

// indexerLogger scopes a logger to the Torznab feed, so every feed-owned record
// carries one component label in the shared slog stream.
func indexerLogger(log *slog.Logger) *slog.Logger {
	return log.With("component", "indexer")
}

// newProwlarrClient keeps X-Api-Key on the Prowlarr origin, since net/http
// forwards this custom header on followed redirects and httpclient's same-host
// default admits another port. Each scope's gate keeps a hop under that
// scope's Torznab URL.
func newProwlarrClient(rt http.RoundTripper) *http.Client {
	c := httpclient.New(prowlarrTimeout)
	if rt != nil {
		c.Transport = rt
	}
	c.CheckRedirect = httpclient.RedirectPolicy(httpclient.WithSameOrigin(true))
	return c
}

// feedWriter returns the indexer feed writer the compare cycle drives, whose
// title harvest reaches Prowlarr through ups and prowlarr. Its passes read
// db's feed tables, journal by now and swap served, so one cycle feeds both
// the findings and the feed from a single SeaDex fetch; a pass while every
// scope is off journals nothing and forfeits what each off scope curates.
func feedWriter(ups *indexer.Upstreams, prowlarr *http.Client, log *slog.Logger, db openedStore, served *indexer.Feed, now func() time.Time) scout.FeedWriter {
	return indexer.NewFeedWriter(&indexer.FeedWriterConfig{
		Store:     db.db,
		Tables:    &indexer.Tables{},
		Feed:      served,
		Now:       now,
		Upstreams: *ups,
	}, indexerLogger(log), prowlarr)
}

// builtIndexer holds the assembled Torznab feed server, the feed it serves,
// what its requests told, and the resources to release.
type builtIndexer struct {
	indexer *indexer.Indexer
	feed    *indexer.Feed
	facts   *indexer.Facts
	cleanup func()
}

var _ indexer.KeyVerifier = (*feedkeys.Verifier)(nil)

// buildIndexer wires the Torznab feed server the daemon runs alongside the
// compare loop; it answers API Disabled while the live Indexer configuration
// in ups turns every scope off. The curation set and RSS feeds it serves come
// from the compare cycle, in-process once wired and from the stored feed on
// restart. now is the daemon's clock, which the feed writer stamps the served
// items by; trusted are the listener's trusted proxies, which the feed
// resolves its callers over as the UI tree does. Its cleanup releases
// prowlarr's idle connections, the one Prowlarr client.
func buildIndexer(db *openedStore, s *storeSchema, ups *indexer.Upstreams, prowlarr *http.Client, now func() time.Time, trusted func() []netip.Prefix) builtIndexer {
	feed := &indexer.Feed{}
	facts := indexer.NewFacts()
	srv := indexer.New(&indexer.Config{
		Facts:          facts,
		Keys:           s.feedKeys.Verifier(db.db),
		Feed:           feed,
		TrustedProxies: trusted,
		Now:            now,
		Upstreams:      *ups,
	}, indexerLogger(slog.Default()), prowlarr)
	return builtIndexer{indexer: srv, feed: feed, facts: facts, cleanup: prowlarr.CloseIdleConnections}
}

// readSources are the read endpoints' sources from outside the store.
type readSources struct {
	// feed is the served Torznab snapshot.
	feed *indexer.Feed
	// requests are what the feed's requests told.
	requests *indexer.Facts
	held     *heldSecrets
	// deadline is when a missing pass turns the scan stalled; nil leaves
	// deadline_at out.
	deadline func(*passes.Latest) time.Time
	// work is the executor's in-memory queue and running pass.
	work func() passes.Work
	// gates reads the upstream gates' states; nil reads none.
	gates func(context.Context) *healthstate.GateReads
	now   func() time.Time
	build string
}

// newReads is the read endpoints' sources over db and s's tables, with the
// secrets src.held holds now (TestSecretsNeverLeave).
func newReads(s *storeSchema, db *store.Store, src *readSources) *server.Reads {
	return &server.Reads{
		Store: db, Inputs: s.inputs, View: s.view, Triage: s.triage, Grabs: s.grabs, Runs: s.runs,
		Settings: s.settings, Overrides: s.overrides, Health: s.health, Alerts: s.alerts,
		FeedKeys: s.feedKeys, Requests: src.requests, Feed: src.feed,
		Activity: activity.New(s.runs, s.grabs),
		Held:     src.held.held,
		Work:     src.work, Gates: src.gates, Deadline: src.deadline, Now: src.now, Build: src.build,
	}
}

// listenerParts are what the listeners serve beside the feed.
type listenerParts struct {
	reads      *server.Reads
	metrics    *obs.Metrics
	reach      *reach
	keys       *sealed.Sealer
	passes     server.Passes
	dismissals *triage.Commands
	ignores    server.Ignores
	settings   server.SettingsBehind
	file       func() (*sqlitestore.DB, error)
	keyRW      server.FeedKeyWriter
	overrides  server.OverrideWriter
	entries    *keylock.Set[int]
	verify     server.EntryVerifier
	preview    server.OverridePreviewer
	conn       server.ConnectionTester
}

// buildServer is the listeners' server over bi's feed and p, with the web UI at "/" answering its refusals in the API's
// envelope.
func buildServer(d *composeDeps, bi *builtIndexer, p *listenerParts) (*server.Server, error) {
	ui, err := webui.Handler(server.Responder(), slog.Default())
	if err != nil {
		slog.Error("the web UI's embedded bundle does not read", "error", err)
		return nil, err
	}
	cfg := listenerConfig(d, p.reach, p.keys)
	cfg.UI = ui
	cfg.Deps.Reads = p.reads
	cfg.Deps.Passes, cfg.Deps.EntryLocks, cfg.Deps.Ignores = p.passes, p.entries, p.ignores
	cfg.Deps.Verifier, cfg.Deps.Dismissals, cfg.Deps.Connections = p.verify, p.dismissals, p.conn
	cfg.Deps.Settings, cfg.Deps.FeedKeys, cfg.File = p.settings, p.keyRW, p.file
	cfg.Deps.Overrides, cfg.Deps.Previewer = p.overrides, p.preview
	cfg.Deps.Metrics, cfg.Deps.RecordHTTP = p.metrics.Handler(), p.metrics.RecordHTTP
	cfg.Torznab = bi.indexer.Handler()
	return server.New(&cfg)
}

// listenerConfig is the listeners' configuration in both modes.
func listenerConfig(d *composeDeps, re *reach, keys *sealed.Sealer) server.Config {
	return server.Config{
		Addr: d.listen.addr, PlainAddr: d.listen.plain, OpsAddr: d.listen.ops, Hosts: d.listen.hosts,
		People: re.people, Keys: keys, Sections: d.schema.settings, Certs: re.certs, Trusted: re.trusted, Version: d.open.Build,
		TorznabWriteTimeout: indexer.WriteTimeout(),
		Deps:                server.Deps{Health: d.marks.Checks()},
	}
}

// reportArrs detects each enabled arr at startup and logs its version, API and
// features. A failure is not fatal: the first cycle's walk reports the live
// state, and a temporarily-down arr should not stop the daemon from starting.
func reportArrs(ctx context.Context, a *arrSet) {
	if a.sonarr != nil {
		var info sonarr.Info
		err := a.sonarrBind.Call(ctx, callgate.Background, func(ctx context.Context) (err error) {
			info, err = a.sonarr.Info(ctx)
			return err
		})
		if err != nil {
			logArrStartupFailure("sonarr", err)
		} else {
			slog.Info("sonarr reachable", sonarrReachableAttrs(&info)...)
		}
	}
	if a.radarr != nil {
		var info radarr.Info
		err := a.radarrBind.Call(ctx, callgate.Background, func(ctx context.Context) (err error) {
			info, err = a.radarr.Info(ctx)
			return err
		})
		if err != nil {
			logArrStartupFailure("radarr", err)
		} else {
			slog.Info("radarr reachable", "version", logattr.Text(info.Version), "api", string(info.API),
				"deprecated", info.Deprecated)
		}
	}
}

// sonarrReachableAttrs is the "sonarr reachable" line's attributes: the
// detected version, API generation and every feature flag.
func sonarrReachableAttrs(info *sonarr.Info) []any {
	f := info.Features
	return []any{
		"version", logattr.Text(info.Version), "api", string(info.API), "deprecated", info.Deprecated,
		"series_orders", f.SeriesOrders, "season_titles", f.SeasonTitles,
		"translations", f.Translations, "anime_ids", f.AnimeIDs,
	}
}

// logArrStartupFailure logs one arr's failed startup detection with its class
// attributes. A shutdown is routine (Debug); any other failure is a WARN,
// since the arr's problem, opened by the first full check's walk, is
// the ERROR.
func logArrStartupFailure(arr string, err error) {
	f, ok := arrwalk.Classify(err)
	switch {
	case !ok:
		slog.Debug(arr + " startup ping cancelled by shutdown")
	case f.Code == arrwalk.FailureUnsupported:
		slog.Warn(arr+" API unsupported", arrwalk.LogAttrs(f, ok)...)
	default:
		slog.Warn(arr+" ping failed at startup", arrwalk.LogAttrs(f, ok)...)
	}
}

// sonarrClient returns s on b as a arrwalk.SonarrClient, or a nil interface
// when Sonarr is disabled (so the walker skips it rather than calling a nil
// pointer).
func sonarrClient(s *sonarr.Client, b *callgate.Binding) arrwalk.SonarrClient {
	if s == nil {
		return nil
	}
	return arrwalk.FromSonarr(s, b)
}

// radarrClient returns r on b as a arrwalk.RadarrClient, or a nil interface
// when Radarr is disabled.
func radarrClient(r *radarr.Client, b *callgate.Binding) arrwalk.RadarrClient {
	if r == nil {
		return nil
	}
	return arrwalk.FromRadarr(r, b)
}

// checkStore reads the whole file after a full check.
func checkStore(ctx context.Context, db *store.Store) {
	if _, err := db.Check(ctx); err != nil && ctx.Err() == nil {
		slog.Warn("store check failed", "error", err)
	}
}

// writeAllowance is the longest one write takes, its wait for the one
// before it included.
const writeAllowance = 30 * time.Second

// backupHour is the hour of the nightly backup by the container's clock.
func backupHour() int { return 3 }

// careLease is the hourly care loop's health lease: an hour, then the
// longest gap between two beats in one hour's care, a write.
var careLease = health.Lease{Interval: time.Hour, Cycles: 1, Timeout: writeAllowance, Attempts: 1}

// runCare deletes what is kept long enough on each tick of c's care loop
// until ctx ends, beating that loop after the wake and after each write.
func runCare(ctx context.Context, c *composed) {
	lp := c.loops.care
	for {
		select {
		case <-ctx.Done():
			return
		case now := <-lp.C():
			lp.Beat()
			c.db.db.RunCare(ctx, now, lp.Beat)
		}
	}
}

// feedLease is the feed watch loop's health lease: a minute, then a read and
// a write.
var feedLease = health.Lease{Interval: time.Minute, Cycles: 1, Timeout: writeAllowance, Attempts: 3}

var opObserveFeed = store.Op{Name: "feed.observe"}

// runFeedWatch judges the feed at once and then on each tick of c's feed
// loop until ctx ends, so a state that ends with time alone ends within a
// minute. Settings that are owed are taken over first.
func runFeedWatch(ctx context.Context, c *composed) {
	lp := c.loops.feed
	for {
		c.takeOwed(ctx)
		lp.Beat()
		c.feedRound(ctx)
		lp.Beat()
		select {
		case <-ctx.Done():
			return
		case <-lp.C():
		case <-c.indexer.facts.News():
		}
	}
}

// feedNews is what a page shows that no write changes: each component's state,
// which the clock can turn, and what the feed's requests told.
type feedNews struct {
	used   map[uint64]time.Time
	health string
}

// feedRound judges the feed and tells the open pages what of feedNews is not as
// it was at the round before.
func (c *composed) feedRound(ctx context.Context) {
	if err := observeFeed(ctx, &c.schema, c.db.db, c.indexer.facts, c.clock.Now()); err != nil && ctx.Err() == nil {
		slog.Warn("the feed's health could not be stored; the next minute tries again", "error", err)
	}
	shown, err := c.reads.HealthShown(ctx)
	if err != nil {
		return // the store's own lines say why, and the next round looks again
	}
	now := feedNews{health: shown, used: c.indexer.facts.LastUses()}
	if now.health != c.told.health {
		c.open.moved(store.TopicHealth, nil)
	}
	if !maps.Equal(now.used, c.told.used) {
		c.open.moved(store.TopicFeedKeys, nil)
	}
	c.told = now
}

// observeFeed judges the indexer listener's and the credentials' components
// at now from the stored settings and feed keys and what the feed's requests
// told. The settings are read inside the write, so a save that unconfigured
// the indexer meanwhile is the one observed: with no scope on there is no
// feed, and what was noted of a refused key ends.
func observeFeed(ctx context.Context, s *storeSchema, db *store.Store, facts *indexer.Facts, now time.Time) error {
	return db.Write(ctx, opObserveFeed, func(tx *store.Tx) error {
		st, err := s.settings.Indexer.Get(tx.Read().SQL())
		part, err := settings.Valid(st, err)
		if err != nil {
			return err
		}
		if !part.Configured() {
			return s.health.ObserveFeedRefusals(tx, false, now)
		}
		noKey, err := s.feedKeys.NoneUsable(tx.Read())
		if err != nil {
			return err
		}
		refused := facts.RefusedLately(now)
		if oerr := s.health.ObserveFeedRefusals(tx, refused, now); oerr != nil {
			return oerr
		}
		filters, unread := settings.Valid(s.settings.Filters.Get(tx.Read().SQL())) // each check fails for one that is unread
		return s.health.ObserveIndexer(tx, healthstate.IndexerFacts{
			NoFeedKey: noKey, Refused: refused, Cut: facts.CutLately(now), Hint: halfSet(&part, st.Secrets, unread != nil || filters.AnimeBytes),
		}, now)
	})
}

// halfSet is the first thing the indexer's section says by half.
func halfSet(ix *settings.Indexer, secrets map[string]libsettings.SecretState, animeBytes bool) string {
	switch {
	case secrets["prowlarr_key"] == libsettings.NotSet:
		return healthstate.HintNoProwlarrKey
	case ix.ABTorznabURL == "" && secrets["ab_passkey"] == libsettings.Usable:
		return healthstate.HintPasskeyUnused
	case ix.ABTorznabURL != "" && !animeBytes:
		return healthstate.HintAnimeBytesOff
	}
	return ""
}

// feedReads is each class's last read of the feed as the metrics serve it.
func feedReads(facts *indexer.Facts) map[string]time.Time {
	out := map[string]time.Time{}
	for class, at := range facts.LastReads() {
		out[string(class)] = at
	}
	return out
}

// gatedComponents names the gate each upstream component's calls go
// through.
var gatedComponents = map[string]string{
	healthstate.ComponentID(healthstate.KindArr, string(wire.ArrSonarr)):      gates.Sonarr,
	healthstate.ComponentID(healthstate.KindArrWatch, string(wire.ArrSonarr)): gates.Sonarr,
	healthstate.ComponentID(healthstate.KindArr, string(wire.ArrRadarr)):      gates.Radarr,
	healthstate.ComponentID(healthstate.KindArrWatch, string(wire.ArrRadarr)): gates.Radarr,
	healthstate.ComponentID(healthstate.KindProwlarr, feedscope.Nyaa):         gates.ProwlarrNyaa,
	healthstate.ComponentID(healthstate.KindProwlarr, feedscope.AB):           gates.ProwlarrAB,
	healthstate.ComponentID(healthstate.KindSeaDex, ""):                       gates.SeaDex,
	healthstate.ComponentID(healthstate.KindAniList, ""):                      gates.AniList,
	healthstate.ComponentID(healthstate.KindMapping, ""):                      gates.GitHub,
}

// keyGate is a gate an outbound key is bound on, the component it shows on,
// and the Prowlarr scope it serves ("" for an arr's).
type keyGate struct{ gate, component, scope string }

// keyGates are the gates each outbound key is bound on, each with its
// connection's component. The Prowlarr key is bound on both scopes' gates,
// and its verdict is the worse of the two the live Indexer configuration
// turns on (gateReader.on).
var keyGates = map[settings.SecretName][]keyGate{
	settings.SecretSonarrAPIKey: {{gates.Sonarr, healthstate.ComponentID(healthstate.KindArr, string(wire.ArrSonarr)), ""}},
	settings.SecretRadarrAPIKey: {{gates.Radarr, healthstate.ComponentID(healthstate.KindArr, string(wire.ArrRadarr)), ""}},
	settings.SecretProwlarrKey: {
		{gates.ProwlarrNyaa, healthstate.ComponentID(healthstate.KindProwlarr, feedscope.Nyaa), feedscope.Nyaa},
		{gates.ProwlarrAB, healthstate.ComponentID(healthstate.KindProwlarr, feedscope.AB), feedscope.AB},
	},
}

// gateReader reads the gates' states for /api/health and the settings
// answers, and the keys they turned off for /metrics.
type gateReader struct {
	gates *gates.Gates
	// bound is the key each arr's gate sends now (fetchConfig.key).
	bound func(settings.SecretName) masked.Secret
	// idle reports a key of an arr that is turned off (fetchConfig.idle).
	idle func(settings.SecretName) bool
	// live is the Indexer configuration now (fetchConfig.upstream).
	live func() *indexer.UpstreamConfig
}

// states is every gated component's gate state, every bound key's verdict and
// every connection whose URL its gate refused, read from the gates' memory
// alone.
func (gr *gateReader) states() *healthstate.GateReads {
	cfg := gr.live()
	return gr.statesOf(gr.boundKeys(cfg), cfg)
}

// on are the gates name's key is sent through under cfg: every gate keyGates
// names but a Prowlarr scope's that cfg turns off, whose answers no longer
// judge the key.
func on(name settings.SecretName, cfg *indexer.UpstreamConfig) []keyGate {
	var out []keyGate
	for _, kg := range keyGates[name] {
		if kg.scope == "" || cfg.Enabled(kg.scope) {
			out = append(out, kg)
		}
	}
	return out
}

// boundKeys is each outbound key bound now and sent through a gate under
// cfg, read once for one answer. The Prowlarr key is cfg's own, so the key
// and the scopes that judge it come from one configuration.
func (gr *gateReader) boundKeys(cfg *indexer.UpstreamConfig) map[settings.SecretName]masked.Secret {
	out := make(map[settings.SecretName]masked.Secret, len(keyGates))
	for name := range keyGates {
		key := gr.bound(name)
		if name == settings.SecretProwlarrKey {
			key = masked.NewSecret(cfg.ProwlarrAPIKey)
		}
		if !key.IsZero() && len(on(name, cfg)) > 0 {
			out[name] = key
		}
	}
	return out
}

// statesOf is states over keys under cfg.
func (gr *gateReader) statesOf(keys map[settings.SecretName]masked.Secret, cfg *indexer.UpstreamConfig) *healthstate.GateReads {
	out := &healthstate.GateReads{Gates: make(map[string]callgate.State, len(gatedComponents)), Keys: map[string]healthstate.KeyRead{}}
	for id, name := range gatedComponents {
		out.Gates[id] = gr.gates.State(name)
	}
	for name := range keys {
		k := keyRead(on(name, cfg), out.Gates)
		k.Idle = gr.idle(name)
		out.Keys[string(name)] = k
	}
	for _, refused := range gr.gates.Refused() {
		out.Refused = append(out.Refused, refusedComponents(refused)...)
	}
	return out
}

// keyRead is the verdict of a key bound on the gates on, the worst of their
// states, named by the first gate that holds it.
func keyRead(on []keyGate, states map[string]callgate.State) healthstate.KeyRead {
	var k healthstate.KeyRead
	for i, kg := range on {
		s := states[kg.component]
		if c := keyCode(s.Code); i == 0 || keyRank(c) > keyRank(k.Code) {
			k = healthstate.KeyRead{Code: c, Upstream: kg.component, Disable: s.Disable, Status: s.Status}
			if c == callgate.StateCredentialWait {
				k.Until = s.Until
			}
		}
	}
	return k
}

// refusedComponents are the connections served by the gate whose URL
// callgate refused.
func refusedComponents(gate string) []string {
	var out []string
	for _, on := range keyGates {
		for _, kg := range on {
			if kg.gate == gate {
				out = append(out, kg.component)
			}
		}
	}
	return out
}

// read is states with the time each key turned off was turned off, from its
// gate's stored record; a record it cannot read leaves the time out.
func (gr *gateReader) read(ctx context.Context) *healthstate.GateReads {
	cfg := gr.live()
	keys := gr.boundKeys(cfg)
	out := gr.statesOf(keys, cfg)
	for name, k := range out.Keys {
		if k.Code != callgate.StateCredentialDisabled {
			continue
		}
		gate := gatedComponents[k.Upstream]
		at, err := gr.gates.DisabledAt(ctx, gate, keys[settings.SecretName(name)])
		if err != nil {
			slog.WarnContext(ctx, "gate disable record unread", "gate", gate, "err", err)
			continue
		}
		k.At = at
		out.Keys[name] = k
	}
	return out
}

// keysOff names the keys a gate has turned off.
func (gr *gateReader) keysOff() []string { return gr.states().KeysOff() }

// keyCode is the key's own verdict in a gate's state code: turned off,
// waiting, or "" for accepted.
func keyCode(c callgate.StateCode) callgate.StateCode {
	if c == callgate.StateCredentialDisabled || c == callgate.StateCredentialWait {
		return c
	}
	return ""
}

// keyRank orders key verdicts from accepted to turned off.
func keyRank(c callgate.StateCode) int {
	switch c {
	case callgate.StateCredentialDisabled:
		return 2
	case callgate.StateCredentialWait:
		return 1
	default:
		return 0
	}
}

// waitQuiet waits until c.quietUntil, and reports whether ctx still lives.
func (c *composed) waitQuiet(ctx context.Context) bool {
	wait := c.quietUntil.Sub(c.clock.Now())
	if wait <= 0 {
		return ctx.Err() == nil
	}
	slog.Warn("the last two full checks were cut short by the end of seadex-scout; the next one waits, and anybody can start one before",
		"until", c.quietUntil)
	t := time.NewTimer(wait)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-t.C:
		return true
	}
}

// runTimer waits out quietUntil and then submits the timer's passes until ctx ends, first
// the start's. When somebody ran a full check meanwhile, the start's own is not needed.
func (c *composed) runTimer(ctx context.Context, first passes.Kind) {
	before := c.ex.LastFullFinished()
	if !c.waitQuiet(ctx) {
		return
	}
	passes.RunTimer(ctx, c.cadence, c.ex, c.fullDue, func() passes.Kind {
		if first == passes.KindFull && c.ex.LastFullFinished().After(before) {
			return passes.KindQuick
		}
		return first
	})
}

// fullDue reports whether the timer's next pass is a full check: a day has
// passed since the last one, less after one that failed (passes.FullCheckDue), or a save
// owes one.
func (c *composed) fullDue(now time.Time) bool {
	last := c.ex.LastFullFinished()
	return passes.FullCheckDue(last, now, c.ex.FailedFulls()) || c.fetch.fullCheckOwed(last)
}

// backAsks is how often askWhenBack asked for one arr since its library was last read,
// and when it last did.
type backAsks struct {
	at time.Time
	n  int
}

// maxBackAsks bounds backAsks.n: each full check fetches all of SeaDex, and an arr whose
// list always fails while its queue answers now and then would ask for one all day
// (scout's reconcileRetryLatch).
const maxBackAsks = 4

// askWhenBack asks for a full check once an arr answers again whose library the last one
// could not read, for one arr at most every passes.MinInterval, however often it comes
// and goes, and at most maxBackAsks times until its library was read. began is when the
// watch's round just over began.
func (c *composed) askWhenBack(ctx context.Context, began time.Time, asked map[string]backAsks) {
	back, unread, err := c.arrsBack(ctx, began)
	if err != nil {
		if ctx.Err() == nil {
			slog.Warn("could not tell whether a full check is due early", "error", err)
		}
		return
	}
	for arr, a := range asked {
		if !slices.Contains(unread, arr) {
			asked[arr] = backAsks{at: a.at}
		}
	}
	now := c.clock.Now()
	if now.Before(c.quietUntil) {
		return
	}
	back = slices.DeleteFunc(back, func(arr string) bool {
		return now.Sub(asked[arr].at) < passes.MinInterval || asked[arr].n >= maxBackAsks
	})
	if w := c.ex.Work(); len(back) == 0 || w.Running != nil || len(w.Queued) > 0 {
		return
	}
	if _, err := c.ex.Submit(passes.Request{Kind: passes.KindFull, Source: passes.SourceTimer}); err != nil {
		slog.Warn("could not queue a full check for an arr that answers again", "reason", err)
		return
	}
	for _, arr := range back {
		asked[arr] = backAsks{at: now, n: asked[arr].n + 1}
	}
}

// arrsBack are, of the arrs whose library read failed in the last full check (unread),
// those that the arr watch hears now: it heard one come back since that check began, or
// that read was the first to fail and the round that began at began hears the arr. So a
// library that cannot be read while its arr answers is read once more and then waits for
// the daily check.
func (c *composed) arrsBack(ctx context.Context, began time.Time) (back, unread []string, err error) {
	err = c.db.db.View(ctx, func(r *store.ReadTx) error {
		back, unread = nil, nil
		fulls, rerr := c.schema.runs.LastFulls(r)
		if rerr != nil || len(fulls) == 0 {
			return rerr
		}
		last := &fulls[0]
		unread = unreadArrs(last)
		for _, arr := range unread {
			f, known, rerr := c.schema.health.ArrWatchFacts(r, arr)
			if rerr != nil {
				return rerr
			}
			first := len(fulls) == 1 || !slices.Contains(unreadArrs(&fulls[1]), arr)
			if known && f.Failure == nil && (f.AnswersSince.After(last.Started) || first && began.After(last.At)) {
				back = append(back, arr)
			}
		}
		return nil
	})
	return back, unread, err
}

// unreadArrs are the arrs whose library the full check rec failed to read.
func unreadArrs(rec *passes.Record) []string {
	var out []string
	for i := range rec.Skipped {
		if s := &rec.Skipped[i]; s.Reason == string(scout.SkipWalkFailed) {
			out = append(out, s.Arr)
		}
	}
	return out
}

// runWatch runs c's arr watch on its loop's 60-second beat tick over the
// arrs the fetch configuration holds until ctx ends.
func runWatch(ctx context.Context, c *composed) {
	c.watch.Run(ctx, watchLoop(c, c.loops.watch.C()))
}

// watchLoop is c's arr watch loop on ticks, beating c's watch loop.
func watchLoop(c *composed, ticks <-chan time.Time) arrwatch.Loop {
	asked := map[string]backAsks{}
	return arrwatch.Loop{
		Ticks: ticks, Beat: c.loops.watch.Beat, Targets: c.fetch.watched,
		After: func(ctx context.Context, began time.Time) { c.askWhenBack(ctx, began, asked) },
	}
}

// holdLogInterval is how often the hold state repeats its ERROR line.
const holdLogInterval = 10 * time.Minute

// openOrHold opens d's store. An *OpenError is answered with the hold state:
// its class is set on d.marks and the error, which keeps the file's lock, is
// returned with a nil error. Any other error is the daemon's exit: another process
// has the store, or nobody mounted the data folder, which would hold for nothing.
func openOrHold(ctx context.Context, d *composeDeps) (openedStore, *store.OpenError, error) {
	opts := d.open
	opts.Now = d.clock.Now
	// Lstat: a link to a disk that is not there is a key file too.
	if _, err := os.Lstat(d.keyPath); !errors.Is(err, fs.ErrNotExist) {
		opts.RanBefore = true
	}
	db, err := openStore(ctx, &d.schema, d.dir, opts)
	if err == nil {
		return db, nil, nil
	}
	if oerr, ok := errors.AsType[*store.OpenError](err); ok {
		d.marks.SetStoreUnavailable(healthmark.OpenClass(oerr.Reason))
		return openedStore{}, oerr, nil
	}
	return openedStore{}, nil, err
}

// holdReach opens how people reach the app in the hold state for oerr, over
// the key file as it is: none is made while the store cannot say whether it
// keeps something sealed. A first setup asks everybody for the code.
func holdReach(ctx context.Context, d *composeDeps, oerr *store.OpenError) (*reach, *sealed.KeyFile, error) {
	kctx, cancel := context.WithTimeout(ctx, cmp.Or(d.keyWait, keyFileWait))
	defer cancel()
	kf, kerr := sealed.OpenKeyFile(kctx, d.keyPath)
	people, perr := oerr.People()
	re, err := openReach(ctx, d, &reachInputs{
		db: people, err: errors.Join(kerr, perr), keys: kf.Sealer(), copy: func(context.Context) bool { return true },
	})
	return re, kf, err
}

// holdServer is the listeners in the hold state for oerr.
func holdServer(d *composeDeps, oerr *store.OpenError, re *reach, keys *sealed.Sealer) (*server.Server, error) {
	cfg := listenerConfig(d, re, keys)
	cfg.Hold = oerr.Reason
	cfg.Deps.Metrics = obs.NewHold(d.open.Build).Handler()
	return server.New(&cfg)
}

// serveHold holds the daemon until ctx ends: no passes and no store
// writes, the health reason standing, and one ERROR line at start and every
// holdLogInterval naming the newest backup this build can take back.
func serveHold(ctx context.Context, d *composeDeps, oerr *store.OpenError) {
	d.marks.Ready()
	logHold := func() {
		slog.Error("the store cannot be opened; stop the container, then run `docker compose run --rm seadex-scout store restore <backup>` "+
			"or `docker compose run --rm seadex-scout store reset seadex-scout` and start it again",
			"reason", string(oerr.Reason), "error", oerr.Err, "newest_backup", newestBackup(ctx, d))
	}
	logHold()
	t := time.NewTicker(holdLogInterval)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			logHold()
		}
	}
}

// newestBackup is the name of the newest backup of the app's own file this
// build can take back, not that of the people's,
// "none" for none and "unreadable" when the backups cannot be listed.
func newestBackup(ctx context.Context, d *composeDeps) string {
	b, err := backup.New(store.BackupConfig(d.dir, &d.open))
	var f backup.Folder
	if err == nil {
		f, err = b.List(ctx)
	}
	if err != nil {
		slog.Error("the backups cannot be listed", "dir", f.Dir, "error", err)
		return "unreadable"
	}
	for i := range f.Backups {
		if f.Backups[i].Fits == "" && f.Backups[i].File == store.FileName {
			return f.Backups[i].Name
		}
	}
	return "none"
}
