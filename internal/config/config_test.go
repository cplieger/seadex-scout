package config

import (
	"errors"
	"log/slog"
	"maps"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/cplieger/go/core/filesafe"
	"github.com/cplieger/go/core/slogx"
	"github.com/cplieger/go/core/slogx/capture"
	"github.com/cplieger/seadex-scout/internal/tagfilter"
)

// The string-level expansion mechanics (braced-only matching, keep-literal on
// unknown/unset, bare-dollar safety) are yamlenv's contract, tested in
// github.com/cplieger/go/yamlenv. Here the app tests its own allowlist
// policy plus the Load-level wiring (expansion, the unresolved-refs warning,
// keys-stay-literal, and the secret-redaction posture).

// testABPasskey is a well-shaped AnimeBytes passkey for the configs that only
// need a passkey PRESENT: 32 characters, the shortest of the three lengths
// validateABPasskey accepts. The gate is a shape gate, so any 32-character run
// with no whitespace passes - a fixture does not have to be a real credential,
// and it is assembled rather than written out so no secret scanner has to
// decide whether this line is one.
var testABPasskey = strings.Repeat("0f1e2d3c", 4)

// testArrAPIKey is exactly the shape Sonarr, Radarr and Prowlarr GENERATE: 32
// lower-case hex characters (a .NET Guid with its hyphens stripped). Configs
// that must validate AND log nothing about their key shape use it, so a test
// asserting an exact warn set is not perturbed by the generated-shape warning.
// Assembled rather than written out so no secret scanner has to decide whether
// this line is a credential.
var testArrAPIKey = strings.Repeat("4b5a6978", 4)

func TestIsAllowedEnvVar(t *testing.T) {
	tests := []struct {
		key  string
		want bool
	}{
		{"SONARR_API_KEY", true},
		{"RADARR_URL", true},
		{"SEADEX_SCOUT_AB_PASSKEY", true},
		{"HOME", false},
		{"PATH", false},
		{"SONAR_TYPO", false},
	}
	for _, tt := range tests {
		if got := isAllowedEnvVar(tt.key); got != tt.want {
			t.Errorf("isAllowedEnvVar(%q) = %v, want %v", tt.key, got, tt.want)
		}
	}
}

func TestConfigValidate(t *testing.T) {
	tests := []struct {
		name    string
		cfg     Config
		wantErr bool
	}{
		{"daemon with sonarr ok", Config{RunMode: RunModeDaemon, SonarrURL: "http://sonarr:8989", SonarrAPIKey: "k"}, false},
		{"report with radarr ok", Config{RunMode: RunModeReport, RadarrURL: "http://radarr:7878", RadarrAPIKey: "k"}, false},
		{"invalid mode", Config{RunMode: "watch", SonarrURL: "http://s", SonarrAPIKey: "k"}, true},
		{"no arr configured", Config{RunMode: RunModeDaemon}, true},
		{"sonarr url without key", Config{RunMode: RunModeDaemon, SonarrURL: "http://s"}, true},
		{"radarr key without url", Config{RunMode: RunModeDaemon, RadarrAPIKey: "k"}, true},
		{"non-http scheme rejected", Config{RunMode: RunModeDaemon, SonarrURL: "ftp://sonarr", SonarrAPIKey: "k"}, true},
		{"url with no host rejected", Config{RunMode: RunModeDaemon, SonarrURL: "not-a-url", SonarrAPIKey: "k"}, true},
		{"sonarr port-only authority rejected", Config{RunMode: RunModeDaemon, SonarrURL: "http://:8989", SonarrAPIKey: "k"}, true},
		{"indexer port-only authority rejected", Config{RunMode: RunModeDaemon, SonarrURL: "http://s", SonarrAPIKey: "k", IndexerNyaaTorznabURL: "http://:9696/22/api", IndexerAPIKey: "feedkey"}, true},
		{"nyaa indexer url without feed key rejected", Config{RunMode: RunModeDaemon, SonarrURL: "http://s", SonarrAPIKey: "k", IndexerNyaaTorznabURL: "http://prowlarr/22/api"}, true},
		{"ab indexer url without feed key rejected", Config{RunMode: RunModeDaemon, SonarrURL: "http://s", SonarrAPIKey: "k", IndexerABTorznabURL: "http://prowlarr/2/api"}, true},
		{"indexer url with feed key ok", Config{RunMode: RunModeDaemon, SonarrURL: "http://s", SonarrAPIKey: "k", IndexerNyaaTorznabURL: "http://prowlarr/22/api", IndexerAPIKey: "feedkey"}, false},
		{"no indexer url unaffected", Config{RunMode: RunModeDaemon, SonarrURL: "http://s", SonarrAPIKey: "k"}, false},
		{"enabled sonarr with url and key both empty rejected", Config{RunMode: RunModeDaemon, sonarrWanted: true, RadarrURL: "http://radarr:7878", RadarrAPIKey: "k"}, true},
		{"enabled radarr with url and key both empty rejected", Config{RunMode: RunModeDaemon, radarrWanted: true, SonarrURL: "http://sonarr:8989", SonarrAPIKey: "k"}, true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := tt.cfg.Validate()
			if (err != nil) != tt.wantErr {
				t.Errorf("Validate() error = %v, wantErr %v", err, tt.wantErr)
			}
		})
	}
}

func TestToConfigEnabledToggleAndTrim(t *testing.T) {
	fc := defaultFileConfig()
	fc.Sonarr = arrFile{Enabled: new(true), URL: "  http://sonarr:8989 ", APIKey: " key "}
	fc.Radarr = arrFile{Enabled: new(false), URL: "http://radarr", APIKey: "rk"}
	fc.ArrTags = tagsFile{Include: []string{" anime ", ""}, Exclude: []string{"skip"}}

	c := fc.toConfig()

	if !c.sonarrWanted {
		t.Error("sonarrWanted = false, want true (sonarr.enabled must transfer to the runtime Config)")
	}
	if c.radarrWanted {
		t.Error("radarrWanted = true, want false (radarr.enabled must transfer to the runtime Config)")
	}
	if c.SonarrURL != "http://sonarr:8989" || c.SonarrAPIKey != " key " {
		t.Errorf("sonarr url=%q key=%q, want the url trimmed and the key as written", c.SonarrURL, c.SonarrAPIKey)
	}
	if c.RadarrURL != "" || c.RadarrAPIKey != "" {
		t.Errorf("disabled radarr should be empty, got url=%q key=%q", c.RadarrURL, c.RadarrAPIKey)
	}
	if len(c.IncludeTags) != 1 || c.IncludeTags[0] != "anime" {
		t.Errorf("include tags not trimmed/filtered: %v", c.IncludeTags)
	}
	if len(c.ExcludeTags) != 1 || c.ExcludeTags[0] != "skip" {
		t.Errorf("ExcludeTags = %v, want [skip] from arr_tags.exclude", c.ExcludeTags)
	}
	if c.ReportDir != defaultReportDir {
		t.Errorf("ReportDir = %q, want default %q", c.ReportDir, defaultReportDir)
	}
}

// TestToConfigEnabledDefault pins the optional `enabled` toggle: absent, the arr
// follows its url (set = on, empty = off); a written value decides on its own, so
// `false` switches off an arr whose url is set and `true` with neither url nor key
// is still the startup error. Radarr is fully configured in every case so the
// no-arr error cannot stand in for the sonarr verdict.
func TestToConfigEnabledDefault(t *testing.T) {
	tests := []struct {
		name       string
		sonarr     arrFile
		wantOn     bool
		wantWanted bool
		wantErr    string
	}{
		{name: "absent with url and key is on", sonarr: arrFile{URL: "http://sonarr:8989", APIKey: testArrAPIKey}, wantOn: true},
		{name: "absent with url only keeps the url and fails on the missing key", sonarr: arrFile{URL: "http://sonarr:8989"}, wantErr: "sonarr.url is set but sonarr.api_key is empty"},
		{name: "absent with empty url is off", sonarr: arrFile{APIKey: testArrAPIKey}},
		{name: "absent with nothing set is off", sonarr: arrFile{}},
		{name: "explicit false with url and key is off", sonarr: arrFile{Enabled: new(false), URL: "http://sonarr:8989", APIKey: testArrAPIKey}},
		{name: "explicit true with url and key is on", sonarr: arrFile{Enabled: new(true), URL: "http://sonarr:8989", APIKey: testArrAPIKey}, wantOn: true, wantWanted: true},
		{name: "explicit true with nothing set is the enabled-but-empty error", sonarr: arrFile{Enabled: new(true)}, wantWanted: true, wantErr: "sonarr.enabled is true but sonarr.url and sonarr.api_key are both empty"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			fc := defaultFileConfig()
			fc.Sonarr = tt.sonarr
			fc.Radarr = arrFile{URL: "http://radarr:7878", APIKey: testArrAPIKey}

			c := fc.toConfig()

			if got := c.SonarrEnabled(); got != tt.wantOn {
				t.Errorf("SonarrEnabled() = %v, want %v (url=%q key=%q)", got, tt.wantOn, c.SonarrURL, c.SonarrAPIKey)
			}
			if c.sonarrWanted != tt.wantWanted {
				t.Errorf("sonarrWanted = %v, want %v", c.sonarrWanted, tt.wantWanted)
			}
			err := c.Validate()
			if tt.wantErr == "" {
				if err != nil {
					t.Errorf("Validate() = %v, want nil", err)
				}
				return
			}
			if err == nil || !strings.Contains(err.Error(), tt.wantErr) {
				t.Errorf("Validate() = %v, want an error containing %q", err, tt.wantErr)
			}
		})
	}
}

func TestWebBaseFallsBackToInternalURL(t *testing.T) {
	withPublic := Config{SonarrURL: "http://internal:8989", SonarrPublicURL: "https://sonarr.example.com"}
	if got := withPublic.SonarrWebBase(); got != "https://sonarr.example.com" {
		t.Errorf("SonarrWebBase() = %q, want public url", got)
	}
	noPublic := Config{RadarrURL: "http://internal:7878"}
	if got := noPublic.RadarrWebBase(); got != "http://internal:7878" {
		t.Errorf("RadarrWebBase() = %q, want internal url fallback", got)
	}
}

func TestParseInterval(t *testing.T) {
	tests := []struct {
		name    string
		raw     string
		wantDur time.Duration
		wantExt bool
	}{
		{"off is external", "off", 0, true},
		{"disabled is external", "disabled", 0, true},
		{"zero is external", "0", 0, true},
		{"zero duration 0s is external", "0s", 0, true},
		{"valid duration", "6h", 6 * time.Hour, false},
		{"empty is default", "", DefaultPollInterval, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			dur, ext := parseInterval(tt.raw)
			if ext != tt.wantExt {
				t.Errorf("parseInterval(%q) external = %v, want %v", tt.raw, ext, tt.wantExt)
			}
			if dur != tt.wantDur {
				t.Errorf("parseInterval(%q) = %v, want %v", tt.raw, dur, tt.wantDur)
			}
		})
	}
}

func TestLoadExpandsAllowlistedEnv(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	path := filepath.Join(dir, "config.yaml")
	content := "sonarr:\n  enabled: true\n  url: http://sonarr:8989\n  api_key: ${SONARR_API_KEY}\n"
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
	c, err := load(path, lookupFrom(map[string]string{"SONARR_API_KEY": "sk-123"}))
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if c.SonarrAPIKey != "sk-123" {
		t.Errorf("SonarrAPIKey = %q, want expanded env value", c.SonarrAPIKey)
	}
	if err := c.Validate(); err != nil {
		t.Errorf("Validate on loaded config: %v", err)
	}
}

func TestLoadErrors(t *testing.T) {
	dir := t.TempDir()

	invalid := filepath.Join(dir, "invalid.yaml")
	if err := os.WriteFile(invalid, []byte("sonarr: {enabled: true\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	tests := []struct {
		name string
		path string
	}{
		{"missing file", filepath.Join(dir, "does-not-exist.yaml")},
		{"invalid yaml", invalid},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if _, err := Load(tt.path); err == nil {
				t.Errorf("Load(%s) = nil error, want error", tt.name)
			}
		})
	}
}

