//go:build functional

// Temporary: removed in the first release one to two months after stable
// v3.0.0 (seadex-scout decisions `v2-seed-removal`).

package functional

import (
	"bytes"
	"encoding/xml"
	"maps"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/cplieger/seadex-scout/internal/passes"
	"github.com/cplieger/seadex-scout/internal/settings"
)

// v2Files are a v2 install's files: the fixture config.yaml and the
// overrides, state and feed files beside it.
func v2Files(t *testing.T) map[string][]byte {
	t.Helper()
	out := map[string][]byte{}
	for name, path := range map[string]string{
		"config.yaml":    filepath.Join("..", "fixtures", "config.yaml"),
		"overrides.json": filepath.Join("testdata", "v2", "overrides.json"),
		"state.json":     filepath.Join("testdata", "v2", "state.json"),
		"feed.json":      filepath.Join("testdata", "v2", "feed.json"),
	} {
		b, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		out[name] = b
	}
	return out
}

func wantFilesUnchanged(t *testing.T, dir string, files map[string][]byte) {
	t.Helper()
	for name, want := range files {
		if got, err := os.ReadFile(filepath.Join(dir, name)); err != nil || !bytes.Equal(got, want) {
			t.Errorf("v2's %s changed (read error %v)", name, err)
		}
	}
}

// rssGUIDs are the item guids of a Torznab RSS answer.
func rssGUIDs(t *testing.T, body []byte) []string {
	t.Helper()
	var doc struct {
		Items []struct {
			GUID string `xml:"guid"`
		} `xml:"channel>item"`
	}
	if err := xml.Unmarshal(body, &doc); err != nil {
		t.Fatalf("the RSS answer is not XML: %v\n%s", err, body)
	}
	out := []string{}
	for _, it := range doc.Items {
		out = append(out, it.GUID)
	}
	return out
}

