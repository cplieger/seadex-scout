package arrwalk

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/url"
	"slices"
	"strings"
	"sync"
	"testing"
	"testing/synctest"

	"github.com/cplieger/arrapi/v4"
	"github.com/cplieger/arrapi/v4/radarr"
	"github.com/cplieger/arrapi/v4/sonarr"
	"github.com/cplieger/go/callgate"
	"github.com/cplieger/go/core/slogx/capture"
	"github.com/cplieger/go/core/textsafe"
	"github.com/cplieger/seadex-scout/internal/library"
)

// Test-local aliases for the internal/library model the walker produces. The
// walker itself always names the model explicitly, so the dependency direction
// stays visible in the production code.
type Item = library.Item

const (
	ArrSonarr = library.ArrSonarr
	ArrRadarr = library.ArrRadarr
)

func discardLogger() *slog.Logger {
	return slog.New(slog.NewTextHandler(io.Discard, nil))
}

// fakeSonarr is a scripted SonarrPass: Series returns series (or listErr),
// in TheTVDB's aired order where a series sets no Order unless rawOrders asks
// for the orders as given; EpisodeFiles returns files[id] (or epErr[id]),
// Episodes returns episodes[id] (or episodesErr[id]) and counts the call in
// episodesCalls, and Tags returns the canned tag list (or tagErr).
type fakeSonarr struct {
	files         map[int][]sonarr.EpisodeFile
	episodes      map[int][]sonarr.Episode
	epErr         map[int]error
	episodesErr   map[int]error
	listErr       error
	tagErr        error
	episodesCalls map[int]int
	series        []sonarr.Series
	tags          []arrapi.Tag
	seriesCalls   int
	mu            sync.Mutex
	rawOrders     bool
}

// onePass gives the walker its SonarrPass as the pass of every walk.
type onePass struct{ SonarrPass }

func (p onePass) Pin(context.Context) (SonarrPass, error) { return p.SonarrPass, nil }

func (onePass) Binding() *callgate.Binding { return testBinding() }

func (f *fakeSonarr) Series(context.Context) ([]sonarr.Series, error) {
	f.mu.Lock()
	f.seriesCalls++
	f.mu.Unlock()
	if f.rawOrders {
		return slices.Clone(f.series), f.listErr
	}
	return airedByDefault(f.series), f.listErr
}

// airedByDefault gives every series a fake lists with no Order TheTVDB's aired
// order, which arrapi reports for every Sonarr v4 (API v3) series; a
// test models a Sonarr v5 (API v5) series by setting its Order.
func airedByDefault(series []sonarr.Series) []sonarr.Series {
	out := slices.Clone(series)
	for i := range out {
		if out[i].Order == (sonarr.Order{}) {
			out[i].Order = sonarr.Order{Type: "official", Name: "Aired Order", Official: true}
		}
	}
	return out
}

func (f *fakeSonarr) EpisodeFiles(_ context.Context, seriesID int) ([]sonarr.EpisodeFile, error) {
	if err := f.epErr[seriesID]; err != nil {
		return nil, err
	}
	return f.files[seriesID], nil
}

func (f *fakeSonarr) Episodes(_ context.Context, seriesID int) ([]sonarr.Episode, error) {
	f.mu.Lock()
	if f.episodesCalls == nil {
		f.episodesCalls = map[int]int{}
	}
	f.episodesCalls[seriesID]++
	f.mu.Unlock()
	if err := f.episodesErr[seriesID]; err != nil {
		return nil, err
	}
	return f.episodes[seriesID], nil
}

func (f *fakeSonarr) Tags(context.Context) ([]arrapi.Tag, error) {
	return f.tags, f.tagErr
}

func epFile(season int, group string) sonarr.EpisodeFile {
	return sonarr.EpisodeFile{Season: season, ReleaseGroup: group}
}

// TestWalkSonarrPartialEpisodeFailure pins the "ingest succeeded == healthy"
// semantic: a sub-budget per-series episode-fetch failure keeps the series as
// a Failed placeholder (identity only, no file data, so a transient fetch
// failure is not misread as a real no-file item) while the walk as a whole
// succeeds and the other series carry their groups. The Partial assertion also
// pins the producer side of the Snapshot.Partial contract internal/scout's
// pre-compare gate depends on. Run under -race, it also
// exercises the bounded-concurrency episode fetch.
func TestWalkSonarrPartialEpisodeFailure(t *testing.T) {
	fs := &fakeSonarr{
		series: []sonarr.Series{
			{ID: 1, Title: "Alpha"},
			{ID: 2, Title: "Bravo"},
			{ID: 3, Title: "Charlie"},
		},
		files: map[int][]sonarr.EpisodeFile{
			1: {epFile(1, "PMR")},
			3: {epFile(1, "LostYears")},
		},
		epErr: map[int]error{2: errors.New("episode fetch boom")},
	}
	w := NewWalker(&Config{Sonarr: onePass{fs}, Logger: discardLogger()})

	snap, err := w.Walk(t.Context())
	if err != nil {
		t.Fatalf("Walk returned error, want nil (partial failure is not fatal): %v", err)
	}
	if len(snap.Items) != 3 {
		t.Fatalf("items = %d, want 3 (the failed series stays as a Failed placeholder)", len(snap.Items))
	}
	if !snap.Partial {
		t.Error("Snapshot.Partial = false, want true")
	}

	byID := make(map[int]Item, len(snap.Items))
	for _, it := range snap.Items {
		byID[it.ArrID] = it
	}
	if got := byID[1].Groups; len(got) != 1 || got[0] != "pmr" {
		t.Errorf("Alpha groups = %v, want [pmr]", got)
	}
	if !byID[1].HasFile {
		t.Error("Alpha HasFile = false, want true")
	}
	if byID[1].Failed {
		t.Error("Alpha Failed = true, want false (its fetch succeeded)")
	}
	bravo, ok := byID[2]
	if !ok {
		t.Fatal("Bravo (episode fetch failed) is absent, want a Failed placeholder item")
	}
	if !bravo.Failed || bravo.HasFile || len(bravo.Groups) != 0 || bravo.Title != "Bravo" {
		t.Errorf("Bravo placeholder = %+v, want Failed=true with identity and no file data", bravo)
	}
	if got := byID[3].Groups; len(got) != 1 || got[0] != "lostyears" {
		t.Errorf("Charlie groups = %v, want [lostyears]", got)
	}
}

// TestWalkSonarrFailureBudgetFailsWalk pins the walk failure budget: once
// episodeFailureBudget series have failed their episode fetch, the walk fails
// as a whole (an arr outage is an ingest failure, so the cycle goes unhealthy)
// instead of grinding through every remaining series, and no snapshot is
// published.
func TestWalkSonarrFailureBudgetFailsWalk(t *testing.T) {
	fs := &fakeSonarr{epErr: map[int]error{}}
	for id := 1; id <= episodeFailureBudget+3; id++ {
		fs.series = append(fs.series, sonarr.Series{ID: id, Title: "Series"})
		fs.epErr[id] = errors.New("sonarr down")
	}
	w := NewWalker(&Config{Sonarr: onePass{fs}, Logger: discardLogger()})

	snap, err := w.Walk(t.Context())
	if err == nil {
		t.Fatal("Walk returned nil error, want the walk failure budget error")
	}
	if !strings.Contains(err.Error(), "failure budget") {
		t.Errorf("error = %q, want it to name the walk failure budget", err.Error())
	}
	if len(snap.Items) != 0 || !snap.TakenAt.IsZero() {
		t.Errorf("snapshot = %+v, want the zero Snapshot on a budget failure", snap)
	}
}

// TestWalkSonarrTotalEpisodeFailureFailsWalk pins the sub-budget total-failure
// rule: a library whose kept series count is below episodeFailureBudget can
// never trip the absolute budget, so when EVERY kept series' episode fetch
// fails (a total episode-endpoint outage: Series ok, each per-series fetch
// failing) the walk must fail as a whole - an ingest failure, so the cycle
// goes unhealthy - instead of publishing a "partial" snapshot with zero
// usable file data that would read healthy through the outage.
func TestWalkSonarrTotalEpisodeFailureFailsWalk(t *testing.T) {
	tests := []struct {
		name   string
		series int
	}{
		{name: "single kept series", series: 1},
		{name: "several kept series below budget", series: episodeFailureBudget - 2},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			fs := &fakeSonarr{epErr: map[int]error{}}
			for id := 1; id <= tc.series; id++ {
				fs.series = append(fs.series, sonarr.Series{ID: id, Title: "Series"})
				fs.epErr[id] = errors.New("episode endpoint down")
			}
			w := NewWalker(&Config{Sonarr: onePass{fs}, Logger: discardLogger()})

			snap, err := w.Walk(t.Context())
			if err == nil {
				t.Fatal("Walk returned nil error, want the total episode-failure error")
			}
			want := fmt.Sprintf("all %d kept series failed", tc.series)
			if !strings.Contains(err.Error(), want) {
				t.Errorf("error = %q, want it to contain %q", err.Error(), want)
			}
			if len(snap.Items) != 0 || !snap.TakenAt.IsZero() {
				t.Errorf("snapshot = %+v, want the zero Snapshot on a total failure", snap)
			}
		})
	}
}

// TestWalkAppliesIncludeTagFilter verifies the arr-side include-tag filter drops
// series that lack an included tag before they enter the snapshot.
func TestWalkAppliesIncludeTagFilter(t *testing.T) {
	fs := &fakeSonarr{
		series: []sonarr.Series{
			{ID: 1, Title: "Kept", Tags: []int{7}},
			{ID: 2, Title: "Dropped", Tags: []int{3}},
		},
		files: map[int][]sonarr.EpisodeFile{
			1: {epFile(1, "PMR")},
		},
		tags: []arrapi.Tag{{ID: 7, Label: "anime"}},
	}
	w := NewWalker(&Config{Sonarr: onePass{fs}, IncludeTags: []string{"anime"}, Logger: discardLogger()})

	snap, err := w.Walk(t.Context())
	if err != nil {
		t.Fatalf("Walk: %v", err)
	}
	if len(snap.Items) != 1 || snap.Items[0].ArrID != 1 {
		t.Fatalf("items = %+v, want only the tag-included series (id 1)", snap.Items)
	}
}

// TestWalkMatchesAPickerLabel pins the arr tag round trip: a Sonarr label
// carrying an unsafe rune, saved as the tag picker answers it, still keeps
// the tagged series.
func TestWalkMatchesAPickerLabel(t *testing.T) {
	const raw = "Keep\u202eMe"
	fs := &fakeSonarr{
		series: []sonarr.Series{
			{ID: 1, Title: "Kept", Tags: []int{7}},
			{ID: 2, Title: "Dropped", Tags: []int{3}},
		},
		files: map[int][]sonarr.EpisodeFile{1: {epFile(1, "PMR")}},
		tags:  []arrapi.Tag{{ID: 7, Label: raw}, {ID: 3, Label: "other"}},
	}
	answered := textsafe.SanitizeSingleLine(raw)
	w := NewWalker(&Config{Sonarr: onePass{fs}, IncludeTags: []string{answered}, Logger: discardLogger()})

	snap, err := w.Walk(t.Context())
	if err != nil {
		t.Fatalf("Walk: %v", err)
	}
	if len(snap.Items) != 1 || snap.Items[0].ArrID != 1 {
		t.Fatalf("items = %+v, want the series tagged %q kept by the saved label %q", snap.Items, raw, answered)
	}
}

// TestWalkAppliesIncludeAndExcludeTagFiltersTogether pins the combined
// filter shape the deployed config uses: an include set AND an exclude set
// configured on the same walk keep only the included, non-excluded items.
func TestWalkAppliesIncludeAndExcludeTagFiltersTogether(t *testing.T) {
	fs := &fakeSonarr{
		series: []sonarr.Series{
			{ID: 1, Title: "Kept", Tags: []int{7}},
			{ID: 2, Title: "Excluded", Tags: []int{7, 9}},
		},
		files: map[int][]sonarr.EpisodeFile{
			1: {epFile(1, "PMR")},
		},
		tags: []arrapi.Tag{{ID: 7, Label: "anime"}, {ID: 9, Label: "skip"}},
	}
	fr := &fakeRadarr{
		movies: []radarr.Movie{{ID: 10, Title: "Kept Movie", Tags: []int{7}}},
		tags:   []arrapi.Tag{{ID: 7, Label: "anime"}, {ID: 9, Label: "skip"}},
	}
	w := NewWalker(&Config{
		Sonarr:      onePass{fs},
		Radarr:      fr,
		IncludeTags: []string{"anime"},
		ExcludeTags: []string{"skip"},
		Logger:      discardLogger(),
	})

	snap, err := w.Walk(t.Context())
	if err != nil {
		t.Fatalf("Walk: %v", err)
	}
	if len(snap.Items) != 2 {
		t.Fatalf("items = %+v, want the include-tagged series and movie only", snap.Items)
	}
	for _, it := range snap.Items {
		if it.Arr == ArrSonarr && it.ArrID == 2 {
			t.Error("excluded series (id 2) present, want it dropped by the exclude set")
		}
	}
}