// TestLoadRefusesWhatIsNotAConfigFile pins readConfigFile's refusals, and that a
// symlink inside the config directory still loads.
func TestLoadRefusesWhatIsNotAConfigFile(t *testing.T) {
	base := t.TempDir()
	dir, other := filepath.Join(base, "config"), filepath.Join(base, "other")
	for _, d := range []string{dir, other} {
		if err := os.Mkdir(d, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	valid := []byte("sonarr:\n  enabled: true\n  url: http://sonarr:8989\n  api_key: sk-linked\n")
	for _, p := range []string{filepath.Join(dir, "real.yaml"), filepath.Join(other, "elsewhere.yaml")} {
		if err := os.WriteFile(p, valid, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Symlink("real.yaml", filepath.Join(dir, "inside.yaml")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("../other/elsewhere.yaml", filepath.Join(dir, "outside.yaml")); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(dir, "dir.yaml"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "oversized.yaml"), make([]byte, maxConfigBytes+1), 0o600); err != nil {
		t.Fatal(err)
	}

	if c, err := Load(filepath.Join(dir, "inside.yaml")); err != nil || c.SonarrAPIKey != "sk-linked" {
		t.Errorf("Load(a symlink inside the directory) = key %q, %v; want the linked file's sk-linked", c.SonarrAPIKey, err)
	}
	for name, tc := range map[string]struct {
		file string
		want error // nil: any error
	}{
		"a symlink out of the directory": {file: "outside.yaml"},
		"a directory":                    {file: "dir.yaml", want: filesafe.ErrNotRegular},
		"an oversized file":              {file: "oversized.yaml", want: filesafe.ErrFileTooLarge},
	} {
		if _, err := Load(filepath.Join(dir, tc.file)); err == nil || tc.want != nil && !errors.Is(err, tc.want) {
			t.Errorf("Load(%s) = %v, want an error matching %v", name, err, tc.want)
		}
	}

	// A plain open would wait for a writer; the guard only fires if it does.
	fifo := filepath.Join(dir, "fifo.yaml")
	if err := syscall.Mkfifo(fifo, 0o600); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() {
		_, err := Load(fifo)
		done <- err
	}()
	select {
	case err := <-done:
		if !errors.Is(err, filesafe.ErrNotRegular) {
			t.Errorf("Load(a FIFO with no writer) = %v, want %v", err, filesafe.ErrNotRegular)
		}
	case <-time.After(30 * time.Second):
		t.Fatal("Load(a FIFO with no writer) did not return within 30s, want a refusal")
	}
}

func TestValidateRejectsMalformedURLs(t *testing.T) {
	base := func() Config {
		return Config{RunMode: RunModeDaemon, SonarrURL: "http://sonarr:8989", SonarrAPIKey: "k"}
	}
	tests := []struct {
		mutate func(*Config)
		name   string
	}{
		{func(c *Config) { c.SonarrURL = "http://[::1" }, "unparseable sonarr url"},
		{func(c *Config) { c.SonarrURL = "http://sonarr:99999" }, "out-of-range sonarr port"},
		{func(c *Config) { c.SonarrURL = "http://sonarr:0" }, "port-zero sonarr url (parses but is never dialable)"},
		{func(c *Config) { c.SonarrURL = "http://sonarr:8989#" }, "bare trailing fragment sonarr url"},
		{func(c *Config) { c.SonarrURL = "http://sonarr:8989?" }, "bare trailing query sonarr url"},
		{func(c *Config) { c.SonarrURL = "http://sonarr:" }, "sonarr url with an empty port"},
		{func(c *Config) { c.SonarrURL = "http://nas//sonarr" }, "sonarr url with a double slash in its path"},
		{func(c *Config) { c.SonarrURL = "http://nas/a/../sonarr" }, "sonarr url with a dot segment"},
		{func(c *Config) {
			c.IndexerAPIKey = "fk"
			c.IndexerNyaaTorznabURL = "http://prowlarr:0/22/api"
		}, "port-zero nyaa indexer url"},
		{func(c *Config) {
			c.IndexerAPIKey = "fk"
			c.IndexerNyaaTorznabURL = "http://prowlarr:9696/22/api#copied"
		}, "fragment-bearing nyaa indexer url"},
		{func(c *Config) {
			c.IndexerAPIKey = "fk"
			c.IndexerNyaaTorznabURL = "http://[::1"
		}, "unparseable nyaa indexer url"},
		{func(c *Config) {
			c.IndexerAPIKey = "fk"
			c.IndexerABTorznabURL = "http://[::1"
		}, "unparseable ab indexer url"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			c := base()
			tt.mutate(&c)
			if err := c.Validate(); err == nil {
				t.Errorf("Validate() = nil error, want error for %s", tt.name)
			}
		})
	}
}

// TestValidateHTTPURLErrorOmitsCredentials pins the field-name-only posture of
// validateHTTPURL errors: neither validation branch may echo the supplied URL,
// which can carry a userinfo password, a username-only token, or a query-string
// apikey destined for the startup log.
func TestValidateHTTPURLErrorOmitsCredentials(t *testing.T) {
	sentinels := []string{"pw-sentinel", "user-token-sentinel", "query-token-sentinel"}
	tests := map[string]string{
		"embedded password":         "ftp://user:pw-sentinel@host/path",
		"username-only token":       "ftp://user-token-sentinel@host/path",
		"query-string token":        "ftp://host/path?apikey=query-token-sentinel",
		"unparseable with userinfo": "http://user:pw-sentinel@[::1",
	}
	for name, raw := range tests {
		t.Run(name, func(t *testing.T) {
			err := validateHTTPURL("sonarr.url", raw)
			if err == nil {
				t.Fatal("validateHTTPURL() = nil, want error")
			}
			for _, s := range sentinels {
				if strings.Contains(err.Error(), s) {
					t.Errorf("validateHTTPURL() error = %q, leaks %q", err, s)
				}
			}
		})
	}
}

// TestLoadTypeErrorOmitsScalarExcerpt pins the field-name-only posture of Load's
// wrong-type rejection: go-yaml's type-mismatch error embeds a quoted excerpt of
// the scalar, which can be a pasted secret. The error keeps line, column and type
// but no fragment of the value.
func TestLoadTypeErrorOmitsScalarExcerpt(t *testing.T) {
	const scalar = "super-secret-api-key-sentinel"
	path := filepath.Join(t.TempDir(), "config.yaml")
	content := "sonarr:\n  enabled: " + scalar + "\n"
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}

	_, err := Load(path)
	if err == nil {
		t.Fatal("Load() = nil error, want type-mismatch error")
	}
	if strings.Contains(err.Error(), scalar) || strings.Contains(err.Error(), "super-s") {
		t.Errorf("Load() error = %q, leaks the rejected scalar", err)
	}
	if !strings.Contains(err.Error(), "line 2, column 12: cannot construct !!str <redacted> into bool") {
		t.Errorf("Load() error = %q, want the redacted wrong-type entry shape", err)
	}
}

// TestLoadTypeErrorOmitsBacktickScalar pins the value-independent redaction:
// go-yaml embeds the scalar excerpt with any backtick in the value unchanged,
// so a rejected scalar containing a backtick defeats backtick-pair matching
// and would leak a prefix. No fragment of the rejected value may survive
// yamlenv.SanitizeDecodeError.
func TestLoadTypeErrorOmitsBacktickScalar(t *testing.T) {
	const scalar = "zq9`vw7-secret-sentinel"
	path := filepath.Join(t.TempDir(), "config.yaml")
	content := "sonarr:\n  enabled: \"" + scalar + "\"\n"
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}

	_, err := Load(path)
	if err == nil {
		t.Fatal("Load() = nil error, want type-mismatch error")
	}
	for _, fragment := range []string{scalar, "zq9", "vw7", "secret-sentinel"} {
		if strings.Contains(err.Error(), fragment) {
			t.Errorf("Load() error leaks scalar fragment %q: %q", fragment, err)
		}
	}
	if !strings.Contains(err.Error(), "line 2, column 12: cannot construct !!str <redacted> into bool") {
		t.Errorf("Load() error = %q, want the redacted wrong-type entry shape", err)
	}
}

func TestToConfigRadarrEnabledAndReportDirFallback(t *testing.T) {
	fc := defaultFileConfig()
	fc.Radarr = arrFile{Enabled: new(true), URL: " http://radarr:7878 ", APIKey: " rk ", PublicURL: " https://radarr.example.com "}
	fc.Report = reportFile{Dir: "   "}

	c := fc.toConfig()

	if c.RadarrURL != "http://radarr:7878" || c.RadarrAPIKey != " rk " {
		t.Errorf("enabled radarr url=%q key=%q, want the url trimmed and the key as written", c.RadarrURL, c.RadarrAPIKey)
	}
	if c.RadarrPublicURL != "https://radarr.example.com" {
		t.Errorf("radarr public_url = %q, want trimmed", c.RadarrPublicURL)
	}
	if c.ReportDir != defaultReportDir {
		t.Errorf("blank report dir should fall back to default, got %q", c.ReportDir)
	}
}

// TestLoadReportsUnresolvedAllowlistedEnv pins the two levels an unset allowlisted
// reference is reported at. On an arr key it is Info, because the key reads as
// absent and Validate then names the missing key; anywhere else it is Warn,
// because the literal ${VAR} stays in the config. Both lines name the variable.
func TestLoadReportsUnresolvedAllowlistedEnv(t *testing.T) {
	const msg = "config references environment variables that are not set"

	t.Run("arr key reads as absent at info", func(t *testing.T) {
		rec := capture.Default(t)
		path := filepath.Join(t.TempDir(), "config.yaml")
		content := "sonarr:\n  enabled: true\n  url: http://sonarr:8989\n  api_key: ${SONARR_MISSING}\n"
		if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
		cfg, err := load(path, lookupFrom(nil))
		if err != nil {
			t.Fatalf("Load: %v", err)
		}
		if cfg.SonarrAPIKey != "" {
			t.Errorf("SonarrAPIKey = %q, want empty (an unset reference reads as absent)", cfg.SonarrAPIKey)
		}
		if rec.CountLevel(slog.LevelInfo, msg) != 1 || !rec.AttrContains(msg, "vars", "SONARR_MISSING") {
			t.Errorf("Load log = %v, want one Info line naming SONARR_MISSING", rec.Messages())
		}
		if rec.CountLevel(slog.LevelWarn, msg) != 0 {
			t.Errorf("Load warned for a reference that read as empty: %v", rec.Messages())
		}
		verr := cfg.Validate()
		if verr == nil || !strings.Contains(verr.Error(), "sonarr.url is set but sonarr.api_key is empty") {
			t.Errorf("Validate() = %v, want the missing-key error", verr)
		}
	})
	t.Run("other field keeps the literal at warn", func(t *testing.T) {
		rec := capture.Default(t)
		path := filepath.Join(t.TempDir(), "config.yaml")
		content := "sonarr:\n  url: http://sonarr:8989\n  api_key: k\narr_tags:\n  include:\n    - \"${SEADEX_SCOUT_MISSING}\"\n"
		if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
		cfg, err := load(path, lookupFrom(nil))
		if err != nil {
			t.Fatalf("Load: %v", err)
		}
		if len(cfg.IncludeTags) != 1 || cfg.IncludeTags[0] != "${SEADEX_SCOUT_MISSING}" {
			t.Errorf("IncludeTags = %v, want the literal kept", cfg.IncludeTags)
		}
		if rec.CountLevel(slog.LevelWarn, msg) != 1 || !rec.AttrContains(msg, "vars", "SEADEX_SCOUT_MISSING") {
			t.Errorf("Load log = %v, want one Warn line naming SEADEX_SCOUT_MISSING", rec.Messages())
		}
		if rec.CountLevel(slog.LevelInfo, msg) != 0 {
			t.Errorf("Load logged the read-as-empty line for a field that kept its literal: %v", rec.Messages())
		}
	})
}

func lookupFrom(env map[string]string) func(string) (string, bool) {
	return func(name string) (string, bool) {
		v, ok := env[name]
		return v, ok
	}
}

// TestLoadBlanksUnresolvedConnectionRefs pins the one exception to yamlenv's
// literal-kept contract: the four arr connection values read as absent when they
// are exactly one reference to an unset allowlisted variable. A resolved
// reference expands, a reference embedded in a longer value stays literal (and
// is then refused as a placeholder), and every other field keeps the literal.
func TestLoadBlanksUnresolvedConnectionRefs(t *testing.T) {
	t.Parallel()
	const on = "sonarr:\n  enabled: true\n"
	tests := []struct {
		name    string
		env     map[string]string
		content string
		check   func(t *testing.T, c *Config)
	}{
		{
			name:    "unset sonarr key reads as absent",
			content: on + "  url: http://sonarr:8989\n  api_key: ${SONARR_MISSING}\n",
			check: func(t *testing.T, c *Config) {
				t.Helper()
				if c.SonarrAPIKey != "" {
					t.Errorf("SonarrAPIKey = %q, want empty", c.SonarrAPIKey)
				}
			},
		},
		{
			name:    "unset sonarr url reads as absent",
			content: on + "  url: ${SONARR_MISSING_URL}\n  api_key: k\n",
			check: func(t *testing.T, c *Config) {
				t.Helper()
				if c.SonarrURL != "" || c.SonarrAPIKey != "k" {
					t.Errorf("sonarr = (%q, %q), want an empty url beside the key", c.SonarrURL, c.SonarrAPIKey)
				}
			},
		},
		{
			name:    "unset radarr url and key leave radarr off",
			content: on + "  url: http://sonarr:8989\n  api_key: k\nradarr:\n  url: ${RADARR_URL_MISSING}\n  api_key: ${RADARR_KEY_MISSING}\n",
			check: func(t *testing.T, c *Config) {
				t.Helper()
				if c.RadarrEnabled() || c.RadarrURL != "" || c.RadarrAPIKey != "" {
					t.Errorf("radarr = (%q, %q), want off", c.RadarrURL, c.RadarrAPIKey)
				}
				if err := c.Validate(); err != nil {
					t.Errorf("Validate() = %v, want nil (sonarr alone is a runnable config)", err)
				}
			},
		},
		{
			name:    "a set reference expands",
			env:     map[string]string{"SONARR_API_KEY": "sk-123"},
			content: on + "  url: http://sonarr:8989\n  api_key: ${SONARR_API_KEY}\n",
			check: func(t *testing.T, c *Config) {
				t.Helper()
				if c.SonarrAPIKey != "sk-123" {
					t.Errorf("SonarrAPIKey = %q, want the expanded value", c.SonarrAPIKey)
				}
			},
		},
		{
			name:    "a reference inside a longer value stays literal",
			content: on + "  url: http://sonarr:8989\n  api_key: pre${SONARR_MISSING}\n",
			check: func(t *testing.T, c *Config) {
				t.Helper()
				if c.SonarrAPIKey != "pre${SONARR_MISSING}" {
					t.Errorf("SonarrAPIKey = %q, want the literal kept", c.SonarrAPIKey)
				}
				err := c.Validate()
				if err == nil || !strings.Contains(err.Error(), "environment-variable reference left unexpanded") {
					t.Errorf("Validate() = %v, want the placeholder refusal", err)
				}
			},
		},
		{
			name:    "a non-allowlisted reference on a connection field stays literal",
			content: on + "  url: http://sonarr:8989\n  api_key: ${OTHER_MISSING}\n",
			check: func(t *testing.T, c *Config) {
				t.Helper()
				if c.SonarrAPIKey != "${OTHER_MISSING}" {
					t.Errorf("SonarrAPIKey = %q, want the literal kept (only an unresolved allowlisted name blanks)", c.SonarrAPIKey)
				}
			},
		},
		{
			name:    "a non-connection field keeps the literal",
			content: on + "  url: http://sonarr:8989\n  api_key: k\n  public_url: ${SONARR_MISSING_PUBLIC}\nindexer:\n  prowlarr_api_key: ${SEADEX_SCOUT_MISSING}\n",
			check: func(t *testing.T, c *Config) {
				t.Helper()
				if c.SonarrPublicURL != "${SONARR_MISSING_PUBLIC}" {
					t.Errorf("SonarrPublicURL = %q, want the literal kept", c.SonarrPublicURL)
				}
				if c.IndexerProwlarrAPIKey != "${SEADEX_SCOUT_MISSING}" {
					t.Errorf("IndexerProwlarrAPIKey = %q, want the literal kept", c.IndexerProwlarrAPIKey)
				}
			},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			path := filepath.Join(t.TempDir(), "config.yaml")
			if err := os.WriteFile(path, []byte(tt.content), 0o600); err != nil {
				t.Fatal(err)
			}
			c, err := load(path, lookupFrom(tt.env))
			if err != nil {
				t.Fatalf("Load: %v", err)
			}
			tt.check(t, &c)
		})
	}
}

// TestLoadStaysSilentWhenAllEnvResolved pins the absence side of Load's
// unresolved-${VAR}-refs warning: when every allowlisted reference resolves, the
// warning must not fire, so the one that does fire always means a real
// unresolved reference.
func TestLoadStaysSilentWhenAllEnvResolved(t *testing.T) {
	rec := capture.Default(t)
	path := filepath.Join(t.TempDir(), "config.yaml")
	content := "sonarr:\n  enabled: true\n  url: http://sonarr:8989\n  api_key: ${SONARR_API_KEY}\n"
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := load(path, lookupFrom(map[string]string{"SONARR_API_KEY": "sk-123"})); err != nil {
		t.Fatalf("Load: %v", err)
	}
	if rec.Contains("config references environment variables") {
		t.Errorf("Load logged the unresolved-env warning for a fully resolved config: %v", rec.Messages())
	}
}

// TestLoadStaysSilentAboutTheConfigDirectoryHandle pins the same silence for the
// confined read's own housekeeping: closing the config directory handle succeeds,
// so a healthy startup says nothing about it. Load runs once per process, before
// anything else is logged, so an inverted reading of that close would put a
// permanent warning at the top of every container's log - the first thing an
// operator reads when diagnosing something else entirely.
func TestLoadStaysSilentAboutTheConfigDirectoryHandle(t *testing.T) {
	rec := capture.Default(t)
	path := filepath.Join(t.TempDir(), "config.yaml")
	content := "sonarr:\n  enabled: true\n  url: http://sonarr:8989\n  api_key: sk-123\n"
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}

	if _, err := Load(path); err != nil {
		t.Fatalf("Load: %v", err)
	}

	if rec.Contains("could not close config directory handle") {
		t.Errorf("Load warned about the config directory handle on a healthy read: %v", rec.Messages())
	}
}

func TestParseLogLevelWarnsOnUnrecognizedValue(t *testing.T) {
	rec := capture.Default(t)

	if got := parseLogLevel("verbose"); got != slog.LevelInfo {
		t.Errorf("parseLogLevel() = %v, want info fallback", got)
	}
	if !rec.Contains("unrecognized log.level") {
		t.Errorf("parseLogLevel warning = %v, want message", rec.Messages())
	}
	// Field-name-only: the rejected value may be an expanded ${VAR} secret and
	// must never ride the warning.
	if rec.AttrContains("", "", "verbose") {
		t.Errorf("parseLogLevel warning echoes the rejected value: %v", rec.Messages())
	}
}

