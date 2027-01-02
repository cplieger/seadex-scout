package healthstate_test

import (
	"errors"
	"net/http"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/cplieger/go/callgate"
	"github.com/cplieger/seadex-scout/internal/arrwalk"
	"github.com/cplieger/seadex-scout/internal/degradation"
	"github.com/cplieger/seadex-scout/internal/healthstate"
	"github.com/cplieger/seadex-scout/internal/store"
	"github.com/cplieger/seadex-scout/internal/store/storetest"
)

type fixture struct {
	st *store.Store
	h  *healthstate.Tables
}

func openStore(t *testing.T, with ...func(*store.Options)) *fixture {
	t.Helper()
	f := &fixture{st: storetest.Open(t, with...)}
	f.h = healthstate.New(func(s string) string { return s })
	return f
}

func (f *fixture) observeArr(t *testing.T, arr string, facts healthstate.ArrFacts, fail *arrwalk.ArrFailure, now time.Time) {
	t.Helper()
	storetest.Write(t, f.st, func(tx *store.Tx) error { return f.h.ObserveArr(tx, arr, &facts, fail, now) })
}

func (f *fixture) condition(t *testing.T, id string, now time.Time) (c healthstate.Condition, found bool) {
	t.Helper()
	storetest.Read(t, f.st, func(r *store.ReadTx) (err error) {
		c, found, err = f.h.Condition(r, id, now)
		return err
	})
	return c, found
}

func (f *fixture) arrFacts(t *testing.T, arr string) (got healthstate.ArrFacts) {
	t.Helper()
	storetest.Read(t, f.st, func(r *store.ReadTx) (err error) {
		got, err = f.h.ArrFacts(r, arr)
		return err
	})
	return got
}

var (
	walkOK      = healthstate.ArrFacts{Configured: true, Walk: healthstate.WalkComplete}
	walkFailed  = healthstate.ArrFacts{Configured: true, Walk: healthstate.WalkFailed}
	walkEmpty1  = healthstate.ArrFacts{Configured: true, Walk: healthstate.WalkEmpty, EmptyStreak: 1}
	refused     = arrwalk.ArrFailure{Code: arrwalk.FailureUnreachable, Cause: "refused"}
	status500   = arrwalk.ArrFailure{Code: arrwalk.FailureStatus, Status: 500, Transient: true, Detail: "boom"}
	sonarrWalk  = healthstate.ComponentID(healthstate.KindArr, "sonarr")
	radarrWalk  = healthstate.ComponentID(healthstate.KindArr, "radarr")
	sonarrWatch = healthstate.ComponentID(healthstate.KindArrWatch, "sonarr")
	mappingID   = healthstate.ComponentID(healthstate.KindMapping, "")
	scoutID     = healthstate.ComponentID(healthstate.KindScout, "")
)

