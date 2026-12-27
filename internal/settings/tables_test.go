package settings_test

import (
	"errors"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/cplieger/bolttable"
	"github.com/cplieger/go/sealed"
	"github.com/cplieger/seadex-scout/internal/settings"
	"github.com/cplieger/seadex-scout/internal/store"
)

var t0 = time.Date(2026, 11, 8, 14, 0, 0, 0, time.UTC)

type fixture struct {
	st       *store.Store
	set      *settings.Tables
	keys     *sealed.Sealer
	holds    func(string) bool
	pruned   []func(string) bool
	rejudged int
	removed  []settings.Removed
}

func openSettings(t *testing.T) *fixture {
	t.Helper()
	s, err := store.NewSchema()
	if err != nil {
		t.Fatal(err)
	}
	set, err := settings.Declare(s)
	if err != nil {
		t.Fatalf("Declare: %v", err)
	}
	st, err := store.Open(filepath.Join(t.TempDir(), "seadex-scout.db"), s, store.Options{Build: "test"})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	f := &fixture{st: st, set: set, keys: sealed.NewEphemeral()}
	f.bind()
	return f
}

// bind binds f's hooks on its tables, with f's key file and held list.
func (f *fixture) bind() {
	f.set.BindKeys(f.keys)
	f.set.Bind(settings.Hooks{
		Holds: func(s string) bool { return f.holds != nil && f.holds(s) },
		Rejudge: func(tx *store.Tx) (settings.Rejudged, error) {
			f.rejudged++
			seq, err := tx.Seq()
			return settings.Rejudged{Changed: 3, Seq: seq}, err
		},
		Unconfigure: func(_ *store.Tx, r settings.Removed, _ time.Time) error {
			f.removed = append(f.removed, r)
			return nil
		},
		PruneTags: func(_ *store.Tx, named func(string) bool) error {
			f.pruned = append(f.pruned, named)
			return nil
		},
	})
}

func (f *fixture) apply(t *testing.T, p settings.Part, loaded uint64, now time.Time) (settings.Saved, error) {
	t.Helper()
	var saved settings.Saved
	err := f.st.Write(t.Context(), settings.OpSave, func(tx *store.Tx) error {
		var err error
		saved, err = f.set.Apply(tx, p, loaded, now)
		return err
	})
	return saved, err
}

func (f *fixture) mustApply(t *testing.T, p settings.Part, loaded uint64, now time.Time) settings.Saved {
	t.Helper()
	saved, err := f.apply(t, p, loaded, now)
	if err != nil {
		t.Fatalf("Apply(%s): %v", p.PartName(), err)
	}
	return saved
}

func read[V any](t *testing.T, f *fixture, get func(*settings.Tables, *bolttable.ReadTx) (V, error)) V {
	t.Helper()
	var v V
	err := f.st.View(t.Context(), func(r *bolttable.ReadTx) error {
		var err error
		v, err = get(f.set, r)
		return err
	})
	if err != nil {
		t.Fatalf("read: %v", err)
	}
	return v
}

func TestDefaults(t *testing.T) {
	f := openSettings(t)

	t.Run("a part with no row reads its default at version 0", func(t *testing.T) {
		m := read(t, f, func(s *settings.Tables, r *bolttable.ReadTx) (settings.Meta, error) {
			return s.Meta(r, settings.PartChecks)
		})
		if m.Version != 0 || !m.SavedAt.IsZero() {
			t.Errorf("Meta = %+v, want the zero meta", m)
		}
		c := read(t, f, (*settings.Tables).Checks)
		if d, ok := c.Interval(); !ok || d != settings.DefaultQuickInterval {
			t.Errorf("default Checks interval = %v, %v, want %v, true", d, ok, settings.DefaultQuickInterval)
		}
	})

	t.Run("no arr is enabled and no feed URL is set before the first save", func(t *testing.T) {
		c := read(t, f, (*settings.Tables).Connections)
		if c.Sonarr.Enabled || c.Radarr.Enabled {
			t.Errorf("default Connections = %+v, want both arrs off", c)
		}
		ix := read(t, f, (*settings.Tables).Indexer)
		if ix.NyaaTorznabURL != "" || ix.ABTorznabURL != "" {
			t.Errorf("default Indexer = %+v, want no Torznab URL", ix)
		}
	})

	t.Run("sessions default to 1 hour idle and 24 hours absolute", func(t *testing.T) {
		s := read(t, f, (*settings.Tables).Security)
		if s.SessionIdleMinutes != 60 || s.SessionAbsoluteMinutes != 1440 {
			t.Errorf("default sessions = %d idle, %d absolute minutes, want 60 and 1440", s.SessionIdleMinutes, s.SessionAbsoluteMinutes)
		}
	})

	t.Run("each part's Default names its part", func(t *testing.T) {
		for _, name := range settings.Parts() {
			if p := settings.Default(name); p == nil || p.PartName() != name {
				t.Errorf("Default(%s) = %v", name, p)
			}
		}
	})
}