// TestWalkWithoutTagFiltersDoesNotDependOnTagEndpoint verifies that an
// unconfigured tag filter leaves the tag endpoint outside the walk's behavior.
func TestWalkWithoutTagFiltersDoesNotDependOnTagEndpoint(t *testing.T) {
	tagErr := errors.New("tag endpoint unavailable")
	fs := &fakeSonarr{
		series: []sonarr.Series{{ID: 1, Title: "Alpha"}},
		files:  map[int][]sonarr.EpisodeFile{1: {epFile(1, "PMR")}},
		tagErr: tagErr,
	}
	fr := &fakeRadarr{
		movies: []radarr.Movie{{ID: 2, Title: "Movie"}},
		tagErr: tagErr,
	}
	w := NewWalker(&Config{Sonarr: onePass{fs}, Radarr: fr, Logger: discardLogger()})

	snap, err := w.Walk(t.Context())
	if err != nil {
		t.Fatalf("Walk with no tag filters: %v", err)
	}
	if len(snap.Items) != 2 {
		t.Fatalf("items = %d, want 2", len(snap.Items))
	}
	if got := snap.Items[0].Key(); got != "sonarr:1" {
		t.Errorf("first item key = %q, want %q", got, "sonarr:1")
	}
	if got := snap.Items[1].Key(); got != "radarr:2" {
		t.Errorf("second item key = %q, want %q", got, "radarr:2")
	}
}

func TestWalkReadsEachArrsTagLabels(t *testing.T) {
	fs := &fakeSonarr{
		series: []sonarr.Series{{ID: 1, Title: "Alpha"}},
		files:  map[int][]sonarr.EpisodeFile{1: {epFile(1, "PMR")}},
		tags:   []arrapi.Tag{{ID: 2, Label: "keep"}, {ID: 1, Label: "anime"}},
	}
	t.Run("with no filter set, every walked arr's labels, sorted", func(t *testing.T) {
		fr := &fakeRadarr{movies: []radarr.Movie{{ID: 2, Title: "Movie"}}, tags: []arrapi.Tag{}}
		w := NewWalker(&Config{Sonarr: onePass{fs}, Radarr: fr, Logger: discardLogger()})
		snap, err := w.Walk(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		if got := snap.ArrTags[library.ArrSonarr]; !slices.Equal(got, []string{"anime", "keep"}) {
			t.Errorf("sonarr tags = %v", got)
		}
		if got, ok := snap.ArrTags[library.ArrRadarr]; !ok || got == nil || len(got) != 0 {
			t.Errorf("radarr tags = %v, %t, want an empty read list", got, ok)
		}
	})
	t.Run("a failed read with no filter set leaves that arr out and walks", func(t *testing.T) {
		fr := &fakeRadarr{movies: []radarr.Movie{{ID: 2, Title: "Movie"}}, tagErr: errors.New("tag endpoint unavailable")}
		w := NewWalker(&Config{Sonarr: onePass{fs}, Radarr: fr, Logger: discardLogger()})
		snap, err := w.Walk(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		if _, ok := snap.ArrTags[library.ArrRadarr]; ok || len(snap.Items) != 2 {
			t.Errorf("tags = %v, items %d; want no radarr list and both items", snap.ArrTags, len(snap.Items))
		}
	})
	t.Run("with a filter set, the read that resolves it", func(t *testing.T) {
		w := NewWalker(&Config{Sonarr: onePass{fs}, Logger: discardLogger(), ExcludeTags: []string{"anime"}})
		snap, err := w.Walk(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		if got := snap.ArrTags[library.ArrSonarr]; !slices.Equal(got, []string{"anime", "keep"}) {
			t.Errorf("sonarr tags = %v", got)
		}
	})
}

// TestIsDualAudio pins dual audio as two distinct languages among arrapi's
// normalized track languages, which never hold "und" or "".
func TestIsDualAudio(t *testing.T) {
	tests := []struct {
		name string
		in   []string
		want bool
	}{
		{"two languages", []string{"jpn", "eng"}, true},
		{"one language on two tracks", []string{"jpn", "jpn"}, false},
		{"one track", []string{"jpn"}, false},
		{"no tagged track", []string{}, false},
		{"nil", nil, false},
		{"a one-stream eng file", []string{"eng"}, false},
		{"a second language after a repeat", []string{"jpn", "jpn", "eng"}, true},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := isDualAudio(tc.in); got != tc.want {
				t.Errorf("isDualAudio(%q) = %v, want %v", tc.in, got, tc.want)
			}
		})
	}
}

func TestKeepByTags(t *testing.T) {
	set := func(ids ...int) map[int]struct{} {
		m := make(map[int]struct{}, len(ids))
		for _, id := range ids {
			m[id] = struct{}{}
		}
		return m
	}
	tests := []struct {
		name             string
		include, exclude map[int]struct{}
		itemTags         []int
		want             bool
	}{
		{"no filters keeps all", nil, nil, []int{1}, true},
		{"include match kept", set(2), nil, []int{1, 2}, true},
		{"include miss dropped", set(9), nil, []int{1}, false},
		{"exclude match dropped", nil, set(5), []int{5}, false},
		{"exclude miss kept", nil, set(5), []int{1}, true},
		{"exclude wins over include", set(2), set(5), []int{2, 5}, false},
		{"configured include with no resolved IDs drops all", map[int]struct{}{}, nil, []int{1}, false},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := keepByTags(tc.itemTags, tc.include, tc.exclude); got != tc.want {
				t.Errorf("keepByTags(%v) = %v, want %v", tc.itemTags, got, tc.want)
			}
		})
	}
}

// boundedSonarr blocks each EpisodeFiles until released, recording the peak
// number of simultaneous in-flight fetches so a test can prove the walker
// bounds concurrency at episodeConcurrency.
type boundedSonarr struct {
	started   chan int
	release   chan struct{}
	series    []sonarr.Series
	mu        sync.Mutex
	active    int
	maxActive int
}

func (f *boundedSonarr) Series(context.Context) ([]sonarr.Series, error) {
	return airedByDefault(f.series), nil
}

func (f *boundedSonarr) EpisodeFiles(ctx context.Context, seriesID int) ([]sonarr.EpisodeFile, error) {
	f.mu.Lock()
	f.active++
	if f.active > f.maxActive {
		f.maxActive = f.active
	}
	f.mu.Unlock()
	defer func() {
		f.mu.Lock()
		f.active--
		f.mu.Unlock()
	}()

	select {
	case f.started <- seriesID:
	case <-ctx.Done():
		return nil, ctx.Err()
	}
	select {
	case <-f.release:
		return []sonarr.EpisodeFile{epFile(1, "PMR")}, nil
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

func (*boundedSonarr) Episodes(context.Context, int) ([]sonarr.Episode, error) {
	return nil, nil
}

func (*boundedSonarr) Tags(context.Context) ([]arrapi.Tag, error) {
	return nil, nil
}

func (f *boundedSonarr) max() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.maxActive
}

func TestWalkSonarrBoundsEpisodeFetchConcurrency(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		seriesCount := episodeConcurrency + 3
		fs := &boundedSonarr{
			started: make(chan int, seriesCount),
			release: make(chan struct{}, seriesCount),
		}
		for id := 1; id <= seriesCount; id++ {
			fs.series = append(fs.series, sonarr.Series{ID: id, Title: "Series"})
		}
		w := NewWalker(&Config{Sonarr: onePass{fs}, Logger: discardLogger()})

		done := make(chan error, 1)
		go func() {
			snap, err := w.Walk(t.Context())
			if err == nil && len(snap.Items) != seriesCount {
				err = errors.New("walk returned the wrong item count")
			}
			done <- err
		}()

		synctest.Wait()
		if got := len(fs.started); got != episodeConcurrency {
			t.Fatalf("started episode fetches = %d, want %d before release", got, episodeConcurrency)
		}
		if got := fs.max(); got != episodeConcurrency {
			t.Fatalf("max concurrent episode fetches = %d, want %d", got, episodeConcurrency)
		}

		fs.release <- struct{}{}
		synctest.Wait()
		if got := len(fs.started); got != episodeConcurrency+1 {
			t.Fatalf("started episode fetches after one release = %d, want %d", got, episodeConcurrency+1)
		}

		for range seriesCount - 1 {
			fs.release <- struct{}{}
		}
		synctest.Wait()
		if err := <-done; err != nil {
			t.Fatalf("Walk: %v", err)
		}
		if got := fs.max(); got > episodeConcurrency {
			t.Fatalf("max concurrent episode fetches = %d, want <= %d", got, episodeConcurrency)
		}
	})
}

// cancelingSonarr cancels the walk context from inside EpisodeFiles,
// simulating a shutdown/timeout during the episode fetch.
type cancelingSonarr struct {
	cancel context.CancelFunc
	series []sonarr.Series
}

func (f *cancelingSonarr) Series(context.Context) ([]sonarr.Series, error) {
	return airedByDefault(f.series), nil
}

func (f *cancelingSonarr) EpisodeFiles(ctx context.Context, _ int) ([]sonarr.EpisodeFile, error) {
	f.cancel()
	<-ctx.Done()
	return nil, ctx.Err()
}

func (*cancelingSonarr) Episodes(context.Context, int) ([]sonarr.Episode, error) {
	return nil, nil
}

func (*cancelingSonarr) Tags(context.Context) ([]arrapi.Tag, error) {
	return nil, nil
}

func TestWalkSonarrEpisodeCancellationIsFatalWithoutWarn(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	fs := &cancelingSonarr{
		series: []sonarr.Series{{ID: 1, Title: "Alpha"}},
		cancel: cancel,
	}
	logger, rec := capture.New()
	w := NewWalker(&Config{Sonarr: onePass{fs}, Logger: logger})

	_, err := w.Walk(ctx)
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("Walk error = %v, want context.Canceled", err)
	}
	if rec.CountLevel(slog.LevelWarn, "") > 0 {
		t.Fatal("Walk logged a warning for context cancellation; want cancellation treated as shutdown, not an arr fault")
	}
}

// fakeRadarr is a scripted RadarrClient.
type fakeRadarr struct {
	listErr error
	tagErr  error
	movies  []radarr.Movie
	tags    []arrapi.Tag
}

func (f *fakeRadarr) Movies(context.Context) ([]radarr.Movie, error) {
	return f.movies, f.listErr
}

func (f *fakeRadarr) Tags(context.Context) ([]arrapi.Tag, error) {
	return f.tags, f.tagErr
}

func (*fakeRadarr) Binding() *callgate.Binding { return testBinding() }

func TestWalkRadarrAppliesExcludeTagsAndBuildsMovieItem(t *testing.T) {
	fr := &fakeRadarr{
		movies: []radarr.Movie{
			{
				ID:              10,
				Title:           "Kept Movie",
				IDs:             radarr.ExternalIDs{IMDb: "tt0000010", TMDB: 1234},
				Year:            2024,
				Tags:            []int{1},
				AlternateTitles: []string{"Alt Movie", "   "},
				HasFile:         true,
				File: &radarr.MovieFile{
					ReleaseGroup: "PMR",
					SceneName:    "[PMR] Kept Movie (2024) [1080p][x265][Dual Audio]",
					MediaInfo:    &arrapi.MediaInfo{VideoCodec: "HEVC", AudioLanguages: []string{"jpn", "eng"}},
				},
			},
			{ID: 20, Title: "Dropped Movie", Tags: []int{9}, HasFile: true, File: &radarr.MovieFile{ReleaseGroup: "Other"}},
		},
		tags: []arrapi.Tag{{ID: 9, Label: "skip"}},
	}
	w := NewWalker(&Config{Radarr: fr, ExcludeTags: []string{"skip"}, RadarrURL: "https://radarr.example", Logger: discardLogger()})

	snap, err := w.Walk(t.Context())
	if err != nil {
		t.Fatalf("Walk: %v", err)
	}
	if len(snap.Items) != 1 {
		t.Fatalf("items = %+v, want only the movie without the excluded tag", snap.Items)
	}
	item := snap.Items[0]
	if item.Arr != ArrRadarr || item.ArrID != 10 || item.Title != "Kept Movie" {
		t.Errorf("movie identity = %+v, want kept Radarr movie id 10", item)
	}
	if item.ArrURL != "https://radarr.example/movie/1234" {
		t.Errorf("ArrURL = %q, want Radarr deep link", item.ArrURL)
	}
	if !item.HasFile {
		t.Error("HasFile = false, want true")
	}
	if len(item.Groups) != 1 || item.Groups[0] != "pmr" {
		t.Errorf("Groups = %v, want [pmr]", item.Groups)
	}
	if item.Current.Group != "pmr" || item.Current.Codec != "x265" || item.Current.Resolution != "1080p" || !item.Current.DualAudio {
		t.Errorf("Current = %+v, want normalized pmr/x265/1080p dual-audio fingerprint", item.Current)
	}
	if len(item.AltTitles) != 1 || item.AltTitles[0] != "Alt Movie" {
		t.Errorf("AltTitles = %v, want only the non-empty alternate title", item.AltTitles)
	}
}

