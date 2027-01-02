package wirespec_test

import (
	"net/http"
	"slices"
	"strings"
	"testing"

	"github.com/cplieger/access"
	"github.com/cplieger/go/httpwire"
	"github.com/cplieger/seadex-scout/internal/store"
	"github.com/cplieger/seadex-scout/internal/wirespec"
)

// Every JSON read of the app says which lists it shows, and each list it names
// moves with something that is told: a topic of the store, or what the app
// tells of by hand.
func TestReadsNameListsThatMove(t *testing.T) {
	moves := map[string]bool{}
	for _, part := range []string{
		store.TopicCopy, store.TopicEntry, store.TopicDismissal, store.TopicGrabs, store.TopicRuns, store.TopicHealth, store.TopicLastSeen,
		store.TopicSettings, store.TopicOverrides, store.TopicFeedKeys, store.TopicFeed, store.TopicUpstream, store.TopicArrTags, store.TopicFinding,
		wirespec.ListStoreHealth, wirespec.ListRunProgress, wirespec.ListGateState,
	} {
		for _, list := range wirespec.ListsOf(part) {
			moves[list] = true
		}
	}
	for _, ep := range own(t) {
		if ep.Method != http.MethodGet || ep.Kind != httpwire.JSON || ep.Name == "lists.now" || ep.Name == "status.codes.all" {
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

// Each section of the settings is a list of its own, which whoever may read it hears of.
// Whoever may only look hears of what the settings change by the lists of those reads,
// and of no section but that of the backups, which they may read.
func TestAViewerHearsOfNoOtherSection(t *testing.T) {
	sections := map[string]bool{store.TopicSettings: true}
	for _, ep := range derived(t).Endpoints {
		if section, is := strings.CutPrefix(ep.Name, "settings."); is && strings.HasSuffix(section, ".get") {
			list := store.SectionTopic(strings.TrimSuffix(section, ".get"))
			if sections[list] = true; !slices.Equal(ep.Changes, []string{list}) {
				t.Errorf("%s shows the lists %v, want %s alone", ep.Name, ep.Changes, list)
			}
		}
	}
	if len(sections) != 10 {
		t.Fatalf("the settings have the lists %v, want one for each of 9 sections and one for all", sections)
	}
	for _, ep := range derived(t).Endpoints {
		if ep.Name == "settings.backups.get" {
			if ep.Access.Scope != access.RightView {
				t.Errorf("%s needs %s, want view", ep.Name, ep.Access.Scope)
			}
			continue
		}
		if ep.Access.Scope == access.RightView && slices.ContainsFunc(ep.Changes, func(l string) bool { return sections[l] }) {
			t.Errorf("%s needs only view and tells of %v", ep.Name, ep.Changes)
		}
	}
	for _, list := range []string{"library", "start", "feed", "tags", "arr_tags", "health", store.TopicSettings} {
		if !slices.Contains(wirespec.ListsOf(store.TopicSettings), list) {
			t.Errorf("a save of the settings does not move %s", list)
		}
	}
}
