package main

import (
	"io"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/cplieger/seadex-scout/internal/library"
	"github.com/cplieger/seadex-scout/internal/passes"
	"github.com/cplieger/seadex-scout/internal/settings"
	"github.com/cplieger/seadex-scout/internal/store"
	"github.com/cplieger/seadex-scout/internal/store/storetest"
)

// lived is what a daemon asked of SeaDex: when each full check began, counted from the
// start, and how many requests the full and the quick checks made.
type lived struct {
	fulls       []time.Duration
	full, quick int
}

// life drives the composed daemon minute by minute as its timer and its arr watch do, with a
// quick check every hour. passes.TestNextFull and its neighbours have the rule itself, case by
// case and without a store.
type life struct {
	*passHarness
	t     *testing.T
	began time.Time
	lived
	// facts are what the next full check depends on, as they stood at the last check, the last
	// round of the watch and the last save.
	facts passes.Facts
}

func newLife(t *testing.T) *life {
	t.Helper()
	p := newPassHarness(t, newUpstreamFakes(t), harnessOptions{})
	f := skipFixture()
	f.serve(t, p.up, p.clock.now())
	return &life{passHarness: p, t: t, began: p.clock.now()}
}

func (l *life) check(kind passes.Kind, repeat bool) {
	l.t.Helper()
	before := l.up.fakeCalls(fakeSeaDex)
	at := l.clock.now().Sub(l.began)
	submitAny(l.t, l.c.ex, passes.Request{Kind: kind, Source: passes.SourceTimer, Repeat: repeat})
	asked := l.up.fakeCalls(fakeSeaDex) - before
	if l.lastRun(l.t).Kind == passes.KindFull {
		l.fulls, l.full = append(l.fulls, at), l.full+asked
		return
	}
	l.quick += asked
}

// start is a start of the daemon now, with its first pass.
func (l *life) start() {
	l.t.Helper()
	l.runComposedExecutor(l.t)
	l.c.rounds.Clear()
	first := l.c.firstPass(l.t.Context(), l.deps.open.Build)
	l.check(first.Kind, first.Repeat)
}

// minutes lives n minutes. Each says whether the arrs answer otherwise in this one, which
// only a real round of the watch hears.
func (l *life) minutes(n int, each func(minute int) (changed bool)) {
	l.t.Helper()
	look := func() {
		if err := l.c.db.db.View(l.t.Context(), func(r *store.ReadTx) (err error) { l.facts, err = l.c.fullFacts(r); return err }); err != nil {
			l.t.Fatal(err)
		}
	}
	for m := 1; m <= n; m++ {
		l.clock.advance(time.Minute)
		if each != nil && each(m) || m == 1 {
			l.watchRound(l.t)
			look()
		}
		l.roundsOver(l.t, l.clock.now())
		for _, arr := range []string{library.ArrSonarr, library.ArrRadarr} {
			l.facts.Round[arr] = l.clock.now()
		}
		if quiet := l.clock.now().Before(passes.NextFull(&l.facts, true).At); quiet && m%60 != 0 {
			continue
		}
		if due, repeat := l.c.fullDue(true, false); due {
			l.clock.advance(time.Second) // a check ends after it began
			l.check(passes.KindFull, repeat)
			l.clock.advance(-time.Second)
		} else if m%60 == 0 {
			l.check(passes.KindQuick, false)
		}
		look()
	}
}

