package scout

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"net/http"
	"net/url"
	"slices"
	"testing"
	"time"

	"github.com/cplieger/arrapi/v4"
	"github.com/cplieger/arrapi/v4/radarr"
	"github.com/cplieger/arrapi/v4/sonarr"
	"github.com/cplieger/go/callgate"
	"github.com/cplieger/go/core/masked"
	"github.com/cplieger/go/core/slogx/capture"
	"github.com/cplieger/seadex-scout/internal/anilist"
	"github.com/cplieger/seadex-scout/internal/arrwalk"
	"github.com/cplieger/seadex-scout/internal/healthstate"
	"github.com/cplieger/seadex-scout/internal/indexer"
	"github.com/cplieger/seadex-scout/internal/inputs"
	"github.com/cplieger/seadex-scout/internal/library"
	"github.com/cplieger/seadex-scout/internal/mapping"
	"github.com/cplieger/seadex-scout/internal/overrides"
	"github.com/cplieger/seadex-scout/internal/passes"
	"github.com/cplieger/seadex-scout/internal/seadex"
	"github.com/cplieger/seadex-scout/internal/seadexapi"
	"github.com/cplieger/seadex-scout/internal/settings"
	"github.com/cplieger/seadex-scout/internal/store"
	"github.com/cplieger/seadex-scout/internal/store/storetest"
	"github.com/cplieger/seadex-scout/internal/triage"
	"github.com/cplieger/seadex-scout/internal/view"
	"github.com/cplieger/seadex-scout/internal/wire"
)

type fakeSonarr struct {
	files   map[int][]sonarr.EpisodeFile
	listErr error
	series  []sonarr.Series
}

func (f *fakeSonarr) Series(context.Context) ([]sonarr.Series, error) {
	out := slices.Clone(f.series)
	for i := range out {
		// arrapi reports every Sonarr v4 (API v3) series in TheTVDB's aired
		// order; a test models a Sonarr v5 series by setting its Order.
		if out[i].Order == (sonarr.Order{}) {
			out[i].Order = sonarr.Order{Type: "official", Name: "Aired Order", Official: true}
		}
	}
	return out, f.listErr
}

func (f *fakeSonarr) EpisodeFiles(_ context.Context, seriesID int) ([]sonarr.EpisodeFile, error) {
	return f.files[seriesID], nil
}

func (*fakeSonarr) Episodes(context.Context, int) ([]sonarr.Episode, error) {
	return nil, nil
}

func (*fakeSonarr) Tags(context.Context) ([]arrapi.Tag, error) {
	return nil, nil
}

// onePass gives the walker its SonarrPass as the pass of every walk.
type onePass struct{ arrwalk.SonarrPass }

func (p onePass) Pin(context.Context) (arrwalk.SonarrPass, error) { return p.SonarrPass, nil }

func (onePass) Binding() *callgate.Binding { return testBinding() }

// testBinding is a binding of a key on a fresh arr gate, so a fake's walk
// runs as the gate's call; the fakes send nothing through its Wrap.
func testBinding() *callgate.Binding {
	g, err := callgate.New(callgate.Config{Service: "sonarr", Classify: arrwalk.GateAnswer, Disables: noDisables{}, Logger: slog.New(slog.DiscardHandler)})
	if err != nil {
		panic(err)
	}
	return g.Bind(context.Background(), masked.NewSecret("test-key"))
}

// noDisables is a callgate.DisableStore that keeps no record.
type noDisables struct{}

func (noDisables) Disables(context.Context, string) ([]callgate.Record, error) { return nil, nil }

func (noDisables) PutDisable(context.Context, string, callgate.Record) error { return nil }

func (noDisables) DeleteDisable(context.Context, string, string) error { return nil }

func (noDisables) Hash(context.Context, masked.Secret) (string, error) { return "fingerprint", nil }

func (noDisables) Verify(context.Context, string, masked.Secret) (bool, error) { return false, nil }

// flakySonarr wraps fakeSonarr but fails EpisodeFiles for the listed series
// IDs, so a walk succeeds while marking the snapshot partial.
type flakySonarr struct {
	failEpisodes map[int]bool
	fakeSonarr
}

func (f *flakySonarr) EpisodeFiles(ctx context.Context, seriesID int) ([]sonarr.EpisodeFile, error) {
	if f.failEpisodes[seriesID] {
		return nil, errors.New("episode fetch failed")
	}
	return f.fakeSonarr.EpisodeFiles(ctx, seriesID)
}

// fakeSeaDex is an in-package SeaDexSource: it returns fixed entries or an error so
// orchestration tests drive cycle outcomes directly, without the PocketBase adapter
// or an httptest server. It serves BOTH halves of the seam - a full fetch answers
// entries/err, a windowed fetch windowEntries/windowErr - so one fake drives a
// reconcile and a tick in the same test without either half's scripting leaking into
// the other. Every call is recorded: opts carries each FetchEntries' Options in
// order, and countSince each CountWindow's since.
type fakeSeaDex struct {
	err     error
	entries []seadex.Entry

	// countFn scripts the tick's probe. Nil reports len(windowEntries), the
	// consistent reading for a test that only sets a window.
	countFn       func(ctx context.Context, since time.Time) (int, error)
	windowEntries []seadex.Entry
	windowErr     error
	// idsErr fails a FetchIDs walk, which otherwise answers the entries of
	// its ids.
	idsErr error

	opts       []seadexapi.Options
	countSince []time.Time
}

