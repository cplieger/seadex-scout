package healthstate_test

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"testing"
	"time"

	"github.com/cplieger/bolttable"
	"github.com/cplieger/seadex-scout/internal/arrwalk"
	"github.com/cplieger/seadex-scout/internal/degradation"
	"github.com/cplieger/seadex-scout/internal/healthstate"
	"github.com/cplieger/seadex-scout/internal/store"
)

var opTest = store.Op{Name: "test.health", Kind: store.KindPublish}

type fixture struct {
	st *store.Store
	h  *healthstate.Tables
	// secondFactorOff is the Security part's switch the tables read.
	secondFactorOff bool
}

func openStore(t *testing.T, o store.Options) *fixture {
	t.Helper()
	s, err := store.NewSchema()
	if err != nil {
		t.Fatal(err)
	}
	f := &fixture{}
	f.h, err = healthstate.Declare(s, func(*bolttable.ReadTx) (bool, error) { return f.secondFactorOff, nil }, func(s string) string { return s })
	if err != nil {
		t.Fatalf("Declare: %v", err)
	}
	o.Build = "test"
	if f.st, err = store.Open(filepath.Join(t.TempDir(), "seadex-scout.db"), s, o); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = f.st.Close() })
	return f
}

// write runs fn in one transaction and returns its seq, 0 when it stamped
// none.
func (f *fixture) write(t *testing.T, fn func(tx *store.Tx) error) uint64 {
	t.Helper()
	var seq uint64
	err := f.st.Write(t.Context(), opTest, func(tx *store.Tx) error {
		if err := fn(tx); err != nil {
			return err
		}
		var err error
		seq, err = f.st.SeqHead(tx.Read())
		return err
	})
	if err != nil {
		t.Fatalf("write: %v", err)
	}
	return seq
}

func (f *fixture) read(t *testing.T, fn func(r *bolttable.ReadTx) error) {
	t.Helper()
	if err := f.st.View(t.Context(), fn); err != nil {
		t.Fatalf("read: %v", err)
	}
}

func (f *fixture) observeArr(t *testing.T, arr string, facts healthstate.ArrFacts, fail arrwalk.ArrFailure, now time.Time) uint64 {
	t.Helper()
	return f.write(t, func(tx *store.Tx) error {
		_, err := f.h.ObserveArr(tx, arr, facts, &fail, now)
		return err
	})
}

func (f *fixture) condition(t *testing.T, id string) (healthstate.Condition, bool) {
	t.Helper()
	var c healthstate.Condition
	var found bool
	f.read(t, func(r *bolttable.ReadTx) error {
		var err error
		c, found, err = f.h.Condition(r, id)
		return err
	})
	return c, found
}

func (f *fixture) episodes(t *testing.T, id string) []healthstate.Episode {
	t.Helper()
	var out []healthstate.Episode
	f.read(t, func(r *bolttable.ReadTx) error {
		var err error
		out, err = f.h.Episodes(r, id)
		return err
	})
	return out
}

var (
	walkOK     = healthstate.ArrFacts{Configured: true, Walk: healthstate.WalkComplete}
	walkFailed = healthstate.ArrFacts{Configured: true, Walk: healthstate.WalkFailed}
	walkEmpty1 = healthstate.ArrFacts{Configured: true, Walk: healthstate.WalkEmpty, EmptyStreak: 1}
	refused    = arrwalk.ArrFailure{Code: arrwalk.FailureUnreachable, Cause: "refused"}
	status500  = arrwalk.ArrFailure{Code: arrwalk.FailureStatus, Status: 500, Transient: true, Detail: "boom"}
	sonarrWalk = healthstate.ComponentID(healthstate.KindArr, "sonarr")
	radarrWalk = healthstate.ComponentID(healthstate.KindArr, "radarr")
	noFailure  arrwalk.ArrFailure
)

