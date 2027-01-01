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

// listTags is the list of SeaDex's tags with what the filters do to each.
const listTags = "tags"

// bySettings are the lists that move with every save of the settings. Whoever may make
// their reads hears of them by these names, and never of a section they may not read.
var bySettings = []string{store.TopicFeed, listTags, store.TopicArrTags, store.TopicHealth}

// ListsOf names the lists that move with part, a topic of the store or one of
// the lists of this package.
func ListsOf(part string) []string {
	out := []string{part}
	for list, parts := range madeOf {
		if slices.Contains(parts, part) {
			out = append(out, list)
		}
	}
	switch part {
	case store.TopicSettings:
		out = append(out, bySettings...)
	case store.TopicEntry:
		out = append(out, listTags)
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
	"feed.get":             {store.TopicFeed},
	"releases.list":        {store.TopicFeed, store.TopicCopy, store.TopicGrabs},
	"status.get":           statusLists,
	"status.component.get": statusLists,
	"tags.all":             {listTags},
	"arr_tags.all":         {store.TopicArrTags},
	"overrides.all":        {store.TopicOverrides},
	"feed_keys.all":        {store.TopicFeedKeys},
}

var statusLists = []string{store.TopicHealth, store.TopicUpstream, ListStoreHealth, ListRunProgress, ListGateState}

// withLists gives each of rows the lists it shows.
func withLists(rows []httpwire.Endpoint) []httpwire.Endpoint {
	for i := range rows {
		if lists := shows[rows[i].Name]; len(lists) > 0 {
			rows[i].Changes, rows[i].Personal = lists, madeOf[lists[0]] != nil
		}
	}
	return rows
}