// TestWalkSonarrTagResolutionCancellationIsFatal proves that a context
// cancellation surfaced by the tag-list fetch aborts the whole walk rather
// than fail-opening the filter.
func TestWalkSonarrTagResolutionCancellationIsFatal(t *testing.T) {
	fs := &fakeSonarr{
		series: []sonarr.Series{{ID: 1, Title: "Alpha"}},
		tagErr: context.Canceled,
	}
	w := NewWalker(&Config{Sonarr: onePass{fs}, IncludeTags: []string{"anime"}, Logger: discardLogger()})
	if _, err := w.Walk(t.Context()); !errors.Is(err, context.Canceled) {
		t.Fatalf("Walk error = %v, want context.Canceled propagated from tag resolution", err)
	}
}

// TestWalkRadarrTagResolutionCancellationIsFatal is the Radarr-side counterpart:
// the Radarr walk previously had no post-resolution cancellation check, so a
// cancellation during tag resolution must now propagate.
func TestWalkRadarrTagResolutionCancellationIsFatal(t *testing.T) {
	fr := &fakeRadarr{
		movies: []radarr.Movie{{ID: 1, Title: "Movie"}},
		tagErr: context.Canceled,
	}
	w := NewWalker(&Config{Radarr: fr, ExcludeTags: []string{"skip"}, Logger: discardLogger()})
	if _, err := w.Walk(t.Context()); !errors.Is(err, context.Canceled) {
		t.Fatalf("Walk error = %v, want context.Canceled propagated from tag resolution", err)
	}
}

// TestWalkSonarrTagResolutionErrorFailsClosed proves an ordinary
// (non-cancellation) tag-resolution failure fails the whole walk (fail
// closed): silently disabling the filter would admit every item past the
// configured arr_tags scoping for the cycle.
func TestWalkSonarrTagResolutionErrorFailsClosed(t *testing.T) {
	boom := errors.New("arr tag lookup boom")
	fs := &fakeSonarr{
		series: []sonarr.Series{
			{ID: 1, Title: "Alpha", Tags: []int{1}},
			{ID: 2, Title: "Bravo", Tags: []int{2}},
		},
		files: map[int][]sonarr.EpisodeFile{
			1: {epFile(1, "PMR")},
			2: {epFile(1, "LostYears")},
		},
		tagErr: boom,
	}
	w := NewWalker(&Config{Sonarr: onePass{fs}, IncludeTags: []string{"anime"}, Logger: discardLogger()})
	_, err := w.Walk(t.Context())
	if !errors.Is(err, boom) {
		t.Fatalf("Walk error = %v, want the tag-resolution failure propagated (fail closed)", err)
	}
	// The tag list is fetched once for both label sets, so the error names the
	// arr_tags resolution step rather than a single label set.
	if !strings.Contains(err.Error(), "arr_tags") {
		t.Errorf("error = %q, want it to name the arr_tags resolution step", err.Error())
	}
}

// TestWalkSonarrTagResolutionLiveTimeoutFailsClosed pins the
// per-request-timeout contract: arrapi wraps each request in its own
// context.WithTimeout, so a DeadlineExceeded surfaced by the tag-list fetch
// while the walk context is still live is a real resolution failure and fails
// the walk closed like any other tag error.
func TestWalkSonarrTagResolutionLiveTimeoutFailsClosed(t *testing.T) {
	fs := &fakeSonarr{
		series: []sonarr.Series{{ID: 1, Title: "Alpha", Tags: []int{1}}},
		files:  map[int][]sonarr.EpisodeFile{1: {epFile(1, "PMR")}},
		tagErr: context.DeadlineExceeded,
	}
	w := NewWalker(&Config{Sonarr: onePass{fs}, IncludeTags: []string{"anime"}, Logger: discardLogger()})
	if _, err := w.Walk(t.Context()); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("Walk error = %v, want the live-context timeout propagated (fail closed)", err)
	}
}

// TestWalkSonarrSeriesItemAggregatesGroupsSeasonsAndFingerprint exercises the
// multi-episode aggregation seriesItem performs through the public Walk API: a
// series with four episode files across two seasons and two groups (pmr x3,
// lostyears x1) must expose the distinct groups, the mixed-group flag, the
// per-season group sets, and a Current fingerprint derived from the dominant
// group's episode MediaInfo (representative picks pmr, the most common group).
func TestWalkSonarrSeriesItemAggregatesGroupsSeasonsAndFingerprint(t *testing.T) {
	fs := &fakeSonarr{
		series: []sonarr.Series{{ID: 1, Title: "Multi", IDs: sonarr.ExternalIDs{TVDB: 555}, Year: 2023}},
		files: map[int][]sonarr.EpisodeFile{
			1: {
				{
					Season:       1,
					ReleaseGroup: "PMR",
					SceneName:    "[PMR] Multi S01E01 [1080p][x265]",
					MediaInfo:    &arrapi.MediaInfo{VideoCodec: "HEVC", AudioLanguages: []string{"jpn", "eng"}},
				},
				epFile(1, "PMR"),
				epFile(1, "LostYears"),
				epFile(2, "PMR"),
			},
		},
	}
	w := NewWalker(&Config{Sonarr: onePass{fs}, Logger: discardLogger()})

	snap, err := w.Walk(t.Context())
	if err != nil {
		t.Fatalf("Walk: %v", err)
	}
	if len(snap.Items) != 1 {
		t.Fatalf("items = %d, want 1", len(snap.Items))
	}
	it := snap.Items[0]

	if !slices.Equal(it.Groups, []string{"lostyears", "pmr"}) {
		t.Errorf("Groups = %v, want [lostyears pmr]", it.Groups)
	}
	if !slices.Equal(it.SeasonGroups[1], []string{"lostyears", "pmr"}) {
		t.Errorf("SeasonGroups[1] = %v, want [lostyears pmr]", it.SeasonGroups[1])
	}
	if !slices.Equal(it.SeasonGroups[2], []string{"pmr"}) {
		t.Errorf("SeasonGroups[2] = %v, want [pmr]", it.SeasonGroups[2])
	}
	// representative picks the dominant group (pmr: 3 files, lostyears: 1) and the
	// fingerprint is classified from that dominant file's episode MediaInfo.
	if it.Current.Group != "pmr" {
		t.Errorf("Current.Group = %q, want pmr (dominant group)", it.Current.Group)
	}
	if it.Current.Codec != "x265" || it.Current.Resolution != "1080p" || !it.Current.DualAudio {
		t.Errorf("Current = %+v, want x265/1080p/dual-audio from the episode MediaInfo", it.Current)
	}
}

func TestWalkSonarrSeriesWithNoFilesHasNoGroups(t *testing.T) {
	fs := &fakeSonarr{
		series: []sonarr.Series{{ID: 1, Title: "Monitored NoFiles", IDs: sonarr.ExternalIDs{TVDB: 42}}},
		// EpisodeFiles lists only episodes with files, so a fileless series
		// yields an empty list (the fetch itself succeeds).
		files: map[int][]sonarr.EpisodeFile{1: {}},
	}
	w := NewWalker(&Config{Sonarr: onePass{fs}, Logger: discardLogger()})

	snap, err := w.Walk(t.Context())
	if err != nil {
		t.Fatalf("Walk: %v", err)
	}
	if len(snap.Items) != 1 {
		t.Fatalf("items = %d, want 1", len(snap.Items))
	}
	it := snap.Items[0]
	if it.HasFile {
		t.Error("HasFile = true, want false for a series with no episode files")
	}
	if len(it.Groups) != 0 {
		t.Errorf("Groups = %v, want empty for a series with no files", it.Groups)
	}
	if it.SeasonGroups != nil {
		t.Errorf("SeasonGroups = %v, want nil for a series with no files", it.SeasonGroups)
	}
	if it.Current.Group != "" {
		t.Errorf("Current.Group = %q, want empty (fingerprint skipped for a fileless series, matching the fileless-movie shape)", it.Current.Group)
	}
}

// TestWalkNeverLogsAConfiguredTagValue pins the credential-safety property for
// the whole walk rather than for one message. A configured tag label reaches
// the app through ${VAR} expansion, so a config typo can place a secret there,
// and no diagnostic may echo one back into the log stream. Stated over every
// record and every attribute so a newly added line cannot reintroduce the leak
// under a different message.
func TestWalkNeverLogsAConfiguredTagValue(t *testing.T) {
	const sentinel = "sekrit-expanded-tag-9f8e7d"
	fs := &fakeSonarr{
		series: []sonarr.Series{
			{ID: 1, Title: "Kept", Tags: []int{7}},
		},
		files: map[int][]sonarr.EpisodeFile{
			1: {epFile(1, "PMR")},
		},
		tags: []arrapi.Tag{{ID: 7, Label: "anime"}},
	}
	logger, rec := capture.New()
	w := NewWalker(&Config{
		Sonarr:      onePass{fs},
		IncludeTags: []string{"anime", sentinel},
		ExcludeTags: []string{sentinel + "-excl"},
		Logger:      logger,
	})

	if _, err := w.Walk(t.Context()); err != nil {
		t.Fatalf("Walk: %v", err)
	}
	if len(rec.Records()) == 0 {
		t.Fatal("no records captured, so the assertion below would pass vacuously")
	}
	for _, r := range rec.Records() {
		if strings.Contains(r.Message, sentinel) {
			t.Errorf("record message %q carries a configured tag value", r.Message)
		}
		r.Attrs(func(a slog.Attr) bool {
			if v := a.Value.String(); strings.Contains(v, sentinel) {
				t.Errorf("record %q attr %s=%q carries a configured tag value", r.Message, a.Key, v)
			}
			return true
		})
	}
}

func TestWalkRadarrContextCancellationAfterListIsFatal(t *testing.T) {
	fr := &fakeRadarr{movies: []radarr.Movie{{ID: 1, Title: "Movie", HasFile: false}}}
	w := NewWalker(&Config{Radarr: fr, Logger: discardLogger()})

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := w.Walk(ctx); !errors.Is(err, context.Canceled) {
		t.Fatalf("Walk error = %v, want context.Canceled surfaced by the post-walk guard", err)
	}
}

func TestWalkRadarrMovieWithoutFileHasNoGroups(t *testing.T) {
	fr := &fakeRadarr{
		movies: []radarr.Movie{
			{ID: 10, Title: "No File Movie", IDs: radarr.ExternalIDs{TMDB: 99}, HasFile: false},
			{ID: 20, Title: "Flagged But Nil File", HasFile: true, File: nil},
		},
	}
	w := NewWalker(&Config{Radarr: fr, Logger: discardLogger()})

	snap, err := w.Walk(t.Context())
	if err != nil {
		t.Fatalf("Walk: %v", err)
	}
	if len(snap.Items) != 2 {
		t.Fatalf("items = %d, want 2", len(snap.Items))
	}
	for _, it := range snap.Items {
		if it.HasFile {
			t.Errorf("%s HasFile = true, want false for a movie with no file", it.Title)
		}
		if len(it.Groups) != 0 {
			t.Errorf("%s Groups = %v, want empty", it.Title, it.Groups)
		}
		if it.Current.Group != "" {
			t.Errorf("%s Current.Group = %q, want empty (fingerprint skipped for a fileless movie)", it.Title, it.Current.Group)
		}
	}
}