func TestProblemEpisodes(t *testing.T) {
	t.Run("a first observation of OK opens no episode", func(t *testing.T) {
		f := openStore(t, store.Options{})
		f.observeArr(t, "sonarr", walkOK, noFailure, t0)
		c, found := f.condition(t, sonarrWalk)
		if !found || c.Verdict.State != healthstate.OK || !c.Since.Equal(t0) || c.Arr != "sonarr" {
			t.Errorf("condition = %+v (found %t), want OK since %v on sonarr", c, found, t0)
		}
		if eps := f.episodes(t, sonarrWalk); len(eps) != 0 {
			t.Errorf("episodes = %+v, want none", eps)
		}
	})

	t.Run("degraded opens, failing worsens, ok ends one episode", func(t *testing.T) {
		f := openStore(t, store.Options{})
		f.observeArr(t, "sonarr", walkOK, noFailure, t0)
		openSeq := f.observeArr(t, "sonarr", walkEmpty1, noFailure, t0.Add(time.Hour))
		eps := f.episodes(t, sonarrWalk)
		if len(eps) != 1 {
			t.Fatalf("episodes after Degraded = %+v, want one", eps)
		}
		if e := eps[0]; e.Worst != healthstate.Degraded || !e.Started.Equal(t0.Add(time.Hour)) || !e.Ended.IsZero() || e.Seq != openSeq || e.Seq == 0 {
			t.Errorf("opened episode = %+v, want Degraded started %v, open, seq %d", e, t0.Add(time.Hour), openSeq)
		}

		worseSeq := f.observeArr(t, "sonarr", walkFailed, refused, t0.Add(2*time.Hour))
		eps = f.episodes(t, sonarrWalk)
		if len(eps) != 1 {
			t.Fatalf("episodes after Failing = %+v, want still one", eps)
		}
		if e := eps[0]; e.Worst != healthstate.Failing || e.Seq != worseSeq || e.Seq <= openSeq || e.Failure != refused || !e.Started.Equal(t0.Add(time.Hour)) {
			t.Errorf("worsened episode = %+v, want Failing at seq %d with %+v, started unchanged", e, worseSeq, refused)
		}
		c, _ := f.condition(t, sonarrWalk)
		if c.Verdict.State != healthstate.Failing || c.Failure != refused || !c.Since.Equal(t0.Add(2*time.Hour)) {
			t.Errorf("condition = %+v, want Failing since %v with %+v", c, t0.Add(2*time.Hour), refused)
		}

		endSeq := f.observeArr(t, "sonarr", walkOK, noFailure, t0.Add(3*time.Hour))
		eps = f.episodes(t, sonarrWalk)
		if len(eps) != 1 {
			t.Fatalf("episodes after OK = %+v, want one", eps)
		}
		if e := eps[0]; !e.Ended.Equal(t0.Add(3*time.Hour)) || e.Seq != endSeq || e.Worst != healthstate.Failing {
			t.Errorf("ended episode = %+v, want ended %v at seq %d, worst Failing", e, t0.Add(3*time.Hour), endSeq)
		}
		var open bool
		f.read(t, func(r *bolttable.ReadTx) error {
			var err error
			_, open, err = f.h.OpenEpisode(r, sonarrWalk)
			return err
		})
		if open {
			t.Error("an ended episode still reads as open")
		}
	})

	t.Run("a new problem after the end opens a second episode", func(t *testing.T) {
		f := openStore(t, store.Options{})
		f.observeArr(t, "sonarr", walkFailed, refused, t0)
		f.observeArr(t, "sonarr", walkOK, noFailure, t0.Add(time.Hour))
		f.observeArr(t, "sonarr", walkFailed, status500, t0.Add(2*time.Hour))
		eps := f.episodes(t, sonarrWalk)
		if len(eps) != 2 || !eps[0].Started.Equal(t0.Add(2*time.Hour)) || !eps[0].Ended.IsZero() || eps[1].Ended.IsZero() {
			t.Errorf("episodes = %+v, want the open one newest first, then the ended one", eps)
		}
	})

	t.Run("an unchanged observation writes nothing", func(t *testing.T) {
		f := openStore(t, store.Options{})
		f.observeArr(t, "sonarr", walkFailed, status500, t0)
		var before uint64
		f.read(t, func(r *bolttable.ReadTx) error { var err error; before, err = f.st.SeqHead(r); return err })
		again := status500
		again.Detail = "a different message"
		if seq := f.observeArr(t, "sonarr", walkFailed, again, t0.Add(time.Hour)); seq != before {
			t.Errorf("a failure differing only in its detail stamped seq %d, want the head %d unchanged", seq, before)
		}
		c, _ := f.condition(t, sonarrWalk)
		if !c.Since.Equal(t0) || c.Failure.Detail != "boom" {
			t.Errorf("condition = %+v, want since %v with the first detail", c, t0)
		}
	})

	t.Run("a new failure class rewrites the condition, not the episode", func(t *testing.T) {
		f := openStore(t, store.Options{})
		f.observeArr(t, "sonarr", walkFailed, refused, t0)
		eps := f.episodes(t, sonarrWalk)
		if len(eps) != 1 {
			t.Fatalf("episodes = %+v, want one", eps)
		}
		openSeq := eps[0].Seq
		f.observeArr(t, "sonarr", walkFailed, status500, t0.Add(time.Hour))
		c, _ := f.condition(t, sonarrWalk)
		if c.Failure.Code != arrwalk.FailureStatus || !c.Since.Equal(t0) {
			t.Errorf("condition = %+v, want the new class with since unchanged at %v", c, t0)
		}
		if e := f.episodes(t, sonarrWalk); len(e) != 1 || e[0].Seq != openSeq || e[0].Failure != refused {
			t.Errorf("episodes = %+v, want one at seq %d with the class it opened with", e, openSeq)
		}
	})

	t.Run("two arrs failing hold two conditions and two open episodes", func(t *testing.T) {
		f := openStore(t, store.Options{})
		f.observeArr(t, "sonarr", walkFailed, refused, t0)
		f.observeArr(t, "radarr", walkFailed, refused, t0)
		for _, id := range []string{sonarrWalk, radarrWalk} {
			if eps := f.episodes(t, id); len(eps) != 1 || !eps[0].Ended.IsZero() || eps[0].Component != id {
				t.Errorf("%s episodes = %+v, want one open", id, eps)
			}
		}
	})

	t.Run("the streaks round-trip for the next pass", func(t *testing.T) {
		f := openStore(t, store.Options{})
		want := healthstate.ArrFacts{Configured: true, Walk: healthstate.WalkEmpty, EmptyStreak: degradation.ReconcileEscalationThreshold, PartialStreak: 1}
		f.observeArr(t, "sonarr", want, noFailure, t0)
		var got healthstate.ArrFacts
		f.read(t, func(r *bolttable.ReadTx) error { var err error; got, err = f.h.ArrFacts(r, "sonarr"); return err })
		if !reflect.DeepEqual(got, want) {
			t.Errorf("ArrFacts = %+v, want %+v", got, want)
		}
		c, _ := f.condition(t, sonarrWalk)
		if c.Verdict != healthstate.Arr(want) {
			t.Errorf("stored verdict = %+v, want the rule's %+v", c.Verdict, healthstate.Arr(want))
		}
	})

	t.Run("the other components store the rule's verdict and their facts", func(t *testing.T) {
		f := openStore(t, store.Options{})
		sea := healthstate.SeaDexFacts{Observed: true, LastFailed: true, CatalogueFailures: degradation.ReconcileEscalationThreshold}
		ani := healthstate.AniListFacts{Observed: true, PassDegraded: true, DegradedStreak: 1}
		mp := healthstate.MappingFacts{Observed: true, Refused: true, Now: t0, LastGood: t0.Add(-time.Hour), PassInterval: 15 * time.Minute}
		sc := healthstate.ScoutFacts{Now: t0, Started: t0, Deadline: t0.Add(time.Hour), LastRun: healthstate.RunFailed}
		f.write(t, func(tx *store.Tx) error {
			if _, err := f.h.ObserveSeaDex(tx, sea, t0); err != nil {
				return err
			}
			if _, err := f.h.ObserveAniList(tx, ani, t0); err != nil {
				return err
			}
			if _, err := f.h.ObserveMapping(tx, &mp, t0); err != nil {
				return err
			}
			_, err := f.h.ObserveScout(tx, &sc)
			return err
		})
		for id, want := range map[string]healthstate.Verdict{
			"seadex": healthstate.SeaDex(sea), "anilist": healthstate.AniList(ani),
			"mapping": healthstate.Mapping(mp), "scout": healthstate.Scout(sc),
		} {
			if c, found := f.condition(t, id); !found || c.Verdict != want || want.State == "" {
				t.Errorf("%s condition = %+v (found %t), want %+v", id, c, found, want)
			}
		}
		var gotSea healthstate.SeaDexFacts
		var gotAni healthstate.AniListFacts
		f.read(t, func(r *bolttable.ReadTx) error {
			var err error
			if gotSea, err = f.h.SeaDexFacts(r); err != nil {
				return err
			}
			gotAni, err = f.h.AniListFacts(r)
			return err
		})
		if gotSea != sea || gotAni != ani {
			t.Errorf("stored facts = %+v, %+v; want %+v, %+v", gotSea, gotAni, sea, ani)
		}
	})
}

