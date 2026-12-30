package settings

import (
	"reflect"
	"slices"
	"strings"
	"testing"
)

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
		type indexer struct {
			Indexer
			Network struct {
				TrustedProxies []string `json:"trusted_proxies,omitempty"`
			} `json:"network"`
			AllowedHosts []string `json:"allowedHosts,omitempty"`
		}
		parts := schemaParts()
		parts[PartIndexer] = reflect.TypeFor[indexer]()
		want := []string{"indexer.allowedHosts", "indexer.network.trusted_proxies"}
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
