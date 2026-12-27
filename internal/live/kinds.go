package live

import (
	"slices"

	"github.com/cplieger/bolttable"
	"github.com/cplieger/seadex-scout/internal/store"
	"github.com/cplieger/seadex-scout/internal/wire"
)

// byTable is the change kinds each recorded table's subjects speak for, by
// namespace and table name; an empty list is a table no view reads. A
// recorded table missing here fails the kind table test, so a new table
// cannot reach the change feed unseen. Whether a dismissal stands is read
// from its copy, so a copy speaks for it too, and every copy naming a
// release renders its feed.offers row, so that row speaks for copy.
var byTable = map[string][]wire.ChangeKind{
	"view.copies":            {wire.KindCopy, wire.KindDismissal},
	"inputs.catalogue":       {wire.KindEntry},
	"inputs.mapping":         {wire.KindEntry},
	"inputs.library":         {wire.KindEntry},
	"user.dismissals":        {wire.KindDismissal},
	"grabs.log":              {wire.KindGrabs},
	"arr.grab_progress":      {wire.KindGrabs},
	"arr.grab_batches":       {wire.KindGrabBatch},
	"runs.runs":              {wire.KindRuns},
	"runs.runs_latest":       {wire.KindRuns},
	"health.conditions":      {wire.KindHealth},
	"health.problems":        {wire.KindProblems},
	"user.seen":              {wire.KindLastSeen},
	"user.settings":          {wire.KindSettings},
	"view.view_meta":         {wire.KindSettings},
	"user.overrides":         {wire.KindOverrides},
	"user.feed_keys":         {wire.KindFeedKeys},
	"security.log":           {wire.KindSecurityLog},
	"security.log_classes":   {wire.KindSecurityLog},
	"feed.items":             {wire.KindFeed},
	"feed.generations":       {wire.KindFeed},
	"feed.offers":            {wire.KindCopy},
	"inputs.catalogue_meta":  {wire.KindUpstream},
	"inputs.library_meta":    {wire.KindArrTags, wire.KindUpstream},
	"inputs.mapping_meta":    {wire.KindUpstream},
	"telemetry.call_buckets": {wire.KindUpstream},
	"inputs.seadex_tags":     {wire.KindTags},
	"feed.owners":            {},
	"feed.titles":            {},
	"ledger.feed":            {},
	"ledger.alerts":          {},
	"meta.store":             {},
}

// byPrefix is byTable keyed by each recorded table's prefix byte. A silent
// table records no subject, so it speaks for nothing.
var byPrefix = func() map[byte][]wire.ChangeKind {
	out := map[byte][]wire.ChangeKind{}
	for _, t := range store.Tables() {
		if !t.Silent {
			out[t.Prefix] = byTable[t.Namespace.Name+"."+t.Name]
		}
	}
	return out
}()

// kindsOf is the change kinds a recorded subject speaks for, none for a
// subject no view follows. The caller must not modify the result.
func kindsOf(sub bolttable.Subject) []wire.ChangeKind {
	if len(sub) == 0 {
		return nil
	}
	return byPrefix[sub[0]]
}

// kindsOfChange is the sorted, distinct kinds subs speak for.
func kindsOfChange(subs []bolttable.Subject) []wire.ChangeKind {
	var out []wire.ChangeKind
	for _, s := range subs {
		for _, k := range kindsOf(s) {
			if !slices.Contains(out, k) {
				out = append(out, k)
			}
		}
	}
	slices.Sort(out)
	return out
}
