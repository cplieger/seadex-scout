package wirespec

import "github.com/cplieger/go/httpwire"

// areas describes each first segment of the product rows' names, one entry
// per area a row uses: httpwire's Derive refuses a missing or an unused one.
func areas() []httpwire.Area {
	return []httpwire.Area{
		{Name: "bootstrap", Description: "What every web UI page reads first: the owner's display settings, last-visit mark, the scan deadline and the public origin."},
		{Name: "library", Description: "The copies seadex-scout judged against SeaDex, filtered and paged, their counts, and the same query exported as one file."},
		{Name: "entries", Description: "One AniList entry with its copies, their whole history of grabs, a re-check of that entry, a read-only check of its copies against their arrs, and leaving the entry out of the Library and the alerts."},
		{Name: "copies", Description: "Dismissing a copy's finding until SeaDex changes it, one copy or many, and showing a dismissed copy again."},
		{Name: "findings", Description: "One finding an alert told of, by the id the alert carries."},
		{Name: "activity", Description: "The activity log: passes and the grabs of the last week, newest first, one page at a time."},
		{Name: "feed", Description: "The Torznab feed's current snapshot."},
		{Name: "releases", Description: "The releases the feed served, with each one's grab state, newest first, one page at a time."},
		{Name: "health", Description: "Each health component's state, the notices that stand, and the pass queue."},
		{Name: "tags", Description: "Every SeaDex tag with its torrent count and state."},
		{Name: "arr_tags", Description: "The tag labels the arrs' last walks returned."},
		{Name: "settings", Description: "Reading and saving the settings parts."},
		{Name: "connections", Description: "Testing the connection to Sonarr or Radarr."},
		{Name: "log_level", Description: "The log level until the next restart."},
		{Name: "feed_keys", Description: "The keys the arrs read the Torznab feed with: listing, creating, renaming and deleting them. A feed key is not an API key."},
		{Name: "events", Description: "The live stream of change events that tell the web UI which views to read again."},
		{Name: "passes", Description: "Starting and cancelling a check pass."},
		{Name: "last_seen", Description: "The last-visit mark the library's new and changed filters count from, and undoing the last Mark all seen."},
		{Name: "display", Description: "Saving the owner's display settings."},
		{Name: "store", Description: "A read-only check of the store, and a backup download, which needs a recent sign-in."},
		{Name: "overrides", Description: "The mapping overrides: listing, previewing, saving and removing one, and exporting or importing them as overrides.json."},
	}
}
