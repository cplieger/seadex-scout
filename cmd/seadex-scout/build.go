package main

import (
	"cmp"
	"context"
	"errors"
	"log/slog"
	"maps"
	"net/http"
	"net/netip"
	"os"
	"path/filepath"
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
	"github.com/cplieger/go/core/slogx"
	"github.com/cplieger/go/health/v2"
	"github.com/cplieger/go/httpclient/v2"
	"github.com/cplieger/go/sqlitestore"
	libsettings "github.com/cplieger/go/sqlitestore/settings"
	"github.com/cplieger/go/storewire/backupapi"
	"github.com/cplieger/go/storewire/settingsapi"
	"github.com/cplieger/seadex-scout/internal/activity"
	"github.com/cplieger/seadex-scout/internal/alerting"
	"github.com/cplieger/seadex-scout/internal/anilist"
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
	inputs *inputs.Tables
	feed   *indexer.Tables
	view   *view.Tables
	triage *triage.Tables
	runs   *passes.Tables
	health *healthstate.Tables
	grabs  *grablog.Log
	// settings, signIn, overrides and feedKeys are what the owner edits.
	settings  *settings.Sections
	signIn    *signin.Settings
	overrides *overrides.Tables
	feedKeys  *feedkeys.Tables
	alerts    *alerting.Tables
	// arrText is the one rule arr-written text is stored through, bound to
	// the held secrets once the store is open.
	arrText *arrTextRule
}

