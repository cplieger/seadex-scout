package main

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/cplieger/access"
	"github.com/cplieger/access/account"
	"github.com/cplieger/animap/mapread"
	"github.com/cplieger/bolttable"
	"github.com/cplieger/go/httpwire"
	"github.com/cplieger/go/masked"
	"github.com/cplieger/go/sealed"
	"github.com/cplieger/go/sse/v2/ssetest"
	"github.com/cplieger/seadex-scout/internal/feedkeys"
	"github.com/cplieger/seadex-scout/internal/healthmark"
	"github.com/cplieger/seadex-scout/internal/indexer"
	"github.com/cplieger/seadex-scout/internal/mapping"
	"github.com/cplieger/seadex-scout/internal/obs"
	"github.com/cplieger/seadex-scout/internal/passes"
	"github.com/cplieger/seadex-scout/internal/scout"
	"github.com/cplieger/seadex-scout/internal/seadex"
	"github.com/cplieger/seadex-scout/internal/server"
	"github.com/cplieger/seadex-scout/internal/settings"
	"github.com/cplieger/seadex-scout/internal/store"
	"github.com/cplieger/seadex-scout/internal/wire"
	"github.com/cplieger/seadex-scout/internal/wirespec"
)

// productionSchema is the daemon's schema.
func productionSchema() (*store.Schema, error) {
	s, err := newStoreSchema(time.Now)
	return s.schema, err
}

// harnessRow is the row of the harness's test tables.
type harnessRow struct {
	Seq uint64 `json:"seq"`
	N   int    `json:"n"`
}

func (*harnessRow) Canonicalize() {}

var (
	harnessDerivedNS = store.NamespaceSpec{Name: "harness_derived", Class: store.Derived}
	harnessDurableNS = store.NamespaceSpec{Name: "harness_durable", Class: store.Durable}
	harnessDerived   = store.TableSpec{Namespace: harnessDerivedNS, Name: "rows", Prefix: 0xD0}
	harnessDurable   = store.TableSpec{Namespace: harnessDurableNS, Name: "rows", Prefix: 0xD1}
)

// The harness's test writers, one per transaction kind.
var (
	opTestPublish  = store.Op{Name: "test.publish", Kind: store.KindPublish}
	opTestProgress = store.Op{Name: "test.progress", Kind: store.KindProgress}
	opTestAction   = store.Op{Name: "test.action", Kind: store.KindAction}
	opTestObserve  = store.Op{Name: "test.observe", Kind: store.KindObserve, Batch: true}
	opTestCare     = store.Op{Name: "test.care", Kind: store.KindCare}
	harnessOps     = []store.Op{opTestPublish, opTestProgress, opTestAction, opTestObserve, opTestCare}
)

// harnessOptions shapes one harness store.
type harnessOptions struct {
	// commitFault runs after the armed fault; nil passes.
	commitFault func(ctx context.Context) error
	beforeLines func(ctx context.Context)
	openStarted func()
	// backupDir is Options.BackupDir; "" keeps no backups.
	backupDir string
	// derivedVersion is the derived test table's codec version; a change
	// between two opens of one file is a derived format change.
	derivedVersion uint32
	// pruneDerived registers pruneAll over the derived test table, hourly.
	pruneDerived bool
	// testTables adds the derived and durable test tables to a pass
	// harness's schema, which passHarness.h then writes.
	testTables bool
	// trustedProxies are the listener's trusted proxies.
	trustedProxies []netip.Prefix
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
	// oidc carries the OIDC provider's calls; nil refuses every one.
	oidc http.RoundTripper
	// keys are the daemon's secrets; nil is harnessKeys.
	keys *testSecrets
	// keyWait is composeDeps.keyWait.
	keyWait time.Duration
	// inBubble composes for a synctest bubble: the wall clock instead of
	// the harness clock, the fakes served in memory (memoryFakes), and
	// seed saved instead of parts' arrs and indexer.
	inBubble bool
	seed     []settings.Part
}

