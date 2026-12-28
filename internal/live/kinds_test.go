package live_test

import (
	"slices"
	"testing"

	"github.com/cplieger/seadex-scout/internal/store"
	"github.com/cplieger/seadex-scout/internal/wire"
)

// TestKindsAreTheTopics: a write's topics are sent as kinds, so every topic
// is one, and every other kind has a sender of its own: the security log's
// file, and the parts whose facts live in memory.
func TestKindsAreTheTopics(t *testing.T) {
	want := append(store.Topics(), string(wire.KindSecurityLog), string(wire.KindStoreHealth), string(wire.KindRunProgress), string(wire.KindGateState))
	got := wire.ChangeKind("").Values()
	slices.Sort(want)
	slices.Sort(got)
	if !slices.Equal(got, want) {
		t.Errorf("the kinds are %v, want the topics and those with no write: %v", got, want)
	}
}
