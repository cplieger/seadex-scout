package scout

import (
	"context"
	"errors"
	"log/slog"
	"slices"
	"strconv"
	"testing"
	"time"

	"github.com/cplieger/arrapi/v3/sonarr"
	"github.com/cplieger/go/slogx/capture"
	"github.com/cplieger/seadex-scout/internal/arrwalk"
	"github.com/cplieger/seadex-scout/internal/compare"
	"github.com/cplieger/seadex-scout/internal/mapping"
	"github.com/cplieger/seadex-scout/internal/match"
	"github.com/cplieger/seadex-scout/internal/notify"
	"github.com/cplieger/seadex-scout/internal/seadex"
	"github.com/cplieger/seadex-scout/internal/seadexapi"
	"github.com/cplieger/seadex-scout/internal/state"
)

// frierenAniListID is seadexFrierenEntry's AniList id.
const frierenAniListID = 154587

// pollIntervalForEvery is the Deps.PollInterval that makes reconcileEvery()
// report every. Tests state the RATIO they need (how many iterations between
// two reconciles) rather than a duration, because the ratio is what Cycle
// dispatches on; deriving the duration here keeps a change to reconcileInterval
// from silently turning a tick test into a reconcile test.
func pollIntervalForEvery(every int) time.Duration {
	return reconcileInterval / time.Duration(every)
}

// oversizeLatchAtDefaultCadence is how many CONSECUTIVE wedged ticks escalate at
// the default 15-minute cadence the tick tests run at (every=96): the
// frozen-fast-path tolerance is two hours, which that cadence spans in eight
// ticks. Stated as a literal rather than read back from latchTicks, because a
// test that derives its expectation from the conversion it is checking agrees
// with every conversion - including one that pins the floor whatever the
// interval, or one that escalates only after a span no deployment survives.
const oversizeLatchAtDefaultCadence = 8

// tickDeps assembles the cycle dependencies the tick tests share: a healthy
// one-series arr walk (so the FIRST iteration's reconcile populates the cached
// library snapshot every later tick compares against), a fresh in-memory
// mapping cache, and a definitive-not-found AniList so no match is ever
// transiently incomplete.
//
// feed and notifier are the seams individual tests substitute; a nil feed means
// no Torznab feed is configured.
func tickDeps(logger *slog.Logger, sea *fakeSeaDex, feed FeedWriter, notifier *notify.Notifier, every int) (*Deps, *fakeStore) {
	store := &fakeStore{st: state.State{Mapping: frierenMappingCache()}}
	if notifier == nil {
		notifier = notify.NewNotifier(logger, nil)
	}
	sonarr := &fakeSonarr{series: []sonarr.Series{{ID: 7, Title: "Frieren", IDs: sonarr.ExternalIDs{TVDB: 123}, Year: 2023}}}
	return &Deps{
		Logger:       logger,
		Store:        store,
		Library:      arrwalk.NewWalker(&arrwalk.Config{Sonarr: onePass{sonarr}, Logger: scoutTestLogger()}),
		Mapping:      fakeMapping{},
		SeaDex:       sea,
		Matcher:      match.New(match.Config{AniList: notFoundAniList{}, Logger: scoutTestLogger()}),
		Comparer:     compare.New(compare.Config{}),
		Notifier:     notifier,
		Feed:         feed,
		PollInterval: pollIntervalForEvery(every),
	}, store
}

// newTickScout is tickDeps assembled into a Scout.
func newTickScout(logger *slog.Logger, sea *fakeSeaDex, feed FeedWriter, notifier *notify.Notifier, every int) (*Scout, *fakeStore) {
	deps, store := tickDeps(logger, sea, feed, notifier, every)
	return New(deps), store
}

// windowEntry is a SeaDex entry for a window: a curated Nyaa release under an
// AniList id nothing in the test library maps to, so it drives the tick's
// plumbing without producing a finding of its own.
func windowEntry(alID, viewID int) seadex.Entry {
	return seadex.Entry{
		AniListID: alID,
		Torrents: []seadex.Torrent{{
			ReleaseGroup: "SubsPlease",
			Tracker:      "Nyaa",
			InfoHash:     "hash" + strconv.Itoa(viewID),
			URL:          "https://nyaa.si/view/" + strconv.Itoa(viewID),
			IsBest:       true,
			Files:        []seadex.File{{Name: "Show S01E01 1080p.mkv", Length: 1}},
		}},
	}
}

// countWindowModes counts the full and the window fetches, so a test can say
// "the reconcile fetched, the tick did not" without indexing into the call log.
func countWindowModes(sea *fakeSeaDex) (full, window int) {
	return sea.fullFetches, len(sea.windowSince)
}

// lastSummaryCounter reads one counter off the LAST "findings reported" line,
// so a test that seeded the notifier with an earlier pass reads the pass it
// just ran rather than the seed.
func lastSummaryCounter(t *testing.T, recorder *capture.Recorder, key string) (int64, bool) {
	t.Helper()
	var value int64
	var seen bool
	for _, rec := range recorder.Records() {
		if rec.Message != "findings reported" {
			continue
		}
		rec.Attrs(func(a slog.Attr) bool {
			if a.Key == key {
				value, seen = a.Value.Int64(), true
			}
			return true
		})
	}
	return value, seen
}

// TestCycleDispatchesReconcileThenTicks pins the dispatcher: iteration 0 and
// every reconcileEvery-th iteration run the FULL pass, every other one a tick.
// Iteration 0 must reconcile because a tick compares against a cached library
// only a walk can populate and the notifier's finding set is empty until then;
// the periodic reconcile is the backstop for what a window structurally cannot
// see (a deletion, an in-place torrent edit, an outage longer than the window).
// Counted through the SeaDex seam: a reconcile is exactly one FetchEntries, a tick
// exactly one CountWindow.
func TestCycleDispatchesReconcileThenTicks(t *testing.T) {
	logger, recorder := capture.New()
	// An empty window keeps each tick to its probe, so the counts stay
	// unambiguous.
	sea := &fakeSeaDex{entries: seadexFrierenEntry(), countFn: func(context.Context, time.Time) (int, error) {
		return 0, nil
	}}
	const every = 3
	s, _ := newTickScout(logger, sea, nil, nil, every)

	if got := s.reconcileEvery(); got != every {
		t.Fatalf("reconcileEvery() = %d, want %d", got, every)
	}

	const iterations = 7
	for i := range iterations {
		if healthy := s.Cycle(t.Context()); !healthy {
			t.Fatalf("Cycle iteration %d healthy=false, want true", i)
		}
	}

	// Iterations 0, 3 and 6 reconcile; 1, 2, 4 and 5 tick.
	wantReconciles, wantTicks := 3, 4
	full, window := countWindowModes(sea)
	if full != wantReconciles {
		t.Errorf("full fetches = %d, want %d (iterations 0, 3 and 6)", full, wantReconciles)
	}
	if window != 0 {
		t.Errorf("window fetches = %d, want 0 (every probe reported an empty window)", window)
	}
	if got := len(sea.countSince); got != wantTicks {
		t.Errorf("probes = %d, want %d (iterations 1, 2, 4 and 5)", got, wantTicks)
	}
	if n := recorder.CountExact("reconcile complete"); n != wantReconciles {
		t.Errorf("'reconcile complete' count = %d, want %d", n, wantReconciles)
	}
	if n := recorder.CountExact("cycle complete"); n != wantReconciles {
		t.Errorf("'cycle complete' count = %d, want %d (one per full pass)", n, wantReconciles)
	}
}

// TestReconcileStartedNamesTheRealCadence pins the `interval` attribute of the
// reconcile's start line: an operator sizes the reconcile deadman's absence
// window off it, so it has to name the cadence a full pass ACTUALLY runs at -
// the daily target quantized to whole loop iterations - and an external
// scheduler has to be named as one rather than reported as some duration. A
// value short of the truth arms the deadman inside a healthy gap and pages on
// every quiet night.
func TestReconcileStartedNamesTheRealCadence(t *testing.T) {
	for name, tc := range map[string]struct {
		interval time.Duration
		want     string
	}{
		"an unwired interval is an external schedule":  {interval: 0, want: "external"},
		"a negative interval is an external schedule":  {interval: -time.Hour, want: "external"},
		"the default cadence reconciles daily":         {interval: 15 * time.Minute, want: "24h0m0s"},
		"a five-hour loop quantizes down to 20 hours":  {interval: 5 * time.Hour, want: "20h0m0s"},
		"an interval past a day still reconciles once": {interval: 48 * time.Hour, want: "48h0m0s"},
	} {
		t.Run(name, func(t *testing.T) {
			logger, recorder := capture.New()
			deps, _ := tickDeps(logger, &fakeSeaDex{entries: seadexFrierenEntry()}, nil, nil, 1)
			deps.PollInterval = tc.interval
			s := New(deps)

			if healthy := s.Cycle(t.Context()); !healthy {
				t.Fatal("Cycle healthy=false, want true")
			}

			got, ok := recordAttr(recorder, "reconcile started", "interval")
			if !ok {
				t.Fatalf("no interval attribute on the reconcile start line; captured messages: %q", recorder.Messages())
			}
			if got != tc.want {
				t.Errorf("reconcile started interval = %q for a %s poll interval, want %q", got, tc.interval, tc.want)
			}
		})
	}
}

