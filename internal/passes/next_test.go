package passes_test

import (
	"slices"
	"testing"
	"time"

	"github.com/cplieger/seadex-scout/internal/passes"
	"github.com/cplieger/seadex-scout/internal/store"
	"github.com/cplieger/seadex-scout/internal/store/storetest"
)

const (
	quarter = 15 * time.Minute
	day     = 24 * time.Hour
)

var (
	sonarrAway = passes.MissingLibrary("sonarr")
	series7    = passes.MissingTitle("sonarr", 7)
	series8    = passes.MissingTitle("sonarr", 8)
	noFilms    = passes.MissingTitle("radarr", 0)
)

// fullAt is a full check that ended at at, five minutes after it began, and lacked missing.
func fullAt(at time.Time, res passes.Result, missing ...passes.Missing) passes.Record {
	return passes.Record{Kind: passes.KindFull, Started: at.Add(-5 * time.Minute), At: at, Result: res, Missing: missing}
}

func lacks(at time.Time, missing ...passes.Missing) passes.Record {
	return fullAt(at, passes.ResultDegraded, missing...)
}

func repeated(r passes.Record) passes.Record { r.Repeat = true; return r }

// ending are n full checks an hour apart, the newest ending at t0.
func ending(n int, of func(at time.Time) passes.Record) (out []passes.Record) {
	for i := range n {
		out = append(out, of(t0.Add(-time.Duration(i)*time.Hour)))
	}
	return out
}

// repeatsOf are a full check that lacked m and the n repeats after it that lacked it too.
func repeatsOf(n int, m passes.Missing) []passes.Record {
	return append(ending(n, func(at time.Time) passes.Record { return repeated(lacks(at, m)) }), lacks(t0.Add(-5*time.Hour), m))
}

// turns are a full check and the n repeats after it, which lacked a and b in turn, b the last.
func turns(n int, a, b passes.Missing) []passes.Record {
	i := -1
	out := ending(n+1, func(at time.Time) passes.Record {
		i++
		return repeated(lacks(at, []passes.Missing{b, a}[i%2]))
	})
	out[n].Repeat = false
	return out
}

func cutShort(at time.Time) passes.Record { return fullAt(at, passes.ResultInterrupted) }