func TestSessionLimitsFollowTheSecondFactor(t *testing.T) {
	limits := func(idle int, off bool) *settings.Security {
		return &settings.Security{SessionIdleMinutes: idle, SessionAbsoluteMinutes: 1440, SecondFactorOff: off}
	}
	t.Run("turning the second factor off at 4 hours idle stores 1 hour", func(t *testing.T) {
		f := openSettings(t)
		on := f.mustApply(t, limits(240, false), 0, t0)
		saved := f.mustApply(t, limits(240, true), on.Version, t0)
		if got := saved.Part.(*settings.Security); got.SessionIdleMinutes != 60 || got.SessionAbsoluteMinutes != 1440 {
			t.Errorf("saved = %d idle, %d absolute minutes, want 60 and 1440", got.SessionIdleMinutes, got.SessionAbsoluteMinutes)
		}
		if got := read(t, f, (*settings.Tables).Security); got.SessionIdleMinutes != 60 || !got.SecondFactorOff {
			t.Errorf("stored = %d idle, second factor off %v; want 60 and off", got.SessionIdleMinutes, got.SecondFactorOff)
		}
	})
	t.Run("a save of 2 hours idle with the second factor off is refused", func(t *testing.T) {
		f := openSettings(t)
		off := f.mustApply(t, limits(60, true), 0, t0)
		_, err := f.apply(t, limits(120, true), off.Version, t0)
		var inv *settings.InvalidError
		if !errors.As(err, &inv) || len(inv.Fields) != 1 || inv.Fields[0].Path != "session_idle_minutes" || inv.Fields[0].Code != settings.CodeOutOfRange {
			t.Fatalf("Apply = %v, want session_idle_minutes out_of_range", err)
		}
		if got := read(t, f, (*settings.Tables).Security); got.SessionIdleMinutes != 60 {
			t.Errorf("the refused save stored %d idle minutes", got.SessionIdleMinutes)
		}
	})
	t.Run("the second factor on keeps a longer idle limit", func(t *testing.T) {
		f := openSettings(t)
		off := f.mustApply(t, limits(60, true), 0, t0)
		saved := f.mustApply(t, limits(240, false), off.Version, t0)
		if got := saved.Part.(*settings.Security); got.SessionIdleMinutes != 240 {
			t.Errorf("saved %d idle minutes, want 240", got.SessionIdleMinutes)
		}
	})
}