// harness is a store in a test directory, opened through store.Open, over
// the daemon's schema plus a derived and a durable test table.
type harness struct {
	st *store.Store
	// metrics is the registry the store's writes move, as compose wires it.
	metrics *obs.Metrics
	app     storeSchema
	derived *bolttable.Table[uint64, harnessRow]
	durable *bolttable.Table[uint64, harnessRow]
	armed   *armedFault
	path    string
	opts    harnessOptions
}

// armedFault fails every commit, or only one op's, while armed and counts
// the commits begun and the store's OnCommitUnknown calls, which replace the
// daemon's cancel.
type armedFault struct {
	err     error
	op      string
	mu      sync.Mutex
	commits atomic.Int64
	unknown atomic.Int64
}

func (a *armedFault) arm(err error) { a.armOp("", err) }

// armOp fails only the commits of the op named op, every commit for "".
// A pass's run-start write commits before its publish, so a publish fault
// needs the run row stored to leave it started.
func (a *armedFault) armOp(op string, err error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.op, a.err = op, err
}

func (a *armedFault) disarm() { a.arm(nil) }

func (a *armedFault) fault(ctx context.Context) error {
	a.commits.Add(1)
	a.mu.Lock()
	defer a.mu.Unlock()
	if name, _ := store.OpOf(ctx); a.op != "" && name != a.op {
		return nil
	}
	return a.err
}

func harnessSchema(derivedVersion uint32) (storeSchema, *bolttable.Table[uint64, harnessRow], *bolttable.Table[uint64, harnessRow], error) {
	s, err := newStoreSchema(time.Now)
	if err != nil {
		return storeSchema{}, nil, nil, err
	}
	derived, durable, err := defineHarnessTables(s.schema, derivedVersion)
	return s, derived, durable, err
}

// defineHarnessTables adds the derived and durable test tables to s.
func defineHarnessTables(s *store.Schema, derivedVersion uint32) (derived, durable *bolttable.Table[uint64, harnessRow], err error) {
	if derived, err = store.Define[uint64, harnessRow](s, harnessDerived, bolttable.Uint64Key{}, derivedVersion); err != nil {
		return nil, nil, err
	}
	durable, err = store.Define[uint64, harnessRow](s, harnessDurable, bolttable.Uint64Key{}, 1)
	return derived, durable, err
}

// newHarness opens a new store under t.TempDir().
func newHarness(t testing.TB, o harnessOptions) *harness {
	t.Helper()
	return openHarness(t, filepath.Join(t.TempDir(), "seadex-scout.db"), o)
}

// openHarness opens the store at path and closes it when the test ends.
func openHarness(t testing.TB, path string, o harnessOptions) *harness {
	t.Helper()
	h, err := tryOpenHarness(path, o)
	if err != nil {
		t.Fatalf("store.Open(%s): %v", path, err)
	}
	t.Cleanup(func() { h.close(t) })
	return h
}

// tryOpenHarness opens the store at path; the caller closes it.
func tryOpenHarness(path string, o harnessOptions) (*harness, error) {
	if o.derivedVersion == 0 {
		o.derivedVersion = 1
	}
	h := &harness{path: path, opts: o, armed: &armedFault{}}
	var err error
	if h.app, h.derived, h.durable, err = harnessSchema(o.derivedVersion); err != nil {
		return nil, err
	}
	if o.pruneDerived {
		if err := store.Retain(h.app.schema, harnessDerived, store.Hourly, pruneAll(h.derived)); err != nil {
			return nil, err
		}
	}
	h.metrics = obs.New()
	st, err := store.Open(path, h.app.schema, o.storeOptions(h.armed))
	if err != nil {
		return nil, err
	}
	h.st = st
	return h, nil
}