// TestCycleReconcilesEveryIterationWithoutAPollInterval pins the conservative
// default: an unwired or non-positive PollInterval reconciles every time. That
// is what keeps every pre-existing full-cycle test testing a full cycle, and it
// is the right reading for a caller that has not said how often it runs - a
// wrong guess here would silently turn a rarely-invoked entry point into one
// that only ever ticks and never reconciles.
func TestCycleReconcilesEveryIterationWithoutAPollInterval(t *testing.T) {
	for name, interval := range map[string]time.Duration{
		"unwired":  0,
		"negative": -time.Hour,
	} {
		t.Run(name, func(t *testing.T) {
			logger, recorder := capture.New()
			sea := &fakeSeaDex{entries: seadexFrierenEntry()}
			deps, _ := tickDeps(logger, sea, nil, nil, 1)
			deps.PollInterval = interval
			s := New(deps)

			if got := s.reconcileEvery(); got != 1 {
				t.Fatalf("reconcileEvery() = %d, want 1", got)
			}
			for range 3 {
				if healthy := s.Cycle(t.Context()); !healthy {
					t.Fatal("Cycle healthy=false, want true")
				}
			}
			full, window := countWindowModes(sea)
			if full != 3 || window != 0 {
				t.Errorf("fetches = %d full / %d window, want 3 full and 0 window", full, window)
			}
			if len(sea.countSince) != 0 {
				t.Errorf("probes = %d, want 0 (no iteration ticked)", len(sea.countSince))
			}
			if n := recorder.CountExact("reconcile complete"); n != 3 {
				t.Errorf("'reconcile complete' count = %d, want 3", n)
			}
		})
	}
}

// TestReconcileCompleteIsNotEmittedByATick pins the deadman's signal.
//
// The shipped Loki deadman counts "cycle complete" / "cycle degraded", and once
// most iterations are ticks that line can no longer distinguish "the loop is
// alive" from "the backstop still runs". "reconcile complete" is the second
// line that separates them, so it is only useful if a tick never emits it: a
// tick that did would make a reconcile which silently stopped forever look
// perfectly healthy, and every gap the window cannot see would become permanent.
func TestReconcileCompleteIsNotEmittedByATick(t *testing.T) {
	logger, recorder := capture.New()
	sea := &fakeSeaDex{
		entries:       seadexFrierenEntry(),
		windowEntries: []seadex.Entry{windowEntry(1001, 501)},
	}
	s, _ := newTickScout(logger, sea, nil, nil, 96)

	if healthy := s.Cycle(t.Context()); !healthy {
		t.Fatal("reconcile healthy=false, want true")
	}
	if n := recorder.CountExact("reconcile complete"); n != 1 {
		t.Fatalf("'reconcile complete' after the full pass = %d, want 1", n)
	}

	// A PRODUCTIVE tick: it fetches, runs the quick pass and reports, and still must not
	// claim a reconcile happened.
	if healthy := s.Cycle(t.Context()); !healthy {
		t.Fatal("tick healthy=false, want true")
	}
	if n := recorder.CountExact("tick complete"); n != 1 {
		t.Errorf("'tick complete' count = %d, want 1 (the tick did run)", n)
	}
	if n := recorder.CountExact("reconcile complete"); n != 1 {
		t.Errorf("'reconcile complete' count = %d, want 1 (the tick must not emit it)", n)
	}
	if n := recorder.CountExact("cycle complete"); n != 1 {
		t.Errorf("'cycle complete' count = %d, want 1 (a tick is not a completed full cycle either)", n)
	}
}

// TestTickEmptyWindowSkipsFetch pins the cheap path, which is the common one:
// the probe said nothing changed, so the tick stops there. It must not fetch
// (that would spend a real page's bytes to learn what the ~88-byte probe already
// said), it is healthy (an empty window is a SUCCESSFUL tick - the marker
// attests the loop is alive, not that anything changed), and it advances the
// empty-run diagnostic.
func TestTickEmptyWindowSkipsFetch(t *testing.T) {
	logger, recorder := capture.New()
	sea := &fakeSeaDex{
		entries: seadexFrierenEntry(),
		// A populated window that must never be fetched: were the tick to fetch
		// anyway, the feed and report assertions below would change.
		windowEntries: []seadex.Entry{windowEntry(1001, 501)},
		countFn:       func(context.Context, time.Time) (int, error) { return 0, nil },
	}
	feed := &fakeFeed{}
	s, store := newTickScout(logger, sea, feed, nil, 96)

	if healthy := s.Cycle(t.Context()); !healthy {
		t.Fatal("reconcile healthy=false, want true")
	}
	savesAfterReconcile := store.saves

	if healthy := s.Cycle(t.Context()); !healthy {
		t.Fatal("tick healthy=false, want true (an empty window is a successful tick)")
	}

	if _, window := countWindowModes(sea); window != 0 {
		t.Errorf("window fetches = %d, want 0 (the probe already answered)", window)
	}
	if s.oversizeRun != 0 {
		t.Errorf("oversizeRun = %d, want 0", s.oversizeRun)
	}
	// A quiet tick still runs the quick pass over the held catalogue, so
	// age-out and a mapping or order change apply on a quiet SeaDex stretch.
	if got := feed.quickEntries; len(got) != 1 || !slices.Equal(got[0], []int{frierenAniListID}) {
		t.Errorf("quick passes = %v, want one over the reconcile's catalogue [[%d]]", got, frierenAniListID)
	}
	if store.saves != savesAfterReconcile {
		t.Errorf("saves = %d, want the reconcile's %d (an empty tick learned nothing to persist)",
			store.saves, savesAfterReconcile)
	}
	// The window's cost bound is a probe, not a fetch - but the tick DID
	// complete, so it must say so and it must re-state the finding set. Both are
	// the alerting contract: a silent iteration is indistinguishable from a
	// wedged loop for the scan deadman, and an emission gap longer than the
	// better-release rule's lookback resolves every standing finding and then
	// re-fires the whole set.
	if n := recorder.CountExact("tick complete"); n != 1 {
		t.Errorf("'tick complete' count = %d, want 1 (an empty window is a completed tick, and the deadman counts this line)", n)
	}
	if n := recorder.CountExact("findings reported"); n != 2 {
		t.Errorf("'findings reported' count = %d, want 2 (the reconcile's, then the empty tick's re-statement)", n)
	}
}

// TestTickOversizeWindowSkipsFetchAndEscalates pins a window too large to fetch
// in one request: the tick must not fetch a prefix of it, because the walk sorts
// on `created` so page 1 holds the OLDEST records, precisely not what a freshness
// pass wants. The latch escalates to ERROR because nothing in this stack alerts on
// WARN, and while the condition holds the fast path is FROZEN (no new RSS item, no
// new finding) with only the daily reconcile still working.
func TestTickOversizeWindowSkipsFetchAndEscalates(t *testing.T) {
	logger, recorder := capture.New()
	sea := &fakeSeaDex{
		entries:       seadexFrierenEntry(),
		windowEntries: []seadex.Entry{windowEntry(1001, 501)},
		countFn: func(context.Context, time.Time) (int, error) {
			return seadexapi.MaxWindowEntries + 1, nil
		},
	}
	feed := &fakeFeed{}
	// A 15-minute cadence (the default), where the frozen-fast-path tolerance
	// derives to 8 ticks - well inside one reconcile period, so the whole run
	// below is ticks.
	s, _ := newTickScout(logger, sea, feed, nil, 96)
	if healthy := s.Cycle(t.Context()); !healthy {
		t.Fatal("reconcile healthy=false, want true")
	}

	latch := oversizeLatchAtDefaultCadence
	const warnMsg = "SeaDex change window too large to fetch; deferring to the reconcile"
	const errSub = "SeaDex change window has been too large to fetch repeatedly"
	for i := 1; i <= latch; i++ {
		if healthy := s.Cycle(t.Context()); !healthy {
			t.Fatalf("oversize tick %d healthy=false, want true (it is degraded, not unhealthy)", i)
		}
		if s.oversizeRun != i {
			t.Errorf("after %d oversize ticks oversizeRun = %d, want %d", i, s.oversizeRun, i)
		}
		wantWarns, wantErrors := i, 0
		if i >= latch {
			// The latch tick escalates INSTEAD of warning, so the WARN count
			// stops one short of the tick count.
			wantWarns, wantErrors = i-1, 1
		}
		if got := recorder.CountExact(warnMsg); got != wantWarns {
			t.Errorf("after %d oversize ticks WARN count = %d, want %d", i, got, wantWarns)
		}
		if got := recorder.CountLevel(slog.LevelError, errSub); got != wantErrors {
			t.Errorf("after %d oversize ticks ERROR count = %d, want %d", i, got, wantErrors)
		}
	}
	if got, ok := recorder.AttrValue(errSub, "condition"); !ok || got != "seadex-window-oversize" {
		t.Errorf("escalated oversize ERROR condition = %q (found=%t), want seadex-window-oversize (the standing alert rule keys on it)", got, ok)
	}
	if _, window := countWindowModes(sea); window != 0 {
		t.Errorf("window fetches = %d, want 0 (an oversized window defers to the reconcile, it does not fetch a prefix)", window)
	}
	if feed.quickCalls != 0 {
		t.Errorf("quick passes = %d, want 0", feed.quickCalls)
	}
}