// TestWalkSonarrLogsLiveContextTimeout pins the per-request-timeout behavior:
// arrapi wraps each request in its own context.WithTimeout, so a slow
// EpisodeFiles surfaces as context.DeadlineExceeded while the walk context
// is still live. That is a real fetch failure, so the series becomes a Failed
// placeholder AND the per-series warning is logged with the series identity -
// not silently swallowed as shutdown noise. The walk as a whole still succeeds
// (a partial snapshot).
func TestWalkSonarrLogsLiveContextTimeout(t *testing.T) {
	fs := &fakeSonarr{
		series: []sonarr.Series{
			{ID: 1, Title: "Alpha"},
			{ID: 2, Title: "Bravo"},
		},
		files: map[int][]sonarr.EpisodeFile{
			1: {epFile(1, "PMR")},
		},
		epErr: map[int]error{2: context.DeadlineExceeded},
	}
	logger, rec := capture.New()
	w := NewWalker(&Config{Sonarr: onePass{fs}, Logger: logger})

	snap, err := w.Walk(t.Context())
	if err != nil {
		t.Fatalf("Walk returned error, want nil (a live-context per-request timeout is not fatal): %v", err)
	}
	if len(snap.Items) != 2 {
		t.Errorf("items = %d, want 2 (the timed-out series stays as a Failed placeholder)", len(snap.Items))
	}
	if !rec.Contains("sonarr episode fetch failed; series kept as failed placeholder") {
		t.Errorf("messages = %q, want a per-series episode-fetch-failed warning", rec.Messages())
	}
	if !rec.HasAttr("sonarr episode fetch failed; series kept as failed placeholder", "series", "Bravo") {
		t.Error("episode-fetch-failed warning does not name Bravo in its series attr")
	}
}

// TestWalkSonarrSilentOnContextCancel is the companion: when the walk context
// itself is cancelled (a shutdown/redeploy), a series whose fetch returns the
// cancellation is omitted WITHOUT a per-series warning (the walk-level
// cancellation is propagated by Walk instead), so a redeploy does not spam one
// warning per in-flight series.
func TestWalkSonarrSilentOnContextCancel(t *testing.T) {
	fs := &fakeSonarr{
		series: []sonarr.Series{{ID: 1, Title: "Alpha"}},
		epErr:  map[int]error{1: context.Canceled},
	}
	logger, rec := capture.New()
	w := NewWalker(&Config{Sonarr: onePass{fs}, Logger: logger})

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := w.Walk(ctx); err == nil {
		t.Fatal("Walk returned nil error, want the walk-context cancellation propagated")
	}
	if rec.Contains("sonarr episode fetch failed; series kept as failed placeholder") {
		t.Errorf("messages = %q, want no per-series warning on walk-context cancellation", rec.Messages())
	}
}

// TestWalkNoArrsWithNilLoggerReturnsEmptySnapshot pins the NewWalker nil-Logger
// default: a Config with no Logger (and no arrs) must produce a walker that
// walks without panicking and stamps the snapshot time.
func TestWalkNoArrsWithNilLoggerReturnsEmptySnapshot(t *testing.T) {
	w := NewWalker(&Config{})
	snap, err := w.Walk(t.Context())
	if err != nil {
		t.Fatalf("Walk with no arrs: %v", err)
	}
	if len(snap.Items) != 0 {
		t.Errorf("items = %d, want 0", len(snap.Items))
	}
	if snap.TakenAt.IsZero() {
		t.Error("TakenAt is zero, want the walk timestamp set")
	}
}

// TestWalkPreCancelledContextIsFatalWithNoArrs pins the final cancellation
// guard: even with both arr sides disabled (so neither side-specific helper
// runs its own ctx check), an already-cancelled context fails the walk instead
// of returning a snapshot mislabelled as complete.
func TestWalkPreCancelledContextIsFatalWithNoArrs(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	w := NewWalker(&Config{})
	snap, err := w.Walk(ctx)
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("Walk error = %v, want context.Canceled", err)
	}
	if len(snap.Items) != 0 || !snap.TakenAt.IsZero() {
		t.Errorf("snapshot = %+v, want the zero Snapshot on cancellation", snap)
	}
}

// TestWalkSonarrPartialFailureLogsAggregateSkipWarning asserts the aggregate
// "snapshot is partial" warning carries the skipped/kept counts when several
// series fail their episode fetch.
func TestWalkSonarrPartialFailureLogsAggregateSkipWarning(t *testing.T) {
	fs := &fakeSonarr{
		series: []sonarr.Series{
			{ID: 1, Title: "Alpha"},
			{ID: 2, Title: "Bravo"},
			{ID: 3, Title: "Charlie"},
		},
		files: map[int][]sonarr.EpisodeFile{
			1: {epFile(1, "PMR")},
		},
		epErr: map[int]error{
			2: errors.New("boom two"),
			3: errors.New("boom three"),
		},
	}
	logger, rec := capture.New()
	w := NewWalker(&Config{Sonarr: onePass{fs}, Logger: logger})
	snap, err := w.Walk(t.Context())
	if err != nil {
		t.Fatalf("Walk returned error, want nil (partial failure is not fatal): %v", err)
	}
	if len(snap.Items) != 3 {
		t.Errorf("items = %d, want 3 (one clean item plus two Failed placeholders)", len(snap.Items))
	}
	if !rec.Contains("snapshot is partial") {
		t.Fatalf("messages = %q, want an aggregate partial-snapshot warning", rec.Messages())
	}
	if !rec.HasAttr("snapshot is partial", "skipped", "2") {
		t.Error("partial-snapshot warning skipped attr != 2")
	}
	if !rec.HasAttr("snapshot is partial", "kept", "3") {
		t.Error("partial-snapshot warning kept attr != 3")
	}
}

// TestWalkSonarrRepresentativeTieBreaksToFirstFile pins the documented
// tie-break: when two groups are equally common on a series, the reported
// fingerprint comes from the FIRST such file, not the last.
func TestWalkSonarrRepresentativeTieBreaksToFirstFile(t *testing.T) {
	fs := &fakeSonarr{
		series: []sonarr.Series{{ID: 1, Title: "Tie"}},
		files: map[int][]sonarr.EpisodeFile{
			1: {
				{Season: 1, ReleaseGroup: "AAA", SceneName: "[AAA] Tie S01E01 [1080p][x265]"},
				{Season: 1, ReleaseGroup: "BBB", SceneName: "[BBB] Tie S01E02 [720p][x264]"},
			},
		},
	}
	w := NewWalker(&Config{Sonarr: onePass{fs}, Logger: discardLogger()})
	snap, err := w.Walk(t.Context())
	if err != nil {
		t.Fatalf("Walk: %v", err)
	}
	it := snap.Items[0]
	if it.Current.Group != "aaa" {
		t.Errorf("Current.Group = %q, want aaa (tie broken by the first file)", it.Current.Group)
	}
	if it.Current.Resolution != "1080p" || it.Current.Codec != "x265" {
		t.Errorf("Current = %+v, want the first file's 1080p/x265 fingerprint", it.Current)
	}
}

// TestWalkSonarrGroupLessEpisodeFileAggregatesAsNoGroup pins the NOGRP
// library-side fallback: a file with an empty ReleaseGroup aggregates as the
// comparable "nogrp" group (Groups, SeasonGroups, and the fingerprint) instead
// of vanishing from the comparison.
func TestWalkSonarrGroupLessEpisodeFileAggregatesAsNoGroup(t *testing.T) {
	fs := &fakeSonarr{
		series: []sonarr.Series{{ID: 1, Title: "GroupLess"}},
		files: map[int][]sonarr.EpisodeFile{
			1: {{
				Season:       1,
				ReleaseGroup: "",
				RelativePath: "Season 01/GroupLess S01E01 1080p.mkv",
			}},
		},
	}
	w := NewWalker(&Config{Sonarr: onePass{fs}, Logger: discardLogger()})
	snap, err := w.Walk(t.Context())
	if err != nil {
		t.Fatalf("Walk: %v", err)
	}
	it := snap.Items[0]
	if !it.HasFile {
		t.Error("HasFile = false, want true")
	}
	if !slices.Equal(it.Groups, []string{"nogrp"}) {
		t.Errorf("Groups = %v, want [nogrp] (group-less file compares as NOGRP)", it.Groups)
	}
	if !slices.Equal(it.SeasonGroups[1], []string{"nogrp"}) {
		t.Errorf("SeasonGroups[1] = %v, want [nogrp]", it.SeasonGroups[1])
	}
	if it.Current.Group != "nogrp" {
		t.Errorf("Current.Group = %q, want nogrp", it.Current.Group)
	}
	if it.Current.Resolution != "1080p" {
		t.Errorf("Current.Resolution = %q, want 1080p (classified from the relative path)", it.Current.Resolution)
	}
}

// TestWalkSonarrSeriesItemCarriesIdentityFieldsAndDeepLink pins the identity
// fields seriesItem copies from the arr record - the IDs and titles the
// matcher keys on (byTvdb/byTmdb/title fallback) - plus the Sonarr web deep
// link built from SonarrURL and the series title slug.
func TestWalkSonarrSeriesItemCarriesIdentityFieldsAndDeepLink(t *testing.T) {
	fs := &fakeSonarr{
		series: []sonarr.Series{{
			ID:              7,
			Title:           "Ident",
			TitleSlug:       "ident-slug",
			IDs:             sonarr.ExternalIDs{TVDB: 555, TMDB: 777, IMDb: "tt0000555"},
			Year:            2023,
			AlternateTitles: []string{"Alt Ident", "   ", " Alt Ident ", "Alt Two", "Alt Ident"},
		}},
		files: map[int][]sonarr.EpisodeFile{
			7: {epFile(1, "PMR")},
		},
	}
	w := NewWalker(&Config{Sonarr: onePass{fs}, SonarrURL: "https://sonarr.example", Logger: discardLogger()})

	snap, err := w.Walk(t.Context())
	if err != nil {
		t.Fatalf("Walk: %v", err)
	}
	if len(snap.Items) != 1 {
		t.Fatalf("items = %d, want 1", len(snap.Items))
	}
	it := snap.Items[0]
	if it.Arr != ArrSonarr || it.ArrID != 7 || it.Title != "Ident" {
		t.Errorf("identity = arr %q id %d title %q, want sonarr/7/Ident", it.Arr, it.ArrID, it.Title)
	}
	if it.TvdbID != 555 || it.TmdbID != 777 || it.Year != 2023 {
		t.Errorf("ids = tvdb %d tmdb %d year %d, want 555/777/2023", it.TvdbID, it.TmdbID, it.Year)
	}
	if !slices.Equal(it.AltTitles, []string{"Alt Ident", "Alt Two"}) {
		t.Errorf("AltTitles = %q, want the distinct non-empty alternate titles, trimmed, in first-seen order", it.AltTitles)
	}
	if it.ArrURL != "https://sonarr.example/series/ident-slug" {
		t.Errorf("ArrURL = %q, want the Sonarr /series/{titleSlug} deep link", it.ArrURL)
	}
}

// TestWalkCleanSonarrWalkIsNotPartial pins the negative side of the
// Snapshot.Partial producer contract: a walk where every kept series fetches
// its episodes successfully must publish Partial=false, so the diff's
// partial-suppression logic is not permanently engaged. It also pins the log
// contract's negative side: a zero-failure walk logs NO warning, so the
// aggregate partial-snapshot warn gate (failed > 0) cannot silently invert
// to fire on every healthy cycle.
func TestWalkCleanSonarrWalkIsNotPartial(t *testing.T) {
	fs := &fakeSonarr{
		series: []sonarr.Series{{ID: 1, Title: "Alpha"}},
		files: map[int][]sonarr.EpisodeFile{
			1: {epFile(1, "PMR")},
		},
	}
	logger, rec := capture.New()
	w := NewWalker(&Config{Sonarr: onePass{fs}, Logger: logger})
	snap, err := w.Walk(t.Context())
	if err != nil {
		t.Fatalf("Walk: %v", err)
	}
	if snap.Partial {
		t.Error("Snapshot.Partial = true, want false for a clean walk with no skipped series")
	}
	if rec.CountLevel(slog.LevelWarn, "") > 0 {
		t.Errorf("clean walk logged a warning, want none (no partial-snapshot warning with zero failures); messages = %q", rec.Messages())
	}
}

// budgetSonarr blocks each EpisodeFiles until released, then fails it, so a
// test can trip the walk failure budget one fetch at a time and observe how
// many fetches ever started.
type budgetSonarr struct {
	started chan int
	release chan struct{}
	series  []sonarr.Series
}

func (f *budgetSonarr) Series(context.Context) ([]sonarr.Series, error) {
	return airedByDefault(f.series), nil
}

