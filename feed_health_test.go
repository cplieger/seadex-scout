package main

import (
	"maps"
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
	"github.com/cplieger/seadex-scout/internal/settings"
	"github.com/cplieger/seadex-scout/internal/store"
)

// sonarrIndexerTest is the request Sonarr's indexer test sends: the first RSS
// request of its generator, with the TV categories it was given.
const sonarrIndexerTest = "/nyaa/api?t=tvsearch&cat=5000,5070&extended=1&offset=0&limit=100&apikey=test-key"

// feedFixture is a store and the feed the composition root builds over it,
// with the settings saves' hooks bound as the root binds them.
type feedFixture struct {
	db       openedStore
	feed     builtIndexer
	ss       storeSchema
	versions map[settings.PartName]uint64
}

func openFeed(t *testing.T) *feedFixture {
	t.Helper()
	ss, err := newStoreSchema(time.Now)
	if err != nil {
		t.Fatal(err)
	}
	// The fixture stores no copy, so a re-judge judges nothing.
	ss.settings.Bind(settings.Hooks{
		Rejudge:     func(*store.Tx) (settings.Rejudged, error) { return settings.Rejudged{}, nil },
		Unconfigure: unconfigure(ss.health),
		PruneTags:   ss.inputs.PruneTags,
	})
	db, err := openStore(t.Context(), &ss, filepath.Join(t.TempDir(), "seadex-scout.db"), store.Options{Build: "test"})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.db.Close() })
	f := &feedFixture{db: db, ss: ss, versions: map[settings.PartName]uint64{}}
	part := &settings.Indexer{NyaaTorznabURL: "http://prowlarr.example.com:9696/1/api"}
	f.save(t, part)
	f.feed = buildIndexer(part, (&testSecrets{}).held(), &f.db, &f.ss, outbound{}, nil, time.Now, nil)
	t.Cleanup(f.feed.cleanup)
	installStartSnapshot(t.Context(), "", f.db, f.feed.feed)
	return f
}

func (f *feedFixture) write(t *testing.T, op store.Op, fn func(*store.Tx) error) {
	t.Helper()
	if err := f.db.db.Write(t.Context(), op, fn); err != nil {
		t.Fatalf("write %s: %v", op.Name, err)
	}
}

func (f *feedFixture) save(t *testing.T, p settings.Part) {
	t.Helper()
	f.write(t, settings.OpSave, func(tx *store.Tx) error {
		saved, err := f.ss.settings.Apply(tx, p, f.versions[p.PartName()], time.Now())
		f.versions[p.PartName()] = saved.Version
		return err
	})
}

// createKey stores the feed key whose text is text under name.
func (f *feedFixture) createKey(t *testing.T, name, text string) (id uint64) {
	t.Helper()
	f.write(t, feedkeys.OpWrite, func(tx *store.Tx) (err error) {
		id, err = f.ss.feedKeys.Create(tx, &feedkeys.New{Name: name, Hash: []byte(access.APIKeyHash(text).Reveal())}, time.Now())
		return err
	})
	return id
}

func (f *feedFixture) get(t *testing.T, target string) {
	t.Helper()
	rec := httptest.NewRecorder()
	f.feed.indexer.Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, target, nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("GET %s = %d, want 200", target, rec.Code)
	}
}

// judged observes the feed now and answers the stored condition of kind,
// zero for none.
func (f *feedFixture) judged(t *testing.T, kind healthstate.Kind) healthstate.Verdict {
	t.Helper()
	if err := observeFeed(t.Context(), &f.ss, f.db.db, f.feed.facts, time.Now()); err != nil {
		t.Fatal(err)
	}
	return f.condition(t, kind)
}