// newStoreSchema builds each slice's tables. The runs stamp their times from
// now, which in the daemon is its clock's Now (daemonDeps).
func newStoreSchema(now func() time.Time) storeSchema {
	s := storeSchema{
		inputs: &inputs.Tables{}, feed: &indexer.Tables{}, view: &view.Tables{}, settings: settings.New(nil), signIn: signin.NewSettings(),
		overrides: &overrides.Tables{}, feedKeys: &feedkeys.Tables{}, arrText: &arrTextRule{},
	}
	s.triage = triage.New(s.view)
	s.runs = passes.New(now, s.arrText.redact)
	s.health = healthstate.New(s.arrText.redact)
	s.grabs = grablog.New()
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

// startTransaction lets the settings say what the app may delete by them before anybody has
// confirmed them, and closes the runs the previous process left open.
func startTransaction(ctx context.Context, st *store.Store, s *storeSchema, c *copies) error {
	set, err := wirespec.SettingsSet(&wirespec.SettingsBehind{Sections: s.settings, Backups: c.calls})
	if err != nil {
		return err
	}
	var old bool
	if err := st.View(ctx, func(r *store.ReadTx) (err error) {
		if old, err = s.runs.Any(r); err != nil || !st.CutOff() {
			return err
		}
		return s.tellCutOff(r) // before the start forgets it
	}); err != nil {
		return err
	}
	old = old || c.older(ctx, st)
	return st.Start(store.WithActor(ctx, store.ActorScout), func(tx *store.Tx) error {
		sctx, sq := tx.Read().SQL()
		return set.Begin(sctx, sq, old)
	}, s.runs.CloseInterrupted)
}

// tellCutOff writes that the last run ended though nobody had stopped it, with the check that
// it was at.
func (s *storeSchema) tellCutOff(r *store.ReadTx) error {
	args := []any{"detail", "the last run ended though nobody had stopped it: its container had too little memory, it was killed, the power went, or its own last lines say why"}
	check, found, err := s.runs.LeftOpen(r)
	if found {
		args = append(args, "check", check.Kind, "check_started_at", check.Started)
	}
	slog.Warn("app.last_run.cut_off", args...)
	return err
}

// buildVersion is the version that the build of the image stamps with -X.
var buildVersion string

// buildName is this version: what the finished image says, else what is built in.
// The animap refusal record compares it, so each release retries a tag an earlier one refused.
func buildName() string {
	return cmp.Or(os.Getenv("BUILD_VERSION"), buildVersion, "dev")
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
	// form is the log's as well.
	form *slogx.FormatVar
	// again begins to end the process, which then starts again, and end is how, nil for a
	// process that nobody ends.
	again func()
	end   *ending
	// dir is the folder everything the daemon keeps lies in.
	dir string
	// backupPlace is the folder below which people choose one for the backups; "" is
	// backupPlace.
	backupPlace string
	// keyPath is the key file's path.
	keyPath  string
	listen   listenEnv
	open     store.Options
	upstream upstreams
	// held is what this process has told while its store could not be opened, nil where it opened
	// at once.
	held *health.ConditionLog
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
		form:    logForm,
		listen:  readListenEnv(),
		schema:  newStoreSchema(clock.Now),
		dir:     dir,
		again:   func() {},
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
// owns indexer.cleanup) and runs ex, which runs pass at cadence.
type composed struct {
	// started is when this process was composed.
	started time.Time
	// rounds is when the last round of the watch of each arr that is over began, by its name.
	rounds sync.Map
	clock  passes.Clock
	ex     *passes.Executor
	scout  *scout.Scout
	// server builds what the ports serve, once.
	server  func() (*server.Server, error)
	reads   *server.Reads
	pass    passes.RunFunc
	cleanup func()
	// metrics is /metrics' registry, which the store's writes, the
	// executor's finishes and the problem loop move.
	metrics *obs.Metrics
	fetch   *fetchConfig
	cadence *passes.CadenceSource
	watch   *arrwatch.Watch
	schema  storeSchema
	db      openedStore
	copies  *copies
	indexer builtIndexer
	// entryLocks is per AniList id, for the override save and the entry re-check. Two sets
	// over the same ids would let two holders of one id's lock run at once.
	entryLocks *keylock.Set[int]
	// reach is how people and programs reach the app.
	reach *reach
	// checks are /healthz's.
	checks []health.Check
	// conditions tells the log what has begun, changed or ended (tell), and news that it is
	// time to look (wake).
	conditions *health.ConditionLog
	news       chan struct{}
	// toldOpen is when tell told each open finding last.
	toldOpen time.Time
	// keyFile is the key file every sealed value opens under; the caller
	// closes it with closeKeyFile after db.
	keyFile *sealed.KeyFile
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
	form   *slogx.FormatVar
	loops  workLoops
	// open tells the open pages, and told is what feedRound told them last.
	open *pages
	told feedNews
}

// workLoops are the daemon's work loops on /healthz.
type workLoops struct {
	passes, care, feed *health.Loop
	// watch are those of the arr watch, by arr.
	watch map[string]*health.Loop
}

// addWorkLoops registers the daemon's work loops on marks.
func addWorkLoops(marks *healthmark.Status) (workLoops, error) {
	w := workLoops{watch: map[string]*health.Loop{}}
	var err error
	add := func(lp **health.Loop, id healthmark.LoopID, lease health.Lease) {
		if err == nil {
			*lp, err = marks.Loop(id, lease)
		}
	}
	add(&w.passes, healthmark.LoopPasses, passes.BeatLease)
	for arr, id := range map[string]healthmark.LoopID{library.ArrSonarr: healthmark.LoopSonarr, library.ArrRadarr: healthmark.LoopRadarr} {
		var lp *health.Loop
		add(&lp, id, arrwatch.Lease)
		w.watch[arr] = lp
	}
	add(&w.care, healthmark.LoopStoreCare, careLease)
	add(&w.feed, healthmark.LoopFeed, feedLease)
	return w, err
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
	o.Settings, o.SignIn = d.schema.settings, d.schema.signIn
	o.OnSaved = open.moved
	o.OnFactsChanged = open.on(wirespec.ListStoreHealth)
	return o
}

// errUnknownCommit is run's cause and error once a store commit's outcome
// was unknown: main exits 1 after the drain, and the restart reopens the file.
var errUnknownCommit = errors.New("a store commit's outcome is unknown")

// stopOnUnknownCommit sets d's store to end the daemon through end with
// errUnknownCommit at the first unknown commit, which happened reports. A
// commit during a stop comes after ctx has its cause.
func stopOnUnknownCommit(d *composeDeps, end func(cause error)) (happened *atomic.Bool) {
	happened = &atomic.Bool{}
	d.open.OnUnknown = func() {
		happened.Store(true)
		end(errUnknownCommit)
	}
	return happened
}

// keyOf is settleKeys at the key file of d, for the end of the process to wait for it.
func (d *composeDeps) keyOf(ctx context.Context, set *sqlitestore.Set, kf *sealed.KeyFile, openErr error) *keyFile {
	k := settleKeys(ctx, set, d.keyPath, kf, openErr, d.clock.Now)
	if d.end != nil {
		d.end.key.Store(k)
	}
	return k
}

// compose runs the start steps: the key file, the store open or its hold
// state, the start transaction, the seed, the settings read, the work loops,
// the feed, the scout, the pass executor and the saves' hooks.
// An open that fails answers its *store.OpenError with nothing left open but
// the file's lock, which the error keeps. On success the caller calls cleanup, which
// releases the upstream clients, then closes db, then closeKeyFile(keyFile)
// last.
func compose(ctx context.Context, d *composeDeps) (*composed, *store.OpenError, error) {
	metrics := obs.New(d.open.Build)
	if err := metrics.CountErrors(errorsLogged); err != nil {
		return nil, nil, err
	}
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
	key := d.keyOf(ctx, db.db.Files().Set(), kf, kerr)
	if in, err := filepath.Rel(d.dir, d.keyPath); err == nil && filepath.IsLocal(in) {
		key.withData = db.db.Gone
	}
	if err = d.runSeed(ctx, db.db); err != nil {
		_ = db.Close()
		return nil, nil, err
	}
	inForce, owed := atStart(ctx, db.db, d.schema.settings)
	level := cmp.Or(d.level, new(slog.LevelVar))
	form := cmp.Or(d.form, new(slogx.FormatVar))
	level.Set(inForce.log.Slog())
	form.Set(inForce.log.Form())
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
	fetch := newFetchConfig(ctx, &parts, inForce.secrets, d.clock.Now, gs, prowlarr, calls)
	ups := indexer.Upstreams{Live: fetch.upstream, Calls: calls, Redact: secrets.text}
	var re *reach // opened below, before a port serves
	bi := buildIndexer(&db, &d.schema, &ups, prowlarr, d.clock.Now, func() []netip.Prefix { return re.trusted.Live() })
	b := buildScout(ctx, d, db, bi.feed, &parts, gs, al, fetch, &ups, prowlarr)
	cadence := fetch.cadence
	c := &composed{
		conditions: cmp.Or(d.held, newConditionLog()),
		news:       make(chan struct{}, 1),
		inForce:    inForce,
		owed:       owed,
		level:      level,
		form:       form,
		started:    d.clock.Now(),
		clock:      d.clock,
		db:         db,
		copies:     db.copies,
		scout:      b.scout,
		pass:       runPass(b.scout.Run),
		cleanup:    b.cleanup,
		metrics:    metrics,
		fetch:      fetch,
		cadence:    cadence,
		schema:     d.schema,
		indexer:    bi,
		open:       open,
		entryLocks: keylock.New(cmp.Compare[int]),
		keyFile:    kf,
		loops:      loops,
		secrets:    secrets,
	}
	if d.wrapPass != nil {
		c.pass = d.wrapPass(c.pass)
	}
	// Built before the reads, so every read the listener serves has the
	// executor's deadline.
	var anew []passes.Option
	if d.held != nil {
		anew = append(anew, passes.CountAnew())
	}
	ex := newPassExecutor(c, cadence, open.on(wirespec.ListRunProgress), anew...)
	c.ex = ex
	d.schema.health.GoBy(func(f *healthstate.ScoutFacts) {
		f.Deadline, f.LastCompletedFull = ex.Due(f.Deadline, cadence), ex.FullSince(f.LastCompletedFull)
	})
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
		Back: c.wake,
	}, d.clock.Now)
	deadline := func(l *passes.Latest) time.Time { return ex.DeadlineAt(l, cadence) }
	gr := &gateReader{gates: gs, bound: fetch.key, idle: fetch.idle, live: fetch.upstream, seenOff: map[string]time.Time{}, now: d.clock.Now}
	reads := newReads(&d.schema, db.db, &readSources{
		feed: bi.feed, requests: bi.facts, held: secrets, deadline: deadline, work: ex.Work, gates: gr.read, now: d.clock.Now, build: d.open.Build,
	})
	reads.NextFull = func(r *store.ReadTx) (passes.Next, error) {
		_, scheduled := cadence.Load().Interval()
		return c.nextFull(r, scheduled)
	}
	reads.History = func(ctx context.Context, arr string, item int) ([]grablog.Download, error) {
		return c.watch.ItemHistory(ctx, fetch.watched(), arr, item)
	}
	reads.Zone = c.copies.zone.Load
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
		db: people, err: perr, key: key, copy: c.copies.calls.Found, lost: db.db.PeopleLostAt,
	}); err != nil {
		return fail(err)
	}
	c.copies.begin(ctx, re, inForce.general.TimeZone)
	db.db.Retain("runs", passes.Prune(oldChecks(d.schema.settings, c.copies.allStay)))
	c.reach, reads.Access, tables.Access, tables.PublicURL = re, re.conditions, re.conditions, re.openedAt
	c.checks = checksOf(d.marks, c.conditions)
	c.cleanup = func() {
		if cerr := c.reach.close(); cerr != nil {
			slog.Error("app.sign_in.stop_failed", "detail", "the sign-in did not stop cleanly", "error", cerr)
		}
		b.cleanup()
	}
	c.reads = reads
	c.server = sync.OnceValues(func() (*server.Server, error) {
		return buildServer(d, &bi, &listenerParts{
			open: open, reads: reads, metrics: metrics, reach: c.reach,
			passes: ex, entries: c.entryLocks, ignores: c, settings: c, file: db.db.File, keyRW: c, overrides: c, backups: c.copies.calls,
			verify:     entryVerifier{scout: b.scout, state: db.state},
			preview:    overridePreviewer{scout: b.scout, state: db.state},
			dismissals: d.schema.triage.Commands(db.db, d.clock.Now),
			conn:       fetch,
			health:     c.checks,
		})
	})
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
	return errors.Join(
		m.Register(s.alerts.Collector(db, now)),
		m.Register(sqlitestore.Metrics(db.Files().Set)), m.Register(db.Files().Backups.Metrics()),
	)
}

