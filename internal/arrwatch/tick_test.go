package arrwatch_test

import (
	"context"
	"fmt"
	"log/slog"
	"net/http"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/cplieger/go/core/slogx/capture"
	"github.com/cplieger/seadex-scout/internal/arrwalk"
	"github.com/cplieger/seadex-scout/internal/arrwatch"
	"github.com/cplieger/seadex-scout/internal/degradation"
	"github.com/cplieger/seadex-scout/internal/grablog"
	"github.com/cplieger/seadex-scout/internal/healthstate"
	"github.com/cplieger/seadex-scout/internal/store"
	"github.com/cplieger/seadex-scout/internal/store/storetest"
	"github.com/cplieger/seadex-scout/internal/view"
	"github.com/cplieger/seadex-scout/internal/wire"
)

var t0 = time.Date(2026, 11, 1, 12, 0, 0, 0, time.UTC)

var (
	sonarr1 = view.Key{Arr: "sonarr", AniListID: 1}
	sonarr2 = view.Key{Arr: "sonarr", AniListID: 2}
	radarr3 = view.Key{Arr: "radarr", AniListID: 3}
)

// fixture is the watch and what it writes through, over one store.
// feedItems is the feed's item of a download, by its guid, and changes how
// often the watch told of something new.
type fixture struct {
	t         *testing.T
	st        *store.Store
	copies    *view.Tables
	health    *healthstate.Tables
	log       *grablog.Log
	watch     *arrwatch.Watch
	feedItems map[string]string
	now       time.Time
	changes   atomic.Int32
	// asked are the entry checks the watch asked for, none of them taken while
	// refuse is set; readAt is when each item was last read.
	asked  [][]int
	readAt map[int]time.Time
	refuse bool
	// off is arr turned off in the settings, and saves how often they were saved.
	off   bool
	saves int
}

func newFixture(t *testing.T) *fixture {
	t.Helper()
	f := &fixture{t: t, st: storetest.Open(t), copies: &view.Tables{}, feedItems: map[string]string{}, now: t0}
	f.health = healthstate.New(func(s string) string { return s })
	f.restart()
	return f
}

// tag is that of the settings now.
func (f *fixture) tag() string { return strings.Repeat("saved ", f.saves) }

// restart is the watch and the grab log of a new process over the store.
func (f *fixture) restart() {
	now := func() time.Time { return f.now }
	f.log = grablog.New()
	f.watch = arrwatch.New(f.st, arrwatch.Sources{
		Current: func(_ *store.ReadTx, _, tag string) (bool, error) {
			return !f.off && tag == f.tag(), nil
		},
		Recheck:   func(ids []int) bool { f.asked = append(f.asked, ids); return !f.refuse },
		ReadTimes: func(*store.ReadTx, string, []int) (map[int]time.Time, error) { return f.readAt, nil },
		Grabs:     f.log, Copies: f.copies, Health: f.health, Changed: func() { f.changes.Add(1) },
		FeedItem: func(_ *store.ReadTx, _ string, d *grablog.Download) (string, error) { return f.feedItems[d.GUID], nil },
	}, now)
}

// tick is a's tick n: n minutes after t0.
func (f *fixture) tick(a *arrFake, n int) {
	f.t.Helper()
	f.tickOn(a, a.client(f.t), n)
}

// tickOn is tick through reads.
func (f *fixture) tickOn(a *arrFake, reads arrwatch.Arr, n int) {
	f.t.Helper()
	f.now = t0.Add(time.Duration(n) * arrwatch.Interval)
	if err := f.watch.Tick(f.t.Context(), f.now, arrwatch.Target{Name: a.w.arr, Arr: reads, Tag: f.tag()}, func() {}); err != nil {
		f.t.Fatalf("tick %d: %v", n, err)
	}
}

func (f *fixture) putCopy(k view.Key, item int, j view.Judged) {
	f.t.Helper()
	storetest.Write(f.t, f.st, func(tx *store.Tx) error {
		_, err := f.copies.Put(tx, k, &view.Copy{Shape: view.ShapeJudged, Title: "Show", Item: item, Judged: j}, view.PutOptions{Now: t0})
		return err
	})
}