func TestApplyVersions(t *testing.T) {
	t.Run("each save raises the version and records its time", func(t *testing.T) {
		f := openSettings(t)
		first := f.mustApply(t, &settings.Checks{QuickIntervalMinutes: 30}, 0, t0)
		second := f.mustApply(t, &settings.Checks{TriggerOnly: true}, first.Version, t0.Add(time.Minute))
		if first.Version != 1 || second.Version != 2 {
			t.Errorf("versions = %d, %d, want 1, 2", first.Version, second.Version)
		}
		m := read(t, f, func(s *settings.Tables, r *bolttable.ReadTx) (settings.Meta, error) {
			return s.Meta(r, settings.PartChecks)
		})
		if m.Version != 2 || !m.SavedAt.Equal(t0.Add(time.Minute)) {
			t.Errorf("Meta = %+v, want version 2 saved at %v", m, t0.Add(time.Minute))
		}
		c := read(t, f, (*settings.Tables).Checks)
		if _, ok := c.Interval(); ok {
			t.Error("the saved Checks still has a schedule, want trigger-only")
		}
	})

	t.Run("a save loaded at a replaced version is stale and writes nothing", func(t *testing.T) {
		f := openSettings(t)
		f.mustApply(t, &settings.Checks{QuickIntervalMinutes: 30}, 0, t0)
		f.mustApply(t, &settings.Checks{QuickIntervalMinutes: 45}, 1, t0.Add(time.Minute))
		_, err := f.apply(t, &settings.Checks{QuickIntervalMinutes: 60}, 1, t0.Add(2*time.Minute))
		var stale *settings.StaleError
		if !errors.As(err, &stale) || !errors.Is(err, settings.ErrStaleVersion) {
			t.Fatalf("Apply = %v, want a *StaleError", err)
		}
		if !stale.SavedAt.Equal(t0.Add(time.Minute)) {
			t.Errorf("StaleError.SavedAt = %v, want the newer save's %v", stale.SavedAt, t0.Add(time.Minute))
		}
		c := read(t, f, (*settings.Tables).Checks)
		if d, _ := c.Interval(); d != 45*time.Minute {
			t.Errorf("interval after the refused save = %v, want 45m", d)
		}
	})

	t.Run("a first save loaded at a version the part never had is stale", func(t *testing.T) {
		f := openSettings(t)
		if _, err := f.apply(t, &settings.Display{}, 3, t0); !errors.Is(err, settings.ErrStaleVersion) {
			t.Errorf("Apply = %v, want ErrStaleVersion", err)
		}
	})

	t.Run("parts keep their own versions", func(t *testing.T) {
		f := openSettings(t)
		f.mustApply(t, &settings.Checks{QuickIntervalMinutes: 30}, 0, t0)
		if saved := f.mustApply(t, &settings.Display{ShortcutsOff: true}, 0, t0); saved.Version != 1 {
			t.Errorf("Display's first version = %d, want 1", saved.Version)
		}
	})
}

func TestApplyInvalid(t *testing.T) {
	f := openSettings(t)
	_, err := f.apply(t, &settings.Connections{
		Sonarr: settings.Arr{Enabled: true},
		Radarr: settings.Arr{Enabled: true, URL: "ftp://radarr:7878"},
	}, 0, t0)
	var inv *settings.InvalidError
	if !errors.As(err, &inv) || !errors.Is(err, settings.ErrInvalid) {
		t.Fatalf("Apply = %v, want an *InvalidError", err)
	}
	want := []settings.FieldError{
		{Path: "sonarr.url", Code: settings.CodeRequired},
		{Path: "radarr.url", Code: settings.CodeInvalidURL},
	}
	if len(inv.Fields) != len(want) {
		t.Fatalf("Fields = %+v, want %d", inv.Fields, len(want))
	}
	for i, w := range want {
		got := inv.Fields[i]
		if got.Path != w.Path || got.Code != w.Code || got.Message == "" {
			t.Errorf("Fields[%d] = %+v, want path %s, code %s and a message", i, got, w.Path, w.Code)
		}
	}
	if m := read(t, f, func(s *settings.Tables, r *bolttable.ReadTx) (settings.Meta, error) {
		return s.Meta(r, settings.PartConnections)
	}); m.Version != 0 {
		t.Errorf("a refused save wrote version %d", m.Version)
	}
}