// TestObserveMappingCountsFromTheFailedRun pins that a kept map turns
// Failing only once its failed run, the mapping's open problem episode,
// outlasts eight pass intervals: a quiet stretch with no load does not count,
// and the stored episode carries the run across a restart.
func TestObserveMappingCountsFromTheFailedRun(t *testing.T) {
	pass := 15 * time.Minute
	limit := degradation.TickEscalationThreshold * pass
	degraded := healthstate.Verdict{State: healthstate.Degraded, Reason: "mapping_stale"}
	failing := healthstate.Verdict{State: healthstate.Failing, Reason: "mapping_stale", Condition: degradation.MappingStale}
	type load struct {
		at       time.Duration
		lastGood time.Duration
		refused  bool
	}
	tests := map[string]struct {
		loads []load
		want  healthstate.Verdict
	}{
		"one failure after a quiet three hours":             {[]load{{0, 0, false}, {3 * time.Hour, 0, true}}, degraded},
		"a failure eight intervals into the run":            {[]load{{0, 0, false}, {3 * time.Hour, 0, true}, {3*time.Hour + limit, 0, true}}, degraded},
		"a failure past eight intervals into the run":       {[]load{{0, 0, false}, {3 * time.Hour, 0, true}, {3*time.Hour + limit + time.Minute, 0, true}}, failing},
		"a good load ends the run":                          {[]load{{time.Hour, 0, true}, {2 * time.Hour, 2 * time.Hour, false}, {time.Hour + limit + time.Minute, 2 * time.Hour, true}}, degraded},
		"a restart inside a run older than eight intervals": {[]load{{0, 0, false}, {time.Hour, 0, true}, {time.Hour + limit + time.Minute, 0, true}}, failing},
		"a restart inside a recent run":                     {[]load{{0, 0, false}, {time.Hour, 0, true}, {time.Hour + 2*pass, 0, true}}, degraded},
	}
	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			f := openStore(t, store.Options{})
			var got healthstate.Verdict
			for _, l := range tc.loads {
				facts := healthstate.MappingFacts{Observed: true, Refused: l.refused, LastGood: t0.Add(l.lastGood), PassInterval: pass}
				f.write(t, func(tx *store.Tx) error {
					var err error
					got, err = f.h.ObserveMapping(tx, &facts, t0.Add(l.at))
					return err
				})
			}
			if got != tc.want {
				t.Errorf("verdict = %+v, want %+v", got, tc.want)
			}
		})
	}
}

