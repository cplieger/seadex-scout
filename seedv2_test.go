// Temporary: removed in the first release one to two months after stable
// v3.0.0 (seadex-scout decisions `v2-seed-removal`).

package main

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/cplieger/go/envx"
	"github.com/cplieger/go/slogx/capture"
	"github.com/cplieger/seadex-scout/internal/healthmark"
	"github.com/cplieger/seadex-scout/internal/overrides"
	"github.com/cplieger/seadex-scout/internal/settings"
	"github.com/cplieger/seadex-scout/internal/store"
	"go.etcd.io/bbolt"
)

// v2Config is the config.yaml of a v2 install whose Sonarr is the fake at
// sonarrURL's variable and whose Nyaa feed is Prowlarr's fake.
func v2Config(prowlarr string) string {
	return fmt.Sprintf(`sonarr:
  url: "${SONARR_URL}"
  api_key: "${SONARR_API_KEY}"
poll_interval: "6h"
filters:
  ignore: [154587]
indexer:
  feed_api_key: "v2-feed-key-0123456789"
  nyaa_torznab_url: %q
`, prowlarr+"/1/api")
}

const v2Overrides = `[{"anilist_id": 21, "tvdb_id": 81797, "season_kind": "present", "season_tvdb": 1}]`

// v2Dir writes a v2 install's files into dir.
func v2Dir(t harnessT, dir string, up *upstreamFakes, files map[string]string) {
	t.Helper()
	if files == nil {
		files = map[string]string{"config.yaml": v2Config(up.prowlarr.URL), "overrides.json": v2Overrides, "state.json": "{}"}
	}
	for name, data := range files {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(data), 0o600); err != nil {
			t.Fatal(err)
		}
	}
}

// v2Daemon is the daemon composed over the store in dir, with the v2
// upgrade reading dir and env, as an upgraded container's start does.
type v2Daemon struct {
	c     composed
	marks *healthmark.Status
	armed *armedFault
}

func startV2(t harnessT, dir string, up *upstreamFakes, env map[string]string, o harnessOptions) *v2Daemon {
	t.Helper()
	clock, armed := newHarnessClock(), &armedFault{}
	s, err := newStoreSchema(clock.Now)
	if err != nil {
		t.Fatal(err)
	}
	d := composeDeps{
		secretVars: harnessVars(env),
		marks:      healthmark.New(),
		clock:      clock,
		schema:     s,
		path:       filepath.Join(dir, "seadex-scout.db"),
		setupToken: filepath.Join(dir, "run", "setup-token"),
		keyPath:    filepath.Join(dir, "keys", "seadex-scout.key"),
		open:       o.storeOptions(armed),
		upstream:   up.upstreams(),
		v2: &v2Upgrade{dir: dir, lookupEnv: func(name string) (string, bool) {
			v, ok := env[name]
			return v, ok
		}},
	}
	c, held, err := compose(t.Context(), &d)
	if err != nil || held != nil {
		t.Fatalf("compose = hold %v, error %v", held, err)
	}
	return &v2Daemon{c: c, marks: d.marks, armed: armed}
}

func (v *v2Daemon) close(t harnessT) {
	t.Helper()
	v.c.cleanup()
	v.c.indexer.cleanup()
	if err := v.c.db.db.Close(); err != nil {
		t.Errorf("store.Close: %v", err)
	}
	closeKeyFile(v.c.keyFile)
	v.marks.Close()
}

// v2State is what a start leaves of the seed: the Connections and Filters
// parts, every part's version and the overrides.
type v2State struct {
	conn      settings.Connections
	filters   settings.Filters
	versions  map[settings.PartName]uint64
	overrides []overrides.Override
}

func (v *v2Daemon) state(t harnessT) v2State {
	t.Helper()
	return readV2State(t, v.c.db.db, &v.c.schema)
}