// The headless v2 upgrade: an install that never opens the web UI starts on
// its v2 files and keeps working.
func TestHeadlessV2Upgrade(t *testing.T) {
	u := startUpstream(t)
	dir := t.TempDir()
	files := v2Files(t)
	for name, b := range files {
		if err := os.WriteFile(filepath.Join(dir, name), b, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	env := u.env(dir, append(u.sonarrEnv(), "SEADEX_SCOUT_PROWLARR_KEY="+prowlarrKey, "SEADEX_SCOUT_FEED_KEY="+feedKey)...)

	d := startDaemon(t, env)
	seedLine := d.logs.wait(t, "v2 seed applied line", 1, withMsg("v2 seed applied"))
	full := d.waitPass(t, passes.KindFull, 1)
	baselined := d.logs.wait(t, "feed baseline line", 1, withMsg("feed published"))
	d.waitHealthy(t)

	t.Run("the first full check runs against the upstreams", func(t *testing.T) {
		if got := full.str("outcome"); got != string(passes.ResultOK) {
			t.Errorf("first full check outcome = %q, want ok; output:\n%s", got, d.logs.output())
		}
		if !d.running() {
			t.Fatal("the daemon exited")
		}
		if code, body := d.getOps(t, "/healthz"); code != 200 {
			t.Errorf("GET /healthz = %d %s, want 200", code, body)
		}
	})
	t.Run("the first publish forfeits the whole curation set", func(t *testing.T) {
		if n, _ := baselined["forfeited"].(float64); n < 1 {
			t.Errorf("baseline forfeited = %v, want the judged upgrade forfeited", baselined["forfeited"])
		}
		code, body := d.get(t, "/nyaa/api?"+url.Values{"t": {"search"}, "apikey": {feedKey}}.Encode())
		if code != 200 {
			t.Fatalf("RSS read = %d %s, want 200", code, body)
		}
		if got := rssGUIDs(t, body); !slices.Equal(got, []string{"seadex-scout:bootstrap"}) {
			t.Errorf("RSS items = %q, want the bootstrap item alone", got)
		}
	})
	t.Run("the leftover files raise no line", func(t *testing.T) {
		if got := d.logs.all(func(r logRecord) bool { return strings.Contains(r.msg(), "v2 files") }); len(got) != 0 {
			t.Errorf("%d lines about the leftover v2 files, want none", len(got))
		}
	})
	t.Run("the seed line names what it read, refused and needs set", func(t *testing.T) {
		if got := seedLine.strs("secrets_to_set"); !slices.Equal(got, []string{string(settings.SecretRadarrAPIKey)}) {
			t.Errorf("secrets to set = %q, want [RADARR_API_KEY]", got)
		}
		if got := seedLine.strs("refused"); !slices.Contains(got, "checks.quick_interval_minutes:out_of_range") {
			t.Errorf("refused = %q, want checks.quick_interval_minutes:out_of_range", got)
		}
		if got := seedLine.str("feed_key"); got != "env" {
			t.Errorf("feed_key = %q, want env: config.yaml's key is SEADEX_SCOUT_FEED_KEY's", got)
		}
		got := seedLine.strs("files")
		slices.Sort(got)
		if want := []string{"config.yaml:read", "overrides.json:read"}; !slices.Equal(got, want) {
			t.Errorf("files = %q, want %q, and never state.json or feed.json", got, want)
		}
		if out := d.logs.output(); strings.Contains(out, "radarr-literal-key") || strings.Contains(out, sonarrKey) || strings.Contains(out, feedKey) {
			t.Errorf("a secret value reached the log:\n%s", out)
		}
	})
	d.stop(t)
	wantFilesUnchanged(t, dir, files)
	first := readState(t, dir)

	t.Run("the settings and overrides are the files'", func(t *testing.T) {
		s := first
		// The v2 seed writes every part once, then the secrets seed writes
		// the parts whose secret variables are set.
		seededParts := map[settings.PartName]bool{settings.PartConnections: true, settings.PartIndexer: true}
		for _, name := range settings.Parts() {
			want := uint64(1)
			if seededParts[name] {
				want = 2
			}
			if s.Versions[name] != want {
				t.Errorf("part %s at version %d, want %d", name, s.Versions[name], want)
			}
		}
		if c := s.Connections; !c.Sonarr.Enabled || c.Sonarr.URL != u.Sonarr.URL() || c.Radarr.Enabled {
			t.Errorf("Connections = %+v, want Sonarr on at SONARR_URL and Radarr off", c)
		}
		if !slices.Equal(s.Filters.Ignore, []int{154587}) {
			t.Errorf("filters.ignore = %v, want [154587]", s.Filters.Ignore)
		}
		if s.Indexer.NyaaTorznabURL != "http://127.0.0.1:1/1/api" {
			t.Errorf("Indexer = %+v, want config.yaml's Nyaa URL", s.Indexer)
		}
		if len(s.Overrides) != 1 || s.Overrides[0].Record.AniListID != 21 || s.Overrides[0].Record.TvdbID != 81797 {
			t.Errorf("overrides = %+v, want overrides.json's AniList 21 on TVDB 81797", s.Overrides)
		}
		if s.Checks != settings.DefaultOf[settings.Checks]() {
			t.Errorf("Checks = %+v, want the default: v2's poll_interval is refused", s.Checks)
		}
		if len(s.Runs) == 0 || s.Runs[0].Kind != passes.KindFull || !s.Runs[0].Baseline {
			t.Errorf("first run = %+v, want the baseline full check", s.Runs)
		}
	})

	t.Run("the secret variables seed their Settings rows once, named with their variables", func(t *testing.T) {
		lines := d.logs.all(func(r logRecord) bool { return r.msg() == "secrets seeded into Settings from the environment" })
		if len(lines) != 1 {
			t.Fatalf("%d secrets seed lines, want 1", len(lines))
		}
		seeded, _ := lines[0]["seeded"].(map[string]any)
		want := map[string]any{"connections.sonarr.api_key": "SONARR_API_KEY", "indexer.prowlarr_key": "SEADEX_SCOUT_PROWLARR_KEY"}
		if !maps.Equal(seeded, want) {
			t.Errorf("seeded = %v, want %v", seeded, want)
		}
	})

	t.Run("a second start does not seed again and says nothing of a changed SONARR_URL", func(t *testing.T) {
		moved := append(slices.Clone(env), "SONARR_URL=http://127.0.0.1:2")
		d := startDaemon(t, moved)
		d.stop(t)
		warned := d.logs.all(func(r logRecord) bool {
			return r.level() == "WARN" && r.msg() == "a secret's variable is set, but Settings holds the secret and the variable is not read; change the secret in Settings"
		})
		var vars []string
		for _, r := range warned {
			vars = append(vars, r.str("variable"))
		}
		slices.Sort(vars)
		if want := []string{"SEADEX_SCOUT_PROWLARR_KEY", "SONARR_API_KEY"}; !slices.Equal(vars, want) {
			t.Errorf("the second start warned of %v, want %v: each variable still set beside its saved secret", vars, want)
		}
		if got := d.logs.all(func(r logRecord) bool { return strings.HasPrefix(r.msg(), "v2 seed") }); len(got) != 0 {
			t.Errorf("the second start logged %d v2 seed lines, want none", len(got))
		}
		if out := d.logs.output(); strings.Contains(out, "SONARR_URL") {
			t.Errorf("a start with SONARR_URL unlike the stored URL logged about it:\n%s", out)
		}
		wantFilesUnchanged(t, dir, files)
		if s := readState(t, dir); !maps.Equal(s.Versions, first.Versions) || s.Connections != first.Connections {
			t.Errorf("the second start reseeded: versions %v, connections %+v; want %v, %+v", s.Versions, s.Connections, first.Versions, first.Connections)
		}
	})
}