func TestCondition(t *testing.T) {
	t.Run("a component never observed has none", func(t *testing.T) {
		f := openStore(t)
		if c, found := f.condition(t, sonarrWalk, t0); found {
			t.Errorf("condition = %+v, want none", c)
		}
	})

	t.Run("since moves with each change of the verdict", func(t *testing.T) {
		f := openStore(t)
		for i, step := range []struct {
			fail  *arrwalk.ArrFailure
			want  healthstate.State
			facts healthstate.ArrFacts
		}{
			{facts: walkOK, want: healthstate.OK},
			{facts: walkEmpty1, want: healthstate.Degraded},
			{facts: walkFailed, fail: &refused, want: healthstate.Failing},
			{facts: walkOK, want: healthstate.OK},
		} {
			at := t0.Add(time.Duration(i) * time.Hour)
			f.observeArr(t, "sonarr", step.facts, step.fail, at)
			var fail arrwalk.ArrFailure
			if step.fail != nil {
				fail = *step.fail
			}
			c, found := f.condition(t, sonarrWalk, at.Add(time.Minute))
			if !found || c.Verdict.State != step.want || !c.Since.Equal(at) || c.Arr != "sonarr" || c.Failure != fail {
				t.Errorf("step %d: condition = %+v (found %t), want %s on sonarr since %v with %+v", i, c, found, step.want, at, fail)
			}
		}
	})

	t.Run("an open page hears of a new verdict or failure class and of nothing else", func(t *testing.T) {
		f := openStore(t)
		again := status500
		again.Detail = "a different message"
		rev := storetest.Rev(t, f.st)
		for i, step := range []struct {
			observe func(tx *store.Tx, now time.Time) error
			name    string
			news    bool
		}{
			{name: "a new component", news: true, observe: func(tx *store.Tx, now time.Time) error {
				return f.h.ObserveArr(tx, "sonarr", &walkFailed, &refused, now)
			}},
			{name: "the same facts", observe: func(tx *store.Tx, now time.Time) error {
				return f.h.ObserveArr(tx, "sonarr", &walkFailed, &refused, now)
			}},
			{name: "another class", news: true, observe: func(tx *store.Tx, now time.Time) error {
				return f.h.ObserveArr(tx, "sonarr", &walkFailed, &status500, now)
			}},
			{name: "the class in other words", observe: func(tx *store.Tx, now time.Time) error { return f.h.ObserveArr(tx, "sonarr", &walkFailed, &again, now) }},
			{name: "the end of it", news: true, observe: func(tx *store.Tx, now time.Time) error { return f.h.ObserveArr(tx, "sonarr", &walkOK, nil, now) }},
			{name: "the map's first good load", news: true, observe: func(tx *store.Tx, now time.Time) error {
				return f.h.ObserveMapping(tx, healthstate.MappingFacts{Observed: true}, now)
			}},
			{name: "a later one, which moves last_good", observe: func(tx *store.Tx, now time.Time) error {
				return f.h.ObserveMapping(tx, healthstate.MappingFacts{Observed: true}, now)
			}},
		} {
			storetest.Write(t, f.st, func(tx *store.Tx) error { return step.observe(tx, t0.Add(time.Duration(i)*time.Hour)) })
			now := storetest.Rev(t, f.st)
			if news := now != rev; news != step.news {
				t.Errorf("%s: news = %t, want %t", step.name, news, step.news)
			}
			rev = now
		}
		if n := storetest.Count(t, f.st, "health", "facts ->> '$.last_good' like '2026-11-01T09:%'"); n != 1 {
			t.Error("the map's later good load is not stored")
		}
	})

	t.Run("a standing failure keeps its since and shows the newest words", func(t *testing.T) {
		f := openStore(t)
		f.observeArr(t, "sonarr", walkFailed, &refused, t0)
		starting := status500
		starting.Status = 503
		again := starting
		again.Detail = "a different message"
		for i, fail := range []arrwalk.ArrFailure{starting, again} {
			at := t0.Add(time.Duration(i+1) * time.Hour)
			f.observeArr(t, "sonarr", walkFailed, &fail, at)
			if c, _ := f.condition(t, sonarrWalk, at); c.Failure != fail || !c.Since.Equal(t0) {
				t.Errorf("condition = %+v, want %+v since %v", c, fail, t0)
			}
		}
	})

	// The words of an arr_episodes_failed failure state its two counts.
	t.Run("an episode budget's counts are stored", func(t *testing.T) {
		f := openStore(t)
		budget := arrwalk.ArrFailure{Code: arrwalk.FailureEpisodesFailed, Failed: 5, Kept: 40}
		f.observeArr(t, "sonarr", walkFailed, &budget, t0)
		if c, _ := f.condition(t, sonarrWalk, t0); c.Failure != budget {
			t.Errorf("failure = %+v, want %+v", c.Failure, budget)
		}
		budget.Kept = 41
		f.observeArr(t, "sonarr", walkFailed, &budget, t0.Add(time.Hour))
		if c, _ := f.condition(t, sonarrWalk, t0.Add(time.Hour)); c.Failure != budget || !c.Since.Equal(t0) {
			t.Errorf("condition = %+v, want %+v since %v", c, budget, t0)
		}
	})

	t.Run("the streaks round-trip for the next pass", func(t *testing.T) {
		f := openStore(t)
		want := healthstate.ArrFacts{Configured: true, Walk: healthstate.WalkEmpty, EmptyStreak: degradation.ReconcileEscalationThreshold, PartialStreak: 1}
		f.observeArr(t, "sonarr", want, nil, t0)
		if got := f.arrFacts(t, "sonarr"); !reflect.DeepEqual(got, want) {
			t.Errorf("ArrFacts = %+v, want %+v", got, want)
		}
	})

	t.Run("every component reads by its own rule", func(t *testing.T) {
		f := openStore(t)
		sea := healthstate.SeaDexFacts{Observed: true, LastFailed: true, CatalogueFailures: degradation.ReconcileEscalationThreshold}
		ani := healthstate.AniListFacts{Observed: true, PassDegraded: true, DegradedStreak: 1}
		storetest.Write(t, f.st, func(tx *store.Tx) error {
			return errors.Join(
				f.h.ObserveSeaDex(tx, sea, t0),
				f.h.ObserveAniList(tx, ani, t0),
				f.h.ObserveMapping(tx, healthstate.MappingFacts{Observed: true, Refused: true, LastGood: t0.Add(-time.Hour), PassInterval: 15 * time.Minute}, t0),
				f.h.ObserveScout(tx, &healthstate.ScoutFacts{Started: t0, Deadline: t0.Add(time.Hour), LastRun: healthstate.RunFailed}, t0),
				f.h.ObserveIndexer(tx, healthstate.IndexerFacts{NoFeedKey: true}, t0),
				f.h.ObserveArr(tx, "sonarr", &walkFailed, &refused, t0),
				f.h.ObserveArr(tx, "radarr", &walkEmpty1, nil, t0),
			)
		})
		var got []healthstate.Condition
		var gotSea healthstate.SeaDexFacts
		var gotAni healthstate.AniListFacts
		storetest.Read(t, f.st, func(r *store.ReadTx) (err error) {
			var errSea, errAni error
			got, err = f.h.Conditions(r, t0)
			gotSea, errSea = f.h.SeaDexFacts(r)
			gotAni, errAni = f.h.AniListFacts(r)
			return errors.Join(err, errSea, errAni)
		})
		want := []healthstate.Condition{
			{ID: "anilist", Verdict: v(healthstate.Degraded, "lookups_incomplete")},
			{ID: radarrWalk, Arr: "radarr", Verdict: v(healthstate.Degraded, "walk_empty")},
			{ID: sonarrWalk, Arr: "sonarr", Verdict: v(healthstate.Failing, "arr_unavailable"), Failure: refused},
			{ID: "indexer", Verdict: v(healthstate.Failing, "no_feed_key")},
			{ID: "mapping", Verdict: v(healthstate.Degraded, "mapping_stale")},
			{ID: "scout", Verdict: v(healthstate.Failing, "pass_failed")},
			{ID: "seadex", Verdict: vc(healthstate.Failing, "fetch_failed", degradation.SeaDexCatalogueFetchFailing)},
		}
		for i := range want {
			want[i].Since = t0
		}
		if !reflect.DeepEqual(got, want) {
			t.Errorf("conditions = %+v, want %+v", got, want)
		}
		if gotSea != sea || gotAni != ani {
			t.Errorf("stored facts = %+v, %+v; want %+v, %+v", gotSea, gotAni, sea, ani)
		}
	})
}