func (f *fakeSeaDex) FetchEntries(_ context.Context, opts seadexapi.Options) ([]seadex.Entry, error) {
	f.opts = append(f.opts, opts)
	switch opts.Mode {
	case seadexapi.FetchWindow:
		return f.windowEntries, f.windowErr
	case seadexapi.FetchIDs:
		if f.idsErr != nil {
			return nil, f.idsErr
		}
		var out []seadex.Entry
		for _, e := range f.entries {
			if slices.Contains(opts.AniListIDs, e.AniListID) {
				out = append(out, e)
			}
		}
		return out, nil
	case seadexapi.FetchFull:
	}
	return f.entries, f.err
}

func (f *fakeSeaDex) CountWindow(ctx context.Context, since time.Time) (int, error) {
	f.countSince = append(f.countSince, since)
	if f.countFn != nil {
		return f.countFn(ctx, since)
	}
	return len(f.windowEntries), nil
}

// fetchModes reports the mode of every FetchEntries call in order, which is
// what a dispatcher test asserts against.
func (f *fakeSeaDex) fetchModes() []seadexapi.FetchMode {
	modes := make([]seadexapi.FetchMode, 0, len(f.opts))
	for _, o := range f.opts {
		modes = append(modes, o.Mode)
	}
	return modes
}

// fakeFeed records FeedWriter.Catalogue and FeedWriter.Rebuild calls SEPARATELY,
// optionally failing either. Keeping the two counts apart is the point: a tick
// rebuilds with no title harvest and a reconcile harvests, so a shared counter
// could not tell a correct dispatch from an inverted one.
type fakeFeed struct {
	err            error
	advanceErr     error
	advanceWindows [][]int
	calls          int
	rebuildCalls   int
	entries        int
	advanceCalls   int
	advanceEntries int
}

// newScout is New over deps, with a fake feed and no Prowlarr call made
// where deps sets neither.
func newScout(deps *Deps) *Scout {
	if deps.Feed == nil {
		deps.Feed = &fakeFeed{}
	}
	if deps.Calls == nil {
		deps.Calls = indexer.NewScopeCalls()
	}
	return New(deps)
}

func (f *fakeFeed) Catalogue(_ context.Context, entries []seadex.Entry, _ indexer.FeedInfo) (*indexer.Publication, error) {
	f.calls++
	f.entries = len(entries)
	return nil, f.err
}

func (f *fakeFeed) RebuildIn(_ context.Context, _ *store.ReadTx, entries []seadex.Entry, _ indexer.FeedInfo) (*indexer.Publication, error) {
	f.rebuildCalls++
	f.entries = len(entries)
	return nil, f.err
}

func (f *fakeFeed) Rebuild(_ context.Context, window []seadex.Entry, _ indexer.FeedInfo) (*indexer.Publication, error) {
	f.advanceCalls++
	f.advanceEntries = len(window)
	ids := make([]int, 0, len(window))
	for i := range window {
		ids = append(ids, window[i].AniListID)
	}
	f.advanceWindows = append(f.advanceWindows, ids)
	return nil, f.advanceErr
}

// fakeStore is an in-package StateStore: it holds State in memory so
// orchestration tests drive cycle state transitions directly, without real
// paths or atomic disk I/O (the state package's own suite covers the file
// adapter round-trip). Load and Save honor context cancellation like the real
// store's atomic reads and writes, so the shutdown paths (loadState's silent
// fallback, save's detached retry) stay exercised.
type fakeStore struct {
	loadErr error
	saveErr error
	st      State
	saves   int
	// keepCatalogue folds each save's fetch into StoredCatalogue, as the
	// store's catalogue table does.
	keepCatalogue bool
	// libraries are the arrs whose stored library was read by itself, catalogues
	// counts such reads of the catalogue, and listErr fails both.
	libraries  []string
	catalogues int
	listErr    error
}

func (f *fakeStore) Load(ctx context.Context) (State, error) {
	if err := ctx.Err(); err != nil {
		return State{}, err
	}
	if f.loadErr != nil {
		return State{}, f.loadErr
	}
	return f.st, nil
}

func (f *fakeStore) LoadBare(ctx context.Context) (State, error) {
	st, err := f.Load(ctx)
	st.Library.Items, st.StoredCatalogue, st.StoredCatalogueAt = nil, nil, time.Time{}
	return st, err
}

func (f *fakeStore) LoadLibrary(_ context.Context, st *State, arrs []string) error {
	f.libraries = append(f.libraries, arrs...)
	for _, it := range f.st.Library.Items {
		if slices.Contains(arrs, it.Arr) {
			st.Library.Items = append(st.Library.Items, it)
		}
	}
	return f.listErr
}

func (f *fakeStore) LoadCatalogue(_ context.Context, st *State) error {
	f.catalogues++
	st.StoredCatalogue, st.StoredCatalogueAt = f.st.StoredCatalogue, f.st.StoredCatalogueAt
	return f.listErr
}

func (f *fakeStore) Save(ctx context.Context, st *State) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if f.saveErr != nil {
		return f.saveErr
	}
	if st.Judge != nil {
		pol := st.Policy
		if err := st.Judge(ctx, nil, &pol, st); err != nil {
			return err
		}
	}
	stored := f.st
	f.st = *st
	// As the store's tables do, a save leaves what st does not replace.
	f.st.StoredCatalogue, f.st.StoredCatalogueAt = stored.StoredCatalogue, stored.StoredCatalogueAt
	f.st.Library.Items = carryStoredItems(st.Library.Items, stored.Library.Items, st.SkippedArrs)
	if st.KeepInputs {
		f.st.Library, f.st.Mapping, f.st.Memo = stored.Library, stored.Mapping, stored.Memo
	}
	if c := st.Catalogue; f.keepCatalogue && c != nil {
		if c.Window {
			f.st.StoredCatalogue = withEntries(stored.StoredCatalogue, c.Entries)
		} else {
			f.st.StoredCatalogue = slices.Clone(c.Entries)
		}
	}
	f.saves++
	return nil
}