func TestPruneProblems(t *testing.T) {
	f := openStore(t, store.Options{})
	f.observeArr(t, "sonarr", walkFailed, refused, t0)
	f.observeArr(t, "sonarr", walkOK, noFailure, t0.Add(time.Hour))
	f.observeArr(t, "radarr", walkFailed, refused, t0)
	ended := t0.Add(time.Hour)
	prune := func(now time.Time) {
		t.Helper()
		f.write(t, func(tx *store.Tx) error { _, err := f.h.Prune(tx, now); return err })
	}

	prune(ended.Add(healthstate.ProblemsKept))
	if eps := f.episodes(t, sonarrWalk); len(eps) != 1 {
		t.Errorf("at exactly 90 days the ended episode = %+v, want kept", eps)
	}
	prune(ended.Add(healthstate.ProblemsKept + time.Millisecond))
	if eps := f.episodes(t, sonarrWalk); len(eps) != 0 {
		t.Errorf("past 90 days the ended episode = %+v, want pruned", eps)
	}
	prune(t0.Add(10 * healthstate.ProblemsKept))
	if eps := f.episodes(t, radarrWalk); len(eps) != 1 || !eps[0].Ended.IsZero() {
		t.Errorf("an open episode = %+v, want never pruned", eps)
	}
	if ProblemsKept := healthstate.ProblemsKept; ProblemsKept != 90*24*time.Hour {
		t.Errorf("ProblemsKept = %v, want 90 days", ProblemsKept)
	}
}

