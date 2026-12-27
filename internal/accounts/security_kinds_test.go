package accounts_test

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"

	"github.com/cplieger/seadex-scout/internal/accounts"
	"github.com/cplieger/seadex-scout/internal/wirespec"
)

// TestSecurityKindsAreTheWireEnum: the wire's SecurityLogKind values are the
// kinds a Security save appends, without their app prefix, so a kind added on
// one side is missing from neither the client's union nor its labels.
func TestSecurityKindsAreTheWireEnum(t *testing.T) {
	var doc struct {
		Components struct {
			Schemas map[string]struct {
				Enum []string `json:"enum"`
			} `json:"schemas"`
		} `json:"components"`
	}
	if err := json.Unmarshal(wirespec.ProductDocument(), &doc); err != nil {
		t.Fatal(err)
	}
	schema, ok := doc.Components.Schemas["SecurityLogKind"]
	if !ok {
		t.Fatal("the OpenAPI document has no SecurityLogKind schema")
	}
	var appended []string
	for _, k := range accounts.SecurityKinds() {
		v, ok := strings.CutPrefix(string(k), "seadexscout.")
		if !ok {
			t.Fatalf("kind %q has no seadexscout. prefix", k)
		}
		appended = append(appended, v)
	}
	enum := slices.Sorted(slices.Values(schema.Enum))
	slices.Sort(appended)
	if !slices.Equal(enum, appended) {
		t.Errorf("wire.SecurityLogKind = %v, want the appended kinds %v", enum, appended)
	}
}