// openedStore is the daemon's open store, the scout's state over it and its backups.
type openedStore struct {
	db     *store.Store
	state  *scout.StoreState
	copies *copies
}

// Close closes the store.
func (o *openedStore) Close() error { return o.db.Close() }

// openStore brings back what somebody asked for, opens the store of d and runs the start
// transaction, whose failure is logged and does not stop the daemon. The
// caller closes what it answers.
func openStore(ctx context.Context, d *composeDeps) (openedStore, error) {
	s := &d.schema
	c, err := openCopies(d)
	if err != nil {
		return openedStore{}, err
	}
	c.carryOut(ctx)
	db, err := c.files.Open(ctx)
	if err != nil {
		return openedStore{}, err
	}
	if err := startTransaction(ctx, db, s, c); err != nil {
		slog.Warn("store.start.failed", "detail", "until the next start no finished check and no backup is deleted, and what the last one left open stays open", "error", err)
	} else {
		c.begun = true
	}
	state := scout.NewStoreState(db, scout.StoreTables{
		Inputs: s.inputs, View: s.view, Health: s.health, Runs: s.runs, Triage: s.triage,
		Settings: s.settings, Overrides: s.overrides, Alerts: alertLedger(s.alerts),
	})
	s.triage.Bind(triage.Hooks{Gate: dismissalGate(s.alerts, state)})
	return openedStore{db: db, state: state, copies: c}, nil
}

