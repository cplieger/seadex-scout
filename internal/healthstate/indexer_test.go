package healthstate_test

import (
	"slices"
	"testing"
	"time"

	"github.com/cplieger/bolttable"
	"github.com/cplieger/seadex-scout/internal/healthstate"
	"github.com/cplieger/seadex-scout/internal/store"
)

// bothClasses are the classes read while Sonarr and Radarr are enabled.
var bothClasses = []string{"tv", "movies"}

func (f *fixture) observeIndexer(t *testing.T, facts healthstate.IndexerFacts) healthstate.Verdict {
	t.Helper()
	return f.observeIndexerFor(t, facts, bothClasses)
}

func (f *fixture) observeIndexerFor(t *testing.T, facts healthstate.IndexerFacts, classes []string) healthstate.Verdict {
	t.Helper()
	var v healthstate.Verdict
	f.write(t, func(tx *store.Tx) error {
		var err error
		v, err = f.h.ObserveIndexer(tx, &facts, classes)
		return err
	})
	return v
}

func TestObserveIndexer(t *testing.T) {
	indexer := healthstate.ComponentID(healthstate.KindIndexer, "")
	recorded := t0
	tv := healthstate.PairID{Class: "tv", EnvKey: true}
	sonarr := func(at time.Time, reads ...time.Time) healthstate.IndexerFacts {
		f := healthstate.IndexerFacts{
			Now: at, Configured: true,
			Callers: []healthstate.CallerFacts{{Arr: "sonarr", Pair: tv, RecordedAt: recorded, Reads: reads}},
		}
		if len(reads) > 0 {
			f.Pairs = []healthstate.ReadPair{{ID: tv, Reads: reads}}
		}
		return f
	}
	first, second := recorded.Add(5*time.Minute), recorded.Add(20*time.Minute)

	t.Run("the condition is stored", func(t *testing.T) {
		f := openStore(t, store.Options{})
		at := recorded.Add(24 * time.Hour)
		if got := f.observeIndexer(t, sonarr(at, first)); got != v(healthstate.Failing, "caller_read_once") {
			t.Fatalf("verdict = %+v, want Failing caller_read_once", got)
		}
		c, found := f.condition(t, indexer)
		if !found || c.Verdict != v(healthstate.Failing, "caller_read_once") || !c.Since.Equal(at) {
			t.Errorf("condition = %+v (found %t), want Failing caller_read_once since %v", c, found, at)
		}
	})

	t.Run("an ok caller follows the read gap once its reads leave the records", func(t *testing.T) {
		f := openStore(t, store.Options{})
		if got := f.observeIndexer(t, sonarr(second, first, second)); got.State != healthstate.OK {
			t.Fatalf("verdict after two reads 15 minutes apart = %+v, want OK", got)
		}
		if got := f.observeIndexer(t, sonarr(recorded.Add(30*24*time.Hour))); got != v(healthstate.Failing, "read_gap") {
			t.Errorf("verdict 30 days on with the reads pruned = %+v, want Failing read_gap", got)
		}
	})

	t.Run("a pair nobody expects stays failing once its reads leave the records", func(t *testing.T) {
		f := openStore(t, store.Options{})
		movies := healthstate.PairID{Class: "movies", KeyID: 7}
		read := recorded.Add(time.Hour)
		facts := healthstate.IndexerFacts{Now: read.Add(25 * time.Hour), Configured: true, Pairs: []healthstate.ReadPair{{ID: movies, Reads: []time.Time{read}}}}
		if got := f.observeIndexer(t, facts); got != v(healthstate.Failing, "read_gap") {
			t.Fatalf("verdict 25 hours after a pair's one read = %+v, want Failing read_gap", got)
		}
		if got := f.observeIndexer(t, healthstate.IndexerFacts{Now: read.Add(15 * 24 * time.Hour), Configured: true}); got != v(healthstate.Failing, "read_gap") {
			t.Errorf("verdict once the pair's read is pruned = %+v, want Failing read_gap", got)
		}
	})

	t.Run("a pair read again after its reads left the records is ok", func(t *testing.T) {
		f := openStore(t, store.Options{})
		f.observeIndexer(t, sonarr(second, first, second))
		again := recorded.Add(15 * 24 * time.Hour)
		if got := f.observeIndexer(t, sonarr(again, again)); got != v(healthstate.OK, "") {
			t.Errorf("verdict at a new read 15 days on = %+v, want OK", got)
		}
	})

	t.Run("the first read is kept once it leaves the records", func(t *testing.T) {
		f := openStore(t, store.Options{})
		if got := f.observeIndexer(t, sonarr(first, first)); got != v(healthstate.Unknown, "") {
			t.Fatalf("verdict after one read = %+v, want Unknown", got)
		}
		if got := f.observeIndexer(t, sonarr(second, second)); got != v(healthstate.OK, "") {
			t.Errorf("verdict at a second read 15 minutes after a pruned first = %+v, want OK", got)
		}
	})

	t.Run("a caller recorded anew starts over", func(t *testing.T) {
		f := openStore(t, store.Options{})
		f.observeIndexer(t, sonarr(second, first, second))
		again := recorded.Add(time.Hour)
		facts := sonarr(again.Add(time.Hour))
		facts.Callers[0].RecordedAt = again
		if got := f.observeIndexer(t, facts); got != v(healthstate.Unknown, "") {
			t.Errorf("verdict an hour after a new recording with no read = %+v, want Unknown", got)
		}
	})
}