// fakeMapping is an in-package MappingSource for the fresh-cache reuse path:
// it echoes the persisted cache and indexes its records, exactly what the
// real loader does inside its refresh window, without the no-network HTTP
// client, dummy URL, and override-path ceremony the concrete loader forces on
// every test. Scenarios exercising the loader's own behavior (a stale map, an
// unusable refresh, a cancelled in-flight fetch, acceptance-guard rejections)
// keep the real loader; its fetch/degradation coverage lives in the mapping
// package's suite.
type fakeMapping struct{}

func (fakeMapping) Load(_ context.Context, prev *mapping.Cache, _ []mapping.Record) (mapping.Cache, *mapping.Index, error) {
	return *prev, mapping.NewIndex(mapping.Source{Records: prev.Records}), nil
}

// seadexFrierenEntry returns the single curated Frieren entry (one best Nyaa
// release, one file) the orchestration tests feed cycles with.
func seadexFrierenEntry() []seadex.Entry {
	return []seadex.Entry{{
		AniListID: 154587,
		Torrents: []seadex.Torrent{{
			ReleaseGroup: "SubsPlease",
			Tracker:      "Nyaa",
			InfoHash:     "abc",
			URL:          "https://nyaa.si/view/1",
			IsBest:       true,
			Files:        []seadex.File{{Name: "Frieren S01E01 1080p.mkv", Length: 1}},
		}},
	}}
}

// frierenMappingCache returns a fresh (inside the refresh window) mapping
// cache holding the single Frieren record the orchestration tests key on -
// the mapping-side twin of seadexFrierenEntry.
func frierenMappingCache() mapping.Cache {
	return mapping.Cache{FetchedAt: time.Now(), Records: []mapping.Record{{AniListID: 154587, TvdbID: 123, SeasonTvdb: 1}}}
}

// seasonlessMappingCache returns a fresh mapping cache holding the single
// seasonless TV record (AniList 111) the shutdown/degradation tests key on.
func seasonlessMappingCache() mapping.Cache {
	return mapping.Cache{FetchedAt: time.Now(), Records: []mapping.Record{{AniListID: 111, TvdbID: 123}}}
}

func scoutTestLogger() *slog.Logger {
	return slog.New(slog.DiscardHandler)
}

// errTransport fails every request with a plain (non-transient) error, so
// orchestration tests stay hermetic: the deliberately-unreachable
// unused.invalid deps fail at the transport instead of issuing a real DNS
// query through the host resolver (http.DefaultClient also carries no
// timeout, so a slow resolver could stall the suite), and the mapping
// loader's retry wrapper returns after one attempt without sleeping.
type errTransport struct{}

func (errTransport) RoundTrip(*http.Request) (*http.Response, error) {
	return nil, errors.New("hermetic test transport: no network")
}

// noNetworkClient returns an HTTP client whose every request fails, for deps
// whose fetch must fail (or is never exercised) in orchestration tests.
func noNetworkClient() *http.Client {
	return &http.Client{Transport: errTransport{}}
}

// unreachableMapLoader returns a mapping loader whose every refresh fails at the
// transport: with no cached records in state it is the "map unusable" fixture
// (a plain load error, not a mapping.StaleMapError).
func unreachableMapLoader(t *testing.T, logger *slog.Logger) *mapping.Loader {
	t.Helper()
	return mapping.NewLoader(noNetworkClient(), noSource, mapping.WithRefresh(time.Hour), mapping.WithLogger(logger))
}

// refusedReleaseMapLoader returns a mapping loader whose latest release
// mapread refuses (another schema version), so with no cached records the map
// is unusable through a download rather than the transport.
func refusedReleaseMapLoader(t *testing.T, logger *slog.Logger) *mapping.Loader {
	t.Helper()
	client, src := animapRelease(t, 0, []byte(`{"version":1,"records":[]}`))
	return mapping.NewLoader(client, src, mapping.WithRefresh(time.Hour), mapping.WithLogger(logger))
}

// aniStatsFn adapts an AniList client's Stats to the Deps.AniListStats
// callback, mirroring the composition root's wiring.
func aniStatsFn(c *anilist.Client) func() AniListStats {
	return func() AniListStats {
		st := c.Stats()
		return AniListStats{Calls: st.Calls, RateLimitWaits: st.RateLimitWaits}
	}
}

// TestLoadStateCanceledContextIsNotAFault pins loadState's shutdown handling:
// a SIGTERM already visible while state loads is the redeploy, not a state
// corruption or read fault, so it logs nothing - the following context-aware
// cycle stage reports the shutdown once at WARN.
func TestLoadStateCanceledContextIsNotAFault(t *testing.T) {
	logger, recorder := capture.New()
	store := &fakeStore{st: State{SeadexFailures: 1}}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	s := newScout(&Deps{Logger: logger, Store: store})
	st, _ := s.loadState(ctx)

	if st.SeadexFailures != 0 {
		t.Error("loadState under a canceled context returned loaded state, want empty state")
	}
	if recorder.Len() != 0 {
		t.Errorf("canceled state load logged %v, want nothing", recorder.Messages())
	}
}