// TestParseLogLevelAcceptedValues pins the accepted half of log.level's parse:
// every spelling an operator actually configures (including the long-form
// "warning" alias, case folding, and surrounding whitespace) must come back as
// its own level, silently. Without these rows the level parse could discard
// slogx.ParseLevel's result and return a constant Info while the whole suite
// stayed green, so log.level would silently stop working.
func TestParseLogLevelAcceptedValues(t *testing.T) {
	tests := []struct {
		name string
		in   string
		want slog.Level
	}{
		{"debug", "debug", slog.LevelDebug},
		{"info", "info", slog.LevelInfo},
		{"mixed case and padding", " WARN ", slog.LevelWarn},
		{"long-form warning alias", "warning", slog.LevelWarn},
		{"error", "error", slog.LevelError},
		{"empty defaults silently", "", slog.LevelInfo},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			rec := capture.Default(t)
			if got := parseLogLevel(tt.in); got != tt.want {
				t.Errorf("parseLogLevel(%q) = %v, want %v", tt.in, got, tt.want)
			}
			if rec.Contains("unrecognized log.level") {
				t.Errorf("parseLogLevel(%q) warned on an accepted value: %v", tt.in, rec.Messages())
			}
		})
	}
}

func TestParseLogFormatWarnsOnUnrecognizedValue(t *testing.T) {
	tests := []struct {
		name     string
		in       string
		want     slogx.Format
		wantWarn bool
	}{
		{"json accepted", "json", slogx.JSON, false},
		{"text accepted", "text", slogx.Text, false},
		{"mixed case trimmed and normalized", " TEXT ", slogx.Text, false},
		{"empty defaults silently", "", slogx.JSON, false},
		{"unrecognized warns and falls back", "txt", slogx.JSON, true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			rec := capture.Default(t)
			if got := parseLogFormat(tt.in); got != tt.want {
				t.Errorf("parseLogFormat(%q) = %v, want %v", tt.in, got, tt.want)
			}
			if tt.wantWarn && !rec.Contains("unrecognized log.format") {
				t.Errorf("parseLogFormat warning = %v, want message", rec.Messages())
			}
			// Field-name-only: the rejected value may be an expanded ${VAR}
			// secret and must never ride the warning.
			if tt.wantWarn && rec.AttrContains("", "", "txt") {
				t.Errorf("parseLogFormat warning echoes the rejected value: %v", rec.Messages())
			}
			if !tt.wantWarn && rec.Contains("unrecognized log.format") {
				t.Errorf("parseLogFormat(%q) warned unexpectedly: %v", tt.in, rec.Messages())
			}
		})
	}
}

// TestConfigDiagnosticsOmitExpandedSecrets pins the field-name-only posture of
// every diagnostic a misplaced ${VAR} credential can reach: a secret expanded
// into log.level, log.format, mode, or poll_interval must never appear in the
// warning/error corpus, while each field still falls back per its contract
// (CWE-532).
func TestConfigDiagnosticsOmitExpandedSecrets(t *testing.T) {
	const secret = "credential-sentinel-7f3a"
	env := lookupFrom(map[string]string{"SONARR_API_KEY": secret})
	const arr = "sonarr:\n  enabled: true\n  url: http://sonarr:8989\n  api_key: k\n"

	tests := []struct {
		check       func(t *testing.T, c *Config)
		name        string
		content     string
		wantInvalid bool
	}{
		{name: "log.level", content: arr + "log:\n  level: ${SONARR_API_KEY}\n", check: func(t *testing.T, c *Config) {
			t.Helper()
			if c.LogLevel != slog.LevelInfo {
				t.Errorf("LogLevel = %v, want info fallback", c.LogLevel)
			}
		}},
		{name: "log.format", content: arr + "log:\n  format: ${SONARR_API_KEY}\n", check: func(t *testing.T, c *Config) {
			t.Helper()
			if c.LogFormat != slogx.JSON {
				t.Errorf("LogFormat = %v, want JSON fallback", c.LogFormat)
			}
		}},
		{name: "mode", content: arr + "mode: ${SONARR_API_KEY}\n", wantInvalid: true},
		{name: "poll_interval", content: arr + "poll_interval: ${SONARR_API_KEY}\n", check: func(t *testing.T, c *Config) {
			t.Helper()
			if c.PollInterval != DefaultPollInterval || c.PollExternal {
				t.Errorf("PollInterval = %v external=%v, want default built-in", c.PollInterval, c.PollExternal)
			}
		}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			rec := capture.Default(t)
			path := filepath.Join(t.TempDir(), "config.yaml")
			if err := os.WriteFile(path, []byte(tt.content), 0o600); err != nil {
				t.Fatal(err)
			}
			cfg, err := load(path, env)
			if err != nil {
				t.Fatalf("Load: %v", err)
			}
			verr := cfg.Validate()
			if tt.wantInvalid && verr == nil {
				t.Error("Validate() = nil error, want rejection")
			}
			if !tt.wantInvalid && verr != nil {
				t.Errorf("Validate() = %v, want nil (field falls back, config still loads)", verr)
			}
			if tt.check != nil {
				tt.check(t, &cfg)
			}
			var corpus strings.Builder
			corpus.WriteString(strings.Join(rec.Messages(), "\n"))
			for _, r := range rec.Records() {
				r.Attrs(func(a slog.Attr) bool {
					corpus.WriteByte('\n')
					corpus.WriteString(a.Key)
					corpus.WriteByte('=')
					corpus.WriteString(a.Value.String())
					return true
				})
			}
			if verr != nil {
				corpus.WriteByte('\n')
				corpus.WriteString(verr.Error())
			}
			text := corpus.String()
			if strings.Contains(strings.ToLower(text), secret) {
				t.Errorf("%s diagnostic corpus leaks the expanded secret:\n%s", tt.name, text)
			}
		})
	}
}

// TestValidateWarnsOnMalformedPublicURL pins the documented non-fatal contract
// for malformed sonarr/radarr public_url values: Validate warns that report
// deep-links will be broken but still accepts the config.
func TestValidateWarnsOnMalformedPublicURL(t *testing.T) {
	tests := map[string]Config{
		"sonarr public url": {
			RunMode: RunModeDaemon, SonarrURL: "http://sonarr:8989", SonarrAPIKey: "k",
			SonarrPublicURL: "://bad",
		},
		"radarr public url": {
			RunMode: RunModeReport, RadarrURL: "http://radarr:7878", RadarrAPIKey: "k",
			RadarrPublicURL: "http://[::1",
		},
	}
	for name, cfg := range tests {
		t.Run(name, func(t *testing.T) {
			rec := capture.Default(t)
			if err := cfg.Validate(); err != nil {
				t.Fatalf("Validate() error = %v, want malformed public_url to remain non-fatal", err)
			}
			if !rec.Contains("public_url is malformed; report deep-links will be broken") {
				t.Errorf("Validate() log = %v, want malformed-public-url warning", rec.Messages())
			}
		})
	}
}

// TestValidateSilentOnCleanOrEmptyPublicURL pins the absence side of the
// malformed-public_url warning: a clean or empty public_url must not warn
// (kills the lived CONDITIONALS_NEGATION mutant on the err != nil guard,
// which would warn on every clean config).
func TestValidateSilentOnCleanOrEmptyPublicURL(t *testing.T) {
	tests := map[string]Config{
		"empty public urls": {RunMode: RunModeDaemon, SonarrURL: "http://sonarr:8989", SonarrAPIKey: "k"},
		"well-formed public url": {
			RunMode: RunModeDaemon, SonarrURL: "http://sonarr:8989", SonarrAPIKey: "k",
			SonarrPublicURL: "https://sonarr.example.com",
		},
	}
	for name, cfg := range tests {
		t.Run(name, func(t *testing.T) {
			rec := capture.Default(t)
			if err := cfg.Validate(); err != nil {
				t.Fatalf("Validate: %v", err)
			}
			if rec.Contains("public_url is malformed") {
				t.Errorf("Validate() warned malformed public_url: %v", rec.Messages())
			}
		})
	}
}

// TestValidateWarnsOnSmuggledPublicURL pins the urlform-backed half of
// warnPublicURLProblems: a public_url carrying a backslash or an embedded
// tab/newline parses fine for net/url but is refused outright by the deep-link
// publisher (library.SafeLogURL reads urlform.Classify), so the config warns
// that report rows will carry no arr link. A clean value stays silent.
func TestValidateWarnsOnSmuggledPublicURL(t *testing.T) {
	const want = "public_url carries a backslash or an embedded tab/newline"
	tests := map[string]struct {
		cfg  Config
		warn bool
	}{
		"path backslash": {cfg: Config{
			RunMode: RunModeDaemon, SonarrURL: "http://sonarr:8989", SonarrAPIKey: "k",
			SonarrPublicURL: `http://sonarr.example.com/base\x`,
		}, warn: true},
		"clean public url": {cfg: Config{
			RunMode: RunModeDaemon, SonarrURL: "http://sonarr:8989", SonarrAPIKey: "k",
			SonarrPublicURL: "https://sonarr.example.com/base",
		}, warn: false},
	}
	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			rec := capture.Default(t)
			if err := tc.cfg.Validate(); err != nil {
				t.Fatalf("Validate() error = %v, want a smuggled public_url to remain non-fatal", err)
			}
			if got := rec.Contains(want); got != tc.warn {
				t.Errorf("Validate() warned %v, want %v; log = %v", got, tc.warn, rec.Messages())
			}
		})
	}
}

func TestValidateIndexerProwlarrKeyWarning(t *testing.T) {
	base := Config{
		RunMode: RunModeDaemon, SonarrURL: "http://s", SonarrAPIKey: "k",
		IndexerAPIKey: "fk", IndexerNyaaTorznabURL: "http://prowlarr:9696/22/api",
	}

	t.Run("empty prowlarr key warns", func(t *testing.T) {
		rec := capture.Default(t)
		c := base
		if err := c.Validate(); err != nil {
			t.Fatalf("Validate: %v", err)
		}
		if !rec.Contains("prowlarr_api_key is empty") {
			t.Errorf("Validate() log = %v, want the empty prowlarr_api_key warning", rec.Messages())
		}
	})
	t.Run("set prowlarr key does not warn", func(t *testing.T) {
		rec := capture.Default(t)
		c := base
		c.IndexerProwlarrAPIKey = "pk"
		if err := c.Validate(); err != nil {
			t.Fatalf("Validate: %v", err)
		}
		if rec.Contains("prowlarr_api_key") {
			t.Errorf("Validate() log = %v, want no prowlarr_api_key warning", rec.Messages())
		}
	})
}

// TestValidateIndexerParkedABPasskeyInfo pins the inverse half-configuration
// signal inside a configured feed: indexer.ab_passkey set while
// indexer.ab_torznab_url is empty (the feed otherwise configured via
// nyaa_torznab_url) logs an Info naming the inert passkey - the AB URL is the
// AnimeBytes on switch, so the passkey is otherwise silently unused. Info,
// not Warn: a deliberately parked passkey must not raise Loki alert noise.
// Silent when ab_torznab_url is also set.
func TestValidateIndexerParkedABPasskeyInfo(t *testing.T) {
	base := Config{
		RunMode: RunModeDaemon, SonarrURL: "http://s", SonarrAPIKey: "k",
		IndexerNyaaTorznabURL: "http://prowlarr:9696/22/api",
		IndexerAPIKey:         strings.Repeat("a", 32),
		IndexerProwlarrAPIKey: "pk",
		IndexerABPasskey:      testABPasskey,
	}

	t.Run("passkey without ab url logs info", func(t *testing.T) {
		rec := capture.Default(t)
		c := base
		if err := c.Validate(); err != nil {
			t.Fatalf("Validate: %v", err)
		}
		if !rec.Contains("indexer.ab_passkey is set but indexer.ab_torznab_url is empty") {
			t.Errorf("Validate() log = %v, want the parked-passkey info", rec.Messages())
		}
	})
	t.Run("passkey with ab url stays silent", func(t *testing.T) {
		rec := capture.Default(t)
		c := base
		c.IndexerABTorznabURL = "http://prowlarr:9696/2/api"
		if err := c.Validate(); err != nil {
			t.Fatalf("Validate: %v", err)
		}
		if rec.Contains("indexer.ab_passkey is set but indexer.ab_torznab_url is empty") {
			t.Errorf("Validate() log = %v, want no parked-passkey info", rec.Messages())
		}
	})
	// The third AB half-configuration: the indexer's AB endpoint configured
	// while the top-level animebytes toggle stays at its false default. The feed
	// then serves AnimeBytes releases the findings and the report both drop.
	t.Run("ab url with animebytes false logs info", func(t *testing.T) {
		rec := capture.Default(t)
		c := base
		c.IndexerABTorznabURL = "http://prowlarr:9696/2/api"
		if err := c.Validate(); err != nil {
			t.Fatalf("Validate: %v", err)
		}
		if !rec.Contains("indexer.ab_torznab_url is set but animebytes is false") {
			t.Errorf("Validate() log = %v, want the animebytes-off info", rec.Messages())
		}
	})
	t.Run("ab url with animebytes true stays silent", func(t *testing.T) {
		rec := capture.Default(t)
		c := base
		c.IndexerABTorznabURL = "http://prowlarr:9696/2/api"
		c.AnimeBytes = true
		if err := c.Validate(); err != nil {
			t.Fatalf("Validate: %v", err)
		}
		if rec.Contains("indexer.ab_torznab_url is set but animebytes is false") {
			t.Errorf("Validate() log = %v, want no animebytes-off info", rec.Messages())
		}
	})
}

// TestValidateIndexerRejectsMalformedFeedKey pins the config boundary's ONE gate on
// indexer.feed_api_key (validateFeedAPIKey). This key IS the feed's authentication and the
// /ab RSS body embeds the operator's AnimeBytes passkey in every download link, so a key
// that is not a key is refused at startup: internal/indexer refuses to bind behind an
// unexpanded reference, and the app must not validate clean and then never serve the feed.
// The gate is POSITIVE - one run of printable characters, no whitespace, no '$' - so config's
// acceptance set is a SUBSET of what the runtime serves behind, at the pinned cost that a
// hand-typed key containing '$' is refused too. Field-name-only: the value never rides out.
func TestValidateIndexerRejectsMalformedFeedKey(t *testing.T) {
	base := Config{
		RunMode: RunModeDaemon, SonarrURL: "http://s", SonarrAPIKey: "k",
		IndexerNyaaTorznabURL: "http://prowlarr:9696/22/api", IndexerProwlarrAPIKey: "pk",
	}
	for name, tc := range map[string]struct {
		key       string
		wantError bool
	}{
		// Every spelling an operator can leave behind, whether or not the name
		// is allowlisted: yamlenv leaves a non-allowlisted name just as literal.
		"braced reference is refused":                {"${SEADEX_SCOUT_FEED_API_KEY}", true},
		"brace-less reference is refused":            {"$SEADEX_SCOUT_FEED_API_KEY", true},
		"brace-less non-allowlisted ref is refused":  {"$PROWLARR_FEED_API_KEY", true},
		"unterminated braced paste is refused":       {"${SEADEX_SCOUT_FEED_API_KEY", true},
		"a reference inside a longer value refused":  {"pre$SEADEX_SCOUT_FEED_API_KEY", true},
		"a key merely carrying a dollar is refused":  {"abc$def-0f1e2d3c4b5a6978", true},
		"an embedded space is refused":               {"0f1e2d3c4b5a6978 8796a5b4c3d2", true},
		"a real 32-char key passes":                  {strings.Repeat("a", 32), false},
		"a short key passes the gate and warns only": {"hunter2", false},
	} {
		t.Run(name, func(t *testing.T) {
			rec := capture.Default(t)
			c := base
			c.IndexerAPIKey = tc.key
			err := c.Validate()
			if (err != nil) != tc.wantError {
				t.Fatalf("Validate() error = %v, want an error: %v", err, tc.wantError)
			}
			if err != nil {
				if !strings.Contains(err.Error(), "indexer.feed_api_key") {
					t.Errorf("Validate() error = %v, want it to name indexer.feed_api_key", err)
				}
				if strings.Contains(err.Error(), tc.key) {
					t.Errorf("Validate() error echoes the configured feed_api_key: %v", err)
				}
				return
			}
			if corpus := strings.Join(rec.Messages(), "\n"); strings.Contains(corpus, tc.key) ||
				rec.AttrContains("", "", tc.key) {
				t.Errorf("Validate() log leaks the configured feed_api_key value: %v", rec.Messages())
			}
		})
	}
}