// TestHowOftenSeaDexIsAsked lives through the outages the rule of the full checks is made
// for (passes.NextFull). Each full check fetches all of SeaDex, one page here.
func TestHowOftenSeaDexIsAsked(t *testing.T) {
	t.Parallel()
	const hour = 60
	at := func(hours, minutes int) time.Duration {
		return time.Duration(hours)*time.Hour + time.Duration(minutes)*time.Minute
	}
	for name, tc := range map[string]struct {
		live  func(l *life)
		fulls []time.Duration
	}{
		"nothing fails for two days": {
			live:  func(l *life) { l.start(); l.minutes(49*hour, nil) },
			fulls: []time.Duration{0, at(24, 0), at(48, 0)},
		},
		"Sonarr is away for the first hour": {
			live: func(l *life) {
				l.up.failLists(0, http.StatusInternalServerError, 0)
				l.up.goesAway(library.ArrSonarr)
				l.start()
				l.minutes(24*hour, func(m int) bool {
					if m == hour {
						l.up.goesAway("")
						l.up.failLists(0, 0, 0)
					}
					return m == hour
				})
			},
			fulls: []time.Duration{0, at(1, 0)},
		},
		"Sonarr answers all along, and its library fails for the first 20 minutes": {
			live: func(l *life) {
				l.up.failLists(0, http.StatusInternalServerError, 0)
				l.start()
				l.minutes(24*hour, func(m int) bool {
					if m == 20 {
						l.up.failLists(0, 0, 0)
					}
					return m == 20
				})
			},
			fulls: []time.Duration{0, at(0, 1), at(0, 16), at(1, 16)},
		},
		"SeaDex is away for a day": {
			live: func(l *life) {
				l.start()
				l.minutes(72*hour, func(m int) bool {
					switch m {
					case 20 * hour:
						l.up.failLists(http.StatusForbidden, 0, 0)
					case 44 * hour:
						l.up.failLists(0, 0, 0)
					}
					return false
				})
			},
			fulls: []time.Duration{0, at(24, 0), at(44, 1), at(68, 1)},
		},
		"one series never answers": {
			live: func(l *life) {
				l.up.failEpisodes(http.StatusInternalServerError, 2)
				l.start()
				l.minutes(48*hour, nil)
			},
			fulls: []time.Duration{0, at(0, 15), at(24, 15)},
		},
		"an empty Radarr, and SeaDex away over the daily check": {
			live: func(l *life) {
				l.up.setMovies()
				l.start()
				l.minutes(48*hour, func(m int) bool {
					switch m {
					case 23 * hour:
						l.up.failLists(http.StatusForbidden, 0, 0)
					case 25 * hour:
						l.up.failLists(0, 0, 0)
					}
					return false
				})
			},
			fulls: []time.Duration{0, at(0, 15), at(24, 15), at(25, 1)},
		},
		"the container ends four minutes into each full check": {
			live: func(l *life) {
				for l.clock.now().Sub(l.began) < 24*time.Hour {
					if l.c.firstPass(l.t.Context(), l.deps.open.Build).Kind != passes.KindFull {
						l.clock.advance(time.Minute)
						continue
					}
					now := l.clock.now()
					l.fulls = append(l.fulls, now.Sub(l.began))
					l.write(l.t, func(tx *store.Tx) error {
						return l.deps.schema.runs.Begin(tx, startedRun(passes.KindFull, passes.SourceTimer, now))
					})
					l.clock.advance(4 * time.Minute)
					l.reopen(l.t, harnessOptions{noSeed: true})
				}
			},
			fulls: []time.Duration{0, at(0, 4), at(0, 8), at(0, 23), at(1, 23), at(5, 23), at(9, 23), at(13, 23), at(17, 23), at(21, 23)},
		},
		"another arr tag is saved, then two restarts": {
			live: func(l *life) {
				l.start()
				l.minutes(2*hour, nil)
				l.saveSettings(l.t, &settings.Filters{ArrTagsExclude: []settings.ArrTag{"4k"}})
				for range 2 {
					l.clock.advance(time.Minute)
					l.reopen(l.t, harnessOptions{noSeed: true})
					l.start()
				}
				l.minutes(5*hour, nil)
			},
			fulls: []time.Duration{0, at(2, 1), at(2, 2)},
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			l := newLife(t)
			tc.live(l)
			if !slices.EqualFunc(l.fulls, tc.fulls, func(got, want time.Duration) bool { return (got - want).Abs() < 3*time.Minute }) {
				t.Errorf("full checks began at %v, want %v", l.fulls, tc.fulls)
			}
			t.Logf("%d full checks asked SeaDex %d times, the quick ones %d times", len(l.fulls), l.full, l.quick)
		})
	}
}

func (l *life) cancel() {
	l.t.Helper()
	if _, err := l.c.ex.Cancel(l.t.Context(), l.c.ex.Work().Running.ID); err != nil {
		l.t.Fatal(err)
	}
}