// TestTickOversizeBoundAdmitsOnePage pins the boundary of the oversize test,
// the one place an off-by-one silently changes behaviour: a window the probe
// counts at exactly MaxWindowEntries, one full page, is fetched, and one more
// defers with its warning. That one response delivers a full page whole is
// the client's (TestFetchWindowIsWholeOnlyWhenOneResponseDeliversIt).
func TestTickOversizeBoundAdmitsOnePage(t *testing.T) {
	tests := map[string]struct {
		count      int
		wantFetch  bool
		wantWarned bool
	}{
		"one below the bound fetches": {seadexapi.MaxWindowEntries - 1, true, false},
		"exactly the bound fetches":   {seadexapi.MaxWindowEntries, true, false},
		"above the bound defers":      {seadexapi.MaxWindowEntries + 1, false, true},
	}
	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			logger, recorder := capture.New()
			sea := &fakeSeaDex{
				entries:       seadexFrierenEntry(),
				windowEntries: []seadex.Entry{windowEntry(1001, 501)},
				countFn: func(context.Context, time.Time) (int, error) {
					return tc.count, nil
				},
			}
			s, _ := newTickScout(logger, sea, nil, nil, 96)
			if healthy := s.Cycle(t.Context()); !healthy {
				t.Fatal("reconcile healthy=false, want true")
			}
			if healthy := s.Cycle(t.Context()); !healthy {
				t.Fatal("tick healthy=false, want true")
			}

			_, window := countWindowModes(sea)
			if gotFetch := window > 0; gotFetch != tc.wantFetch {
				t.Errorf("window fetched = %v, want %v for a reported count of %d", gotFetch, tc.wantFetch, tc.count)
			}
			gotWarn := recorder.Contains("SeaDex change window too large to fetch")
			if gotWarn != tc.wantWarned {
				t.Errorf("oversize warning present = %v, want %v", gotWarn, tc.wantWarned)
			}
		})
	}
}

// TestTickProductiveResetsTheOversizeRun pins the reset. The wedge counter
// measures a CONSECUTIVE run, so a productive tick has to clear it - otherwise a
// single long spell of oversized windows would latch its diagnostic permanently,
// and the next genuine wedge would be indistinguishable from the noise it left
// behind.
//
// The counter is driven to just under its latch first, so the assertion is about
// the reset and not about a counter that never moved.
func TestTickProductiveResetsTheOversizeRun(t *testing.T) {
	logger := scoutTestLogger()
	sea := &fakeSeaDex{
		entries:       seadexFrierenEntry(),
		windowEntries: []seadex.Entry{windowEntry(1001, 501)},
	}
	s, _ := newTickScout(logger, sea, &fakeFeed{}, nil, 96)
	if healthy := s.Cycle(t.Context()); !healthy {
		t.Fatal("reconcile healthy=false, want true")
	}
	// The counter is latched against a wall-clock tolerance converted at this
	// loop's interval, so prime from the derived value rather than a literal
	// count.
	s.oversizeRun = s.latchTicks() - 1

	if healthy := s.Cycle(t.Context()); !healthy {
		t.Fatal("productive tick healthy=false, want true")
	}

	if s.oversizeRun != 0 {
		t.Errorf("oversizeRun = %d, want 0 after a productive tick", s.oversizeRun)
	}
	if _, window := countWindowModes(sea); window != 1 {
		t.Errorf("window fetches = %d, want 1 (the tick was productive)", window)
	}
}

// TestTickRunsTheQuickPassOverTheMergedCatalogue pins the feed dispatch in
// both directions, because an inverted dispatch is silent: a reconcile runs the
// full pass over its fetch, and a tick runs the quick pass, never the full one,
// over the reconcile's catalogue with the window merged in, in AniList id order.
func TestTickRunsTheQuickPassOverTheMergedCatalogue(t *testing.T) {
	logger := scoutTestLogger()
	window := []seadex.Entry{windowEntry(1002, 502), windowEntry(1001, 501)}
	sea := &fakeSeaDex{entries: seadexFrierenEntry(), windowEntries: window}
	feed := &fakeFeed{}
	s, _ := newTickScout(logger, sea, feed, nil, 96)

	if healthy := s.Cycle(t.Context()); !healthy {
		t.Fatal("reconcile healthy=false, want true")
	}
	if feed.calls != 1 || feed.quickCalls != 0 {
		t.Errorf("after the reconcile: full passes %d, quick passes %d; want 1 and 0", feed.calls, feed.quickCalls)
	}

	if healthy := s.Cycle(t.Context()); !healthy {
		t.Fatal("tick healthy=false, want true")
	}
	if feed.calls != 1 {
		t.Errorf("full passes after the tick = %d, want the reconcile's 1 (a tick must never ask the trackers)", feed.calls)
	}
	want := []int{1001, 1002, frierenAniListID}
	slices.Sort(want)
	if got := feed.quickEntries; len(got) != 1 || !slices.Equal(got[0], want) {
		t.Errorf("quick passes = %v, want one over %v (the catalogue with the window merged in)", got, want)
	}
}

// TestTickFeedPassFailureKeepsTheTickHealthy pins the feed's blast radius: it
// is arr-independent and its own concern, so a failed quick pass keeps the last
// good feed, warns, and leaves the tick healthy and still reporting - the same
// contract rebuildFeed has on the full pass.
func TestTickFeedPassFailureKeepsTheTickHealthy(t *testing.T) {
	logger, recorder := capture.New()
	sea := &fakeSeaDex{
		entries:       seadexFrierenEntry(),
		windowEntries: []seadex.Entry{windowEntry(1001, 501)},
	}
	feed := &fakeFeed{quickErr: errors.New("quick boom")}
	s, _ := newTickScout(logger, sea, feed, nil, 96)

	if healthy := s.Cycle(t.Context()); !healthy {
		t.Fatal("reconcile healthy=false, want true")
	}
	if healthy := s.Cycle(t.Context()); !healthy {
		t.Fatal("tick healthy=false, want true (a feed failure must not fail the tick)")
	}
	if !recorder.Contains("indexer feed quick pass failed; keeping previous feed") {
		t.Errorf("feed quick pass failure not warned; messages: %v", recorder.Messages())
	}
	if n := recorder.CountExact("tick complete"); n != 1 {
		t.Errorf("'tick complete' count = %d, want 1 (the tick still finished its compare and report)", n)
	}
}

