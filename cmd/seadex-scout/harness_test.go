package main

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/cplieger/access"
	"github.com/cplieger/animap/mapread"
	"github.com/cplieger/go/core/masked"
	"github.com/cplieger/go/core/sealed"
	"github.com/cplieger/go/httpwire"
	"github.com/cplieger/go/sqlitestore"
	"github.com/cplieger/seadex-scout/internal/feedkeys"
	"github.com/cplieger/seadex-scout/internal/healthmark"
	"github.com/cplieger/seadex-scout/internal/indexer"
	"github.com/cplieger/seadex-scout/internal/mapping"
	"github.com/cplieger/seadex-scout/internal/passes"
	"github.com/cplieger/seadex-scout/internal/scout"
	"github.com/cplieger/seadex-scout/internal/seadex"
	"github.com/cplieger/seadex-scout/internal/server"
	"github.com/cplieger/seadex-scout/internal/settings"
	"github.com/cplieger/seadex-scout/internal/store"
	"github.com/cplieger/seadex-scout/internal/wire"
)

// opHarness is a test's own write.
var opHarness = store.Op{Name: "test.write"}

// harnessOptions shapes one harness store.
type harnessOptions struct {
	beforeLines func(ctx context.Context)
	// trustedProxies are the listener's trusted proxies.
	trustedProxies []string
	// hosts are the names the app answers to.
	hosts []string
	// feed configures the Torznab feed over the Prowlarr fake.
	feed bool
	// abFeed also sets the AnimeBytes Torznab URL over the Prowlarr fake.
	abFeed bool
	// feedExcludeTags are the SeaDex tags filters.exclude_tags keeps out of
	// the feed.
	feedExcludeTags []string
	// excludeSpecials sets filters.exclude_specials.
	excludeSpecials bool
	// noSeed composes over the stored settings as they are: no part is
	// saved before compose reads them.
	noSeed bool
	// build is the binary's build name; "" is "harness".
	build string
	// keys are the daemon's secrets; nil is harnessKeys.
	keys *testSecrets
	// keyWait is composeDeps.keyWait.
	keyWait time.Duration
	// inBubble composes for a synctest bubble: the wall clock instead of
	// the harness clock, the fakes served in memory (memoryFakes), and
	// seed saved instead of parts' arrs and indexer.
	inBubble bool
	seed     []settings.Part
	// emptyFolder leaves the folder empty for the start, in place of a store
	// just made.
	emptyFolder bool
}

// armedFault refuses every write, or only one op's, while armed, counts the
// writes that came to their end and the store's OnUnknown calls, which
// replace the daemon's cancel.
type armedFault struct {
	err error
	// atEnd, while set, runs at the end of each write, by its op's name, the
	// write holding the store's turn. Set it before the writes it sees.
	atEnd   func(op string)
	db      *sqlitestore.DB
	op      string
	mu      sync.Mutex
	writes  atomic.Int64
	unknown atomic.Int64
	// told counts the writes that changed what a page shows, and topics those
	// that named each topic.
	told   atomic.Uint64
	topics sync.Map
}

func (a *armedFault) arm(err error) { a.armOp("", err) }

// armOp refuses only the writes of the op named op, every write for "". A
// pass's run-start write comes before its publish, so a publish fault needs
// the run row stored to leave it started.
func (a *armedFault) armOp(op string, err error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.op, a.err = op, err
}

func (a *armedFault) disarm() { a.arm(nil) }

