package main

import (
	"context"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"
	"testing/synctest"
	"time"

	"github.com/cplieger/access"
	"github.com/cplieger/bolttable"
	"github.com/cplieger/seadex-scout/internal/feedkeys"
	"github.com/cplieger/seadex-scout/internal/healthstate"
	"github.com/cplieger/seadex-scout/internal/indexer"
	"github.com/cplieger/seadex-scout/internal/settings"
	"github.com/cplieger/seadex-scout/internal/store"
	"github.com/cplieger/seadex-scout/internal/telemetry"
)

// sonarrIndexerTest is the request Sonarr's indexer test sends: the first RSS
// request of its generator, with the TV categories it was given.
const sonarrIndexerTest = "/nyaa/api?t=tvsearch&cat=5000,5070&extended=1&offset=0&limit=100&apikey=test-key"

// TestIndexerListenerExpectedCaller drives the indexer listener's component
// through build.go's observer and the real request sink: an expected caller
// nobody reads is Failing a day after it was recorded, one read in the shape
// of Sonarr's indexer test leaves it Failing as read once, and a second read
// 15 minutes later turns it OK.
func TestIndexerListenerExpectedCaller(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx := t.Context()
		ss, err := newStoreSchema(time.Now)
		if err != nil {
			t.Fatal(err)
		}
		bindListenerHooks(&ss)
		db, err := openStore(ctx, &ss, filepath.Join(t.TempDir(), "seadex-scout.db"), store.Options{Build: "test"})
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = db.db.Close() }()
		part := settings.Indexer{
			NyaaTorznabURL:  "http://prowlarr.example.com:9696/1/api",
			ExpectedCallers: []settings.ExpectedCaller{{Arr: "sonarr", Route: settings.RouteDirect, EnvKey: true}},
		}
		conn := settings.Connections{Sonarr: settings.Arr{Enabled: true, URL: "http://sonarr.example.com:8989"}}
		recorded := time.Now()
		err = db.db.Write(ctx, settings.OpSave, func(tx *store.Tx) error {
			if _, err := ss.settings.Apply(tx, &conn, 0, recorded); err != nil {
				return err
			}
			_, err := ss.settings.Apply(tx, &part, 0, recorded)
			return err
		})
		if err != nil {
			t.Fatal(err)
		}
		live := func() *indexer.UpstreamConfig { return &indexer.UpstreamConfig{NyaaTorznabURL: part.NyaaTorznabURL} }
		bi := buildIndexer((&testSecrets{feedKey: "test-key"}).held(), &db, &ss, &indexer.Upstreams{Live: live}, newProwlarrClient(nil), time.Now, nil)
		defer bi.cleanup()
		if bi.sink == nil {
			t.Fatal("a configured indexer was built with no request sink")
		}
		installStartSnapshot(ctx, db, bi.feed)
		sinkCtx, stopSink := context.WithCancel(ctx)
		sinkDone := make(chan struct{})
		go func() {
			defer close(sinkDone)
			if err := bi.sink.Run(sinkCtx, func() {}); err != nil {
				t.Errorf("sink run: %v", err)
			}
		}()
		defer func() {
			stopSink()
			<-sinkDone
		}()

		verdict := func() healthstate.Verdict {
			t.Helper()
			var c healthstate.Condition
			err := db.db.View(ctx, func(r *bolttable.ReadTx) error {
				var err error
				c, _, err = ss.health.Condition(r, healthstate.ComponentID(healthstate.KindIndexer, ""))
				return err
			})
			if err != nil {
				t.Fatal(err)
			}
			return c.Verdict
		}
		read := func() {
			t.Helper()
			rec := httptest.NewRecorder()
			bi.indexer.Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, sonarrIndexerTest, nil))
			if rec.Code != http.StatusOK {
				t.Fatalf("Sonarr's indexer test = %d, want 200", rec.Code)
			}
			time.Sleep(time.Minute + 2*telemetry.FlushInterval)
		}

		time.Sleep(time.Minute)
		if got := verdict(); got.State != healthstate.Unknown {
			t.Errorf("a minute after setup with no read: %+v, want Unknown", got)
		}
		time.Sleep(time.Until(recorded.Add(24*time.Hour + time.Minute)))
		if got := verdict(); got != (healthstate.Verdict{State: healthstate.Failing, Reason: "caller_not_read"}) {
			t.Errorf("24 h after setup with no read: %+v, want Failing caller_not_read", got)
		}
		read()
		if got := verdict(); got != (healthstate.Verdict{State: healthstate.Failing, Reason: "caller_read_once"}) {
			t.Errorf("after one read in the indexer test's shape: %+v, want Failing caller_read_once", got)
		}
		time.Sleep(15 * time.Minute)
		read()
		if got := verdict(); got != (healthstate.Verdict{State: healthstate.OK}) {
			t.Errorf("after a second read 15 minutes later: %+v, want OK", got)
		}
	})
}