// TestTickDeletesOnlyRowsItEvaluated pins the tick's deletion authority: the set
// of entries it EVALUATED, not the set it fetched. A row whose entry the tick
// never carried must be carried forward, or the alert clears while the condition
// holds and re-raises as new on the next reconcile. A row whose entry the tick DID
// carry but could not link to a library item must ALSO be carried: the app lost
// track of the item rather than the condition being fixed, and that case is not in
// IncompleteIDs, so nothing else protects it. Asserted through the notifier's own
// behaviour: three rows seeded, the window carries two owners, one resolves.
func TestTickDeletesOnlyRowsItEvaluated(t *testing.T) {
	logger, recorder := capture.New()
	notifier := notify.NewNotifier(logger, nil)
	// Seed three standing rows: the mapped in-library owner, an owner the window
	// never carries, and an owner the window carries but cannot resolve.
	seed := func() {
		notifier.Report([]compare.Finding{
			tickFinding(154587, 501),
			tickFinding(1002, 502),
			tickFinding(1003, 503),
		}, nil)
	}
	seed()
	if total, _ := lastSummaryCounter(t, recorder, "total"); total != 3 {
		t.Fatalf("seeded finding set = %d rows, want 3", total)
	}

	// The window carries 154587 (mapped to the walked Frieren series, so the
	// tick evaluates it and it produces no finding) and 1003 (nothing in the
	// test library maps to it, so the tick cannot evaluate it at all).
	sea := &fakeSeaDex{
		entries:       seadexFrierenEntry(),
		windowEntries: append(seadexFrierenEntry(), windowEntry(1003, 503)),
	}
	s, _ := newTickScout(logger, sea, nil, notifier, 96)
	if healthy := s.Cycle(t.Context()); !healthy {
		t.Fatal("reconcile healthy=false, want true")
	}
	// The reconcile re-reported with FULL authority, so re-seed the standing
	// rows it deleted by omission before the tick runs.
	seed()

	if healthy := s.Cycle(t.Context()); !healthy {
		t.Fatal("tick healthy=false, want true")
	}

	total, seen := lastSummaryCounter(t, recorder, "total")
	if !seen {
		t.Fatal("the tick emitted no 'findings reported' summary line")
	}
	if total != 2 {
		t.Errorf("finding set after the tick = %d rows, want 2 (1002, never carried, and 1003, carried but unresolvable)", total)
	}
	carried, _ := lastSummaryCounter(t, recorder, "carried")
	if carried != 2 {
		t.Errorf("carried = %d, want 2 (the row outside the window plus the row the tick could not evaluate)", carried)
	}
	// Nothing was preserved for incompleteness: with a definitive-not-found
	// AniList no match is transiently incomplete, so the survival above is
	// attributable to the authority bound alone.
	if preserved, _ := lastSummaryCounter(t, recorder, "preserved"); preserved != 0 {
		t.Errorf("preserved = %d, want 0 (no entry had incomplete evidence)", preserved)
	}
}

// TestTickResolvesTheFindingOfACopyTheSpecialsSwitchHides pins the hidden half
// of the tick's deletion authority. With specials off the matcher leaves out a
// Sonarr copy on season 0, so the entry has no in-library match; its standing
// row must still resolve on the tick that carries it, or the alert outlives the
// switch until the next reconcile.
func TestTickResolvesTheFindingOfACopyTheSpecialsSwitchHides(t *testing.T) {
	const haikyuOVA = 107351
	logger, recorder := capture.New()
	notifier := notify.NewNotifier(logger, nil)
	sea := &fakeSeaDex{
		entries:       append(seadexFrierenEntry(), windowEntry(haikyuOVA, 601)),
		windowEntries: []seadex.Entry{windowEntry(haikyuOVA, 601)},
	}
	deps, store := tickDeps(logger, sea, nil, notifier, 96)
	store.st.Mapping.Records = append(store.st.Mapping.Records,
		mapping.Record{AniListID: haikyuOVA, AniDBID: 8500, TvdbID: 278157, SeasonKind: mapping.SeasonPresent})
	store.st.Mapping.Mappings = map[int]mapping.Mapping{8500: {Specials: []int{5}, SpecialsTvdb: 278157, SpecialsEpisodes: 1}}
	deps.Library = arrwalk.NewWalker(&arrwalk.Config{Sonarr: onePass{&fakeSonarr{series: []sonarr.Series{
		{ID: 7, Title: "Frieren", IDs: sonarr.ExternalIDs{TVDB: 123}, Year: 2023},
		{ID: 8, Title: "HAIKYU!!", IDs: sonarr.ExternalIDs{TVDB: 278157}, Year: 2014},
	}}}, Logger: scoutTestLogger()})
	deps.Matcher = match.New(match.Config{AniList: notFoundAniList{}, Logger: scoutTestLogger(), ExcludeSpecials: true})
	s := New(deps)
	if healthy := s.Cycle(t.Context()); !healthy {
		t.Fatal("reconcile healthy=false, want true")
	}
	notifier.Report([]compare.Finding{tickFinding(haikyuOVA, 601)}, nil)

	if healthy := s.Cycle(t.Context()); !healthy {
		t.Fatal("tick healthy=false, want true")
	}
	if total, seen := lastSummaryCounter(t, recorder, "total"); !seen || total != 0 {
		t.Errorf("finding set after the tick = %d rows (summary seen %v), want 0: the tick evaluated the hidden copy's entry", total, seen)
	}
	if carried, _ := lastSummaryCounter(t, recorder, "carried"); carried != 0 {
		t.Errorf("carried = %d, want 0", carried)
	}
}

// TestTickInterruptedDuringMatchingPublishesNothingAndPersists pins the tick's
// post-match shutdown outcome. match.Matcher.Match returns early on a cancelled
// context, so the set it hands back is TRUNCATED and evaluatedIDs derives
// ReportScoped's deletion authority from exactly that set: publishing it would
// tell the notifier that entries the tick never finished evaluating are resolved.
// No completion line either, since an interrupted pass did not complete. It must
// still persist: discarding an accepted mapping release re-downloads ~13 MB on
// the next boot, and the refresh-rejection streak must survive a restart.
func TestTickInterruptedDuringMatchingPublishesNothingAndPersists(t *testing.T) {
	logger, recorder := capture.New()
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	// The window carries an id nothing in the test library maps to, so the matcher
	// takes the AniList title fallback - the seam the cancellation lands in. The
	// reconcile's own entry is id-mapped and never reaches it.
	sea := &fakeSeaDex{
		entries:       seadexFrierenEntry(),
		windowEntries: []seadex.Entry{windowEntry(1003, 503)},
	}
	deps, store := tickDeps(logger, sea, nil, nil, 96)
	deps.Matcher = match.New(match.Config{AniList: &ctxCancellingAniList{cancel: cancel}, Logger: scoutTestLogger()})
	// An accepted mapping refresh on every load, so "did the interrupted tick
	// persist what it learned" is observable at all: with an unchanged-release loader
	// saveTick's own skip fires and the assertion could not tell a declined save
	// from a vacuous one.
	deps.Mapping = &refreshingMapping{}
	s := New(deps)

	if healthy := s.Cycle(ctx); !healthy {
		t.Fatal("reconcile healthy=false, want true")
	}
	s.notifier.Report([]compare.Finding{tickFinding(1003, 503)}, nil)
	summariesAfterSeed := recorder.CountExact("findings reported")
	savesAfterSeed := store.saves

	if healthy := s.Cycle(ctx); !healthy {
		t.Fatal("tick healthy=false, want true (a shutdown mid-matching is not an ingest fault)")
	}

	if n := recorder.CountExact("tick interrupted by shutdown before comparison"); n != 1 {
		t.Errorf("shutdown WARN count = %d, want 1", n)
	}
	if n := recorder.CountExact("tick complete"); n != 0 {
		t.Errorf("'tick complete' count = %d, want 0 (an interrupted tick did not complete)", n)
	}
	if n := recorder.CountExact("tick degraded"); n != 0 {
		t.Errorf("'tick degraded' count = %d, want 0 (an interrupted tick emits no completion line at all)", n)
	}
	if n := recorder.CountExact("findings reported") - summariesAfterSeed; n != 0 {
		t.Errorf("the interrupted tick emitted %d new 'findings reported' summaries, want 0: publishing a truncated match set would resolve rows for entries it never finished evaluating", n)
	}
	if store.saves != savesAfterSeed+1 {
		t.Errorf("saves = %d, want %d: a shutdown declines the completion line, never the persistence - the accepted mapping release and the rejection streak the mapping escalation reads must survive the restart",
			store.saves, savesAfterSeed+1)
	}
	// The one thing a tick must never write, on this exit as on every other.
	if items := store.st.Library.Items; len(items) != 1 || items[0].Title != "Frieren" {
		t.Errorf("library snapshot after the interrupted tick = %+v, want the reconcile's single Frieren item", items)
	}
}

// tickFinding builds a standing finding under alID whose dedupe key is unique
// per url id, for seeding the notifier's current set.
func tickFinding(alID, urlID int) compare.Finding {
	return compare.Finding{
		Status:           compare.StatusBetter,
		Kind:             "encode",
		Arr:              "sonarr",
		Title:            "Show " + strconv.Itoa(alID),
		AniListID:        alID,
		Tracker:          "Nyaa",
		CurrentGroup:     "erai-raws",
		RecommendedGroup: "SubsPlease",
		Resolution:       "1080p",
		ReleaseURL:       "https://nyaa.si/view/" + strconv.Itoa(urlID),
	}
}