// TestCycleLibraryWalkFailureIsDegraded pins the failed-walk lines
// for an alert-only deployment (no feed): an arr outage is not the app's own
// fault, so the cycle stays healthy (degraded), logs the walk-failure ERROR,
// and reports reason walk-failed.
func TestCycleLibraryWalkFailureIsDegraded(t *testing.T) {
	logger, recorder := capture.New()
	store := &fakeStore{}
	s := newScout(&Deps{
		Logger:  logger,
		Store:   store,
		Library: arrwalk.NewWalker(&arrwalk.Config{Sonarr: onePass{&fakeSonarr{listErr: errors.New("sonarr down")}}, Logger: scoutTestLogger()}),
	})

	if healthy := timerPass(t.Context(), s); !healthy {
		t.Fatal("Cycle returned healthy=false, want true: a failed arr walk is degraded, not the app's fault")
	}
	if n := recorder.CountExact("library walk failed; that arr's library stays as last read"); n != 1 {
		t.Errorf("walk-failure ERROR count = %d, want 1", n)
	}
	if reasons := degradedReasons(t, s); len(reasons) != 1 || reasons[0] != "walk-failed" {
		t.Errorf("degraded reasons = %v, want [walk-failed]", reasons)
	}
}

// TestCycleSeaDexFailureIsHealthyAndReportsNothing pins the SeaDex-outage
// gate: the cycle is degraded-but-healthy, still saves the refreshed library
// snapshot, and judges nothing: with no catalogue fetched or stored, an empty
// judgement would resolve every finding that is still true.
func TestCycleSeaDexFailureIsHealthyAndReportsNothing(t *testing.T) {
	logger := scoutTestLogger()
	store := &fakeStore{st: State{Mapping: frierenMappingCache()}}
	sonarr := &fakeSonarr{
		series: []sonarr.Series{{ID: 7, Title: "Frieren", IDs: sonarr.ExternalIDs{TVDB: 123}, Year: 2023}},
		files: map[int][]sonarr.EpisodeFile{
			7: {{Season: 1, ReleaseGroup: "Erai-raws"}},
		},
	}
	s := newScout(&Deps{
		Logger:  logger,
		Store:   store,
		Library: arrwalk.NewWalker(&arrwalk.Config{Sonarr: onePass{sonarr}, Logger: scoutTestLogger()}),
		Mapping: fakeMapping{},
		SeaDex:  &fakeSeaDex{err: errors.New("seadex down")},
	})

	if healthy := timerPass(t.Context(), s); !healthy {
		t.Fatal("Cycle returned healthy=false, want true for degraded SeaDex failure")
	}
	loaded := store.st
	// With no stored catalogue to judge against, the pass cannot establish its
	// set and writes no library row.
	if len(loaded.Library.Items) != 0 {
		t.Errorf("library snapshot after degraded cycle = %+v, want the stored (empty) one kept", loaded.Library)
	}
	if got := judgedFindings(store.st.Judgement); len(got) != 0 {
		t.Errorf("SeaDex-outage cycle judged %v, want nothing", got)
	}
}

// TestNewNilLoggerFallsBackToDefault pins New's nil-Logger tolerance: a Deps
// without a Logger must fall back to slog.Default() so later cycle logging
// does not dereference a nil *slog.Logger. capture.Default mutates the global
// default logger, so this test must not call t.Parallel.
func TestNewNilLoggerFallsBackToDefault(t *testing.T) {
	recorder := capture.Default(t)
	s := newScout(&Deps{Store: &fakeStore{loadErr: errors.New("boom")}})

	s.loadState(t.Context())

	if n := recorder.CountExact("stored state not read; the check ends"); n != 1 {
		t.Errorf("state-load failure logged through the default logger %d times, want 1", n)
	}
}

// TestSaveRetriesDetachedOnCancelledContext pins the
// cancellation-safe state persistence contract: a save whose context was
// already cancelled (a redeploy SIGTERM landing mid-cycle) must still persist
// state via the detached context.WithoutCancel retry, or the AniList memo and
// finding dedupe state would be discarded on every routine shutdown.
func TestSaveRetriesDetachedOnCancelledContext(t *testing.T) {
	t.Parallel()

	logger := scoutTestLogger()
	store := newStoreState(t)
	s := newScout(&Deps{Logger: logger, Store: store})
	want := State{SeadexFailures: 1, Observed: Observed{SeaDex: &healthstate.SeaDexFacts{CatalogueFailures: 1, Observed: true, LastFailed: true}}}

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	s.save(ctx, asLoaded(t, store, &want))

	got, err := store.Load(t.Context())
	if err != nil {
		t.Fatalf("Load() after save with canceled context: %v", err)
	}
	if got.SeadexFailures != 1 {
		t.Errorf("Load().SeadexFailures = %d, want 1", got.SeadexFailures)
	}
}

// recordsContainString reports whether any captured record's message or
// rendered attribute value contains sub, via capture's message matcher and
// its wildcard attr matcher (msgSub "" = every record, key "" = every attr).
func recordsContainString(recorder *capture.Recorder, sub string) bool {
	return recorder.Contains(sub) || recorder.AttrContains("", "", sub)
}

