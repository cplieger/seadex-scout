package settings

import "slices"

// Follows is what a save brings about, worked out from the section as it is now and the
// fields that are new.
type Follows struct {
	// Off is the arr that was turned off, and Moved the one that has another address now.
	Off, Moved string
	// Trackers are those without an address now, and NoFeed says that it was the last.
	Trackers []string
	NoFeed   bool
	// Rejudge says that the copies are judged anew.
	Rejudge bool
	// Cadence says that quick checks come at other times now.
	Cadence bool
	// ArrTags says that other titles of the arrs count now, which only a full check reads.
	ArrTags bool
}

// Follows is what a save of arr's section brings about.
func (a *ArrConnection) Follows(arr string, changed []string) (f Follows) {
	if slices.Contains(changed, "enabled") {
		f.Rejudge = true // its library counts from now on, or no more
		if !a.Enabled {
			f.Off = arr
		}
	}
	if slices.Contains(changed, "url") {
		f.Moved = arr
	}
	return f
}

// Follows is what a save of the indexer's section brings about.
func (ix *Indexer) Follows(changed []string) (f Follows) {
	if slices.Contains(changed, "ab_torznab_url") && ix.ABTorznabURL == "" {
		f.Trackers = append(f.Trackers, "ab")
	}
	if slices.Contains(changed, "nyaa_torznab_url") && ix.NyaaTorznabURL == "" {
		f.Trackers = append(f.Trackers, "nyaa")
	}
	f.NoFeed = len(f.Trackers) > 0 && !ix.Configured()
	return f
}

// Follows is what a save of the checks brings about.
func (c *Checks) Follows(changed []string) Follows {
	return Follows{Cadence: slices.Contains(changed, "trigger_only") || !c.TriggerOnly && slices.Contains(changed, "quick_interval_minutes")}
}

// Follows is what a save of the filters brings about.
func (*Filters) Follows(changed []string) Follows {
	return Follows{
		Rejudge: len(changed) > 0,
		ArrTags: slices.Contains(changed, "arr_tags_include") || slices.Contains(changed, "arr_tags_exclude"),
	}
}
