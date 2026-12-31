package scout

import (
	"cmp"
	"context"
	"fmt"
	"slices"
	"testing"
	"testing/synctest"
	"time"

	"github.com/cplieger/arrapi/v4/radarr"
	"github.com/cplieger/arrapi/v4/sonarr"
	"github.com/cplieger/go/core/slogx/capture"
	"github.com/cplieger/go/scheduler/v3/trigger"
	"github.com/cplieger/seadex-scout/internal/anilist"
	"github.com/cplieger/seadex-scout/internal/arrwalk"
	"github.com/cplieger/seadex-scout/internal/indexer"
	"github.com/cplieger/seadex-scout/internal/mapping"
	"github.com/cplieger/seadex-scout/internal/match"
	"github.com/cplieger/seadex-scout/internal/passes"
	"github.com/cplieger/seadex-scout/internal/seadex"
	"github.com/cplieger/seadex-scout/internal/seadexapi"
	"github.com/cplieger/seadex-scout/internal/settings"
	"github.com/cplieger/seadex-scout/internal/store"
)

// work is how long each fake upstream, the store and the feed take to
// answer inside a phase fixture's bubble, so every phase of a pass takes
// time on the bubble's clock.
const work = time.Second

// timedStore is a StateStore whose loads and saves take work; failSave
// makes a save fail with it after that time.
type timedStore struct {
	StateStore
	failSave error
}

func (s *timedStore) Load(ctx context.Context) (State, error) {
	time.Sleep(work)
	return s.StateStore.Load(ctx)
}

func (s *timedStore) LoadBare(ctx context.Context) (State, error) {
	time.Sleep(work)
	return s.StateStore.LoadBare(ctx)
}

func (s *timedStore) Save(ctx context.Context, st *State) error {
	time.Sleep(work)
	if s.failSave != nil {
		return s.failSave
	}
	return s.StateStore.Save(ctx, st)
}

type timedSonarr struct{ *verifyArr }

func (a timedSonarr) Pin(ctx context.Context) (arrwalk.SonarrPass, error) {
	time.Sleep(work)
	return a.verifyArr.Pin(ctx)
}

// stall is a fake upstream's read that never answers: with *reached set it
// closes it, clears it so the next read answers, and reports true once the
// pass's context ends.
func stall(ctx context.Context, reached *chan struct{}) bool {
	ch := *reached
	if ch == nil {
		return false
	}
	*reached = nil
	close(ch)
	<-ctx.Done()
	return true
}

// timedRadarr lists its movies after work; with reached set it stalls.
type timedRadarr struct {
	fakeRadarr
	reached chan struct{}
}

func (r *timedRadarr) Movies(ctx context.Context) ([]radarr.Movie, error) {
	if stall(ctx, &r.reached) {
		return nil, ctx.Err()
	}
	time.Sleep(work)
	return r.fakeRadarr.Movies(ctx)
}

// timedMapping loads the mapping after work; with reached set it stalls.
type timedMapping struct {
	fakeMapping
	reached chan struct{}
}

func (m *timedMapping) Load(ctx context.Context, prev *mapping.Cache, overrides []mapping.Record) (mapping.Cache, *mapping.Index, error) {
	if stall(ctx, &m.reached) {
		return *prev, nil, ctx.Err()
	}
	time.Sleep(work)
	return m.fakeMapping.Load(ctx, prev, overrides)
}

// timedSeaDex answers after work; with catalogueReached set a full
// catalogue fetch stalls.
type timedSeaDex struct {
	*fakeSeaDex
	catalogueReached chan struct{}
}

func (s *timedSeaDex) FetchEntries(ctx context.Context, opts seadexapi.Options) ([]seadex.Entry, error) {
	if opts.Mode == seadexapi.FetchFull && stall(ctx, &s.catalogueReached) {
		return nil, ctx.Err()
	}
	time.Sleep(work)
	return s.fakeSeaDex.FetchEntries(ctx, opts)
}

func (s *timedSeaDex) CountWindow(ctx context.Context, since time.Time) (int, error) {
	time.Sleep(work)
	return s.fakeSeaDex.CountWindow(ctx, since)
}

type timedAniList struct{ notFoundAniList }