// TestTickNeverWritesTheLibrarySnapshot pins saveTick's one prohibition. A tick
// performs no arr walk, so it HAS no library snapshot - writing one would
// overwrite the reconcile's with an empty or stale copy, and every later tick
// compares against exactly that cached snapshot. The failure would be
// invisible: the tick stays healthy and simply stops finding anything.
//
// What a tick legitimately learned - the refreshed mapping cache and the AniList
// memo - must still be persisted, or a restart pays for a cold rebuild.
func TestTickNeverWritesTheLibrarySnapshot(t *testing.T) {
	logger := scoutTestLogger()
	sea := &fakeSeaDex{
		entries:       seadexFrierenEntry(),
		windowEntries: []seadex.Entry{windowEntry(1001, 501)},
	}
	s, store := newTickScout(logger, sea, nil, nil, 96)

	if healthy := s.Cycle(t.Context()); !healthy {
		t.Fatal("reconcile healthy=false, want true")
	}
	if n := len(store.st.Library.Items); n != 1 {
		t.Errorf("library items after the reconcile = %d, want 1 (the walk's snapshot)", n)
	}
	savesAfterReconcile := store.saves

	if healthy := s.Cycle(t.Context()); !healthy {
		t.Fatal("tick healthy=false, want true")
	}

	if store.saves != savesAfterReconcile+1 {
		t.Errorf("saves = %d, want %d (a productive tick persists the mapping cache and memo)",
			store.saves, savesAfterReconcile+1)
	}
	items := store.st.Library.Items
	if len(items) != 1 || items[0].Title != "Frieren" {
		t.Errorf("library snapshot after the tick = %+v, want the reconcile's single Frieren item", items)
	}
	if len(store.st.Mapping.Records) != 1 {
		t.Errorf("persisted mapping records = %d, want the refreshed cache's 1", len(store.st.Mapping.Records))
	}
}

// TestTickUpstreamFailuresAreHealthyAndReportNothing pins both failure arms
// together: a tick that could not establish what changed CHANGES nothing, and says
// so. It re-states the finding set unchanged - an empty set would clear every
// standing alert, and silence would let those alerts expire out of their lookback
// and re-fire as a burst - and emits the degraded completion line the scan deadman
// counts. Neither failure is unhealthy: container health follows the library
// ingest. The two STATE wedge counters must not move, because they measure what
// the upstream contains, not whether it answered; the unreachability streak does.
func TestTickUpstreamFailuresAreHealthyAndReportNothing(t *testing.T) {
	boom := errors.New("upstream boom")
	tests := map[string]struct {
		sea      func() *fakeSeaDex
		wantWarn string
		wantPrbs int
		wantFtch int
	}{
		"the probe fails": {
			sea: func() *fakeSeaDex {
				return &fakeSeaDex{
					entries: seadexFrierenEntry(),
					countFn: func(context.Context, time.Time) (int, error) { return 0, boom },
				}
			},
			wantWarn: "change probe failed; skipping tick",
			wantPrbs: 1,
			wantFtch: 0,
		},
		"the window fetch fails": {
			sea: func() *fakeSeaDex {
				return &fakeSeaDex{
					entries:   seadexFrierenEntry(),
					windowErr: boom,
					countFn:   func(context.Context, time.Time) (int, error) { return 3, nil },
				}
			},
			wantWarn: "change window fetch failed; skipping tick",
			wantPrbs: 1,
			wantFtch: 1,
		},
	}
	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			logger, recorder := capture.New()
			notifier := notify.NewNotifier(logger, nil)
			notifier.Report([]compare.Finding{tickFinding(1002, 502)}, nil)
			sea := tc.sea()
			feed := &fakeFeed{}
			s, _ := newTickScout(logger, sea, feed, notifier, 96)

			if healthy := s.Cycle(t.Context()); !healthy {
				t.Fatal("reconcile healthy=false, want true")
			}
			// The reconcile reported with full authority; re-seed the standing
			// row so the tick's silence is observable.
			notifier.Report([]compare.Finding{tickFinding(1002, 502)}, nil)
			summariesBefore := recorder.CountExact("findings reported")

			if healthy := s.Cycle(t.Context()); !healthy {
				t.Fatal("tick healthy=false, want true (an upstream failure is degraded, not unhealthy)")
			}

			if !recorder.Contains(tc.wantWarn) {
				t.Errorf("warning %q not logged; messages: %v", tc.wantWarn, recorder.Messages())
			}
			if got := len(sea.countSince); got != tc.wantPrbs {
				t.Errorf("probes = %d, want %d", got, tc.wantPrbs)
			}
			if _, window := countWindowModes(sea); window != tc.wantFtch {
				t.Errorf("window fetches = %d, want %d", window, tc.wantFtch)
			}
			if got := recorder.CountExact("findings reported"); got != summariesBefore+1 {
				t.Errorf("report summary lines = %d, want the pre-tick %d plus the failed tick's re-statement; "+
					"silence lets every standing alert expire out of its lookback window", got, summariesBefore+1)
			}
			if total, _ := lastSummaryCounter(t, recorder, "total"); total != 1 {
				t.Errorf("finding set = %d rows, want the standing 1 left untouched", total)
			}
			if carried, _ := lastSummaryCounter(t, recorder, "carried"); carried != 1 {
				t.Errorf("carried = %d, want 1 (a re-statement compares nothing, so every row is carried)", carried)
			}
			if feed.quickCalls != 0 {
				t.Errorf("quick passes = %d, want 0 (nothing was fetched)", feed.quickCalls)
			}
			if s.oversizeRun != 0 {
				t.Errorf("wedge counter = oversize %d, want 0 (it measures upstream state, not reachability)",
					s.oversizeRun)
			}
			if s.unreachableRun != 1 {
				t.Errorf("unreachableRun = %d, want 1 (the fast path's own SeaDex-unreachable streak, which the reconcile-only SeadexFailures cannot see)",
					s.unreachableRun)
			}
			if n := recorder.CountExact("tick complete"); n != 0 {
				t.Errorf("'tick complete' count = %d, want 0 (the tick did not complete its work)", n)
			}
			if n := recorder.CountExact("tick degraded"); n != 1 {
				t.Errorf("'tick degraded' count = %d, want 1 (the deadman must see the loop is alive)", n)
			}
			assertContractAttrs(t, recorder, "tick degraded")
		})
	}
}

// TestTickWindowIsWiderThanTheInterval pins the window's own contract, which is
// what makes a missed tick recoverable at all: the tick asks for changeWindow of
// history, not one interval's worth. A window narrowed to the interval would
// lose every change that landed during a restart, a skipped iteration, or a
// clock nudge - silently, since each later tick would still look perfectly
// successful.
func TestTickWindowIsWiderThanTheInterval(t *testing.T) {
	logger := scoutTestLogger()
	sea := &fakeSeaDex{
		entries: seadexFrierenEntry(),
		countFn: func(context.Context, time.Time) (int, error) { return 0, nil },
	}
	s, _ := newTickScout(logger, sea, nil, nil, 96)
	if healthy := s.Cycle(t.Context()); !healthy {
		t.Fatal("reconcile healthy=false, want true")
	}

	before := time.Now()
	if healthy := s.Cycle(t.Context()); !healthy {
		t.Fatal("tick healthy=false, want true")
	}
	if len(sea.countSince) != 1 {
		t.Fatalf("probes = %d, want 1", len(sea.countSince))
	}
	age := before.Sub(sea.countSince[0])
	if age < changeWindow-time.Minute || age > changeWindow+time.Minute {
		t.Errorf("probe since = %v before now, want ~%v (changeWindow)", age, changeWindow)
	}
	if changeWindow <= s.pollInterval {
		t.Errorf("changeWindow %v is not wider than the poll interval %v; a missed tick would be unrecoverable",
			changeWindow, s.pollInterval)
	}
}

