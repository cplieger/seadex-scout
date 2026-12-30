package wirespec

import (
	"slices"

	"github.com/cplieger/go/httpwire"
	"github.com/cplieger/seadex-scout/internal/store"
)

// The lists that move with what stands in no table of the store: its own
// health, the queue and the running pass, and the states of the upstream gates.
// Every other list a read names is a topic of the store or one person's.
const (
	ListStoreHealth = "store_health"
	ListRunProgress = "run_progress"
	ListGateState   = "gate_state"
)

// The lists that are one person's, since what they have seen counts in them.
const (
	listStart    = "start"
	listLibrary  = "library"
	listActivity = "activity"
)

// madeOf names what each list of one person's is made of.
var madeOf = map[string][]string{
	listStart:    {store.TopicLastSeen, store.TopicSettings, store.TopicRuns},
	listLibrary:  {store.TopicCopy, store.TopicEntry, store.TopicDismissal, store.TopicGrabs, store.TopicSettings, store.TopicLastSeen},
	listActivity: {store.TopicRuns, store.TopicGrabs, store.TopicLastSeen},
}

// ListsOf names the lists that move with part, a topic of the store or one of
// the lists of this package.
func ListsOf(part string) []string {
	out := []string{part}
	for list, parts := range madeOf {
		if slices.Contains(parts, part) {
			out = append(out, list)
		}
	}
	return out
}

// shows names the lists each read shows. A read that names one person's list
// names no other, since httpwire takes all of a read's lists for theirs.
var shows = map[string][]string{
	"bootstrap.get":        {listStart},
	"library.list":         {listLibrary},
	"library.counts":       {listLibrary},
	"activity.list":        {listActivity},
	"entries.get":          {store.TopicCopy, store.TopicEntry, store.TopicDismissal, store.TopicGrabs, store.TopicOverrides},
	"entries.grabs":        {store.TopicCopy, store.TopicGrabs},
	"findings.get":         {store.TopicFinding},
	"feed.get":             {store.TopicFeed, store.TopicSettings},
	"releases.list":        {store.TopicFeed, store.TopicCopy, store.TopicGrabs},
	"health.get":           healthLists,
	"health.component.get": healthLists,
	"tags.all":             {store.TopicEntry, store.TopicSettings},
	"arr_tags.all":         {store.TopicArrTags, store.TopicSettings},
	"settings.get":         {store.TopicSettings},
	"overrides.all":        {store.TopicOverrides},
	"feed_keys.all":        {store.TopicFeedKeys},
}

var healthLists = []string{store.TopicHealth, store.TopicUpstream, store.TopicSettings, ListStoreHealth, ListRunProgress, ListGateState}

// withLists gives each of rows the lists it shows.
func withLists(rows []httpwire.Endpoint) []httpwire.Endpoint {
	for i := range rows {
		if lists := shows[rows[i].Name]; len(lists) > 0 {
			rows[i].Changes, rows[i].Personal = lists, madeOf[lists[0]] != nil
		}
	}
	return rows
}