func (f *fixture) grabs() []grablog.Grab { return f.log.Read().Since(time.Time{}) }

// grab is the one grab of download.
func (f *fixture) grab(download string) grablog.Grab {
	f.t.Helper()
	all := f.grabs()
	i := slices.IndexFunc(all, func(g grablog.Grab) bool { return g.DownloadID == download })
	if i < 0 {
		f.t.Fatalf("no grab of download %s in %+v", download, all)
	}
	return all[i]
}

// watchCondition is arr's watch as the health page reads it.
func (f *fixture) watchCondition(arr string) (c healthstate.Condition, found bool) {
	f.t.Helper()
	storetest.Read(f.t, f.st, func(r *store.ReadTx) (err error) {
		c, found, err = f.health.Condition(r, healthstate.ComponentID(healthstate.KindArrWatch, arr), f.now)
		return err
	})
	return c, found
}

func (f *fixture) wantOK(arr string) {
	f.t.Helper()
	if c, found := f.watchCondition(arr); !found || c.Verdict.State != healthstate.OK {
		f.t.Errorf("%s's watch = %+v (found %t), want OK", arr, c, found)
	}
}

func (f *fixture) wantFailing(arr string, since time.Time, code arrwalk.FailureCode) {
	f.t.Helper()
	want := healthstate.Verdict{State: healthstate.Degraded, Reason: "watch_failed", Condition: degradation.ArrWatchFailing}
	if c, _ := f.watchCondition(arr); c.Verdict != want || !c.Since.Equal(since) || c.Failure.Code != code {
		f.t.Errorf("%s's watch = %+v, want %+v since %v with %s", arr, c, want, since, code)
	}
}

func judged(season int, releases ...view.FeedRelease) view.Judged {
	return view.Judged{
		Verdict: "have_best", Action: "none", Tier: "best", Releases: releases,
		Scope: view.Scope{Kind: string(wire.ScopeSeason), Season: season},
	}
}

