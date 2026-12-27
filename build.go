package main

import (
	"cmp"
	"context"
	"errors"
	"log/slog"
	"net/http"
	"net/netip"
	"os"
	"path/filepath"
	"runtime/debug"
	"sync/atomic"
	"time"

	"github.com/cplieger/access"
	"github.com/cplieger/access/account"
	"github.com/cplieger/animap/mapread"
	"github.com/cplieger/arrapi/v4/radarr"
	"github.com/cplieger/arrapi/v4/sonarr"
	"github.com/cplieger/bolttable"
	"github.com/cplieger/go/callgate"
	"github.com/cplieger/go/envx"
	"github.com/cplieger/go/health/v2"
	"github.com/cplieger/go/httpclient"
	"github.com/cplieger/go/keylock"
	"github.com/cplieger/go/masked"
	"github.com/cplieger/go/sealed"
	"github.com/cplieger/seadex-scout/internal/accounts"
	"github.com/cplieger/seadex-scout/internal/activity"
	"github.com/cplieger/seadex-scout/internal/admin"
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
	"github.com/cplieger/seadex-scout/internal/live"
	"github.com/cplieger/seadex-scout/internal/logattr"
	"github.com/cplieger/seadex-scout/internal/mapping"
	"github.com/cplieger/seadex-scout/internal/match"
	"github.com/cplieger/seadex-scout/internal/obs"
	"github.com/cplieger/seadex-scout/internal/overrides"
	"github.com/cplieger/seadex-scout/internal/passes"
	"github.com/cplieger/seadex-scout/internal/scout"
	"github.com/cplieger/seadex-scout/internal/seadex"
	"github.com/cplieger/seadex-scout/internal/seadexapi"
	"github.com/cplieger/seadex-scout/internal/seedv2"
	"github.com/cplieger/seadex-scout/internal/server"
	"github.com/cplieger/seadex-scout/internal/settings"
	"github.com/cplieger/seadex-scout/internal/store"
	"github.com/cplieger/seadex-scout/internal/telemetry"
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

// storeSchema is the daemon's schema with each slice's table handles.
type storeSchema struct {
	schema *store.Schema
	inputs *inputs.Tables
	feed   *indexer.Tables
	view   *view.Tables
	triage *triage.Tables
	runs   *passes.Tables
	health *healthstate.Tables
	// telemetry is the Torznab request records.
	telemetry *telemetry.Tables
	// grabs is the grab log, batches the Grab selected batches, and watch
	// the arr watch's rows.
	grabs   *grablog.Tables
	batches *arrcmd.Tables
	watch   *arrwatch.Tables
	// settings, overrides and feedKeys are the user tables the owner edits.
	settings  *settings.Tables
	overrides *overrides.Tables
	feedKeys  *feedkeys.Tables
	// accounts is the account store's tables and the app's key pair.
	accounts *accounts.Tables
	alerts   *alerting.Tables
	gates    *gates.Tables
	// arrText is the one rule arr-written text is stored through, bound to
	// the held secrets once the store is open.
	arrText *arrTextRule
}

// newStoreSchema builds the schema: the store's own tables, then each
// slice's Declare. The run rows', the grab log's and the grab batches' writes
// stamp their times from now, which in the daemon is its clock's Now
// (daemonDeps).
func newStoreSchema(now func() time.Time) (storeSchema, error) {
	s, err := store.NewSchema()
	if err != nil {
		return storeSchema{}, err
	}
	in, err := inputs.Declare(s)
	if err != nil {
		return storeSchema{}, err
	}
	feed, err := indexer.Declare(s)
	if err != nil {
		return storeSchema{}, err
	}
	v, err := view.Declare(s, feed)
	if err != nil {
		return storeSchema{}, err
	}
	feed.KeepNamed(v.NamesFeedItem)
	tr, err := triage.Declare(s, v)
	if err != nil {
		return storeSchema{}, err
	}
	out := storeSchema{schema: s, inputs: in, feed: feed, view: v, triage: tr, arrText: &arrTextRule{}}
	if derr := declareRecords(s, &out, now); derr != nil {
		return storeSchema{}, derr
	}
	if gerr := declareGrabs(s, &out, now); gerr != nil {
		return storeSchema{}, gerr
	}
	if uerr := declareUser(s, &out); uerr != nil {
		return storeSchema{}, uerr
	}
	if out.accounts, err = accounts.Declare(s); err != nil {
		return storeSchema{}, err
	}
	if out.alerts, err = alerting.Declare(s, alerting.Sources{View: v, Settings: out.settings, Inputs: in}); err != nil {
		return storeSchema{}, err
	}
	if out.gates, err = gates.Declare(s); err != nil {
		return storeSchema{}, err
	}
	return out, nil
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

// declareRecords declares the run, health and telemetry tables into out,
// each with its retention.
func declareRecords(s *store.Schema, out *storeSchema, now func() time.Time) error {
	var err error
	if out.runs, err = passes.Declare(s, now, out.arrText.redact); err != nil {
		return err
	}
	if out.health, err = healthstate.Declare(s, out.secondFactorOff, out.arrText.redact); err != nil {
		return err
	}
	if out.telemetry, err = telemetry.Declare(s); err != nil {
		return err
	}
	if err := store.Retain(s, store.Runs, store.Daily, out.runs.Prune); err != nil {
		return err
	}
	if err := store.Retain(s, store.Problems, store.Daily, out.health.Prune); err != nil {
		return err
	}
	if err := store.Retain(s, store.Requests, store.Hourly, out.telemetry.Prune); err != nil {
		return err
	}
	return store.Retain(s, store.CallBuckets, store.Hourly, out.telemetry.PruneCalls)
}

// secondFactorOff is the credentials component's read of the Security
// part's switch. declareUser sets s.settings, which this reads only once a
// store is open.
func (s *storeSchema) secondFactorOff(r *bolttable.ReadTx) (bool, error) {
	sec, err := s.settings.Security(r)
	return sec.SecondFactorOff, err
}

// declareGrabs declares the grab log, the grab batches and the arr watch
// into out, the log and the batches each with its daily retention, both on
// the clock now.
func declareGrabs(s *store.Schema, out *storeSchema, now func() time.Time) error {
	var err error
	if out.grabs, err = grablog.Declare(s, now, out.arrText.redact); err != nil {
		return err
	}
	if out.batches, err = arrcmd.Declare(s, out.grabs, now, out.arrText.redact); err != nil {
		return err
	}
	src := arrwatch.Sources{Grabs: out.grabs, Copies: out.view, Health: out.health, FeedItem: grabItem(out.feed), Redact: out.arrText.redact}
	if out.watch, err = arrwatch.Declare(s, src); err != nil {
		return err
	}
	if err := store.Retain(s, store.GrabsLog, store.Daily, out.grabs.Prune); err != nil {
		return err
	}
	// After the prune: the trim waits for the prune to remove a backfill's
	// last record, so this order empties the summary in that same care run.
	if err := store.Retain(s, store.GrabsCursors, store.Daily, out.watch.TrimBackfill); err != nil {
		return err
	}
	return store.Retain(s, store.GrabBatches, store.Daily, out.batches.Prune)
}

// backfills is the activity log's read of the arr watch's first-read
// summaries.
func backfills(w *arrwatch.Tables) activity.Backfills {
	return func(r *bolttable.ReadTx) ([]activity.Backfill, error) {
		var out []activity.Backfill
		err := w.Backfills(r, func(arr string, b arrwatch.Backfill) (bool, error) {
			out = append(out, activity.Backfill{At: b.At, Oldest: b.Oldest, Arr: arr, Seq: b.Seq, TopID: b.TopID, Count: b.Count})
			return true, nil
		})
		return out, err
	}
}

// grabItem is the watch's feed join over feed's items.
func grabItem(feed *indexer.Tables) func(*bolttable.ReadTx, string, *arrwatch.HistoryRecord) (string, error) {
	return func(r *bolttable.ReadTx, arr string, h *arrwatch.HistoryRecord) (string, error) {
		return feed.GrabItem(r, &indexer.Grabbed{GUID: h.GUID, InfoURL: h.InfoURL, Title: h.Title, Sonarr: arr == string(wire.ArrSonarr)})
	}
}

// declareUser declares the user tables the owner edits into out.
func declareUser(s *store.Schema, out *storeSchema) error {
	var err error
	if out.settings, err = settings.Declare(s); err != nil {
		return err
	}
	if out.overrides, err = overrides.Declare(s); err != nil {
		return err
	}
	out.feedKeys, err = feedkeys.Declare(s)
	return err
}

// startTransaction closes what the previous process left open. After a
// restore it deletes every session and lists the API keys. RebuildOpen runs
// before G5, which finds the sending records through the open set.
func startTransaction(ctx context.Context, st *store.Store, s *storeSchema) error {
	interrupted := func(tx *store.Tx) error {
		_, err := s.grabs.Apply(tx, grablog.Interrupted{})
		return err
	}
	restore := store.RestoreSteps{
		DeleteSessions: s.accounts.DeleteSessions,
		Keys:           []func(*store.Tx) ([]store.RestoredKey, error){s.accounts.KeyNames, s.feedKeys.KeyNames},
	}
	return st.Start(store.WithActor(ctx, store.ActorScout), restore, s.runs.CloseInterrupted, s.batches.CloseInterrupted, s.grabs.RebuildOpen, interrupted)
}

// ensureSecrets creates the accounts key pair under keys on a file without
// one, in its own transaction.
func ensureSecrets(ctx context.Context, st *store.Store, s *storeSchema, keys *sealed.Sealer) error {
	return st.Write(ctx, accounts.OpSecrets, func(tx *store.Tx) error { return s.accounts.EnsureSecrets(tx, keys) })
}

// newAccounts is the account store over st, whose creation hook writes the
// new owner's first seen mark through triage.
func newAccounts(st *store.Store, s *storeSchema) *accounts.Store {
	return accounts.New(st, s.accounts, s.triage.InitSeen)
}

// buildVersion is the release tag the image build stamps with -X; an image
// build has no VCS stamp, so its module version is "(devel)".
var buildVersion string

// buildName is this binary's build: the stamped tag, else the module version.
// meta.store records it for a file this build creates, and the animap refusal
// record compares it, so each release retries a tag an earlier one refused.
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
	// oidc, when non-nil, carries every OIDC discovery, JWKS and token
	// request; nil keeps net/http's default.
	oidc http.RoundTripper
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
	// seed, when set, writes to the store after it opens and before the v2
	// seed, so a part it writes leaves the v2 seed not due: a store that
	// holds settings never seeds.
	seed func(ctx context.Context, st *store.Store) error
	// v2 is where the headless upgrade finds v2's files and the arr URL
	// variables; nil runs no v2 seed.
	v2 *v2Upgrade
	// clock is the passes' time.
	clock passes.Clock
	// feed is SEADEX_SCOUT_FEED_KEY as read at start.
	feed feedKeyEnv
	// secretVars are the stored secrets' seeding variables; nil reads none.
	secretVars settings.SecretVars
	schema     storeSchema
	path       string
	// keyPath is the key file's path.
	keyPath string
	// setupToken is the file the setup token is written to while no
	// account exists.
	setupToken string
	listen     listenEnv
	open       store.Options
	upstream   upstreams
	// keyWait bounds the wait for another holder's key file lease; zero is
	// keyFileWait.
	keyWait time.Duration
}

// daemonDeps is the daemon's composeDeps: the environment's secrets and
// listener settings, the deployment's paths, the public upstreams, clock,
// and the schema, whose tables stamp from clock too.
func daemonDeps(marks *healthmark.Status, clock passes.Clock) (composeDeps, error) {
	keyPath, err := readKeyPath()
	if err != nil {
		return composeDeps{}, err
	}
	s, err := newStoreSchema(clock.Now)
	if err != nil {
		return composeDeps{}, err
	}
	d := composeDeps{
		keyPath:    keyPath,
		marks:      marks,
		clock:      clock,
		feed:       readFeedKey(),
		secretVars: settings.EnvVars{},
		listen:     readListenEnv(),
		schema:     s,
		path:       defaultStorePath,
		setupToken: defaultSetupTokenPath,
		open:       store.Options{Build: buildName(), BackupDir: defaultBackupDir},
		v2:         &v2Upgrade{dir: defaultV2Dir, lookupEnv: os.LookupEnv},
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
	clock   passes.Clock
	ex      *passes.Executor
	scout   *scout.Scout
	server  *server.Server
	reads   *server.Reads
	report  func(context.Context, passes.Request) scout.Report
	pass    passes.RunFunc
	cleanup func()
	// metrics is /metrics' registry, which the store's writes, the
	// executor's finishes and the problem loop move.
	metrics *obs.Metrics
	// calls folds every outbound call into telemetry.call_buckets.
	calls   *telemetry.Folder
	fetch   *fetchConfig
	cadence *passes.CadenceSource
	watch   *arrwatch.Watch
	schema  storeSchema
	db      openedStore
	indexer builtIndexer
	locks   lockSets
	// accounts is the account store over db.
	accounts *accounts.Store
	// auth is the account composition over accounts, nil when it did not
	// start; cleanup shuts it down.
	auth *accounts.Auth
	// hosts is what the listener's host check admits.
	hosts *server.Hosts
	// live is the change feed the listener streams; the listener's
	// shutdown ends its streams.
	live *live.Live
	// keyFile is the key file every sealed value opens under; the caller
	// closes it with closeKeyFile after db.db.
	keyFile *sealed.KeyFile
	// gates are the upstream gates every client sends through.
	gates *gates.Gates
	// secrets are the stored secrets as the app holds them.
	secrets *heldSecrets
	loops   workLoops
}

// workLoops are the daemon's work loops on /healthz; telemetry is nil when
// no indexer is configured, since no sink runs.
type workLoops struct {
	passes, watch, care, telemetry *health.Loop
}

// addWorkLoops registers the daemon's work loops on marks, telemetry's only
// when sink is true.
func addWorkLoops(marks *healthmark.Status, sink bool) (workLoops, error) {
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
	if sink {
		add(&w.telemetry, healthmark.LoopTelemetry, telemetry.Lease)
	}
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

// liveHooks holds the change feed once it exists, which is after the store
// opens. No stream is open before the listener starts, so the open's and the
// seed's commits need no frame.
type liveHooks struct {
	l atomic.Pointer[live.Live]
}

func (h *liveHooks) onCommit(c bolttable.Change) {
	if l := h.l.Load(); l != nil {
		l.OnCommit(c)
	}
}

func (h *liveHooks) onHealth() {
	if l := h.l.Load(); l != nil {
		l.StoreHealthChanged()
	}
}

func (h *liveHooks) onProgress() {
	if l := h.l.Load(); l != nil {
		l.RunProgress()
	}
}

func (h *liveHooks) onGate() {
	if l := h.l.Load(); l != nil {
		l.GateState()
	}
}

// storeOptions are d's open hooks plus the composition root's own: each
// commit and each change of the store's facts to the change feed.
func storeOptions(d *composeDeps, lh *liveHooks) store.Options {
	o := d.open
	o.OnCommit = lh.onCommit
	o.OnFactsChanged = lh.onHealth
	return o
}

// errUnknownCommit is run's cause and error once a store commit's outcome
// was unknown: main exits 1 after the drain, and the restart reopens the file.
var errUnknownCommit = errors.New("a store commit's outcome is unknown")

// stopOnUnknownCommit sets d's store to end the daemon through cancel with
// errUnknownCommit at the first unknown commit.
func stopOnUnknownCommit(d *composeDeps, cancel context.CancelCauseFunc) {
	d.open.OnCommitUnknown = func() { cancel(errUnknownCommit) }
}

// authRecheck re-validates a stream's principal through the account
// service. auth is set once, before the listener starts; with no service
// every recheck reads as the auth backend being down, which keeps a stream
// open until its deadline.
type authRecheck struct {
	auth *accounts.Auth
}

func (a *authRecheck) Recheck(ctx context.Context, p access.Principal) (access.Principal, error) { //nolint:gocritic // hugeParam: live.Rechecker's signature
	if a.auth == nil {
		return p, access.ErrAuthBackend
	}
	return a.auth.Authenticator().Recheck(ctx, p)
}

// newLive is the change feed over db, its epoch set and its health facts
// read once, so its first store_health frame follows a real change.
func newLive(db *store.Store, recheck live.Rechecker) (*live.Live, error) {
	l, err := live.New(live.Config{
		Log: slog.Default(), Recheck: recheck,
		StoreFacts: func() healthstate.StoreFacts { return healthstate.StoreFactsOf(db.Reader()) },
	})
	if err != nil {
		return nil, err
	}
	l.SetEpoch(db.Epoch())
	l.StoreHealthChanged()
	return l, nil
}

// compose runs the start steps: the key file, the store open or its hold
// state, the start transaction, the seed, the settings read, the work loops,
// the feed, the scout, the pass executor, the listener and the saves' hooks.
// An open that fails answers its *store.OpenError with nothing left open but
// the file's lock, which the error keeps, and a listener whose endpoint table
// does not bind is an error. On success the caller calls cleanup, which
// releases the upstream clients, then closes db.db, then closeKeyFile(keyFile)
// last.
func compose(ctx context.Context, d *composeDeps) (composed, *store.OpenError, error) {
	metrics := obs.New()
	lh := &liveHooks{}
	hooked := *d
	hooked.open = storeOptions(d, lh)
	kctx, cancel := context.WithTimeout(ctx, cmp.Or(d.keyWait, keyFileWait))
	kf, kerr := sealed.OpenKeyFile(kctx, d.keyPath)
	cancel()
	built := false
	defer func() {
		if !built {
			closeKeyFile(kf)
		}
	}()
	db, held, err := openOrHold(ctx, &hooked)
	if err != nil || held != nil {
		return composed{}, held, err
	}
	keys := settleKeys(ctx, db.db, &d.schema, d.keyPath, kf, kerr)
	d.schema.settings.BindKeys(keys)
	if d.seed != nil {
		if err = d.seed(ctx, db.db); err != nil {
			_ = db.db.Close()
			return composed{}, nil, err
		}
	}
	if d.v2 != nil {
		seedV2(ctx, d, &db)
	}
	secrets := newHeldSecrets(seedSecrets(ctx, db.db, d.schema.settings, d.secretVars, d.clock.Now), d.feed)
	d.schema.arrText.bind(secrets)
	parts := readFetchParts(ctx, db.db, d.schema.settings)
	loops, err := addWorkLoops(d.marks, parts.indexer.Configured())
	if err != nil {
		_ = db.db.Close()
		return composed{}, nil, err
	}
	al := &aniListBudget{}
	gs, err := newGates(d, db.db, &parts, al.pools, lh.onGate)
	if err != nil {
		_ = db.db.Close()
		return composed{}, nil, err
	}
	prowlarrKey := secrets.get(settings.SecretProwlarrKey)
	calls := outbound{
		scopes: indexer.NewScopeCalls(), folder: telemetry.NewFolder(db.db, d.schema.telemetry, d.clock.Now),
		prowlarr: prowlarrGates(ctx, gs, prowlarrKey),
	}
	bi := buildIndexer(&parts.indexer, secrets, &db, &d.schema, calls, d.upstream.prowlarr, d.clock.Now, d.listen.proxies)
	b := buildScout(ctx, d, secrets, db, bi.feed, &parts, calls, gs, al)
	cadence := b.fetch.cadence
	report := reportPass(b.scout, calls.folder, func(ctx context.Context) { dailyCare(ctx, db.db, d.clock.Now) })
	c := composed{
		clock:    d.clock,
		db:       db,
		scout:    b.scout,
		report:   report,
		pass:     runPass(report),
		cleanup:  b.cleanup,
		metrics:  metrics,
		calls:    calls.folder,
		fetch:    b.fetch,
		cadence:  cadence,
		schema:   d.schema,
		indexer:  bi,
		locks:    newLockSets(),
		accounts: newAccounts(db.db, &d.schema),
		keyFile:  kf,
		loops:    loops,
		gates:    gs,
		secrets:  secrets,
	}
	if d.wrapPass != nil {
		c.pass = d.wrapPass(c.pass)
	}
	// Built before the reads, so every read the listener serves has the
	// executor's deadline.
	ex := newPassExecutor(&c, cadence, lh.onProgress)
	c.ex = ex
	c.watch = arrwatch.New(db.db, d.schema.watch, d.clock.Now)
	deadline := func(l *passes.Latest) time.Time { return ex.DeadlineAt(l, cadence) }
	gr := &gateReader{gates: gs, bound: boundKey(b.fetch, prowlarrKey)}
	reads := newReads(&d.schema, db.db, &readSources{
		feed: bi.feed, held: secrets, deadline: deadline, work: ex.Work, gates: gr.read, now: d.clock.Now, build: d.open.Build,
	})
	if err = watchMetrics(metrics, &d.schema, db.db, gr.keysOff, d.clock.Now); err != nil {
		b.cleanup()
		bi.cleanup()
		_ = db.db.Close()
		return composed{}, nil, err
	}
	recheck := &authRecheck{}
	if c.live, err = newLive(db.db, recheck); err != nil {
		b.cleanup()
		bi.cleanup()
		_ = db.db.Close()
		return composed{}, nil, err
	}
	lh.l.Store(c.live)
	authErrs := server.AuthErrorWriter(slog.Default())
	c.hosts = server.NewHosts(server.HostsConfig{Log: slog.Default(), Allowed: d.listen.hosts, PublicURL: parts.security.PublicURL})
	reads.Hosts = c.hosts
	auth := composeAuth(ctx, d, &authInputs{
		db: db.db, accounts: c.accounts, security: &parts.security, errors: authErrs,
		closers: []accounts.Closer{c.live}, keys: keys, oidcSecret: secrets.get(settings.SecretOIDCClientSecret),
	})
	recheck.auth = auth
	if auth != nil {
		reads.OIDCError = auth.OIDCError
	}
	c.auth, c.cleanup = auth, func() {
		shutdownAuth(auth)
		b.cleanup()
		lastCallsFlush(calls.folder)
	}
	srv, err := buildServer(d, &bi, &listenerParts{
		reads: reads, metrics: metrics, hosts: c.hosts, auth: authTree(auth, authErrs), live: c.live,
		passes: ex, entries: c.locks.entries, ignores: &c, saves: &c, keyRW: &c, overrides: &c, keys: c.accounts,
		verify:     entryVerifier{scout: b.scout, state: db.state},
		preview:    overridePreviewer{scout: b.scout, state: db.state},
		dismissals: d.schema.triage.Commands(db.db, d.clock.Now),
		conn:       b.fetch,
	})
	if err != nil {
		c.cleanup()
		bi.cleanup()
		_ = db.db.Close()
		return composed{}, nil, err
	}
	c.server, c.reads = srv, reads
	bindSaves(&d.schema, b.scout, db.state, db.health, secrets)
	installStartSnapshot(ctx, secrets.get(settings.SecretABPasskey).Reveal(), db, bi.feed)
	built = true
	return c, nil, nil
}

func watchMetrics(m *obs.Metrics, s *storeSchema, db *store.Store, keysOff func() []string, now func() time.Time) error {
	m.WatchProblems(db, &obs.Tables{Health: s.health, Settings: s.settings, FeedKeys: s.feedKeys, KeysOff: keysOff})
	return m.Register(s.alerts.Collector(db, now))
}

// defaultV2Dir is where v2 kept config.yaml, overrides.json and its state.
var defaultV2Dir = "/config"

// v2Upgrade is what the headless upgrade reads: v2's directory, and the
// environment for config.yaml's references and the arr URL variables.
type v2Upgrade struct {
	lookupEnv func(string) (string, bool)
	dir       string
}

// seedV2 runs the one-time v2 seed, whose failure is an ERROR and leaves the
// start going with what the store holds, but for a failed commit: the store
// logged it and OnCommitUnknown ends the start.
func seedV2(ctx context.Context, d *composeDeps, db *openedStore) {
	bindSeedHooks(&d.schema, db.health)
	deps := &seedv2.Deps{
		Store: db.db, Settings: d.schema.settings, Overrides: d.schema.overrides, FeedKeys: d.schema.feedKeys,
		LookupEnv: d.v2.lookupEnv, Now: d.clock.Now, Dir: d.v2.dir, EnvFeedKey: d.feed.value,
	}
	_, err := seedv2.Run(ctx, deps)
	switch {
	case err == nil, errors.Is(err, bolttable.ErrCommit), errors.Is(err, store.ErrStopping):
	default:
		slog.Error("v2 seed failed; the start continues and the next start seeds again", "error", err)
	}
}

// bindSeedHooks binds the save hooks the seed's writes call, before the
// scout exists; bindSaves replaces them once it does. A seed-due file holds
// no settings, so no arr was ever on and no library or copy row exists for a
// re-judge to change: the first pass judges under the seeded parts.
func bindSeedHooks(s *storeSchema, h *healthstate.Tables) {
	s.settings.Bind(settings.Hooks{
		Rejudge:     func(*store.Tx) (settings.Rejudged, error) { return settings.Rejudged{}, nil },
		Unconfigure: unconfigure(h),
		PruneTags:   s.inputs.PruneTags,
	})
	s.overrides.Bind(overrides.Hooks{
		Rejudge: func(*store.Tx) (overrides.Rejudged, error) { return overrides.Rejudged{}, nil },
	})
}

// openedStore is the daemon's open store, the scout's state over it and the
// feed's tables.
type openedStore struct {
	db     *store.Store
	state  *scout.StoreState
	feed   *indexer.Tables
	runs   *passes.Tables
	health *healthstate.Tables
	view   *view.Tables
}

// openStore opens the store file at path over s with opts and runs the start
// transaction, whose failure is logged and does not stop the daemon. The
// caller closes db.
func openStore(ctx context.Context, s *storeSchema, path string, opts store.Options) (openedStore, error) { //nolint:gocritic // hugeParam: store.Options by value, like store.Open
	db, err := store.Open(path, s.schema, opts)
	if err != nil {
		return openedStore{}, err
	}
	if err := startTransaction(ctx, db, s); err != nil {
		slog.Error("start transaction failed; the next start closes what it left open", "error", err)
	}
	state := scout.NewStoreState(db, scout.StoreTables{
		Inputs: s.inputs, View: s.view, Health: s.health, Runs: s.runs, Triage: s.triage,
		Settings: s.settings, Overrides: s.overrides, Alerts: alertLedger(s.alerts),
	})
	s.triage.Bind(triage.Hooks{Gate: dismissalGate(s.alerts, state)})
	return openedStore{db: db, state: state, feed: s.feed, runs: s.runs, health: s.health, view: s.view}, nil
}

// settleKeys settles the key file once the store is open: on a first start
// (nothing at path, no accounts secrets row and no sealed settings secret)
// it creates the key file,
// and it never makes a new key otherwise, since a new key opens none of the
// stored values. A key file that did not open is one ERROR naming path, and
// the returned Sealer then holds no key. Then it creates the accounts key
// pair under the key.
func settleKeys(ctx context.Context, db *store.Store, s *storeSchema, path string, kf *sealed.KeyFile, openErr error) *sealed.Sealer {
	keys := kf.Sealer()
	if openErr != nil {
		slog.Error("key file unreadable; sign-in and every stored secret are unavailable until it is fixed", "path", path, "error", openErr)
		return keys
	}
	if keys.KeyIDs().Current == "" {
		var held bool
		err := db.View(ctx, func(r *bolttable.ReadTx) (err error) {
			if held, err = s.accounts.HasSecrets(r); err != nil || held {
				return err
			}
			held, err = s.settings.HasSealed(r)
			return err
		})
		switch {
		case err != nil:
			slog.Error("key file missing and the store's sealed values unreadable; no key file is made", "path", path, "error", err)
			return keys
		case held:
			slog.Error("key file missing beside a store holding sealed values; restore it from your copy", "path", path, "error", sealed.ErrNoKey)
			return keys
		}
		if err := kf.Create(ctx); err != nil {
			slog.Error("key file not created; sign-in is unavailable until it is", "path", path, "error", err)
			return keys
		}
		slog.Info("key file created; copy it to a separate place now, because losing every copy loses every stored secret", "path", path)
	}
	switch err := ensureSecrets(ctx, db, s, keys); {
	case errors.Is(err, bolttable.ErrCorrupt):
		slog.Error("accounts key pair does not decode; stop the container, then run `seadex-scout store restore <backup>` in a one-off container", "error", err)
	case err != nil:
		slog.Error("accounts key pair not created", "error", err)
	}
	return keys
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

// startFacts are the facts of the first pass after this start: a namespace
// this open reset or a restore it found (store.ResetAtOpen), and a judgement
// build view_meta names other than build, as of now. An unreadable view_meta gives no build change.
func startFacts(ctx context.Context, db *openedStore, now, completedFull time.Time, build string) passes.StartFacts {
	f := passes.StartFacts{Now: now, CompletedFull: completedFull, Rebuilt: db.db.ResetAtOpen()}
	err := db.db.View(ctx, func(r *bolttable.ReadTx) error {
		m, err := db.view.Meta(r)
		f.BuildChanged = m.Build != "" && m.Build != build
		return err
	})
	if err != nil {
		slog.Error("view meta unreadable; the first pass ignores a build change", "error", err)
	}
	return f
}

// newPassExecutor is the executor that runs c's passes on c's clock, whose
// every stored finish observes the scout component on cadence, which calls
// progress on each change of its queue or running pass, and which beats c's
// passes loop.
func newPassExecutor(c *composed, cadence *passes.CadenceSource, progress func()) *passes.Executor {
	ex := passes.NewExecutor(c.pass, c.db.db, c.db.runs,
		passes.WithClock(c.clock), passes.WithProgress(progress), passes.WithBeat(c.loops.passes.Beat))
	ex.OnFinish(observeFinish(c.db.health, c.scout, ex, cadence, c.metrics, c.clock.Now()))
	c.metrics.SetScanDeadline(ex.Deadline(cadence))
	c.metrics.SetLastFullCheck(ex.LastCompletedFull())
	return ex
}

// observeFinish is the executor's finish hook: the scout component from the
// finish and the runs_latest it leaves, with the executor's deadline on
// cadence, and SeaDex's stored facts with the quick check's latches as sc
// holds them. A skipped or cancelled request did no work and observes
// nothing. Once the finish commits, m's clocks follow the runs_latest it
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
		_, err := h.ObserveScout(tx, &healthstate.ScoutFacts{
			Now: f.At, Started: started, Deadline: ex.DeadlineAt(l, cadence),
			LastCompletedFull: l.CompletedFull, LastRun: healthstate.RunResult(f.Result),
		})
		if err != nil {
			return err
		}
		stored, err := h.SeaDexFacts(tx.Read())
		if err != nil {
			return err
		}
		_, err = h.ObserveSeaDex(tx, sc.SeaDexLatches(stored), f.At)
		return err
	}
}

// built holds the assembled compare-cycle runtime and the resources to release
// on shutdown.
type built struct {
	scout   *scout.Scout
	fetch   *fetchConfig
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
		Store: db, Tables: d.schema.gates, Logger: slog.Default(), OnState: func(string, callgate.State) { onState() },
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

// buildCore wires the scout's upstream inputs, each reporting its calls to
// folder and sending through its gate in gs, bound under ctx, and gives al
// the AniList client.
func buildCore(ctx context.Context, d *composeDeps, folder *telemetry.Folder, gs *gates.Gates, al *aniListBudget) scoutCore {
	log := slog.Default()
	up := &d.upstream
	sdGate, mapGate, alGate := gs.Gate(gates.SeaDex), gs.Gate(gates.GitHub), gs.Gate(gates.AniList)
	seadexHTTP := gatedClient(seadexTimeout, up, sdGate)
	mappingHTTP := upstreamClient(mappingTimeout, up)
	mappingHTTP.Transport = mapGate.Wrap(folder.Transport(healthstate.ComponentID(healthstate.KindMapping, ""),
		cmp.Or(mappingHTTP.Transport, http.DefaultTransport)))
	anilistHTTP := gatedClient(anilistTimeout, up, alGate)
	anilistClient := anilist.NewClient(anilistHTTP, up.anilist,
		anilist.WithRate(anilist.DefaultRate), anilist.WithLogger(log),
		anilist.WithBinding(alGate.Bind(ctx, masked.Secret{})),
		anilist.WithObserver(folder.Calls(healthstate.ComponentID(healthstate.KindAniList, ""))))
	al.client.Store(anilistClient)
	return scoutCore{
		log: log,
		mapping: mapping.NewLoader(mappingHTTP, up.mapping,
			mapping.WithRefresh(mapping.DefaultRefresh), mapping.WithLogger(log), mapping.WithClock(d.clock.Now),
			mapping.WithBinding(mapGate.Bind(ctx, masked.Secret{})), mapping.WithBuild(buildName())),
		seadex: seadexapi.NewClient(seadexHTTP, up.seadex,
			seadexapi.WithBinding(sdGate.Bind(ctx, masked.Secret{})), seadexapi.WithLogger(log),
			seadexapi.WithObserver(folder.Calls(healthstate.ComponentID(healthstate.KindSeaDex, "")))),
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
// components over db and returns the runnable scout, the fetch configuration
// that later saves swap, and a cleanup func that releases the HTTP and arr
// clients. served is the feed the daemon's Torznab server serves, nil when
// no feed is configured; each committed publish swaps its snapshot in.
func buildScout(ctx context.Context, d *composeDeps, held *heldSecrets, db openedStore, served *indexer.Feed, parts *fetchParts, calls outbound, gs *gates.Gates, al *aniListBudget) built {
	c := buildCore(ctx, d, calls.folder, gs, al)
	fetch := newFetchConfig(ctx, parts, heldArrKeys(held), calls.folder, d.clock.Now, gs)
	reportArrs(ctx, &fetch.arrs)
	up := upstreamConfig(&parts.indexer, held, calls)
	feed, feedCleanup := feedWriter(&up, d.upstream.prowlarr, c.log, db, served, d.clock.Now)
	if feed != nil && d.wrapFeed != nil {
		feed = d.wrapFeed(feed)
	}
	anilistClient := c.anilist
	sc := scout.New(&scout.Deps{
		Logger:             c.log,
		Store:              db.state,
		Library:            fetch.arrs.walker,
		ConnectionsVersion: parts.connectionsVersion,
		Mapping:            c.mapping,
		SeaDex:             c.seadex,
		Matcher:            c.matcher,
		Build:              d.open.Build,
		AniListStats: func() scout.AniListStats {
			st := anilistClient.Stats()
			return scout.AniListStats{Calls: st.Calls, RateLimitWaits: st.RateLimitWaits}
		},
		Feed:         feed,
		Now:          d.clock.Now,
		PollInterval: fetch.poll,
		Calls:        calls.scopes,
		ABPasskey:    !indexer.UnusableABPasskey(up.ABPasskey),
	})
	fetch.bind(sc)
	cleanup := func() {
		feedCleanup()
		c.cleanup()
		fetch.close()
	}
	return built{scout: sc, fetch: fetch, cleanup: cleanup}
}

// failedPassReason is a failed pass's result reason; the daemon's own lines
// name the cause.
const failedPassReason = "the pass failed; the daemon's log names the cause"

// reportPass runs each pass kind on sc, then writes the calls folder holds,
// and runs care after each full check, inside the pass so the long reads
// never overlap one.
func reportPass(sc *scout.Scout, folder *telemetry.Folder, care func(context.Context)) func(context.Context, passes.Request) scout.Report {
	return func(ctx context.Context, req passes.Request) scout.Report {
		rep := sc.Run(ctx, req)
		flushCalls(ctx, folder)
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

// feedWriter returns the indexer feed writer the compare cycle drives when the
// Torznab feed is configured (served is set) - plus the cleanup releasing its
// Prowlarr HTTP client - else a nil writer (the cycle then does no feed work)
// and a no-op. Its passes read db's feed tables, journal by now and swap
// served, so one cycle feeds both the findings and the feed from a single
// SeaDex fetch.
func feedWriter(up *indexer.UpstreamConfig, rt http.RoundTripper, log *slog.Logger, db openedStore, served *indexer.Feed, now func() time.Time) (fw scout.FeedWriter, cleanup func()) {
	if served == nil {
		return nil, func() {}
	}
	prowlarrHTTP := newProwlarrClient(rt)
	log = indexerLogger(log)
	writer := indexer.NewFeedWriter(&indexer.FeedWriterConfig{
		Store:          db.db,
		Tables:         db.feed,
		Feed:           served,
		Now:            now,
		UpstreamConfig: *up,
	}, log, prowlarrHTTP)
	return writer, func() { prowlarrHTTP.CloseIdleConnections() }
}

// builtIndexer holds the assembled Torznab feed server, the feed it serves,
// the sink its request records go to, and the resources to release. A zero
// value (nil indexer, feed and sink, no-op cleanup) is the not-configured case.
type builtIndexer struct {
	indexer *indexer.Indexer
	feed    *indexer.Feed
	sink    *telemetry.Sink
	cleanup func()
}

var (
	_ indexer.RequestSink = (*telemetry.Sink)(nil)
	_ indexer.KeyVerifier = (*feedkeys.Verifier)(nil)
)

// buildIndexer wires the Torznab feed server the daemon runs alongside the compare
// loop, or the zero builtIndexer when ix names no Prowlarr Torznab URL (the
// listener's Torznab tree then answers API Disabled). The curation set and RSS feeds it serves come from
// the compare cycle, in-process once wired and from the stored feed on restart.
// Its request records go to a sink on db, whose flushes observe the indexer
// listener's component. now is the daemon's clock, which the feed writer
// stamps the served items by; trusted are the listener's trusted proxies, which
// the feed resolves its callers over as the UI tree does.
func buildIndexer(ix *settings.Indexer, held *heldSecrets, db *openedStore, s *storeSchema, calls outbound, rt http.RoundTripper, now func() time.Time, trusted []netip.Prefix) builtIndexer {
	if !ix.Configured() {
		return builtIndexer{cleanup: func() {}}
	}
	log := indexerLogger(slog.Default())
	up := upstreamConfig(ix, held, calls)
	prowlarrHTTP := newProwlarrClient(rt)

	feed := &indexer.Feed{}
	verifier := s.feedKeys.Verifier(db.db, held.feed.value)
	sink := telemetry.NewSink(db.db, s.telemetry, now, observeIndexer(s, verifier))
	srv := indexer.New(&indexer.Config{
		Requests:       sink,
		Keys:           verifier,
		Feed:           feed,
		TrustedProxies: trusted,
		Now:            now,
		UpstreamConfig: up,
	}, log, prowlarrHTTP)
	cleanup := func() {
		prowlarrHTTP.CloseIdleConnections()
	}
	return builtIndexer{indexer: srv, feed: feed, sink: sink, cleanup: cleanup}
}

// readSources are the read endpoints' sources from outside the store.
type readSources struct {
	// feed is the served Torznab snapshot, nil with no feed.
	feed *indexer.Feed
	held *heldSecrets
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
		Store: db.Reader(), Inputs: s.inputs, View: s.view, Triage: s.triage, Grabs: s.grabs, Runs: s.runs,
		Settings: s.settings, Overrides: s.overrides, FeedItems: s.feed, Health: s.health,
		FeedKeys: s.feedKeys, Telemetry: s.telemetry, Feed: src.feed,
		Activity: activity.New(s.runs, s.health, s.grabs, backfills(s.watch)),
		Held:     src.held.held, FeedKey: secretSources[src.held.feed.source],
		Work: src.work, Gates: src.gates, Deadline: src.deadline, Now: src.now, Build: src.build,
	}
}

// secretSources is each channel SEADEX_SCOUT_FEED_KEY's value can come
// from, as the wire names it.
var secretSources = map[envx.SecretSource]wire.SecretSource{
	envx.SecretSourceEnv: wire.SourceEnv, envx.SecretSourceFile: wire.SourceFile,
}

// listenerParts are what the listeners serve beside the feed.
type listenerParts struct {
	reads      *server.Reads
	metrics    *obs.Metrics
	hosts      *server.Hosts
	auth       *server.AuthTree
	live       *live.Live
	passes     server.Passes
	dismissals *triage.Commands
	ignores    server.Ignores
	saves      server.SettingsWriter
	keyRW      server.FeedKeyWriter
	overrides  server.OverrideWriter
	entries    *keylock.Set[int]
	keys       server.KeyLister
	verify     server.EntryVerifier
	preview    server.OverridePreviewer
	conn       server.ConnectionTester
}

// buildServer is the listeners' server over bi's feed and p, admitting what
// p.hosts names, with the web UI at "/" answering its refusals in the API's
// envelope.
func buildServer(d *composeDeps, bi *builtIndexer, p *listenerParts) (*server.Server, error) {
	ui, err := webui.Handler(server.Responder(), slog.Default())
	if err != nil {
		slog.Error("the web UI's embedded bundle does not read", "error", err)
		return nil, err
	}
	cfg := listenerConfig(d)
	cfg.UI = ui
	cfg.Hosts, cfg.Auth = p.hosts, p.auth
	cfg.Deps.Reads, cfg.Deps.Live = p.reads, p.live
	cfg.Deps.Passes, cfg.Deps.EntryLocks, cfg.Deps.Ignores, cfg.Deps.Keys = p.passes, p.entries, p.ignores, p.keys
	cfg.Deps.Verifier, cfg.Deps.Dismissals, cfg.Deps.Connections = p.verify, p.dismissals, p.conn
	cfg.Deps.Settings, cfg.Deps.FeedKeys, cfg.Deps.LogLevel = p.saves, p.keyRW, logLevel
	cfg.Deps.Overrides, cfg.Deps.Previewer = p.overrides, p.preview
	cfg.Deps.Metrics, cfg.Deps.RecordHTTP = p.metrics.Handler(), p.metrics.RecordHTTP
	if bi.indexer != nil {
		cfg.Torznab = bi.indexer.Handler()
	}
	return server.New(&cfg)
}

// authInputs are what the account composition is built over.
type authInputs struct {
	db       *store.Store
	accounts *accounts.Store
	security *settings.Security
	errors   access.ErrorWriter
	// keys is the key file's Sealer, which opens the accounts key pair.
	keys *sealed.Sealer
	// oidcSecret is the OIDC client secret held at start.
	oidcSecret masked.Secret
	// closers are told of every ended session and revoked key.
	closers []accounts.Closer
}

// composeAuth is the account composition over in, or nil, with an ERROR,
// when it cannot be built; sign-in then answers 503 auth_unavailable and the
// rest of the daemon runs.
func composeAuth(ctx context.Context, d *composeDeps, in *authInputs) *accounts.Auth {
	var keys accounts.Secrets
	var found bool
	err := in.db.View(ctx, func(r *bolttable.ReadTx) error {
		var rerr error
		keys, found, rerr = d.schema.accounts.Secrets(r, in.keys)
		return rerr
	})
	if err == nil && !found {
		err = errors.New("the accounts key pair is not stored")
	}
	if err == nil {
		var auth *accounts.Auth
		auth, err = accounts.Compose(ctx, &accounts.Deps{
			Store: in.accounts, Settings: d.schema.settings, Errors: in.errors, ClientFrom: server.ClientFrom,
			Logger: slog.Default(), SignInPath: server.SignInPath, Trusted: d.listen.proxies,
			Scopes: wirespec.Scopes, Secrets: keys,
			SetupTokenPath: d.setupToken, Security: *in.security,
			OIDCClient: oidcClient(&d.upstream), OIDCClientSecret: in.oidcSecret,
			Closers: in.closers, OutsideSignIn: outsideSignIn(in.db, d.schema.health, d.clock.Now),
		})
		if err == nil {
			return auth
		}
	}
	slog.Error("sign-in is unavailable: the account service did not start", "error", err)
	return nil
}

// oidcTimeout bounds each OIDC discovery, JWKS and token call.
const oidcTimeout = 10 * time.Second

// oidcClient is the OIDC provider's outbound client over up's OIDC
// transport.
func oidcClient(up *upstreams) *http.Client {
	c := httpclient.New(oidcTimeout)
	if up.oidc != nil {
		c.Transport = up.oidc
	}
	return c
}

// authShutdownTimeout bounds the account service's stop: its sweep and a
// running write of the new account's seen mark.
const authShutdownTimeout = 10 * time.Second

func shutdownAuth(auth *accounts.Auth) {
	if auth == nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), authShutdownTimeout)
	defer cancel()
	if err := auth.Shutdown(ctx); err != nil {
		slog.Error("the account service did not stop cleanly", "error", err)
	}
}

// adminCommands are the admin socket's commands over the composed daemon.
type adminCommands struct{ c *composed }

var _ admin.Commands = adminCommands{}

func (a adminCommands) TemporaryPassword(ctx context.Context, keepKeys bool) (account.IssuedTemporaryPassword, error) {
	if a.c.auth == nil {
		return account.IssuedTemporaryPassword{}, admin.ErrUnavailable
	}
	return a.c.auth.IssueTemporaryPassword(ctx, keepKeys)
}

func (a adminCommands) IssueSetupToken(ctx context.Context) (access.Secret, error) {
	if a.c.auth == nil {
		return access.Secret{}, admin.ErrUnavailable
	}
	return a.c.auth.IssueSetupToken(ctx)
}

// authTree is auth's routes and guard inputs for the listener, nil with no
// composition.
func authTree(auth *accounts.Auth, errs access.ErrorWriter) *server.AuthTree {
	if auth == nil {
		return nil
	}
	return &server.AuthTree{
		Routes: auth.Routes(), Errors: errs, Authenticator: auth.Authenticator(),
		Audit: auth.Audit, RecentAuth: auth.RecentAuth(), Origins: auth.Service().Origins,
	}
}

// listenerConfig is the listeners' configuration in both modes.
func listenerConfig(d *composeDeps) server.Config {
	return server.Config{
		Addr:                d.listen.addr,
		OpsAddr:             d.listen.ops,
		TrustedProxies:      d.listen.proxies,
		TorznabWriteTimeout: indexer.WriteTimeout(),
		Deps:                server.Deps{Health: d.marks.Checks()},
	}
}

// observeIndexer is the sink's observer: the indexer listener's component
// from the stored Indexer and Connections parts and the request records'
// summary at now. The parts are read inside the observation's write, not
// with the summary, so a save that unconfigured the indexer or disabled an
// arr meanwhile is the one observed. The listener is not observed yet, so it
// never reads failed. The listener reads no_feed_key while keys verifies no
// key at all.
func observeIndexer(s *storeSchema, keys *feedkeys.Verifier) telemetry.ObserveFunc {
	return func(tx *store.Tx, sum *telemetry.Summary, now time.Time) error {
		part, err := s.settings.Indexer(tx.Read())
		if err != nil {
			return err
		}
		noFeedKey, err := keys.NoneSet(tx.Read())
		if err != nil {
			return err
		}
		conn, err := s.settings.Connections(tx.Read())
		if err != nil {
			return err
		}
		f := healthstate.IndexerFacts{
			Now: now, Configured: part.Configured(), NoFeedKey: noFeedKey,
			BadAPIKey24h: sum.BadKey24h, Truncation: sum.Truncated24h,
		}
		for p, reads := range sum.Reads {
			f.Pairs = append(f.Pairs, healthstate.ReadPair{ID: pairID(p), Reads: reads})
		}
		for _, c := range part.ExpectedCallers {
			pair := callerPair(&c)
			f.Callers = append(f.Callers, healthstate.CallerFacts{
				RecordedAt: c.RecordedAt.Time(), Arr: c.Arr, Reads: sum.Reads[pair], Pair: pairID(pair),
			})
		}
		if _, err = s.health.ObserveFeedRejections(tx, sum.BadKey24h, now); err != nil {
			return err
		}
		_, err = s.health.ObserveIndexer(tx, &f, enabledClasses(&conn))
		return err
	}
}

// enabledClasses are the feed classes of conn's enabled arrs.
func enabledClasses(conn *settings.Connections) []string {
	var classes []string
	for _, a := range []struct {
		name    string
		enabled bool
	}{{"sonarr", conn.Sonarr.Enabled}, {"radarr", conn.Radarr.Enabled}} {
		if a.enabled {
			classes = append(classes, string(arrClass(a.name)))
		}
	}
	return classes
}

// arrClass is the class arr reads the feed as: Sonarr TV, Radarr Movies.
func arrClass(arr string) telemetry.Class {
	if arr == "sonarr" {
		return telemetry.ClassTV
	}
	return telemetry.ClassMovies
}

// callerPair is the (key, class) pair whose reads are c's.
func callerPair(c *settings.ExpectedCaller) telemetry.Pair {
	return telemetry.Pair{Key: telemetry.Key{ID: c.KeyID, Env: c.EnvKey}, Class: arrClass(c.Arr)}
}

func pairID(p telemetry.Pair) healthstate.PairID {
	return healthstate.PairID{Class: string(p.Class), KeyID: p.Key.ID, EnvKey: p.Key.Env}
}

// revokeFeedKey revokes stored feed key id at now in tx, forgets its TV and
// Movies pairs and restarts the expected callers naming it, so its silence
// stops failing the indexer listener and its callers wait for their new key.
// It refuses an absent key with feedkeys.ErrNoKey and leaves a revoked key
// as it is. The verifier refuses the key from the first request after tx
// commits.
func (s *storeSchema) revokeFeedKey(tx *store.Tx, id uint64, now time.Time) error {
	k, found, err := s.feedKeys.Get(tx.Read(), id)
	switch {
	case err != nil:
		return err
	case !found:
		return feedkeys.ErrNoKey
	case !k.RevokedAt.IsZero():
		return nil
	}
	if err := s.feedKeys.Revoke(tx, id, now); err != nil {
		return err
	}
	for _, class := range []telemetry.Class{telemetry.ClassTV, telemetry.ClassMovies} {
		if err := s.health.ForgetPair(tx, pairID(telemetry.Pair{Class: class, Key: telemetry.Key{ID: id}}), now); err != nil {
			return err
		}
	}
	return s.settings.RestartCallersOfKey(tx, id, now)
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
// since the arr's problem episode, opened by the first full check's walk, is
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

// dailyCare is the care after a full check: the backup, Verify, then the
// daily retention functions. A failure is logged and the next one still runs.
func dailyCare(ctx context.Context, db *store.Store, now func() time.Time) {
	if _, err := db.Backup(ctx, now()); err != nil && ctx.Err() == nil {
		slog.Error("store backup failed", "error", err)
	}
	if err := db.Verify(ctx); err != nil && ctx.Err() == nil {
		slog.Error("store verify failed", "error", err)
	}
	db.RunCare(ctx, store.Daily, now(), func() {})
}

// careLease is the hourly care loop's health lease: an hour, then the
// longest gap between two beats in one hour's care, a write.
var careLease = health.Lease{Interval: time.Hour, Cycles: 1, Timeout: store.WriteAllowance, Attempts: 1}

// runCare writes the calls c's folder holds and runs the hourly retention
// functions on each tick of c's care loop until ctx ends, beating that loop
// after the wake and after each write.
func runCare(ctx context.Context, c *composed) {
	lp := c.loops.care
	for {
		select {
		case <-ctx.Done():
			return
		case now := <-lp.C():
			lp.Beat()
			hourlyCare(ctx, c.db.db, c.calls, now, lp.Beat)
		}
	}
}

// runSink runs c's request sink until ctx ends, beating c's telemetry loop
// after each flush tick. With no indexer configured there is no sink, and it
// returns nil at once.
func runSink(ctx context.Context, c *composed) error {
	if c.indexer.sink == nil {
		return nil
	}
	return c.indexer.sink.Run(ctx, c.loops.telemetry.Beat)
}

// hourlyCare is one hour's care: the calls folder holds are written, then
// the hourly retention functions run, beat called after each write.
func hourlyCare(ctx context.Context, db *store.Store, folder *telemetry.Folder, now time.Time, beat func()) {
	flushCalls(ctx, folder)
	beat()
	db.RunCare(ctx, store.Hourly, now, beat)
}

// outbound is where the outbound clients report their calls: Prowlarr's
// per-scope facts and every client's call buckets; prowlarr is each scope's
// gate with the Prowlarr key bound on it, nil sending ungated.
type outbound struct {
	scopes   *indexer.ScopeCalls
	folder   *telemetry.Folder
	prowlarr func(scope string) indexer.ScopeGate
}

// prowlarrGates binds key once on each Prowlarr scope's gate in gs, under
// ctx, so the server's searches and the feed writer's harvest share it.
func prowlarrGates(ctx context.Context, gs *gates.Gates, key masked.Secret) func(scope string) indexer.ScopeGate {
	bound := make(map[string]indexer.ScopeGate, len(feedscope.Names()))
	for _, scope := range feedscope.Names() {
		g := gs.Gate(gates.Prowlarr(scope))
		bound[scope] = indexer.ScopeGate{Gate: g, Binding: g.Bind(ctx, key)}
	}
	return func(scope string) indexer.ScopeGate { return bound[scope] }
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

// keyGate is a gate an outbound key is bound on, and the component it
// shows on.
type keyGate struct{ gate, component string }

// keyGates are the gates each outbound key is bound on, each with its
// connection's component. The Prowlarr key is bound on both scopes' gates,
// and its verdict is the worse of the two.
var keyGates = map[settings.SecretName][]keyGate{
	settings.SecretSonarrAPIKey: {{gates.Sonarr, healthstate.ComponentID(healthstate.KindArr, string(wire.ArrSonarr))}},
	settings.SecretRadarrAPIKey: {{gates.Radarr, healthstate.ComponentID(healthstate.KindArr, string(wire.ArrRadarr))}},
	settings.SecretProwlarrKey: {
		{gates.ProwlarrNyaa, healthstate.ComponentID(healthstate.KindProwlarr, feedscope.Nyaa)},
		{gates.ProwlarrAB, healthstate.ComponentID(healthstate.KindProwlarr, feedscope.AB)},
	},
}

// gateReader reads the gates' states for /api/health and the settings
// answers, and the keys they turned off for /metrics.
type gateReader struct {
	gates *gates.Gates
	// bound is the key each outbound secret's gates send now (boundKey).
	bound func(settings.SecretName) masked.Secret
}

// boundKey is the key each outbound secret's gates send now: an arr key as
// the fetch configuration sends it, which follows each Connections save,
// and the Prowlarr key bound at start, which applies at the next start with
// the rest of the Indexer part.
func boundKey(fetch *fetchConfig, prowlarr masked.Secret) func(settings.SecretName) masked.Secret {
	return func(name settings.SecretName) masked.Secret {
		if name == settings.SecretProwlarrKey {
			return prowlarr
		}
		return fetch.key(name)
	}
}

// states is every gated component's gate state, every bound key's verdict and
// every connection whose URL its gate refused, read from the gates' memory
// alone.
func (gr *gateReader) states() *healthstate.GateReads { return gr.statesOf(gr.boundKeys()) }

// boundKeys is each outbound key bound now, read once for one answer.
func (gr *gateReader) boundKeys() map[settings.SecretName]masked.Secret {
	out := make(map[settings.SecretName]masked.Secret, len(keyGates))
	for name := range keyGates {
		if key := gr.bound(name); !key.IsZero() {
			out[name] = key
		}
	}
	return out
}

// statesOf is states over keys.
func (gr *gateReader) statesOf(keys map[settings.SecretName]masked.Secret) *healthstate.GateReads {
	out := &healthstate.GateReads{Gates: make(map[string]callgate.State, len(gatedComponents)), Keys: map[string]healthstate.KeyRead{}}
	for id, name := range gatedComponents {
		out.Gates[id] = gr.gates.State(name)
	}
	for name := range keys {
		out.Keys[string(name)] = keyRead(keyGates[name], out.Gates)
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
			k = healthstate.KeyRead{Code: c, Upstream: kg.component}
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
	keys := gr.boundKeys()
	out := gr.statesOf(keys)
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

// prowlarrCalls is the observer of a Prowlarr scope's calls.
func (o outbound) prowlarrCalls(scope string) httpclient.Observer {
	return o.folder.Calls(healthstate.ComponentID(healthstate.KindProwlarr, scope))
}

// flushCalls writes the calls folder holds; a failed write keeps them for
// the next flush.
func flushCalls(ctx context.Context, folder *telemetry.Folder) {
	if err := folder.Flush(ctx); err != nil && ctx.Err() == nil {
		slog.Warn("call buckets not stored; the next flush retries them", "error", err)
	}
}

// lastCallsFlushTimeout bounds the shutdown's flush, which runs once the
// daemon's context has ended.
const lastCallsFlushTimeout = 10 * time.Second

// lastCallsFlush writes the calls folded since the last flush at shutdown,
// after every client has stopped and before the store closes.
func lastCallsFlush(folder *telemetry.Folder) {
	ctx, cancel := context.WithTimeout(context.Background(), lastCallsFlushTimeout)
	defer cancel()
	if err := folder.Flush(ctx); err != nil {
		slog.Warn("the last call buckets were not stored", "error", err)
	}
}

// runWatch runs c's arr watch on its loop's 60-second beat tick over the
// arrs the fetch configuration holds until ctx ends, holding every round
// until a full check has completed.
func runWatch(ctx context.Context, c *composed) {
	c.watch.Run(ctx, watchLoop(c, c.loops.watch.C()))
}

// watchLoop is c's arr watch loop on ticks, beating c's watch loop.
func watchLoop(c *composed, ticks <-chan time.Time) arrwatch.Loop {
	return arrwatch.Loop{
		Ticks: ticks, Beat: c.loops.watch.Beat, Targets: c.fetch.watched,
		Ready: func() bool { return !c.ex.LastCompletedFull().IsZero() },
	}
}

// holdLogInterval is how often the hold state repeats its ERROR line.
const holdLogInterval = 10 * time.Minute

// openOrHold opens d's store. An *OpenError is answered with the hold state:
// its class is set on d.marks and the error, which keeps the file's lock, is
// returned with a nil error. Any other error, ErrLocked among them, is the
// daemon's exit.
func openOrHold(ctx context.Context, d *composeDeps) (openedStore, *store.OpenError, error) {
	opts := d.open
	opts.Now = d.clock.Now
	db, err := openStore(ctx, &d.schema, d.path, opts)
	if err == nil {
		return db, nil, nil
	}
	if oerr, ok := errors.AsType[*store.OpenError](err); ok {
		d.marks.SetStoreUnavailable(healthmark.OpenClass(oerr.Reason))
		return openedStore{}, oerr, nil
	}
	return openedStore{}, nil, err
}

// holdServer is the listener in the hold state for oerr.
func holdServer(d *composeDeps, oerr *store.OpenError) (*server.Server, error) {
	cfg := listenerConfig(d)
	cfg.Hold = oerr.Reason
	cfg.Hosts = server.NewHosts(server.HostsConfig{Log: slog.Default(), Allowed: d.listen.hosts, Hold: true})
	cfg.Deps.Metrics = obs.NewHold().Handler()
	return server.New(&cfg)
}

// serveHold holds the daemon until ctx ends: no passes and no store
// writes, the health reason standing, and one ERROR line at start and every
// holdLogInterval naming the newest backup in backupDir.
func serveHold(ctx context.Context, oerr *store.OpenError, backupDir string, marks *healthmark.Status) {
	marks.Ready()
	logHold := func() {
		slog.Error("the store cannot be opened; stop the container, then run `seadex-scout store restore <backup>` "+
			"or `seadex-scout store reset` in a one-off container and start it again",
			"reason", string(oerr.Reason), "error", oerr.Err, "newest_backup", newestBackup(backupDir))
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

// newestBackup is the name of the newest backup in dir, "none" when it holds
// none and "unreadable" when it cannot be listed.
func newestBackup(dir string) string {
	backups, err := store.Backups(dir)
	switch {
	case err != nil:
		slog.Error("the backups cannot be listed", "dir", dir, "error", err)
		return "unreadable"
	case len(backups) == 0:
		return "none"
	}
	return filepath.Base(backups[0].Path)
}
