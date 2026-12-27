package settings

import (
	"reflect"
	"slices"
	"strings"
	"testing"
)

func TestSecretTargets(t *testing.T) {
	want := []string{
		"connections.radarr.url", "connections.sonarr.url",
		"indexer.ab_torznab_url", "indexer.nyaa_torznab_url", "security.oidc.issuer",
	}
	t.Run("the destinations are the arr URLs, the Prowlarr Torznab URLs and the issuer", func(t *testing.T) {
		if got := secretTargetPaths(); !slices.Equal(got, want) {
			t.Errorf("secretTargetPaths() = %v, want %v", got, want)
		}
	})
}

// proxyFields returns the paths of every field under types whose JSON name
// names a trusted-proxies or allowed-hosts list.
func proxyFields(parts map[PartName]reflect.Type) []string {
	var out []string
	var walk func(prefix string, t reflect.Type)
	walk = func(prefix string, t reflect.Type) {
		for t.Kind() == reflect.Slice || t.Kind() == reflect.Map {
			t = t.Elem()
		}
		if t.Kind() != reflect.Struct {
			return
		}
		for f := range t.Fields() {
			name, _, _ := strings.Cut(f.Tag.Get("json"), ",")
			if name == "" {
				name = f.Name
			}
			path := prefix + "." + name
			flat := strings.NewReplacer("_", "", "-", "").Replace(strings.ToLower(name))
			if strings.Contains(flat, "trustedprox") || strings.Contains(flat, "allowedhost") {
				out = append(out, path)
			}
			walk(path, f.Type)
		}
	}
	for name, t := range parts {
		walk(string(name), t)
	}
	slices.Sort(out)
	return out
}

func schemaParts() map[PartName]reflect.Type {
	out := map[PartName]reflect.Type{}
	for i, name := range Parts() {
		out[name] = partTypes[i]
	}
	return out
}

// TestNoProxySettings is the G-PROXY guard: the trusted proxies and the
// allowed hosts are environment-only, so no key can save them.
func TestNoProxySettings(t *testing.T) {
	t.Run("no part schema holds a trusted-proxies or allowed-hosts field", func(t *testing.T) {
		if got := proxyFields(schemaParts()); len(got) > 0 {
			t.Errorf("part fields naming a proxy or host list: %v", got)
		}
	})

	t.Run("a part that adds one is found", func(t *testing.T) {
		type security struct {
			Security
			Network struct {
				TrustedProxies []string `json:"trusted_proxies,omitempty"`
			} `json:"network"`
			AllowedHosts []string `json:"allowedHosts,omitempty"`
		}
		parts := schemaParts()
		parts[PartSecurity] = reflect.TypeFor[security]()
		want := []string{"security.allowedHosts", "security.network.trusted_proxies"}
		if got := proxyFields(parts); !slices.Equal(got, want) {
			t.Errorf("proxyFields = %v, want %v", got, want)
		}
	})

	t.Run("the schema list covers every part", func(t *testing.T) {
		if len(partTypes) != len(Parts()) {
			t.Fatalf("%d part types for %d parts", len(partTypes), len(Parts()))
		}
		for i, name := range Parts() {
			p, ok := reflect.TypeAssert[Part](reflect.New(partTypes[i]))
			if !ok || p.PartName() != name {
				t.Errorf("partTypes[%d] is not the %s part", i, name)
			}
		}
	})
}

// TestRetargeted: a save moves where a stored secret goes exactly when it
// changes an arr's URL or a Prowlarr Torznab URL; a public
// link, a switch or another part's field never does.
func TestRetargeted(t *testing.T) {
	conn := &Connections{
		Sonarr: Arr{URL: "http://sonarr:8989", PublicURL: "https://sonarr.example", Enabled: true},
		Radarr: Arr{URL: "http://radarr:7878", Enabled: true},
	}
	ix := &Indexer{NyaaTorznabURL: "http://prowlarr:9696/1/api", ABTorznabURL: "http://prowlarr:9696/2/api"}
	cases := []struct {
		name         string
		stored, next Part
		want         []string
	}{
		{"the sonarr URL", conn, &Connections{Sonarr: Arr{URL: "http://elsewhere:8989", PublicURL: "https://sonarr.example", Enabled: true}, Radarr: conn.Radarr}, []string{"sonarr.url"}},
		{"both arr URLs beside a switch", conn, &Connections{Sonarr: Arr{URL: "http://a:1", PublicURL: "https://sonarr.example", Enabled: false}, Radarr: Arr{URL: "http://b:2", Enabled: true}}, []string{"radarr.url", "sonarr.url"}},
		{"the public link and a switch only", conn, &Connections{Sonarr: Arr{URL: "http://sonarr:8989", PublicURL: "https://other.example"}, Radarr: conn.Radarr}, nil},
		{"a cleared Torznab URL", ix, &Indexer{ABTorznabURL: ix.ABTorznabURL}, []string{"nyaa_torznab_url"}},
		{"the expected callers only", ix, &Indexer{NyaaTorznabURL: ix.NyaaTorznabURL, ABTorznabURL: ix.ABTorznabURL, ExpectedCallers: []ExpectedCaller{{Arr: "sonarr", EnvKey: true}}}, nil},
		{"an unchanged part", ix, &Indexer{NyaaTorznabURL: ix.NyaaTorznabURL, ABTorznabURL: ix.ABTorznabURL}, nil},
		{"a part with no such field", &Filters{}, &Filters{ArrTagsExclude: []string{"4k"}}, nil},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := Retargeted(c.stored, c.next); !slices.Equal(got, c.want) {
				t.Errorf("Retargeted = %v, want %v", got, c.want)
			}
		})
	}
}