// TestWalkFailureLogsAndReportErrorAreLogSafe pins the walk-failure log
// sites: the "library walk failed" ERROR carries the failure's class
// attributes and the arr, with or without a feed, and no captured record
// holds a credential, the arr's own message or a URL it quoted.
func TestWalkFailureLogsAndReportErrorAreLogSafe(t *testing.T) {
	const userinfoSentinel = "hunter2pass"
	const querySentinel = "sekrettoken"
	const arrSentinel = "pk-9f2c41"
	cases := []struct {
		name      string
		sonarr    arrwalk.SonarrPass
		sentinels []string
		want      map[string]string
	}{
		{
			name: "a url error with userinfo",
			sonarr: &fakeSonarr{listErr: fmt.Errorf("sonarr: %w", &url.Error{
				Op:  "Get",
				URL: "http://user:" + userinfoSentinel + "@sonarr.local/api/v3/series?apikey=" + querySentinel,
				Err: errors.New("connect: connection refused"),
			})},
			sentinels: []string{userinfoSentinel, querySentinel},
			want:      map[string]string{"class": "arr_unreachable", "cause": "unknown"},
		},
		{
			name: "an arr status quoting a tracker url",
			sonarr: &fakeSonarr{listErr: &arrapi.StatusError{
				Code:    500,
				Path:    "series",
				Message: "indexer " + arrSentinel + " failed",
				Body:    "see https://tracker.example/rss/" + arrSentinel + "/feed",
			}},
			sentinels: []string{arrSentinel, "tracker.example"},
			want:      map[string]string{"class": "arr_status", "status": "500"},
		},
		{
			name: "an episode budget",
			sonarr: &flakySonarr{
				series: []sonarr.Series{
					{ID: 7, Title: "Frieren", IDs: sonarr.ExternalIDs{TVDB: 123}, Year: 2023},
					{ID: 8, Title: "Second Show", IDs: sonarr.ExternalIDs{TVDB: 124}, Year: 2024},
				},
				failEpisodes: map[int]bool{7: true, 8: true},
			},
			want: map[string]string{"class": "arr_episodes_failed", "failed": "2", "kept": "2"},
		},
		{
			name:      "an unsupported API",
			sonarr:    &fakeSonarr{listErr: &arrapi.UnsupportedAPIError{Reason: arrapi.ReasonWrongApp, App: "Radarr", Want: "Sonarr", Version: arrSentinel}},
			sentinels: []string{arrSentinel},
			want:      map[string]string{"class": "arr_unsupported", "reason": "wrong_app"},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			logger, recorder := capture.New()
			s := newScout(&Deps{
				Logger:  logger,
				Store:   &fakeStore{},
				Library: arrwalk.NewWalker(&arrwalk.Config{Sonarr: onePass{tc.sonarr}, Logger: scoutTestLogger()}),
			})
			if healthy := timerPass(t.Context(), s); !healthy {
				t.Fatal("Cycle returned healthy=false, want true: a failed arr walk is degraded, not the app's fault")
			}
			const walkFailed = "library walk failed; that arr's library stays as last read"
			if n := recorder.CountExact(walkFailed); n != 1 {
				t.Fatalf("walk-failure ERROR count = %d, want 1", n)
			}
			assertWalkFailureAttrs(t, recorder, walkFailed, tc.want)
			assertNoSentinel(t, recorder, tc.sentinels)

			feedLogger, feedRecorder := capture.New()
			sFeed := newScout(&Deps{
				Logger:  feedLogger,
				Store:   &fakeStore{st: State{Mapping: frierenMappingCache()}},
				Library: arrwalk.NewWalker(&arrwalk.Config{Sonarr: onePass{tc.sonarr}, Logger: scoutTestLogger()}),
				Mapping: fakeMapping{},
				SeaDex:  &fakeSeaDex{entries: seadexFrierenEntry()},
				Feed:    &fakeFeed{},
			})
			if healthy := timerPass(t.Context(), sFeed); !healthy {
				t.Fatal("feed-configured Cycle returned healthy=false, want true: a failed arr walk is degraded, not the app's fault")
			}
			if got := lastReport(t, sFeed).Degraded; got != string(SkipWalkFailed) {
				t.Errorf("feed-configured Report.Degraded = %q, want %q", got, SkipWalkFailed)
			}
			assertWalkFailureAttrs(t, feedRecorder, walkFailed, tc.want)
			assertNoSentinel(t, feedRecorder, tc.sentinels)
		})
	}
}

// assertWalkFailureAttrs checks msg's record: arr "sonarr" at the top level,
// no error attribute, and want exactly as the class attributes.
func assertWalkFailureAttrs(t *testing.T, recorder *capture.Recorder, msg string, want map[string]string) {
	t.Helper()
	i := slices.IndexFunc(recorder.Records(), func(r slog.Record) bool { return r.Message == msg })
	if i < 0 {
		t.Fatalf("no %q record", msg)
	}
	top := map[string]slog.Value{}
	recorder.Records()[i].Attrs(func(a slog.Attr) bool {
		top[a.Key] = a.Value
		return true
	})
	if got := top["arr"].String(); got != library.ArrSonarr {
		t.Errorf("%q arr = %q, want %q", msg, got, library.ArrSonarr)
	}
	if v, ok := top["error"]; ok {
		t.Errorf("%q carries an error attribute %q, want only the class attributes", msg, v)
	}
	class := map[string]string{}
	for key := range classAttrKeys {
		if v, ok := top[key]; ok {
			class[key] = v.String()
		}
	}
	if !maps.Equal(class, want) {
		t.Errorf("%q class attributes = %v, want %v", msg, class, want)
	}
}