// listenerFixture is a store whose settings saves call the Unconfigure hook
// the composition root binds, for driving the indexer listener's component
// through real saves and build.go's observer. Its feed keys hold an
// environment key, so the component never reads no_feed_key unless a test
// replaces keys.
type listenerFixture struct {
	db       openedStore
	keys     *feedkeys.Verifier
	ss       storeSchema
	versions map[settings.PartName]uint64
}

// bindListenerHooks binds the save hooks with a re-judge that judges
// nothing: the listener's fixtures store no copy.
func bindListenerHooks(ss *storeSchema) {
	ss.settings.Bind(settings.Hooks{
		Rejudge:     func(*store.Tx) (settings.Rejudged, error) { return settings.Rejudged{}, nil },
		Unconfigure: unconfigure(ss.health),
		PruneTags:   ss.inputs.PruneTags,
	})
}

func openListener(t *testing.T) *listenerFixture {
	t.Helper()
	ss, err := newStoreSchema(time.Now)
	if err != nil {
		t.Fatal(err)
	}
	bindListenerHooks(&ss)
	db, err := openStore(t.Context(), &ss, filepath.Join(t.TempDir(), "seadex-scout.db"), store.Options{Build: "test"})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.db.Close() })
	return &listenerFixture{db: db, keys: ss.feedKeys.Verifier(db.db, "test-env-key"), ss: ss, versions: map[settings.PartName]uint64{}}
}

// createKey stores a feed key named name whose text is name and answers its
// id.
func (f *listenerFixture) createKey(t *testing.T, name string, at time.Time) uint64 {
	t.Helper()
	var id uint64
	f.write(t, feedkeys.OpWrite, func(tx *store.Tx) (err error) {
		id, err = f.ss.feedKeys.Create(tx, &feedkeys.New{Name: name, Hash: []byte(access.APIKeyHash(name).Reveal())}, at)
		return err
	})
	return id
}

// revoke revokes feed key id at at through the composition root's revoke.
func (f *listenerFixture) revoke(t *testing.T, id uint64, at time.Time) {
	t.Helper()
	f.write(t, feedkeys.OpWrite, func(tx *store.Tx) error { return f.ss.revokeFeedKey(tx, id, at) })
}