func TestApplyRoundTrip(t *testing.T) {
	t.Run("the Indexer part round-trips its expected callers", func(t *testing.T) {
		f := openSettings(t)
		ix := &settings.Indexer{
			NyaaTorznabURL: "http://prowlarr:9696/1/api",
			ExpectedCallers: []settings.ExpectedCaller{
				{Arr: "sonarr", Route: settings.RouteDirect, KeyID: 4},
				{Arr: "radarr", Route: settings.RouteProwlarr, EnvKey: true},
			},
		}
		f.mustApply(t, ix, 0, t0)
		got := read(t, f, (*settings.Tables).Indexer)
		want := []settings.ExpectedCaller{
			{Arr: "radarr", Route: settings.RouteProwlarr, EnvKey: true, RecordedAt: store.MillisOf(t0)},
			{Arr: "sonarr", Route: settings.RouteDirect, KeyID: 4, RecordedAt: store.MillisOf(t0)},
		}
		if !slices.Equal(got.ExpectedCallers, want) {
			t.Errorf("ExpectedCallers = %+v, want %+v", got.ExpectedCallers, want)
		}
	})

	t.Run("an unchanged expected caller keeps its time and a changed one restarts", func(t *testing.T) {
		f := openSettings(t)
		saved := f.mustApply(t, &settings.Indexer{ExpectedCallers: []settings.ExpectedCaller{
			{Arr: "sonarr", Route: settings.RouteDirect, KeyID: 4},
			{Arr: "radarr", Route: settings.RouteDirect, KeyID: 4},
		}}, 0, t0)
		later := t0.Add(time.Hour)
		f.mustApply(t, &settings.Indexer{ExpectedCallers: []settings.ExpectedCaller{
			{Arr: "sonarr", Route: settings.RouteDirect, KeyID: 4, RecordedAt: store.MillisOf(later)},
			{Arr: "radarr", Route: settings.RouteProwlarr, KeyID: 4},
		}}, saved.Version, later)
		want := []settings.ExpectedCaller{
			{Arr: "radarr", Route: settings.RouteProwlarr, KeyID: 4, RecordedAt: store.MillisOf(later)},
			{Arr: "sonarr", Route: settings.RouteDirect, KeyID: 4, RecordedAt: store.MillisOf(t0)},
		}
		if got := read(t, f, (*settings.Tables).Indexer).ExpectedCallers; !slices.Equal(got, want) {
			t.Errorf("ExpectedCallers = %+v, want %+v", got, want)
		}
	})

	t.Run("the Filters part keeps every judgement input", func(t *testing.T) {
		f := openSettings(t)
		in := &settings.Filters{
			ExcludeTags:    map[string][]string{" Deband Required ": {"feed", "Findings"}},
			ArrTagsInclude: []string{"anime"},
			Ignore:         []int{7, 3},
			ExcludeRemux:   true, AnimeBytes: true,
		}
		f.mustApply(t, in, 0, t0)
		got := read(t, f, (*settings.Tables).Filters)
		if s := got.ExcludeTags["deband required"]; !slices.Equal(s, []string{"feed", "findings"}) {
			t.Errorf("ExcludeTags = %v, want deband required on feed and findings", got.ExcludeTags)
		}
		if !slices.Equal(got.Ignore, []int{3, 7}) || !got.ExcludeRemux || !got.AnimeBytes || !slices.Equal(got.ArrTagsInclude, []string{"anime"}) {
			t.Errorf("Filters = %+v", got)
		}
		if _, ignored := got.IgnoreSet()[7]; !ignored {
			t.Error("IgnoreSet misses 7")
		}
	})
}