func TestParseIntervalBoundsAndFallback(t *testing.T) {
	tests := []struct {
		name    string
		raw     string
		wantDur time.Duration
		wantExt bool
	}{
		{"below minimum clamps up to the floor", "5m", minPollInterval, false},
		{"above maximum clamps down", "9000h", maxPollInterval, false},
		{"minimum itself passes unclamped", "15m", minPollInterval, false},
		{"above the minimum passes unclamped", "30m", 30 * time.Minute, false},
		{"negative falls back to default", "-5h", DefaultPollInterval, false},
		{"unparseable falls back to default", "every day", DefaultPollInterval, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			dur, ext := parseInterval(tt.raw)
			if ext != tt.wantExt {
				t.Errorf("parseInterval(%q) external = %v, want %v", tt.raw, ext, tt.wantExt)
			}
			if dur != tt.wantDur {
				t.Errorf("parseInterval(%q) = %v, want %v", tt.raw, dur, tt.wantDur)
			}
		})
	}
}

func TestToConfigNormalizesModeAndLogFormat(t *testing.T) {
	fc := defaultFileConfig()
	fc.Mode = "  DAEMON "
	fc.Log.Format = " JSON "

	c := fc.toConfig()

	if c.RunMode != RunModeDaemon {
		t.Errorf("RunMode = %q, want normalized %q", c.RunMode, RunModeDaemon)
	}
	if c.LogFormat != slogx.JSON {
		t.Errorf("LogFormat = %v, want normalized JSON", c.LogFormat)
	}
}

// TestToConfigWiresLogLevel pins the flatten-site wiring of log.level into
// Config.LogLevel, the twin of the LogFormat assertion in
// TestToConfigNormalizesModeAndLogFormat: every other test only ever expects
// the Info fallback, so nothing currently fails if the assignment stops
// reading fc.Log.Level.
func TestToConfigWiresLogLevel(t *testing.T) {
	fc := defaultFileConfig()
	fc.Log.Level = " DEBUG "

	c := fc.toConfig()

	if c.LogLevel != slog.LevelDebug {
		t.Errorf("LogLevel = %v, want debug from log.level", c.LogLevel)
	}
}

// TestToConfigWiresToggles pins the flatten-site wiring of every boolean the
// operator sets in the file: each toggle is set alone, so a dropped assignment
// AND a crossed one (exclude_remux reading require_dual_audio) both fail.
// Nothing else in the suite reads these four fields, so the whole wire can be
// cut while every test stays green and the configured filter does nothing.
func TestToConfigWiresToggles(t *testing.T) {
	tests := []struct {
		name string
		set  func(*fileConfig)
		get  func(Config) bool
	}{
		{"filters.exclude_remux", func(fc *fileConfig) { fc.Filters.ExcludeRemux = true }, func(c Config) bool { return c.ExcludeRemux }},
		{"filters.require_dual_audio", func(fc *fileConfig) { fc.Filters.RequireDualAudio = true }, func(c Config) bool { return c.RequireDualAudio }},
		{"filters.exclude_specials", func(fc *fileConfig) { fc.Filters.ExcludeSpecials = true }, func(c Config) bool { return c.ExcludeSpecials }},
		{"animebytes", func(fc *fileConfig) { fc.AnimeBytes = true }, func(c Config) bool { return c.AnimeBytes }},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			base := defaultFileConfig()
			if tt.get(base.toConfig()) {
				t.Errorf("%s = true for a default config, want false", tt.name)
			}
			fc := defaultFileConfig()
			tt.set(&fc)
			c := fc.toConfig()
			if !tt.get(c) {
				t.Errorf("%s = false after setting it in the file, want true", tt.name)
			}
			for _, other := range tests {
				if other.name != tt.name && other.get(c) {
					t.Errorf("setting %s also flipped %s (crossed wire)", tt.name, other.name)
				}
			}
		})
	}
}

// starterVars are the four environment variables config.example.yaml references
// for its connection values, in the order the tests below set or unset them.
var starterVars = []string{"SONARR_URL", "SONARR_API_KEY", "RADARR_URL", "RADARR_API_KEY"}

// loadExample loads the repo's config.example.yaml, which is also the embedded
// first-boot starter, with exactly the given starterVars set.
func loadExample(t *testing.T, env map[string]string) Config {
	t.Helper()
	path, err := filepath.Abs(filepath.Join("..", "..", "config.example.yaml"))
	if err != nil {
		t.Fatalf("resolve example path: %v", err)
	}
	c, err := load(path, lookupFrom(env))
	if err != nil {
		t.Fatalf("Load(config.example.yaml): %v", err)
	}
	return c
}

// TestExampleConfigStartsFromTheEnvironment pins the starter's contract: its four
// connection values are references, so the file validates with the variables set,
// switches Radarr on only when RADARR_URL is set, and fails with the error naming
// the missing piece (plus the warning naming the variable) when one is unset.
func TestExampleConfigStartsFromTheEnvironment(t *testing.T) {
	sonarr := map[string]string{"SONARR_URL": "http://sonarr:8989", "SONARR_API_KEY": testArrAPIKey}
	radarr := map[string]string{"RADARR_URL": "http://radarr:7878", "RADARR_API_KEY": testArrAPIKey}

	t.Run("sonarr variables set validates with radarr off", func(t *testing.T) {
		rec := capture.Default(t)
		c := loadExample(t, sonarr)
		if err := c.Validate(); err != nil {
			t.Fatalf("Validate() = %v, want nil", err)
		}
		if !c.SonarrEnabled() || c.SonarrURL != sonarr["SONARR_URL"] || c.SonarrAPIKey != testArrAPIKey {
			t.Errorf("sonarr = (%q, %q), want the two variables", c.SonarrURL, c.SonarrAPIKey)
		}
		if c.RadarrEnabled() {
			t.Errorf("radarr = (%q, %q), want off with RADARR_URL unset", c.RadarrURL, c.RadarrAPIKey)
		}
		if !rec.AttrContains("config references environment variables", "vars", "RADARR_URL") {
			t.Errorf("Load log = %v, want the line naming the unset radarr variables", rec.Messages())
		}
		// Radarr off is the documented two-variable start, so it warns about nothing.
		if n := rec.CountLevel(slog.LevelWarn, ""); n != 0 {
			t.Errorf("Load logged %d WARN line(s) for the two-variable start: %v", n, rec.Messages())
		}
	})
	t.Run("all four set switches both arrs on", func(t *testing.T) {
		rec := capture.Default(t)
		both := maps.Clone(sonarr)
		maps.Copy(both, radarr)
		c := loadExample(t, both)
		if err := c.Validate(); err != nil {
			t.Fatalf("Validate() = %v, want nil", err)
		}
		if !c.SonarrEnabled() || !c.RadarrEnabled() {
			t.Errorf("enabled = (sonarr %v, radarr %v), want both on", c.SonarrEnabled(), c.RadarrEnabled())
		}
		if rec.Contains("config references environment variables") {
			t.Errorf("Load warned about unresolved variables with all four set: %v", rec.Messages())
		}
	})
	t.Run("nothing set fails as no arr configured", func(t *testing.T) {
		c := loadExample(t, nil)
		err := c.Validate()
		if err == nil || !strings.Contains(err.Error(), "no arr configured") {
			t.Errorf("Validate() = %v, want the no-arr error", err)
		}
	})
	t.Run("url set with the key unset fails on the missing key and names the variable", func(t *testing.T) {
		rec := capture.Default(t)
		c := loadExample(t, map[string]string{"SONARR_URL": "http://sonarr:8989"})
		err := c.Validate()
		if err == nil || !strings.Contains(err.Error(), "sonarr.url is set but sonarr.api_key is empty") {
			t.Errorf("Validate() = %v, want the missing-key error", err)
		}
		if !rec.AttrContains("config references environment variables", "vars", "SONARR_API_KEY") {
			t.Errorf("Load log = %v, want the line naming SONARR_API_KEY", rec.Messages())
		}
	})
}

// TestExampleConfigHandEditedRunsWithoutVariables pins the file-only path: an
// operator who replaces the starter's references with values gets a config that
// loads, validates and reads no environment variable at all.
func TestExampleConfigHandEditedRunsWithoutVariables(t *testing.T) {
	example, err := os.ReadFile(filepath.Join("..", "..", "config.example.yaml"))
	if err != nil {
		t.Fatalf("read example: %v", err)
	}
	edited := strings.NewReplacer(
		"${SONARR_URL}", "http://sonarr:8989",
		"${SONARR_API_KEY}", testArrAPIKey,
		"${RADARR_URL}", "http://radarr:7878",
		"${RADARR_API_KEY}", testArrAPIKey,
	).Replace(string(example))
	for _, name := range starterVars {
		if strings.Contains(edited, "${"+name+"}") {
			t.Fatalf("the example still references %s after the edit", name)
		}
	}
	path := filepath.Join(t.TempDir(), "config.yaml")
	if err := os.WriteFile(path, []byte(edited), 0o600); err != nil {
		t.Fatal(err)
	}

	rec := capture.Default(t)
	c, err := load(path, lookupFrom(nil))
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if err := c.Validate(); err != nil {
		t.Fatalf("Validate() = %v, want nil for the hand-edited starter", err)
	}
	if !c.SonarrEnabled() || !c.RadarrEnabled() {
		t.Errorf("enabled = (sonarr %v, radarr %v), want both on from the literal values", c.SonarrEnabled(), c.RadarrEnabled())
	}
	if n := rec.Len(); n != 0 {
		t.Errorf("Load+Validate logged %d line(s) for a complete literal config, want none: %v", n, rec.Messages())
	}
}

// TestExistingLiteralConfigsKeepTheirBehaviour pins a file with literal url and
// api_key values and a written `enabled` on both arrs: it starts, enables exactly
// what it says, reads no variable and logs nothing. The smoke fixture under tests/
// is the committed instance.
func TestExistingLiteralConfigsKeepTheirBehaviour(t *testing.T) {
	t.Run("explicit toggles with literal values", func(t *testing.T) {
		rec := capture.Default(t)
		path := filepath.Join(t.TempDir(), "config.yaml")
		content := "sonarr:\n  enabled: true\n  url: \"http://sonarr:8989\"\n  api_key: \"" + testArrAPIKey + "\"\n" +
			"radarr:\n  enabled: false\n  url: \"http://radarr:7878\"\n  api_key: \"" + testArrAPIKey + "\"\n"
		if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
		c, err := load(path, lookupFrom(nil))
		if err != nil {
			t.Fatalf("Load: %v", err)
		}
		if err := c.Validate(); err != nil {
			t.Fatalf("Validate() = %v, want nil", err)
		}
		if !c.SonarrEnabled() || c.RadarrEnabled() {
			t.Errorf("enabled = (sonarr %v, radarr %v), want exactly what the file says", c.SonarrEnabled(), c.RadarrEnabled())
		}
		if n := rec.Len(); n != 0 {
			t.Errorf("Load+Validate logged %d line(s), want none: %v", n, rec.Messages())
		}
	})
	t.Run("the smoke fixture validates", func(t *testing.T) {
		c, err := load(filepath.Join("..", "..", "tests", "fixtures", "config.yaml"), lookupFrom(nil))
		if err != nil {
			t.Fatalf("Load(tests/fixtures/config.yaml): %v", err)
		}
		if err := c.Validate(); err != nil {
			t.Fatalf("Validate() = %v, want nil", err)
		}
		if !c.SonarrEnabled() || c.RadarrEnabled() || !c.IndexerConfigured() {
			t.Errorf("fixture = (sonarr %v, radarr %v, indexer %v), want sonarr and the feed on",
				c.SonarrEnabled(), c.RadarrEnabled(), c.IndexerConfigured())
		}
	})
}

// TestExampleConfigMatchesLoader pins the rest of the shipped starter against the
// loader: every non-connection default it carries is the loader's own.
func TestExampleConfigMatchesLoader(t *testing.T) {
	t.Parallel()
	c := loadExample(t, nil)
	if c.PollInterval != DefaultPollInterval || c.PollExternal {
		t.Errorf("PollInterval = %v external=%v, want built-in %v", c.PollInterval, c.PollExternal, DefaultPollInterval)
	}
	if c.RunMode != RunModeDaemon {
		t.Errorf("RunMode = %q, want %q", c.RunMode, RunModeDaemon)
	}
	if c.ReportDir != defaultReportDir {
		t.Errorf("ReportDir = %q, want %q", c.ReportDir, defaultReportDir)
	}
	// The starter ships filters.exclude_tags empty, which must mean NOTHING is
	// filtered: a release SeaDex tagged Broken reaches all three surfaces until
	// the operator lists the tag.
	for _, s := range []tagfilter.Surface{
		tagfilter.SurfaceFindings, tagfilter.SurfaceReport, tagfilter.SurfaceFeed,
	} {
		if c.TagFilter.Excludes([]string{"Broken", "Incomplete"}, s) {
			t.Errorf("the shipped starter filters a warned release from surface %d", s)
		}
	}
}

// TestLoadEnvValueWithYAMLSyntax pins the ${VAR} contract for values carrying
// YAML syntax: expansion happens on parsed string nodes, so a quote or newline
// in an environment value stays scalar content instead of breaking the
// document structure.
func TestLoadEnvValueWithYAMLSyntax(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	path := filepath.Join(dir, "config.yaml")
	content := "sonarr:\n  enabled: true\n  url: \"http://sonarr:8989\"\n  api_key: \"${SONARR_API_KEY}\"\n"
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg, err := load(path, lookupFrom(map[string]string{"SONARR_API_KEY": "key\"withquote\nand-newline"}))
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if cfg.SonarrAPIKey != "key\"withquote\nand-newline" {
		t.Fatalf("SonarrAPIKey = %q", cfg.SonarrAPIKey)
	}
}