// fullChecked runs req, a full check, to its end with during in the middle of it.
func (l *life) fullChecked(req passes.Request, during func(*life)) {
	l.t.Helper()
	reached, release := l.up.hold(fakeSonarr)
	done := make(chan struct{})
	go func() {
		defer close(done)
		submitAny(l.t, l.c.ex, req)
	}()
	within(l.t, reached, "the full check asked Sonarr nothing")
	during(l)
	release()
	<-done
}

// TestACancelHoldsWhatASaveAskedFor: the full check that a save asked for is cancelled. The
// next quick check stays one, and the full one comes a quarter of an hour later.
func TestACancelHoldsWhatASaveAskedFor(t *testing.T) {
	t.Parallel()
	l := newLife(t)
	l.start()
	l.minutes(2*60, nil)
	l.fulls = nil
	l.saveSettings(t, &settings.Filters{ArrTagsExclude: []settings.ArrTag{"4k"}})
	l.clock.advance(time.Minute)
	l.fullChecked(passes.Request{Kind: passes.KindFull, Source: passes.SourceTimer}, (*life).cancel)
	cancelled := l.clock.now().Sub(l.began)
	l.clock.advance(time.Minute)
	l.check(passes.KindQuick, false)
	l.minutes(60, nil)
	if want := cancelled + 15*time.Minute; len(l.fulls) != 1 || (l.fulls[0]-want).Abs() > 2*time.Minute {
		t.Errorf("full checks began at %v after the cancel at %v, want one at %v", l.fulls, cancelled, want)
	}
}

// TestTheStartsFullCheckEndsWithoutAResult: after a start the quick checks go on with the
// stored library also when the full check it began with was overtaken by a save, which comes
// again a quarter of an hour after it began, or cancelled, which leaves it to the daily one.
// After a restore there is no library to go on with, so then it comes again soon too.
func TestTheStartsFullCheckEndsWithoutAResult(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		during   func(l *life)
		next     time.Duration
		restored bool
	}{
		"a save of the filters": {
			during: func(l *life) { l.saveSettings(l.t, &settings.Filters{ExcludeRemux: true}) }, next: 5*time.Hour + 15*time.Minute,
		},
		"a save of the arr tags": {
			during: func(l *life) { l.saveSettings(l.t, &settings.Filters{ArrTagsExclude: []settings.ArrTag{"4k"}}) }, next: 5*time.Hour + 15*time.Minute,
		},
		"a cancel":                 {during: (*life).cancel, next: 24 * time.Hour},
		"a cancel after a restore": {during: (*life).cancel, next: 5*time.Hour + 15*time.Minute, restored: true},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			l := newLife(t)
			l.start()
			l.minutes(5*60, nil)
			l.fulls = nil
			if tc.restored {
				backup := storetest.Backup(t, l.c.db.db)
				l.close(t)
				if code := runStoreCommand([]string{"restore", backup}, l.deps.dir, io.Discard, t.Output()); code != 0 {
					t.Fatalf("store restore exit = %d, want 0", code)
				}
				l.compose(t, harnessOptions{noSeed: true})
			} else {
				l.reopen(t, harnessOptions{noSeed: true})
			}
			l.runComposedExecutor(t)
			l.c.rounds.Clear()
			before := len(l.runRows(t))
			l.fullChecked(l.c.firstPass(t.Context(), l.deps.open.Build), tc.during)
			l.minutes(20*60, nil)
			quick := 0
			for _, r := range l.runRows(t)[before:] {
				if r.Kind != passes.KindQuick {
					continue
				}
				if quick++; tc.restored && r.Started.Before(l.began.Add(tc.next+2*time.Minute)) {
					continue // nothing to go on with yet
				}
				if r.Result != passes.ResultOK {
					t.Fatalf("the quick check %v after the start ended %s: %s", r.Started.Sub(l.began)-5*time.Hour, r.Result, strings.Join(r.Reasons, ", "))
				}
			}
			if quick < 15 || len(l.fulls) == 0 || (l.fulls[0]-tc.next).Abs() > 2*time.Minute {
				t.Errorf("%d quick checks, and full ones began at %v; want about 20 and the first at %v", quick, l.fulls, tc.next)
			}
		})
	}
}