func TestApplyHooks(t *testing.T) {
	t.Run("a Filters change re-judges in the save's transaction", func(t *testing.T) {
		f := openSettings(t)
		saved := f.mustApply(t, &settings.Filters{ExcludeRemux: true}, 0, t0)
		if f.rejudged != 1 || !saved.Rejudges || saved.Rejudged.Changed != 3 || saved.Rejudged.Seq == 0 {
			t.Errorf("rejudged %d times, Saved = %+v, want one re-judge answering its count and seq", f.rejudged, saved)
		}
	})

	t.Run("an unchanged Filters save re-judges nothing", func(t *testing.T) {
		f := openSettings(t)
		saved := f.mustApply(t, &settings.Filters{ExcludeRemux: true}, 0, t0)
		again := f.mustApply(t, &settings.Filters{ExcludeRemux: true}, saved.Version, t0)
		if f.rejudged != 1 || again.Rejudges {
			t.Errorf("rejudged %d times, second Saved = %+v, want only the first save to re-judge", f.rejudged, again)
		}
	})

	t.Run("a Filters save dropping a tag prunes the census under the saved tags", func(t *testing.T) {
		f := openSettings(t)
		saved := f.mustApply(t, &settings.Filters{ExcludeTags: map[string][]string{"gone": {"feed"}, "kept": {"report"}}}, 0, t0)
		if len(f.pruned) != 0 {
			t.Fatalf("pruned %d times after a save adding tags, want 0", len(f.pruned))
		}
		f.mustApply(t, &settings.Filters{ExcludeTags: map[string][]string{"kept": {"report"}}}, saved.Version, t0)
		if len(f.pruned) != 1 {
			t.Fatalf("pruned %d times, want once", len(f.pruned))
		}
		if named := f.pruned[0]; named("gone") || !named("kept") {
			t.Errorf("the prune's names hold gone %t and kept %t, want only kept", named("gone"), named("kept"))
		}
	})

	t.Run("a Filters save keeping every tag prunes nothing", func(t *testing.T) {
		f := openSettings(t)
		saved := f.mustApply(t, &settings.Filters{ExcludeTags: map[string][]string{"kept": {"report"}}}, 0, t0)
		f.mustApply(t, &settings.Filters{ExcludeRemux: true, ExcludeTags: map[string][]string{"kept": {"feed"}}}, saved.Version, t0)
		if len(f.pruned) != 0 {
			t.Errorf("pruned %d times, want 0", len(f.pruned))
		}
	})

	t.Run("a display save or a connection save keeping every switch re-judges nothing", func(t *testing.T) {
		f := openSettings(t)
		f.mustApply(t, &settings.Display{ShortcutsOff: true}, 0, t0)
		saved := f.mustApply(t, &settings.Connections{Sonarr: settings.Arr{URL: "http://sonarr:8989"}}, 0, t0)
		f.mustApply(t, &settings.Connections{Sonarr: settings.Arr{URL: "http://sonarr:9999"}}, saved.Version, t0)
		if f.rejudged != 0 {
			t.Errorf("rejudged %d times, want 0", f.rejudged)
		}
	})

	t.Run("a connection save turning an arr on or off re-judges", func(t *testing.T) {
		f := openSettings(t)
		on := f.mustApply(t, &settings.Connections{Sonarr: settings.Arr{Enabled: true, URL: "http://sonarr:8989"}}, 0, t0)
		if f.rejudged != 1 || !on.Rejudges {
			t.Errorf("after turning sonarr on: rejudged %d times, Saved = %+v, want one re-judge", f.rejudged, on)
		}
		off := f.mustApply(t, &settings.Connections{Sonarr: settings.Arr{URL: "http://sonarr:8989"}}, on.Version, t0)
		if f.rejudged != 2 || !off.Rejudges {
			t.Errorf("after turning sonarr off: rejudged %d times, Saved = %+v, want a second re-judge", f.rejudged, off)
		}
	})

	t.Run("disabling Radarr unconfigures it in the save", func(t *testing.T) {
		f := openSettings(t)
		both := &settings.Connections{
			Sonarr: settings.Arr{Enabled: true, URL: "http://sonarr:8989"},
			Radarr: settings.Arr{Enabled: true, URL: "http://radarr:7878"},
		}
		saved := f.mustApply(t, both, 0, t0)
		off := *both
		off.Radarr.Enabled = false
		f.mustApply(t, &off, saved.Version, t0)
		if len(f.removed) != 1 || !slices.Equal(f.removed[0].Arrs, []string{"radarr"}) || len(f.removed[0].Trackers) > 0 {
			t.Errorf("Unconfigure calls = %+v, want one naming radarr", f.removed)
		}
	})

	t.Run("clearing the AnimeBytes Torznab URL unconfigures that tracker", func(t *testing.T) {
		f := openSettings(t)
		saved := f.mustApply(t, &settings.Indexer{NyaaTorznabURL: "http://prowlarr:9696/1/api", ABTorznabURL: "http://prowlarr:9696/2/api"}, 0, t0)
		f.mustApply(t, &settings.Indexer{NyaaTorznabURL: "http://prowlarr:9696/1/api"}, saved.Version, t0)
		if len(f.removed) != 1 || !slices.Equal(f.removed[0].Trackers, []string{"ab"}) {
			t.Errorf("Unconfigure calls = %+v, want one naming ab", f.removed)
		}
	})

	t.Run("clearing the last Torznab URL unconfigures the indexer", func(t *testing.T) {
		f := openSettings(t)
		saved := f.mustApply(t, &settings.Indexer{NyaaTorznabURL: "http://prowlarr:9696/1/api", ABTorznabURL: "http://prowlarr:9696/2/api"}, 0, t0)
		saved = f.mustApply(t, &settings.Indexer{NyaaTorznabURL: "http://prowlarr:9696/1/api"}, saved.Version, t0)
		if len(f.removed) != 1 || f.removed[0].Indexer {
			t.Errorf("Unconfigure calls = %+v, want one leaving the indexer configured", f.removed)
		}
		f.mustApply(t, &settings.Indexer{}, saved.Version, t0)
		if len(f.removed) != 2 || !f.removed[1].Indexer || !slices.Equal(f.removed[1].Trackers, []string{"nyaa"}) {
			t.Errorf("Unconfigure calls = %+v, want a second naming the indexer and nyaa", f.removed)
		}
	})

	t.Run("removing an expected caller or changing its key names the old one", func(t *testing.T) {
		f := openSettings(t)
		url := "http://prowlarr:9696/1/api"
		sonarr := settings.ExpectedCaller{Arr: "sonarr", Route: settings.RouteDirect, EnvKey: true}
		radarr := settings.ExpectedCaller{Arr: "radarr", Route: settings.RouteDirect, KeyID: 7}
		saved := f.mustApply(t, &settings.Indexer{NyaaTorznabURL: url, ExpectedCallers: []settings.ExpectedCaller{sonarr, radarr}}, 0, t0)
		viaProwlarr := sonarr
		viaProwlarr.Route = settings.RouteProwlarr
		saved = f.mustApply(t, &settings.Indexer{NyaaTorznabURL: url, ExpectedCallers: []settings.ExpectedCaller{viaProwlarr, radarr}}, saved.Version, t0)
		if len(f.removed) != 0 {
			t.Errorf("Unconfigure calls after a route change = %+v, want none: the pair is the same", f.removed)
		}
		rekeyed := radarr
		rekeyed.KeyID = 8
		f.mustApply(t, &settings.Indexer{NyaaTorznabURL: url, ExpectedCallers: []settings.ExpectedCaller{rekeyed}}, saved.Version, t0)
		if len(f.removed) != 1 || len(f.removed[0].Callers) != 2 {
			t.Fatalf("Unconfigure calls = %+v, want one naming two callers", f.removed)
		}
		got := f.removed[0].Callers
		if got[0].Arr != "radarr" || got[0].KeyID != 7 || got[1].Arr != "sonarr" || !got[1].EnvKey {
			t.Errorf("removed callers = %+v, want Radarr's key 7 and Sonarr's env key", got)
		}
	})

	t.Run("a save that removes nothing calls no Unconfigure", func(t *testing.T) {
		f := openSettings(t)
		f.mustApply(t, &settings.Connections{Sonarr: settings.Arr{Enabled: true, URL: "http://sonarr:8989"}}, 0, t0)
		if len(f.removed) > 0 {
			t.Errorf("Unconfigure calls = %+v, want none", f.removed)
		}
	})
}