// oldChecks answers from when to when the finished checks ended that are too old, by the
// settings of s as the deletion itself finds them: none while nobody has confirmed them, and
// for a day after a save of fewer days none from before it. While allStay none goes: nobody can
// sign in to change that number, or the start could not look whether somebody has confirmed it.
func oldChecks(s *settings.Sections, allStay func() bool) store.Expired {
	return func(r *store.ReadTx, now time.Time) (from, to time.Time, err error) {
		if allStay() {
			return from, to, nil
		}
		ctx, sq := r.SQL()
		may, err := settingsapi.Confirmed(ctx, sq, settingsapi.Deletes)
		if err != nil || !may {
			return from, to, err
		}
		if from, err = settingsapi.SparedBefore(ctx, sq, settings.SectionChecks); err != nil {
			return from, to, err
		}
		checks, err := s.Checks.Get(ctx, sq, "keep_days")
		return from, now.Add(-checks.Kept()), err
	}
}

// nextFull is when the next full check comes by itself, as passes.NextFull tells it from the
// stored checks and from what answered since the last of them.
func (c *composed) nextFull(r *store.ReadTx, repeats bool) (passes.Next, error) {
	f, err := c.fullFacts(r)
	return passes.NextFull(&f, repeats), err
}

func (c *composed) fullFacts(r *store.ReadTx) (passes.Facts, error) {
	f := passes.Facts{Heard: map[string]time.Time{}, Round: map[string]time.Time{}, Saved: c.fetch.fullAskedAt()}
	for _, arr := range []string{library.ArrSonarr, library.ArrRadarr} {
		facts, known, err := c.schema.health.ArrWatchFacts(r, arr)
		if err != nil {
			return f, err
		}
		if known && !facts.Away {
			f.Heard[arr] = facts.AnswersSince
		}
		if began, is := c.rounds.Load(arr); is {
			f.Round[arr], _ = began.(time.Time)
		}
	}
	fetched, err := c.schema.inputs.CatalogueFetchedAt(r)
	if err != nil {
		return f, err
	}
	f.NoCatalogue = fetched.IsZero()
	if f.Fulls, err = c.schema.runs.Fulls(r); err != nil || len(f.Fulls) == 0 {
		return f, err
	}
	f.SeaDexAnswered, err = c.schema.runs.SeaDexAnswered(r, f.Fulls[0].At)
	return f, err
}

// fullDue reports whether a full check is due now, and whether it is one for what the last
// could not read, which it never is with repeats false. A check that was asked for is a full
// one as soon as a save owes one.
func (c *composed) fullDue(repeats, asked bool) (due, repeat bool) {
	var next passes.Next
	if err := c.db.db.View(context.Background(), func(r *store.ReadTx) (err error) {
		next, err = c.nextFull(r, repeats)
		return err
	}); err != nil {
		slog.Warn("scan.schedule.unread", "detail", "could not tell whether a full check is due", "error", err)
		return false, false
	}
	return asked && next.Owed || !c.clock.Now().Before(next.At), next.Repeat
}

// firstPass is the first pass after this start, which build makes. The scout goes on with the
// stored library when a full check compared it in the last day, whatever this pass comes to: a
// full check can still be overtaken or cancelled, and the quick checks go on after it.
func (c *composed) firstPass(ctx context.Context, build string) passes.Request {
	now, first := c.clock.Now(), passes.Request{Kind: passes.KindFull, Source: passes.SourceTimer}
	err := c.db.db.View(ctx, func(r *store.ReadTx) error {
		f, err := c.fullFacts(r)
		if err != nil {
			return err
		}
		m, err := c.schema.view.Meta(r)
		if err != nil {
			return err
		}
		if i := slices.IndexFunc(f.Fulls, func(r passes.Record) bool { return r.Compared }); !f.NoCatalogue && i >= 0 && now.Sub(f.Fulls[i].At) < passes.FullCheckInterval {
			c.scout.Resume()
		}
		if first = passes.FirstPass(&f, now, m.Build != "" && m.Build != build); first.Kind == passes.KindFull {
			return nil
		}
		slog.Warn("scan.full_check.postponed", "detail", "the end of seadex-scout cut the last full checks short; the next one waits, and anybody can start one before", "until", passes.NextFull(&f, true).At)
		return nil
	})
	if err != nil {
		slog.Warn("scan.start_facts.unread", "detail", "the store's start facts are unreadable; seadex-scout begins with a full check", "error", err)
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
		slog.Warn("scan.schedule.unsaved", "detail", "the next finished pass stores it", "error", err)
	}
}

