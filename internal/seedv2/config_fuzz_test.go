// Temporary: removed in the first release one to two months after stable
// v3.0.0 (seadex-scout decisions `v2-seed-removal`).

package seedv2

import (
	"bytes"
	"net/url"
	"slices"
	"strings"
	"testing"

	"github.com/cplieger/seadex-scout/internal/settings"
	"go.yaml.in/yaml/v4"
)

const leakSentinel = "LEAK-SENTINEL-9f3a"

// FuzzSeedConfigDecode drives the seed's config.yaml decode over untrusted
// files: it never panics, no value an allowlisted variable expands to
// reaches its error, and an outbound secret written as anything but a
// reference to its fixed variable is always named for refusal, with no
// secret or URL credential in the error.
func FuzzSeedConfigDecode(f *testing.F) {
	f.Add([]byte(arrs), "0123456789abcdef0123456789abcdef")
	f.Add([]byte("sonarr:\n  url: \"${SONARR_URL}\"\n  api_key: \"${SONARR_API_KEY}\"\n"), "${SONARR_API_KEY}")
	f.Add([]byte(arrs+"filters:\n  ignore: [\"${SEADEX_SCOUT_X}\"]\n  exclude_tags: {dub: [feed]}\n"), "")
	f.Add([]byte("indexer:\n  feed_api_key: \"${SEADEX_SCOUT_FEED_KEY}\"\n  ab_passkey: x\n"), "$RADARR_API_KEY")
	f.Add([]byte("poll_interval: \"${SEADEX_SCOUT_POLL}\"\nanimebytes: \"${SEADEX_SCOUT_AB}\"\n"), "a\x00b")
	f.Add([]byte("sonarr: [\n"), "${SONARR_API_KEY")
	f.Add([]byte("---\n---\n"), "\n")
	f.Fuzz(func(t *testing.T, doc []byte, value string) {
		everySet := func(name string) (string, bool) { return leakSentinel + name, true }
		if _, err := decodeConfig(doc, everySet); err != nil && !bytes.Contains(doc, []byte(leakSentinel)) &&
			strings.Contains(err.Error(), leakSentinel) {
			t.Fatalf("decodeConfig(%q) error carries an expanded value: %v", doc, err)
		}

		secret := leakSentinel + value
		none := func(string) (string, bool) { return "", false }
		secrets := map[string]any{
			"sonarr":  map[string]string{"api_key": secret, "url": "http://u:" + leakSentinel + "@" + value},
			"indexer": map[string]string{"prowlarr_api_key": secret, "nyaa_torznab_url": value + "?apikey=" + leakSentinel},
		}
		file, err := yaml.Marshal(secrets)
		if err != nil {
			return
		}
		got, err := decodeConfig(file, none)
		if err != nil {
			t.Fatalf("decodeConfig refused quoted strings: %v", err)
		}
		secrets["filters"] = map[string]any{"ignore": []string{value}}
		if refused, err := yaml.Marshal(secrets); err == nil {
			if _, err := decodeConfig(refused, none); err == nil || strings.Contains(err.Error(), leakSentinel) {
				t.Fatalf("decodeConfig of a string ignore id = %v, want a refusal carrying no secret", err)
			}
		}
		want := []secretRef{
			{field: "sonarr.api_key", fixed: "SONARR_API_KEY"},
			{field: "indexer.prowlarr_api_key", fixed: "SEADEX_SCOUT_PROWLARR_KEY"},
		}
		if len(got.secrets) != len(want) || got.secrets[0] != want[0] || got.secrets[1] != want[1] {
			t.Fatalf("secrets = %+v, want %+v", got.secrets, want)
		}
	})
}

// FuzzSeedURL drives an arr URL and a Prowlarr Torznab URL through the
// whole seed, from config.yaml and from SONARR_URL: a URL is stored exactly
// as written (trimmed) or refused, never with user info, and a refusal
// names only the field, so no URL text reaches the seed's line.
func FuzzSeedURL(f *testing.F) {
	for _, raw := range []string{
		"http://sonarr.example.com:8989", " https://sonarr.example.com/base ", "http://u:" + leakSentinel + "@sonarr.example.com",
		"http://prowlarr.example.com/1/api?apikey=" + leakSentinel, "http://sonarr.example.com/#frag", "ftp://x", "",
		"http://[::1]:8989", "http://sonarr.example.com:0", "http://sonarr.example.com\\@evil.example.com",
	} {
		f.Add(raw)
	}
	fields := []string{"connections.sonarr.url", "indexer.nyaa_torznab_url"}
	f.Fuzz(func(t *testing.T, raw string) {
		doc, err := yaml.Marshal(map[string]any{
			"sonarr":  map[string]string{"url": raw},
			"indexer": map[string]string{"nyaa_torznab_url": raw},
		})
		if err != nil {
			return
		}
		none := func(string) (string, bool) { return "", false }
		fromEnv := func(name string) (string, bool) { return raw, name == EnvSonarrURL }
		for _, run := range []struct {
			lookup func(string) (string, bool)
			doc    []byte
		}{{none, doc}, {fromEnv, nil}} {
			p := &plan{}
			p.decide(run.doc, nil, run.lookup, "")
			refused := map[string]bool{}
			for _, r := range p.refused {
				if !slices.Contains(fields, r.field) {
					t.Fatalf("refusal %+v names no seeded URL field", r)
				}
				refused[r.field] = true
			}
			for _, part := range p.parts {
				urls := map[string]string{}
				switch v := part.(type) {
				case *settings.Connections:
					urls[fields[0]] = v.Sonarr.URL
				case *settings.Indexer:
					if run.doc != nil {
						urls[fields[1]] = v.NyaaTorznabURL
					}
				}
				for field, stored := range urls {
					// A refused or blank URL leaves the part's default.
					if stored == "" && (refused[field] || strings.TrimSpace(raw) == "") {
						continue
					}
					if stored != strings.TrimSpace(raw) {
						t.Fatalf("stored %q for %q, want the trimmed input", stored, raw)
					}
					u, err := url.Parse(stored)
					if err != nil {
						t.Fatalf("stored %q does not parse: %v", stored, err)
					}
					if u.User != nil {
						t.Fatalf("stored %q carries user info", stored)
					}
				}
			}
		}
	})
}