// TestNextFull is the rule by which a full check comes again, a row for each case. The
// newest check ended at t0 and began five minutes before.
func TestNextFull(t *testing.T) {
	began := t0.Add(-5 * time.Minute)
	in := func(d time.Duration) passes.Next { return passes.Next{At: t0.Add(d)} }
	again := func(d time.Duration) passes.Next { return passes.Next{At: t0.Add(d), Repeat: true} }
	owed := func(at time.Time) passes.Next { return passes.Next{At: at, Owed: true} }
	hears := func(since, round time.Duration) (heard, rounds map[string]time.Time) {
		return map[string]time.Time{"sonarr": t0.Add(since)}, map[string]time.Time{"sonarr": t0.Add(round)}
	}
	sonarrRuns := func(n int) []passes.Record {
		return ending(n, func(at time.Time) passes.Record { return lacks(at, sonarrAway) })
	}
	for name, tc := range map[string]struct {
		fulls []passes.Record
		facts func(f *passes.Facts)
		want  passes.Next
		// daily is with nothing repeated; nil is as want.
		daily *passes.Next
	}{
		"no full check yet": {want: passes.Next{}},
		"a whole one":       {fulls: []passes.Record{fullAt(t0, passes.ResultOK)}, want: in(day)},

		"Sonarr is away": {fulls: sonarrRuns(1), want: in(day)},
		"Sonarr answers again after an hour": {
			fulls: sonarrRuns(1), facts: func(f *passes.Facts) { f.Heard, f.Round = hears(time.Hour, time.Hour) },
			want: again(time.Hour), daily: new(in(day)),
		},
		"Sonarr came back while the check was at work": {
			fulls: sonarrRuns(2), facts: func(f *passes.Facts) { f.Heard, f.Round = hears(-time.Minute, -time.Minute) }, want: again(-time.Minute), daily: new(in(day)),
		},
		"Sonarr answers after five days of daily checks": {
			fulls: sonarrRuns(6), facts: func(f *passes.Facts) { f.Heard, f.Round = hears(2*time.Hour, 2*time.Hour) },
			want: again(2 * time.Hour), daily: new(in(day)),
		},
		"Sonarr answers all along and its library fails": {
			fulls: sonarrRuns(1), facts: func(f *passes.Facts) { f.Heard, f.Round = hears(-time.Hour, time.Minute) }, want: again(time.Minute), daily: new(in(day)),
		},
		"nobody has asked it since": {
			fulls: sonarrRuns(1), facts: func(f *passes.Facts) { f.Heard, f.Round = hears(-time.Hour, -time.Second) }, want: in(day),
		},
		"it fails again": {
			fulls: repeatsOf(1, sonarrAway), facts: func(f *passes.Facts) { f.Heard, f.Round = hears(-time.Hour, time.Minute) }, want: again(quarter), daily: new(in(day)),
		},
		"it fails a third time": {
			fulls: repeatsOf(2, sonarrAway), facts: func(f *passes.Facts) { f.Heard, f.Round = hears(-time.Hour, time.Minute) }, want: again(time.Hour), daily: new(in(day)),
		},
		"it fails a fourth time": {
			fulls: repeatsOf(3, sonarrAway), facts: func(f *passes.Facts) { f.Heard, f.Round = hears(-time.Hour, time.Minute) }, want: again(4 * time.Hour), daily: new(in(day)),
		},
		"it fails a fifth time": {
			fulls: repeatsOf(4, sonarrAway), facts: func(f *passes.Facts) { f.Heard, f.Round = hears(-time.Hour, time.Minute) }, want: in(day),
		},
		"it fails again and then goes away": {
			fulls: repeatsOf(1, sonarrAway), want: in(day),
		},
		"Sonarr goes and comes back right after a repeat": {
			fulls: append([]passes.Record{repeated(lacks(t0, sonarrAway))}, lacks(t0.Add(-time.Hour), sonarrAway)),
			facts: func(f *passes.Facts) { f.Heard, f.Round = hears(2*time.Minute, 2*time.Minute) }, want: again(quarter - 5*time.Minute), daily: new(in(day)),
		},
		"Sonarr goes during a repeat for the map": {
			fulls: append([]passes.Record{repeated(lacks(t0, sonarrAway))}, lacks(t0.Add(-time.Hour), passes.MissingMap)),
			facts: func(f *passes.Facts) { f.Heard, f.Round = hears(2*time.Minute, 2*time.Minute) }, want: again(2 * time.Minute), daily: new(in(day)),
		},
		"it had its four": {
			fulls: repeatsOf(4, sonarrAway),
			facts: func(f *passes.Facts) { f.Heard, f.Round = hears(time.Hour, time.Hour) }, want: in(day),
		},
		"it was read since its four": {
			fulls: append([]passes.Record{lacks(t0, sonarrAway), fullAt(t0.Add(-time.Hour), passes.ResultOK)},
				ending(4, func(at time.Time) passes.Record { return repeated(lacks(at.Add(-2*time.Hour), sonarrAway)) })...),
			facts: func(f *passes.Facts) { f.Heard, f.Round = hears(time.Hour, time.Hour) }, want: again(time.Hour), daily: new(in(day)),
		},

		"it had its four before the daily check": {
			fulls: append([]passes.Record{lacks(t0, sonarrAway)},
				ending(4, func(at time.Time) passes.Record { return repeated(lacks(at.Add(-20*time.Hour), sonarrAway)) })...),
			facts: func(f *passes.Facts) { f.Heard, f.Round = hears(time.Hour, time.Hour) }, want: again(time.Hour), daily: new(in(day)),
		},
		"Sonarr and Radarr go in turn": {
			fulls: turns(4, passes.MissingLibrary("radarr"), sonarrAway),
			facts: func(f *passes.Facts) { f.Heard, f.Round = hears(time.Hour, time.Hour) }, want: in(day),
		},

		"SeaDex is away":               {fulls: []passes.Record{lacks(t0, passes.MissingSeaDex)}, want: in(day)},
		"it answered only before":      {fulls: []passes.Record{lacks(t0, passes.MissingSeaDex)}, facts: func(f *passes.Facts) { f.SeaDexAnswered = began }, want: in(day)},
		"a quick check reaches SeaDex": {fulls: []passes.Record{lacks(t0, passes.MissingSeaDex)}, facts: func(f *passes.Facts) { f.SeaDexAnswered = t0.Add(quarter) }, want: again(quarter), daily: new(in(day))},
		"SeaDex answers a quick check and its list fails again": {
			fulls: repeatsOf(1, passes.MissingSeaDex), facts: func(f *passes.Facts) { f.SeaDexAnswered = t0.Add(time.Minute) }, want: again(quarter), daily: new(in(day)),
		},
		"its list fails a third time": {
			fulls: repeatsOf(2, passes.MissingSeaDex), facts: func(f *passes.Facts) { f.SeaDexAnswered = t0.Add(quarter) }, want: again(time.Hour), daily: new(in(day)),
		},
		"SeaDex answers only after that wait": {
			fulls: repeatsOf(2, passes.MissingSeaDex), facts: func(f *passes.Facts) { f.SeaDexAnswered = t0.Add(2 * time.Hour) }, want: again(2 * time.Hour), daily: new(in(day)),
		},
		"its list fails a fifth time": {
			fulls: repeatsOf(4, passes.MissingSeaDex), facts: func(f *passes.Facts) { f.SeaDexAnswered = t0.Add(quarter) }, want: in(day),
		},

		"the map fails":                               {fulls: []passes.Record{lacks(t0, passes.MissingMap)}, want: again(quarter), daily: new(in(day))},
		"the map fails twice":                         {fulls: ending(2, func(at time.Time) passes.Record { return lacks(at, passes.MissingMap) }), want: again(time.Hour), daily: new(in(day))},
		"the map fails three times":                   {fulls: ending(3, func(at time.Time) passes.Record { return lacks(at, passes.MissingMap) }), want: again(4 * time.Hour), daily: new(in(day))},
		"the map fails four times":                    {fulls: ending(4, func(at time.Time) passes.Record { return lacks(at, passes.MissingMap) }), want: in(day)},
		"AniList fails after the map":                 {fulls: append([]passes.Record{lacks(t0, passes.MissingAniList)}, ending(4, func(at time.Time) passes.Record { return lacks(at.Add(-time.Hour), passes.MissingMap) })...), want: again(quarter), daily: new(in(day))},
		"the map fails after AniList did in a repeat": {fulls: turns(2, passes.MissingAniList, passes.MissingMap), want: again(4 * time.Hour), daily: new(in(day))},
		"SeaDex fails after the map did in a repeat": {
			fulls: turns(2, passes.MissingMap, passes.MissingSeaDex), facts: func(f *passes.Facts) { f.SeaDexAnswered = t0.Add(time.Minute) }, want: again(quarter), daily: new(in(day)),
		},
		"SeaDex fails in the first repeat, which came for the map": {
			fulls: turns(1, passes.MissingMap, passes.MissingSeaDex), facts: func(f *passes.Facts) { f.SeaDexAnswered = t0.Add(time.Minute) }, want: again(time.Minute), daily: new(in(day)),
		},
		"a check that says nothing": {fulls: ending(2, func(at time.Time) passes.Record { return fullAt(at, passes.ResultFailed) }), want: again(time.Hour), daily: new(in(day))},

		"a series that was read before":  {fulls: []passes.Record{lacks(t0, series7), fullAt(t0.Add(-day), passes.ResultOK)}, want: again(quarter), daily: new(in(day))},
		"another series in the repeat":   {fulls: turns(1, series7, series8), want: again(time.Hour), daily: new(in(day))},
		"another one in the second":      {fulls: turns(2, series7, series8), want: again(4 * time.Hour), daily: new(in(day))},
		"another one in the third":       {fulls: turns(3, series7, series8), want: in(day)},
		"a series that never answers":    {fulls: ending(2, func(at time.Time) passes.Record { return lacks(at, series7) }), want: in(day)},
		"another series beside it":       {fulls: []passes.Record{lacks(t0, series7, series8), lacks(t0.Add(-day), series7)}, want: again(quarter), daily: new(in(day))},
		"a Radarr without films":         {fulls: ending(9, func(at time.Time) passes.Record { return lacks(at, noFilms) }), want: in(day)},
		"SeaDex is back beside no films": {fulls: []passes.Record{lacks(t0, noFilms, passes.MissingSeaDex), lacks(t0.Add(-day), noFilms)}, facts: func(f *passes.Facts) { f.SeaDexAnswered = t0.Add(time.Hour) }, want: again(time.Hour), daily: new(in(day))},

		"cut short":         {fulls: []passes.Record{cutShort(t0), fullAt(t0.Add(-time.Hour), passes.ResultOK)}, want: passes.Next{}},
		"cut short twice":   {fulls: ending(2, cutShort), want: passes.Next{}},
		"cut short 3 times": {fulls: ending(3, cutShort), want: in(quarter - 5*time.Minute)},
		"cut short 4 times": {fulls: ending(4, cutShort), want: in(time.Hour - 5*time.Minute)},
		"cut short 5 times": {fulls: ending(5, cutShort), want: in(4*time.Hour - 5*time.Minute)},
		"cut short 9 times": {fulls: ending(9, cutShort), want: in(4*time.Hour - 5*time.Minute)},
		"a save after five cut short": {
			fulls: ending(5, cutShort), facts: func(f *passes.Facts) { f.Saved = t0 }, want: owed(began.Add(quarter)),
		},
		"a save an hour after five cut short": {
			fulls: ending(5, cutShort), facts: func(f *passes.Facts) { f.Saved = t0.Add(time.Hour) }, want: owed(t0.Add(time.Hour)),
		},
		"a save that the fifth had read": {
			fulls: ending(5, cutShort), facts: func(f *passes.Facts) { f.Saved = t0.Add(-10 * time.Minute) }, want: in(4*time.Hour - 5*time.Minute),
		},
		"ended after the end": {fulls: append([]passes.Record{fullAt(t0, passes.ResultOK)}, ending(3, func(at time.Time) passes.Record { return cutShort(at.Add(-time.Hour)) })...), want: in(day)},

		"somebody cancelled the first": {fulls: []passes.Record{fullAt(t0, passes.ResultCancelled)}, want: in(quarter)},
		"somebody cancelled one that was due": {
			fulls: []passes.Record{fullAt(t0, passes.ResultCancelled), fullAt(t0.Add(-2*day), passes.ResultOK)}, want: in(quarter),
		},
		"somebody cancelled one of their own": {
			fulls: []passes.Record{fullAt(t0, passes.ResultCancelled), fullAt(t0.Add(-time.Hour), passes.ResultOK)}, want: in(23 * time.Hour),
		},
		"somebody cancelled a repeat": {
			fulls: []passes.Record{repeated(fullAt(t0, passes.ResultCancelled)), lacks(t0.Add(-time.Hour), passes.MissingMap)}, want: in(23 * time.Hour),
		},
		"somebody cancelled one that made up for one cut short": {
			fulls: []passes.Record{fullAt(t0, passes.ResultCancelled), cutShort(t0.Add(-time.Hour)), fullAt(t0.Add(-2*time.Hour), passes.ResultOK)}, want: in(22 * time.Hour),
		},
		"somebody cancelled the one a save asked for": {
			fulls: []passes.Record{fullAt(t0, passes.ResultCancelled), fullAt(t0.Add(-time.Hour), passes.ResultOK)},
			facts: func(f *passes.Facts) { f.Saved = t0.Add(-10 * time.Minute) }, want: in(quarter),
		},
		"a save after somebody cancelled one": {
			fulls: []passes.Record{fullAt(t0, passes.ResultCancelled), fullAt(t0.Add(-time.Hour), passes.ResultOK)},
			facts: func(f *passes.Facts) { f.Saved = t0.Add(time.Minute) }, want: owed(t0.Add(quarter)),
		},
		"somebody cancelled the first after a restore": {
			fulls: []passes.Record{fullAt(t0, passes.ResultCancelled), fullAt(t0.Add(-time.Hour), passes.ResultOK)},
			facts: func(f *passes.Facts) { f.NoCatalogue = true }, want: in(quarter),
		},
		"a save of the address overtook it": {
			fulls: []passes.Record{fullAt(t0, passes.ResultSkipped), fullAt(t0.Add(-time.Hour), passes.ResultOK)},
			facts: func(f *passes.Facts) { f.Saved = t0.Add(-time.Minute) }, want: owed(began.Add(quarter)),
		},
		"a save of the filters overtook it": {
			fulls: []passes.Record{fullAt(t0, passes.ResultSkipped), fullAt(t0.Add(-time.Hour), passes.ResultOK)}, want: in(quarter - 5*time.Minute),
		},
		"a save overtook the first": {fulls: []passes.Record{fullAt(t0, passes.ResultSkipped)}, want: in(quarter - 5*time.Minute)},
		"a save overtook a repeat": {
			fulls: []passes.Record{repeated(fullAt(t0, passes.ResultSkipped)), lacks(t0.Add(-time.Hour), passes.MissingMap)}, want: again(quarter - 5*time.Minute),
		},
		"a save during a check that went on and failed": {
			fulls: []passes.Record{fullAt(t0, passes.ResultFailed)}, facts: func(f *passes.Facts) { f.Saved = t0.Add(-time.Minute) }, want: owed(began.Add(quarter)),
		},
		"a save right after a check": {
			fulls: []passes.Record{fullAt(t0, passes.ResultOK)}, facts: func(f *passes.Facts) { f.Saved = t0.Add(time.Minute) }, want: owed(began.Add(quarter)),
		},
		"a save an hour after it": {
			fulls: []passes.Record{fullAt(t0, passes.ResultOK)}, facts: func(f *passes.Facts) { f.Saved = t0.Add(time.Hour) }, want: owed(t0.Add(time.Hour)),
		},
		"a save that the check has read": {
			fulls: []passes.Record{fullAt(t0, passes.ResultOK)}, facts: func(f *passes.Facts) { f.Saved = t0.Add(-time.Hour) }, want: in(day),
		},
	} {
		t.Run(name, func(t *testing.T) {
			f := passes.Facts{Fulls: tc.fulls}
			if tc.facts != nil {
				tc.facts(&f)
			}
			if got := passes.NextFull(&f, true); got != tc.want {
				t.Errorf("NextFull = %+v, want %+v", got, tc.want)
			}
			want := tc.want
			if tc.daily != nil {
				want = *tc.daily
			}
			if got := passes.NextFull(&f, false); got != want {
				t.Errorf("NextFull with nothing repeated = %+v, want %+v", got, want)
			}
		})
	}
}