// newPassExecutor is the executor that runs c's passes on c's clock, whose
// every stored finish observes the scout component on cadence, which calls
// progress on each change of its queue or running pass, and which beats c's
// passes loop.
func newPassExecutor(c *composed, cadence *passes.CadenceSource, progress func(), more ...passes.Option) *passes.Executor {
	var ex *passes.Executor
	publish := func() { c.metrics.SetScanDeadline(ex.Deadline(cadence)) }
	beat := func() {
		c.loops.passes.Beat()
		publish()
	}
	ex = passes.NewExecutor(c.pass, c.db.db, c.schema.runs, append([]passes.Option{
		passes.WithClock(c.clock), passes.WithProgress(progress), passes.WithBeat(beat), passes.WithHold(publish),
		passes.WithFullDue(func() (due, repeat bool) { return c.fullDue(true, true) }),
	}, more...)...)
	observe := observeFinish(c.schema.health, c.scout, c.db.state, ex, cadence, c.metrics, c.started)
	ex.OnFinish(func(tx *store.Tx, l *passes.Latest, f *passes.Finish) error {
		tx.AfterCommit(c.wake)
		return observe(tx, l, f)
	})
	return ex
}

// wake wakes the loop that tells the log what is wrong: a check has ended, which has the most
// news, or an arr answers again.
func (c *composed) wake() {
	select {
	case c.news <- struct{}{}:
	default:
	}
}

// observeFinish is the executor's finish hook: the scout component from the
// finish and the last runs it leaves, with the executor's deadline on
// cadence, and SeaDex's stored facts with the quick check's latches as sc
// holds them. A skipped or cancelled request did no work and observes
// nothing. A check that saved no judgement gets what there is to do for its line
// here. Once the finish commits, m's clocks follow the last runs it left.
func observeFinish(h *healthstate.Tables, sc *scout.Scout, st *scout.StoreState, ex *passes.Executor, cadence *passes.CadenceSource, m *obs.Metrics, started time.Time) passes.FinishHook {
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
		if f.Standing == nil && f.Result != passes.ResultInterrupted && !l.CompletedFull.IsZero() {
			if f.Standing, err = st.Standing(tx); err != nil { // settings that cannot be read, for which the check has failed
				slog.Debug("scan.standing.unread", "detail", "the last line of the check has no numbers of what there is to do", "error", err)
			}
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
	sc := scout.New(&scout.Deps{
		Logger:         c.log,
		Store:          db.state,
		Library:        fetch.arrs.walker,
		ConnectionsTag: parts.connections.Tag(), FiltersTag: parts.filtersTag,
		Mapping:      c.mapping,
		SeaDex:       c.seadex,
		Matcher:      c.matcher,
		Build:        d.open.Build,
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
		return passes.Outcome{Reason: cmp.Or(rep.Reason, failedPassReason), Missing: rep.Missing}
	}
	return passes.Outcome{OK: true, Reason: rep.Degraded, Missing: rep.Missing, Reevaluate: rep.Reevaluate}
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
		Lost:           db.db.Lost,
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
	// open gets the server, which the pages that are open hang on.
	open       *pages
	reads      *server.Reads
	metrics    *obs.Metrics
	reach      *reach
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
	backups    *backupapi.Calls
	health     []health.Check
}

// buildServer is the listeners' server over bi's feed and p, with the web UI at "/" answering its refusals in the API's
// envelope.
func buildServer(d *composeDeps, bi *builtIndexer, p *listenerParts) (*server.Server, error) {
	ui, err := webui.Handler(server.Responder(), slog.Default())
	if err != nil {
		slog.Error("app.web_ui.unread", "detail", "the web UI's embedded bundle does not read", "error", err)
		return nil, err
	}
	cfg := listenerConfig(d, p.reach)
	cfg.UI = ui
	cfg.Deps.Reads = p.reads
	cfg.Deps.Passes, cfg.Deps.EntryLocks, cfg.Deps.Ignores = p.passes, p.entries, p.ignores
	cfg.Deps.Verifier, cfg.Deps.Dismissals, cfg.Deps.Connections = p.verify, p.dismissals, p.conn
	cfg.Deps.Settings, cfg.Deps.FeedKeys, cfg.File, cfg.Backups = p.settings, p.keyRW, p.file, p.backups
	cfg.Deps.Overrides, cfg.Deps.Previewer = p.overrides, p.preview
	cfg.Deps.Metrics, cfg.Deps.RecordHTTP = p.metrics.Handler(), p.metrics.RecordHTTP
	cfg.Deps.Health = p.health
	cfg.Torznab = bi.indexer.Handler()
	srv, err := server.New(&cfg)
	if err == nil {
		p.open.s.Store(srv)
	}
	return srv, err
}

// listenerConfig is the listeners' configuration in both modes.
func listenerConfig(d *composeDeps, re *reach) server.Config {
	return server.Config{
		Addr: d.listen.addr, PlainAddr: d.listen.plain, OpsAddr: d.listen.ops, Hosts: d.listen.hosts,
		People: re.people, KeyGone: re.key.look, Keys: re.key.cursors(), Sections: d.schema.settings, Certs: re.certs, Trusted: re.trusted, Version: d.open.Build,
		TorznabWriteTimeout: indexer.WriteTimeout(),
	}
}

// checksOf are /healthz's checks: of the daemon itself, and of what said saw last.
func checksOf(marks *healthmark.Status, said *health.ConditionLog) []health.Check {
	return append(marks.Checks(), said.Checks()...)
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
			slog.Info("arr.api.reachable", sonarrReachableAttrs(&info)...)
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
			slog.Info("arr.api.reachable", "arr", library.ArrRadarr, "version", logattr.Text(info.Version), "api", string(info.API),
				"deprecated", info.Deprecated)
		}
	}
}