// write runs fn in one write, then reads every settings part's version, so
// a write that rewrote a part's row as a side effect (a Connections save or
// a key revoke restarting the Indexer part's callers) leaves the next save
// of that part current.
func (f *listenerFixture) write(t *testing.T, op store.Op, fn func(*store.Tx) error) {
	t.Helper()
	if err := f.db.db.Write(t.Context(), op, fn); err != nil {
		t.Fatalf("write %s: %v", op.Name, err)
	}
	err := f.db.db.View(t.Context(), func(r *bolttable.ReadTx) error {
		for _, name := range settings.Parts() {
			m, err := f.ss.settings.Meta(r, name)
			if err != nil {
				return err
			}
			f.versions[name] = m.Version
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}

// save applies p at the version of its part the fixture last read.
func (f *listenerFixture) save(t *testing.T, p settings.Part, at time.Time) {
	t.Helper()
	f.write(t, settings.OpSave, func(tx *store.Tx) error {
		_, err := f.ss.settings.Apply(tx, p, f.versions[p.PartName()], at)
		return err
	})
}

func (f *listenerFixture) observe(t *testing.T, reads map[telemetry.Pair][]time.Time, at time.Time) {
	t.Helper()
	sum := telemetry.Summary{Reads: reads}
	f.write(t, opTestObserve, func(tx *store.Tx) error {
		return observeIndexer(&f.ss, f.keys)(tx, &sum, at)
	})
}

func (f *listenerFixture) condition(t *testing.T) (healthstate.Verdict, bool) {
	t.Helper()
	var c healthstate.Condition
	var found bool
	err := f.db.db.View(t.Context(), func(r *bolttable.ReadTx) error {
		var err error
		c, found, err = f.ss.health.Condition(r, healthstate.ComponentID(healthstate.KindIndexer, ""))
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	return c.Verdict, found
}

func (f *listenerFixture) detail(t *testing.T) healthstate.IndexerDetail {
	t.Helper()
	var d healthstate.IndexerDetail
	err := f.db.db.View(t.Context(), func(r *bolttable.ReadTx) error {
		var err error
		d, err = f.ss.health.IndexerDetail(r)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	return d
}

func (f *listenerFixture) callers(t *testing.T) []settings.ExpectedCaller {
	t.Helper()
	var ix settings.Indexer
	err := f.db.db.View(t.Context(), func(r *bolttable.ReadTx) error {
		var err error
		ix, err = f.ss.settings.Indexer(r)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	return ix.ExpectedCallers
}

// TestIndexerListenerForgetsWhatASaveRemoves drives the indexer listener's
// stored pairs through build.go's observer and the settings save's hook: a
// save that unconfigures the indexer, disables an arr or removes an expected
// caller forgets the pairs it took out, so their silence stops failing the
// component.
func TestIndexerListenerForgetsWhatASaveRemoves(t *testing.T) {
	now := time.Date(2026, 11, 9, 12, 0, 0, 0, time.UTC)
	nyaa := "http://prowlarr.example.com:9696/1/api"
	both := settings.Connections{
		Sonarr: settings.Arr{Enabled: true, URL: "http://sonarr.example.com:8989"},
		Radarr: settings.Arr{Enabled: true, URL: "http://radarr.example.com:7878"},
	}
	movies7 := telemetry.Pair{Class: telemetry.ClassMovies, Key: telemetry.Key{ID: 7}}
	tvEnv := telemetry.Pair{Class: telemetry.ClassTV, Key: telemetry.Key{Env: true}}
	failing := healthstate.Verdict{State: healthstate.Failing, Reason: "read_gap"}
	ok := healthstate.Verdict{State: healthstate.OK}
	silentMovies := map[telemetry.Pair][]time.Time{movies7: {now.Add(-25 * time.Hour)}}

	t.Run("unconfiguring the indexer forgets its pairs", func(t *testing.T) {
		f := openListener(t)
		f.save(t, &both, now.Add(-48*time.Hour))
		f.save(t, &settings.Indexer{NyaaTorznabURL: nyaa}, now.Add(-48*time.Hour))
		f.observe(t, silentMovies, now)
		if got, _ := f.condition(t); got != failing {
			t.Fatalf("verdict with a movies pair silent for 25 h = %+v, want Failing read_gap", got)
		}
		f.save(t, &settings.Indexer{}, now.Add(time.Minute))
		if got, found := f.condition(t); found {
			t.Errorf("the save that cleared every Torznab URL left the condition %+v", got)
		}
		f.observe(t, nil, now.Add(2*time.Minute))
		f.save(t, &settings.Indexer{NyaaTorznabURL: nyaa}, now.Add(3*time.Minute))
		f.observe(t, nil, now.Add(4*time.Minute))
		if got, _ := f.condition(t); got != ok {
			t.Errorf("verdict configured again with no read = %+v, want OK", got)
		}
	})

	t.Run("disabling Radarr forgets the movies pairs", func(t *testing.T) {
		f := openListener(t)
		f.save(t, &both, now.Add(-48*time.Hour))
		f.save(t, &settings.Indexer{NyaaTorznabURL: nyaa}, now.Add(-48*time.Hour))
		f.observe(t, silentMovies, now)
		if got, _ := f.condition(t); got != failing {
			t.Fatalf("verdict with a movies pair silent for 25 h = %+v, want Failing read_gap", got)
		}
		off := both
		off.Radarr.Enabled = false
		f.save(t, &off, now.Add(time.Minute))
		f.observe(t, silentMovies, now.Add(2*time.Minute))
		if got, _ := f.condition(t); got != ok {
			t.Errorf("verdict with Radarr disabled = %+v, want OK", got)
		}
		whileOff := map[telemetry.Pair][]time.Time{movies7: {now.Add(-25 * time.Hour), now.Add(3 * time.Minute)}}
		f.observe(t, whileOff, now.Add(27*time.Hour))
		if got, _ := f.condition(t); got != ok {
			t.Errorf("verdict with Radarr disabled and a movies read silent for a day = %+v, want OK", got)
		}
		f.save(t, &both, now.Add(28*time.Hour))
		f.observe(t, silentMovies, now.Add(28*time.Hour+time.Minute))
		if got, _ := f.condition(t); got != ok {
			t.Errorf("verdict with Radarr enabled again and only the forgotten read in the records = %+v, want OK", got)
		}
	})

	t.Run("removing an expected caller forgets its pair", func(t *testing.T) {
		f := openListener(t)
		f.save(t, &both, now.Add(-48*time.Hour))
		caller := settings.ExpectedCaller{Arr: "sonarr", Route: settings.RouteDirect, EnvKey: true}
		f.save(t, &settings.Indexer{NyaaTorznabURL: nyaa, ExpectedCallers: []settings.ExpectedCaller{caller}}, now.Add(-48*time.Hour))
		reads := map[telemetry.Pair][]time.Time{tvEnv: {now.Add(-26 * time.Hour), now.Add(-25 * time.Hour)}}
		f.observe(t, reads, now)
		if got, _ := f.condition(t); got != failing {
			t.Fatalf("verdict with the caller's pair silent for 25 h = %+v, want Failing read_gap", got)
		}
		f.save(t, &settings.Indexer{NyaaTorznabURL: nyaa}, now.Add(time.Minute))
		f.observe(t, reads, now.Add(2*time.Minute))
		if got, _ := f.condition(t); got != ok {
			t.Errorf("verdict with the caller removed and its reads still in the records = %+v, want OK", got)
		}
	})
}

// TestIndexerListenerCallersFollowTheirArr drives an expected caller through
// real Connections saves and build.go's observer: a disabled arr's caller is
// not judged, and enabling the arr again starts a new expectation, so an
// earlier OK does not outlive the disable.
func TestIndexerListenerCallersFollowTheirArr(t *testing.T) {
	recorded := time.Date(2026, 11, 9, 12, 0, 0, 0, time.UTC)
	nyaa := "http://prowlarr.example.com:9696/1/api"
	sonarrOnly := settings.Connections{Sonarr: settings.Arr{Enabled: true, URL: "http://sonarr.example.com:8989"}}
	both := sonarrOnly
	both.Radarr = settings.Arr{Enabled: true, URL: "http://radarr.example.com:7878"}
	radarr := settings.Indexer{
		NyaaTorznabURL:  nyaa,
		ExpectedCallers: []settings.ExpectedCaller{{Arr: "radarr", Route: settings.RouteDirect, KeyID: 7}},
	}
	movies7 := telemetry.Pair{Class: telemetry.ClassMovies, Key: telemetry.Key{ID: 7}}
	first, second := recorded.Add(5*time.Minute), recorded.Add(20*time.Minute)
	twoReads := map[telemetry.Pair][]time.Time{movies7: {first, second}}
	ok := healthstate.Verdict{State: healthstate.OK}
	unknown := healthstate.Verdict{State: healthstate.Unknown}
	notRead := healthstate.Verdict{State: healthstate.Failing, Reason: "caller_not_read"}

	t.Run("a disabled arr's waiting caller is not judged", func(t *testing.T) {
		f := openListener(t)
		f.save(t, &sonarrOnly, recorded.Add(-time.Hour))
		f.save(t, &radarr, recorded)
		f.observe(t, nil, recorded.Add(25*time.Hour))
		if got, _ := f.condition(t); got != ok {
			t.Errorf("verdict 25 h after recording a Radarr caller with Radarr disabled = %+v, want OK", got)
		}
		if got := f.detail(t).Callers; len(got) > 0 {
			t.Errorf("stored callers with Radarr disabled = %+v, want none", got)
		}
	})

	t.Run("an ok caller whose arr is disabled and enabled again starts over", func(t *testing.T) {
		f := openListener(t)
		f.save(t, &both, recorded.Add(-time.Hour))
		f.save(t, &radarr, recorded)
		f.observe(t, twoReads, second)
		if got, _ := f.condition(t); got != ok {
			t.Fatalf("verdict after two reads 15 minutes apart = %+v, want OK", got)
		}
		f.save(t, &sonarrOnly, recorded.Add(time.Hour))
		enabled := recorded.Add(2 * time.Hour)
		f.save(t, &both, enabled)
		if got := f.callers(t); len(got) != 1 || got[0].RecordedAt != store.MillisOf(enabled) {
			t.Errorf("stored callers after enabling Radarr again = %+v, want Radarr's recorded at %v", got, enabled)
		}
		f.observe(t, twoReads, enabled.Add(time.Minute))
		if got, _ := f.condition(t); got != unknown {
			t.Errorf("verdict just after enabling Radarr again = %+v, want Unknown", got)
		}
		f.observe(t, twoReads, enabled.Add(23*time.Hour))
		if got, _ := f.condition(t); got != unknown {
			t.Errorf("verdict 23 h after enabling Radarr again with no read = %+v, want Unknown", got)
		}
		f.observe(t, twoReads, enabled.Add(24*time.Hour))
		if got, _ := f.condition(t); got != notRead {
			t.Errorf("verdict 24 h after enabling Radarr again with no read = %+v, want Failing caller_not_read", got)
		}
		again := enabled.Add(25 * time.Hour)
		reads := map[telemetry.Pair][]time.Time{movies7: {first, second, again, again.Add(10 * time.Minute)}}
		f.observe(t, reads, again.Add(10*time.Minute))
		if got, _ := f.condition(t); got != ok {
			t.Errorf("verdict after two reads 10 minutes apart since the re-enable = %+v, want OK", got)
		}
	})

	t.Run("an ok caller whose arr stays enabled follows the read gap", func(t *testing.T) {
		f := openListener(t)
		f.save(t, &both, recorded.Add(-time.Hour))
		f.save(t, &radarr, recorded)
		f.observe(t, twoReads, second)
		f.observe(t, twoReads, recorded.Add(3*24*time.Hour))
		if got, _ := f.condition(t); got != (healthstate.Verdict{State: healthstate.Failing, Reason: "read_gap"}) {
			t.Errorf("verdict 3 days after the last read = %+v, want Failing read_gap", got)
		}
	})
}