// TestTheClockAloneTurnsAComponent: with no write between, a component turns
// at the read past its limit, and its since is the limit itself.
func TestTheClockAloneTurnsAComponent(t *testing.T) {
	pass := 15 * time.Minute
	mapLimit := t0.Add(degradation.TickEscalationThreshold * pass)
	for name, tc := range map[string]struct {
		observe func(*healthstate.Tables, *store.Tx) error
		limit   time.Time
		id      string
		before  healthstate.Verdict
		after   healthstate.Verdict
	}{
		"the map outlasts eight pass intervals": {
			id: mappingID, limit: mapLimit,
			observe: func(h *healthstate.Tables, tx *store.Tx) error {
				return h.ObserveMapping(tx, healthstate.MappingFacts{Observed: true, Refused: true, LastGood: t0.Add(-3 * time.Hour), PassInterval: pass}, t0)
			},
			before: v(healthstate.Degraded, "mapping_stale"),
			after:  vc(healthstate.Failing, "mapping_stale", degradation.MappingStale),
		},
		"the scout outlasts its deadline": {
			id: scoutID, limit: t0.Add(time.Hour),
			observe: func(h *healthstate.Tables, tx *store.Tx) error {
				return h.ObserveScout(tx, &healthstate.ScoutFacts{Started: t0, Deadline: t0.Add(time.Hour), LastCompletedFull: t0, LastRun: healthstate.RunOK}, t0)
			},
			before: v(healthstate.OK, ""),
			after:  v(healthstate.Failing, "deadline_passed"),
		},
		"the scout goes 72 hours without a full check": {
			id: scoutID, limit: t0.Add(healthstate.FullCheckStale),
			observe: func(h *healthstate.Tables, tx *store.Tx) error {
				return h.ObserveScout(tx, &healthstate.ScoutFacts{Started: t0.Add(-time.Hour), Deadline: t0.AddDate(1, 0, 0), LastCompletedFull: t0, LastRun: healthstate.RunOK}, t0)
			},
			before: v(healthstate.OK, ""),
			after:  v(healthstate.Failing, "full_check_stale"),
		},
	} {
		t.Run(name, func(t *testing.T) {
			f := openStore(t)
			storetest.Write(t, f.st, func(tx *store.Tx) error { return tc.observe(f.h, tx) })
			if c, _ := f.condition(t, tc.id, tc.limit); c.Verdict != tc.before || !c.Since.Equal(t0) {
				t.Errorf("at the limit = %+v, want %+v since %v", c, tc.before, t0)
			}
			for _, late := range []time.Duration{time.Second, 48 * time.Hour} {
				if c, _ := f.condition(t, tc.id, tc.limit.Add(late)); c.Verdict != tc.after || !c.Since.Equal(tc.limit) {
					t.Errorf("%v past the limit = %+v, want %+v since %v", late, c, tc.after, tc.limit)
				}
			}
		})
	}
}