var classAttrKeys = map[string]struct{}{"class": {}, "status": {}, "cause": {}, "reason": {}, "may_have_run": {}, "failed": {}, "kept": {}}

func assertNoSentinel(t *testing.T, recorder *capture.Recorder, sentinels []string) {
	t.Helper()
	for _, sentinel := range append([]string{"https://", "http://"}, sentinels...) {
		if recordsContainString(recorder, sentinel) {
			t.Errorf("cycle logs contain %q, want no arr text or URL", sentinel)
		}
	}
}

// fakeRadarr is a scripted RadarrClient for orchestration tests: Movies
// returns movies (or listErr); tags are unused here.
type fakeRadarr struct {
	listErr error
	movies  []radarr.Movie
}

func (f *fakeRadarr) Movies(context.Context) ([]radarr.Movie, error) {
	return f.movies, f.listErr
}

func (*fakeRadarr) Tags(context.Context) ([]arrapi.Tag, error) {
	return nil, nil
}

func (*fakeRadarr) Binding() *callgate.Binding { return testBinding() }

// recordAttr returns the string value of key on the first captured record
// whose message is msg and that carries the attr, and whether one was found.
func recordAttr(recorder *capture.Recorder, msg, key string) (string, bool) {
	for _, r := range recorder.Records() {
		if r.Message != msg {
			continue
		}
		val, found := "", false
		r.Attrs(func(a slog.Attr) bool {
			if a.Key == key {
				val, found = a.Value.String(), true
				return false
			}
			return true
		})
		if found {
			return val, true
		}
	}
	return "", false
}

// TestWalkFailureLogsCarryArrIdentity pins the `arr` attribute on the
// walk-failure ERROR, alert-only and with a feed, and the arr in the pass's
// skipped arrs: the line carries the failure's class
// and never its text, so with both arrs on only the attribute names the
// failed one.
func TestWalkFailureLogsCarryArrIdentity(t *testing.T) {
	transportErr := func(host string) error {
		return &url.Error{
			Op:  "Get",
			URL: "http://" + host + "/api/v3",
			Err: errors.New("connect: connection refused"),
		}
	}

	// Alert-only deployment (no feed): the ERROR names the arr, and the
	// pass's skipped arrs name it too.
	t.Run("sonarr alert-only", func(t *testing.T) {
		logger, recorder := capture.New()
		s := newScout(&Deps{
			Logger:  logger,
			Store:   &fakeStore{},
			Library: arrwalk.NewWalker(&arrwalk.Config{Sonarr: onePass{&fakeSonarr{listErr: transportErr("sonarr.local")}}, Logger: scoutTestLogger()}),
		})
		if healthy := timerPass(t.Context(), s); !healthy {
			t.Fatal("Cycle returned healthy=false, want true: a failed arr walk is degraded, not the app's fault")
		}
		if arr, ok := recordAttr(recorder, "library walk failed; that arr's library stays as last read", "arr"); !ok || arr != library.ArrSonarr {
			t.Errorf("walk-failure ERROR arr attr = %q (found=%t), want %q", arr, ok, library.ArrSonarr)
		}
		if got := skippedNames(lastReport(t, s).Skipped); !slices.Equal(got, []string{library.ArrSonarr}) {
			t.Errorf("skipped arrs = %q, want [%s]", got, library.ArrSonarr)
		}
	})

	// Feed-configured deployment: the walk failure falls through to
	// handleLibraryGate.
	t.Run("radarr with feed", func(t *testing.T) {
		logger, recorder := capture.New()
		s := newScout(&Deps{
			Logger: logger,
			Store: &fakeStore{st: State{
				Mapping: frierenMappingCache(),
			}},
			Library: arrwalk.NewWalker(&arrwalk.Config{Radarr: &fakeRadarr{listErr: transportErr("radarr.local")}, Logger: scoutTestLogger()}),
			Mapping: fakeMapping{},
			SeaDex:  &fakeSeaDex{entries: seadexFrierenEntry()},
			Feed:    &fakeFeed{},
		})
		if healthy := timerPass(t.Context(), s); !healthy {
			t.Fatal("feed-configured Cycle returned healthy=false, want true: a failed arr walk is degraded, not the app's fault")
		}
		if arr, ok := recordAttr(recorder, "library walk failed; that arr's library stays as last read", "arr"); !ok || arr != library.ArrRadarr {
			t.Errorf("walk-failure ERROR arr attr = %q (found=%t), want %q", arr, ok, library.ArrRadarr)
		}
		if got := skippedNames(lastReport(t, s).Skipped); !slices.Equal(got, []string{library.ArrRadarr}) {
			t.Errorf("skipped arrs = %q, want [%s]", got, library.ArrRadarr)
		}
	})
}

// failOnceStore fails the first Save with a genuine (non-cancellation) error
// and succeeds on any later attempt, counting attempts, so a test can tell a
// single failed attempt apart from a failed-then-retried pair.
type failOnceStore struct {
	StateStore
	st       State
	attempts int
}

func (f *failOnceStore) Load(context.Context) (State, error) { return f.st, nil }

func (f *failOnceStore) Save(_ context.Context, st *State) error {
	f.attempts++
	if f.attempts == 1 {
		return errors.New("disk full")
	}
	f.st = *st
	return nil
}

