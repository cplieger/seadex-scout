package store_test

import (
	"slices"
	"testing"

	"github.com/cplieger/bolttable"
	"github.com/cplieger/seadex-scout/internal/store"
)

type anyRow struct {
	Pad string `json:"pad,omitempty"`
	N   int    `json:"n"`
}

func (*anyRow) Canonicalize() {}

// fullSchema declares every table of the file over a placeholder row type.
func fullSchema(t *testing.T) *store.Schema {
	t.Helper()
	s, err := store.NewSchema()
	if err != nil {
		t.Fatal(err)
	}
	for _, spec := range store.Tables() {
		if spec.Namespace == store.NSMeta {
			continue
		}
		if _, err := store.Define[uint64, anyRow](s, spec, bolttable.Uint64Key{}, 1); err != nil {
			t.Fatalf("Define %s.%s (%#x): %v", spec.Namespace.Name, spec.Name, spec.Prefix, err)
		}
	}
	return s
}

func TestNamespaceClassification(t *testing.T) {
	want := map[string]store.NamespaceClass{
		"inputs": store.Derived, "view": store.Derived, "health": store.Derived, "runs": store.Derived,
		"feed": store.Derived, "arr": store.Derived, "telemetry": store.Derived,
		"ledger": store.Durable, "user": store.Durable, "grabs": store.Durable,
		"accounts": store.Durable, "account_methods": store.Durable, "security": store.Durable, "upstream": store.Durable, "meta": store.Durable,
	}
	s := fullSchema(t)

	t.Run("every namespace has its class", func(t *testing.T) {
		got := map[string]store.NamespaceClass{}
		for _, ns := range s.Declared() {
			got[ns.Name] = ns.Class
		}
		for name, class := range want {
			if got[name] != class {
				t.Errorf("namespace %s class = %d, want %d", name, got[name], class)
			}
		}
		for name := range got {
			if _, ok := want[name]; !ok {
				t.Errorf("namespace %s is declared with no expected class", name)
			}
		}
	})

	t.Run("no table takes a retired prefix or the synthetic one", func(t *testing.T) {
		for _, spec := range store.Tables() {
			if slices.Contains(store.RetiredPrefixes(), spec.Prefix) || spec.Prefix == bolttable.SyntheticPrefix {
				t.Errorf("table %s.%s uses prefix %#x", spec.Namespace.Name, spec.Name, spec.Prefix)
			}
		}
	})

	t.Run("no retired namespace is declared", func(t *testing.T) {
		for _, name := range store.RetiredNamespaces() {
			if _, ok := want[name]; ok {
				t.Errorf("retired namespace %s is declared", name)
			}
		}
	})

	t.Run("a reset is allowed for derived and retired names only", func(t *testing.T) {
		for name, class := range want {
			if got := s.DerivedOrRetired(name); got != (class == store.Derived) {
				t.Errorf("DerivedOrRetired(%s) = %t, want %t", name, got, class == store.Derived)
			}
		}
		for _, name := range store.RetiredNamespaces() {
			if !s.DerivedOrRetired(name) {
				t.Errorf("DerivedOrRetired(%s) = false for a retired namespace", name)
			}
		}
		for _, name := range []string{"bolttable", "unknown"} {
			if s.DerivedOrRetired(name) {
				t.Errorf("DerivedOrRetired(%s) = true", name)
			}
		}
	})
}