func (f *budgetSonarr) EpisodeFiles(ctx context.Context, seriesID int) ([]sonarr.EpisodeFile, error) {
	select {
	case f.started <- seriesID:
	case <-ctx.Done():
		return nil, ctx.Err()
	}
	select {
	case <-f.release:
		return nil, errors.New("sonarr down")
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

func (*budgetSonarr) Episodes(context.Context, int) ([]sonarr.Episode, error) {
	return nil, nil
}

func (*budgetSonarr) Tags(context.Context) ([]arrapi.Tag, error) {
	return nil, nil
}

// TestWalkSonarrBudgetTripSkipsQueuedFetches pins the cancel-on-budget behavior
// of readMissing: once maxFailuresInARow fetches in a row have failed the fan-out
// context is cancelled, so queued series never reach EpisodeFiles. Exactly
// episodeConcurrency fetches start up front and each released failure lets one
// more start except the last, which trips the budget, so the total started is
// episodeConcurrency + maxFailuresInARow - 1. Without the cancel an extra
// fetch blocks forever, which synctest reports as a durable deadlock.
func TestWalkSonarrBudgetTripSkipsQueuedFetches(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		seriesCount := episodeConcurrency + maxFailuresInARow + 10
		fs := &budgetSonarr{
			started: make(chan int, seriesCount),
			release: make(chan struct{}),
		}
		for id := 1; id <= seriesCount; id++ {
			fs.series = append(fs.series, sonarr.Series{ID: id, Title: "Series"})
		}
		w := NewWalker(&Config{Sonarr: onePass{fs}, Logger: discardLogger()})

		done := make(chan error, 1)
		go func() {
			_, err := w.Walk(t.Context())
			done <- err
		}()

		synctest.Wait()
		if got := len(fs.started); got != episodeConcurrency {
			t.Fatalf("started episode fetches = %d, want %d before any release", got, episodeConcurrency)
		}

		// Fail exactly maxFailuresInARow fetches, one at a time.
		for range maxFailuresInARow {
			fs.release <- struct{}{}
			synctest.Wait()
		}

		err := <-done
		if err == nil || !strings.Contains(err.Error(), "failure budget") {
			t.Fatalf("Walk error = %v, want the walk failure budget error", err)
		}
		want := episodeConcurrency + maxFailuresInARow - 1
		if got := len(fs.started); got != want {
			t.Errorf("started episode fetches = %d, want %d (queued series skipped after the budget trip)", got, want)
		}
	})
}

func TestWalkSonarrExactBudgetFailureCountFailsWalk(t *testing.T) {
	fs := &fakeSonarr{files: map[int][]sonarr.EpisodeFile{}, epErr: map[int]error{}}
	total := episodeFailureBudget + 1
	for id := 1; id <= total; id++ {
		fs.series = append(fs.series, sonarr.Series{ID: id, Title: "Series"})
		if id <= episodeFailureBudget {
			fs.epErr[id] = errors.New("sonarr down")
		} else {
			fs.files[id] = []sonarr.EpisodeFile{epFile(1, "PMR")}
		}
	}
	w := NewWalker(&Config{Sonarr: onePass{fs}, Logger: discardLogger()})
	snap, err := w.Walk(t.Context())
	if err == nil || !strings.Contains(err.Error(), "failure budget") {
		t.Errorf("Walk error = %v, want the walk failure budget error", err)
	}
	if len(snap.Items) != 0 {
		t.Errorf("items = %d, want the zero Snapshot on a budget failure", len(snap.Items))
	}
}

// TestWalkSonarrZeroKeptSeriesSucceeds pins the empty-library boundary of the
// total-failure rule: a Sonarr side whose kept series set is empty (an empty
// arr library, or every series dropped by the tag filters) walks clean -
// zero kept with zero failures is not a total episode-fetch outage, so the
// walk succeeds with an empty, non-partial snapshot instead of tripping the
// "all kept series failed" guard.
func TestWalkSonarrZeroKeptSeriesSucceeds(t *testing.T) {
	t.Run("empty series list", func(t *testing.T) {
		fs := &fakeSonarr{}
		w := NewWalker(&Config{Sonarr: onePass{fs}, Logger: discardLogger()})
		snap, err := w.Walk(t.Context())
		if err != nil {
			t.Fatalf("Walk with an empty Sonarr library: %v", err)
		}
		if len(snap.Items) != 0 || snap.Partial {
			t.Errorf("snapshot = %+v, want empty and not partial", snap)
		}
	})
	t.Run("all series dropped by the include filter", func(t *testing.T) {
		fs := &fakeSonarr{
			series: []sonarr.Series{{ID: 1, Title: "Dropped", Tags: []int{3}}},
			tags:   []arrapi.Tag{{ID: 7, Label: "anime"}},
		}
		w := NewWalker(&Config{Sonarr: onePass{fs}, IncludeTags: []string{"anime"}, Logger: discardLogger()})
		snap, err := w.Walk(t.Context())
		if err != nil {
			t.Fatalf("Walk with every series tag-filtered out: %v", err)
		}
		if len(snap.Items) != 0 || snap.Partial {
			t.Errorf("snapshot = %+v, want empty and not partial", snap)
		}
	})
}

// TestWalkSonarrEpisodeFailureRedactsErrorURL pins the credential boundary of
// the recoverable per-series warning: a *url.Error-shaped error embeds the
// full request URL with any userinfo, and the warning carries its class only.
func TestWalkSonarrEpisodeFailureRedactsErrorURL(t *testing.T) {
	transportErr := &url.Error{
		Op:  "Get",
		URL: "http://user:LEAK-SENTINEL@sonarr:8989/api/v3/episodefile?seriesId=1",
		Err: errors.New("connection refused"),
	}
	fs := &fakeSonarr{
		series: []sonarr.Series{
			{ID: 1, Title: "Alpha"},
			{ID: 2, Title: "Bravo"},
		},
		files: map[int][]sonarr.EpisodeFile{
			2: {epFile(1, "PMR")},
		},
		epErr: map[int]error{1: transportErr},
	}
	logger, rec := capture.New()
	w := NewWalker(&Config{Sonarr: onePass{fs}, Logger: logger})

	if _, err := w.Walk(t.Context()); err != nil {
		t.Fatalf("Walk returned error, want a successful partial walk: %v", err)
	}
	if !rec.HasAttr("sonarr episode fetch failed; series kept as failed placeholder", "class", "arr_unreachable") {
		t.Errorf("episode-fetch-failed warning does not carry the transport error's class; records = %+v", rec.Records())
	}
	for _, r := range rec.Records() {
		r.Attrs(func(a slog.Attr) bool {
			if strings.Contains(a.Value.String(), "LEAK-SENTINEL") {
				t.Errorf("captured record %q attr %q leaks the userinfo credential", r.Message, a.Key)
			}
			return true
		})
	}
}

// TestWalkSonarrEpisodeFailureSanitizesTitle pins the log-injection boundary
// of the same warning: the upstream Sonarr series title passes through
// textsafe.Sanitize before landing in the series attribute, so terminal
// escapes and bidi overrides cannot forge log content.
func TestWalkSonarrEpisodeFailureSanitizesTitle(t *testing.T) {
	const rawTitle = "Frieren\x1b[2J \u202egpj.exe"
	fs := &fakeSonarr{
		series: []sonarr.Series{
			{ID: 1, Title: rawTitle},
			{ID: 2, Title: "Healthy"},
		},
		files: map[int][]sonarr.EpisodeFile{
			2: {epFile(1, "PMR")},
		},
		epErr: map[int]error{1: errors.New("episode fetch boom")},
	}
	logger, rec := capture.New()
	w := NewWalker(&Config{Sonarr: onePass{fs}, Logger: logger})

	if _, err := w.Walk(t.Context()); err != nil {
		t.Fatalf("Walk returned error, want a successful partial walk: %v", err)
	}
	if !rec.HasAttr("sonarr episode fetch failed; series kept as failed placeholder", "series", "Frieren [2J  gpj.exe") {
		t.Errorf("episode-fetch-failed warning does not carry the sanitized series title; records = %+v", rec.Records())
	}
}

// walkLog records, in order, each side WalkSides starts and each Radarr
// list read.
type walkLog struct{ events []string }

func (l *walkLog) starting(arr string) { l.events = append(l.events, "start "+arr) }

type loggedRadarr struct {
	*fakeRadarr
	log *walkLog
}

func (r loggedRadarr) Movies(ctx context.Context) ([]radarr.Movie, error) {
	r.log.events = append(r.log.events, "radarr movies")
	return r.fakeRadarr.Movies(ctx)
}

// TestWalkSidesNamesEachSideItStarts: WalkSides tells its caller each
// enabled side as that side's walk begins, a failing side included, so a
// pass can mark the arr it walks.
func TestWalkSidesNamesEachSideItStarts(t *testing.T) {
	cause := errors.New("connect: connection refused")
	for name, tc := range map[string]struct {
		sonarr SonarrClient
		radarr *fakeRadarr
		want   []string
	}{
		"both arrs": {
			sonarr: onePass{&fakeSonarr{series: []sonarr.Series{{ID: 1, Title: "Frieren"}}}}, radarr: &fakeRadarr{},
			want: []string{"start sonarr", "start radarr", "radarr movies"},
		},
		"a failing sonarr": {
			sonarr: onePass{&fakeSonarr{listErr: cause}}, radarr: &fakeRadarr{},
			want: []string{"start sonarr", "start radarr", "radarr movies"},
		},
		"radarr alone": {radarr: &fakeRadarr{}, want: []string{"start radarr", "radarr movies"}},
		"sonarr alone": {sonarr: onePass{&fakeSonarr{}}, want: []string{"start sonarr"}},
	} {
		t.Run(name, func(t *testing.T) {
			log := &walkLog{}
			cfg := Config{Sonarr: tc.sonarr, Logger: discardLogger()}
			if tc.radarr != nil {
				cfg.Radarr = loggedRadarr{tc.radarr, log}
			}
			if _, _, err := NewWalker(&cfg).WalkSides(t.Context(), log.starting); err != nil {
				t.Fatalf("WalkSides: %v", err)
			}
			if !slices.Equal(log.events, tc.want) {
				t.Errorf("events = %v, want %v", log.events, tc.want)
			}
		})
	}
	t.Run("a nil callback is no call", func(t *testing.T) {
		w := NewWalker(&Config{Radarr: &fakeRadarr{}, Logger: discardLogger()})
		if _, _, err := w.WalkSides(t.Context(), nil); err != nil {
			t.Fatalf("WalkSides: %v", err)
		}
	})
}

// TestWalkSidesNamesTheFailedSide: a side whose list fails is one
// SideFailure naming that arr, its Err unwrapping to the cause, beside the
// other side's items; a cancelled walk answers the context's error.
func TestWalkSidesNamesTheFailedSide(t *testing.T) {
	cause := errors.New("connect: connection refused")
	frieren := sonarr.Series{ID: 1, Title: "Frieren"}
	film := radarr.Movie{ID: 2, Title: "Film"}
	tests := []struct {
		name    string
		cfg     Config
		wantArr string
		kept    string
	}{
		{
			name:    "sonarr",
			cfg:     Config{Sonarr: onePass{&fakeSonarr{listErr: cause}}, Radarr: &fakeRadarr{movies: []radarr.Movie{film}}},
			wantArr: ArrSonarr, kept: ArrRadarr,
		},
		{
			name:    "radarr",
			cfg:     Config{Sonarr: onePass{&fakeSonarr{series: []sonarr.Series{frieren}}}, Radarr: &fakeRadarr{listErr: cause}},
			wantArr: ArrRadarr, kept: ArrSonarr,
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			tc.cfg.Logger = discardLogger()
			snap, failures, err := NewWalker(&tc.cfg).WalkSides(t.Context(), nil)
			if err != nil {
				t.Fatalf("WalkSides error = %v, want only the side's failure", err)
			}
			if len(failures) != 1 || failures[0].Arr != tc.wantArr || !errors.Is(failures[0].Err, cause) {
				t.Errorf("failures = %+v, want one %s failure unwrapping to the cause", failures, tc.wantArr)
			}
			if len(snap.Items) != 1 || snap.Items[0].Arr != tc.kept {
				t.Errorf("snapshot items = %+v, want the one %s item", snap.Items, tc.kept)
			}
		})
	}
	t.Run("cancelled", func(t *testing.T) {
		ctx, cancel := context.WithCancel(t.Context())
		cancel()
		w := NewWalker(&Config{Sonarr: onePass{&fakeSonarr{series: []sonarr.Series{frieren}}}, Logger: discardLogger()})
		snap, _, err := w.WalkSides(ctx, nil)
		if !errors.Is(err, context.Canceled) || len(snap.Items) != 0 {
			t.Errorf("cancelled WalkSides = %d items, error %v; want none and the context's error", len(snap.Items), err)
		}
	})
}