// TestArrWatchReadsFromItsFirstFailedTick: the watch tells of its trouble at
// the eighth failed tick, and the condition's since is the first one's start.
func TestArrWatchReadsFromItsFirstFailedTick(t *testing.T) {
	f := openStore(t)
	eighth := t0.Add(7 * time.Minute)
	young := healthstate.ArrWatchFacts{FailingSince: t0, Failure: &status500}
	old := young
	old.Failing = true
	observe := func(facts healthstate.ArrWatchFacts, now time.Time) {
		t.Helper()
		storetest.Write(t, f.st, func(tx *store.Tx) error { return f.h.ObserveArrWatch(tx, "sonarr", facts, now) })
	}
	observe(young, t0)
	if c, _ := f.condition(t, sonarrWatch, t0); c.Verdict != v(healthstate.OK, "") || c.Failure != (arrwalk.ArrFailure{}) {
		t.Errorf("after one failed tick = %+v, want OK with no failure", c)
	}
	observe(old, eighth)
	want := healthstate.Condition{
		ID: sonarrWatch, Arr: "sonarr", Since: t0, Failure: status500,
		Verdict: vc(healthstate.Degraded, "watch_failed", degradation.ArrWatchFailing),
	}
	if c, _ := f.condition(t, sonarrWatch, eighth); !reflect.DeepEqual(c, want) {
		t.Errorf("after the eighth = %+v, want %+v", c, want)
	}
	storetest.Read(t, f.st, func(r *store.ReadTx) error {
		got, found, err := f.h.ArrWatchFacts(r, "sonarr")
		if !found || !reflect.DeepEqual(got, old) {
			t.Errorf("stored facts = %+v (found %t), want %+v", got, found, old)
		}
		if _, found, err := f.h.ArrWatchFacts(r, "radarr"); found || err != nil {
			t.Errorf("radarr's facts before its first tick: found %t, err %v", found, err)
		}
		return err
	})
	observe(healthstate.ArrWatchFacts{}, eighth.Add(time.Minute))
	if c, _ := f.condition(t, sonarrWatch, eighth.Add(time.Minute)); c.Verdict != v(healthstate.OK, "") || !c.Since.Equal(eighth.Add(time.Minute)) {
		t.Errorf("after a good tick = %+v, want OK since then", c)
	}
}