// TestTick drives the watch's reads through arrapi's clients over each arr
// API: what it lists of a download is what the arr answered.
func TestTick(t *testing.T) {
	for _, w := range []arrWire{sonarr4Wire, sonarr5Wire} {
		t.Run(w.app+" "+w.version, func(t *testing.T) {
			f, a := newFixture(t), newArrFake(t, w)
			a.episodes = []view.Episode{{Season: 1, Episode: 1}, {Season: 1, Episode: 2}, {Season: 1, Episode: 3}, {Season: 1, Episode: 4}}
			f.putCopy(sonarr1, seriesItem, judged(1, view.FeedRelease{Release: "release-1", Item: "nyaa:PACK"}))
			f.feedItems["guid-PACK"] = "nyaa:PACK"
			message := "One or more episodes expected in this release were not imported"
			a.set([]download{
				{id: "PACK", state: "importBlocked", episodes: []int{1, 2, 3}, size: 300, messages: []string{message}},
				{id: "NEXT", state: "downloading", episodes: []int{4}, size: 1000, left: 750},
			},
				grabbed(1, t0, "PACK", 1), grabbed(2, t0, "PACK", 2), grabbed(3, t0, "PACK", 3),
				imported(4, t0.Add(30*time.Second), "PACK", 1), imported(5, t0.Add(30*time.Second), "PACK", 2),
				grabbed(6, t0.Add(20*time.Second), "NEXT", 4), grabbed(7, t0.Add(10*time.Second), "BAD", 1),
				entry{id: 8, date: t0.Add(50 * time.Second), event: "downloadFailed", download: "BAD", episode: 1, message: "not enough seeds"},
				entry{id: 9, date: t0.Add(5 * time.Second), event: "downloadIgnored", download: "OUT", episode: 1, message: "removed by hand"},
			)
			f.tick(a, 1)

			pack := f.grab("PACK")
			if pack.State != grablog.ImportBlocked || !pack.InProgress || !slices.Equal(pack.Messages, []string{message}) {
				t.Errorf("the pack held for one episode = %+v, want import_blocked with the arr's message", pack)
			}
			if pack.Copy != sonarr1 || pack.Item != seriesItem || pack.FeedItem != "nyaa:PACK" || pack.Release != "release-1" || pack.Tier != "best" || pack.Source != grablog.SourceFeed {
				t.Errorf("the pack = %+v, want copy %v's, from the feed as release-1", pack, sonarr1)
			}
			if pack.GUID != "guid-PACK" || pack.Title != "release PACK" || pack.Indexer != "seadex-scout (Nyaa)" || pack.InfoURL != "https://nyaa.si/view/PACK" ||
				!pack.GrabbedAt.Equal(t0) || !pack.At.Equal(t0.Add(30*time.Second)) {
				t.Errorf("the pack = %+v, want the names and times of the arr's history", pack)
			}
			if next := f.grab("NEXT"); next.State != grablog.Downloading || next.Percent == nil || *next.Percent != 25 || next.Source != grablog.SourceArr {
				t.Errorf("the next episode = %+v, want downloading, 25 %%, by the arr's own search", next)
			}
			if bad := f.grab("BAD"); bad.State != grablog.Failed || bad.Message != "not enough seeds" {
				t.Errorf("the failed download = %+v, want failed for lack of seeds", bad)
			}
			if out := f.grab("OUT"); out.State != grablog.Ignored || out.Message != "removed by hand" {
				t.Errorf("the ignored download = %+v, want ignored, removed by hand", out)
			}
			// arrapi asks a second early and drops what is older itself.
			if want := f.now.Add(-7*24*time.Hour - time.Second); !a.asked.Equal(want) {
				t.Errorf("the history was asked from %v, want a week before the tick, %v", a.asked, want)
			}

			a.set(nil, grabbed(6, t0.Add(20*time.Second), "NEXT", 4), imported(10, t0.Add(90*time.Second), "NEXT", 4))
			f.tick(a, 2)
			if all := f.grabs(); len(all) != 1 || all[0].State != grablog.Imported {
				t.Errorf("grabs = %+v, want only the imported one: the arr's history no longer holds the others", all)
			}
			a.set(nil, grabbed(6, t0.Add(20*time.Second), "NEXT", 4))
			f.tick(a, 2)
			if next := f.grab("NEXT"); next.State != grablog.Grabbed || !next.InProgress {
				t.Errorf("a grab of 100 seconds ago that the queue does not list yet = %+v, want grabbed, in progress", next)
			}
			f.tick(a, 3)
			if next := f.grab("NEXT"); next.State != grablog.NotInQueue || next.InProgress {
				t.Errorf("a grab that left the queue = %+v, want not_in_queue", next)
			}
		})
	}

	t.Run("a film", func(t *testing.T) {
		f, a := newFixture(t), newArrFake(t, radarrWire)
		f.putCopy(radarr3, movieItem, view.Judged{Verdict: "have_best", Action: "none"})
		a.set([]download{{id: "FILM", state: "downloading", size: 1000, left: 400}}, grabbed(1, t0, "FILM", 0))
		f.tick(a, 1)
		if film := f.grab("FILM"); film.State != grablog.Downloading || film.Copy != radarr3 || film.Item != movieItem || film.Percent == nil || *film.Percent != 60 {
			t.Errorf("film = %+v, want movie %d's, downloading, 60 %%", film, movieItem)
		}
		a.set([]download{{id: "FILM", state: "importing", size: 1000}}, grabbed(1, t0, "FILM", 0), imported(2, t0.Add(time.Minute), "FILM", 0))
		f.tick(a, 2)
		if film := f.grab("FILM"); film.State != grablog.Imported {
			t.Errorf("film = %+v, want imported: the history was read after the queue", film)
		}
	})
}