// sonarrReachableAttrs is the arr.api.reachable line's attributes for Sonarr: the
// detected version, API generation and every feature flag.
func sonarrReachableAttrs(info *sonarr.Info) []any {
	f := info.Features
	return []any{
		"arr", library.ArrSonarr, "version", logattr.Text(info.Version), "api", string(info.API), "deprecated", info.Deprecated,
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
		slog.Debug("arr.api.check_cancelled", "arr", arr)
	case f.Code == arrwalk.FailureUnsupported:
		slog.Warn("arr.api.unsupported", append(arrwalk.LogAttrs(f, ok), "arr", arr)...)
	default:
		slog.Warn("arr.api.check_failed", append(arrwalk.LogAttrs(f, ok), "arr", arr)...)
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

// writeAllowance is the longest one write takes, its wait for the one
// before it included.
const writeAllowance = 30 * time.Second

// careLease is the hourly care loop's health lease: an hour, then the
// longest gap between two beats in one hour's care, a write.
var careLease = health.Lease{Interval: time.Hour, Cycles: 1, Timeout: writeAllowance, Attempts: 1}

// runCare deletes what is kept long enough on each tick of c's care loop
// until ctx ends, beating that loop after the wake and after each write. It also takes over
// how many backups stay, which a start cannot always read.
func runCare(ctx context.Context, c *composed) {
	lp := c.loops.care
	for {
		select {
		case <-ctx.Done():
			return
		case now := <-lp.C():
			lp.Beat()
			c.db.db.RunCare(ctx, now, lp.Beat)
			c.reach.open.look(c.reach.key.path, c.reach.tls, c.clock.Now())
			if err := c.copies.calls.Apply(ctx); err != nil && ctx.Err() == nil {
				slog.Warn("backup.settings.unread", "detail", "as many backups stay as before", "error", err)
			}
		}
	}
}

// feedLease is the feed watch loop's health lease: a minute, then a read and
// a write.
var feedLease = health.Lease{Interval: time.Minute, Cycles: 1, Timeout: writeAllowance, Attempts: 3}

var opObserveFeed = store.Op{Name: "feed.observe"}

// runFeedWatch judges the feed at once and then on each tick of c's feed
// loop until ctx ends, so a state that ends with time alone ends within a
// minute. Settings that are owed are taken over first, and what has gone wrong or is right
// again goes into the log.
func runFeedWatch(ctx context.Context, c *composed) {
	lp := c.loops.feed
	minute := true // at the start, and then on each tick of the loop
	for {
		c.takeOwed(ctx)
		if minute {
			c.reach.key.look(ctx)
		}
		minute = false
		c.tell(ctx)
		lp.Beat()
		c.feedRound(ctx)
		lp.Beat()
		select {
		case <-ctx.Done():
			return
		case <-lp.C():
			minute = true
		case <-c.indexer.facts.News():
		case <-c.news:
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
	if err := observeFeed(ctx, &c.schema, c.db.db, c.indexer.facts, c.fetch.calls, c.clock.Now()); err != nil && ctx.Err() == nil && !store.NoSaves(err) {
		slog.Warn("feed.health.unsaved", "detail", "the next minute tries again", "error", err)
	}
	shown, err := c.reads.StatusShown(ctx)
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
func observeFeed(ctx context.Context, s *storeSchema, db *store.Store, facts *indexer.Facts, calls *indexer.ScopeCalls, now time.Time) error {
	return db.Write(ctx, opObserveFeed, func(tx *store.Tx) error {
		st, err := s.settings.IndexerInUse(tx.Read().SQL())
		if err != nil {
			return err
		}
		part := st.Value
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
		wanted, err := keyWanted(tx.Read(), s.health, &part, st.Secrets, calls.Snapshot(), now)
		if err != nil {
			return err
		}
		filters, unread := s.settings.FiltersInUse(tx.Read().SQL()) // each check fails for one that is unread
		return s.health.ObserveIndexer(tx, healthstate.IndexerFacts{
			NoFeedKey: noKey, KeyWanted: wanted, Refused: refused, Cut: facts.CutLately(now), Hint: halfSet(&part, st.Secrets, unread != nil || filters.Value.AnimeBytes),
		}, now)
	})
}

// keyWanted reports that Prowlarr refused the last call of a tracker while there is no key to
// send. A start knows of no call yet, so what was so before it stays until the first one.
func keyWanted(r *store.ReadTx, h *healthstate.Tables, ix *settings.Indexer, secrets map[string]libsettings.SecretState, calls map[string]indexer.ScopeFacts, now time.Time) (bool, error) {
	if secrets["prowlarr_key"] == libsettings.Usable {
		return false, nil
	}
	asked := false
	for _, scope := range ix.Trackers() {
		f := calls[scope]
		if asked = asked || f.Observed; f.LastClass == indexer.ClassCredentials {
			return true, nil
		}
	}
	if asked {
		return false, nil
	}
	was, _, err := h.Condition(r, healthstate.ComponentID(healthstate.KindIndexer, ""), now)
	return was.Verdict.Reason == healthstate.ProwlarrKeyMissing, err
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

// gateReader reads the gates' states for /api/status and the settings
// answers, and the keys they turned off for /metrics.
type gateReader struct {
	gates *gates.Gates
	// bound is the key each arr's gate sends now (fetchConfig.key).
	bound func(settings.SecretName) masked.Secret
	// idle reports a key of an arr that is turned off (fetchConfig.idle).
	idle func(settings.SecretName) bool
	// live is the Indexer configuration now (fetchConfig.upstream).
	live func() *indexer.UpstreamConfig
	// seenOff is when this process first saw a key off, by its name.
	seenOff map[string]time.Time
	now     func() time.Time
	mu      sync.Mutex
}

// seen is when this process first saw the key name off, zero for one that is not.
func (gr *gateReader) seen(name string, off bool) time.Time {
	gr.mu.Lock()
	defer gr.mu.Unlock()
	if _, was := gr.seenOff[name]; off && !was {
		gr.seenOff[name] = gr.now()
	} else if !off {
		delete(gr.seenOff, name)
	}
	return gr.seenOff[name]
}

// states is every gated component's gate state and every bound key's verdict,
// read from the gates' memory alone.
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

// read is states with the time each key turned off was turned off, from its
// gate's stored record, and when this process first saw it off.
func (gr *gateReader) read(ctx context.Context) *healthstate.GateReads {
	cfg := gr.live()
	keys := gr.boundKeys(cfg)
	out := gr.statesOf(keys, cfg)
	for name, k := range out.Keys {
		off := k.Code == callgate.StateCredentialDisabled
		if k.Seen = gr.seen(name, off); !off {
			continue
		}
		gate := gatedComponents[k.Upstream]
		at, err := gr.gates.DisabledAt(ctx, gate, keys[settings.SecretName(name)])
		if err != nil {
			slog.WarnContext(ctx, "connection.key_record.unread", "detail", "nobody can tell since when a key that was refused is off", "gate", gate, "error", err)
		}
		k.At = at
		out.Keys[name] = k
	}
	return out
}

// keysOff names the keys a gate has turned off.
func (gr *gateReader) keysOff() []healthstate.KeyOff { return gr.states().KeysOff() }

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

// runTimer submits the timer's passes until ctx ends, first the start's.
func (c *composed) runTimer(ctx context.Context, first passes.Request) {
	passes.RunTimer(ctx, c.cadence, c.ex, func() (due, repeat bool) {
		_, scheduled := c.cadence.Load().Interval()
		return c.fullDue(scheduled, false)
	}, first)
}

// runWatch runs c's watch of arr on its loop's 60-second beat tick, as the
// fetch configuration has that arr, until ctx ends.
func runWatch(ctx context.Context, c *composed, arr string) {
	c.watch.Run(ctx, arr, watchLoop(c, arr, c.loops.watch[arr].C()))
}

// watchLoop is c's watch of arr on ticks, beating the loop of that arr.
func watchLoop(c *composed, arr string, ticks <-chan time.Time) arrwatch.Loop {
	return arrwatch.Loop{
		Ticks: ticks, Beat: c.loops.watch[arr].Beat,
		Target: func() (tg arrwatch.Target, on bool) {
			all := c.fetch.watched()
			if i := slices.IndexFunc(all, func(tg arrwatch.Target) bool { return tg.Name == arr }); i >= 0 {
				return all[i], true
			}
			return tg, false
		},
		After: func(_ context.Context, began time.Time) { c.rounds.Store(arr, began) },
	}
}

// The hold state looks each minute at what is wrong, and repeats its ERROR line at each tenth look.
const (
	holdLook     = time.Minute
	holdLogLooks = 10
)

// holdLease is that loop's health lease. A look can wait for a share with the backups.
var holdLease = health.Lease{Interval: holdLook, Cycles: 1, Timeout: time.Minute, Attempts: 3}

// openOrHold opens d's store. An *OpenError, which keeps the file's lock, is the hold
// state and no failure. Any other error is the daemon's exit: another process has the
// store, or nobody mounted the data folder, which would hold for nothing.
func openOrHold(ctx context.Context, d *composeDeps) (openedStore, *store.OpenError, error) {
	db, err := openStore(ctx, d)
	if err == nil {
		return db, nil, nil
	}
	if oerr, ok := errors.AsType[*store.OpenError](err); ok {
		return openedStore{}, oerr, nil
	}
	return openedStore{}, nil, err
}

// holdReach opens how people reach the app in the hold state for oerr. No key file is made
// while the store cannot say whether it keeps something sealed. A first setup asks everybody
// for the code.
func holdReach(ctx context.Context, d *composeDeps, oerr *store.OpenError) (*reach, *sealed.KeyFile, error) {
	kctx, cancel := context.WithTimeout(ctx, cmp.Or(d.keyWait, keyFileWait))
	defer cancel()
	kf, kerr := sealed.OpenKeyFile(kctx, d.keyPath)
	people, perr := oerr.People()
	re, err := openReach(ctx, d, &reachInputs{
		db: people, err: perr, key: d.keyOf(ctx, oerr.Files.Set(), kf, kerr), held: true, copy: func(context.Context) bool { return true },
	})
	return re, kf, err
}

// heldConditions are what is wrong in the hold state for oerr: with the store, and with how
// people reach the app.
func heldConditions(oerr *store.OpenError, re *reach) func(context.Context) (stored, access []health.Condition) {
	return func(ctx context.Context) (stored, access []health.Condition) {
		return oerr.Conditions(), re.conditions(ctx)
	}
}

// heldLook is heldConditions after a look at the key file, for the loop of the hold state.
func heldLook(oerr *store.OpenError, re *reach) func(context.Context) (stored, access []health.Condition) {
	wrong := heldConditions(oerr, re)
	return func(ctx context.Context) (stored, access []health.Condition) {
		re.key.look(ctx)
		return wrong(ctx)
	}
}

// holdServer is the listeners in the hold state for oerr.
func holdServer(d *composeDeps, oerr *store.OpenError, re *reach, said *health.ConditionLog) (*server.Server, error) {
	c, err := newCopies(d, oerr.Files)
	if err != nil {
		return nil, err
	}
	c.meet(re)
	cfg := listenerConfig(d, re)
	cfg.Hold, cfg.Backups, cfg.Deps.Health = oerr.Why, c.calls, checksOf(d.marks, said)
	cfg.Held = heldConditions(oerr, re)
	metrics := obs.NewHold(d.open.Build, func() []health.Condition { return slices.Concat(cfg.Held(context.Background())) })
	if err := metrics.CountErrors(errorsLogged); err != nil {
		return nil, err
	}
	cfg.Deps.Metrics = metrics.Handler()
	return server.New(&cfg)
}

// lookAtBackups has the conditions of the backups say how these are now, for a hold state, in
// which no night looks at them and none is made.
func lookAtBackups(ctx context.Context, files *store.Files) {
	files.Backups.Next(ctx, time.Now(), 0)
}

// holdAdvice is what the log tells somebody to do about oerr of the store below dir.
func holdAdvice(oerr *store.OpenError, dir string) string {
	says := "the store cannot be opened. " + store.Helps(oerr.Why)
	switch {
	case oerr.Why == store.WhyNoAccess:
		return says + " For that, " + store.GiveBack(dir)
	case store.Replaceable(oerr.Why):
		return says + " For a backup, stop the container, run `docker compose run --rm seadex-scout store restore <backup>` and start it again. " +
			"With `docker compose run --rm seadex-scout store reset seadex-scout` in place of it you begin with nothing"
	}
	return says
}

// serveHold holds the daemon until ctx ends, or until again says, from the second look on, that the
// store can open now, which it then answers: no passes and no store
// writes, the health reason standing, and one ERROR line at start and every 10
// minutes naming the newest backup this build can take back. What is wrong goes into the log
// as it does over an open store.
func serveHold(ctx context.Context, d *composeDeps, oerr *store.OpenError, said *health.ConditionLog, loop *health.Loop, wrong func(context.Context) (stored, access []health.Condition), again func(look int) bool) (opens bool) {
	logHold := func() {
		lookAtBackups(ctx, oerr.Files)
		slog.Error("store.file.open_failed", "detail", holdAdvice(oerr, d.dir),
			"reason", oerr.Why, "error", oerr.Err, "newest_backup", newestBackup(ctx, oerr.Files))
	}
	t := time.NewTicker(holdLook)
	defer t.Stop()
	for look := 0; ; look++ {
		if look%holdLogLooks == 0 {
			logHold()
		}
		said.Record(slices.Concat(wrong(ctx)))
		d.marks.Ready() // not before the first look, since the checks go by it
		loop.Beat()
		if look > 0 && again(look) {
			return true
		}
		select {
		case <-ctx.Done():
			return false
		case <-t.C:
		}
	}
}

// newestBackup is the name of the newest backup of the app's own file this
// build can take back, not that of the people's,
// "none" for none and "unreadable" when the backups cannot be listed.
func newestBackup(ctx context.Context, files *store.Files) string {
	f, err := files.Backups.List(ctx)
	if err != nil {
		slog.Error("backup.list.unread", "dir", f.Dir, "error", err)
		return "unreadable"
	}
	for i := range f.Backups {
		if f.Backups[i].Fits == "" && f.Backups[i].File == store.FileName {
			return f.Backups[i].Name
		}
	}
	return "none"
}