func TestRestartCallers(t *testing.T) {
	url := "http://prowlarr:9696/1/api"
	sonarr := settings.ExpectedCaller{Arr: "sonarr", Route: settings.RouteDirect, KeyID: 4}
	radarr := settings.ExpectedCaller{Arr: "radarr", Route: settings.RouteDirect, KeyID: 7}
	sonarrOn := settings.Connections{Sonarr: settings.Arr{Enabled: true, URL: "http://sonarr:8989"}}
	both := sonarrOn
	both.Radarr = settings.Arr{Enabled: true, URL: "http://radarr:7878"}
	recordedAt := func(t *testing.T, f *fixture) map[string]time.Time {
		t.Helper()
		out := map[string]time.Time{}
		for _, c := range read(t, f, (*settings.Tables).Indexer).ExpectedCallers {
			out[c.Arr] = c.RecordedAt.Time()
		}
		return out
	}
	indexerVersion := func(t *testing.T, f *fixture) uint64 {
		t.Helper()
		return read(t, f, func(s *settings.Tables, r *bolttable.ReadTx) (settings.Meta, error) {
			return s.Meta(r, settings.PartIndexer)
		}).Version
	}

	t.Run("enabling an arr restarts its expected callers", func(t *testing.T) {
		f := openSettings(t)
		conn := f.mustApply(t, &sonarrOn, 0, t0)
		ix := f.mustApply(t, &settings.Indexer{NyaaTorznabURL: url, ExpectedCallers: []settings.ExpectedCaller{sonarr, radarr}}, 0, t0)
		enabled := t0.Add(time.Hour)
		f.mustApply(t, &both, conn.Version, enabled)
		if got := recordedAt(t, f); !got["radarr"].Equal(enabled) || !got["sonarr"].Equal(t0) {
			t.Errorf("recorded at = %v, want Radarr at the enable (%v) and Sonarr unchanged (%v)", got, enabled, t0)
		}
		if got := indexerVersion(t, f); got != ix.Version+1 {
			t.Errorf("Indexer version = %d, want %d: the restart rewrote its row", got, ix.Version+1)
		}
		if _, err := f.apply(t, &settings.Indexer{NyaaTorznabURL: url, ExpectedCallers: []settings.ExpectedCaller{sonarr, radarr}}, ix.Version, enabled); !errors.As(err, new(*settings.StaleError)) {
			t.Errorf("an Indexer save loaded before the restart: err = %v, want *StaleError", err)
		}
		f.mustApply(t, &settings.Indexer{NyaaTorznabURL: url, ExpectedCallers: []settings.ExpectedCaller{sonarr, radarr}}, ix.Version+1, enabled.Add(time.Hour))
		if got := recordedAt(t, f); !got["radarr"].Equal(enabled) {
			t.Errorf("Radarr recorded at after an unchanged Indexer save = %v, want the enable's %v", got["radarr"], enabled)
		}
	})

	t.Run("a save that keeps or turns off an arr restarts nothing", func(t *testing.T) {
		f := openSettings(t)
		conn := f.mustApply(t, &both, 0, t0)
		ix := f.mustApply(t, &settings.Indexer{NyaaTorznabURL: url, ExpectedCallers: []settings.ExpectedCaller{sonarr, radarr}}, 0, t0)
		moved := both
		moved.Sonarr.URL = "http://sonarr.lan:8989"
		conn = f.mustApply(t, &moved, conn.Version, t0.Add(time.Hour))
		f.mustApply(t, &sonarrOn, conn.Version, t0.Add(2*time.Hour))
		if got := recordedAt(t, f); !got["radarr"].Equal(t0) || !got["sonarr"].Equal(t0) {
			t.Errorf("recorded at = %v, want both unchanged at %v", got, t0)
		}
		if got := indexerVersion(t, f); got != ix.Version {
			t.Errorf("Indexer version = %d, want %d", got, ix.Version)
		}
	})

	t.Run("RestartCallersOfKey restarts only the callers naming the key", func(t *testing.T) {
		f := openSettings(t)
		ix := f.mustApply(t, &settings.Indexer{NyaaTorznabURL: url, ExpectedCallers: []settings.ExpectedCaller{sonarr, radarr}}, 0, t0)
		revoked := t0.Add(time.Hour)
		restart := func(keyID uint64, at time.Time) {
			t.Helper()
			err := f.st.Write(t.Context(), settings.OpSave, func(tx *store.Tx) error { return f.set.RestartCallersOfKey(tx, keyID, at) })
			if err != nil {
				t.Fatalf("RestartCallersOfKey(%d): %v", keyID, err)
			}
		}
		restart(7, revoked)
		if got := recordedAt(t, f); !got["radarr"].Equal(revoked) || !got["sonarr"].Equal(t0) {
			t.Errorf("recorded at = %v, want Radarr at the revoke (%v) and Sonarr unchanged (%v)", got, revoked, t0)
		}
		restart(9, revoked.Add(time.Hour))
		if got := indexerVersion(t, f); got != ix.Version+1 {
			t.Errorf("Indexer version = %d, want %d: a key no caller names rewrites nothing", got, ix.Version+1)
		}
	})
}