// TestCopyOfAGrab: a grab is the copy's that is placed on its episode, else
// the one's that lists its feed item, else none's, also where the series has
// one copy: another season of it is nobody's.
func TestCopyOfAGrab(t *testing.T) {
	f, a := newFixture(t), newArrFake(t, sonarr5Wire)
	a.episodes = []view.Episode{{Season: 1, Episode: 1}, {Season: 2, Episode: 1}, {Season: 3, Episode: 1}}
	none := view.Key{Arr: "sonarr"}
	want := func(copies map[string]view.Key) {
		t.Helper()
		for download, want := range copies {
			if g := f.grab(download); g.Copy != want || g.Item != seriesItem {
				t.Errorf("%s joins %v (item %d), want %v and item %d", download, g.Copy, g.Item, want, seriesItem)
			}
		}
	}

	f.putCopy(sonarr1, seriesItem, judged(1, view.FeedRelease{Release: "release-1", Item: "nyaa:J3"}))
	f.feedItems["guid-J3"] = "nyaa:J3"
	a.set(nil, grabbed(1, t0, "J1", 1), grabbed(2, t0, "J2", 2), grabbed(3, t0, "J3", 3))
	f.tick(a, 1)
	f.tick(a, 2)
	want(map[string]view.Key{"J1": sonarr1, "J2": none, "J3": sonarr1})
	if n := a.reads(episodesRead); n != 1 {
		t.Errorf("two ticks read the series' episodes %d times, want once", n)
	}

	f.putCopy(sonarr1, seriesItem, judged(1))
	two := judged(2, view.FeedRelease{Release: "release-2", Item: "nyaa:J3"})
	two.Scope = view.Scope{Kind: string(wire.ScopeEpisodes), Episodes: []view.Episode{{Season: 2, Episode: 1}}}
	f.putCopy(sonarr2, seriesItem, two)
	a.set(nil, grabbed(1, t0, "J1", 1), grabbed(2, t0, "J2", 2), grabbed(3, t0, "J3", 3), grabbed(4, t0, "J4", 3), grabbed(5, t0, "J5", 77))
	f.tick(a, 3)
	f.tick(a, 4)
	want(map[string]view.Key{"J1": sonarr1, "J2": sonarr2, "J3": sonarr2, "J4": none, "J5": none})
	if g := f.grab("J3"); g.Release != "release-2" || g.Tier != "best" {
		t.Errorf("J3 is release %q, tier %q; want release-2, best", g.Release, g.Tier)
	}
	if n := a.reads(episodesRead); n != 2 {
		t.Errorf("the series' episodes were read %d times, want once more for J5 alone: one the arr does not list is not asked for again", n)
	}
	a.set(nil, grabbed(1, t0, "J1", 1), grabbed(6, t0, "J6", 78))
	a.fail(episodesRead, readFailure{status: http.StatusBadGateway})
	f.tick(a, 5)
	if n := len(f.grabs()); n != 0 {
		t.Errorf("%d grabs after a tick whose episode read failed, want none", n)
	}
}