// TestSaveGenuineFailureOnLiveContextIsNotRetried pins the retry SCOPE of
// save's documented contract: the detached context.WithoutCancel retry exists
// only for a shutdown cancellation (a redeploy SIGTERM landing mid-cycle). A
// genuine write failure on a live context must stay a single attempt that
// logs once - retrying it would paper over a real disk fault with a second
// write nothing asked for.
func TestSaveGenuineFailureOnLiveContextIsNotRetried(t *testing.T) {
	logger, recorder := capture.New()
	store := &failOnceStore{}
	s := newScout(&Deps{Logger: logger, Store: store})

	s.save(t.Context(), &State{SeadexFailures: 1})

	if store.attempts != 1 {
		t.Errorf("Save attempts = %d, want 1 (only a cancellation takes the detached retry)", store.attempts)
	}
	if store.st.SeadexFailures != 0 {
		t.Error("state was persisted by a retry, want the genuinely-failed save left unpersisted")
	}
	if n := recorder.CountLevel(slog.LevelWarn, "publish not stored"); n != 1 {
		t.Errorf("\"publish not stored\" WARN count = %d, want exactly 1", n)
	}
}

func TestSaveRefusedAfterAFailedLoadWarnsOnly(t *testing.T) {
	for name, cancelled := range map[string]bool{"on a live context": false, "on a cancelled context": true} {
		t.Run(name, func(t *testing.T) {
			logger, recorder := capture.New()
			store := newStoreState(t)
			s := newScout(&Deps{Logger: logger, Store: store})
			dead, cancel := context.WithCancel(t.Context())
			cancel()
			s.loadState(dead)
			ctx := t.Context()
			if cancelled {
				ctx = dead
			}

			s.save(ctx, &State{})

			if n := recorder.CountLevel(slog.LevelWarn, "state save refused; the last state load failed"); n != 1 {
				t.Errorf("refusal WARN count = %d, want 1", n)
			}
			if n := recorder.CountExact("publish not stored"); n != 0 {
				t.Errorf("\"publish not stored\" count = %d, want 0", n)
			}
		})
	}
}

// TestLoadStateDeadlineExceededIsNotAFault pins the deadline arm of
// loadState's shutdown tolerance: a load failing with
// context.DeadlineExceeded is handled like a cancellation - empty state and
// no line - even when the cycle context itself is still live.
func TestLoadStateDeadlineExceededIsNotAFault(t *testing.T) {
	logger, recorder := capture.New()
	s := newScout(&Deps{Logger: logger, Store: &fakeStore{loadErr: context.DeadlineExceeded}})

	st, _ := s.loadState(t.Context())

	if st.SeadexFailures != 0 || len(st.Memo.Entries) != 0 {
		t.Errorf("loadState on a deadline-exceeded load = %+v, want empty state", st)
	}
	if recorder.Len() != 0 {
		t.Errorf("deadline-exceeded state load logged %v, want nothing", recorder.Messages())
	}
}

// slowCancelStore spends part of the shutdown budget inside its FIRST Save
// before reporting the cancellation, then records the deadline its retry was
// handed - the only way to observe how much grace the second attempt was given.
type slowCancelStore struct {
	StateStore
	spend        time.Duration
	retryBudget  time.Duration
	attempts     int
	retryHadDead bool
}

func (*slowCancelStore) Load(context.Context) (State, error) { return State{}, nil }

func (s *slowCancelStore) Save(ctx context.Context, _ *State) error {
	s.attempts++
	if s.attempts == 1 {
		time.Sleep(s.spend)
		return context.Canceled
	}
	if dl, ok := ctx.Deadline(); ok {
		s.retryHadDead, s.retryBudget = true, time.Until(dl)
	}
	return nil
}

// TestSaveRetryAlwaysGetsTheAnchoredGrace pins saveGrace as the budget the
// detached retry gets measured from the CANCELLATION, not from entry into save:
// a first attempt that already spent time on pre-SIGTERM cycle work must still
// hand the retry a full grace, since that time never belonged to the container
// stop grace. Starving it to zero would skip the retry in exactly the slow-volume
// case it exists for, losing the AniList memo and logging a routine redeploy as a
// write fault.
func TestSaveRetryAlwaysGetsTheAnchoredGrace(t *testing.T) {
	const spend = saveGrace / 100
	store := &slowCancelStore{spend: spend}
	s := newScout(&Deps{Logger: slog.New(slog.DiscardHandler), Store: store})

	s.save(t.Context(), &State{SeadexFailures: 1})

	if store.attempts != 2 {
		t.Errorf("Save attempts = %d, want 2 (the cancellation takes the detached retry)", store.attempts)
	}
	if !store.retryHadDead {
		t.Fatal("retry context carried no deadline, want the anchored shutdown budget")
	}
	if store.retryBudget <= saveGrace-spend {
		t.Errorf("retry budget = %v, want ~%v (a full grace anchored at the cancellation, not shortened by the first attempt)", store.retryBudget, saveGrace)
	}
}

// writeJudgementAt is the publish's judgement write over st, as Save makes it.
func writeJudgementAt(tx *store.Tx, st *StoreState, j *Judgement) error {
	_, err := st.writeJudgement(tx, st.copies(), j)
	return err
}

// newStoreState is a StoreState over a store of its own, opened under each of
// with. Its feed tables are read as the copies are.
func newStoreState(t *testing.T, with ...func(*store.Options)) *StoreState {
	t.Helper()
	text := func(s string) string { return s }
	v := &view.Tables{}
	st := NewStoreState(storetest.Open(t, with...), StoreTables{
		Inputs: &inputs.Tables{}, View: v, Triage: triage.New(v), Settings: &settings.Tables{}, Overrides: &overrides.Tables{},
		Health: healthstate.New(text), Runs: passes.New(time.Now, text),
	})
	enableBothArrs(t, st)
	return st
}