func TestApplyStampsTheCadenceChange(t *testing.T) {
	changedAt := func(f *fixture) time.Time {
		c := read(t, f, (*settings.Tables).Checks)
		return c.ChangedAt()
	}
	t.Run("a save that changes the cadence records its commit time", func(t *testing.T) {
		f := openSettings(t)
		saved := f.mustApply(t, &settings.Checks{QuickIntervalMinutes: 360}, 0, t0)
		if got := changedAt(f); !got.Equal(t0) {
			t.Errorf("cadence_changed_at after 15 minutes to 6 hours = %v, want the commit time %v", got, t0)
		}
		if got := saved.Part.(*settings.Checks).ChangedAt(); !got.Equal(t0) {
			t.Errorf("the saved part's change time = %v, want %v", got, t0)
		}
		f.mustApply(t, &settings.Checks{TriggerOnly: true}, saved.Version, t0.Add(time.Hour))
		if got, want := changedAt(f), t0.Add(time.Hour); !got.Equal(want) {
			t.Errorf("cadence_changed_at after 6 hours to trigger-only = %v, want %v", got, want)
		}
	})
	t.Run("a save that keeps the cadence keeps the stored change time", func(t *testing.T) {
		f := openSettings(t)
		saved := f.mustApply(t, &settings.Checks{QuickIntervalMinutes: 60}, 0, t0)
		f.mustApply(t, &settings.Checks{QuickIntervalMinutes: 60, CadenceChangedAt: store.MillisOf(t0.Add(48 * time.Hour))},
			saved.Version, t0.Add(time.Hour))
		if got := changedAt(f); !got.Equal(t0) {
			t.Errorf("cadence_changed_at after resaving 60 minutes with a caller's time = %v, want the first change %v", got, t0)
		}
		f2 := openSettings(t)
		trig := f2.mustApply(t, &settings.Checks{TriggerOnly: true}, 0, t0)
		f2.mustApply(t, &settings.Checks{TriggerOnly: true, QuickIntervalMinutes: 90}, trig.Version, t0.Add(time.Hour))
		if got := changedAt(f2); !got.Equal(t0) {
			t.Errorf("cadence_changed_at after a trigger-only save that only moves the unused interval = %v, want %v", got, t0)
		}
	})
	t.Run("a first save of the default cadence records no change", func(t *testing.T) {
		f := openSettings(t)
		f.mustApply(t, &settings.Checks{}, 0, t0)
		if got := changedAt(f); !got.IsZero() {
			t.Errorf("cadence_changed_at after saving the default 15 minutes = %v, want zero", got)
		}
	})
}

func TestPartReadsTheStoredOrDefaultPart(t *testing.T) {
	f := openSettings(t)
	part := func(name settings.PartName) settings.Part {
		return read(t, f, func(s *settings.Tables, r *bolttable.ReadTx) (settings.Part, error) { return s.Part(r, name) })
	}
	if c, ok := part(settings.PartChecks).(*settings.Checks); !ok || c.QuickIntervalMinutes != 15 {
		t.Errorf("Part(checks) before any save = %#v, want the default 15-minute Checks part", part(settings.PartChecks))
	}
	f.mustApply(t, &settings.Display{Columns: []string{"title"}}, 0, t0)
	if d, ok := part(settings.PartDisplay).(*settings.Display); !ok || !slices.Equal(d.Columns, []string{"title"}) {
		t.Errorf("Part(display) after a save = %#v, want the saved columns [title]", part(settings.PartDisplay))
	}
	if p := part("alerting"); p != nil {
		t.Errorf("Part(alerting) = %#v, want nil for a name that is no part", p)
	}
}