// TestFullChecksInThreeDays lives through what fails, minute by minute, and counts the full
// checks, each a quarter of an hour long, and the longest time between two whole ones.
func TestFullChecksInThreeDays(t *testing.T) {
	const span = 3 * day
	between := func(from, to time.Duration) func(time.Duration) bool {
		return func(d time.Duration) bool { return d >= from && d < to }
	}
	flaps := func(d time.Duration) bool {
		return between(23*time.Hour, 26*time.Hour)(d) && d%(10*time.Minute) >= 5*time.Minute
	}
	never := func(time.Duration) bool { return false }
	for name, tc := range map[string]struct {
		// away is when Sonarr does not answer; each check lacks what lacks says of the nth.
		away  func(time.Duration) bool
		lacks func(n int) passes.Missing
		fulls int
		gap   time.Duration
	}{
		"another series each time":  {away: never, lacks: func(n int) passes.Missing { return passes.MissingTitle("sonarr", n) }, fulls: 12, gap: span},
		"one of two series in turn": {away: never, lacks: func(n int) passes.Missing { return passes.MissingTitle("sonarr", n%2+1) }, fulls: 12, gap: span},
		"the map and AniList in turn": {
			away: never, lacks: func(n int) passes.Missing { return []passes.Missing{passes.MissingMap, passes.MissingAniList}[n%2] }, fulls: 12, gap: span,
		},
		"Sonarr comes and goes for three hours, and is away for one a day later": {
			away:  func(d time.Duration) bool { return flaps(d) || between(49*time.Hour, 50*time.Hour)(d) },
			fulls: 8, gap: 51 * time.Hour,
		},
	} {
		t.Run(name, func(t *testing.T) {
			var fulls []passes.Record
			var since time.Time
			var whole, gap time.Duration
			heard := true
			hear := func(now time.Duration) {
				if is := !tc.away(now); is != heard {
					heard, since = is, t0.Add(now)
				}
			}
			for now := time.Duration(0); now < span; now += time.Minute {
				hear(now)
				f := passes.Facts{Heard: map[string]time.Time{}, Round: map[string]time.Time{"sonarr": t0.Add(now)}, Fulls: fulls}
				if heard {
					f.Heard["sonarr"] = since
				}
				next := passes.NextFull(&f, true)
				if t0.Add(now).Before(next.At) {
					continue
				}
				rec := passes.Record{Kind: passes.KindFull, Started: t0.Add(now), Repeat: next.Repeat, Result: passes.ResultOK}
				lost := false
				for end := now + quarter; now < end; now += time.Minute {
					hear(now)
					lost = lost || !heard
				}
				rec.At = t0.Add(now)
				switch {
				case lost:
					rec.Missing = append(rec.Missing, sonarrAway)
				case tc.lacks != nil:
					rec.Missing = append(rec.Missing, tc.lacks(len(fulls)))
				}
				if len(rec.Missing) > 0 {
					rec.Result = passes.ResultDegraded
				} else {
					gap, whole = max(gap, now-whole), now
				}
				fulls = append([]passes.Record{rec}, fulls...)
			}
			if gap = max(gap, span-whole); len(fulls) > tc.fulls || gap > tc.gap {
				var began []time.Duration
				for _, r := range fulls[max(0, len(fulls)-tc.fulls-1):] {
					began = append(began, r.Started.Sub(t0))
				}
				slices.Reverse(began)
				t.Errorf("%d full checks, the first at %v, the longest time between two whole ones %v; want at most %d and %v", len(fulls), began, gap, tc.fulls, tc.gap)
			}
		})
	}
}