// storeOptions are o's open hooks, with armed's fault checked before
// o.commitFault and the unknown commit counted on armed.
func (o *harnessOptions) storeOptions(armed *armedFault) store.Options {
	return store.Options{
		Build: cmp.Or(o.build, "harness"),
		CommitFault: func(ctx context.Context) error {
			if err := armed.fault(ctx); err != nil {
				return err
			}
			if o.commitFault != nil {
				return o.commitFault(ctx)
			}
			return nil
		},
		OnCommitUnknown: func() { armed.unknown.Add(1) },
		BeforeLines:     o.beforeLines,
		OpenStarted:     o.openStarted,
		BackupDir:       o.backupDir,
	}
}

func (h *harness) close(t testing.TB) {
	t.Helper()
	if h.st == nil {
		return
	}
	if err := h.st.Close(); err != nil {
		t.Errorf("store.Close: %v", err)
	}
	h.st = nil
}

// reopen closes the store and opens the same file again with o.
func (h *harness) reopen(t testing.TB, o harnessOptions) {
	t.Helper()
	h.close(t)
	nh, err := tryOpenHarness(h.path, o)
	if err != nil {
		t.Fatalf("reopen %s: %v", h.path, err)
	}
	armed := h.armed
	*h = *nh
	h.armed = armed
}

// armENOSPC fails every commit with ENOSPC until disarmed.
func (h *harness) armENOSPC() { h.armed.arm(syscall.ENOSPC) }

// write stamps the transaction's seq, asked once per row, on keys of the
// derived test table and on key 1 of the durable one, and returns each
// key's stamp.
func (h *harness) write(ctx context.Context, op store.Op, keys ...uint64) ([]uint64, error) {
	var seqs []uint64
	err := h.st.Write(ctx, op, func(tx *store.Tx) error {
		seqs = seqs[:0]
		for i, k := range keys {
			s, err := tx.Seq()
			if err != nil {
				return err
			}
			seqs = append(seqs, s)
			if err := h.derived.Put(tx.Tx, k, &harnessRow{Seq: s, N: i}); err != nil {
				return err
			}
		}
		s, err := tx.Seq()
		if err != nil {
			return err
		}
		return h.durable.Put(tx.Tx, 1, &harnessRow{Seq: s})
	})
	return seqs, err
}

// reads is the read endpoints' sources over h's store, as compose builds
// them, with no secret and no feed.
func (h *harness) reads() *server.Reads {
	return newReads(&h.app, h.st, &readSources{held: (&testSecrets{}).held(), now: time.Now, build: cmp.Or(h.opts.build, "harness")})
}

// noCall is the call of a read entry that takes no parameter.
var noCall = httpwire.Call[httpwire.None, httpwire.None, httpwire.None, httpwire.None]{}

// apiHealth is what rd's handler of GET /api/v1/health answers.
func apiHealth(t harnessT, rd *server.Reads) wire.Health {
	t.Helper()
	h, err := rd.HealthList(t.Context(), noCall)
	if err != nil {
		t.Fatalf("GET /api/v1/health: %v", err)
	}
	return h
}

// wantAPIStore fails t unless the store component GET /api/v1/health answers
// from rd is in state for reason, naming the corrupt tables.
func wantAPIStore(t harnessT, rd *server.Reads, what string, state wire.HealthState, reason string, corrupt ...string) {
	t.Helper()
	for _, c := range apiHealth(t, rd).Components {
		if c.Kind != wire.ComponentStore {
			continue
		}
		if c.State != state || c.Reason != reason || !slices.Equal(c.Corrupt, corrupt) {
			t.Errorf("%s: GET /api/v1/health's store = %s %q corrupt %v, want %s %q corrupt %v", what, c.State, c.Reason, c.Corrupt, state, reason, corrupt)
		}
		return
	}
	t.Errorf("%s: GET /api/v1/health lists no store component", what)
}