// TestEveryTickExitEmitsALineTheDeadmanCounts is the alerting contract, one table
// over every way a tick can end. SeadexScoutScanStalled fires when NO
// `(cycle|tick) (complete|degraded)` line appears within its window and its remedy
// is "restart the container", so every exit a healthy or merely-degraded tick can
// take must emit one. Two of these exits are measured-normal rather than faults:
// the upstream had 154 consecutive empty windows in 90 days. The same exits must
// re-state the finding set, or a quiet run longer than the rule's lookback resolves
// every standing finding and re-fires the whole set as new.
func TestEveryTickExitEmitsALineTheDeadmanCounts(t *testing.T) {
	boom := errors.New("upstream boom")
	// deadmanVocabulary is the log-message set alerts/logql.yaml's stall rule matches.
	deadmanVocabulary := []string{"tick complete", "tick degraded"}
	tests := map[string]struct {
		sea  func() *fakeSeaDex
		want string
	}{
		"an empty window completes": {
			sea: func() *fakeSeaDex {
				return &fakeSeaDex{
					entries: seadexFrierenEntry(),
					countFn: func(context.Context, time.Time) (int, error) { return 0, nil },
				}
			},
			want: "tick complete",
		},
		"a productive window completes": {
			sea: func() *fakeSeaDex {
				return &fakeSeaDex{
					entries:       seadexFrierenEntry(),
					windowEntries: []seadex.Entry{windowEntry(1001, 501)},
				}
			},
			want: "tick complete",
		},
		"a failed probe degrades": {
			sea: func() *fakeSeaDex {
				return &fakeSeaDex{
					entries: seadexFrierenEntry(),
					countFn: func(context.Context, time.Time) (int, error) { return 0, boom },
				}
			},
			want: "tick degraded",
		},
		"a failed window fetch degrades": {
			sea: func() *fakeSeaDex {
				return &fakeSeaDex{
					entries:   seadexFrierenEntry(),
					windowErr: boom,
					countFn:   func(context.Context, time.Time) (int, error) { return 3, nil },
				}
			},
			want: "tick degraded",
		},
		"an oversized window degrades": {
			sea: func() *fakeSeaDex {
				return &fakeSeaDex{
					entries: seadexFrierenEntry(),
					countFn: func(context.Context, time.Time) (int, error) {
						return seadexapi.MaxWindowEntries + 1, nil
					},
				}
			},
			want: "tick degraded",
		},
	}
	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			logger, recorder := capture.New()
			notifier := notify.NewNotifier(logger, nil)
			deps, _ := tickDeps(logger, tc.sea(), &fakeFeed{}, notifier, 96)
			s := New(deps)

			if healthy := s.Cycle(t.Context()); !healthy {
				t.Fatal("reconcile healthy=false, want true")
			}
			// Seed a standing row AFTER the reconcile so the tick's own
			// re-statement is the only thing that can keep it alive.
			notifier.Report([]compare.Finding{tickFinding(1002, 502)}, nil)
			summariesBefore := recorder.CountExact("findings reported")

			if healthy := s.Cycle(t.Context()); !healthy {
				t.Fatal("tick healthy=false, want true (no tick exit is unhealthy: health follows the arr walk)")
			}

			emitted := map[string]int{}
			for _, msg := range deadmanVocabulary {
				emitted[msg] = recorder.CountExact(msg)
			}
			if emitted[tc.want] != 1 {
				t.Errorf("%q count = %d, want 1; deadman lines seen = %v. A tick exit with no completion line "+
					"makes SeadexScoutScanStalled fire with a restart runbook for a loop that is running", tc.want, emitted[tc.want], emitted)
			}
			if got := recorder.CountExact("findings reported"); got != summariesBefore+1 {
				t.Errorf("report summary lines = %d, want %d (every tick exit must re-state the finding set, "+
					"or a quiet run resolves every standing alert)", got, summariesBefore+1)
			}
			if total, _ := lastSummaryCounter(t, recorder, "total"); total < 1 {
				t.Errorf("finding set after the tick = %d rows, want the standing row still present", total)
			}
		})
	}
}

// TestCycleRetriesReconcileUntilReadyThenGivesUp pins the readiness gate and its
// bounded retry. The in-memory finding set is empty until a reconcile fills it, so
// a tick publishing before then would emit its handful of window findings as the
// app's entire state and resolve every other standing condition: while no reconcile
// has succeeded the loop RETRIES the reconcile instead of ticking, and a tick that
// does run publishes nothing. The retry is bounded because a full catalogue fetch
// plus a full arr walk every 15 minutes against a community-run upstream is the
// traffic this design exists to remove.
func TestCycleRetriesReconcileUntilReadyThenGivesUp(t *testing.T) {
	logger, recorder := capture.New()
	// A SeaDex fetch failure gates the reconcile before it can report: healthy,
	// degraded, and no finding set established.
	sea := &fakeSeaDex{
		err:           errors.New("seadex boom"),
		entries:       seadexFrierenEntry(),
		windowEntries: []seadex.Entry{windowEntry(1001, 501)},
	}
	// An every wide enough that the retries are visibly OUT of cadence (only
	// iteration 0 is due), and narrow enough that the test can then walk to the
	// next scheduled reconcile.
	const every = reconcileRetryLatch + 4
	s, _ := newTickScout(logger, sea, &fakeFeed{}, nil, every)

	for i := 1; i <= reconcileRetryLatch; i++ {
		if healthy := s.Cycle(t.Context()); !healthy {
			t.Fatalf("iteration %d healthy=false, want true (a gated upstream is degraded, not unhealthy)", i)
		}
		if s.ready {
			t.Fatalf("ready=true after %d gated reconciles, want false (none of them reported a finding set)", i)
		}
		if full, _ := countWindowModes(sea); full != i {
			t.Errorf("after %d iterations full fetches = %d, want %d (a reconcile that established nothing must be retried, not deferred a day)", i, full, i)
		}
	}

	// The budget is spent: the loop stops retrying out of cadence and ticks
	// instead, and that tick publishes nothing.
	summariesBefore := recorder.CountExact("findings reported")
	if healthy := s.Cycle(t.Context()); !healthy {
		t.Fatal("post-budget iteration healthy=false, want true")
	}
	if full, _ := countWindowModes(sea); full != reconcileRetryLatch {
		t.Errorf("full fetches = %d, want %d (the retry must be bounded: an unbounded one runs a full pass every interval)", full, reconcileRetryLatch)
	}
	if _, window := countWindowModes(sea); window != 0 {
		t.Errorf("window fetches = %d, want 0 (a tick with no established finding set must not compare, let alone publish)", window)
	}
	if probes := len(sea.countSince); probes != 0 {
		t.Errorf("probes = %d, want 0 (with no restored tick condition to settle, a tick before the first reconcile reads nothing)", probes)
	}
	if got := recorder.CountExact("findings reported"); got != summariesBefore {
		t.Errorf("report summary lines = %d, want the pre-tick %d (publishing a window's findings as the whole state resolves everything else)", got, summariesBefore)
	}
	if n := recorder.CountExact("tick degraded"); n != 1 {
		t.Errorf("'tick degraded' count = %d, want 1 (the suppressed tick must still tell the deadman the loop is alive)", n)
	}
	if reasons := tickDegradedReasons(recorder); len(reasons) != 1 || reasons[0] != "awaiting-first-reconcile" {
		t.Errorf("tick degraded reasons = %v, want [awaiting-first-reconcile]", reasons)
	}

	// A reconcile that DOES report flips the gate. It arrives on the normal
	// cadence rather than immediately, which is the bound's whole point.
	sea.err = nil
	for range every {
		if s.ready {
			break
		}
		if healthy := s.Cycle(t.Context()); !healthy {
			t.Fatal("recovering iteration healthy=false, want true")
		}
	}
	if !s.ready {
		t.Fatalf("ready=false after %d further iterations, want true (the scheduled reconcile must still run and open the gate)", every)
	}
}

// TestCycleReadyGateOpensOnlyOnAReconcileThatReported pins which reconcile exit
// counts as readiness: only the one that reached the compare and reported a
// whole-catalogue finding set. A gated exit returns healthy and leaves the set
// empty, so treating it as ready is exactly the false all-clear the gate exists
// to prevent.
func TestCycleReadyGateOpensOnlyOnAReconcileThatReported(t *testing.T) {
	logger := scoutTestLogger()
	sea := &fakeSeaDex{entries: seadexFrierenEntry(), windowEntries: []seadex.Entry{windowEntry(1001, 501)}}
	s, _ := newTickScout(logger, sea, nil, nil, 96)
	if s.ready {
		t.Fatal("ready=true before any cycle ran, want false")
	}
	if healthy := s.Cycle(t.Context()); !healthy {
		t.Fatal("reconcile healthy=false, want true")
	}
	if !s.ready {
		t.Error("ready=false after a completed reconcile, want true (its Report established the whole-catalogue set)")
	}
	if s.reconcileRetries != 0 {
		t.Errorf("reconcileRetries = %d, want 0 (a reconcile that reported spends no retry budget)", s.reconcileRetries)
	}
}

// tickDegradedReasons reports the reason attribute of every "tick degraded"
// line, the tick-side twin of degradedReasons.
func tickDegradedReasons(recorder *capture.Recorder) []string {
	var reasons []string
	for _, rec := range recorder.Records() {
		if rec.Message != "tick degraded" {
			continue
		}
		rec.Attrs(func(a slog.Attr) bool {
			if a.Key == "reason" {
				reasons = append(reasons, a.Value.String())
			}
			return true
		})
	}
	return reasons
}