// TestFirstPass: whoever restarts has everything read anew, however short ago and however well the
// last check ended, but in a loop that cuts each one short. The newest check ended at t0 and began
// five minutes before.
func TestFirstPass(t *testing.T) {
	full, quick, judge := passes.KindFull, passes.KindQuick, passes.KindReevaluate
	whole := []passes.Record{fullAt(t0, passes.ResultOK)}
	for name, tc := range map[string]struct {
		fulls              []passes.Record
		after              time.Duration
		saved              time.Time
		noCatalogue, build bool
		want               passes.Kind
		repeat             bool
	}{
		"a new file":                            {noCatalogue: true, want: full},
		"right after a whole one":               {fulls: whole, after: time.Second, want: full},
		"a quarter of an hour after it":         {fulls: whole, after: quarter, want: full},
		"no catalogue right after one":          {fulls: whole, after: time.Minute, noCatalogue: true, want: full},
		"another build right after one":         {fulls: whole, after: time.Minute, build: true, want: full},
		"another build after three cut short":   {fulls: ending(3, cutShort), after: time.Minute, build: true, want: judge},
		"right after a save that owes one":      {fulls: whole, after: 2 * time.Minute, saved: t0.Add(time.Minute), want: full},
		"right after one that lacks a series":   {fulls: []passes.Record{lacks(t0, series7)}, after: time.Minute, want: full},
		"while a repeat for the map is due":     {fulls: []passes.Record{lacks(t0, passes.MissingMap)}, after: quarter, want: full, repeat: true},
		"while the second one is not due yet":   {fulls: turns(1, passes.MissingMap, passes.MissingMap), after: 20 * time.Minute, want: full},
		"right after one that lacks SeaDex":     {fulls: []passes.Record{lacks(t0, passes.MissingSeaDex)}, after: time.Minute, want: full},
		"after one cut short":                   {fulls: ending(1, cutShort), after: time.Minute, want: full},
		"after three cut short":                 {fulls: ending(3, cutShort), after: time.Minute, want: quick},
		"after three cut short and no list yet": {fulls: ending(3, cutShort), after: time.Minute, noCatalogue: true, want: quick},
		"a quarter after three cut short":       {fulls: ending(3, cutShort), after: quarter, want: full},
		"after one that a save overtook":        {fulls: []passes.Record{fullAt(t0, passes.ResultSkipped), fullAt(t0.Add(-time.Hour), passes.ResultOK)}, after: time.Minute, want: full},
		"after one that somebody cancelled":     {fulls: []passes.Record{fullAt(t0, passes.ResultCancelled)}, after: time.Minute, want: full},
	} {
		t.Run(name, func(t *testing.T) {
			f := passes.Facts{Fulls: tc.fulls, Saved: tc.saved, NoCatalogue: tc.noCatalogue}
			if got := passes.FirstPass(&f, t0.Add(tc.after), tc.build); got.Kind != tc.want || got.Repeat != tc.repeat || got.Source != passes.SourceTimer {
				t.Errorf("FirstPass = %+v, want %s, a repeat %t, by the timer", got, tc.want, tc.repeat)
			}
		})
	}
}