// TestWalkSonarrDeadIncludeTagFilterWarnsAndEmptiesSide pins the dead-filter
// outcome: when no configured include label resolves to an arr tag, the non-nil
// empty id set makes keepByTags drop every item, so the side would otherwise
// contribute zero items while the cycle still read healthy. The signal is the
// OUTCOME warning, not a label-resolution check -- an
// unresolved label is not itself reported, because an exclude label that
// resolves to nothing drops nothing and an include label with a working sibling
// just narrows the watch set the operator asked to narrow.
func TestWalkSonarrDeadIncludeTagFilterWarnsAndEmptiesSide(t *testing.T) {
	fs := &fakeSonarr{
		series: []sonarr.Series{{ID: 1, Title: "Alpha", Tags: []int{7}}},
		files:  map[int][]sonarr.EpisodeFile{1: {epFile(1, "PMR")}},
		tags:   []arrapi.Tag{{ID: 7, Label: "anime"}},
	}
	logger, rec := capture.New()
	w := NewWalker(&Config{Sonarr: onePass{fs}, IncludeTags: []string{"nope", "also-nope"}, Logger: logger})

	snap, err := w.Walk(t.Context())
	if err != nil {
		t.Fatalf("Walk: %v", err)
	}
	if len(snap.Items) != 0 {
		t.Errorf("items = %+v, want none (an include set resolving to zero ids admits nothing)", snap.Items)
	}
	const msg = "arr_tags filtering kept no items from a non-empty arr library; this side contributes nothing this cycle"
	if n := rec.CountExact(msg); n != 1 {
		t.Fatalf("kept-no-items warnings = %d, want exactly 1; messages = %q", n, rec.Messages())
	}
	if !rec.HasAttr(msg, "arr", ArrSonarr) {
		t.Errorf("kept-no-items warning does not name %s in its arr attr", ArrSonarr)
	}
	if rec.CountExact("configured tags matched no arr tag") != 0 {
		t.Error("an unresolved configured label is reported; it breaks nothing and must stay silent")
	}
	for _, r := range rec.Records() {
		r.Attrs(func(a slog.Attr) bool {
			if v := a.Value.String(); v == "nope" || v == "also-nope" {
				t.Errorf("record %q attr %q emits a configured tag VALUE (%q); no diagnostic may echo a label", r.Message, a.Key, v)
			}
			return true
		})
	}
}

// TestWalkRadarrMissingFilePayloadWarns pins both halves of the degradation
// handling for a Radarr movie that reports HasFile with no MovieFile payload:
// the item is kept as a library placeholder (not comparable, so the compare and
// the diff scope it out instead of reading a false no-file state), and the
// aggregate WARN names the count so the operator can re-scan. A movie that is
// honestly fileless must be neither counted nor turned into a placeholder, and
// the snapshot stays complete - this is a per-item data defect, not a walk that
// failed to read the library.
func TestWalkRadarrMissingFilePayloadWarns(t *testing.T) {
	fr := &fakeRadarr{movies: []radarr.Movie{
		{ID: 10, Title: "Flagged But Nil File", HasFile: true, File: nil},
		{ID: 20, Title: "Honestly Fileless", HasFile: false},
		{ID: 30, Title: "With File", HasFile: true, File: &radarr.MovieFile{ReleaseGroup: "PMR"}},
	}}
	logger, rec := capture.New()
	w := NewWalker(&Config{Radarr: fr, Logger: logger})

	snap, err := w.Walk(t.Context())
	if err != nil {
		t.Fatalf("Walk: %v", err)
	}
	if len(snap.Items) != 3 {
		t.Fatalf("items = %d, want 3 (a payload-less movie is kept, not dropped)", len(snap.Items))
	}
	if f := snap.FetchFailures; !snap.Partial || len(f) != 1 || f[0].Arr != library.ArrRadarr || f[0].ArrID != 10 {
		t.Errorf("partial %t with the failures %+v, want a partial walk that names movie 10", snap.Partial, f)
	} else if class, ok := Classify(f[0].Err); !ok || class.Code != FailureBadAnswer {
		t.Errorf("the failure's class = %+v, want %s", class, FailureBadAnswer)
	}
	comparable := map[int]bool{}
	for i := range snap.Items {
		comparable[snap.Items[i].ArrID] = snap.Items[i].Comparable()
	}
	if comparable[10] {
		t.Error("the payload-less movie is comparable; its file state is missing, not empty, so the compare would resolve its prior finding")
	}
	if !comparable[20] || !comparable[30] {
		t.Errorf("comparable = %v, want the honestly fileless (20) and the with-file (30) movies comparable", comparable)
	}
	const msg = "radarr movies report a file but carry no file payload; they are kept as placeholders with no comparable file state - re-scan those movies in Radarr"
	if n := rec.CountExact(msg); n != 1 {
		t.Fatalf("no-payload warnings = %d, want exactly 1; messages = %q", n, rec.Messages())
	}
	if !rec.HasAttr(msg, "movies", "1") {
		v, _ := rec.AttrValue(msg, "movies")
		t.Errorf("no-payload warning movies attr = %q, want 1 (only the payload-less movie counts)", v)
	}
	if !rec.HasAttr(msg, "ids", "[10]") {
		v, _ := rec.AttrValue(msg, "ids")
		t.Errorf("no-payload warning ids attr = %q, want the movie named", v)
	}
	if !rec.HasAttr(msg, "kept", "3") {
		v, _ := rec.AttrValue(msg, "kept")
		t.Errorf("no-payload warning kept attr = %q, want 3", v)
	}
}

// TestWalkRadarrCleanWalkLogsNoPayloadWarning is the negative side: a Radarr
// side whose every movie is honest logs no degradation warning, so the gate
// cannot invert to fire on every healthy cycle.
func TestWalkRadarrCleanWalkLogsNoPayloadWarning(t *testing.T) {
	fr := &fakeRadarr{movies: []radarr.Movie{
		{ID: 10, Title: "With File", HasFile: true, File: &radarr.MovieFile{ReleaseGroup: "PMR"}},
		{ID: 20, Title: "Fileless", HasFile: false},
	}}
	logger, rec := capture.New()
	w := NewWalker(&Config{Radarr: fr, Logger: logger})

	if _, err := w.Walk(t.Context()); err != nil {
		t.Fatalf("Walk: %v", err)
	}
	const msg = "radarr movies report a file but carry no file payload; they are kept as placeholders with no comparable file state - re-scan those movies in Radarr"
	if n := rec.CountExact(msg); n != 0 {
		t.Errorf("clean radarr walk logged %d no-payload warnings, want none; messages = %q", n, rec.Messages())
	}
}

// TestWalkCompleteLogReportsConfiguredArrSides pins the two independent
// configured-side booleans on the walk-completion record: it is the
// operator-visible account of WHICH arr supplied the snapshot, so an inversion
// or a collapse of one side onto the other must fail here.
func TestWalkCompleteLogReportsConfiguredArrSides(t *testing.T) {
	tests := map[string]struct {
		cfg        Config
		wantSonarr string
		wantRadarr string
	}{
		"sonarr only": {
			cfg:        Config{Sonarr: onePass{&fakeSonarr{}}},
			wantSonarr: "true",
			wantRadarr: "false",
		},
		"radarr only": {
			cfg:        Config{Radarr: &fakeRadarr{}},
			wantSonarr: "false",
			wantRadarr: "true",
		},
	}
	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			logger, rec := capture.New()
			tc.cfg.Logger = logger
			w := NewWalker(&tc.cfg)

			if _, err := w.Walk(t.Context()); err != nil {
				t.Fatalf("Walk: %v", err)
			}
			const msg = "library walk complete"
			if n := rec.CountExact(msg); n != 1 {
				t.Fatalf("completion records = %d, want 1; messages = %q", n, rec.Messages())
			}
			if !rec.HasAttr(msg, "sonarr", tc.wantSonarr) {
				got, _ := rec.AttrValue(msg, "sonarr")
				t.Errorf("sonarr attr = %q, want %q", got, tc.wantSonarr)
			}
			if !rec.HasAttr(msg, "radarr", tc.wantRadarr) {
				got, _ := rec.AttrValue(msg, "radarr")
				t.Errorf("radarr attr = %q, want %q", got, tc.wantRadarr)
			}
		})
	}
}

// TestWalkWarnsWhenTagFilteringEmptiesASide pins the dead-but-resolving-filter
// diagnostic: every configured arr_tags label resolves to a real tag id but no
// item carries it, so the side contributes zero items while the cycle still reads
// healthy. A label that misses is not reported either, so this WARN is the
// signal separating a silently-emptied side from a genuinely empty library,
// hence the two negative arms below. Counts
// only: the attrs never carry label values, which pass through ${VAR} expansion.
func TestWalkWarnsWhenTagFilteringEmptiesASide(t *testing.T) {
	const msg = "arr_tags filtering kept no items from a non-empty arr library; this side contributes nothing this cycle"
	// A side whose arr listed NOTHING is a legitimately empty library, which
	// warnFilteredEmpty deliberately does not report, so this separate WARN is what
	// reports it. Both its arms are pinned here rather than leaving the path
	// executed-but-unchecked.
	const emptyMsg = "arr listed no items; this side contributes nothing this cycle - check the arr url and that the instance holds the expected library"
	anime := []arrapi.Tag{{ID: 7, Label: "anime"}}

	t.Run("sonarr side emptied by a resolving filter", func(t *testing.T) {
		fs := &fakeSonarr{
			series: []sonarr.Series{
				{ID: 1, Title: "Untagged", Tags: []int{3}},
				{ID: 2, Title: "Also Untagged"},
			},
			tags: anime,
		}
		logger, rec := capture.New()
		w := NewWalker(&Config{Sonarr: onePass{fs}, IncludeTags: []string{"anime"}, Logger: logger})

		snap, err := w.Walk(t.Context())
		if err != nil {
			t.Fatalf("Walk: %v", err)
		}
		if len(snap.Items) != 0 {
			t.Errorf("items = %+v, want none (no series carries the resolved tag)", snap.Items)
		}
		if n := rec.CountExact(msg); n != 1 {
			t.Fatalf("dead-filter warnings = %d, want exactly 1; messages = %q", n, rec.Messages())
		}
		if !rec.HasAttr(msg, "arr", ArrSonarr) {
			got, _ := rec.AttrValue(msg, "arr")
			t.Errorf("arr attr = %q, want %q", got, ArrSonarr)
		}
		if !rec.HasAttr(msg, "listed", "2") {
			got, _ := rec.AttrValue(msg, "listed")
			t.Errorf("listed attr = %q, want 2 (the arr listed two series)", got)
		}
	})

	t.Run("radarr side emptied by a resolving filter", func(t *testing.T) {
		fr := &fakeRadarr{
			movies: []radarr.Movie{{ID: 10, Title: "Untagged Movie", Tags: []int{3}}},
			tags:   anime,
		}
		logger, rec := capture.New()
		w := NewWalker(&Config{Radarr: fr, IncludeTags: []string{"anime"}, Logger: logger})

		snap, err := w.Walk(t.Context())
		if err != nil {
			t.Fatalf("Walk: %v", err)
		}
		if len(snap.Items) != 0 {
			t.Errorf("items = %+v, want none", snap.Items)
		}
		if n := rec.CountExact(msg); n != 1 {
			t.Fatalf("dead-filter warnings = %d, want exactly 1; messages = %q", n, rec.Messages())
		}
		if !rec.HasAttr(msg, "arr", ArrRadarr) {
			got, _ := rec.AttrValue(msg, "arr")
			t.Errorf("arr attr = %q, want %q", got, ArrRadarr)
		}
		if !rec.HasAttr(msg, "listed", "1") {
			got, _ := rec.AttrValue(msg, "listed")
			t.Errorf("listed attr = %q, want 1", got)
		}
	})

	t.Run("both sides emptied by an exclude-only filter", func(t *testing.T) {
		// An EXCLUDE filter with no include list: either list alone already means
		// "a filter is configured", so only this shape says the diagnostic reads
		// the exclude list too.
		skip := []arrapi.Tag{{ID: 8, Label: "skip"}}
		fs := &fakeSonarr{
			series: []sonarr.Series{{ID: 1, Title: "Skipped", Tags: []int{8}}},
			tags:   skip,
		}
		fr := &fakeRadarr{
			movies: []radarr.Movie{{ID: 10, Title: "Skipped Movie", Tags: []int{8}}},
			tags:   skip,
		}
		logger, rec := capture.New()
		w := NewWalker(&Config{
			Sonarr: onePass{fs}, Radarr: fr,
			ExcludeTags: []string{"skip"},
			Logger:      logger,
		})

		snap, err := w.Walk(t.Context())
		if err != nil {
			t.Fatalf("Walk: %v", err)
		}
		if len(snap.Items) != 0 {
			t.Errorf("items = %+v, want none (everything carries the excluded tag)", snap.Items)
		}
		if n := rec.CountExact(msg); n != 2 {
			t.Fatalf("dead-filter warnings = %d, want 2 (one per emptied side); messages = %q", n, rec.Messages())
		}
	})

	t.Run("no warning when the filter keeps something", func(t *testing.T) {
		fs := &fakeSonarr{
			series: []sonarr.Series{
				{ID: 1, Title: "Kept", Tags: []int{7}},
				{ID: 2, Title: "Dropped", Tags: []int{3}},
			},
			files: map[int][]sonarr.EpisodeFile{1: {epFile(1, "PMR")}},
			tags:  anime,
		}
		logger, rec := capture.New()
		w := NewWalker(&Config{Sonarr: onePass{fs}, IncludeTags: []string{"anime"}, Logger: logger})

		snap, err := w.Walk(t.Context())
		if err != nil {
			t.Fatalf("Walk: %v", err)
		}
		if len(snap.Items) != 1 {
			t.Fatalf("items = %d, want 1", len(snap.Items))
		}
		if n := rec.CountExact(msg); n != 0 {
			t.Errorf("dead-filter warnings = %d, want none (the filter kept an item); messages = %q", n, rec.Messages())
		}
		if n := rec.CountExact(emptyMsg); n != 0 {
			t.Errorf("empty-list warnings = %d, want none (the arr listed two series); messages = %q", n, rec.Messages())
		}
		// Every label resolved, so the dead-LABEL diagnostic must stay quiet: it
		// names a config typo, and one firing on every healthy walk names nothing.
		if n := rec.CountExact("configured tags matched no arr tag"); n != 0 {
			t.Errorf("unmatched-label warnings = %d, want none (every label resolved); messages = %q", n, rec.Messages())
		}
	})

	t.Run("no warning for a genuinely empty arr library", func(t *testing.T) {
		fs := &fakeSonarr{tags: anime}
		logger, rec := capture.New()
		w := NewWalker(&Config{Sonarr: onePass{fs}, IncludeTags: []string{"anime"}, Logger: logger})

		_, err := w.Walk(t.Context())
		if err != nil {
			t.Fatalf("Walk: %v", err)
		}
		if n := rec.CountExact(msg); n != 0 {
			t.Errorf("dead-filter warnings = %d, want none (the arr listed nothing, so filtering emptied nothing); messages = %q", n, rec.Messages())
		}
		if n := rec.CountExact(emptyMsg); n != 1 {
			t.Fatalf("empty-list warnings = %d, want exactly 1; messages = %q", n, rec.Messages())
		}
		if !rec.HasAttr(emptyMsg, "arr", ArrSonarr) {
			got, _ := rec.AttrValue(emptyMsg, "arr")
			t.Errorf("arr attr = %q, want %q", got, ArrSonarr)
		}
	})
}