// TestReconcileCompleteIsEmittedByADegradedReconcile pins the backstop deadman's
// question: did the full pass RUN, not was it clean. A partial arr walk closes the
// cycle as degraded having still fetched the whole catalogue and rebuilt the whole
// feed and search index, so every gap the 48h window cannot see was covered.
// Emitting the marker only on the clean path would page
// SeadexScoutReconcileStalled after three degraded days for a backstop that ran.
func TestReconcileCompleteIsEmittedByADegradedReconcile(t *testing.T) {
	logger, recorder := capture.New()
	sonarr := &flakySonarr{
		series: []sonarr.Series{
			{ID: 7, Title: "Frieren", IDs: sonarr.ExternalIDs{TVDB: 123}, Year: 2023},
			{ID: 8, Title: "Second Show", IDs: sonarr.ExternalIDs{TVDB: 124}, Year: 2024},
		},
		files: map[int][]sonarr.EpisodeFile{
			7: {{Season: 1, ReleaseGroup: "Erai-raws"}},
			8: {{Season: 1, ReleaseGroup: "Erai-raws"}},
		},
		failEpisodes: map[int]bool{8: true},
	}
	s := New(&Deps{
		Logger:   logger,
		Store:    &fakeStore{st: state.State{Mapping: twoRecordMappingCache()}},
		Library:  arrwalk.NewWalker(&arrwalk.Config{Sonarr: onePass{sonarr}, Logger: scoutTestLogger()}),
		Mapping:  fakeMapping{},
		SeaDex:   &fakeSeaDex{entries: seadexFrierenEntry()},
		Matcher:  match.New(match.Config{AniList: notFoundAniList{}, Logger: scoutTestLogger()}),
		Comparer: compare.New(compare.Config{}),
		Notifier: notify.NewNotifier(scoutTestLogger(), nil),
	})

	if healthy := s.Cycle(t.Context()); !healthy {
		t.Fatal("partial-walk reconcile healthy=false, want true (a partial walk is degraded, not unhealthy)")
	}
	if reasons := degradedReasons(recorder); len(reasons) != 1 || reasons[0] != "partial-walk" {
		t.Fatalf("degraded reasons = %v, want [partial-walk] (this test needs a DEGRADED completed reconcile)", reasons)
	}
	if n := recorder.CountExact("cycle complete"); n != 0 {
		t.Errorf("'cycle complete' count = %d, want 0 (the cycle was degraded)", n)
	}
	if n := recorder.CountExact("reconcile complete"); n != 1 {
		t.Errorf("'reconcile complete' count = %d, want 1; the backstop ran end to end, and withholding the marker "+
			"makes SeadexScoutReconcileStalled fire for a reconcile that never stopped", n)
	}
}

// TestReconcilePrunesTheMemoAndTickDoesNot pins which pass may garbage-collect the
// AniList memo. Pruning keeps an expired entry only while SeaDex still lists its
// AniList id, so the judgement is sound only against a WHOLE catalogue: a tick sees
// a 48-hour window and would delete nearly every expired entry, including the
// positives the Torznab feed's stale-title tier reads, downgrading those items' RSS
// titles and sending a movie to Sonarr instead of Radarr. It also guards the failure
// an explicit call introduces: a caller forgetting to ask for it.
func TestReconcilePrunesTheMemoAndTickDoesNot(t *testing.T) {
	logger := scoutTestLogger()
	sea := &fakeSeaDex{
		entries:       seadexFrierenEntry(),
		windowEntries: []seadex.Entry{windowEntry(1001, 501)},
	}
	deps, store := tickDeps(logger, sea, nil, nil, 96)
	// An expired entry for an id NEITHER the catalogue nor the window carries:
	// dead cache data, and the reconcile must collect it.
	const deadID = 424242
	store.st.Memo = match.Memo{Entries: map[int]match.MemoEntry{
		deadID: {NotFound: true, Expiry: time.Now().Add(-time.Hour)},
	}}
	s := New(deps)

	if healthy := s.Cycle(t.Context()); !healthy {
		t.Fatal("reconcile healthy=false, want true")
	}
	if _, kept := store.st.Memo.Entries[deadID]; kept {
		t.Error("the reconcile left a dead memo entry behind; nothing else collects it, so it would persist forever")
	}

	// Re-seed and run a TICK: its window cannot speak for the catalogue, so the
	// same entry must survive even though it is expired and unlisted.
	store.st.Memo = match.Memo{Entries: map[int]match.MemoEntry{
		deadID: {NotFound: true, Expiry: time.Now().Add(-time.Hour)},
	}}
	if healthy := s.Cycle(t.Context()); !healthy {
		t.Fatal("tick healthy=false, want true")
	}
	if _, kept := store.st.Memo.Entries[deadID]; !kept {
		t.Error("a tick pruned the memo; a 48-hour window has no standing to decide an id it never fetched is no longer curated")
	}
}

// TestReconcileAnnouncesItselfBeforeDoingWork pins the one line the scan deadman
// needs that is not a completion line: every other one is emitted when a pass
// FINISHES, so between a container start and the first finished pass an absence
// rule has nothing to match and reads that as a wedged loop, while a cold full pass
// takes ~25 minutes and historically up to 2h. It must be emitted BEFORE the walk
// and by a gated pass too, since a pass that announces itself and then never
// completes is exactly the wedge the rule should catch.
func TestReconcileAnnouncesItselfBeforeDoingWork(t *testing.T) {
	for name, tc := range map[string]struct {
		sea *fakeSeaDex
	}{
		"a clean reconcile":           {&fakeSeaDex{entries: seadexFrierenEntry()}},
		"a reconcile gated upstream":  {&fakeSeaDex{err: errors.New("seadex down"), entries: seadexFrierenEntry()}},
		"a reconcile with no entries": {&fakeSeaDex{}},
	} {
		t.Run(name, func(t *testing.T) {
			logger, recorder := capture.New()
			s, _ := newTickScout(logger, tc.sea, nil, nil, 96)

			if healthy := s.Cycle(t.Context()); !healthy {
				t.Fatal("reconcile healthy=false, want true (an upstream gate is degraded, not unhealthy)")
			}
			if n := recorder.CountExact("reconcile started"); n != 1 {
				t.Errorf("'reconcile started' count = %d, want 1 whatever the outcome; without it the deadman "+
					"pages 15 minutes into every restart", n)
			}
			// Ordering: the announcement has to precede whatever the pass logs
			// about its own outcome, or it cannot cover a slow pass.
			msgs := recorder.Messages()
			first := -1
			for i, m := range msgs {
				if m == "reconcile started" {
					first = i
					break
				}
			}
			if first != 0 {
				t.Errorf("'reconcile started' was log line %d of %v, want the first thing the pass says", first, msgs)
			}
		})
	}
}

// rejectingAfterFirstMapping loads successfully once - the startup reconcile
// that establishes the library snapshot and the finding set - and then refuses
// every later refresh with a plain error, no index, and an incremented rejection
// streak, which is what the acceptance guard does once the persisted cache stops
// being usable. unreachableMapLoader cannot drive this: it fails from the first
// call, so no reconcile ever opens the ready gate and the loop never reaches a
// tick.
type rejectingAfterFirstMapping struct{ calls int }

func (m *rejectingAfterFirstMapping) Load(_ context.Context, prev *mapping.Cache) (mapping.Cache, *mapping.Index, error) {
	m.calls++
	if m.calls == 1 {
		return *prev, mapping.NewIndex(mapping.Source{Records: prev.Records}), nil
	}
	c := *prev
	c.RejectedRefreshes = prev.RejectedRefreshes + 1
	return c, nil, errors.New("mapping refresh refused: indexes to no usable records")
}