// TestAnArrThatAnswersAgain: what the watch hears ends the fault of a full check that the arr did
// not answer, and no other one. A round that began before that check knows nothing of it.
func TestAnArrThatAnswersAgain(t *testing.T) {
	refused := arrwalk.ArrFailure{Code: arrwalk.FailureUnreachable, Cause: "refused"}
	certificate := arrwalk.ArrFailure{Code: arrwalk.FailureUnreachable, Cause: "tls"}
	key := arrwalk.ArrFailure{Code: arrwalk.FailureUnauthorized, Status: 401}
	for name, tc := range map[string]struct {
		failure arrwalk.ArrFailure
		heard   time.Duration
		want    healthstate.Verdict
	}{
		"away":                       {refused, time.Minute, v(healthstate.Degraded, "arr_unavailable")},
		"away, heard before":         {refused, -time.Minute, v(healthstate.Failing, "arr_unavailable")},
		"with a certificate":         {certificate, time.Minute, v(healthstate.Failing, "walk_failed")},
		"with a key that it refuses": {key, time.Minute, v(healthstate.Failing, "walk_failed")},
	} {
		t.Run(name, func(t *testing.T) {
			f := openStore(t)
			walk := healthstate.ArrFacts{Configured: true, Walk: healthstate.WalkFailed}
			observe := func(fn func(*store.Tx) error) { t.Helper(); storetest.Write(t, f.st, fn) }
			observe(func(tx *store.Tx) error { return f.h.ObserveArr(tx, "sonarr", &walk, &tc.failure, t0) })
			at := t0.Add(tc.heard)
			observe(func(tx *store.Tx) error { return f.h.ArrHeard(tx, "sonarr", at, at) })
			if c, _ := f.condition(t, sonarrWalk, t0.Add(time.Hour)); c.Verdict != tc.want || c.Failure != tc.failure {
				t.Errorf("= %+v, want %+v with its failure", c, tc.want)
			}
			observe(func(tx *store.Tx) error { return f.h.ObserveArr(tx, "sonarr", &walk, &refused, t0.Add(time.Hour)) })
			if c, _ := f.condition(t, sonarrWalk, t0.Add(time.Hour)); c.Verdict != v(healthstate.Failing, "arr_unavailable") {
				t.Errorf("after the next full check that it did not answer = %+v, want it failing again", c)
			}
		})
	}
}

