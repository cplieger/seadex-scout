// Temporary: removed in the first release one to two months after stable
// v3.0.0 (seadex-scout decisions `v2-seed-removal`).

package seedv2

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"log/slog"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"testing"
	"time"

	"github.com/cplieger/bolttable"
	"github.com/cplieger/go/slogx/capture"
	"github.com/cplieger/seadex-scout/internal/feedkeys"
	"github.com/cplieger/seadex-scout/internal/mapping"
	"github.com/cplieger/seadex-scout/internal/overrides"
	"github.com/cplieger/seadex-scout/internal/settings"
	"github.com/cplieger/seadex-scout/internal/store"
	"github.com/cplieger/seadex-scout/internal/tagfilter"
)

var seedAt = time.Date(2026, 11, 9, 12, 0, 0, 0, time.UTC)

// seedFixture is a store file over the user slices and a v2 config
// directory, opened as one daemon start would.
type seedFixture struct {
	// failRejudge makes the next start's overrides re-judge fail once.
	failRejudge error
	env         map[string]string
	path        string
	dir         string
	envFeedKey  string
	rejudges    int
}

func newSeedFixture(t *testing.T, files ...string) *seedFixture {
	t.Helper()
	f := &seedFixture{path: filepath.Join(t.TempDir(), "seadex-scout.db"), dir: t.TempDir(), env: map[string]string{}}
	for _, name := range files {
		data, err := os.ReadFile(filepath.Join("testdata", "v2", name))
		if err != nil {
			t.Fatal(err)
		}
		f.write(t, name, string(data))
	}
	return f
}

func (f *seedFixture) write(t *testing.T, name, data string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(f.dir, name), []byte(data), 0o600); err != nil {
		t.Fatal(err)
	}
}

func userSchema(t *testing.T) (*store.Schema, *settings.Tables, *overrides.Tables, *feedkeys.Tables) {
	t.Helper()
	s, err := store.NewSchema()
	if err != nil {
		t.Fatal(err)
	}
	set, err := settings.Declare(s)
	if err != nil {
		t.Fatal(err)
	}
	ov, err := overrides.Declare(s)
	if err != nil {
		t.Fatal(err)
	}
	keys, err := feedkeys.Declare(s)
	if err != nil {
		t.Fatal(err)
	}
	return s, set, ov, keys
}

// open opens the file as a start does, through the start transaction, and
// answers the seed's deps; the caller closes the store.
func (f *seedFixture) open(t *testing.T) *Deps {
	t.Helper()
	s, set, ov, keys := userSchema(t)
	st, err := store.Open(f.path, s, store.Options{Build: "test"})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	if err := st.Start(t.Context(), store.RestoreSteps{}); err != nil {
		t.Fatal(err)
	}
	set.Bind(settings.Hooks{
		Rejudge: func(*store.Tx) (settings.Rejudged, error) {
			f.rejudges++
			return settings.Rejudged{}, nil
		},
		Unconfigure: func(*store.Tx, settings.Removed, time.Time) error { return nil },
		PruneTags:   func(*store.Tx, func(string) bool) error { return nil },
	})
	ov.Bind(overrides.Hooks{Rejudge: func(*store.Tx) (overrides.Rejudged, error) {
		f.rejudges++
		err := f.failRejudge
		f.failRejudge = nil
		return overrides.Rejudged{}, err
	}})
	return &Deps{
		Store: st, Settings: set, Overrides: ov, FeedKeys: keys,
		LookupEnv:  lookupOf(f.env),
		Now:        func() time.Time { return seedAt },
		Dir:        f.dir,
		EnvFeedKey: f.envFeedKey,
	}
}

// start opens the file, runs the seed and closes the file.
func (f *seedFixture) start(t *testing.T) (ran bool, err error) {
	t.Helper()
	d := f.open(t)
	defer func() { _ = d.Store.Close() }()
	return Run(t.Context(), d)
}