func (f *feedFixture) condition(t *testing.T, kind healthstate.Kind) healthstate.Verdict {
	t.Helper()
	var c healthstate.Condition
	err := f.db.db.View(t.Context(), func(r *bolttable.ReadTx) (err error) {
		c, _, err = f.ss.health.Condition(r, healthstate.ComponentID(kind, ""))
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	return c.Verdict
}

// TestFeedHealth drives the feed's component and the credentials' through
// real requests: only a missing key fails it, a refused key degrades both for
// a day, and silence changes neither, since the shipped rule reads that from
// the metrics.
func TestFeedHealth(t *testing.T) {
	ok := healthstate.Verdict{State: healthstate.OK}
	noKey := healthstate.Verdict{State: healthstate.Failing, Reason: "no_feed_key"}
	synctest.Test(t, func(t *testing.T) {
		f := openFeed(t)
		if got := f.judged(t, healthstate.KindIndexer); got != noKey {
			t.Errorf("with no feed key = %+v, want %+v", got, noKey)
		}
		id := f.createKey(t, "Sonarr", "test-key")
		if got := f.judged(t, healthstate.KindIndexer); got != ok {
			t.Errorf("with a feed key and no read = %+v, want OK", got)
		}
		f.get(t, sonarrIndexerTest)
		time.Sleep(30 * time.Hour)
		if got := f.judged(t, healthstate.KindIndexer); got != ok {
			t.Errorf("after 30 hours of silence = %+v, want OK", got)
		}

		f.get(t, "/nyaa/api?t=caps&apikey=another-key")
		if got := f.judged(t, healthstate.KindIndexer); got != (healthstate.Verdict{State: healthstate.Degraded, Reason: "bad_apikey"}) {
			t.Errorf("the feed after a refused key = %+v, want Degraded bad_apikey", got)
		}
		if got := f.condition(t, healthstate.KindCredentials); got != (healthstate.Verdict{State: healthstate.Degraded, Reason: "feed_key_rejected"}) {
			t.Errorf("the credentials after a refused key = %+v, want Degraded feed_key_rejected", got)
		}
		time.Sleep(24 * time.Hour)
		if got := f.judged(t, healthstate.KindIndexer); got != ok || f.condition(t, healthstate.KindCredentials) != ok {
			t.Errorf("a day after the refused key = %+v, %+v, want both OK", got, f.condition(t, healthstate.KindCredentials))
		}

		f.write(t, feedkeys.OpWrite, func(tx *store.Tx) error { return f.ss.feedKeys.Revoke(tx, id, time.Now()) })
		if got := f.judged(t, healthstate.KindIndexer); got != noKey {
			t.Errorf("with its only key revoked = %+v, want %+v", got, noKey)
		}
		f.save(t, &settings.Indexer{})
		if got := f.condition(t, healthstate.KindIndexer); got != (healthstate.Verdict{}) {
			t.Errorf("the save that cleared every Torznab URL left %+v", got)
		}
		if got := f.judged(t, healthstate.KindIndexer); got.State != healthstate.NotConfigured {
			t.Errorf("observed with no Torznab URL = %+v, want not configured", got)
		}
	})
}

// TestFeedReadOnMetrics scrapes the composed daemon: Sonarr's indexer test is
// a read of its key, its capabilities request is none, and a new process
// serves no read until one comes.
func TestFeedReadOnMetrics(t *testing.T) {
	const last = "seadex_scout_feed_last_read_timestamp_seconds"
	keys := harnessKeys
	keys.feedKey = "test-key"
	o := harnessOptions{feed: true, keys: &keys}
	p := newPassHarness(t, newUpstreamFakes(t), o)
	reads := func() map[string]float64 {
		out := map[string]float64{}
		for _, s := range p.scrape(t) {
			if s.name == last {
				out[s.labels["key"]+"/"+s.labels["class"]] = s.value
			}
		}
		return out
	}
	get := func(target string) {
		w := httptest.NewRecorder()
		p.c.indexer.indexer.Handler().ServeHTTP(w, httptest.NewRequest(http.MethodGet, target, nil))
		if w.Code != http.StatusOK {
			t.Fatalf("GET %s = %d %s", target, w.Code, w.Body)
		}
	}
	installStartSnapshot(t.Context(), "", p.c.db, p.c.indexer.feed)
	get("/nyaa/api?t=caps&cat=5070&apikey=test-key")
	if got := reads(); len(got) != 0 {
		t.Errorf("after a capabilities request %s = %v, want none", last, got)
	}
	get(sonarrIndexerTest)
	at := p.clock.now()
	want := map[string]float64{harnessFeedKey + "/tv": float64(at.Unix()) + float64(at.Nanosecond())/1e9}
	if got := reads(); !maps.Equal(got, want) {
		t.Errorf("after Sonarr's indexer test %s = %v, want %v", last, got, want)
	}
	p.reopen(t, o)
	if got := reads(); len(got) != 0 {
		t.Errorf("a new process serves %v before any read, want none", got)
	}
}