// TestAnArrThatAnswersAndGivesNoLibrary: waiting does not help where the watch hears the arr all
// the time and its library does not come, so that is walk_failed, and needs somebody at once. A
// failure that only an arr gives that was away for a moment needs a second one for that. An arr that
// the watch has missed around the walk was away, unless three walks in a row fail.
func TestAnArrThatAnswersAndGivesNoLibrary(t *testing.T) {
	slow, gateway := arrwalk.ArrFailure{Code: arrwalk.FailureTimeout}, arrwalk.ArrFailure{Code: arrwalk.FailureStatus, Status: http.StatusGatewayTimeout, Transient: true}
	away := map[string]arrwalk.ArrFailure{
		"refused":         {Code: arrwalk.FailureUnreachable, Cause: "refused"},
		"reset":           {Code: arrwalk.FailureUnreachable, Cause: "reset"},
		"no such name":    {Code: arrwalk.FailureUnreachable, Cause: "dns"},
		"bad gateway":     {Code: arrwalk.FailureStatus, Status: http.StatusBadGateway, Transient: true},
		"unavailable":     {Code: arrwalk.FailureStatus, Status: http.StatusServiceUnavailable, Transient: true},
		"another version": {Code: arrwalk.FailureChanged},
	}
	ended, told := v(healthstate.Degraded, "arr_unavailable"), v(healthstate.Failing, "walk_failed")
	// each walk takes 6 minutes, one an hour, and the watch hears the arr a minute after it, for the
	// first time since
	const before, during = -time.Minute, time.Minute
	type run struct {
		failure arrwalk.ArrFailure
		missed  []time.Duration // by walk, since when the watch hears it, from the walk's beginning
		want    []healthstate.Verdict
	}
	cases := map[string]run{
		"a list that takes too long":                       {slow, []time.Duration{before}, []healthstate.Verdict{told}},
		"a proxy that does not wait for the list":          {gateway, []time.Duration{before}, []healthstate.Verdict{told}},
		"the watch has missed it during each walk":         {slow, []time.Duration{during, during, during}, []healthstate.Verdict{ended, ended, told}},
		"the watch has missed it during the first alone":   {slow, []time.Duration{during, before}, []healthstate.Verdict{ended, told}},
		"at a first start, which has no look from before":  {slow, []time.Duration{0}, []healthstate.Verdict{told}},
		"at a first start, whose first look came later on": {slow, []time.Duration{during, before}, []healthstate.Verdict{ended, told}},
	}
	for name, failure := range away {
		cases[name] = run{failure, []time.Duration{before, before, before}, []healthstate.Verdict{ended, told, told}}
		cases[name+", missed by the watch"] = run{failure, []time.Duration{during, during, during}, []healthstate.Verdict{ended, ended, told}}
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			f := openStore(t)
			for i, want := range tc.want {
				began := t0.Add(time.Duration(i) * time.Hour)
				failed, heard := began.Add(6*time.Minute), began.Add(7*time.Minute)
				walk := healthstate.ArrFacts{Configured: true, Walk: healthstate.WalkFailed, WalkBegan: began}
				storetest.Write(t, f.st, func(tx *store.Tx) error { return f.h.ObserveArr(tx, "sonarr", &walk, &tc.failure, failed) })
				was, _ := f.condition(t, sonarrWalk, failed)
				if stands := i > 0 && tc.want[i-1] == told; stands != (was.Verdict == told) {
					t.Errorf("right after walk %d = %+v, want walk_failed to go on: %t", i+1, was.Verdict, stands)
				}
				storetest.Write(t, f.st, func(tx *store.Tx) error { return f.h.ArrHeard(tx, "sonarr", began.Add(tc.missed[i]), heard) })
				if c, _ := f.condition(t, sonarrWalk, heard); c.Verdict != want || c.Failure != tc.failure {
					t.Errorf("once it answers after walk %d = %+v, want %+v with its failure", i+1, c, want)
				}
			}
		})
	}
}

// TestAnArrThatGaveNoLibraryAndThenGoesAway: what it has now is another trouble, which ends by
// itself, and a walk that reads it ends both.
func TestAnArrThatGaveNoLibraryAndThenGoesAway(t *testing.T) {
	f := openStore(t)
	slow, refused := arrwalk.ArrFailure{Code: arrwalk.FailureTimeout}, arrwalk.ArrFailure{Code: arrwalk.FailureUnreachable, Cause: "refused"}
	walk := healthstate.ArrFacts{Configured: true, Walk: healthstate.WalkFailed, WalkBegan: t0}
	storetest.Write(t, f.st, func(tx *store.Tx) error {
		return errors.Join(
			f.h.ObserveArr(tx, "sonarr", &walk, &slow, t0.Add(time.Minute)),
			f.h.ArrHeard(tx, "sonarr", t0, t0.Add(2*time.Minute)),
			f.h.ObserveArrWatch(tx, "sonarr", healthstate.ArrWatchFacts{FailingSince: t0.Add(time.Hour), Failure: &refused, Away: true}, t0.Add(time.Hour)),
			f.h.ObserveArr(tx, "sonarr", &walk, &refused, t0.Add(time.Hour)),
		)
	})
	if c, _ := f.condition(t, sonarrWalk, t0.Add(time.Hour)); c.Verdict != v(healthstate.Failing, "arr_unavailable") {
		t.Errorf("an arr that is away now = %+v, want arr_unavailable", c)
	}
	storetest.Write(t, f.st, func(tx *store.Tx) error {
		return f.h.ObserveArr(tx, "sonarr", &healthstate.ArrFacts{Configured: true, Walk: healthstate.WalkComplete}, nil, t0.Add(2*time.Hour))
	})
	if c, _ := f.condition(t, sonarrWalk, t0.Add(2*time.Hour)); c.Verdict.State != healthstate.OK {
		t.Errorf("an arr that was read = %+v, want it ok", c)
	}
}