// pruneAll is a retention function that deletes every row of t, at most
// pruneBatch per call.
func pruneAll(t *bolttable.Table[uint64, harnessRow]) store.RetainFunc {
	return func(tx *store.Tx, _ time.Time) (bool, error) {
		var keys []uint64
		more := false
		err := t.Scan(tx.Read(), bolttable.Range{}, func(k uint64, _ *harnessRow) (bool, error) {
			if len(keys) == pruneBatch {
				more = true
				return false, nil
			}
			keys = append(keys, k)
			return true, nil
		})
		if err != nil {
			return false, err
		}
		for _, k := range keys {
			if _, err := t.Delete(tx.Tx, k); err != nil {
				return false, err
			}
		}
		return more, nil
	}
}

// pruneBatch is the most rows one retention call deletes.
const pruneBatch = 1000

// storeDeps is a composeDeps over the daemon's schema and the store at path
// with no settings and no secrets, whose upstreams are unset, so nothing it
// builds reaches a network until a pass runs.
func storeDeps(t testing.TB, path string, marks *healthmark.Status) composeDeps {
	t.Helper()
	s, err := newStoreSchema(time.Now)
	if err != nil {
		t.Fatal(err)
	}
	return composeDeps{
		marks:      marks,
		clock:      passes.WallClock{},
		schema:     s,
		path:       path,
		setupToken: filepath.Join(filepath.Dir(path), "run", "setup-token"),
		keyPath:    filepath.Join(filepath.Dir(path), "keys", "seadex-scout.key"),
		open:       store.Options{Build: "harness"},
		upstream:   upstreams{mapping: mapread.Source{Repo: mapping.DefaultRepo}, oidc: noIdP{}},
	}
}

// testSecrets are a test's secrets, "" for one that is not set: the five of
// Settings and feedKey, the text of a feed key named harnessFeedKey.
type testSecrets struct {
	sonarrKey, radarrKey, prowlarrKey, abPasskey, feedKey, oidcSecret string
}