func TestObserveIndexerForgetsPairs(t *testing.T) {
	read := t0
	movies7 := healthstate.PairID{Class: "movies", KeyID: 7}
	movies8 := healthstate.PairID{Class: "movies", KeyID: 8}
	tv := healthstate.PairID{Class: "tv", EnvKey: true}
	pairs := func(at time.Time, ids ...healthstate.PairID) healthstate.IndexerFacts {
		f := healthstate.IndexerFacts{Now: at, Configured: true}
		for _, id := range ids {
			f.Pairs = append(f.Pairs, healthstate.ReadPair{ID: id, Reads: []time.Time{read}})
		}
		return f
	}
	silent := func(at time.Time) healthstate.IndexerFacts {
		return healthstate.IndexerFacts{Now: at, Configured: true}
	}
	failing := v(healthstate.Failing, "read_gap")
	forget := func(t *testing.T, f *fixture, fn func(tx *store.Tx) error) {
		t.Helper()
		f.write(t, fn)
	}

	t.Run("an unconfigured observation stores no pair", func(t *testing.T) {
		f := openStore(t, store.Options{})
		if got := f.observeIndexer(t, pairs(read.Add(25*time.Hour), movies7)); got != failing {
			t.Fatalf("verdict a day after a pair's one read = %+v, want Failing read_gap", got)
		}
		unconfigured := pairs(read.Add(26*time.Hour), movies7)
		unconfigured.Configured = false
		if got := f.observeIndexer(t, unconfigured); got.State != healthstate.NotConfigured {
			t.Fatalf("verdict while unconfigured = %+v, want NotConfigured", got)
		}
		if got := f.observeIndexer(t, silent(read.Add(27*time.Hour))); got != v(healthstate.OK, "") {
			t.Errorf("verdict configured again with no read = %+v, want OK", got)
		}
	})

	t.Run("no stored pair survives the indexer's unconfigure", func(t *testing.T) {
		f := openStore(t, store.Options{})
		f.observeIndexer(t, pairs(read.Add(25*time.Hour), movies7))
		forget(t, f, func(tx *store.Tx) error {
			return f.h.Unconfigure(tx, []string{healthstate.ComponentID(healthstate.KindIndexer, "")}, read.Add(26*time.Hour))
		})
		if got := f.observeIndexer(t, silent(read.Add(27*time.Hour))); got != v(healthstate.OK, "") {
			t.Errorf("verdict configured again with no read = %+v, want OK", got)
		}
	})

	t.Run("a pair of a class no enabled arr reads is not counted", func(t *testing.T) {
		f := openStore(t, store.Options{})
		f.observeIndexer(t, pairs(read.Add(25*time.Hour), movies7))
		if got := f.observeIndexerFor(t, silent(read.Add(26*time.Hour)), []string{"tv"}); got != v(healthstate.OK, "") {
			t.Errorf("verdict with Radarr disabled and a stored movies pair = %+v, want OK", got)
		}
		if got := f.observeIndexerFor(t, pairs(read.Add(26*time.Hour), movies7), []string{"tv"}); got != v(healthstate.OK, "") {
			t.Errorf("verdict with Radarr disabled and a movies pair in the records = %+v, want OK", got)
		}
	})

	t.Run("ForgetClass drops that class's stored pairs and keeps the others", func(t *testing.T) {
		f := openStore(t, store.Options{})
		at := read.Add(25 * time.Hour)
		fresh := pairs(at, movies7)
		fresh.Pairs = append(fresh.Pairs, healthstate.ReadPair{ID: tv, Reads: []time.Time{at.Add(-time.Hour)}})
		if got := f.observeIndexer(t, fresh); got != failing {
			t.Fatalf("verdict with a silent movies pair = %+v, want Failing read_gap", got)
		}
		forget(t, f, func(tx *store.Tx) error { return f.h.ForgetClass(tx, "movies", at) })
		if got := f.observeIndexer(t, silent(at.Add(time.Minute))); got != v(healthstate.OK, "") {
			t.Errorf("verdict once the movies pairs are forgotten = %+v, want OK", got)
		}
		if got := f.observeIndexer(t, silent(at.Add(24*time.Hour))); got != failing {
			t.Errorf("verdict a day after the kept TV pair's read = %+v, want Failing read_gap", got)
		}
	})

	t.Run("ForgetPair removes one pair and keeps the others", func(t *testing.T) {
		f := openStore(t, store.Options{})
		at := read.Add(25 * time.Hour)
		if got := f.observeIndexer(t, pairs(at, movies7, movies8)); got != failing {
			t.Fatalf("verdict with two silent pairs = %+v, want Failing read_gap", got)
		}
		forget(t, f, func(tx *store.Tx) error { return f.h.ForgetPair(tx, movies7, at) })
		if got := f.observeIndexer(t, silent(at.Add(time.Minute))); got != failing {
			t.Errorf("verdict with key 8's pair still stored = %+v, want Failing read_gap", got)
		}
		forget(t, f, func(tx *store.Tx) error { return f.h.ForgetPair(tx, movies8, at.Add(2*time.Minute)) })
		if got := f.observeIndexer(t, silent(at.Add(3*time.Minute))); got != v(healthstate.OK, "") {
			t.Errorf("verdict once both pairs are forgotten = %+v, want OK", got)
		}
	})

	t.Run("a forgotten pair's reads still in the records stay forgotten", func(t *testing.T) {
		f := openStore(t, store.Options{})
		at := read.Add(25 * time.Hour)
		f.observeIndexer(t, pairs(at, movies7))
		forget(t, f, func(tx *store.Tx) error { return f.h.ForgetPair(tx, movies7, at) })
		for _, after := range []time.Duration{time.Minute, 2 * time.Minute} {
			if got := f.observeIndexer(t, pairs(at.Add(after), movies7)); got != v(healthstate.OK, "") {
				t.Fatalf("verdict %v after the forget with its read still in the records = %+v, want OK", after, got)
			}
		}
		again := at.Add(time.Hour)
		later := healthstate.IndexerFacts{Now: again.Add(time.Minute), Configured: true, Pairs: []healthstate.ReadPair{{ID: movies7, Reads: []time.Time{read, again}}}}
		if got := f.observeIndexer(t, later); got != v(healthstate.OK, "") {
			t.Errorf("verdict a minute after a read that followed the forget = %+v, want OK", got)
		}
		later.Now = again.Add(24 * time.Hour)
		if got := f.observeIndexer(t, later); got != failing {
			t.Errorf("verdict a day after that read = %+v, want Failing read_gap from it alone", got)
		}
	})

	t.Run("forgetting a pair nothing stored is a no-op", func(t *testing.T) {
		f := openStore(t, store.Options{})
		seq := f.write(t, func(tx *store.Tx) error { return f.h.ForgetClass(tx, "movies", read) })
		if seq != 0 {
			t.Errorf("ForgetClass with nothing stored stamped seq %d", seq)
		}
	})
}