func (a timedAniList) Fetch(ctx context.Context, id int) (anilist.Media, error) {
	time.Sleep(work)
	return a.notFoundAniList.Fetch(ctx, id)
}

func (a timedAniList) FetchMany(ctx context.Context, ids []int) (anilist.BatchResult, error) {
	time.Sleep(work)
	return a.notFoundAniList.FetchMany(ctx, ids)
}

type timedFeed struct{ FeedWriter }

func (f timedFeed) Catalogue(ctx context.Context, entries []seadex.Entry, info indexer.FeedInfo) (*indexer.Publication, error) {
	time.Sleep(work)
	return f.FeedWriter.Catalogue(ctx, entries, info)
}

func (f timedFeed) Rebuild(ctx context.Context, entries []seadex.Entry, info indexer.FeedInfo) (*indexer.Publication, error) {
	time.Sleep(work)
	return f.FeedWriter.Rebuild(ctx, entries, info)
}

// phaseFixture is a scout whose every upstream takes time, with Sonarr,
// Radarr and the feed configured, run through an executor over its store.
type phaseFixture struct {
	st      *StoreState
	store   *timedStore
	radarr  *timedRadarr
	mapping *timedMapping
	sd      *timedSeaDex
	ex      *passes.Executor
}

func newPhaseFixture(t *testing.T) *phaseFixture {
	t.Helper()
	st := newStoreState(t)
	if err := st.Save(t.Context(), asLoaded(t, st, &State{Mapping: frierenMappingCache()})); err != nil {
		t.Fatal(err)
	}
	logger := scoutTestLogger()
	arr := &verifyArr{
		series:   []sonarr.Series{{ID: 7, Title: "Frieren", IDs: sonarr.ExternalIDs{TVDB: 123}, Year: 2023}},
		files:    map[int][]sonarr.EpisodeFile{7: {{ID: 70, Season: 1, ReleaseGroup: "Erai-raws", Size: 100}}},
		episodes: map[int][]sonarr.Episode{7: {{ID: 700, Season: 1, Number: 1, HasFile: true, FileID: 70, TVDBID: 9001}}},
	}
	f := &phaseFixture{
		st: st, store: &timedStore{StateStore: st}, sd: &timedSeaDex{fakeSeaDex: &fakeSeaDex{entries: seadexFrierenEntry()}},
		radarr: &timedRadarr{movies: []radarr.Movie{{ID: 9, Title: "Film"}}}, mapping: &timedMapping{},
	}
	// An entry the mapping does not hold sends the matcher to AniList, so
	// matching takes time too; the window's is another, which the full
	// check's memo does not answer.
	f.sd.entries = append(f.sd.entries, seadex.Entry{AniListID: 900001})
	f.sd.windowEntries = append(seadexFrierenEntry(), seadex.Entry{AniListID: 900002})
	saveIndexer(t, st, settings.Indexer{NyaaTorznabURL: settings.TorznabAddress(feedOn().NyaaTorznabURL)})
	feed := indexer.NewFeedWriter(&indexer.FeedWriterConfig{
		Store: st.db, Tables: &indexer.Tables{}, Feed: &indexer.Feed{}, Live: feedOn,
	}, logger, nil)
	sc := newScout(&Deps{
		Logger:         logger,
		Store:          f.store,
		Library:        arrwalk.NewWalker(&arrwalk.Config{Sonarr: timedSonarr{arr}, Radarr: f.radarr, Logger: logger}),
		ConnectionsTag: storedConnections(t, st), FiltersTag: storedFilters(t, st),
		Mapping: f.mapping,
		SeaDex:  f.sd,
		Matcher: match.New(match.Config{AniList: timedAniList{}, Logger: logger}),
		Feed:    timedFeed{feed},
	})
	f.ex = passes.NewExecutor(func(ctx context.Context, req passes.Request) passes.Outcome {
		rep := sc.Run(ctx, req)
		return passes.Outcome{OK: !rep.Failed, Reason: cmp.Or(rep.Reason, rep.Degraded)}
	}, st.db, st.t.Runs)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		defer close(done)
		f.ex.Run(ctx)
	}()
	t.Cleanup(func() {
		cancel()
		f.ex.Close()
		<-done
	})
	return f
}