// TestLoadRejectsUnknownKeys pins the strict unknown-key contract of Load:
// a misspelled or misplaced key fails the load with the offending key
// named and its line kept, instead of being silently ignored (the reproduced
// case: a config with top-level anime_bytes plus filters.animebytes loaded and
// validated while Config.AnimeBytes stayed false).
func TestLoadRejectsUnknownKeys(t *testing.T) {
	const arr = "sonarr:\n  enabled: true\n  url: http://sonarr:8989\n  api_key: k\n"
	tests := []struct {
		name    string
		content string
		wants   []string
	}{
		{
			name:    "misspelled top-level key",
			content: arr + "anime_bytes: true\n",
			wants:   []string{`line 5, column 1: unknown configuration key "anime_bytes"`},
		},
		{
			name:    "misplaced nested key",
			content: arr + "filters:\n  animebytes: true\n",
			wants:   []string{`line 6, column 3: unknown configuration key "animebytes"`},
		},
		{
			name:    "reproduced double miss reports both keys",
			content: arr + "anime_bytes: true\nfilters:\n  animebytes: true\n",
			wants: []string{
				`unknown configuration key "anime_bytes"`,
				`unknown configuration key "animebytes"`,
			},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "config.yaml")
			if err := os.WriteFile(path, []byte(tt.content), 0o600); err != nil {
				t.Fatal(err)
			}
			_, err := Load(path)
			if err == nil {
				t.Fatal("Load() = nil error, want unknown-key rejection")
			}
			for _, want := range tt.wants {
				if !strings.Contains(err.Error(), want) {
					t.Errorf("Load() error = %q, want it to contain %q", err, want)
				}
			}
		})
	}
}

// TestLoadRejectsMistypedKeys pins the doc.Decode error branch of Load: a
// structurally valid YAML document whose value types do not fit the config
// shape must fail loudly, not half-load onto the defaults.
func TestLoadRejectsMistypedKeys(t *testing.T) {
	dir := t.TempDir()
	tests := []struct {
		name    string
		content string
	}{
		{"sequence where mapping expected", "sonarr: [1, 2]\n"},
		{"string where bool expected", "animebytes: definitely\n"},
		{"mapping where string expected", "poll_interval: {h: 3}\n"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			path := filepath.Join(dir, strings.ReplaceAll(tt.name, " ", "-")+".yaml")
			if err := os.WriteFile(path, []byte(tt.content), 0o600); err != nil {
				t.Fatal(err)
			}
			if _, err := Load(path); err == nil {
				t.Errorf("Load(%s) = nil error, want decode error", tt.name)
			}
		})
	}
}

// TestLoadRejectsMultiDocumentConfig pins the single-document contract of Load:
// a single-document decode and the strict unknown-key pre-decode both read only the first
// YAML document, so a stray "---" separator would silently drop every section below it. Load
// rejects a multi-document file loudly, the empty trailing document a stray end-of-file
// separator produces included, while trailing whitespace/comments and a leading
// document-start marker keep loading. The check is yamlenv.CheckSingleDocument; this pins
// that its static sentinel surfaces through Load's wrap.
func TestLoadRejectsMultiDocumentConfig(t *testing.T) {
	const arr = "sonarr:\n  enabled: true\n  url: http://sonarr:8989\n  api_key: k\n"
	const wantMsg = "more than one YAML document; remove the '---' separator"
	write := func(t *testing.T, content string) string {
		t.Helper()
		path := filepath.Join(t.TempDir(), "config.yaml")
		if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
		return path
	}

	rejected := map[string]string{
		"second document":    arr + "---\nradarr:\n  enabled: true\n  url: http://radarr:7878\n  api_key: rk\n",
		"trailing separator": arr + "---\n",
	}
	for name, content := range rejected {
		t.Run(name+" rejected", func(t *testing.T) {
			_, err := Load(write(t, content))
			if err == nil {
				t.Fatal("Load() = nil error, want multi-document rejection")
			}
			if !strings.Contains(err.Error(), wantMsg) {
				t.Errorf("Load() error = %q, want it to contain %q", err, wantMsg)
			}
		})
	}

	loaded := map[string]string{
		"trailing whitespace and comments": arr + "\n\n# trailing comment\n   \n",
		"leading document-start marker":    "---\n" + arr,
	}
	for name, content := range loaded {
		t.Run(name+" still loads", func(t *testing.T) {
			c, err := Load(write(t, content))
			if err != nil {
				t.Fatalf("Load: %v", err)
			}
			if c.SonarrAPIKey != "k" {
				t.Errorf("SonarrAPIKey = %q, want %q (first document must load intact)", c.SonarrAPIKey, "k")
			}
		})
	}
}

// TestLoadRefusesPaddedIndexerSecrets pins that the three indexer credentials reach
// the runtime byte for byte and that edge whitespace on one fails Validate naming
// that field, whether or not a Torznab URL turns the indexer on. Each has a copy
// outside this process (the feed key in every arr, the Prowlarr key in Prowlarr, the
// passkey at AnimeBytes), so a trim would load a key that differs from that copy.
func TestLoadRefusesPaddedIndexerSecrets(t *testing.T) {
	t.Parallel()
	clean := map[string]string{
		"feed_api_key":     strings.Repeat("a1b2c3d4", 4),
		"prowlarr_api_key": strings.Repeat("9f8e7d6c", 4),
		"ab_passkey":       testABPasskey,
	}
	render := func(indexer map[string]string, torznab bool) string {
		urls := ""
		if torznab {
			urls = "  nyaa_torznab_url: http://prowlarr:9696/22/api\n" +
				"  ab_torznab_url: http://prowlarr:9696/2/api\n"
		}
		return "sonarr:\n  url: http://sonarr:8989\n  api_key: " + strings.Repeat("4b5a6978", 4) + "\n" +
			"animebytes: true\n" +
			"indexer:\n" + urls +
			"  feed_api_key: \"" + indexer["feed_api_key"] + "\"\n" +
			"  prowlarr_api_key: \"" + indexer["prowlarr_api_key"] + "\"\n" +
			"  ab_passkey: \"" + indexer["ab_passkey"] + "\"\n"
	}
	loadIndexer := func(t *testing.T, indexer map[string]string, torznab bool) Config {
		t.Helper()
		path := filepath.Join(t.TempDir(), "config.yaml")
		if err := os.WriteFile(path, []byte(render(indexer, torznab)), 0o600); err != nil {
			t.Fatal(err)
		}
		c, err := load(path, lookupFrom(nil))
		if err != nil {
			t.Fatalf("Load: %v", err)
		}
		return c
	}

	for _, torznab := range []bool{true, false} {
		t.Run("clean keys validate with torznab urls "+strconv.FormatBool(torznab), func(t *testing.T) {
			t.Parallel()
			c := loadIndexer(t, clean, torznab)
			if err := c.Validate(); err != nil {
				t.Fatalf("Validate() = %v, want nil for unpadded keys", err)
			}
		})
	}
	for _, tc := range []struct {
		field   string
		padded  string
		torznab bool
		got     func(*Config) string
	}{
		{"feed_api_key", " " + clean["feed_api_key"], true, func(c *Config) string { return c.IndexerAPIKey }},
		{"prowlarr_api_key", clean["prowlarr_api_key"] + " ", true, func(c *Config) string { return c.IndexerProwlarrAPIKey }},
		{"ab_passkey", "\t" + clean["ab_passkey"], true, func(c *Config) string { return c.IndexerABPasskey }},
		{"feed_api_key", clean["feed_api_key"] + "\t", false, func(c *Config) string { return c.IndexerAPIKey }},
		{"prowlarr_api_key", " " + clean["prowlarr_api_key"], false, func(c *Config) string { return c.IndexerProwlarrAPIKey }},
		{"ab_passkey", clean["ab_passkey"] + " ", false, func(c *Config) string { return c.IndexerABPasskey }},
	} {
		t.Run(tc.field+" with torznab urls "+strconv.FormatBool(tc.torznab), func(t *testing.T) {
			t.Parallel()
			indexer := maps.Clone(clean)
			indexer[tc.field] = tc.padded
			c := loadIndexer(t, indexer, tc.torznab)
			if got := tc.got(&c); got != tc.padded {
				t.Errorf("indexer.%s = %q, want the configured bytes %q", tc.field, got, tc.padded)
			}
			err := c.Validate()
			if err == nil {
				t.Fatalf("Validate() = nil, want an error refusing the padded indexer.%s", tc.field)
			}
			if !strings.Contains(err.Error(), "indexer."+tc.field) {
				t.Errorf("Validate() error = %v, want it to name indexer.%s", err, tc.field)
			}
			if strings.Contains(err.Error(), clean[tc.field]) {
				t.Errorf("Validate() error echoes the configured indexer.%s: %v", tc.field, err)
			}
		})
	}
}

func TestToConfigTrimsIndexerURLs(t *testing.T) {
	fc := defaultFileConfig()
	fc.Indexer = indexerFile{
		NyaaTorznabURL: "\thttp://prowlarr:9696/22/api ",
		ABTorznabURL:   " http://prowlarr:9696/2/api\n",
	}

	c := fc.toConfig()

	if c.IndexerNyaaTorznabURL != "http://prowlarr:9696/22/api" {
		t.Errorf("IndexerNyaaTorznabURL = %q, want trimmed", c.IndexerNyaaTorznabURL)
	}
	if c.IndexerABTorznabURL != "http://prowlarr:9696/2/api" {
		t.Errorf("IndexerABTorznabURL = %q, want trimmed", c.IndexerABTorznabURL)
	}
}

// TestLoadExpandsEnvInSequenceValues pins that ${VAR} expansion reaches string
// scalars inside YAML sequences (the arr_tags lists), not just mapping values.
func TestLoadExpandsEnvInSequenceValues(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	path := filepath.Join(dir, "config.yaml")
	content := "sonarr:\n  enabled: true\n  url: http://sonarr:8989\n  api_key: k\n" +
		"arr_tags:\n  include:\n    - ${SEADEX_SCOUT_TAG}\n"
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	c, err := load(path, lookupFrom(map[string]string{"SEADEX_SCOUT_TAG": "anime"}))
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if len(c.IncludeTags) != 1 || c.IncludeTags[0] != "anime" {
		t.Errorf("IncludeTags = %v, want the expanded [anime]", c.IncludeTags)
	}
}

// TestLoadParseErrorOmitsSecretAlias pins the fail-closed posture of Load's
// parse error: a literal secret pasted unquoted where a
// string was expected can be read as a YAML alias, and go-yaml's parse error
// ("unknown anchor 'X' referenced") embeds it verbatim. main logs Load's error
// at startup, so neither the returned error nor the captured log corpus may
// carry any fragment of the secret; the parse error must route through
// yamlenv.SanitizeDecodeError like the decode errors.
func TestLoadParseErrorOmitsSecretAlias(t *testing.T) {
	const sentinel = "LEAK-SENTINEL-a1b2"
	rec := capture.Default(t)
	path := filepath.Join(t.TempDir(), "config.yaml")
	content := "sonarr:\n  enabled: true\n  url: http://sonarr:8989\n  api_key: *" + sentinel + "\n"
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}

	_, err := Load(path)
	if err == nil {
		t.Fatal("Load() = nil error, want unknown-anchor parse error")
	}
	corpus := err.Error() + "\n" + strings.Join(rec.Messages(), "\n")
	for _, frag := range []string{sentinel, "LEAK", "SENTINEL", "a1b2"} {
		if strings.Contains(corpus, frag) {
			t.Errorf("parse-error corpus leaks secret fragment %q: %q", frag, corpus)
		}
	}
}

// TestSanitizeYAMLErrorFallbacks and TestIsLinePrefix moved with the
// sanitizer to github.com/cplieger/go/yamlenv (SanitizeDecodeError's
// fallback, collision-guard, and line-prefix tables live there); the
// Load-level tests above and below pin the app-visible posture end to end,
// including the WithUnknownKeyEcho policy (TestLoadRejectsUnknownKeys).

// TestLoadDuplicateKeyErrorKeepsLineNumbers pins the duplicate-mapping-key
// TypeError entry shape through the decode-error redaction: the most common
// hand-edit mistake a YAML config invites (a copy-pasted second block) must be
// reported as a duplicate key with both line numbers kept (they are
// value-independent), while the key excerpt - which a misindented paste can
// fill with a secret - is redacted.
func TestLoadDuplicateKeyErrorKeepsLineNumbers(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.yaml")
	content := "sonarr:\n  enabled: true\nsonarr:\n  enabled: true\n"
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}

	_, err := Load(path)
	if err == nil {
		t.Fatal("Load() = nil error, want duplicate-key error")
	}
	msg := err.Error()
	if !strings.Contains(msg, "line 3, column 1: mapping key <redacted> already defined at line 1") {
		t.Errorf("Load() error = %q, want redacted duplicate-key entry keeping both line numbers", msg)
	}
	if strings.Contains(msg, "sonarr") {
		t.Errorf("Load() error = %q, leaks the duplicated key text", msg)
	}
}

// TestLoadLeavesMappingKeysLiteral pins the documented yamlenv.ExpandWith contract
// that ${VAR} expansion touches only string VALUES: a mapping key carrying an
// allowlisted reference stays byte-for-byte literal, so an environment value
// can never rewrite the document structure the operator wrote. With strict
// unknown-key checking the literal key is rejected by name - had
// it been expanded it would have materialized the real animebytes key and
// loaded silently with the toggle flipped.
func TestLoadLeavesMappingKeysLiteral(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "config.yaml")
	content := "sonarr:\n  enabled: true\n  url: http://sonarr:8989\n  api_key: k\n" +
		"\"${SEADEX_SCOUT_KEY}\": true\n"
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	_, err := load(path, lookupFrom(map[string]string{"SEADEX_SCOUT_KEY": "animebytes"}))
	if err == nil {
		t.Fatal("Load() = nil error: the mapping key ${SEADEX_SCOUT_KEY} was expanded into a real key; keys must stay literal")
	}
	if !strings.Contains(err.Error(), `unknown configuration key "${SEADEX_SCOUT_KEY}"`) {
		t.Errorf("Load() error = %q, want the literal ${SEADEX_SCOUT_KEY} rejected as an unknown key", err)
	}
}

// TestURLEmbedsCredential pins the sole trigger of the credential-leak config
// warning: userinfo (with or without a password), a credential-like query
// parameter (the NAME SET is pinned by TestIsCredentialParamName), the
// case-insensitive fold, the raw-query scan that still flags a
// credential in a malformed semicolon-delimited pair that net/url.Query drops, and the silent
// parse-failure and clean-URL negatives.
func TestURLEmbedsCredential(t *testing.T) {
	tests := []struct {
		name string
		url  string
		want bool
	}{
		{"empty", "", false},
		{"clean", "http://prowlarr:9696/22/api", false},
		{"benign query", "http://prowlarr:9696/22/api?t=caps", false},
		{"userinfo", "http://user:pw@prowlarr:9696/22/api", true},
		{"username-only userinfo", "http://token@prowlarr:9696/22/api", true},
		{"apikey", "http://prowlarr:9696/22/api?apikey=k", true},
		{"uppercase APIKEY", "http://prowlarr:9696/22/api?APIKEY=k", true},
		{"malformed semicolon pair keeps apikey flagged", "http://prowlarr:9696/22/api?apikey=k;foo=x", true},
		{"credential after semicolon in malformed pair", "http://prowlarr:9696/22/api?foo=x;passkey=k", true},
		{"uppercase credential in malformed pair", "http://prowlarr:9696/22/api?APIKEY=k;foo=x", true},
		{"percent-encoded credential in malformed pair", "http://prowlarr:9696/22/api?%61pikey=k;foo=x", true},
		{"malformed pair without credential", "http://prowlarr:9696/22/api?foo=x;bar=y", false},
		{"credential name in value position", "http://prowlarr:9696/22/api?mode=apikey", false},
		{"unparseable", "http://[::1", false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := urlEmbedsCredential(tt.url); got != tt.want {
				t.Errorf("urlEmbedsCredential(%q) = %v, want %v", tt.url, got, tt.want)
			}
		})
	}
}