// byName is each fixed secret's value.
func (s *testSecrets) byName() map[settings.SecretName]string {
	return map[settings.SecretName]string{
		settings.SecretSonarrAPIKey: s.sonarrKey, settings.SecretRadarrAPIKey: s.radarrKey,
		settings.SecretProwlarrKey: s.prowlarrKey, settings.SecretABPasskey: s.abPasskey,
		settings.SecretOIDCClientSecret: s.oidcSecret,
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

// arrKeys are s's arr keys as an arr set is built with them.
func (s *testSecrets) arrKeys() arrKeys {
	return heldArrKeys(s.held())
}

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
		err := st.View(ctx, func(r *bolttable.ReadTx) (err error) {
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
				_, err = t.ApplySave(tx, &settings.Save{Part: p, Secrets: *e, Loaded: m.Version}, now())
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
		err := st.View(ctx, func(r *bolttable.ReadTx) error {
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
			PruneTags:   func(*store.Tx, func(string) bool) error { return nil },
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
func storedPart(t *settings.Tables, r *bolttable.ReadTx, name settings.PartName) (settings.Part, error) {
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
	case settings.PartSecurity:
		p, err := t.Security(r)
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
	// h writes the test tables over the composed store when
	// harnessOptions.testTables is set; nil otherwise.
	h   *harness
	dir string
	c   composed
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
	// totpKey is the authenticator key owner bound, zero while none;
	// totpStep is the step of its last code spent.
	totpKey  access.Secret
	totpStep int64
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

func (f *faultyFeed) RebuildIn(ctx context.Context, r *bolttable.ReadTx, entries []seadex.Entry, info indexer.FeedInfo) (*indexer.Publication, error) {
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

// openPassHarness composes the daemon over the store in dir, which also
// holds its backups.
func openPassHarness(t harnessT, dir string, up *upstreamFakes, o harnessOptions) *passHarness {
	t.Helper()
	p := &passHarness{up: up, clock: newHarnessClock(), armed: &armedFault{}, dir: dir}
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
	s, err := newStoreSchema(now)
	if err != nil {
		t.Fatal(err)
	}
	if o.derivedVersion == 0 {
		o.derivedVersion = 1
	}
	var derived, durable *bolttable.Table[uint64, harnessRow]
	if o.testTables {
		if derived, durable, err = defineHarnessTables(s.schema, o.derivedVersion); err != nil {
			t.Fatal(err)
		}
	}
	if o.backupDir == "" {
		o.backupDir = filepath.Join(p.dir, "backups")
	}
	seed := seedParts(s.settings, now, parts)
	if o.noSeed {
		seed = nil
	}
	p.deps = composeDeps{
		seed:       seed,
		marks:      healthmark.New(),
		clock:      clock,
		schema:     s,
		path:       filepath.Join(p.dir, "seadex-scout.db"),
		setupToken: filepath.Join(p.dir, "run", "setup-token"),
		keyPath:    filepath.Join(p.dir, "keys", "seadex-scout.key"),
		open:       o.storeOptions(p.armed),
		upstream:   up,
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
	if o.oidc != nil {
		p.deps.upstream.oidc = o.oidc
	}
	p.deps.listen.proxies = o.trustedProxies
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
	p.c, p.closed = c, false
	p.h = nil
	if o.testTables {
		p.h = &harness{st: c.db.db, metrics: c.metrics, app: s, derived: derived, durable: durable, armed: p.armed, path: p.deps.path, opts: o}
	}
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
	if err := p.c.db.db.Close(); err != nil {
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

// run runs one pass of kind through the composed pass function and returns
// its report.
func (p *passHarness) run(ctx context.Context, kind passes.Kind) scout.Report {
	return p.c.report(ctx, passes.Request{Kind: kind})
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

// harnessOwnerPassword is the harness owner's password.
const harnessOwnerPassword = "correct horse battery staple"

// owner is the owner account, set up through the composed service on the
// first call, as an out-of-band setup token allows from any address.
func (p *passHarness) owner(t harnessT) *access.User {
	t.Helper()
	if p.ownerUser != nil {
		return p.ownerUser
	}
	if p.c.auth == nil {
		t.Fatal("the account service did not compose")
	}
	svc := p.c.auth.Service()
	token, err := svc.IssueSetupToken(t.Context(), account.OutOfBand("harness"), 0)
	if err != nil {
		t.Fatalf("IssueSetupToken: %v", err)
	}
	client := account.Client{Host: "192.0.2.10:9118", Secure: true}
	in, err := svc.SetupWithPassword(t.Context(), client,
		account.SetupPassword{Token: token, Username: "owner", Password: access.NewSecret(harnessOwnerPassword)})
	if err != nil {
		t.Fatalf("SetupWithPassword: %v", err)
	}
	signedIn := in.SignedIn
	if in.Pending != nil {
		signedIn = p.enrol(t, client, in.Pending.Ticket)
	}
	p.ownerUser = signedIn.User
	return signedIn.User
}

// credential is what a request carries to be a principal: a session
// cookie's value or an API key.
type credential struct {
	session access.Secret
	key     access.Secret
	// hash is the session's token hash, zero for a key.
	hash access.Hash
}

// apply puts c on r as the shipped client sends it.
func (c credential) apply(p *passHarness, r *http.Request) {
	if c.key.Reveal() != "" {
		r.Header.Set("Authorization", "Bearer "+c.key.Reveal())
		return
	}
	authn := p.c.auth.Authenticator()
	cookie := authn.Cookie()
	r.AddCookie(&http.Cookie{Name: cookie.CookieName(), Value: c.session.Reveal()})
}

// ownerSession writes a full browser session of the owner's with
// Store.CreateSession over HTTPS, created, signed in and last active at at.
func (p *passHarness) ownerSession(t harnessT, at time.Time) credential {
	t.Helper()
	owner := p.owner(t)
	token, hash := access.GenerateSessionToken()
	s := access.Session{
		CreatedAt: at, LastActivity: at, AuthTime: at, ID: access.HexSHA256(token.Reveal())[:32],
		TokenHash: hash, AuthMethod: access.MethodPassword, UserID: owner.ID, MultiFactor: true,
	}
	if err := p.c.accounts.CreateSession(t.Context(), &s); err != nil {
		t.Fatalf("CreateSession: %v", err)
	}
	return credential{session: token, hash: hash}
}

// ownerKey mints an API key of the owner's holding scopes through the
// service, as the owner's session asks for it.
func (p *passHarness) ownerKey(t harnessT, scopes ...string) credential {
	t.Helper()
	as := p.principal(t, p.ownerSession(t, time.Now()))
	k, err := p.c.auth.Service().CreateAPIKey(t.Context(), account.As(as), as.User.ID, account.NewKey{Label: "script", Scopes: scopes})
	if err != nil {
		t.Fatalf("CreateAPIKey: %v", err)
	}
	return credential{key: k.Plaintext}
}

// principal is what access's Authenticator makes of c, as the gate asks it.
func (p *passHarness) principal(t harnessT, c credential) access.Principal {
	t.Helper()
	r := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "https://192.0.2.10:9118/api/v1/bootstrap", http.NoBody)
	c.apply(p, r)
	return p.authenticate(t, r)
}

func (p *passHarness) authenticate(t harnessT, r *http.Request) access.Principal {
	t.Helper()
	ap, err := p.c.auth.Authenticator().Authenticate(r)
	if err != nil {
		t.Fatalf("Authenticate: %v", err)
	}
	return ap
}

// call sends method target with body as c through the daemon's product
// listener over TLS, as the shipped client sends it.
func (p *passHarness) call(t harnessT, c credential, method, target string, body []byte) *httptest.ResponseRecorder {
	t.Helper()
	return p.serveDaemon(p.request(t, c, method, target, body))
}

// request is call's request, for a caller that serves it on another
// goroutine or adds a header of its own: an unsafe request is same-origin,
// names the wire version and, from a session, the account its view was
// read for.
func (p *passHarness) request(t harnessT, c credential, method, target string, body []byte) *http.Request {
	t.Helper()
	r := httptest.NewRequestWithContext(t.Context(), method, "https://192.0.2.10:9118"+target, bytes.NewReader(body))
	if body != nil {
		r.Header.Set("Content-Type", "application/json")
	}
	if method != http.MethodGet && method != http.MethodHead {
		r.Header.Set("Sec-Fetch-Site", "same-origin")
		r.Header.Set("Wire-Version", harnessWireVersion)
		if c.session.Reveal() != "" {
			if hint := p.accountHint(t, c); hint != "" {
				r.Header.Set("Account-Expect", hint)
			}
		}
	}
	if c.session.Reveal() != "" || c.key.Reveal() != "" {
		c.apply(p, r)
	}
	return r
}

// harnessWireVersion is the Wire-Version the shipped client sends.
var harnessWireVersion = httpwire.WireVersion(wirespec.ProductDocument())

// harnessStream is one GET /api/v1/events served through the daemon's
// product listener, read over a real TLS connection so each frame arrives
// as the hub flushes it.
type harnessStream struct {
	resp *http.Response
	// frames carries every dispatched frame and closes at the stream's end.
	frames <-chan ssetest.Frame
	// ended closes when the handler returns.
	ended  chan struct{}
	cancel context.CancelFunc
}

// openStream opens the event stream as c.
func (p *passHarness) openStream(t harnessT, c credential) *harnessStream {
	t.Helper()
	ended := make(chan struct{})
	srv := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		defer close(ended)
		p.c.server.Handler().ServeHTTP(w, r)
	}))
	srv.StartTLS()
	ctx, cancel := context.WithCancel(t.Context())
	t.Cleanup(func() {
		cancel()
		srv.Close()
	})
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, srv.URL+"/api/v1/events", http.NoBody)
	if err != nil {
		t.Fatalf("new request: %v", err)
	}
	req.Host = "192.0.2.10:9118"
	c.apply(p, req)
	resp, err := srv.Client().Do(req)
	if err != nil {
		t.Fatalf("GET /api/v1/events: %v", err)
	}
	t.Cleanup(func() { _ = resp.Body.Close() })
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET /api/v1/events = %d", resp.StatusCode)
	}
	frames := make(chan ssetest.Frame, 64)
	go func() {
		defer close(frames)
		fr := ssetest.NewFrameReader(resp.Body)
		for {
			got, err := fr.Read(1)
			if err != nil {
				return
			}
			frames <- got[0]
		}
	}()
	return &harnessStream{resp: resp, frames: frames, ended: ended, cancel: cancel}
}

// endedWithin reports whether the stream's handler returned within d.
func (s *harnessStream) endedWithin(d time.Duration) bool {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-s.ended:
		return true
	case <-t.C:
		return false
	}
}

// nextChanged is the next changed frame within d, decoded strictly.
func (s *harnessStream) nextChanged(t harnessT, d time.Duration) (wire.Changed, json.RawMessage) {
	t.Helper()
	timer := time.NewTimer(d)
	defer timer.Stop()
	for {
		select {
		case f, ok := <-s.frames:
			if !ok {
				t.Fatalf("the stream ended before a changed frame")
			}
			if f.Event != wirespec.EventChanged {
				continue
			}
			var c wire.Changed
			dec := json.NewDecoder(strings.NewReader(f.Data))
			dec.DisallowUnknownFields()
			if err := dec.Decode(&c); err != nil {
				t.Fatalf("changed frame %q: %v", f.Data, err)
			}
			return c, json.RawMessage(f.Data)
		case <-timer.C:
			t.Fatalf("no changed frame within %v", d)
		}
	}
}

// storeHealthWithin is how soon a change of the store component must reach
// an open stream.
const storeHealthWithin = time.Second

// storeHealth reports whether the frame f is a changed frame naming
// store_health.
func storeHealth(t harnessT, f ssetest.Frame) (wire.Changed, bool) {
	t.Helper()
	if f.Event != wirespec.EventChanged {
		return wire.Changed{}, false
	}
	var c wire.Changed
	if err := json.Unmarshal([]byte(f.Data), &c); err != nil {
		t.Fatalf("changed frame %q: %v", f.Data, err)
	}
	return c, slices.Contains(c.Kinds, wire.KindStoreHealth)
}

// wantStoreHealth fails t unless s receives, within storeHealthWithin, the
// frame announcing a change of the store component: the open store's
// epoch, store_health alone and no rev. The changed frames of commits
// before it are skipped.
func (p *passHarness) wantStoreHealth(t harnessT, s *harnessStream, what string) {
	t.Helper()
	timer := time.NewTimer(storeHealthWithin)
	defer timer.Stop()
	for {
		select {
		case f, ok := <-s.frames:
			if !ok {
				t.Fatalf("%s: the stream ended before the store_health frame", what)
			}
			c, ok := storeHealth(t, f)
			if !ok {
				continue
			}
			want := wire.Changed{StoreEpoch: wire.StoreEpoch(p.c.db.db.Epoch()), Kinds: []wire.ChangeKind{wire.KindStoreHealth}}
			if c.StoreEpoch != want.StoreEpoch || c.Rev != 0 || !slices.Equal(c.Kinds, want.Kinds) {
				t.Errorf("%s: store_health frame %s, want %+v", what, f.Data, want)
			}
			return
		case <-timer.C:
			t.Fatalf("%s: no store_health frame within %v", what, storeHealthWithin)
		}
	}
}

// noStoreHealth fails t when a store_health frame arrives within
// storeHealthWithin. A frame is published before the write that caused it
// returns, so one window after the last write covers every write before it.
func (s *harnessStream) noStoreHealth(t harnessT, what string) {
	t.Helper()
	timer := time.NewTimer(storeHealthWithin)
	defer timer.Stop()
	for {
		select {
		case f, ok := <-s.frames:
			if !ok {
				return
			}
			if _, ok := storeHealth(t, f); ok {
				t.Errorf("%s: unexpected store_health frame %s", what, f.Data)
			}
		case <-timer.C:
			return
		}
	}
}