// pass runs one pass of kind and returns its result and run row.
func (f *phaseFixture) pass(t *testing.T, kind passes.Kind) (trigger.Result, passes.Record) {
	t.Helper()
	tk, err := f.ex.Submit(passes.Request{Kind: kind, Source: passes.SourceUI})
	if err != nil {
		t.Fatal(err)
	}
	var out trigger.Result
	select {
	case out = <-tk.Result():
	case <-time.After(time.Hour):
		t.Fatal("the pass has no result after an hour")
	}
	return out, lastRun(t, f.st)
}

// cancelled submits a pass of kind, cancels it once reached closes and
// work has passed, and returns its run row.
func (f *phaseFixture) cancelled(t *testing.T, kind passes.Kind, reached chan struct{}) passes.Record {
	t.Helper()
	tk, err := f.ex.Submit(passes.Request{Kind: kind, Source: passes.SourceUI})
	if err != nil {
		t.Fatal(err)
	}
	<-reached
	time.Sleep(work)
	if stopping, err := f.ex.Cancel(t.Context(), f.ex.Work().Running.ID); err != nil || !stopping {
		t.Fatalf("Cancel = (%t, %v), want stopping", stopping, err)
	}
	<-tk.Result()
	return lastRun(t, f.st)
}

// wantCancelledAt fails t unless rec ended cancelled at phase and step,
// with timed phases want and none after them.
func wantCancelledAt(t *testing.T, rec *passes.Record, phase passes.Phase, step passes.Step, want []passes.Phase) {
	t.Helper()
	if rec.Result != passes.ResultCancelled || rec.Phase != phase || rec.Step != step {
		t.Errorf("run = %s at %s %v, want cancelled %s, step %v", rec.Result, rec.Phase, rec.Step, phase, step)
	}
	if got := phasesOf(rec); !slices.Equal(got, want) {
		t.Errorf("phases = %v, want %v and no later one", got, want)
	}
	wantTimed(t, rec)
}

// phasesOf is rec's timed phases in their order.
func phasesOf(rec *passes.Record) []passes.Phase {
	var out []passes.Phase
	for _, d := range rec.PhaseDurations() {
		out = append(out, d.Phase)
	}
	return out
}

// wantTimed fails t unless every phase of rec took time and together they
// span the run from its start to its finish.
func wantTimed(t *testing.T, rec *passes.Record) {
	t.Helper()
	var sum time.Duration
	for _, d := range rec.PhaseDurations() {
		if d.Duration <= 0 {
			t.Errorf("phase %s took %v, want a positive duration", d.Phase, d.Duration)
		}
		sum += d.Duration
	}
	if span := rec.At.Sub(rec.Started); sum != span {
		t.Errorf("the phases sum to %v, want the run's %v from start to finish", sum, span)
	}
}

// The phases of a full and of a quick check, in the order they pass them.
var (
	fullPhases = []passes.Phase{
		"started", "walking_sonarr", "walking_radarr", "checking_mapping", "fetching_catalogue",
		"building_feed", "matching", "publishing",
	}
	quickPhases = []passes.Phase{
		"probing", "checking_mapping", "fetching_window", "advancing_feed", "matching", "publishing",
	}
)