// TestACallThatIsNotSentHasTheCauseOfThoseBefore: the gate stops asking an arr that fails, so a
// full check can hear only that. What the watch was told last says why.
func TestACallThatIsNotSentHasTheCauseOfThoseBefore(t *testing.T) {
	f := openStore(t)
	certificate := arrwalk.ArrFailure{Code: arrwalk.FailureUnreachable, Cause: "tls"}
	storetest.Write(t, f.st, func(tx *store.Tx) error {
		return errors.Join(
			f.h.ObserveArrWatch(tx, "sonarr", healthstate.ArrWatchFacts{FailingSince: t0, Failure: &certificate}, t0),
			f.h.ObserveArr(tx, "sonarr", &healthstate.ArrFacts{Configured: true, Walk: healthstate.WalkFailed},
				&arrwalk.ArrFailure{Code: arrwalk.FailureNotSent, Reason: string(callgate.CodeCooling), Until: t0.Add(time.Minute)}, t0),
		)
	})
	if c, _ := f.condition(t, sonarrWalk, t0); c.Verdict != v(healthstate.Failing, "walk_failed") || c.Failure != certificate {
		t.Errorf("= %+v, want it failing for the certificate", c)
	}
}

// TestObserveMappingCountsFromTheFailedRun pins that a kept map turns
// Failing only once its failed run outlasts eight pass intervals: a quiet
// stretch with no load does not count, and the stored facts carry the run
// across a restart.
func TestObserveMappingCountsFromTheFailedRun(t *testing.T) {
	pass := 15 * time.Minute
	limit := degradation.TickEscalationThreshold * pass
	degraded := v(healthstate.Degraded, "mapping_stale")
	failing := vc(healthstate.Failing, "mapping_stale", degradation.MappingStale)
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
			f := openStore(t)
			for _, l := range tc.loads {
				storetest.Write(t, f.st, func(tx *store.Tx) error {
					return f.h.ObserveMapping(tx, healthstate.MappingFacts{Observed: true, Refused: l.refused, LastGood: t0.Add(l.lastGood), PassInterval: pass}, t0.Add(l.at))
				})
			}
			if c, _ := f.condition(t, mappingID, t0.Add(tc.loads[len(tc.loads)-1].at)); c.Verdict != tc.want {
				t.Errorf("verdict = %+v, want %+v", c.Verdict, tc.want)
			}
		})
	}
}

func TestUnreadSeries(t *testing.T) {
	class := arrwalk.ArrFailure{Code: arrwalk.FailureStatus, Status: 503, Transient: true}
	partial := func(ids ...int) healthstate.ArrFacts {
		f := healthstate.ArrFacts{Configured: true, Walk: healthstate.WalkPartial, PartialStreak: 1}
		for _, id := range ids {
			f.Unread = append(f.Unread, healthstate.SeriesFailure{ArrID: id, Failure: class})
		}
		return f
	}

	t.Run("60 unread series keep the 50 lowest ids and count 10", func(t *testing.T) {
		f := openStore(t)
		ids := make([]int, 0, 60)
		for id := 60; id >= 1; id-- {
			ids = append(ids, id)
		}
		withDetail := partial(ids...)
		withDetail.Unread[len(ids)-1].Failure.Detail = "boom"
		f.observeArr(t, "sonarr", withDetail, nil, t0)
		want := partial(ids[10:]...)
		slices.Reverse(want.Unread)
		want.UnreadMore = 10
		if got := f.arrFacts(t, "sonarr"); !reflect.DeepEqual(got, want) {
			t.Errorf("ArrFacts = %+v, want ids 1..50 with no detail and 10 more", got)
		}
	})

	t.Run("a change in the unread set rewrites the facts", func(t *testing.T) {
		f := openStore(t)
		f.observeArr(t, "sonarr", partial(1), nil, t0)
		f.observeArr(t, "sonarr", partial(2), nil, t0.Add(time.Hour))
		if got, want := f.arrFacts(t, "sonarr"), partial(2); !reflect.DeepEqual(got, want) {
			t.Errorf("ArrFacts = %+v, want series 2 only", got)
		}
	})
}