func (a *armedFault) refuse(op string) error {
	a.writes.Add(1)
	if a.atEnd != nil {
		a.atEnd(op)
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.op != "" && op != a.op {
		return nil
	}
	return a.err
}

// storeOptions are o's open hooks over armed.
func (o *harnessOptions) storeOptions(armed *armedFault) store.Options {
	return store.Options{
		Build: cmp.Or(o.build, "harness"), Refuse: armed.refuse, OnUnknown: func() { armed.unknown.Add(1) },
		Opened: func(db *sqlitestore.DB) { armed.db = db }, BeforeLines: o.beforeLines,
		Told: func(topics []string) {
			armed.told.Add(1)
			for _, topic := range topics {
				n, _ := armed.topics.LoadOrStore(topic, &atomic.Uint64{})
				n.(*atomic.Uint64).Add(1)
			}
		},
	}
}

// noCall is the call of a read entry that takes no parameter.
var noCall = httpwire.Call[httpwire.None, httpwire.None, httpwire.None, httpwire.None]{}

// apiHealth is what rd's handler of GET /api/health answers.
func apiHealth(t harnessT, rd *server.Reads) wire.Health {
	t.Helper()
	h, err := rd.HealthList(t.Context(), noCall)
	if err != nil {
		t.Fatalf("GET /api/health: %v", err)
	}
	return h
}

// wantAPIStore fails t unless the store component GET /api/health answers
// from rd is in state for reason.
func wantAPIStore(t harnessT, rd *server.Reads, what string, state wire.HealthState, reason string) {
	t.Helper()
	for _, c := range apiHealth(t, rd).Components {
		if c.Kind != wire.ComponentStore {
			continue
		}
		if c.State != state || c.Reason != reason {
			t.Errorf("%s: GET /api/health's store = %s %q, want %s %q", what, c.State, c.Reason, state, reason)
		}
		return
	}
	t.Errorf("%s: GET /api/health lists no store component", what)
}

// storeDeps is a composeDeps over the store in dir
// with no settings and no secrets, whose upstreams are unset, so nothing it
// builds reaches a network until a pass runs.
func storeDeps(t testing.TB, dir string, marks *healthmark.Status) composeDeps {
	t.Helper()
	return composeDeps{
		marks:    marks,
		clock:    passes.WallClock{},
		schema:   newStoreSchema(time.Now),
		dir:      dir,
		keyPath:  filepath.Join(dir, "keys", "seadex-scout.key"),
		open:     store.Options{Build: "harness"},
		upstream: upstreams{mapping: mapread.Source{Repo: mapping.DefaultRepo}},
	}
}

// testSecrets are a test's secrets, "" for one that is not set: the four of
// Settings and feedKey, the text of a feed key named harnessFeedKey.
type testSecrets struct {
	sonarrKey, radarrKey, prowlarrKey, abPasskey, feedKey string
}

// byName is each fixed secret's value.
func (s *testSecrets) byName() map[settings.SecretName]string {
	return map[settings.SecretName]string{
		settings.SecretSonarrAPIKey: s.sonarrKey, settings.SecretRadarrAPIKey: s.radarrKey,
		settings.SecretProwlarrKey: s.prowlarrKey, settings.SecretABPasskey: s.abPasskey,
	}
}

// held is s as the composition root holds it after a start.
func (s *testSecrets) held() *heldSecrets {
	stored := map[settings.SecretName]settings.Secret{}
	values := s.byName()
	for _, name := range settings.SecretNames() {
		stored[name] = settings.Secret{State: settings.SecretNotSet}
		if v := values[name]; v != "" {
			stored[name] = settings.Secret{Value: masked.NewSecret(v), State: settings.SecretSet}
		}
	}
	return newHeldSecrets(stored)
}

// outbound are s's keys as a fetch configuration sends them.
func (s *testSecrets) outbound() outboundKeys { return heldKeys(s.held()) }

// isSecret reports whether s is name's line in a credentials detail.
func isSecret(s *wire.CredentialSecret, name settings.SecretName) bool {
	part, path, _ := settings.SecretField(name)
	return s.Part == string(part) && s.Path == path
}

// secretNamed is the fixed secret a credentials line names by its part and
// path.
func secretNamed(s *wire.CredentialSecret) settings.SecretName {
	for _, name := range settings.SecretNames() {
		if isSecret(s, name) {
			return name
		}
	}
	return ""
}

// harnessKeys are the pass harness's secrets: every fake's key is test-key,
// and no feed key is set.
var harnessKeys = testSecrets{sonarrKey: "test-key", radarrKey: "test-key", prowlarrKey: "test-key"}

// differs reports whether stored holds another value than keys for any
// stored secret.
func differs(stored map[settings.SecretName]settings.Secret, keys *testSecrets) bool {
	values := keys.byName()
	for _, name := range settings.SecretNames() {
		want, have := values[name], stored[name]
		if (want == "") != (have.State == settings.SecretNotSet) || (want != "" && have.Value.Reveal() != want) {
			return true
		}
	}
	return false
}

// harnessFeedKey names the feed key testSecrets.feedKey is the text of.
const harnessFeedKey = "Harness"

// seedFeedKey stores text as the feed key harnessFeedKey once; "" stores
// none.
func seedFeedKey(ctx context.Context, st *store.Store, t *feedkeys.Tables, at time.Time, text string) error {
	if text == "" {
		return nil
	}
	hash := []byte(access.APIKeyHash(text).Reveal())
	err := st.Write(ctx, feedkeys.OpWrite, func(tx *store.Tx) error {
		_, err := t.Create(tx, &feedkeys.New{Name: harnessFeedKey, Hash: hash}, at)
		return err
	})
	if errors.Is(err, feedkeys.ErrDuplicateHash) {
		return nil
	}
	return err
}

// seedSecretRows is a compose seed step that saves keys' stored secrets as
// the owner does in Settings: each one whose stored value differs is set,
// or cleared when keys leaves it empty, so a reopen with another key uses it.
// A start with no key file saves none, as the owner could not either.
func seedSecretRows(t *settings.Tables, now func() time.Time, keys *testSecrets) func(context.Context, *store.Store) error {
	return func(ctx context.Context, st *store.Store) error {
		var stored map[settings.SecretName]settings.Secret
		err := st.View(ctx, func(r *store.ReadTx) (err error) {
			stored, err = t.Secrets(r)
			return err
		})
		if err != nil || !differs(stored, keys) {
			return err
		}
		return st.Write(ctx, settings.OpSave, func(tx *store.Tx) error {
			stored, err := t.Secrets(tx.Read())
			if err != nil {
				return err
			}
			values := keys.byName()
			edits := map[settings.PartName]*settings.SecretEdit{}
			for _, name := range settings.SecretNames() {
				part, path, _ := settings.SecretField(name)
				want, have := values[name], stored[name]
				e := edits[part]
				if e == nil {
					e = &settings.SecretEdit{Set: map[string]masked.Secret{}}
					edits[part] = e
				}
				switch {
				case want == "" && have.State != settings.SecretNotSet:
					e.Clear = append(e.Clear, path)
				case want != "" && (have.State != settings.SecretSet || have.Value.Reveal() != want):
					e.Set[path] = masked.NewSecret(want)
				}
			}
			for _, part := range settings.Parts() {
				e := edits[part]
				if e == nil || len(e.Set)+len(e.Clear) == 0 {
					continue
				}
				p, err := t.Part(tx.Read(), part)
				if err != nil {
					return err
				}
				m, err := t.Meta(tx.Read(), part)
				if err != nil {
					return err
				}
				_, err = t.ApplySave(tx, &settings.Save{Part: p, Secrets: *e, Against: store.Against{Tag: m.Stamp.Tag}}, now())
				switch {
				case errors.Is(err, sealed.ErrNoKey):
					return nil
				case err != nil:
					return err
				}
			}
			return nil
		})
	}
}

// parts are the settings a pass harness runs under: both arrs on over up,
// o's filters, and the Nyaa Torznab URL over up's
// Prowlarr when o.feed (the AnimeBytes one when o.abFeed).
func (o *harnessOptions) parts(up *upstreamFakes) []settings.Part {
	filters := &settings.Filters{ExcludeSpecials: o.excludeSpecials}
	for _, tag := range o.feedExcludeTags {
		if filters.ExcludeTags == nil {
			filters.ExcludeTags = map[string][]string{}
		}
		filters.ExcludeTags[tag] = []string{"feed"}
	}
	ix := &settings.Indexer{}
	if o.feed {
		ix.NyaaTorznabURL = up.prowlarr.URL + "/1/api"
	}
	if o.abFeed {
		ix.ABTorznabURL = up.prowlarr.URL + "/2/api"
	}
	return []settings.Part{
		&settings.Connections{
			Sonarr: settings.Arr{Enabled: true, URL: up.sonarr.URL},
			Radarr: settings.Arr{Enabled: true, URL: up.radarr.URL},
		},
		filters, ix,
	}
}

// seedParts is a compose seed that saves each of parts whose stored value
// differs, with save hooks that do nothing: the next pass judges under the
// saved parts.
func seedParts(t *settings.Tables, now func() time.Time, parts []settings.Part) func(context.Context, *store.Store) error {
	return func(ctx context.Context, st *store.Store) error {
		var changed []settings.Part
		var loaded []uint64
		err := st.View(ctx, func(r *store.ReadTx) error {
			for _, p := range parts {
				want, err := settings.Validate(p)
				if err != nil {
					return err
				}
				stored, err := storedPart(t, r, p.PartName())
				if err != nil {
					return err
				}
				if reflect.DeepEqual(stored, want) {
					continue
				}
				m, err := t.Meta(r, p.PartName())
				if err != nil {
					return err
				}
				changed, loaded = append(changed, want), append(loaded, m.Version)
			}
			return nil
		})
		if err != nil || len(changed) == 0 {
			return err
		}
		t.Bind(settings.Hooks{
			Rejudge:     func(*store.Tx) (settings.Rejudged, error) { return settings.Rejudged{}, nil },
			Unconfigure: func(*store.Tx, settings.Removed, time.Time) error { return nil },
		})
		return st.Write(ctx, settings.OpSave, func(tx *store.Tx) error {
			for i, p := range changed {
				if _, err := t.Apply(tx, p, loaded[i], now()); err != nil {
					return err
				}
			}
			return nil
		})
	}
}

// storedPart reads part name as r holds it.
func storedPart(t *settings.Tables, r *store.ReadTx, name settings.PartName) (settings.Part, error) {
	switch name {
	case settings.PartConnections:
		p, err := t.Connections(r)
		return &p, err
	case settings.PartFilters:
		p, err := t.Filters(r)
		return &p, err
	case settings.PartIndexer:
		p, err := t.Indexer(r)
		return &p, err
	case settings.PartChecks:
		p, err := t.Checks(r)
		return &p, err
	case settings.PartDisplay:
		p, err := t.Display(r)
		return &p, err
	}
	return nil, fmt.Errorf("storedPart: no reader for %s", name)
}

// passHarness is the daemon as compose builds it, over the upstream fakes and
// a settable clock, with a store under a test directory.
type passHarness struct {
	up    *upstreamFakes
	clock *harnessClock
	armed *armedFault
	dir   string
	c     composed
	// feed is the composed scout's feed writer, nil with no feed.
	feed *faultyFeed
	// feedFault, while set, fails every full check's feed rebuild.
	feedFault atomic.Bool
	// executing counts the passes the composed executor is running.
	executing atomic.Int32
	// parked, while set, holds each pass of the composed executor after its
	// pass function returns until the channel closes (parkReturns).
	parked atomic.Pointer[chan struct{}]
	deps   composeDeps
	// ownerUser is the owner account once owner created it.
	ownerUser *access.User
	// hints are the Account-Hint each session's read answered, by session
	// token, for its writes' Account-Expect.
	hints   map[string]string
	hintsMu sync.Mutex
	closed  bool
}

var errFeedFault = errors.New("harness: feed rebuild fault")

// faultyFeed is a feed writer whose Catalogue fails while fail is set, and
// which records every feed pass it builds.
type faultyFeed struct {
	scout.FeedWriter
	fail  *atomic.Bool
	built []*indexer.Publication
	mu    sync.Mutex
}

func (f *faultyFeed) Catalogue(ctx context.Context, entries []seadex.Entry, info indexer.FeedInfo) (*indexer.Publication, error) {
	if f.fail.Load() {
		return nil, errFeedFault
	}
	return f.record(f.FeedWriter.Catalogue(ctx, entries, info))
}

func (f *faultyFeed) Rebuild(ctx context.Context, entries []seadex.Entry, info indexer.FeedInfo) (*indexer.Publication, error) {
	return f.record(f.FeedWriter.Rebuild(ctx, entries, info))
}

func (f *faultyFeed) RebuildIn(ctx context.Context, r *store.ReadTx, entries []seadex.Entry, info indexer.FeedInfo) (*indexer.Publication, error) {
	return f.record(f.FeedWriter.RebuildIn(ctx, r, entries, info))
}

func (f *faultyFeed) record(p *indexer.Publication, err error) (*indexer.Publication, error) {
	if err == nil {
		f.mu.Lock()
		f.built = append(f.built, p)
		f.mu.Unlock()
	}
	return p, err
}

// take returns the feed passes built since the last take, oldest first.
func (f *faultyFeed) take() []*indexer.Publication {
	f.mu.Lock()
	defer f.mu.Unlock()
	built := f.built
	f.built = nil
	return built
}

// harnessT is what the pass harness needs of a test: a *testing.T, or a
// *rapid.T inside a property.
type harnessT interface {
	Helper()
	Fatal(args ...any)
	Fatalf(format string, args ...any)
	Errorf(format string, args ...any)
	Cleanup(f func())
	Context() context.Context
}

// newPassHarness composes the daemon over a new store and up, with o's open
// hooks and settings; both arrs are configured. It closes everything when the test ends.
func newPassHarness(t testing.TB, up *upstreamFakes, o harnessOptions) *passHarness {
	t.Helper()
	return openPassHarness(t, t.TempDir(), up, o)
}

// emptyStore is each file of a store just made, by its name. Making the
// tables takes longer than opening a store and judging a library in it.
var emptyStore = sync.OnceValues(func() (map[string][]byte, error) {
	dir, err := os.MkdirTemp("", "empty-store")
	if err != nil {
		return nil, err
	}
	defer func() { _ = os.RemoveAll(dir) }()
	st, err := store.Open(context.Background(), dir, store.Options{Build: "harness"})
	if err != nil {
		return nil, err
	}
	if err := st.Close(); err != nil {
		return nil, err
	}
	live := store.LiveDir(dir)
	entries, err := os.ReadDir(live)
	if err != nil {
		return nil, err
	}
	files := map[string][]byte{}
	for _, e := range entries {
		if files[e.Name()], err = os.ReadFile(filepath.Join(live, e.Name())); err != nil {
			return nil, err
		}
	}
	return files, nil
})

// layEmptyStore puts a store just made below dir, unless one lies there.
func layEmptyStore(t harnessT, dir string) {
	t.Helper()
	files, err := emptyStore()
	if err != nil {
		t.Fatalf("making an empty store: %v", err)
	}
	live := store.LiveDir(dir)
	if err := os.Mkdir(live, 0o700); errors.Is(err, fs.ErrExist) {
		return
	} else if err != nil {
		t.Fatal(err)
	}
	for name, b := range files {
		if err := os.WriteFile(filepath.Join(live, name), b, 0o600); err != nil {
			t.Fatal(err)
		}
	}
}

// openPassHarness composes the daemon over the store in dir, which also
// holds its backups.
func openPassHarness(t harnessT, dir string, up *upstreamFakes, o harnessOptions) *passHarness {
	t.Helper()
	p := &passHarness{up: up, clock: newHarnessClock(), armed: &armedFault{}, dir: dir}
	if !o.inBubble && !o.emptyFolder {
		layEmptyStore(t, dir)
	}
	p.compose(t, o)
	t.Cleanup(func() { p.close(t) })
	return p
}

// compose builds the daemon over the store in p.dir with o.
func (p *passHarness) compose(t harnessT, o harnessOptions) {
	t.Helper()
	var clock passes.Clock = p.clock
	now, parts, up := p.clock.now, o.seed, upstreams{}
	if o.inBubble {
		clock, now, up = passes.WallClock{}, time.Now, p.up.memoryUpstreams()
	} else {
		parts, up = o.parts(p.up), p.up.upstreams()
	}
	s := newStoreSchema(now)
	seed := seedParts(s.settings, now, parts)
	if o.noSeed {
		seed = nil
	}
	p.deps = composeDeps{
		seed:     seed,
		marks:    healthmark.New(),
		clock:    clock,
		schema:   s,
		dir:      p.dir,
		keyPath:  filepath.Join(p.dir, "keys", "seadex-scout.key"),
		open:     o.storeOptions(p.armed),
		upstream: up,
		wrapFeed: func(w scout.FeedWriter) scout.FeedWriter {
			p.feed = &faultyFeed{FeedWriter: w, fail: &p.feedFault}
			return p.feed
		},
		wrapPass: func(run passes.RunFunc) passes.RunFunc {
			return func(ctx context.Context, req passes.Request) passes.Outcome {
				p.executing.Add(1)
				defer p.executing.Add(-1)
				out := run(ctx, req)
				if ch := p.parked.Load(); ch != nil {
					<-*ch
				}
				return out
			}
		},
	}
	p.deps.listen.proxies, p.deps.listen.hosts = o.trustedProxies, o.hosts
	p.deps.keyWait = o.keyWait
	keys := cmp.Or(o.keys, &harnessKeys)
	if seed != nil {
		rows := seedSecretRows(s.settings, now, keys)
		parts := seed
		p.deps.seed = func(ctx context.Context, st *store.Store) error {
			if err := parts(ctx, st); err != nil {
				return err
			}
			if err := rows(ctx, st); err != nil {
				return err
			}
			return seedFeedKey(ctx, st, s.feedKeys, now(), keys.feedKey)
		}
	}
	c, held, err := compose(t.Context(), &p.deps)
	if err != nil || held != nil {
		t.Fatalf("compose = hold %v, error %v", held, err)
	}
	if o.inBubble {
		// Its watch of the routes waits on a socket, which no bubble bears.
		if err := c.reach.trusted.Close(); err != nil {
			t.Fatalf("closing the route watch: %v", err)
		}
	}
	p.c, p.closed = c, false
}

// close releases what compose built and closes the store; a second call
// does nothing.
func (p *passHarness) close(t harnessT) {
	t.Helper()
	if p.closed {
		return
	}
	p.closed = true
	p.c.cleanup()
	p.c.indexer.cleanup()
	if err := p.c.db.Close(); err != nil {
		t.Errorf("store.Close: %v", err)
	}
	closeKeyFile(p.c.keyFile)
	p.deps.marks.Close()
}

// reopen closes the daemon and composes it again over the same file with o,
// keeping the clock and the fakes, as a restart does.
func (p *passHarness) reopen(t harnessT, o harnessOptions) {
	t.Helper()
	p.close(t)
	p.compose(t, o)
}

// run runs one pass of kind on the composed scout and returns its report. The
// daemon also reads the whole store file after a full check (composed.report),
// which takes as long as the check of a test's library.
func (p *passHarness) run(ctx context.Context, kind passes.Kind) scout.Report {
	return p.c.scout.Run(ctx, passes.Request{Kind: kind})
}

// runHeld starts a full check under ctx whose next request to the named
// fake is parked, and returns once it is: release answers that request, and
// done yields the pass's report. The test's end releases it and waits for
// the pass.
func (p *passHarness) runHeld(t *testing.T, ctx context.Context, name string) (release func(), done <-chan scout.Report) {
	t.Helper()
	reached, release := p.up.hold(name)
	out := make(chan scout.Report, 1)
	finished := make(chan struct{})
	go func() {
		defer close(finished)
		out <- p.run(ctx, passes.KindFull)
	}()
	t.Cleanup(func() {
		release()
		<-finished
	})
	select {
	case <-reached:
	case rep := <-out:
		t.Fatalf("the full check finished (%+v) without calling %s", rep, name)
	case <-time.After(time.Minute):
		t.Fatalf("the full check did not call %s within a minute", name)
	}
	return release, out
}

// harnessClock is compose's clock, which a test steps.
type harnessClock struct {
	t  time.Time
	mu sync.Mutex
}

var _ passes.Clock = (*harnessClock)(nil)

func newHarnessClock() *harnessClock {
	return &harnessClock{t: time.Date(2026, 11, 1, 12, 0, 0, 0, time.UTC)}
}

func (c *harnessClock) now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.t
}

func (c *harnessClock) Now() time.Time { return c.now() }

// advance moves the clock by d.
func (c *harnessClock) advance(d time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.t = c.t.Add(d)
}
