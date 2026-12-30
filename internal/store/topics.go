package store

// The topics a write names with Tx.Changed, each a part of the app's data
// some page shows. The change feed sends them under these names.
const (
	TopicCopy      = "copy"
	TopicEntry     = "entry"
	TopicDismissal = "dismissal"
	TopicGrabs     = "grabs"
	TopicGrabBatch = "grab_batch"
	TopicRuns      = "runs"
	TopicHealth    = "health"
	TopicLastSeen  = "last_seen"
	TopicSettings  = "settings"
	TopicOverrides = "overrides"
	TopicFeedKeys  = "feed_keys"
	TopicFeed      = "feed"
	TopicUpstream  = "upstream"
	TopicArrTags   = "arr_tags"
	TopicFinding   = "finding"
)

// Topics lists every topic.
func Topics() []string {
	return []string{
		TopicCopy, TopicEntry, TopicDismissal, TopicGrabs, TopicGrabBatch, TopicRuns, TopicHealth, TopicLastSeen,
		TopicSettings, TopicOverrides, TopicFeedKeys, TopicFeed, TopicUpstream, TopicArrTags, TopicFinding,
	}
}