func TestStoreComponent(t *testing.T) {
	t.Run("backup_failed while the last backup failed, ok after the next", func(t *testing.T) {
		dir := t.TempDir()
		blocked := filepath.Join(dir, "backups")
		if err := os.WriteFile(blocked, []byte("not a directory"), 0o600); err != nil {
			t.Fatal(err)
		}
		f := openStore(t, store.Options{BackupDir: blocked})
		if got := healthstate.Store(healthstate.StoreFactsOf(f.st.Reader())); got.State != healthstate.OK {
			t.Fatalf("before any backup = %+v, want OK", got)
		}
		if _, err := f.st.Backup(t.Context(), t0); err == nil {
			t.Fatal("a backup into a file path succeeded")
		}
		got := healthstate.Store(healthstate.StoreFactsOf(f.st.Reader()))
		if got != (healthstate.Verdict{State: healthstate.Degraded, Reason: "backup_failed"}) {
			t.Errorf("after a failed backup = %+v, want Degraded backup_failed", got)
		}
		if err := os.Remove(blocked); err != nil {
			t.Fatal(err)
		}
		if _, err := f.st.Backup(t.Context(), t0.Add(time.Hour)); err != nil {
			t.Fatalf("second backup: %v", err)
		}
		if got := healthstate.Store(healthstate.StoreFactsOf(f.st.Reader())); got.State != healthstate.OK {
			t.Errorf("after a good backup = %+v, want OK", got)
		}
	})

	t.Run("a write fault gives no store verdict", func(t *testing.T) {
		armed := errors.New("injected")
		var arm bool
		f := openStore(t, store.Options{CommitFault: func(context.Context) error {
			if arm {
				return armed
			}
			return nil
		}})
		arm = true
		_ = f.st.Write(t.Context(), opTest, func(*store.Tx) error { return nil })
		if got := healthstate.Store(healthstate.StoreFactsOf(f.st.Reader())); got.State != healthstate.OK {
			t.Errorf("after an unknown commit = %+v, want OK: the process exits instead", got)
		}
	})
}

func TestUnreadSeries(t *testing.T) {
	class := arrwalk.ArrFailure{Code: arrwalk.FailureStatus, Status: 503, Transient: true}
	unread := func(ids ...int) []healthstate.SeriesFailure {
		out := make([]healthstate.SeriesFailure, 0, len(ids))
		for _, id := range ids {
			out = append(out, healthstate.SeriesFailure{ArrID: id, Failure: class})
		}
		return out
	}
	partial := func(u []healthstate.SeriesFailure) healthstate.ArrFacts {
		return healthstate.ArrFacts{Configured: true, Walk: healthstate.WalkPartial, PartialStreak: 1, Unread: u}
	}
	stored := func(f *fixture) healthstate.ArrFacts {
		var got healthstate.ArrFacts
		f.read(t, func(r *bolttable.ReadTx) error { var err error; got, err = f.h.ArrFacts(r, "sonarr"); return err })
		return got
	}

	t.Run("60 unread series keep the 50 lowest ids and count 10", func(t *testing.T) {
		f := openStore(t, store.Options{})
		ids := make([]int, 0, 60)
		for id := 60; id >= 1; id-- {
			ids = append(ids, id)
		}
		withDetail := partial(unread(ids...))
		withDetail.Unread[0].Failure.Detail = "boom"
		f.observeArr(t, "sonarr", withDetail, noFailure, t0)
		want := partial(unread(ids[10:]...))
		slices.Reverse(want.Unread)
		want.UnreadMore = 10
		if got := stored(f); !reflect.DeepEqual(got, want) {
			t.Errorf("ArrFacts = %+v, want ids 1..50 with no detail and 10 more", got)
		}
	})
	t.Run("a change in the unread set rewrites the observation", func(t *testing.T) {
		f := openStore(t, store.Options{})
		first := f.observeArr(t, "sonarr", partial(unread(1)), noFailure, t0)
		if seq := f.observeArr(t, "sonarr", partial(unread(1)), noFailure, t0.Add(time.Hour)); seq != first {
			t.Errorf("the same unread set moved seq %d to %d, want no write", first, seq)
		}
		f.observeArr(t, "sonarr", partial(unread(2)), noFailure, t0.Add(2*time.Hour))
		if got := stored(f).Unread; !reflect.DeepEqual(got, unread(2)) {
			t.Errorf("unread = %+v, want series 2 only", got)
		}
	})
}