func TestObserveIndexerCallersFollowTheClassRule(t *testing.T) {
	recorded := t0
	movies7 := healthstate.PairID{Class: "movies", KeyID: 7}
	tv := healthstate.PairID{Class: "tv", EnvKey: true}
	first, second := recorded.Add(5*time.Minute), recorded.Add(20*time.Minute)
	expected := func(at time.Time, arr string, pair healthstate.PairID, reads ...time.Time) healthstate.IndexerFacts {
		f := healthstate.IndexerFacts{
			Now: at, Configured: true,
			Callers: []healthstate.CallerFacts{{Arr: arr, Pair: pair, RecordedAt: recorded, Reads: reads}},
		}
		if len(reads) > 0 {
			f.Pairs = []healthstate.ReadPair{{ID: pair, Reads: reads}}
		}
		return f
	}
	detail := func(t *testing.T, f *fixture) healthstate.IndexerDetail {
		t.Helper()
		var d healthstate.IndexerDetail
		f.read(t, func(r *bolttable.ReadTx) error {
			var err error
			d, err = f.h.IndexerDetail(r)
			return err
		})
		return d
	}
	notRead := v(healthstate.Failing, "caller_not_read")

	t.Run("a caller of a class no enabled arr reads is neither judged nor stored", func(t *testing.T) {
		f := openStore(t, store.Options{})
		if got := f.observeIndexerFor(t, expected(recorded.Add(25*time.Hour), "radarr", movies7), []string{"tv"}); got != v(healthstate.OK, "") {
			t.Errorf("verdict 25 h after recording a waiting Radarr caller with Radarr disabled = %+v, want OK", got)
		}
		if got := detail(t, f).Callers; len(got) > 0 {
			t.Errorf("stored callers with Radarr disabled = %+v, want none", got)
		}
		f.observeIndexerFor(t, expected(second, "radarr", movies7, first, second), []string{"tv"})
		if got := f.observeIndexer(t, expected(recorded.Add(25*time.Hour), "radarr", movies7)); got != notRead {
			t.Errorf("verdict once Radarr reads count, with no read kept from while it was disabled = %+v, want Failing caller_not_read", got)
		}
	})

	t.Run("ForgetClass drops the class's stored callers", func(t *testing.T) {
		f := openStore(t, store.Options{})
		if got := f.observeIndexer(t, expected(second, "radarr", movies7, first, second)); got != v(healthstate.OK, "") {
			t.Fatalf("verdict after two reads 15 minutes apart = %+v, want OK", got)
		}
		f.write(t, func(tx *store.Tx) error { return f.h.ForgetClass(tx, "movies", recorded.Add(time.Hour)) })
		if got := detail(t, f).Callers; len(got) > 0 {
			t.Errorf("stored callers after ForgetClass = %+v, want none", got)
		}
	})

	t.Run("ForgetClass drops a waiting caller whose pair has no read", func(t *testing.T) {
		f := openStore(t, store.Options{})
		f.observeIndexer(t, expected(recorded.Add(time.Hour), "radarr", movies7))
		if got := detail(t, f).Callers; len(got) != 1 || got[0].State != healthstate.CallerWaiting {
			t.Fatalf("stored callers before the forget = %+v, want Radarr waiting", got)
		}
		f.write(t, func(tx *store.Tx) error { return f.h.ForgetClass(tx, "movies", recorded.Add(2*time.Hour)) })
		if got := detail(t, f).Callers; len(got) > 0 {
			t.Errorf("stored callers after ForgetClass = %+v, want none", got)
		}
	})

	t.Run("ForgetPair drops the stored callers reading as the pair", func(t *testing.T) {
		f := openStore(t, store.Options{})
		f.observeIndexer(t, expected(second, "sonarr", tv, first, second))
		f.write(t, func(tx *store.Tx) error { return f.h.ForgetPair(tx, tv, recorded.Add(time.Hour)) })
		if got := detail(t, f).Callers; len(got) > 0 {
			t.Errorf("stored callers after forgetting their pair = %+v, want none", got)
		}
	})

	t.Run("IndexerDetail reads each caller's and each kept pair's state", func(t *testing.T) {
		f := openStore(t, store.Options{})
		if got := detail(t, f); len(got.Callers)+len(got.Pairs)+len(got.Forgotten) > 0 {
			t.Errorf("detail before any observation = %+v, want empty", got)
		}
		f.observeIndexer(t, expected(second, "sonarr", tv, first, second))
		d := detail(t, f)
		wantCaller := healthstate.CallerDetail{
			RecordedAt: recorded, FirstRead: first, LastRead: second, Arr: "sonarr", State: healthstate.CallerOK, Pair: tv,
		}
		if len(d.Callers) != 1 || d.Callers[0] != wantCaller {
			t.Errorf("callers = %+v, want %+v", d.Callers, wantCaller)
		}
		if want := (healthstate.PairDetail{LastRead: second, ID: tv, State: healthstate.OK}); len(d.Pairs) != 1 || d.Pairs[0] != want {
			t.Errorf("pairs = %+v, want %+v", d.Pairs, want)
		}
		f.observeIndexer(t, expected(recorded.Add(25*time.Hour), "sonarr", tv, first, second))
		if got := detail(t, f).Pairs; len(got) != 1 || got[0].State != healthstate.Failing {
			t.Errorf("pairs a day after the last read = %+v, want the pair Failing", got)
		}
		f.write(t, func(tx *store.Tx) error { return f.h.ForgetPair(tx, tv, recorded.Add(26*time.Hour)) })
		if got := detail(t, f); len(got.Pairs) > 0 || !slices.Equal(got.Forgotten, []healthstate.PairID{tv}) {
			t.Errorf("detail after the forget = %+v, want no kept pair and the TV pair forgotten", got)
		}
	})
}