func TestFailedTicks(t *testing.T) {
	broken := readFailure{status: http.StatusBadGateway}

	t.Run("each read's failure empties the arr's grabs and fails the tick", func(t *testing.T) {
		for _, read := range []string{queueRead, historyRead} {
			t.Run(strings.TrimPrefix(read, "/"), func(t *testing.T) {
				f, a := newFixture(t), newArrFake(t, sonarr4Wire)
				a.set([]download{{id: "H1", state: "downloading", episodes: []int{1}}}, grabbed(1, t0, "H1", 1))
				f.tick(a, 0)
				if n, told := len(f.grabs()), f.changes.Load(); n != 1 || told != 1 {
					t.Fatalf("%d grabs and %d changes told after a good tick, want 1 and 1", n, told)
				}
				a.fail(read, broken)
				for n := 1; n <= 8; n++ {
					f.tick(a, n)
				}
				if n, told := len(f.grabs()), f.changes.Load(); n != 0 || told != 2 {
					t.Errorf("%d grabs and %d changes told after failed ticks, want none and 2", n, told)
				}
				f.wantFailing("sonarr", t0.Add(time.Minute), arrwalk.FailureStatus)
			})
		}
	})

	t.Run("the 8th failed tick in a row turns the watch Degraded, a good one OK", func(t *testing.T) {
		f, a := newFixture(t), newArrFake(t, sonarr4Wire)
		f.tick(a, 0)
		a.srv.Close()
		for n := 1; n <= 7; n++ {
			f.tick(a, n)
			f.wantOK("sonarr")
		}
		f.tick(a, 8)
		f.wantFailing("sonarr", t0.Add(time.Minute), arrwalk.FailureUnreachable)
		if c, _ := f.watchCondition("sonarr"); c.Failure.Cause != "refused" {
			t.Errorf("failure cause = %q, want refused", c.Failure.Cause)
		}
		if n := storetest.Count(t, f.st, "health", ""); n != 1 {
			t.Errorf("%d components were written, want the watch's alone: neither the arr's own nor its key's", n)
		}
		f.tick(newArrFake(t, sonarr4Wire), 9)
		f.wantOK("sonarr")
	})

	t.Run("a gate that cools down lets the first question of each tick through", func(t *testing.T) {
		f, a := newFixture(t), newArrFake(t, sonarr4Wire)
		reads := a.on(testBinding(t))
		a.fail(queueRead, broken)
		for n := range 8 {
			f.tickOn(a, reads, n)
		}
		if got, _ := arrwalk.Classify(func() error { _, err := reads.History(t.Context(), t0); return err }()); got.Code != arrwalk.FailureNotSent {
			t.Fatalf("after 8 failures the gate answers another call with %q, so nothing here is tested", got.Code)
		}
		if n := a.reads(queueRead); n != 8 {
			t.Errorf("the arr was asked %d times in 8 ticks, want each time", n)
		}
		f.wantFailing("sonarr", t0, arrwalk.FailureStatus)
		a.mend()
		f.tickOn(a, reads, 8)
		f.wantOK("sonarr")
	})

	t.Run("a gate that holds the calls is no failure of its own", func(t *testing.T) {
		f, a := newFixture(t), newArrFake(t, sonarr4Wire)
		rec := capture.Default(t)
		reads := a.on(testBinding(t))
		a.fail(queueRead, readFailure{status: http.StatusTooManyRequests})
		for n := range 8 {
			f.tickOn(a, reads, n)
		}
		if n := a.reads(queueRead); n != 1 {
			t.Fatalf("the arr was asked %d times, want once: nothing here is tested else", n)
		}
		f.wantFailing("sonarr", t0, arrwalk.FailureStatus)
		if got, want := rec.AttrValuesExact("arr.status.failed", "class"), []string{"arr_status"}; !slices.Equal(got, want) {
			t.Errorf("lines name the classes %q, want %q", got, want)
		}
	})

	t.Run("an arr turned off while a tick read it gets no health back", func(t *testing.T) {
		f, a := newFixture(t), newArrFake(t, sonarr4Wire)
		a.srv.Close()
		f.off = true
		f.tick(a, 0)
		if n := storetest.Count(t, f.st, "health", ""); n != 0 {
			t.Errorf("%d components were written, want none", n)
		}
	})

	t.Run("a good tick starts the count again", func(t *testing.T) {
		f, a := newFixture(t), newArrFake(t, sonarr4Wire)
		for n := range 10 {
			if a.fail(queueRead, broken); n == 5 {
				a.mend()
			}
			f.tick(a, n)
			f.wantOK("sonarr")
		}
	})

	t.Run("a restart keeps since when it fails", func(t *testing.T) {
		f, a := newFixture(t), newArrFake(t, sonarr4Wire)
		a.srv.Close()
		for n := 1; n <= 7; n++ {
			if n == 5 {
				f.restart()
			}
			f.tick(a, n)
			f.wantOK("sonarr")
		}
		f.tick(a, 8)
		f.wantFailing("sonarr", t0.Add(time.Minute), arrwalk.FailureUnreachable)
	})

	t.Run("each arr's watch fails apart", func(t *testing.T) {
		f, s, r := newFixture(t), newArrFake(t, sonarr4Wire), newArrFake(t, radarrWire)
		r.set(nil, grabbed(1, t0, "FILM", 0))
		s.srv.Close()
		for n := range 8 {
			f.tick(s, n)
			f.tick(r, n)
		}
		f.wantFailing("sonarr", t0, arrwalk.FailureUnreachable)
		f.wantOK("radarr")
		f.grab("FILM")
	})
}