// TestStoredFailuresKeepTheRulesText: no arr text reaches the file but
// through the arr text rule, whichever failure carries it.
func TestStoredFailuresKeepTheRulesText(t *testing.T) {
	const secret = "sentinel-passkey-6c2e"
	fail := arrwalk.ArrFailure{
		Code: arrwalk.FailureUnsupported, Reason: "unknown", Detail: "failed: " + secret,
		App: "Sonarr " + secret, Version: "4.0 " + secret, Current: "v3 " + secret,
	}
	st := storetest.Open(t)
	h := healthstate.New(func(s string) string { return strings.ReplaceAll(s, secret, "[redacted]") })
	unread := healthstate.ArrFacts{Configured: true, Walk: healthstate.WalkPartial, Unread: []healthstate.SeriesFailure{{ArrID: 1, Failure: fail}}}
	storetest.Write(t, st, func(tx *store.Tx) error {
		return errors.Join(
			h.ObserveArr(tx, "sonarr", &walkFailed, &fail, t0),
			h.ObserveArr(tx, "radarr", &unread, nil, t0),
			h.ObserveArrWatch(tx, "sonarr", healthstate.ArrWatchFacts{Failing: true, FailingSince: t0, Failure: &fail}, t0),
		)
	})
	if n := storetest.Count(t, st, "health", "facts like '%[redacted]%'"); n != 3 {
		t.Errorf("%d of 3 components hold the rule's text", n)
	}
	if n := storetest.Count(t, st, "health", "facts like ?", "%"+secret+"%"); n != 0 {
		t.Errorf("%d components hold the secret", n)
	}
	if fail.App != "Sonarr "+secret || unread.Unread[0].Failure.App != fail.App {
		t.Error("an observation changed its caller's failure")
	}
}

// TestObserveSchedule: a start and a change of the cadence move what the
// scout's clocks run against, and leave how the last pass ended.
func TestObserveSchedule(t *testing.T) {
	f := openStore(t)
	schedule := func(deadline, full, now time.Time) {
		t.Helper()
		storetest.Write(t, f.st, func(tx *store.Tx) error { return f.h.ObserveSchedule(tx, t0, deadline, full, now) })
	}
	want := func(now time.Time, want healthstate.Verdict, since time.Time) {
		t.Helper()
		if c, _ := f.condition(t, scoutID, now); c.Verdict != want || !c.Since.Equal(since) {
			t.Errorf("at %v the scout is %+v, want %+v since %v", now, c, want, since)
		}
	}
	schedule(t0.Add(time.Hour), time.Time{}, t0)
	want(t0, v(healthstate.Unknown, ""), t0)
	want(t0.Add(2*time.Hour), v(healthstate.Failing, "deadline_passed"), t0.Add(time.Hour))

	storetest.Write(t, f.st, func(tx *store.Tx) error {
		return f.h.ObserveScout(tx, &healthstate.ScoutFacts{Started: t0, Deadline: t0.Add(time.Hour), LastCompletedFull: t0, LastRun: healthstate.RunDegraded}, t0)
	})
	restart := t0.Add(5 * time.Hour)
	schedule(t0.Add(9*time.Hour), t0, restart)
	want(restart, v(healthstate.Degraded, "pass_degraded"), restart)
	want(t0.Add(10*time.Hour), v(healthstate.Failing, "deadline_passed"), t0.Add(9*time.Hour))
}
