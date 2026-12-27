// Temporary: removed in the first release one to two months after stable
// v3.0.0 (seadex-scout decisions `v2-seed-removal`).
//
// The schema, its defaults, the env allowlist and the unset-reference rule
// are copied from internal/config/config.go at seadex-scout 343853b, so the
// seed reads config.yaml exactly as v2 read it.

package seedv2

import (
	"errors"
	"slices"
	"strings"

	"github.com/cplieger/go/yamlenv"
	"github.com/cplieger/seadex-scout/internal/settings"
)

// maxConfigBytes is v2's bound on the config.yaml read.
const maxConfigBytes = 1 << 20

// fileConfig is v2's config.yaml schema. The seed writes only what v3 keeps,
// but every v2 key is declared, so the strict unknown-key check refuses
// exactly what v2 refused.
type fileConfig struct {
	Indexer      indexerFile `yaml:"indexer"`
	Log          logFile     `yaml:"log"`
	Report       reportFile  `yaml:"report"`
	PollInterval string      `yaml:"poll_interval"`
	Mode         string      `yaml:"mode"`
	Radarr       arrFile     `yaml:"radarr"`
	Sonarr       arrFile     `yaml:"sonarr"`
	ArrTags      tagsFile    `yaml:"arr_tags"`
	Filters      filtersFile `yaml:"filters"`
	AnimeBytes   bool        `yaml:"animebytes"`
}

type indexerFile struct {
	FeedAPIKey     string `yaml:"feed_api_key"`
	NyaaTorznabURL string `yaml:"nyaa_torznab_url"`
	ABTorznabURL   string `yaml:"ab_torznab_url"`
	ProwlarrAPIKey string `yaml:"prowlarr_api_key"`
	ABPasskey      string `yaml:"ab_passkey"`
}

// arrFile is one arr section. Absent Enabled means the arr is on exactly
// when its url is set.
type arrFile struct {
	Enabled   *bool  `yaml:"enabled"`
	URL       string `yaml:"url"`
	APIKey    string `yaml:"api_key"`
	PublicURL string `yaml:"public_url"`
}

type filtersFile struct {
	ExcludeTags      map[string][]string `yaml:"exclude_tags"`
	Ignore           []int               `yaml:"ignore"`
	ExcludeRemux     bool                `yaml:"exclude_remux"`
	RequireDualAudio bool                `yaml:"require_dual_audio"`
	ExcludeSpecials  bool                `yaml:"exclude_specials"`
}

type tagsFile struct {
	Include []string `yaml:"include"`
	Exclude []string `yaml:"exclude"`
}

type reportFile struct {
	Dir string `yaml:"dir"`
}

type logFile struct {
	Level  string `yaml:"level"`
	Format string `yaml:"format"`
}

func defaultFileConfig() fileConfig {
	return fileConfig{
		Mode:   "daemon",
		Report: reportFile{Dir: "/config/reports"},
		Log:    logFile{Level: "info", Format: "json"},
	}
}

// secretRef is an outbound secret config.yaml held in a form other than a
// reference to its fixed variable.
type secretRef struct {
	field string
	fixed settings.SecretName
}

// outboundSecrets are v2's outbound secret fields and the fixed variable
// each is read from in v3. indexer.feed_api_key is not one: it is the
// credential the arrs send, and the seed stores its hash.
var outboundSecrets = []struct {
	value func(*fileConfig) string
	field string
	fixed settings.SecretName
}{
	{func(c *fileConfig) string { return c.Sonarr.APIKey }, "sonarr.api_key", settings.SecretSonarrAPIKey},
	{func(c *fileConfig) string { return c.Radarr.APIKey }, "radarr.api_key", settings.SecretRadarrAPIKey},
	{func(c *fileConfig) string { return c.Indexer.ProwlarrAPIKey }, "indexer.prowlarr_api_key", settings.SecretProwlarrKey},
	{func(c *fileConfig) string { return c.Indexer.ABPasskey }, "indexer.ab_passkey", settings.SecretABPasskey},
}

// v2Config is config.yaml as v2 read it, with what the seed needs of the
// text as written.
type v2Config struct {
	// unresolved are the allowlisted variables the file named and the
	// environment did not set.
	unresolved []string
	secrets    []secretRef
	// urlFrom names, by arr, the variable its url was exactly a reference
	// to, when that variable was set.
	urlFrom map[string]string
	file    fileConfig
}

var errUnwritten = errors.New("config.yaml could not be read as written")

// expandNone allows no variable, so a decode through it reads the text as
// written.
func expandNone(string) bool { return false }

// decodeConfig decodes config.yaml through yamlenv with v2's allowlist and
// policy. Its error names a position, a type or an unknown key, never a value
// (TestDecodeConfigRefusals), so it is safe to log.
func decodeConfig(raw []byte, lookup func(string) (string, bool)) (v2Config, error) {
	fc := defaultFileConfig()
	unresolved, err := yamlenv.Load(raw, &fc, isAllowedEnvVar,
		yamlenv.WithLookupEnv(lookup),
		yamlenv.WithSanitizeOptions(yamlenv.WithUnknownKeyEcho(true)))
	if err != nil {
		return v2Config{}, err
	}
	var written fileConfig
	if _, err := yamlenv.Load(raw, &written, expandNone); err != nil {
		return v2Config{}, errUnwritten
	}
	c := v2Config{file: fc, unresolved: unresolved, urlFrom: map[string]string{}}
	for _, arr := range []struct {
		expanded *string
		written  string
		name     string
	}{{&c.file.Sonarr.URL, written.Sonarr.URL, arrSonarr}, {&c.file.Radarr.URL, written.Radarr.URL, arrRadarr}} {
		name, ok := soleRef(arr.written)
		switch {
		case !ok:
		case slices.Contains(unresolved, name):
			// v2 read an arr url naming an unset variable as empty, which
			// is how an unset RADARR_URL left Radarr off.
			*arr.expanded = ""
		default:
			c.urlFrom[arr.name] = name
		}
	}
	for _, s := range outboundSecrets {
		v := s.value(&written)
		if v == "" || v == "${"+string(s.fixed)+"}" {
			continue
		}
		c.secrets = append(c.secrets, secretRef{field: s.field, fixed: s.fixed})
	}
	return c, nil
}

// soleRef returns NAME when v is exactly ${NAME} for an allowlisted NAME.
func soleRef(v string) (string, bool) {
	name, ok := strings.CutPrefix(v, "${")
	if !ok {
		return "", false
	}
	if name, ok = strings.CutSuffix(name, "}"); !ok || name == "" || strings.ContainsAny(name, "${}") {
		return "", false
	}
	return name, isAllowedEnvVar(name)
}

// allowedEnvPrefixes is v2's ${VAR} allowlist: a stray ${HOME} stays
// literal.
var allowedEnvPrefixes = []string{"SONARR_", "RADARR_", "SEADEX_SCOUT_"}

func isAllowedEnvVar(key string) bool {
	for _, prefix := range allowedEnvPrefixes {
		if strings.HasPrefix(key, prefix) {
			return true
		}
	}
	return false
}