func (f *seedFixture) mustSeed(t *testing.T) {
	t.Helper()
	if ran, err := f.start(t); err != nil || !ran {
		t.Fatalf("Run = %v, %v; want a seed", ran, err)
	}
}

// stored is what a seeded file holds.
type stored struct {
	conn      settings.Connections
	checks    settings.Checks
	filters   settings.Filters
	indexer   settings.Indexer
	versions  map[settings.PartName]uint64
	overrides []overrides.Override
	keys      []feedkeys.Key
}

func (f *seedFixture) read(t *testing.T) stored {
	t.Helper()
	d := f.open(t)
	defer func() { _ = d.Store.Close() }()
	var s stored
	err := d.Store.View(t.Context(), func(r *bolttable.ReadTx) error {
		var err error
		s.versions = map[settings.PartName]uint64{}
		for _, name := range settings.Parts() {
			m, merr := d.Settings.Meta(r, name)
			if merr != nil {
				return merr
			}
			s.versions[name] = m.Version
		}
		if s.conn, err = d.Settings.Connections(r); err != nil {
			return err
		}
		if s.checks, err = d.Settings.Checks(r); err != nil {
			return err
		}
		if s.filters, err = d.Settings.Filters(r); err != nil {
			return err
		}
		if s.indexer, err = d.Settings.Indexer(r); err != nil {
			return err
		}
		if s.overrides, err = d.Overrides.List(r); err != nil {
			return err
		}
		s.keys, err = d.FeedKeys.List(r)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	return s
}

// everyPartWritten fails unless every settings part holds version 1, the
// seed's write.
func everyPartWritten(t *testing.T, s *stored) {
	t.Helper()
	for _, name := range settings.Parts() {
		if s.versions[name] != 1 {
			t.Errorf("part %s at version %d, want 1: the seed writes every part", name, s.versions[name])
		}
	}
}

// seedLine is the one "v2 seed applied" line's level and attributes.
type seedLine struct {
	feedKey                                 string
	files, parts, refused, secrets, envURLs []string
	overrides                               []int
	level                                   slog.Level
}

func lineOf(t *testing.T, lines *capture.Recorder) seedLine {
	t.Helper()
	var out []seedLine
	for _, r := range lines.Records() {
		if r.Message != "v2 seed applied" {
			continue
		}
		l := seedLine{level: r.Level}
		r.Attrs(func(a slog.Attr) bool {
			switch v := a.Value.Any(); a.Key {
			case "files":
				l.files, _ = v.([]string)
			case "parts":
				l.parts, _ = v.([]string)
			case "refused":
				l.refused, _ = v.([]string)
			case "secrets_to_set":
				l.secrets, _ = v.([]string)
			case "env_urls":
				l.envURLs, _ = v.([]string)
			case "overrides":
				l.overrides, _ = v.([]int)
			case "feed_key":
				l.feedKey = a.Value.String()
			}
			return true
		})
		out = append(out, l)
	}
	if len(out) != 1 {
		t.Fatalf("%d v2 seed applied lines, want exactly one", len(out))
	}
	return out[0]
}

func allPartNames() []string {
	var out []string
	for _, p := range settings.Parts() {
		out = append(out, string(p))
	}
	return out
}

func sameSet(got, want []string) bool {
	return slices.Equal(slices.Sorted(slices.Values(got)), slices.Sorted(slices.Values(want)))
}

func TestSeedV2(t *testing.T) {
	t.Run("the v2 files seed every part, override and the feed key", func(t *testing.T) {
		f := newSeedFixture(t, ConfigFile, OverridesFile)
		f.env["SONARR_URL"] = "http://sonarr.example.com:8989"
		f.env["SEADEX_SCOUT_PROWLARR_KEY"] = "prowlarr-key"
		before := map[string][]byte{}
		for _, name := range []string{ConfigFile, OverridesFile} {
			before[name], _ = os.ReadFile(filepath.Join(f.dir, name))
		}
		lines := capture.Default(t)
		f.mustSeed(t)
		s := f.read(t)

		if s.conn.Sonarr != (settings.Arr{URL: "http://sonarr.example.com:8989", PublicURL: "https://sonarr.example.com", Enabled: true}) {
			t.Errorf("sonarr = %+v, want SONARR_URL resolved once, its public URL and on", s.conn.Sonarr)
		}
		if s.conn.Radarr != (settings.Arr{URL: "http://radarr.example.com:7878", Enabled: true}) {
			t.Errorf("radarr = %+v, want the file's URL and on", s.conn.Radarr)
		}
		if s.checks.QuickIntervalMinutes != 360 || s.checks.TriggerOnly {
			t.Errorf("checks = %+v, want poll_interval 6h as 360 minutes", s.checks)
		}
		dual := tagfilter.Canonical("Dual Audio")
		if len(s.filters.ExcludeTags) != 1 || !slices.Equal(s.filters.ExcludeTags[dual], []string{"feed"}) {
			t.Errorf("exclude_tags = %v, want only %q on feed: the unknown surface is refused", s.filters.ExcludeTags, dual)
		}
		if !slices.Equal(s.filters.ArrTagsInclude, []string{"anime"}) || s.filters.ArrTagsExclude != nil {
			t.Errorf("arr tags = %v / %v, want [anime] and the blank tag refused", s.filters.ArrTagsInclude, s.filters.ArrTagsExclude)
		}
		if !slices.Equal(s.filters.Ignore, []int{21519, 154587}) || !s.filters.ExcludeRemux || !s.filters.AnimeBytes {
			t.Errorf("filters = %+v, want ignore, exclude_remux and animebytes", s.filters)
		}
		if s.indexer.NyaaTorznabURL != "http://prowlarr.example.com:9696/1/api" || s.indexer.ABTorznabURL != "" {
			t.Errorf("indexer = %+v, want the Nyaa URL and the credentialed AB URL left at its default", s.indexer)
		}
		if len(s.overrides) != 1 || s.overrides[0].Record.AniListID != 21 || s.overrides[0].Record.SeasonTvdb != 1 {
			t.Errorf("overrides = %+v, want the one valid record", s.overrides)
		}
		wantHash := sha256.Sum256([]byte("v2-feed-key-0123456789"))
		if len(s.keys) != 1 || s.keys[0].Name != FeedKeyName || string(s.keys[0].Hash) != hex.EncodeToString(wantHash[:]) {
			t.Fatalf("feed keys = %+v, want one key named %q holding the v2 key's hash", s.keys, FeedKeyName)
		}
		if k := s.keys[0]; k.Prefix != "" || k.Suffix != "" {
			t.Errorf("feed key display = %q...%q, want none: no part of the plaintext is stored", k.Prefix, k.Suffix)
		}
		if f.rejudges == 0 {
			t.Error("the seed's saves never re-judged")
		}
		everyPartWritten(t, &s)

		l := lineOf(t, lines)
		if l.level != slog.LevelWarn {
			t.Errorf("line level = %v, want WARN: it names refused values", l.level)
		}
		if !sameSet(l.parts, allPartNames()) {
			t.Errorf("line parts = %v, want every part %v", l.parts, allPartNames())
		}
		if !slices.Equal(l.overrides, []int{21}) {
			t.Errorf("line overrides = %v, want [21]", l.overrides)
		}
		wantRefused := []string{
			"filters.arr_tags_exclude[0]:" + settings.CodeRequired,
			"filters.exclude_tags.remux:" + settings.CodeUnknown,
			"indexer.ab_torznab_url:" + settings.CodeInvalidURL,
			"overrides[1].anilist_id:invalid",
		}
		if !sameSet(l.refused, wantRefused) {
			t.Errorf("line refused = %v, want exactly %v", l.refused, wantRefused)
		}
		if !slices.Equal(l.secrets, []string{string(settings.SecretRadarrAPIKey)}) {
			t.Errorf("line secrets = %v, want the literal radarr key's fixed variable only", l.secrets)
		}
		if !slices.Equal(l.envURLs, []string{"SONARR_URL"}) || l.feedKey != feedKeyStored {
			t.Errorf("line env URLs = %v, feed key = %q; want [SONARR_URL] and %s", l.envURLs, l.feedKey, feedKeyStored)
		}
		if !sameSet(l.files, []string{ConfigFile + ":read", OverridesFile + ":read"}) {
			t.Errorf("line files = %v, want both files read", l.files)
		}
		for _, name := range []string{ConfigFile, OverridesFile} {
			after, _ := os.ReadFile(filepath.Join(f.dir, name))
			if !bytes.Equal(after, before[name]) {
				t.Errorf("%s changed", name)
			}
		}
	})

	t.Run("overrides.json is read as v2 read it, and each record is saved as the editor writes it", func(t *testing.T) {
		f := newSeedFixture(t)
		f.write(t, OverridesFile, `[
			{"anilist_id": 21, "type": "TV", "tvdb_id": 81797, "season_kind": "present", "season_tvdb": 1},
			{"AniList_ID": 22, "TVDB_ID": 100, "Season_Kind": "absent"},
			{"anilist_id": 23, "tmdb_movies": [5], "parts": [{"anidb_id": 9}], "note": "x"},
			{"anilist_id": 24, "type": "movie", "tmdb_movies": [6]},
			{"anilist_id": 25, "imdb_ids": ["tt1"]},
			{"anilist_id": 26, "type": "TV", "tvdb_id": 10}
		]`)
		lines := capture.Default(t)
		f.mustSeed(t)
		s := f.read(t)
		got := map[int]mapping.Record{}
		for _, o := range s.overrides {
			got[o.Record.AniListID] = o.Record
		}
		want := map[int]mapping.Record{
			21: {AniListID: 21, TvdbID: 81797, SeasonKind: mapping.SeasonPresent, SeasonTvdb: 1},
			22: {AniListID: 22, TvdbID: 100, SeasonKind: mapping.SeasonAbsent},
			23: {AniListID: 23, TmdbMovies: []int{5}},
			24: {AniListID: 24, TmdbMovies: []int{6}},
		}
		if !reflect.DeepEqual(got, want) {
			t.Errorf("overrides = %+v\nwant %+v", got, want)
		}
		l := lineOf(t, lines)
		wantRefused := []string{"overrides[4].imdb_ids:" + CodeRetiredKey, "overrides[5].season_kind:" + CodeSeasonRequired}
		if !sameSet(l.refused, wantRefused) {
			t.Errorf("line refused = %v, want exactly %v", l.refused, wantRefused)
		}
		if !slices.Equal(l.overrides, []int{21, 22, 23, 24}) {
			t.Errorf("line overrides = %v, want [21 22 23 24]", l.overrides)
		}
	})

	t.Run("the repository's v2 fixture seeds the arr and the feed", func(t *testing.T) {
		data, err := os.ReadFile(filepath.Join("..", "..", "tests", "fixtures", "config.yaml"))
		if err != nil {
			t.Fatal(err)
		}
		f := newSeedFixture(t)
		f.write(t, ConfigFile, string(data))
		f.env["SONARR_URL"] = "http://sonarr.example.com:8989"
		f.env["SEADEX_SCOUT_FEED_KEY"] = "env-feed-key"
		f.envFeedKey = "env-feed-key"
		lines := capture.Default(t)
		f.mustSeed(t)
		s := f.read(t)
		if !s.conn.Sonarr.Enabled || s.conn.Sonarr.URL != "http://sonarr.example.com:8989" || !s.indexer.Configured() {
			t.Errorf("connections = %+v, indexer = %+v; want Sonarr on at SONARR_URL and the feed configured", s.conn, s.indexer)
		}
		if l := lineOf(t, lines); !slices.Equal(l.secrets, []string{string(settings.SecretRadarrAPIKey)}) || l.level != slog.LevelWarn {
			t.Errorf("line secrets = %v at %v, want the literal radarr key's variable at WARN", l.secrets, l.level)
		}
	})

	t.Run("a refused value is named and its part is written at its default", func(t *testing.T) {
		f := newSeedFixture(t)
		f.write(t, ConfigFile, "poll_interval: \"5m\"\n")
		lines := capture.Default(t)
		f.mustSeed(t)
		s := f.read(t)
		if s.checks != settings.DefaultOf[settings.Checks]() {
			t.Errorf("checks = %+v, want the default", s.checks)
		}
		everyPartWritten(t, &s)
		l := lineOf(t, lines)
		if want := []string{"checks.quick_interval_minutes:" + settings.CodeOutOfRange}; !slices.Equal(l.refused, want) || l.level != slog.LevelWarn {
			t.Errorf("line refused = %v at %v, want %v at WARN", l.refused, l.level, want)
		}
	})

	t.Run("a feed key equal to SEADEX_SCOUT_FEED_KEY is not stored", func(t *testing.T) {
		f := newSeedFixture(t)
		f.write(t, ConfigFile, "indexer:\n  feed_api_key: \"${SEADEX_SCOUT_FEED_KEY}\"\n")
		f.env["SEADEX_SCOUT_FEED_KEY"] = "env-feed-key"
		f.envFeedKey = "env-feed-key"
		lines := capture.Default(t)
		f.mustSeed(t)
		s := f.read(t)
		if l := lineOf(t, lines); len(s.keys) != 0 || l.feedKey != feedKeyEnv {
			t.Errorf("feed keys = %+v, line feed key %q; want none stored and %s", s.keys, l.feedKey, feedKeyEnv)
		}
	})

	t.Run("an unparseable config.yaml writes nothing from it and the environment URLs still seed", func(t *testing.T) {
		f := newSeedFixture(t)
		f.write(t, ConfigFile, "sonarr: [\n  url: \"http://ignored.example.com\"\npoll_interval: 6h\n")
		f.env["SONARR_URL"] = "http://sonarr.example.com:8989"
		lines := capture.Default(t)
		f.mustSeed(t)
		s := f.read(t)
		if s.conn.Sonarr.URL != "http://sonarr.example.com:8989" || !s.conn.Sonarr.Enabled {
			t.Errorf("sonarr = %+v, want SONARR_URL and on", s.conn.Sonarr)
		}
		if s.checks != settings.DefaultOf[settings.Checks]() {
			t.Errorf("checks = %+v, want the default: nothing from the file is written", s.checks)
		}
		if l := lineOf(t, lines); !slices.Equal(l.files, []string{ConfigFile + ":unreadable"}) {
			t.Errorf("line files = %v, want config.yaml unreadable", l.files)
		}
	})

	t.Run("with no config.yaml SONARR_URL and RADARR_URL seed Connections and enable those arrs", func(t *testing.T) {
		f := newSeedFixture(t)
		f.env["SONARR_URL"] = "http://sonarr.example.com:8989"
		f.env["RADARR_URL"] = "http://radarr.example.com:7878"
		lines := capture.Default(t)
		f.mustSeed(t)
		s := f.read(t)
		if !s.conn.Sonarr.Enabled || !s.conn.Radarr.Enabled || s.conn.Radarr.URL != "http://radarr.example.com:7878" {
			t.Errorf("connections = %+v, want both arrs on at their URLs", s.conn)
		}
		l := lineOf(t, lines)
		if !sameSet(l.envURLs, []string{"SONARR_URL", "RADARR_URL"}) || len(l.files) != 0 || l.level != slog.LevelInfo {
			t.Errorf("line env URLs = %v, files = %v at %v; want both variables, no file, at INFO", l.envURLs, l.files, l.level)
		}
	})

	t.Run("a refused environment URL is named and leaves the arr off", func(t *testing.T) {
		f := newSeedFixture(t)
		f.env["SONARR_URL"] = "http://user:secret@sonarr.example.com"
		f.env["RADARR_URL"] = "http://radarr.example.com:7878"
		lines := capture.Default(t)
		f.mustSeed(t)
		s := f.read(t)
		l := lineOf(t, lines)
		if s.conn.Sonarr != (settings.Arr{}) || !slices.Contains(l.refused, "connections.sonarr.url:"+settings.CodeInvalidURL) {
			t.Errorf("sonarr = %+v, line refused %v; want the default and the URL named", s.conn.Sonarr, l.refused)
		}
		if s.conn.Radarr != (settings.Arr{URL: "http://radarr.example.com:7878", Enabled: true}) {
			t.Errorf("radarr = %+v, want it seeded beside the refused Sonarr URL", s.conn.Radarr)
		}
	})

	t.Run("nothing to seed still writes every part, once", func(t *testing.T) {
		f := newSeedFixture(t)
		f.mustSeed(t)
		s := f.read(t)
		everyPartWritten(t, &s)
		f.env["SONARR_URL"] = "http://sonarr.example.com:8989"
		lines := capture.Default(t)
		if ran, err := f.start(t); ran || err != nil {
			t.Errorf("second start: Run = %v, %v; want no seed", ran, err)
		}
		if s := f.read(t); s.conn.Sonarr.URL != "" || s.versions[settings.PartConnections] != 1 {
			t.Errorf("connections = %+v at version %d; a second start seeded", s.conn, s.versions[settings.PartConnections])
		}
		if lines.Contains("SONARR_URL") || lines.CountExact("v2 seed applied") != 0 {
			t.Errorf("second start logged %q; want nothing about the seed or SONARR_URL", lines.Messages())
		}
	})

	t.Run("a start with settings present never seeds", func(t *testing.T) {
		f := newSeedFixture(t, ConfigFile)
		d := f.open(t)
		err := d.Store.Write(t.Context(), settings.OpSave, func(tx *store.Tx) error {
			_, err := d.Settings.Apply(tx, &settings.Display{ShortcutsOff: true}, 0, seedAt)
			return err
		})
		_ = d.Store.Close()
		if err != nil {
			t.Fatal(err)
		}
		if ran, err := f.start(t); ran || err != nil {
			t.Errorf("Run = %v, %v; want no seed", ran, err)
		}
		if s := f.read(t); s.versions[settings.PartConnections] != 0 {
			t.Errorf("connections version %d; want unwritten", s.versions[settings.PartConnections])
		}
	})

	t.Run("a store reset file never seeds", func(t *testing.T) {
		f := newSeedFixture(t, ConfigFile)
		_ = f.read(t)
		s, _, _, _ := userSchema(t)
		if _, err := store.Reset(f.path, s, store.Options{Build: "test"}); err != nil {
			t.Fatal(err)
		}
		if ran, err := f.start(t); ran || err != nil {
			t.Errorf("Run = %v, %v; want no seed", ran, err)
		}
	})

	t.Run("a failed seed transaction leaves no settings and the next start seeds", func(t *testing.T) {
		f := newSeedFixture(t, ConfigFile, OverridesFile)
		f.failRejudge = errors.New("planted")
		if ran, err := f.start(t); ran || err == nil {
			t.Fatalf("Run = %v, %v; want the planted failure", ran, err)
		}
		if s := f.read(t); s.versions[settings.PartConnections] != 0 || len(s.overrides) != 0 {
			t.Fatalf("after the failure: connections version %d, overrides %d; want none",
				s.versions[settings.PartConnections], len(s.overrides))
		}
		f.mustSeed(t)
		if s := f.read(t); len(s.overrides) != 1 {
			t.Errorf("overrides %d; want the seed", len(s.overrides))
		}
	})
}