// TestFulls: another kind of pass and one that never began are no full checks, and what
// each lacked and began for is as it was stored.
func TestFulls(t *testing.T) {
	f := openRuns(t)
	at, want := t0, []uint64{}
	for _, p := range []struct {
		kind passes.Kind
		res  passes.Result
	}{
		{passes.KindFull, passes.ResultOK},
		{passes.KindQuick, passes.ResultOK},
		{passes.KindFull, passes.ResultInterrupted},
		{passes.KindFull, passes.ResultSkipped},
	} {
		at = at.Add(time.Hour)
		if id := f.ran(t, p.kind, p.res, at); p.kind == passes.KindFull {
			want = append([]uint64{id}, want...)
		}
	}
	f.finishRecord(t, &passes.Record{
		ID: f.nextID(t), Kind: passes.KindFull, Trigger: passes.SourceTimer, Queued: at, Phase: passes.PhaseQueued,
		At: at.Add(time.Minute), Result: passes.ResultSkipped, Reasons: []string{"covered"},
	})
	last := repeated(lacks(at.Add(time.Hour), series7, passes.MissingSeaDex))
	last.ID, last.Queued = f.nextID(t), last.Started
	f.finishRecord(t, &last)
	want = append([]uint64{last.ID}, want...)
	storetest.Read(t, f.st, func(r *store.ReadTx) error {
		got, err := f.runs.Fulls(r)
		var ids []uint64
		for i := range got {
			ids = append(ids, got[i].ID)
		}
		if !slices.Equal(ids, want) {
			t.Fatalf("the full checks are %v, want %v", ids, want)
		}
		if !got[0].Repeat || !slices.Equal(got[0].Missing, last.Missing) {
			t.Errorf("the last one = %+v, want a repeat that lacks %v", got[0], last.Missing)
		}
		return err
	})
}