// TestTickWithAnUnusableMapSkipsComparisonAndKeepsEveryRow pins three contracts
// that are all silent when they break. With no usable mapping index nothing can be
// matched, so comparing anyway would hand ReportScoped an empty finding set with
// authority over every entry the window carried and resolve conditions still true.
// The scan deadman needs the degraded completion line with
// reason=mapping-unusable, because a silent iteration is indistinguishable from a
// wedged loop. And the refresh-rejection streak the mapping escalation reads must
// still be persisted, or a restart resets it.
func TestTickWithAnUnusableMapSkipsComparisonAndKeepsEveryRow(t *testing.T) {
	logger, recorder := capture.New()
	sea := &fakeSeaDex{
		entries:       seadexFrierenEntry(),
		windowEntries: seadexFrierenEntry(),
	}
	deps, store := tickDeps(logger, sea, nil, nil, 96)
	deps.Mapping = &rejectingAfterFirstMapping{}
	s := New(deps)

	if healthy := s.Cycle(t.Context()); !healthy {
		t.Fatal("reconcile healthy=false, want true")
	}
	// Seed a standing row AFTER the reconcile's full-authority pass, so only the
	// tick under test could delete it.
	s.notifier.Report([]compare.Finding{tickFinding(154587, 501)}, nil)
	savesAfterSeed := store.saves

	if healthy := s.Cycle(t.Context()); !healthy {
		t.Fatal("tick healthy=false, want true (a restart cannot fix a mapping outage)")
	}

	if reasons := tickDegradedReasons(recorder); len(reasons) != 1 || reasons[0] != "mapping-unusable" {
		t.Errorf("tick degraded reasons = %v, want [mapping-unusable] (the scan deadman counts this line)", reasons)
	}
	if n := recorder.CountExact("mapping unusable; skipping tick comparison"); n != 1 {
		t.Errorf("'mapping unusable; skipping tick comparison' emitted %d times, want 1", n)
	}
	total, seen := lastSummaryCounter(t, recorder, "total")
	if !seen {
		t.Fatal("the gated tick emitted no 'findings reported' summary line")
	}
	if total != 1 {
		t.Errorf("finding set after the gated tick = %d rows, want the seeded 1 re-stated unchanged (an unmatched window must not resolve a standing row)", total)
	}
	if store.saves != savesAfterSeed+1 {
		t.Errorf("saves = %d, want %d: a gated tick must still persist the refresh-rejection streak the mapping escalation reads", store.saves, savesAfterSeed+1)
	}
	if got := store.st.Mapping.RejectedRefreshes; got != 1 {
		t.Errorf("persisted RejectedRefreshes = %d, want 1", got)
	}
}

// TestAQuietTickWithAnUnusableMapReStatesTheFindingsOnce: a tick whose probe
// says nothing changed, over a held catalogue, with no usable mapping index,
// re-states the finding set once, at its degraded exit, and logs the degraded
// line; a re-statement before the mapping load would emit the set twice.
func TestAQuietTickWithAnUnusableMapReStatesTheFindingsOnce(t *testing.T) {
	logger, recorder := capture.New()
	sea := &fakeSeaDex{
		entries: seadexFrierenEntry(),
		countFn: func(context.Context, time.Time) (int, error) { return 0, nil },
	}
	feed := &fakeFeed{}
	deps, _ := tickDeps(logger, sea, feed, nil, 96)
	deps.Mapping = &rejectingAfterFirstMapping{}
	s := New(deps)
	if healthy := s.Cycle(t.Context()); !healthy {
		t.Fatal("reconcile healthy=false, want true")
	}
	before := recorder.CountExact("findings reported")
	if healthy := s.Cycle(t.Context()); !healthy {
		t.Fatal("tick healthy=false, want true")
	}
	if reasons := tickDegradedReasons(recorder); len(reasons) != 1 || reasons[0] != "mapping-unusable" {
		t.Fatalf("tick degraded reasons = %v, want [mapping-unusable] (the fixture's premise)", reasons)
	}
	if n := recorder.CountExact("findings reported") - before; n != 1 {
		t.Errorf("'findings reported' lines from the quiet tick = %d, want 1", n)
	}
	if feed.quickCalls != 0 {
		t.Errorf("quick passes = %d, want 0 with no usable mapping", feed.quickCalls)
	}
}

// unchangedReleaseMapping is a mapping loader that behaves like the REAL one on an
// unchanged release: same records, same tag, fresh FetchedAt (mapping.go's
// reuseCachedRecords does exactly this). The default fake returns prev untouched,
// which is not what production looks like on the ticks that find the release
// unchanged - and a test built on it cannot see a comparison that wrongly
// includes the timestamp.
type unchangedReleaseMapping struct{}

func (unchangedReleaseMapping) Load(_ context.Context, prev *mapping.Cache) (mapping.Cache, *mapping.Index, error) {
	c := *prev
	c.FetchedAt = time.Now()
	return c, mapping.NewIndex(mapping.Source{Records: prev.Records}), nil
}

// refreshingMapping is a mapping loader that reports a NEW release tag on
// every call, i.e. an accepted mapping refresh rather than an unchanged one.
// It is the real trigger for the write the skip below must not suppress.
type refreshingMapping struct{ calls int }

func (r *refreshingMapping) Load(_ context.Context, prev *mapping.Cache) (mapping.Cache, *mapping.Index, error) {
	r.calls++
	c := *prev
	c.Tag = "v2026.10." + strconv.Itoa(10+r.calls)
	return c, mapping.NewIndex(mapping.Source{Records: prev.Records}), nil
}

// TestProductiveTickSkipsTheStateWriteWhenNothingChanged pins the write skip.
// state.json is a single ~2.5 MB document dominated by the library snapshot, so
// persisting a tick's few KB of memo and mapping state rewrites all of it: ~92
// productive ticks a day is ~230 MB/day for a tick that renewed no AniList entry
// and found the mapping's release unchanged. The trap is that almost every tick
// DOES find it unchanged and the loader returns the cached map with a fresh
// FetchedAt, so the comparison
// excludes that timestamp deliberately or the skip would never fire.
func TestProductiveTickSkipsTheStateWriteWhenNothingChanged(t *testing.T) {
	for name, tc := range map[string]struct {
		mapping   MappingSource
		wantSaves bool
	}{
		// The default fake hands back the cached records unchanged, which is what
		// an unchanged release looks like to the scout, and the window entry needs no AniList
		// lookup - so this tick fetches, runs the quick pass and reports while learning
		// nothing persistable.
		"an unchanged release and no renewal writes nothing": {unchangedReleaseMapping{}, false},
		"an accepted mapping refresh still writes":           {&refreshingMapping{}, true},
	} {
		t.Run(name, func(t *testing.T) {
			// The window carries the MAPPED Frieren entry, so it matches by id
			// and needs no AniList lookup. An unmapped id would take the title
			// fallback and memoize its not-found answer, which is a real thing
			// learned and must be persisted - so it would not exercise the skip.
			sea := &fakeSeaDex{
				entries:       seadexFrierenEntry(),
				windowEntries: seadexFrierenEntry(),
			}
			deps, store := tickDeps(scoutTestLogger(), sea, nil, nil, 96)
			deps.Mapping = tc.mapping
			s := New(deps)

			if healthy := s.Cycle(t.Context()); !healthy {
				t.Fatal("reconcile healthy=false, want true")
			}
			// The reconcile's own save has happened; from here the tick is on its own.
			savesAfterReconcile := store.saves

			if healthy := s.Cycle(t.Context()); !healthy {
				t.Fatal("tick healthy=false, want true")
			}
			if _, window := countWindowModes(sea); window != 1 {
				t.Errorf("window fetches = %d, want 1 (the tick must have done its work)", window)
			}

			wrote := store.saves > savesAfterReconcile
			if wrote != tc.wantSaves {
				if tc.wantSaves {
					t.Errorf("saves = %d, want more than %d: a tick that learned something must persist it",
						store.saves, savesAfterReconcile)
				} else {
					t.Errorf("saves = %d, want the reconcile's %d: a tick that renewed nothing and got an "+
						"unchanged mapping must not rewrite the whole state document", store.saves, savesAfterReconcile)
				}
			}
		})
	}
}

// TestMappingWorthPersisting pins the tick's write skip: a changed release
// tag, a changed record count or a moved rejection streak is worth a write
// (otherwise a tick that accepted a new release re-downloads it every cycle
// until the reconcile), while a bumped FetchedAt alone is the unchanged-release
// case and is not.
func TestMappingWorthPersisting(t *testing.T) {
	base := func() mapping.Cache {
		return mapping.Cache{
			FetchedAt: time.Date(2026, 9, 1, 0, 0, 0, 0, time.UTC),
			Tag:       "v2026.10.16",
			Records:   []mapping.Record{{AniListID: 1, TvdbID: 100}},
			Mappings:  map[int]mapping.Mapping{7: {Specials: []int{2}, SpecialsTvdb: 100, SpecialsEpisodes: 1}},
		}
	}
	tests := []struct {
		name   string
		mutate func(c *mapping.Cache)
		want   bool
	}{
		{name: "unchanged", mutate: func(*mapping.Cache) {}, want: false},
		{name: "only_fetched_at_moved", mutate: func(c *mapping.Cache) { c.FetchedAt = time.Now() }, want: false},
		{name: "tag_changed", mutate: func(c *mapping.Cache) { c.Tag = "v2026.10.17" }, want: true},
		{name: "record_count_changed", mutate: func(c *mapping.Cache) { c.Records = append(c.Records, mapping.Record{AniListID: 2}) }, want: true},
		{name: "rejection_streak_moved", mutate: func(c *mapping.Cache) { c.RejectedRefreshes = 1 }, want: true},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			prev, next := base(), base()
			tc.mutate(&next)
			if got := mappingWorthPersisting(&prev, &next); got != tc.want {
				t.Errorf("mappingWorthPersisting(%s) = %v, want %v", tc.name, got, tc.want)
			}
		})
	}
}