// TestWalkStripsBaseURLCredentialsFromItemArrURL pins the Item-level credential
// invariant Item.ArrURL documents: the walker builds the deep-link THROUGH
// SafeLogURL, so a Basic Auth credential in sonarr.url / radarr.public_url never
// enters an Item, a Snapshot, a Finding or an audit report row. The sink-side SafeLogURL
// call is belt-and-braces, so nothing else fails if this wrap is dropped. The link
// must stay usable, so the assertion is the exact credential-free deep-link.
func TestWalkStripsBaseURLCredentialsFromItemArrURL(t *testing.T) {
	fs := &fakeSonarr{
		series: []sonarr.Series{{ID: 1, Title: "Alpha", TitleSlug: "alpha"}},
		files:  map[int][]sonarr.EpisodeFile{1: {epFile(1, "PMR")}},
	}
	fr := &fakeRadarr{movies: []radarr.Movie{{
		ID:      2,
		Title:   "Movie",
		IDs:     radarr.ExternalIDs{TMDB: 1234},
		HasFile: true,
		File:    &radarr.MovieFile{ReleaseGroup: "PMR"},
	}}}
	w := NewWalker(&Config{
		Sonarr:    onePass{fs},
		Radarr:    fr,
		SonarrURL: "https://sonarr-user:SONARR-LEAK@sonarr.example",
		RadarrURL: "https://radarr-user:RADARR-LEAK@radarr.example",
		Logger:    discardLogger(),
	})

	snap, err := w.Walk(t.Context())
	if err != nil {
		t.Fatalf("Walk: %v", err)
	}
	want := map[string]string{
		"sonarr:1": "https://sonarr.example/series/alpha",
		"radarr:2": "https://radarr.example/movie/1234",
	}
	if len(snap.Items) != len(want) {
		t.Fatalf("items = %d, want %d", len(snap.Items), len(want))
	}
	for i := range snap.Items {
		it := &snap.Items[i]
		if got := it.ArrURL; got != want[it.Key()] {
			t.Errorf("%s ArrURL = %q, want %q (the configured base URL's credential is stripped at construction)",
				it.Key(), got, want[it.Key()])
		}
	}
}

// TestWalkWarnsWhenSonarrDeclaresFilesButSendsNone pins fetchSeriesItem's
// declared-files-but-empty diagnostic: the series list says the series has
// episode files while the per-series episode-file call succeeds empty, so the
// item compares as fileless and the daemon would otherwise resolve the series'
// prior finding as a genuine no-file state with no signal at all. Both arms of
// the gate are pinned, because the zero-count arm is what keeps an honest
// fileless series quiet.
func TestWalkWarnsWhenSonarrDeclaresFilesButSendsNone(t *testing.T) {
	const msg = "sonarr series declares episode files but its episode-file list came back empty; it compares as fileless"
	tests := []struct {
		name      string
		files     map[int][]sonarr.EpisodeFile
		fileCount int
		want      int
	}{
		{"declared files but none sent", nil, 12, 1},
		{"declared files and files sent", map[int][]sonarr.EpisodeFile{1: {epFile(1, "PMR")}}, 12, 0},
		{"no files declared", nil, 0, 0},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			fs := &fakeSonarr{
				series: []sonarr.Series{{ID: 1, Title: "Alpha", FileCount: tc.fileCount}},
				files:  tc.files,
			}
			logger, rec := capture.New()
			w := NewWalker(&Config{Sonarr: onePass{fs}, Logger: logger})

			if _, err := w.Walk(t.Context()); err != nil {
				t.Fatalf("Walk: %v", err)
			}
			if n := rec.CountExact(msg); n != tc.want {
				t.Fatalf("declared-files warnings = %d, want %d; messages = %q", n, tc.want, rec.Messages())
			}
			if tc.want == 1 && !rec.HasAttr(msg, "declared_files", "12") {
				got, _ := rec.AttrValue(msg, "declared_files")
				t.Errorf("declared_files attr = %q, want 12", got)
			}
		})
	}
}

// TestWalkCarriesEachSeriesOrder pins the walker half of order translation:
// each kept series Sonarr numbers in another order than TheTVDB's aired one
// carries that Order on its item (a failed placeholder included), and the
// walk logs no line about it, since the copy is judged in that order. An
// aired-order series and a tag-excluded one carry nothing. arrapi's
// sonarr.Order{} (an empty seasonType, "an unknown order, never aired" per its
// v5 engine) is kept as an order, so rawOrders keeps the fake from turning it
// into the aired order.
func TestWalkCarriesEachSeriesOrder(t *testing.T) {
	const msg = "sonarr series uses a non-aired episode order; seadex-scout does not compare it"
	fs := &fakeSonarr{
		series: []sonarr.Series{
			{ID: 33, Title: "Code Geass", Order: sonarr.Order{Type: "official", Name: "Aired Order", Official: true}},
			{ID: 2189, Title: "Monogatari", Order: sonarr.Order{Type: "alternate", Name: "Book Order"}},
			{ID: 2191, Title: "Haruhi", Order: sonarr.Order{Type: "alternate"}},
			{ID: 2188, Title: "Firefly", Order: sonarr.Order{Type: "dvd", Name: "DVD Order"}},
			{ID: 9, Title: "Skipped", Order: sonarr.Order{Type: "dvd", Name: "DVD Order"}, Tags: []int{5}},
			{ID: 2203, Title: "Unknown", Order: sonarr.Order{}},
		},
		files:     map[int][]sonarr.EpisodeFile{33: {{ID: 1, Season: 1, ReleaseGroup: "sam"}}, 2189: {{ID: 2, Season: 1, ReleaseGroup: "sam"}}, 2203: {{ID: 3, Season: 1, ReleaseGroup: "sam"}}},
		epErr:     map[int]error{2188: errors.New("episode file read failed")},
		tags:      []arrapi.Tag{{ID: 5, Label: "skip"}},
		rawOrders: true,
	}
	logger, rec := capture.New()
	w := NewWalker(&Config{Sonarr: onePass{fs}, Logger: logger, ExcludeTags: []string{"skip"}})

	snap, err := w.Walk(t.Context())
	if err != nil {
		t.Fatalf("Walk: %v", err)
	}
	orders := map[int]*library.Order{}
	for i := range snap.Items {
		orders[snap.Items[i].ArrID] = snap.Items[i].Order
	}
	wantOrders := map[int]*library.Order{
		33:   nil,
		2189: {Type: "alternate", Name: "Book Order"},
		2191: {Type: "alternate"},
		2188: {Type: "dvd", Name: "DVD Order"},
		2203: {},
	}
	if len(orders) != len(wantOrders) {
		t.Fatalf("items = %v, want ids 33, 2188, 2189, 2191, 2203", orders)
	}
	for id, want := range wantOrders {
		got := orders[id]
		if (got == nil) != (want == nil) || got != nil && *got != *want {
			t.Errorf("item %d Order = %+v, want %+v", id, got, want)
		}
	}
	if n := rec.CountExact(msg); n != 0 {
		t.Errorf("the walk logged %q %d times, want none", msg, n)
	}
	if _, ok := rec.AttrValueExact("library walk complete", "non_aired_order"); ok {
		t.Error("library walk complete carries non_aired_order, want no such count")
	}
}

