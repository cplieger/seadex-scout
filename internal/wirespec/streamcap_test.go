package wirespec_test

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"

	"github.com/cplieger/go/httpwire"
	"github.com/cplieger/seadex-scout/internal/wire"
	"github.com/cplieger/seadex-scout/internal/wirespec"
)

// The guard lists held_limit by Access, so the Stream rows, whose open
// streams it caps, must be exactly the rows of a passive Access.
func TestStreamRowsArePassive(t *testing.T) {
	for _, ep := range own(t) {
		if stream := ep.Kind == httpwire.Stream; stream != ep.Access.Passive {
			t.Errorf("%s: Stream %v but passive %v", ep.Name, stream, ep.Access.Passive)
		}
	}
}

func TestOnlyTheStreamAnswersHeldLimit(t *testing.T) {
	for _, ep := range derived(t).Endpoints {
		if has, want := slices.Contains(ep.Errors, wire.CodeHeldLimit), ep.Name == "events.stream"; has != want {
			t.Errorf("%s's union lists held_limit %v, want %v", ep.Name, has, want)
		}
	}
	var doc struct {
		Paths map[string]map[string]struct {
			Responses map[string]struct {
				Codes json.RawMessage `json:"x-error-codes"`
			} `json:"responses"`
		} `json:"paths"`
	}
	if err := json.Unmarshal(wirespec.ProductDocument(), &doc); err != nil {
		t.Fatal(err)
	}
	for path, ops := range doc.Paths {
		for method, op := range ops {
			has := strings.Contains(string(op.Responses["429"].Codes), `"`+string(wire.CodeHeldLimit)+`"`)
			if want := path == wirespec.Prefix+"/events" && method == "get"; has != want {
				t.Errorf("the document's %s %s lists held_limit at 429 %v, want %v", method, path, has, want)
			}
		}
	}
}