// TestTheFirstAnswerOfATickCounts: an arr whose queue answers is there, whatever becomes of its
// history, so the fault of a full check that it did not answer ends with that answer, before the
// history has come, also when that check failed only while the queue was asked for. The watch goes
// on to say that it lacks the history.
func TestTheFirstAnswerOfATickCounts(t *testing.T) {
	for name, meanwhile := range map[string]bool{"after the check": false, "begun before the check failed": true} {
		t.Run(name, func(t *testing.T) {
			f, a := newFixture(t), newArrFake(t, sonarr4Wire)
			sonarr := healthstate.ComponentID(healthstate.KindArr, "sonarr")
			verdict := func() (v healthstate.Verdict) {
				t.Helper()
				storetest.Read(t, f.st, func(r *store.ReadTx) error {
					c, _, err := f.health.Condition(r, sonarr, f.now)
					v = c.Verdict
					return err
				})
				return v
			}
			away := readFailure{status: http.StatusBadGateway}
			a.fail(queueRead, away)
			f.tick(a, 0)
			checkFails := func() {
				storetest.Write(t, f.st, func(tx *store.Tx) error {
					return f.health.ObserveArr(tx, "sonarr", &healthstate.ArrFacts{Configured: true, Walk: healthstate.WalkFailed, WalkBegan: t0},
						&arrwalk.ArrFailure{Code: arrwalk.FailureStatus, Status: http.StatusBadGateway, Transient: true}, f.now)
				})
			}
			reads := savedMeanwhile{Arr: a.client(t)}
			if meanwhile {
				reads.asked = func() {
					f.now = f.now.Add(10 * time.Second)
					checkFails()
					f.now = f.now.Add(10 * time.Second)
				}
			} else {
				checkFails()
			}
			a.mend()
			a.fail(historyRead, away)
			var during healthstate.Verdict
			reads.save = func() { during = verdict() }
			f.tickOn(a, reads, 1)
			if during.State != healthstate.Degraded || verdict() != during {
				t.Errorf("while the history is asked for = %+v and after it %+v, want the fault over in both", during, verdict())
			}
			storetest.Read(t, f.st, func(r *store.ReadTx) error {
				facts, _, err := f.health.ArrWatchFacts(r, "sonarr")
				if facts.Away || facts.Failure == nil || !facts.AnswersSince.Equal(t0.Add(time.Minute)) {
					t.Errorf("the watch has %+v, want an arr that answers since the second tick and gives no history", facts)
				}
				return err
			})
			for n := 2; n <= 7; n++ {
				f.tick(a, n)
			}
			f.wantFailing("sonarr", t0, arrwalk.FailureStatus)
		})
	}
}

// savedMeanwhile is an arr whose connection somebody saves while a tick reads
// its history. Where asked is set, it runs while the tick waits for the queue.
type savedMeanwhile struct {
	arrwatch.Arr
	save, asked func()
}

func (a savedMeanwhile) Queue(ctx context.Context) ([]grablog.QueueItem, error) {
	if a.asked != nil {
		a.asked()
	}
	return a.Arr.Queue(ctx)
}

func (a savedMeanwhile) History(ctx context.Context, since time.Time) ([]grablog.HistoryRecord, error) {
	a.save()
	return a.Arr.History(ctx, since)
}

// TestASaveDuringATick: what the tick read of the server before the save, or
// its failure there, says nothing of the server the settings name now.
func TestASaveDuringATick(t *testing.T) {
	for name, fails := range map[string]bool{"a good read": false, "a failed one": true} {
		t.Run(name, func(t *testing.T) {
			f, a := newFixture(t), newArrFake(t, sonarr4Wire)
			f.putCopy(sonarr1, seriesItem, judged(1))
			a.set([]download{{id: "H1", state: "downloading", episodes: []int{1}}}, grabbed(1, t0, "H1", 1), imported(2, t0, "H1", 1))
			if fails {
				a.fail(historyRead, readFailure{status: http.StatusBadGateway})
			}
			f.tickOn(a, savedMeanwhile{Arr: a.client(t), save: func() { f.saves++ }}, 1)
			if _, found := f.watchCondition("sonarr"); found || len(f.grabs()) != 0 || len(f.asked) != 0 {
				t.Errorf("the tick wrote the watch's health (%t), heard %+v and asked for %v; want nothing of the old server", found, f.grabs(), f.asked)
			}
		})
	}
}