// TestIsCredentialParamName pins the name set: exact names, compared without
// regard to case, and no compound spelling.
func TestIsCredentialParamName(t *testing.T) {
	for _, tc := range []struct {
		name string
		want bool
	}{
		{"apikey", true},
		{"API_KEY", true},
		{"torrent_pass", true},
		{"rss_key", true},
		{"prowlarr_apikey", false},
		{"mode", false},
		{"", false},
	} {
		if got := isCredentialParamName(tc.name); got != tc.want {
			t.Errorf("isCredentialParamName(%q) = %v, want %v", tc.name, got, tc.want)
		}
	}
}

// TestValidateWarnsOnCredentialBearingTorznabURL pins validateIndexer's
// credential-embedding torznab-URL diagnostic: a credential-like query
// parameter or userinfo in either torznab URL fires the warning naming ONLY
// the field (never the credential-bearing URL, which the warning exists to
// keep out of logs), and clean URLs stay silent.
func TestValidateWarnsOnCredentialBearingTorznabURL(t *testing.T) {
	base := func() Config {
		return Config{
			RunMode: RunModeDaemon, SonarrURL: "http://sonarr:8989", SonarrAPIKey: "k",
			IndexerAPIKey:         strings.Repeat("a", 16),
			IndexerProwlarrAPIKey: "pk",
			IndexerNyaaTorznabURL: "http://prowlarr:9696/22/api",
			IndexerABTorznabURL:   "http://prowlarr:9696/2/api",
		}
	}
	const warnMsg = "torznab url embeds a credential-like query parameter or userinfo"

	t.Run("apikey query param warns naming the nyaa field", func(t *testing.T) {
		const cred = "leaked-cred-sentinel"
		rec := capture.Default(t)
		c := base()
		c.IndexerNyaaTorznabURL = "http://prowlarr:9696/22/api?apikey=" + cred
		if err := c.Validate(); err != nil {
			t.Fatalf("Validate: %v", err)
		}
		if !rec.Contains(warnMsg) || !rec.AttrContains("", "field", "indexer.nyaa_torznab_url") {
			t.Errorf("Validate() log = %v, want the credential warning naming indexer.nyaa_torznab_url", rec.Messages())
		}
		corpus := strings.Join(rec.Messages(), "\n")
		if strings.Contains(corpus, cred) || rec.AttrContains("", "", cred) {
			t.Errorf("Validate() log leaks the credential value: %v", rec.Messages())
		}
	})
	t.Run("userinfo credential warns naming the ab field", func(t *testing.T) {
		const cred = "userinfo-pw-sentinel"
		rec := capture.Default(t)
		c := base()
		c.IndexerABTorznabURL = "http://user:" + cred + "@prowlarr:9696/2/api"
		if err := c.Validate(); err != nil {
			t.Fatalf("Validate: %v", err)
		}
		if !rec.Contains(warnMsg) || !rec.AttrContains("", "field", "indexer.ab_torznab_url") {
			t.Errorf("Validate() log = %v, want the credential warning naming indexer.ab_torznab_url", rec.Messages())
		}
		corpus := strings.Join(rec.Messages(), "\n")
		if strings.Contains(corpus, cred) || rec.AttrContains("", "", cred) {
			t.Errorf("Validate() log leaks the userinfo credential value: %v", rec.Messages())
		}
	})
	t.Run("clean torznab urls stay silent", func(t *testing.T) {
		rec := capture.Default(t)
		c := base()
		if err := c.Validate(); err != nil {
			t.Fatalf("Validate: %v", err)
		}
		if rec.Contains(warnMsg) {
			t.Errorf("Validate() log = %v, want no credential warning for clean urls", rec.Messages())
		}
	})
}

// TestValidateArrURLCredentialPosture pins Validate's arr URL posture: a
// query-bearing url (where pasted credentials land) is rejected naming ONLY the
// field, since the arr client refuses a base URL with a query; a userinfo url
// is rejected the same way, since the arr client refuses a base URL with a
// user name or password. Neither path echoes the credential.
func TestValidateArrURLCredentialPosture(t *testing.T) {
	t.Run("apikey query param is rejected naming only the sonarr field", func(t *testing.T) {
		const cred = "leaked-arr-cred-sentinel"
		rec := capture.Default(t)
		c := Config{RunMode: RunModeDaemon, SonarrURL: "http://sonarr:8989?apikey=" + cred, SonarrAPIKey: "k"}
		err := c.Validate()
		if err == nil {
			t.Fatal("Validate() = nil, want the no-query rejection")
		}
		if !strings.Contains(err.Error(), "sonarr.url is not a usable address: it must not hold a ?") {
			t.Errorf("Validate() error = %q, want the field-name-only no-query rejection", err)
		}
		if strings.Contains(err.Error(), cred) {
			t.Errorf("Validate() error leaks the credential value: %v", err)
		}
		corpus := strings.Join(rec.Messages(), "\n")
		if strings.Contains(corpus, cred) || rec.AttrContains("", "", cred) {
			t.Errorf("Validate() log leaks the credential value: %v", rec.Messages())
		}
	})
	t.Run("userinfo url is rejected naming only the radarr field", func(t *testing.T) {
		const cred = "arr-userinfo-pw-sentinel"
		rec := capture.Default(t)
		c := Config{RunMode: RunModeDaemon, RadarrURL: "http://user:" + cred + "@radarr:7878", RadarrAPIKey: "k"}
		err := c.Validate()
		if err == nil {
			t.Fatal("Validate() = nil, want the no-userinfo rejection")
		}
		if !strings.Contains(err.Error(), "radarr.url must not contain a user name or password") {
			t.Errorf("Validate() error = %q, want the field-name-only no-userinfo rejection", err)
		}
		if !strings.Contains(err.Error(), "such as http://radarr:7878") {
			t.Errorf("Validate() error = %q, want what to write instead", err)
		}
		if strings.Contains(err.Error(), cred) || strings.Contains(err.Error(), "user:") {
			t.Errorf("Validate() error leaks the credential value: %v", err)
		}
		corpus := strings.Join(rec.Messages(), "\n")
		if strings.Contains(corpus, cred) || rec.AttrContains("", "", cred) {
			t.Errorf("Validate() log leaks the userinfo credential value: %v", rec.Messages())
		}
	})
}

// TestValidateAcceptsTheAddressesPeopleWrite pins that the arr client's reading of
// an address takes each form a home uses.
func TestValidateAcceptsTheAddressesPeopleWrite(t *testing.T) {
	for _, address := range []string{
		"http://sonarr:8989", "http://my_sonarr:8989/", "https://nas.example/sonarr", "https://nas.example/sonarr/",
		"http://192.0.2.10:8989", "http://[2001:db8::10]:8989", "HTTP://NAS:8989", "https://nas.example:443",
	} {
		c := Config{RunMode: RunModeDaemon, SonarrURL: address, SonarrAPIKey: "k"}
		if err := c.Validate(); err != nil {
			t.Errorf("Validate(sonarr.url %s) = %v, want it accepted", address, err)
		}
	}
}

// TestLoadEmptyOrCommentOnlyConfig pins Load's contract for a config file that exists but
// carries no YAML document (empty, or comments only): the load succeeds on the pure defaults
// baseline and the failure surfaces at Validate with the no-arr error, so a touched but
// never-filled config fails loudly with an actionable message instead of a parse error or a
// silent half-boot. Such a file is zero documents, which yamlenv loads as "keep the
// defaults".
func TestLoadEmptyOrCommentOnlyConfig(t *testing.T) {
	tests := map[string]string{
		"empty file":               "",
		"comment-only file":        "# fill me in\n\n# see config.example.yaml\n",
		"document-end marker only": "...\n",
	}
	for name, content := range tests {
		t.Run(name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "config.yaml")
			if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
				t.Fatal(err)
			}
			c, err := Load(path)
			if err != nil {
				t.Fatalf("Load() = %v, want nil (a document-less file loads the defaults)", err)
			}
			if c.RunMode != RunModeDaemon {
				t.Errorf("RunMode = %q, want default %q", c.RunMode, RunModeDaemon)
			}
			if c.PollInterval != DefaultPollInterval || c.PollExternal {
				t.Errorf("PollInterval = %v external=%v, want built-in default %v", c.PollInterval, c.PollExternal, DefaultPollInterval)
			}
			if c.ReportDir != defaultReportDir {
				t.Errorf("ReportDir = %q, want default %q", c.ReportDir, defaultReportDir)
			}
			verr := c.Validate()
			if verr == nil {
				t.Fatal("Validate() = nil, want the no-arr rejection")
			}
			if !strings.Contains(verr.Error(), "no arr configured") {
				t.Errorf("Validate() error = %q, want the no-arr-configured message", verr)
			}
		})
	}
}

// TestLoadLeavesNonAllowlistedEnvLiteral pins the negative half of the
// allowlist wiring at Load level: a set but non-allowlisted environment
// variable (${HOME}) referenced in the config is never expanded - the literal
// survives into the runtime Config - so an arbitrary host env value can never
// be injected into a config field through a ${VAR} reference.
func TestLoadLeavesNonAllowlistedEnvLiteral(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "config.yaml")
	content := "sonarr:\n  enabled: true\n  url: http://sonarr:8989\n  api_key: ${HOME}\n"
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	c, err := load(path, lookupFrom(map[string]string{"HOME": "/home/leaked-value"}))
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if c.SonarrAPIKey != "${HOME}" {
		t.Errorf("SonarrAPIKey = %q, want the literal ${HOME} (non-allowlisted vars must never expand)", c.SonarrAPIKey)
	}
}

// TestLoadAbsentArrURLIsNoURL pins that the arr sections carry no baseline url:
// a url key the file omits is empty, so a section with a key alone is off, and one
// switched on explicitly fails naming the url it lacks. A baseline url would
// switch on every arr a file never mentions.
func TestLoadAbsentArrURLIsNoURL(t *testing.T) {
	tests := []struct {
		name    string
		content string
		wantErr string
	}{
		{"key alone is off", "sonarr:\n  api_key: k\n", "no arr configured"},
		{"explicit true with a key alone names the missing url", "sonarr:\n  enabled: true\n  api_key: k\n", "sonarr.api_key is set but sonarr.url is empty"},
		{"a sonarr-only file leaves radarr off", "sonarr:\n  url: http://sonarr:8989\n  api_key: k\n", ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "config.yaml")
			if err := os.WriteFile(path, []byte(tt.content), 0o600); err != nil {
				t.Fatal(err)
			}
			c, err := Load(path)
			if err != nil {
				t.Fatalf("Load: %v", err)
			}
			if c.RadarrURL != "" || c.RadarrEnabled() {
				t.Errorf("RadarrURL = %q, want empty for a file with no radarr section", c.RadarrURL)
			}
			verr := c.Validate()
			if tt.wantErr == "" {
				if verr != nil {
					t.Errorf("Validate() = %v, want nil", verr)
				}
				return
			}
			if verr == nil || !strings.Contains(verr.Error(), tt.wantErr) {
				t.Errorf("Validate() = %v, want an error containing %q", verr, tt.wantErr)
			}
		})
	}
}

// TestValidateWarnsOnCredentialBearingPublicURL pins warnPublicURLProblems'
// credential-embedding diagnostic: userinfo or a credential-like query
// parameter in sonarr/radarr public_url fires the warning naming ONLY the
// field (deep-links are credential-redacted, so the value never rides the
// log), and clean public URLs stay silent.
func TestValidateWarnsOnCredentialBearingPublicURL(t *testing.T) {
	const warnMsg = "public_url embeds userinfo or a credential-like query parameter"

	t.Run("apikey query param warns naming the sonarr field", func(t *testing.T) {
		const cred = "public-url-cred-sentinel"
		rec := capture.Default(t)
		c := Config{
			RunMode: RunModeDaemon, SonarrURL: "http://sonarr:8989", SonarrAPIKey: "k",
			SonarrPublicURL: "https://sonarr.example.com?apikey=" + cred,
		}
		if err := c.Validate(); err != nil {
			t.Fatalf("Validate: %v", err)
		}
		if !rec.Contains(warnMsg) || !rec.AttrContains("", "field", "sonarr.public_url") {
			t.Errorf("Validate() log = %v, want the credential warning naming sonarr.public_url", rec.Messages())
		}
		corpus := strings.Join(rec.Messages(), "\n")
		if strings.Contains(corpus, cred) || rec.AttrContains("", "", cred) {
			t.Errorf("Validate() log leaks the credential value: %v", rec.Messages())
		}
	})
	t.Run("userinfo credential warns naming the radarr field", func(t *testing.T) {
		const cred = "public-url-pw-sentinel"
		rec := capture.Default(t)
		c := Config{
			RunMode: RunModeDaemon, RadarrURL: "http://radarr:7878", RadarrAPIKey: "k",
			RadarrPublicURL: "https://user:" + cred + "@radarr.example.com",
		}
		if err := c.Validate(); err != nil {
			t.Fatalf("Validate: %v", err)
		}
		if !rec.Contains(warnMsg) || !rec.AttrContains("", "field", "radarr.public_url") {
			t.Errorf("Validate() log = %v, want the credential warning naming radarr.public_url", rec.Messages())
		}
		corpus := strings.Join(rec.Messages(), "\n")
		if strings.Contains(corpus, cred) || rec.AttrContains("", "", cred) {
			t.Errorf("Validate() log leaks the userinfo credential value: %v", rec.Messages())
		}
	})
	t.Run("clean public urls stay silent", func(t *testing.T) {
		rec := capture.Default(t)
		c := Config{
			RunMode: RunModeDaemon, SonarrURL: "http://sonarr:8989", SonarrAPIKey: "k",
			SonarrPublicURL: "https://sonarr.example.com",
		}
		if err := c.Validate(); err != nil {
			t.Fatalf("Validate: %v", err)
		}
		if rec.Contains(warnMsg) {
			t.Errorf("Validate() log = %v, want no credential warning for a clean public_url", rec.Messages())
		}
	})
}

// TestValidateWarnsOnPublicURLQuery pins warnPublicURLProblems' distinct
// query-breaks-deep-links diagnostic: a query on sonarr/radarr public_url
// (including a bare trailing "?") fires the warning naming the field while
// Validate stays warn-only - the existing tests exercise this branch only
// incidentally beside the credential warning, so negating its condition
// would otherwise go unnoticed.
func TestValidateWarnsOnPublicURLQuery(t *testing.T) {
	tests := map[string]struct {
		cfg   Config
		field string
	}{
		"sonarr non-empty query": {
			cfg: Config{
				RunMode: RunModeDaemon, SonarrURL: "http://sonarr:8989", SonarrAPIKey: "k",
				SonarrPublicURL: "https://sonarr.example.com?theme=dark",
			},
			field: "sonarr.public_url",
		},
		"radarr bare trailing query": {
			cfg: Config{
				RunMode: RunModeDaemon, RadarrURL: "http://radarr:7878", RadarrAPIKey: "k",
				RadarrPublicURL: "https://radarr.example.com?",
			},
			field: "radarr.public_url",
		},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			rec := capture.Default(t)
			if err := tt.cfg.Validate(); err != nil {
				t.Fatalf("Validate() error = %v, want query-bearing public_url to remain warn-only", err)
			}
			if !rec.Contains("public_url contains a query; report deep-links append the route after it") {
				t.Errorf("Validate() log = %v, want the query-bearing public_url warning", rec.Messages())
			}
			if !rec.AttrContains("", "field", tt.field) {
				t.Errorf("Validate() log = %v, want the warning to name %s", rec.Messages(), tt.field)
			}
		})
	}
}