func TestSeaDexAnswered(t *testing.T) {
	f := openRuns(t)
	quick := func(at time.Time, res passes.Result, missing ...passes.Missing) {
		id := f.open(t, passes.KindQuick, at, at)
		f.finish(t, id, &passes.Finish{At: at, Result: res, Missing: missing})
	}
	want := func(when string, at time.Time) {
		t.Helper()
		storetest.Read(t, f.st, func(r *store.ReadTx) error {
			got, err := f.runs.SeaDexAnswered(r, t0)
			if !got.Equal(at) {
				t.Errorf("%s: SeaDex answered at %v, want %v", when, got, at)
			}
			return err
		})
	}
	quick(t0, passes.ResultOK)
	want("only before", time.Time{})
	quick(t0.Add(quarter), passes.ResultDegraded, passes.MissingSeaDex)
	quick(t0.Add(2*quarter), passes.ResultFailed)
	quick(t0.Add(3*quarter), passes.ResultInterrupted)
	f.ran(t, passes.KindEntry, passes.ResultOK, t0.Add(4*quarter))
	want("no quick check reached it", time.Time{})
	quick(t0.Add(5*quarter), passes.ResultDegraded, passes.MissingMap)
	want("one did", t0.Add(5*quarter))
	quick(t0.Add(6*quarter), passes.ResultDegraded, passes.MissingSeaDex)
	want("it is away again", t0.Add(5*quarter))
}