// TestWalkFailsOnlyTheSideAReadStops pins which reads fail a walk and name
// their arr, and which leave it publishing: a failed walk publishes no items.
func TestWalkFailsOnlyTheSideAReadStops(t *testing.T) {
	const firefly, monogatari = 78874, 102261
	book := sonarr.Series{ID: 2189, Title: "Monogatari", IDs: sonarr.ExternalIDs{TVDB: monogatari}, Order: sonarr.Order{Type: "alternate", Name: "Book Order"}}
	airedFirefly := sonarr.Series{ID: 2188, Title: "Firefly", IDs: sonarr.ExternalIDs{TVDB: firefly}}
	codeGeass := sonarr.Series{ID: 33, Title: "Code Geass", IDs: sonarr.ExternalIDs{TVDB: 79525}}
	list := []sonarr.Series{book, airedFirefly, codeGeass}
	readBoom := errors.New("episode file read failed")
	changed := &arrapi.ServerChangedError{From: "4.0.20.3014", To: "5.0.0.2701"}
	unconfirmed := &arrapi.ServerChangedError{From: "4.0.20.3014"}
	failing := func(err error, ids ...int) map[int]error {
		m := make(map[int]error, len(ids))
		for _, id := range ids {
			m[id] = err
		}
		return m
	}
	var budgetList []sonarr.Series
	budgetList = append(budgetList, list...)
	away := map[int]error{}
	for id := 40; id < 40+maxFailuresInARow; id++ {
		away[id] = readBoom
		budgetList = append(budgetList, sonarr.Series{ID: id, Title: "Aired", IDs: sonarr.ExternalIDs{TVDB: 9000 + id}})
	}
	// Code Geass, whose read stays pending, has its place from the start, and every other
	// read fails: one that came back between them would keep the walk from stopping.
	pendingList := append([]sonarr.Series{codeGeass}, budgetList[len(list):]...)
	// Only Code Geass is kept, so its one failed read is every kept read.
	skipped := func(s sonarr.Series) sonarr.Series { s.Tags = []int{5}; return s }
	oneKept := []sonarr.Series{skipped(book), skipped(airedFirefly), codeGeass}
	skipTag := []arrapi.Tag{{ID: 5, Label: "skip"}}
	cancelled, cancel := context.WithCancel(t.Context())
	cancel()
	for _, tc := range []struct {
		ctx     context.Context
		sonarr  func() SonarrClient
		radarr  RadarrClient
		name    string
		wantArr string
		wantErr bool
	}{
		{name: "the walk succeeds", sonarr: func() SonarrClient { return onePass{&fakeSonarr{series: list}} }},
		{name: "the pass cannot be opened", sonarr: func() SonarrClient { return pinFails{errors.New("pin failed")} }, wantErr: true, wantArr: library.ArrSonarr},
		{name: "the series list fails", sonarr: func() SonarrClient { return onePass{&fakeSonarr{series: list, listErr: errors.New("sonarr down")}} }, wantErr: true, wantArr: library.ArrSonarr},
		{name: "the tag read fails", sonarr: func() SonarrClient { return onePass{&fakeSonarr{series: list, tagErr: errors.New("tag read failed")}} }, wantErr: true, wantArr: library.ArrSonarr},
		{name: "one kept series' episode-file read fails", sonarr: func() SonarrClient { return onePass{&fakeSonarr{series: list, epErr: failing(readBoom, 33)}} }},
		{name: "one kept series' episode list read fails", sonarr: func() SonarrClient {
			return onePass{&fakeSonarr{series: list, episodesErr: failing(errors.New("episode list read failed"), 33)}}
		}},
		{name: "a read leaves the pinned version unconfirmed", sonarr: func() SonarrClient { return onePass{&fakeSonarr{series: list, epErr: failing(unconfirmed, 33)}} }},
		{name: "every kept series' episode read fails", sonarr: func() SonarrClient {
			return onePass{&fakeSonarr{series: list, epErr: failing(readBoom, 2189, 2188, 33)}}
		}, wantErr: true, wantArr: library.ArrSonarr},
		{name: "the episode failure budget runs out", sonarr: func() SonarrClient {
			return onePass{&fakeSonarr{series: budgetList, epErr: away}}
		}, wantErr: true, wantArr: library.ArrSonarr},
		{name: "an episode-file read meets another sonarr version", sonarr: func() SonarrClient { return onePass{&fakeSonarr{series: list, epErr: failing(changed, 33)}} }, wantErr: true, wantArr: library.ArrSonarr},
		{name: "the tag read meets another sonarr version", sonarr: func() SonarrClient { return onePass{&fakeSonarr{series: list, tagErr: changed}} }, wantErr: true, wantArr: library.ArrSonarr},
		{name: "the only kept series' read meets another sonarr version", sonarr: func() SonarrClient {
			return onePass{&fakeSonarr{series: oneKept, tags: skipTag, epErr: failing(changed, 33)}}
		}, wantErr: true, wantArr: library.ArrSonarr},
		{name: "the failure budget trips while a read meets another sonarr version", sonarr: func() SonarrClient {
			return onePass{lateVersionChange{fakeSonarr: &fakeSonarr{series: pendingList, epErr: away}, late: 33, started: make(chan struct{})}}
		}, wantErr: true, wantArr: library.ArrSonarr},
		{name: "the radarr read fails", sonarr: func() SonarrClient { return onePass{&fakeSonarr{series: list}} }, radarr: &fakeRadarr{listErr: errors.New("radarr down")}, wantErr: true, wantArr: library.ArrRadarr},
		{name: "the walk is cancelled after the list", ctx: cancelled, sonarr: func() SonarrClient { return onePass{&fakeSonarr{series: list}} }, wantErr: true, wantArr: library.ArrSonarr},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := tc.ctx
			if ctx == nil {
				ctx = t.Context()
			}
			w := NewWalker(&Config{Sonarr: tc.sonarr(), Radarr: tc.radarr, Logger: discardLogger(), ExcludeTags: []string{"skip"}})
			snap, err := w.Walk(ctx)
			if (err != nil) != tc.wantErr || failedArr(err) != tc.wantArr {
				t.Fatalf("Walk error = %v (side %q), want error %t on side %q", err, failedArr(err), tc.wantErr, tc.wantArr)
			}
			if tc.wantErr && (snap.Items != nil || !snap.TakenAt.IsZero()) {
				t.Errorf("failed walk published items %v at %v, want none", snap.Items, snap.TakenAt)
			}
		})
	}
}

// lateVersionChange is a pass whose episode-file read of series late waits
// for the fan-out to stop and then answers from another Sonarr version, while
// each read failing with an ordinary error waits until that read is in flight:
// the failure budget trips with the version change still pending.
type lateVersionChange struct {
	*fakeSonarr
	started chan struct{}
	late    int
}

func (p lateVersionChange) EpisodeFiles(ctx context.Context, seriesID int) ([]sonarr.EpisodeFile, error) {
	if seriesID == p.late {
		close(p.started)
		<-ctx.Done()
		return nil, &arrapi.ServerChangedError{From: "4.0.20.3014", To: "5.0.0.2701"}
	}
	if p.epErr[seriesID] != nil {
		select {
		case <-p.started:
		case <-ctx.Done():
		}
	}
	return p.fakeSonarr.EpisodeFiles(ctx, seriesID)
}

// TestWalkCopiesSonarrAniListIDs pins that every series item carries the
// AniList ids arrapi reports, whatever the series' order or file state, and a
// Sonarr v4 (API v3) series, for which arrapi reports nil (Features.AnimeIDs
// false), carries nil. Code Geass's ids are its aniListIds in Sonarr 5's
// /api/v5/series answer.
func TestWalkCopiesSonarrAniListIDs(t *testing.T) {
	codeGeass := []int{1575, 2904, 12685, 97880}
	fs := &fakeSonarr{
		series: []sonarr.Series{
			{ID: 33, Title: "Code Geass", IDs: sonarr.ExternalIDs{AniList: codeGeass}},
			{ID: 2189, Title: "Monogatari", IDs: sonarr.ExternalIDs{AniList: []int{5081}}, Order: sonarr.Order{Type: "alternate", Name: "Book Order"}},
			{ID: 4, Title: "Sonarr 4 series"},
			{ID: 5, Title: "Placeholder", IDs: sonarr.ExternalIDs{AniList: []int{21}}},
		},
		files: map[int][]sonarr.EpisodeFile{33: {{ID: 1, Season: 1, ReleaseGroup: "sam"}}},
		epErr: map[int]error{5: errors.New("episode file read failed")},
	}
	w := NewWalker(&Config{Sonarr: onePass{fs}, Logger: slog.New(slog.DiscardHandler)})

	snap, err := w.Walk(t.Context())
	if err != nil {
		t.Fatalf("Walk: %v", err)
	}
	got := map[int][]int{}
	for i := range snap.Items {
		got[snap.Items[i].ArrID] = snap.Items[i].AniListIDs
	}
	want := map[int][]int{33: codeGeass, 2189: {5081}, 4: nil, 5: {21}}
	if len(got) != len(want) {
		t.Fatalf("items = %v, want ids 4, 5, 33, 2189", got)
	}
	for id, ids := range want {
		if !slices.Equal(got[id], ids) || (got[id] == nil) != (ids == nil) {
			t.Errorf("item %d AniListIDs = %#v, want %#v", id, got[id], ids)
		}
	}
}

// sentinelStatus is a Sonarr 500 whose message and body quote a feed URL
// holding a passkey; no log record may carry either.
func sentinelStatus(sentinel string) *arrapi.StatusError {
	return &arrapi.StatusError{
		Code: 500, Path: "episode", Message: "indexer " + sentinel + " failed",
		Body: "see https://tracker.example/rss/" + sentinel + "/feed",
	}
}

func assertNoArrText(t *testing.T, rec *capture.Recorder, sentinel string) {
	t.Helper()
	for _, r := range rec.Records() {
		if strings.Contains(r.Message, sentinel) || strings.Contains(r.Message, "https://") {
			t.Errorf("record %q carries arr text", r.Message)
		}
		r.Attrs(func(a slog.Attr) bool {
			if v := a.Value.String(); strings.Contains(v, sentinel) || strings.Contains(v, "https://") {
				t.Errorf("record %q attr %q = %q carries arr text", r.Message, a.Key, v)
			}
			return true
		})
	}
}

func TestWalkLogsCarryNoArrText(t *testing.T) {
	const sentinel = "pk-77ab31"
	fs := &fakeSonarr{
		series: []sonarr.Series{
			{ID: 1, Title: "Alpha"}, {ID: 2, Title: "Bravo"}, {ID: 3, Title: "Charlie"}, {ID: 4, Title: "Delta"},
		},
		files: map[int][]sonarr.EpisodeFile{
			2: {epFile(1, "PMR")},
			3: {epFile(0, "PMR"), epFile(1, "PMR")},
			4: {epFile(1, "PMR")},
		},
		epErr:       map[int]error{1: sentinelStatus(sentinel)},
		episodesErr: map[int]error{2: sentinelStatus(sentinel), 3: sentinelStatus(sentinel)},
		tagErr:      sentinelStatus(sentinel),
	}
	logger, rec := capture.New()
	w := NewWalker(&Config{Sonarr: onePass{fs}, Logger: logger})

	if _, err := w.Walk(t.Context()); err != nil {
		t.Fatalf("Walk: %v, want a partial walk", err)
	}
	for msg, want := range map[string]int{
		"arr tag list not refreshed; the stored list stands":             1,
		"sonarr episode fetch failed; series kept as failed placeholder": 3,
	} {
		if n := rec.CountExact(msg); n != want {
			t.Errorf("%q logged %d times, want %d", msg, n, want)
		}
		if class, _ := rec.AttrValueExact(capture.Message(msg), "class"); class != "arr_status" {
			t.Errorf("%q class = %q, want arr_status", msg, class)
		}
		if status, _ := rec.AttrValueExact(capture.Message(msg), "status"); status != "500" {
			t.Errorf("%q status = %q, want 500", msg, status)
		}
	}
	assertNoArrText(t, rec, sentinel)
}

func TestWalkBudgetTripIsItsOwnClass(t *testing.T) {
	const sentinel = "pk-5e10aa"
	cases := []struct {
		name          string
		series, fails int
		want          ArrFailure
	}{
		{name: "the budget of kept series", series: episodeFailureBudget + 3, fails: episodeFailureBudget, want: ArrFailure{Code: FailureEpisodesFailed, Failed: episodeFailureBudget, Kept: episodeFailureBudget + 3}},
		{name: "every kept series below the budget", series: episodeFailureBudget - 2, fails: episodeFailureBudget - 2, want: ArrFailure{Code: FailureEpisodesFailed, Failed: episodeFailureBudget - 2, Kept: episodeFailureBudget - 2}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			fs := &fakeSonarr{files: map[int][]sonarr.EpisodeFile{}, epErr: map[int]error{}}
			for id := 1; id <= tc.series; id++ {
				fs.series = append(fs.series, sonarr.Series{ID: id, Title: "Series"})
				if id <= tc.fails {
					fs.epErr[id] = sentinelStatus(sentinel)
				} else {
					fs.files[id] = []sonarr.EpisodeFile{epFile(1, "PMR")}
				}
			}
			logger, rec := capture.New()
			w := NewWalker(&Config{Sonarr: onePass{fs}, Logger: logger})

			_, err := w.Walk(t.Context())
			if got, ok := Classify(err); !ok || got != tc.want {
				t.Errorf("Classify(%v) = %+v, %v; want %+v", err, got, ok, tc.want)
			}
			const msg = "sonarr episode fetch failed; series kept as failed placeholder"
			if n := rec.CountExact(msg); n != tc.fails {
				t.Errorf("%q logged %d times, want %d", msg, n, tc.fails)
			}
			for _, class := range rec.AttrValuesExact(msg, "class") {
				if class != "arr_status" {
					t.Errorf("%q class = %q, want arr_status", msg, class)
				}
			}
			for _, status := range rec.AttrValuesExact(msg, "status") {
				if status != "500" {
					t.Errorf("%q status = %q, want 500", msg, status)
				}
			}
			assertNoArrText(t, rec, sentinel)
		})
	}
}

func TestWalkSkipsItemsWithNoPositiveID(t *testing.T) {
	fs := &fakeSonarr{series: []sonarr.Series{{ID: 0, Title: "Zero"}, {ID: -1, Title: "Negative"}, {ID: 5, Title: "Kept"}}}
	fr := &fakeRadarr{movies: []radarr.Movie{{ID: 0, Title: "Zero"}, {ID: 9, Title: "Kept"}}}
	w := NewWalker(&Config{Sonarr: onePass{fs}, Radarr: fr, Logger: discardLogger()})
	snap, err := w.Walk(t.Context())
	if err != nil {
		t.Fatalf("Walk: %v", err)
	}
	var got []string
	for i := range snap.Items {
		got = append(got, fmt.Sprintf("%s/%d", snap.Items[i].Arr, snap.Items[i].ArrID))
	}
	slices.Sort(got)
	if want := []string{"radarr/9", "sonarr/5"}; !slices.Equal(got, want) {
		t.Errorf("items = %v, want %v", got, want)
	}
	if n := fs.episodesCalls[0] + fs.episodesCalls[-1]; n != 0 {
		t.Errorf("episode reads for a series with no positive id = %d, want 0", n)
	}
	if snap.Partial {
		t.Error("snapshot is partial, want a skipped item to leave the walk complete")
	}
}