// TestValidateIndexerEmptyABPasskeyWarning pins the empty-ab_passkey startup
// warning (indexer.ab_torznab_url set + indexer.ab_passkey empty): the /ab
// RSS feed builds its download links from the passkey, so the operator gets a
// config-time signal instead of discovering it in downstream arr RSS
// failures. Silent when the passkey is configured.
func TestValidateIndexerEmptyABPasskeyWarning(t *testing.T) {
	base := Config{
		RunMode: RunModeDaemon, SonarrURL: "http://s", SonarrAPIKey: "k",
		IndexerAPIKey:         strings.Repeat("a", 32),
		IndexerProwlarrAPIKey: "pk",
		IndexerABTorznabURL:   "http://prowlarr:9696/2/api",
	}
	t.Run("ab url with empty passkey warns", func(t *testing.T) {
		rec := capture.Default(t)
		c := base
		if err := c.Validate(); err != nil {
			t.Fatalf("Validate: %v", err)
		}
		if !rec.Contains("indexer.ab_passkey is empty") {
			t.Errorf("Validate() log = %v, want the empty-ab_passkey warning", rec.Messages())
		}
	})
	t.Run("ab url with passkey stays silent", func(t *testing.T) {
		rec := capture.Default(t)
		c := base
		c.IndexerABPasskey = testABPasskey
		if err := c.Validate(); err != nil {
			t.Fatalf("Validate: %v", err)
		}
		if rec.Contains("indexer.ab_passkey is empty") {
			t.Errorf("Validate() log = %v, want no empty-ab_passkey warning", rec.Messages())
		}
	})
}

// TestValidateWarnsOnRelativeReportDir pins the relative-report.dir
// diagnostic: filesafe's path gate rejects a non-absolute path, so a
// relative report.dir validates cleanly and then loses both halves of the
// report pair at the end of a report run. Warn-only at config time (a daemon
// that never reports is unaffected), and the warning is field-name-only -
// report.dir is secret-capable via ${VAR} expansion, so the value is never
// echoed.
func TestValidateWarnsOnRelativeReportDir(t *testing.T) {
	t.Run("relative report dir warns", func(t *testing.T) {
		rec := capture.Default(t)
		cfg := Config{
			RunMode: RunModeDaemon, ReportDir: "./s3cret-dir",
			SonarrURL: "http://sonarr:8989", SonarrAPIKey: "k",
		}

		if err := cfg.Validate(); err != nil {
			t.Fatalf("Validate() error = %v, want a relative report.dir to remain warn-only", err)
		}
		if !rec.Contains("report.dir is not a usable absolute path") ||
			!rec.AttrContains("", "field", "report.dir") {
			t.Errorf("Validate() log = %v, want the relative-report.dir warning", rec.Messages())
		}
		for _, m := range rec.Messages() {
			if strings.Contains(m, "s3cret-dir") {
				t.Errorf("Validate() log echoes the configured value: %q", m)
			}
		}
		if rec.AttrContains("", "", "s3cret-dir") {
			t.Errorf("Validate() structured attributes echo the configured value: %v", rec.Messages())
		}
	})

	t.Run("absolute report dir stays silent", func(t *testing.T) {
		rec := capture.Default(t)
		cfg := Config{
			RunMode: RunModeDaemon, ReportDir: defaultReportDir,
			SonarrURL: "http://sonarr:8989", SonarrAPIKey: "k",
		}

		if err := cfg.Validate(); err != nil {
			t.Fatalf("Validate: %v", err)
		}
		if rec.Contains("report.dir is not a usable absolute path") {
			t.Errorf("Validate() log = %v, want no relative-report.dir warning", rec.Messages())
		}
	})
}

// TestValidateWarnsOnUnexpandedSecretRef pins warnUnexpandedSecretRefs after it
// narrowed to its one remaining field. indexer.ab_passkey is the only credential
// in this config with no charset gate (AnimeBytes constrains only the length, so
// the app must not invent a charset), which makes this warning the only thing
// that can see a placeholder in it. All three env-reference spellings warn -
// including the unterminated "${NAME" form, which reached the runtime silently
// until secretref's braced arm made its closing brace optional - a plain passkey
// stays silent, and the warning names the field while never echoing the value.
func TestValidateWarnsOnUnexpandedSecretRef(t *testing.T) {
	const msg = "still holds a literal environment-variable reference"
	tests := []struct {
		name     string
		passkey  string
		wantWarn bool
	}{
		{"non-allowlisted braced ref warns", "${AB_PASSKEY}", true},
		{"brace-less shell ref warns", "$SEADEX_SCOUT_AB_PASSKEY", true},
		{"unterminated braced ref warns", "${SEADEX_SCOUT_AB_PASSKEY", true},
		{"plain passkey stays silent", testABPasskey, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			rec := capture.Default(t)
			// No torznab URL: validateABPasskey deliberately passes a PARKED
			// passkey, so this warning is the whole diagnostic on this config
			// shape - which is exactly the state it exists for.
			c := Config{
				RunMode: RunModeDaemon, SonarrURL: "http://sonarr:8989",
				SonarrAPIKey: testArrAPIKey, IndexerABPasskey: tt.passkey,
			}
			if err := c.Validate(); err != nil {
				t.Fatalf("Validate: %v", err)
			}
			if got := rec.AttrContains(msg, "field", "indexer.ab_passkey"); got != tt.wantWarn {
				t.Errorf("env-ref warning present = %v, want %v (messages %v)", got, tt.wantWarn, rec.Messages())
			}
			if rec.AttrContains(msg, "", tt.passkey) {
				t.Errorf("env-ref warning echoes the configured value: %v", rec.Messages())
			}
		})
	}
}

// TestValidateSecretRefWarningUnreachableForGatedKeys pins the reason the other
// three fields left warnUnexpandedSecretRefs rather than being kept "just in
// case": each is now refused outright for containing a '$', by a gate that runs
// BEFORE the warning on every config shape, so an entry for it could never fire.
// A warning that cannot be reached is worse than no warning - it reads as live
// coverage. If any of these ever stops erroring, this test fails and the field
// must go back into warnUnexpandedSecretRefs.
func TestValidateSecretRefWarningUnreachableForGatedKeys(t *testing.T) {
	const ref = "${SEADEX_SCOUT_MISSING}"
	tests := map[string]Config{
		"sonarr.api_key": {
			RunMode: RunModeDaemon, SonarrURL: "http://sonarr:8989", SonarrAPIKey: ref,
		},
		"radarr.api_key": {
			RunMode: RunModeDaemon, RadarrURL: "http://radarr:7878", RadarrAPIKey: ref,
		},
		// Deliberately WITHOUT a torznab url: the Prowlarr gate is unconditional
		// precisely so this shape cannot slip through, since validateIndexer
		// never runs here.
		"indexer.prowlarr_api_key": {
			RunMode: RunModeDaemon, SonarrURL: "http://sonarr:8989",
			SonarrAPIKey: testArrAPIKey, IndexerProwlarrAPIKey: ref,
		},
	}
	for field, cfg := range tests {
		t.Run(field, func(t *testing.T) {
			rec := capture.Default(t)
			err := cfg.Validate()
			if err == nil {
				t.Fatalf("Validate() = nil, want a hard error for a placeholder in %s", field)
			}
			if !strings.Contains(err.Error(), field) {
				t.Errorf("Validate() error = %q, want it to name %s", err, field)
			}
			if rec.Contains("still holds a literal environment-variable reference") {
				t.Errorf("the narrowed warning fired for %s; the hard gate is supposed to have "+
					"decided already: %v", field, rec.Messages())
			}
		})
	}
}

// TestToConfigTagFilterDefaultFiltersNothing pins the default the operator gets
// with no filters.exclude_tags at all, and with an explicit empty map: the two
// must be indistinguishable, and BOTH must filter nothing on every surface. A
// release SeaDex tagged Broken therefore reaches the findings, the report and
// the feed - the deliberate default, not an oversight.
func TestToConfigTagFilterDefaultFiltersNothing(t *testing.T) {
	tests := map[string]map[string][]string{
		"absent section": nil,
		"empty map":      {},
	}
	warned := []string{"Broken", "Incomplete"}
	for name, raw := range tests {
		t.Run(name, func(t *testing.T) {
			fc := defaultFileConfig()
			fc.Filters.ExcludeTags = raw

			c := fc.toConfig()

			if c.tagFilterErr != nil {
				t.Errorf("tagFilterErr = %v, want nil", c.tagFilterErr)
			}
			for _, s := range []tagfilter.Surface{
				tagfilter.SurfaceFindings, tagfilter.SurfaceReport, tagfilter.SurfaceFeed,
			} {
				if c.TagFilter.Excludes(warned, s) {
					t.Errorf("a warned release is excluded from surface %d by default", s)
				}
			}
		})
	}
}

// TestToConfigTagFilterPopulated pins the wiring of a real filters.exclude_tags
// map onto the runtime policy, including per-surface selectivity and the
// case-insensitive tag key the file may spell any way.
func TestToConfigTagFilterPopulated(t *testing.T) {
	fc := defaultFileConfig()
	fc.Filters.ExcludeTags = map[string][]string{
		"BROKEN":     {"findings", "report", "feed"},
		"incomplete": {" Feed "},
	}

	c := fc.toConfig()

	if c.tagFilterErr != nil {
		t.Errorf("tagFilterErr = %v, want nil", c.tagFilterErr)
	}
	tests := []struct {
		tag     string
		surface tagfilter.Surface
		want    bool
	}{
		{"broken", tagfilter.SurfaceFindings, true},
		{"broken", tagfilter.SurfaceReport, true},
		{"broken", tagfilter.SurfaceFeed, true},
		{"incomplete", tagfilter.SurfaceFeed, true},
		{"incomplete", tagfilter.SurfaceFindings, false},
		{"incomplete", tagfilter.SurfaceReport, false},
		{"dual-audio", tagfilter.SurfaceFeed, false},
	}
	for _, tt := range tests {
		if got := c.TagFilter.Excludes([]string{tt.tag}, tt.surface); got != tt.want {
			t.Errorf("Excludes(%q, surface %d) = %v, want %v", tt.tag, tt.surface, got, tt.want)
		}
	}
}

// TestToConfigTagFilterRejections pins every filters.exclude_tags input that is
// a startup error rather than a silent no-op, and that each error keeps the
// config package's field-name-only posture: it names the field and the valid
// surface set, never the operator's tag key or the rejected surface value
// (either can hold a ${VAR}-expanded secret placed there by a typo).
func TestToConfigTagFilterRejections(t *testing.T) {
	many := make(map[string][]string, maxExcludeTags+1)
	for i := range maxExcludeTags + 1 {
		many["tag"+strconv.Itoa(i)] = []string{"feed"}
	}
	tests := []struct {
		name     string
		raw      map[string][]string
		wantErr  string
		wantAway string
	}{
		{
			name:     "unknown surface",
			raw:      map[string][]string{"broken": {"findings", "alerts-s3cret"}},
			wantErr:  "unknown surface",
			wantAway: "alerts-s3cret",
		},
		{
			name:     "no surfaces",
			raw:      map[string][]string{"broken-s3cret": {}},
			wantErr:  "lists no surfaces",
			wantAway: "broken-s3cret",
		},
		{
			name:    "blank tag key",
			raw:     map[string][]string{"   ": {"feed"}},
			wantErr: "blank tag key",
		},
		{
			name:     "over-long tag key",
			raw:      map[string][]string{strings.Repeat("s3cret", 20): {"feed"}},
			wantErr:  "longer than",
			wantAway: "s3crets3cret",
		},
		{
			name:    "too many tags",
			raw:     many,
			wantErr: "more than",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			fc := defaultFileConfig()
			fc.Filters.ExcludeTags = tt.raw

			c := fc.toConfig()

			if c.tagFilterErr == nil {
				t.Fatal("tagFilterErr = nil, want an error")
			}
			msg := c.tagFilterErr.Error()
			if !strings.Contains(msg, tt.wantErr) {
				t.Errorf("error %q does not mention %q", msg, tt.wantErr)
			}
			if !strings.Contains(msg, "filters.exclude_tags") {
				t.Errorf("error %q does not name the field", msg)
			}
			if tt.wantAway != "" && strings.Contains(msg, tt.wantAway) {
				t.Errorf("error %q echoes the operator-supplied value", msg)
			}
			// A rejected map must not leave a half-built policy behind.
			if c.TagFilter.Excludes([]string{"broken"}, tagfilter.SurfaceFeed) {
				t.Error("a rejected exclude_tags map still produced exclusions")
			}
		})
	}
}

// TestToConfigFilterBoundsAreInclusive pins the accepted edge of both
// filters.* list bounds, which only the rejection tables above touch today. Both
// errors say "more than", and the caps are what the README publishes as the
// allowed size, so a bound read one entry tight refuses a config the operator
// wrote to spec and stops the app at startup with a message that says the list is
// too long when it is not.
func TestToConfigFilterBoundsAreInclusive(t *testing.T) {
	t.Run("an ignore list exactly at the bound is accepted", func(t *testing.T) {
		ids := make([]int, 0, maxIgnoreIDs)
		for i := range maxIgnoreIDs {
			ids = append(ids, i+1)
		}
		fc := defaultFileConfig()
		fc.Filters.Ignore = ids

		c := fc.toConfig()

		if c.ignoreErr != nil {
			t.Fatalf("ignoreErr = %v for a list of exactly %d ids, want nil", c.ignoreErr, maxIgnoreIDs)
		}
		if len(c.IgnoreFindings) != maxIgnoreIDs {
			t.Errorf("IgnoreFindings holds %d ids, want %d", len(c.IgnoreFindings), maxIgnoreIDs)
		}
	})
	t.Run("an exclude_tags map exactly at the bound is accepted", func(t *testing.T) {
		tags := make(map[string][]string, maxExcludeTags)
		for i := range maxExcludeTags {
			tags["tag"+strconv.Itoa(i)] = []string{"feed"}
		}
		fc := defaultFileConfig()
		fc.Filters.ExcludeTags = tags

		c := fc.toConfig()

		if c.tagFilterErr != nil {
			t.Fatalf("tagFilterErr = %v for a map of exactly %d tags, want nil", c.tagFilterErr, maxExcludeTags)
		}
		if !c.TagFilter.Excludes([]string{"tag0"}, tagfilter.SurfaceFeed) {
			t.Error("a map exactly at the bound produced no exclusions")
		}
	})
	t.Run("an exclude_tags key exactly at the length bound is accepted", func(t *testing.T) {
		key := strings.Repeat("k", maxExcludeTagLen)
		fc := defaultFileConfig()
		fc.Filters.ExcludeTags = map[string][]string{key: {"feed"}}

		c := fc.toConfig()

		if c.tagFilterErr != nil {
			t.Fatalf("tagFilterErr = %v for a %d-byte tag key, want nil", c.tagFilterErr, maxExcludeTagLen)
		}
		if !c.TagFilter.Excludes([]string{key}, tagfilter.SurfaceFeed) {
			t.Errorf("a %d-byte tag key produced no exclusion", maxExcludeTagLen)
		}
	})
}