// enableBothArrs stores a Connections part with both arrs on, as the
// fixtures' walkers walk both: a publish takes out every arr the stored
// part has off. A part already stored is left as it is.
func enableBothArrs(t *testing.T, st *StoreState) {
	t.Helper()
	bindNoHooks(st)
	storetest.Write(t, st.db, func(tx *store.Tx) error {
		m, err := st.t.Settings.Meta(tx.Read(), settings.PartConnections)
		if err != nil || m.Version > 0 {
			return err
		}
		_, err = st.t.Settings.Apply(tx, &settings.Connections{
			Sonarr: settings.Arr{Enabled: true, URL: "http://sonarr.example.com"},
			Radarr: settings.Arr{Enabled: true, URL: "http://radarr.example.com"},
		}, 0, time.Now())
		return err
	})
}

// storedConnections is the version of the Connections part st holds: the
// part a fixture's arr walk is built from.
func storedConnections(t *testing.T, st *StoreState) uint64 {
	t.Helper()
	var m settings.Meta
	storetest.Read(t, st.db, func(r *store.ReadTx) (err error) {
		m, err = st.t.Settings.Meta(r, settings.PartConnections)
		return err
	})
	return m.Version
}

// asLoaded is st with the policy s holds, as a pass whose Load read it
// saves st: a publish under any other policy versions finds the pass
// overtaken by a save.
func asLoaded(t *testing.T, s *StoreState, st *State) *State {
	t.Helper()
	storetest.Read(t, s.db, func(r *store.ReadTx) (err error) {
		st.Policy, err = s.policy(r)
		return err
	})
	return st
}

func bindNoHooks(st *StoreState) {
	st.t.Settings.Bind(settings.Hooks{
		Rejudge:     func(*store.Tx) (settings.Rejudged, error) { return settings.Rejudged{}, nil },
		Unconfigure: func(*store.Tx, settings.Removed, time.Time) error { return nil },
	})
}

// cacheIndex is c's index with no overrides.
func cacheIndex(c *mapping.Cache) *mapping.Index {
	return mapping.NewIndex(mapping.Source{Records: c.Records, Mappings: c.Mappings, AniListMappings: c.AniListMappings})
}

// saveFilters stores f as st's Filters part, with no save re-judge.
func saveFilters(t *testing.T, st *StoreState, f *settings.Filters) {
	t.Helper()
	bindNoHooks(st)
	err := st.db.Write(t.Context(), settings.OpSave, func(tx *store.Tx) error {
		m, err := st.t.Settings.Meta(tx.Read(), settings.PartFilters)
		if err != nil {
			return err
		}
		_, err = st.t.Settings.Apply(tx, f, m.Version, time.Now())
		return err
	})
	if err != nil {
		t.Fatalf("saving the filters: %v", err)
	}
}

// judgedFindings is every copy j judged with a release finding's action.
func judgedFindings(j *Judgement) map[view.Key]wire.Action {
	out := map[view.Key]wire.Action{}
	if j == nil {
		return out
	}
	for k, c := range j.Copies {
		switch a := wire.Action(c.Judged.Action); a {
		case wire.ActionBetterRelease, wire.ActionNewerRevision, wire.ActionMixedGroupManual, wire.ActionUnverifiable:
			out[k] = a
		case wire.ActionIncomplete, wire.ActionTheoreticalBest, wire.ActionNoneAtBest, wire.ActionNoneFiltered, wire.ActionNoneUnobtainable, wire.ActionNoneNotJudged:
		}
	}
	return out
}

// keptOf is every copy j keeps; a KeptIDs id is keyed with no arr.
func keptOf(j *Judgement) map[view.Key]struct{} {
	out := map[view.Key]struct{}{}
	for k := range j.Kept {
		out[k] = struct{}{}
	}
	for id := range j.KeptIDs {
		out[view.Key{AniListID: id}] = struct{}{}
	}
	return out
}

// keeps reports whether j keeps the copy k.
func keeps(j *Judgement, k view.Key) bool {
	_, kept := j.Kept[k]
	_, keptID := j.KeptIDs[k.AniListID]
	return kept || keptID
}

// TestAReadThatFailedKeepsItsRefusal: a full check whose bare read ran out of time reads
// the stored library after it. That one going well does not make the first one whole.
func TestAReadThatFailedKeepsItsRefusal(t *testing.T) {
	st := newStoreState(t)
	over, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := st.LoadBare(over); err == nil {
		t.Fatal("a read whose time had ended succeeded")
	}
	var state State
	for name, read := range map[string]func() error{
		"the library":   func() error { return st.LoadLibrary(t.Context(), &state, []string{library.ArrSonarr}) },
		"the catalogue": func() error { return st.LoadCatalogue(t.Context(), &state) },
	} {
		if err := read(); err == nil {
			t.Errorf("reading %s after it = nil, want the failure of before", name)
		}
	}
	if err := st.Save(t.Context(), &state); !errors.Is(err, ErrSaveRefused) {
		t.Errorf("Save = %v, want ErrSaveRefused", err)
	}
	if _, err := st.LoadBare(t.Context()); err != nil {
		t.Fatal(err)
	}
	if err := st.LoadLibrary(t.Context(), &state, []string{library.ArrSonarr}); err != nil {
		t.Errorf("after a whole read = %v, want nil", err)
	}
}
