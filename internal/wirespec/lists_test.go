package wirespec_test

import (
	"net/http"
	"slices"
	"testing"

	"github.com/cplieger/go/httpwire"
	"github.com/cplieger/seadex-scout/internal/store"
	"github.com/cplieger/seadex-scout/internal/wirespec"
)

// Every JSON read of the app says which lists it shows, and each list it names
// moves with something that is told: a topic of the store, or what the app
// tells of by hand.
func TestReadsNameListsThatMove(t *testing.T) {
	moves := map[string]bool{}
	for _, part := range append(store.Topics(), wirespec.ListStoreHealth, wirespec.ListRunProgress, wirespec.ListGateState) {
		for _, list := range wirespec.ListsOf(part) {
			moves[list] = true
		}
	}
	for _, ep := range own(t) {
		if ep.Method != http.MethodGet || ep.Kind != httpwire.JSON || ep.Name == "lists.now" {
			continue
		}
		if len(ep.Changes) == 0 {
			t.Errorf("%s names no list it shows", ep.Name)
		}
		if i := slices.IndexFunc(ep.Changes, func(l string) bool { return !moves[l] }); i >= 0 {
			t.Errorf("%s shows the list %s, which nothing moves", ep.Name, ep.Changes[i])
		}
	}
}