// TestValidateSurfacesTagFilterError pins that a rejected filters.exclude_tags
// map stops the app at startup (Validate), naming the valid surface set so the
// operator can fix the file without reading the source.
func TestValidateSurfacesTagFilterError(t *testing.T) {
	fc := defaultFileConfig()
	fc.Sonarr = arrFile{Enabled: new(true), URL: "http://sonarr:8989", APIKey: "k"}
	fc.Filters.ExcludeTags = map[string][]string{"broken": {"alerts"}}

	c := fc.toConfig()

	err := c.Validate()
	if err == nil {
		t.Fatal("Validate() = nil, want the exclude_tags error")
	}
	for _, want := range []string{"findings", "report", "feed"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("error %q does not name the valid surface %q", err, want)
		}
	}
	// The same config with a valid surface list must run.
	fc.Filters.ExcludeTags = map[string][]string{"broken": {"feed"}}
	ok := fc.toConfig()
	if err := ok.Validate(); err != nil {
		t.Errorf("Validate() with a valid exclude_tags = %v, want nil", err)
	}
}

// TestLoadTagFilterFromFile pins the whole path from YAML text to the runtime
// policy: the nested map decodes, an unknown key inside filters is still
// rejected by the strict loader, and the empty-map spelling in
// config.example.yaml loads to a policy that filters nothing.
func TestLoadTagFilterFromFile(t *testing.T) {
	dir := t.TempDir()
	populated := filepath.Join(dir, "populated.yaml")
	body := "sonarr:\n  enabled: true\n  url: \"http://sonarr:8989\"\n  api_key: \"k\"\n" +
		"filters:\n  exclude_tags:\n    Broken: [findings, feed]\n"
	if err := os.WriteFile(populated, []byte(body), 0o600); err != nil {
		t.Fatalf("write config: %v", err)
	}
	c, err := Load(populated)
	if err != nil {
		t.Fatalf("Load() error = %v", err)
	}
	if !c.TagFilter.Excludes([]string{"broken"}, tagfilter.SurfaceFindings) {
		t.Error("configured tag is not excluded from findings")
	}
	if c.TagFilter.Excludes([]string{"broken"}, tagfilter.SurfaceReport) {
		t.Error("an unlisted surface is filtered")
	}

	empty := filepath.Join(dir, "empty.yaml")
	emptyBody := "sonarr:\n  enabled: true\n  url: \"http://sonarr:8989\"\n  api_key: \"k\"\n" +
		"filters:\n  exclude_tags: {}\n"
	if err := os.WriteFile(empty, []byte(emptyBody), 0o600); err != nil {
		t.Fatalf("write config: %v", err)
	}
	ec, err := Load(empty)
	if err != nil {
		t.Fatalf("Load() error = %v", err)
	}
	if err := ec.Validate(); err != nil {
		t.Fatalf("Validate() error = %v", err)
	}
	if ec.TagFilter.Excludes([]string{"broken"}, tagfilter.SurfaceFeed) {
		t.Error("an empty exclude_tags map filtered a tag")
	}
}

// TestToConfigIgnoreSet pins filters.ignore's flattening onto the runtime
// emission-suppression set: the absent key and an explicit empty list are
// indistinguishable and both suppress nothing (one unambiguous spelling of
// "suppress nothing"), a real list becomes a set, and duplicates collapse
// because a set is what the notifier wants.
func TestToConfigIgnoreSet(t *testing.T) {
	tests := []struct {
		name string
		raw  []int
		want []int
	}{
		{name: "absent key", raw: nil},
		{name: "empty list", raw: []int{}},
		{name: "single id", raw: []int{154587}, want: []int{154587}},
		{name: "several ids", raw: []int{154587, 21519}, want: []int{154587, 21519}},
		{name: "duplicates collapse", raw: []int{7, 7, 7, 9}, want: []int{7, 9}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			fc := defaultFileConfig()
			fc.Filters.Ignore = tt.raw

			c := fc.toConfig()

			if c.ignoreErr != nil {
				t.Errorf("ignoreErr = %v, want nil", c.ignoreErr)
			}
			if len(tt.want) == 0 {
				if c.IgnoreFindings != nil {
					t.Errorf("IgnoreFindings = %v, want nil (absent and empty must be indistinguishable)", c.IgnoreFindings)
				}
				return
			}
			if len(c.IgnoreFindings) != len(tt.want) {
				t.Errorf("IgnoreFindings holds %d ids (%v), want %d", len(c.IgnoreFindings), c.IgnoreFindings, len(tt.want))
			}
			for _, id := range tt.want {
				if _, ok := c.IgnoreFindings[id]; !ok {
					t.Errorf("IgnoreFindings is missing %d (%v)", id, c.IgnoreFindings)
				}
			}
		})
	}
}

// TestToConfigIgnoreRejections pins every filters.ignore input that is a
// startup error rather than a silent no-op: a list past the bound, and any
// non-positive AniList ID (SeaDex IDs start at 1, so a 0 or negative entry is a
// typo that would suppress nothing while the operator believes it suppresses
// something). A rejected list must leave NO half-built set behind, otherwise a
// refused config would still suppress an emission.
func TestToConfigIgnoreRejections(t *testing.T) {
	many := make([]int, 0, maxIgnoreIDs+1)
	for i := range maxIgnoreIDs + 1 {
		many = append(many, i+1)
	}
	tests := []struct {
		name    string
		raw     []int
		wantErr string
	}{
		{name: "over the bound", raw: many, wantErr: "more than"},
		{name: "zero id", raw: []int{154587, 0}, wantErr: "non-positive"},
		{name: "negative id", raw: []int{-1}, wantErr: "non-positive"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			fc := defaultFileConfig()
			fc.Filters.Ignore = tt.raw

			c := fc.toConfig()

			if c.ignoreErr == nil {
				t.Fatal("ignoreErr = nil, want an error")
			}
			msg := c.ignoreErr.Error()
			if !strings.Contains(msg, tt.wantErr) {
				t.Errorf("error %q does not mention %q", msg, tt.wantErr)
			}
			if !strings.Contains(msg, "filters.ignore") {
				t.Errorf("error %q does not name the field", msg)
			}
			if c.IgnoreFindings != nil {
				t.Errorf("IgnoreFindings = %v after a rejected list, want nil", c.IgnoreFindings)
			}
		})
	}
}

// TestValidateSurfacesIgnoreError pins that a rejected filters.ignore list
// stops the app at startup rather than degrading into a silently inactive
// suppression set: the list is parsed once at flatten time, so Validate is the
// only place that error can surface.
func TestValidateSurfacesIgnoreError(t *testing.T) {
	fc := defaultFileConfig()
	fc.Sonarr = arrFile{Enabled: new(true), URL: "http://sonarr:8989", APIKey: "k"}
	fc.Filters.Ignore = []int{0}

	c := fc.toConfig()
	if err := c.Validate(); err == nil {
		t.Fatal("Validate() = nil, want the filters.ignore error")
	} else if !strings.Contains(err.Error(), "filters.ignore") {
		t.Errorf("Validate() error = %v, want it to name filters.ignore", err)
	}

	// The same config with a valid list must run.
	fc.Filters.Ignore = []int{154587}
	ok := fc.toConfig()
	if err := ok.Validate(); err != nil {
		t.Errorf("Validate() with a valid ignore list = %v, want nil", err)
	}
	if _, ignored := ok.IgnoreFindings[154587]; !ignored {
		t.Error("a validated config lost its ignore set")
	}
}

// TestLoadIgnoreFromFile pins the whole path from YAML text to the runtime set,
// including the `ignore: []` spelling config.example.yaml ships (which must
// load and suppress nothing) and the strict loader's rejection of a
// wrong-typed value.
func TestLoadIgnoreFromFile(t *testing.T) {
	const arrs = "sonarr:\n  enabled: true\n  url: \"http://sonarr:8989\"\n  api_key: \"k\"\n"
	dir := t.TempDir()
	write := func(t *testing.T, name, body string) string {
		t.Helper()
		path := filepath.Join(dir, name)
		if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
			t.Fatalf("write config: %v", err)
		}
		return path
	}

	t.Run("populated ignore list", func(t *testing.T) {
		c, err := Load(write(t, "populated.yaml", arrs+"filters:\n  ignore: [154587, 21519]\n"))
		if err != nil {
			t.Fatalf("Load() error = %v", err)
		}
		if err := c.Validate(); err != nil {
			t.Fatalf("Validate() error = %v", err)
		}
		for _, id := range []int{154587, 21519} {
			if _, ok := c.IgnoreFindings[id]; !ok {
				t.Errorf("configured ignore id %d missing from %v", id, c.IgnoreFindings)
			}
		}
	})

	t.Run("shipped empty spelling", func(t *testing.T) {
		ec, err := Load(write(t, "empty.yaml", arrs+"filters:\n  ignore: []\n"))
		if err != nil {
			t.Fatalf("Load() of the shipped empty spelling error = %v", err)
		}
		if err := ec.Validate(); err != nil {
			t.Fatalf("Validate() error = %v", err)
		}
		if ec.IgnoreFindings != nil {
			t.Errorf("IgnoreFindings = %v, want nil for an empty list", ec.IgnoreFindings)
		}
	})

	t.Run("string ignore rejected", func(t *testing.T) {
		if _, err := Load(write(t, "typed.yaml", arrs+"filters:\n  ignore: \"154587\"\n")); err == nil {
			t.Error("Load() of a string filters.ignore = nil error, want the strict decode rejection")
		}
	})

	// A fractional ID is refused rather than truncated to a show the operator never named.
	t.Run("fractional ignore rejected", func(t *testing.T) {
		_, err := Load(write(t, "fraction.yaml", arrs+"filters:\n  ignore: [154587.9]\n"))
		if err == nil || !strings.Contains(err.Error(), "cannot construct !!float <redacted> into int") || strings.Contains(err.Error(), "154587") {
			t.Errorf("Load() of a fractional filters.ignore = %v, want the redacted float-into-int refusal", err)
		}
	})
}

// TestValidateRejectsUnusableABPasskey pins the config boundary's ONE format gate on
// indexer.ab_passkey (validateABPasskey). A passkey that is not the shape AnimeBytes issues
// cannot build a grabbable download link, so it is a HARD startup error rather than a
// warning; empty stays the documented off state. The gate is POSITIVE - length plus no
// whitespace - so no case here is about a placeholder SPELLING: every unexpanded reference
// is refused by the rule that refuses a truncated paste, and reference recognition survives
// only as a hint in the message. The lengths are upstream authority (Jackett and Prowlarr
// both assert 32, 48 or 56), and neither constrains the CHARSET, so non-hex must pass.
func TestValidateRejectsUnusableABPasskey(t *testing.T) {
	base := Config{
		RunMode: RunModeDaemon, SonarrURL: "http://s", SonarrAPIKey: "k",
		IndexerNyaaTorznabURL: "http://prowlarr:9696/22/api",
		IndexerABTorznabURL:   "http://prowlarr:9696/2/api",
		IndexerAPIKey:         strings.Repeat("a", 32),
		IndexerProwlarrAPIKey: "pk",
	}
	for name, tc := range map[string]struct {
		passkey   string
		wantError bool
	}{
		"empty is the documented off state":               {"", false},
		"braced reference is refused":                     {"${SEADEX_SCOUT_AB_PASSKEY}", true},
		"brace-less reference is refused":                 {"$SEADEX_SCOUT_AB_PASSKEY", true},
		"unterminated braced paste is refused":            {"${SEADEX_SCOUT_AB_PASSKEY", true},
		"a reference inside a value is refused":           {"pre${SEADEX_SCOUT_AB_PASSKEY}post", true},
		"a short hand-typed value is refused":             {"0f1e2d3c4b5a6978", true},
		"a 32-character passkey passes":                   {"0f1e2d3c4b5a69788796a5b4c3d2e1f0", false},
		"a 48-character passkey passes":                   {strings.Repeat("b", 48), false},
		"a 56-character passkey passes":                   {strings.Repeat("c", 56), false},
		"31 characters is refused":                        {strings.Repeat("d", 31), true},
		"a non-hex charset is not the app's to constrain": {strings.Repeat("Zz+/=!", 5) + "aa", false},
		"an embedded space is refused":                    {strings.Repeat("e", 20) + " " + strings.Repeat("f", 11), true},
		"an embedded newline is refused":                  {strings.Repeat("g", 20) + "\n" + strings.Repeat("h", 11), true},
	} {
		t.Run(name, func(t *testing.T) {
			c := base
			c.IndexerABPasskey = tc.passkey
			err := c.Validate()
			if (err != nil) != tc.wantError {
				t.Fatalf("Validate() error = %v, want an error: %v", err, tc.wantError)
			}
			if err == nil {
				return
			}
			if !strings.Contains(err.Error(), "indexer.ab_passkey") {
				t.Errorf("Validate() error = %v, want it to name indexer.ab_passkey", err)
			}
			// Field-name-only: the passkey is a credential and must never ride
			// the error a startup failure prints.
			if strings.Contains(err.Error(), tc.passkey) {
				t.Errorf("Validate() error echoes the configured passkey: %v", err)
			}
		})
	}
}

// TestValidateAllowsParkedMalformedABPasskeyWithABOff pins the other half of the
// documented off switch: with ab_torznab_url empty no AB download link is built
// from the passkey, so a parked or unexpanded value must not stop the daemon the
// ALWAYS-ON compare loop rides in. The gate runs for a nyaa-only feed too
// (IndexerConfigured is either URL), and its reason for failing the config -
// every AB link is built from the passkey - does not hold with AB off.
func TestValidateAllowsParkedMalformedABPasskeyWithABOff(t *testing.T) {
	for _, passkey := range []string{"${SEADEX_SCOUT_AB_PASSKEY}", "passkey", "0f1e2d3c"} {
		c := Config{
			RunMode: RunModeDaemon, SonarrURL: "http://s", SonarrAPIKey: "k",
			IndexerNyaaTorznabURL: "http://prowlarr:9696/22/api",
			IndexerAPIKey:         strings.Repeat("a", 32),
			IndexerProwlarrAPIKey: "pk",
			IndexerABPasskey:      passkey,
		}
		if err := c.Validate(); err != nil {
			t.Errorf("Validate() with ab_torznab_url empty and ab_passkey %q = %v, want nil", passkey, err)
		}
	}
}

// TestValidateABPasskeyGateIsShapeNotCorrectness documents the one thing the
// gate deliberately does NOT do: a value that HAPPENS to be a 32-character
// environment-variable reference passes, because correctness is the operator's
// and surfaces as an AnimeBytes auth failure rather than as a config error.
// Pinned so a future cycle does not "fix" it by re-adding the placeholder
// heuristic the one positive gate replaced.
func TestValidateABPasskeyGateIsShapeNotCorrectness(t *testing.T) {
	const wellShapedRef = "${SEADEX_SCOUT_AB_PASSKEY_NAMES}"
	if len(wellShapedRef) != 32 {
		t.Fatalf("fixture length = %d, want 32", len(wellShapedRef))
	}
	c := Config{
		RunMode: RunModeDaemon, SonarrURL: "http://s", SonarrAPIKey: "k",
		IndexerNyaaTorznabURL: "http://prowlarr:9696/22/api",
		// AB must be ENABLED here or the gate returns early on the off switch
		// and this test would pass for the wrong reason (see
		// TestValidateAllowsParkedMalformedABPasskeyWithABOff).
		IndexerABTorznabURL:   "http://prowlarr:9696/2/api",
		IndexerAPIKey:         strings.Repeat("a", 32),
		IndexerProwlarrAPIKey: "pk",
		IndexerABPasskey:      wellShapedRef,
	}
	if err := c.Validate(); err != nil {
		t.Fatalf("Validate() = %v, want a well-shaped passkey to pass the SHAPE gate", err)
	}
}