// readV2State reads what st holds of the seed, through tables.
func readV2State(t harnessT, st *store.Store, tables *storeSchema) v2State {
	t.Helper()
	s := v2State{versions: map[settings.PartName]uint64{}}
	err := st.View(t.Context(), func(r *store.ReadTx) (err error) {
		for _, name := range settings.Parts() {
			m, merr := tables.settings.Meta(r, name)
			if merr != nil {
				return merr
			}
			s.versions[name] = m.Version
		}
		if s.conn, err = tables.settings.Connections(r); err != nil {
			return err
		}
		if s.filters, err = tables.settings.Filters(r); err != nil {
			return err
		}
		s.overrides, err = tables.overrides.List(r)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	return s
}

// seeded reports whether the seed's write committed: it writes every part.
func (s *v2State) seeded() bool {
	for _, v := range s.versions {
		if v == 0 {
			return false
		}
	}
	return len(s.versions) > 0
}

// unwritten reports whether no part holds a row.
func (s *v2State) unwritten() bool {
	for _, v := range s.versions {
		if v != 0 {
			return false
		}
	}
	return true
}

// wantSeeded fails unless s is the seed of v2Dir's default files.
func wantSeeded(t *testing.T, s *v2State, sonarrURL string) {
	t.Helper()
	if !s.seeded() {
		t.Fatalf("part versions = %v, want every part written by the seed", s.versions)
	}
	if !s.conn.Sonarr.Enabled || s.conn.Sonarr.URL != sonarrURL || s.conn.Radarr.Enabled {
		t.Errorf("Connections = %+v, want Sonarr on at %s and Radarr off", s.conn, sonarrURL)
	}
	if !slices.Equal(s.filters.Ignore, []int{154587}) {
		t.Errorf("filters.ignore = %v, want [154587]", s.filters.Ignore)
	}
	if len(s.overrides) != 1 || s.overrides[0].Record.AniListID != 21 {
		t.Errorf("overrides = %+v, want AniList 21's", s.overrides)
	}
}

// wantNoMetaSeed fails if the store's meta row holds anything about a seed.
func wantNoMetaSeed(t *testing.T, path string) {
	t.Helper()
	raw := rawMetaStore(t, path)
	if strings.Contains(string(raw), "seed") {
		t.Errorf("meta.store = %s, want no seed field", raw)
	}
}

func TestStartSeedsV2(t *testing.T) {
	t.Run("a first start seeds before it reads the settings", func(t *testing.T) {
		dir, up := t.TempDir(), newUpstreamFakes(t)
		v2Dir(t, dir, up, nil)
		v := startV2(t, dir, up, map[string]string{"SONARR_URL": up.sonarr.URL}, harnessOptions{})

		s := v.state(t)
		wantSeeded(t, &s, up.sonarr.URL)
		if v.c.indexer.indexer == nil {
			t.Error("the Torznab feed is not built: compose read the settings before the seed")
		}
		if got := v.c.fetch.arrs.sonarr; got == nil {
			t.Error("the Sonarr client is not built: compose read the settings before the seed")
		}
		v.close(t)
		wantNoMetaSeed(t, filepath.Join(dir, "seadex-scout.db"))
	})

	t.Run("a second start does not seed again", func(t *testing.T) {
		dir, up := t.TempDir(), newUpstreamFakes(t)
		v2Dir(t, dir, up, nil)
		env := map[string]string{"SONARR_URL": up.sonarr.URL}
		v := startV2(t, dir, up, env, harnessOptions{})
		first := v.state(t)
		v.close(t)
		v2Dir(t, dir, up, map[string]string{"config.yaml": "poll_interval: \"12h\"\n"})

		rec := capture.Default(t)
		v = startV2(t, dir, up, env, harnessOptions{})
		defer v.close(t)
		if got := v.state(t); !maps.Equal(got.versions, first.versions) {
			t.Errorf("the second start seeded: part versions %v, want the first's %v", got.versions, first.versions)
		}
		if rec.CountExact("v2 seed applied") != 0 {
			t.Errorf("the second start logged a seed line: %q", rec.Messages())
		}
	})

	t.Run("a failed seed commit stops the store, and the next start seeds", func(t *testing.T) {
		dir, up := t.TempDir(), newUpstreamFakes(t)
		v2Dir(t, dir, up, nil)
		env := map[string]string{"SONARR_URL": up.sonarr.URL}
		rec := capture.Default(t)
		errSeedFault := errors.New("seed fault")
		fault := harnessOptions{commitFault: func(ctx context.Context) error {
			if op, _ := store.OpOf(ctx); op == store.OpSeed.Name {
				return errSeedFault
			}
			return nil
		}}
		v := startV2(t, dir, up, env, fault)
		if n := v.armed.unknown.Load(); n != 1 {
			t.Errorf("OnCommitUnknown called %d times by the failed seed, want 1", n)
		}
		if got := rec.CountLevel(slog.LevelError, "store write failed"); got != 1 {
			t.Errorf("store write failed ERROR lines = %d, want 1; lines %q", got, rec.Messages())
		}
		if got, _ := rec.AttrValueExact("store write failed", "op"); got != store.OpSeed.Name {
			t.Errorf("store write failed op = %q, want %q", got, store.OpSeed.Name)
		}
		if got := rec.CountExact("v2 seed failed; the start continues and the next start seeds again"); got != 0 {
			t.Errorf("the start that ends logged that it continues %d times", got)
		}
		if s := v.state(t); !s.unwritten() {
			t.Errorf("after the failed seed: part versions %v; want no part written", s.versions)
		}
		v.close(t)

		v = startV2(t, dir, up, env, harnessOptions{})
		defer v.close(t)
		s := v.state(t)
		wantSeeded(t, &s, up.sonarr.URL)
	})

	t.Run("a v2 file that does not parse never fails the start", func(t *testing.T) {
		dir, up := t.TempDir(), newUpstreamFakes(t)
		v2Dir(t, dir, up, map[string]string{"config.yaml": "sonarr: [\n", "overrides.json": "{"})
		rec := capture.Default(t)
		v := startV2(t, dir, up, map[string]string{"SONARR_URL": up.sonarr.URL}, harnessOptions{})
		defer v.close(t)

		s := v.state(t)
		if !s.seeded() || s.conn.Sonarr.URL != up.sonarr.URL {
			t.Errorf("part versions %v, Sonarr URL %q; want every part and SONARR_URL's %q", s.versions, s.conn.Sonarr.URL, up.sonarr.URL)
		}
		files, _ := rec.AttrValueExact("v2 seed applied", "files")
		for _, name := range []string{"config.yaml:unreadable", "overrides.json:unreadable"} {
			if !strings.Contains(files, name) {
				t.Errorf("v2 seed applied files = %s, want %s", files, name)
			}
		}
	})

	t.Run("v2 files left in /config raise no health notice and no start line", func(t *testing.T) {
		dir, up := t.TempDir(), newUpstreamFakes(t)
		v2Dir(t, dir, up, nil)
		v := startV2(t, dir, up, map[string]string{"SONARR_URL": up.sonarr.URL}, harnessOptions{})
		v.close(t)

		rec := capture.Default(t)
		v = startV2(t, dir, up, map[string]string{"SONARR_URL": up.radarr.URL}, harnessOptions{})
		defer v.close(t)
		if n := apiHealth(t, v.c.reads).Notices; len(n) != 0 {
			t.Errorf("GET /api/v1/health notices = %+v, want none while v2 files sit in /config", n)
		}
		if rec.Contains("SONARR_URL") || rec.Contains("v2 files") {
			t.Errorf("a start with SONARR_URL unlike the stored URL logged about it: %q", rec.Messages())
		}
	})
}

// TestSeedLine reads the seed's one start line over a composed daemon: each
// refused value by part and field with its code and each secret to set,
// never a value.
func TestSeedLine(t *testing.T) {
	dir, up := t.TempDir(), newUpstreamFakes(t)
	v2Dir(t, dir, up, map[string]string{"config.yaml": `sonarr:
  url: "${SONARR_URL}"
radarr:
  url: "http://radarr.example.com:7878"
  api_key: "radarr-literal"
poll_interval: "5m"
indexer:
  ab_passkey: "ab-literal"
`})
	rec := capture.Default(t)
	v := startV2(t, dir, up, map[string]string{"SONARR_URL": up.sonarr.URL}, harnessOptions{})
	defer v.close(t)

	if got := rec.CountLevel(slog.LevelWarn, "v2 seed applied"); got != 1 {
		t.Fatalf("v2 seed applied WARN lines = %d, want 1: %q", got, rec.Messages())
	}
	refused, _ := rec.AttrValueExact("v2 seed applied", "refused")
	if !strings.Contains(refused, "checks.quick_interval_minutes:"+settings.CodeOutOfRange) {
		t.Errorf("refused = %s, want checks.quick_interval_minutes with %s", refused, settings.CodeOutOfRange)
	}
	secrets, _ := rec.AttrValueExact("v2 seed applied", "secrets_to_set")
	for _, name := range []string{"RADARR_API_KEY", "SEADEX_SCOUT_AB_PASSKEY"} {
		if !strings.Contains(secrets, name) {
			t.Errorf("secrets_to_set = %s, want %s", secrets, name)
		}
	}
	for _, r := range rec.Records() {
		var b strings.Builder
		r.Attrs(func(a slog.Attr) bool { b.WriteString(a.Value.String()); return true })
		if strings.Contains(b.String(), "literal") {
			t.Errorf("line %q carries a secret value: %s", r.Message, b.String())
		}
	}
}

// rawMetaStore reads the meta.store row's bytes of the closed store at path
// through raw bbolt.
func rawMetaStore(t *testing.T, path string) []byte {
	t.Helper()
	db, err := bbolt.Open(path, 0o600, &bbolt.Options{ReadOnly: true})
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	var out []byte
	err = db.View(func(tx *bbolt.Tx) error {
		ns := tx.Bucket([]byte(store.NSMeta.Name))
		if ns == nil {
			return errors.New("the file has no meta namespace")
		}
		b := ns.Bucket([]byte{store.MetaStore.Prefix})
		if b == nil {
			return errors.New("the file has no meta.store table")
		}
		_, v := b.Cursor().First()
		out = bytes.Clone(v)
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return out
}

// storedV2State opens the closed store at path with the daemon's schema and
// no start step, and reads what it holds of the seed.
func storedV2State(t *testing.T, path string) v2State {
	t.Helper()
	s, err := newStoreSchema(time.Now)
	if err != nil {
		t.Fatal(err)
	}
	st, err := store.Open(path, s.schema, store.Options{Build: "harness"})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = st.Close() }()
	return readV2State(t, st, &s)
}

// harnessVars are the seed's variables: env's, then the harness keys, each
// from its plain variable.
type harnessVars map[string]string

func (e harnessVars) Read(name settings.SecretName) (string, envx.SecretSource, error) {
	if v, ok := e[string(name)]; ok {
		return v, envx.SecretSourceEnv, nil
	}
	if v := harnessKeys.byName()[name]; v != "" {
		return v, envx.SecretSourceEnv, nil
	}
	return "", envx.SecretSourceNone, nil
}

func (e harnessVars) Set(name settings.SecretName) bool {
	v, _, _ := e.Read(name)
	return v != ""
}