func TestPassPhases(t *testing.T) {
	t.Run("a full check records every phase in order", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			capture.Default(t)
			f := newPhaseFixture(t)
			out, rec := f.pass(t, passes.KindFull)
			if !out.OK || rec.Result != passes.ResultOK {
				t.Fatalf("full check = %+v, run %s %v, want ok", out, rec.Result, rec.Reasons)
			}
			if got := phasesOf(&rec); !slices.Equal(got, fullPhases) {
				t.Errorf("phases = %v, want the full check's %v", got, fullPhases)
			}
			wantTimed(t, &rec)
			if rec.Phase != passes.PhasePublishing || rec.Step != (passes.Step{N: 8, Of: 8}) {
				t.Errorf("finished at %s %v, want publishing, step 8 of 8", rec.Phase, rec.Step)
			}
		})
	})

	t.Run("a quick check records every phase in order", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			capture.Default(t)
			f := newPhaseFixture(t)
			if out, rec := f.pass(t, passes.KindFull); !out.OK {
				t.Fatalf("the first full check = %+v (%s), want ok", out, rec.Result)
			}
			out, rec := f.pass(t, passes.KindQuick)
			if !out.OK || rec.Result != passes.ResultOK {
				t.Fatalf("quick check = %+v, run %s %v, want ok", out, rec.Result, rec.Reasons)
			}
			if got := phasesOf(&rec); !slices.Equal(got, quickPhases) {
				t.Errorf("phases = %v, want the quick check's %v", got, quickPhases)
			}
			for _, d := range rec.PhaseDurations() {
				if d.Duration <= 0 {
					t.Errorf("phase %s took %v, want a positive duration", d.Phase, d.Duration)
				}
			}
		})
	})

	t.Run("a quick check that runs a full check in its place follows the full check", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			capture.Default(t)
			f := newPhaseFixture(t)
			_, rec := f.pass(t, passes.KindQuick)
			if got := phasesOf(&rec); !slices.Equal(got, fullPhases) || rec.Step.Of != 8 {
				t.Errorf("phases = %v at %v, want the full check's %v of 8", got, rec.Step, fullPhases)
			}
		})
	})

	walked := []passes.Phase{passes.PhaseStarted, passes.PhaseWalkingSonarr, passes.PhaseWalkingRadarr}

	t.Run("a full check cancelled during its walk records the phase it reached and no later one", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			capture.Default(t)
			f := newPhaseFixture(t)
			f.radarr.reached = make(chan struct{})
			rec := f.cancelled(t, passes.KindFull, f.radarr.reached)
			wantCancelledAt(t, &rec, passes.PhaseWalkingRadarr, passes.Step{N: 3, Of: 8}, walked)
		})
	})

	t.Run("a full check cancelled during its mapping load ends at checking_mapping", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			capture.Default(t)
			f := newPhaseFixture(t)
			f.mapping.reached = make(chan struct{})
			rec := f.cancelled(t, passes.KindFull, f.mapping.reached)
			wantCancelledAt(t, &rec, passes.PhaseCheckingMapping, passes.Step{N: 4, Of: 8},
				append(slices.Clone(walked), passes.PhaseCheckingMapping))
		})
	})

	t.Run("a full check cancelled during its catalogue fetch ends at fetching_catalogue", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			capture.Default(t)
			f := newPhaseFixture(t)
			f.sd.catalogueReached = make(chan struct{})
			rec := f.cancelled(t, passes.KindFull, f.sd.catalogueReached)
			wantCancelledAt(t, &rec, passes.PhaseFetchingCatalogue, passes.Step{N: 5, Of: 8},
				append(slices.Clone(walked), passes.PhaseCheckingMapping, passes.PhaseFetchingCatalogue))
		})
	})

	t.Run("a quick check cancelled during its mapping load ends at checking_mapping", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			capture.Default(t)
			f := newPhaseFixture(t)
			if out, rec := f.pass(t, passes.KindFull); !out.OK {
				t.Fatalf("the first full check = %+v (%s), want ok", out, rec.Result)
			}
			f.mapping.reached = make(chan struct{})
			rec := f.cancelled(t, passes.KindQuick, f.mapping.reached)
			wantCancelledAt(t, &rec, passes.PhaseCheckingMapping, passes.Step{N: 2, Of: 6},
				[]passes.Phase{passes.PhaseProbing, passes.PhaseCheckingMapping})
		})
	})

	t.Run("a failed full check records the phases it reached", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			capture.Default(t)
			f := newPhaseFixture(t)
			f.store.failSave = fmt.Errorf("publish: %w", store.ErrDamaged)
			out, rec := f.pass(t, passes.KindFull)
			if out.OK || rec.Result != passes.ResultFailed {
				t.Fatalf("full check = %+v, run %s, want failed", out, rec.Result)
			}
			if !slices.Equal(rec.Reasons, []string{passes.ReasonStoreCorrupt}) {
				t.Errorf("reasons = %v, want %s for a damaged file", rec.Reasons, passes.ReasonStoreCorrupt)
			}
			if got := phasesOf(&rec); !slices.Equal(got, fullPhases) {
				t.Errorf("phases = %v, want every full check phase through the failed publish", got)
			}
			wantTimed(t, &rec)
		})
	})
}