// TestTicksWriteOnlyWhenTheHealthChanges: the watch's row changes at its
// first tick, a first failure, a new class of it, the eighth failed tick and
// the end, and the log hears of the failure, each new class and the end.
func TestTicksWriteOnlyWhenTheHealthChanges(t *testing.T) {
	const sentinel = "s3ntinel-7f3a"
	f, a := newFixture(t), newArrFake(t, sonarr4Wire)
	rec := capture.Default(t)
	stored := func() (row string) {
		storetest.Read(t, f.st, func(r *store.ReadTx) (err error) {
			row, err = store.Value[string](r, "select facts || since_at || told_at from health")
			return err
		})
		return row
	}
	last := stored()
	for n, step := range []struct {
		status int
		wrote  bool
	}{
		{wrote: true},
		{},
		{status: 500, wrote: true},
		{status: 500},
		{status: 500},
		{status: 401, wrote: true},
		{status: 401},
		{status: 401},
		{status: 401},
		{status: 401, wrote: true},
		{status: 401},
		{status: 500, wrote: true},
		{status: 500},
		{wrote: true},
		{},
	} {
		a.mend()
		if step.status != 0 {
			a.fail(queueRead, readFailure{status: step.status, message: fmt.Sprintf("tick %d of https://tracker.example/%s failed", n, sentinel)})
		}
		a.set(nil, grabbed(n+1, t0, fmt.Sprintf("H%d", n), 1))
		f.tick(a, n)
		now := stored()
		if wrote := now != last; wrote != step.wrote {
			t.Errorf("tick %d (status %d) wrote = %t, want %t:\n%s\n%s", n, step.status, wrote, step.wrote, last, now)
		}
		last = now
	}
	var got []string
	for _, r := range rec.Records() {
		attrs := map[string]string{}
		text := r.Message
		r.Attrs(func(at slog.Attr) bool {
			attrs[at.Key] = at.Value.String()
			text += " " + at.Value.String()
			return true
		})
		if strings.Contains(text, sentinel) || strings.Contains(text, "https://") {
			t.Errorf("a line holds the arr's words: %q", text)
		}
		if strings.HasPrefix(r.Message, "arr.status.") {
			got = append(got, strings.TrimSpace(fmt.Sprintf("%s %s %s %s", r.Level, r.Message, attrs["arr"], attrs["class"])))
		}
	}
	want := []string{
		"WARN arr.status.failed sonarr arr_status",
		"WARN arr.status.failed sonarr " + string(arrwalk.FailureUnauthorized),
		"WARN arr.status.failed sonarr arr_status",
		"INFO arr.status.recovered sonarr",
	}
	if !slices.Equal(got, want) {
		t.Errorf("lines =\n%s\nwant\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
}

// TestAnUnknownQueueStepIsToldOnce: arrapi reads a step it does not know as
// none; the log hears of it once for each arr in a process.
func TestAnUnknownQueueStepIsToldOnce(t *testing.T) {
	f, s, r := newFixture(t), newArrFake(t, sonarr4Wire), newArrFake(t, radarrWire)
	rec := capture.Default(t)
	s.set([]download{{id: "H1", state: "downloading", episodes: []int{1}}, {state: "delay", episodes: []int{2}}}, grabbed(1, t0, "H1", 1))
	f.tick(s, 0)
	if n := rec.CountExact("arr.queue.unknown"); n != 0 {
		t.Errorf("%d lines for a known step and a release the arr holds back, want none", n)
	}
	s.set([]download{{id: "H1", state: "paused", episodes: []int{1}}}, grabbed(1, t0, "H1", 1))
	r.set([]download{{id: "H2", state: "paused"}})
	for n := 1; n <= 2; n++ {
		f.tick(s, n)
		f.tick(r, n)
	}
	if got, want := rec.AttrValuesExact("arr.queue.unknown", "arr"), []string{"sonarr", "radarr"}; !slices.Equal(got, want) {
		t.Errorf("lines for %q, want one each for %q", got, want)
	}
	if g := f.grab("H1"); g.State != grablog.Grabbed || !g.InProgress {
		t.Errorf("a grab in an unknown step = %+v, want grabbed, in progress", g)
	}
}
