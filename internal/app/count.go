package app

import (
	"context"

	"github.com/cplieger/bolttable/v2"
	"github.com/cplieger/go/process/measure"
)

// counts are the app's own numbers for an alarm program. They hold no title:
// whoever reaches the page can read them.
type counts struct {
	titles, fresh, read *measure.Gauge
}

func newCounts(r *measure.Registry) counts {
	return counts{
		titles: r.Gauge("titles", "Lines of the library list, by how they stand against SeaDex.", measure.Label{Name: "verdict", Values: verdicts}),
		fresh:  r.Gauge("new_titles", "Lines for which SeaDex recommends other releases than before, not yet seen."),
		read: r.Gauge("source_read_timestamp_seconds", "When a source was last read whole.",
			measure.Label{Name: "source", Values: []string{sourceSeaDex, sourceIDMap, string(kindSonarr), string(kindRadarr)}}),
	}
}

// tellState brings problems and numbers in line with the store: after each
// check, at the start, and when the servers change.
func (a *App) tellState(ctx context.Context, servers []LibraryServer) error {
	known, by, unseen, fresh := map[string]Reading{}, map[string]int{}, map[string]bool{}, 0
	err := a.db.View(ctx, func(r *bolttable.ReadTx) error {
		if err := each(r, readings, func(source string, v *Reading) { known[source] = *v }); err != nil {
			return err
		}
		if err := each(r, newPicks, func(id string, _ *newPick) { unseen[id] = true }); err != nil {
			return err
		}
		return each(r, titles, func(id string, t *Title) {
			by[string(t.Verdict)]++
			if unseen[id] {
				fresh++
			}
		})
	})
	if err != nil {
		return err
	}
	a.tellTroubles(known, servers)
	a.counts.fresh.Set(float64(fresh))
	for _, v := range verdicts {
		a.counts.titles.Set(float64(by[v]), v)
	}
	read := map[string]string{sourceSeaDex: sourceSeaDex, sourceIDMap: sourceIDMap}
	for i := range servers {
		read[servers[i].ID] = string(servers[i].Kind)
	}
	for source, name := range read {
		if at := known[source].At; !at.IsZero() {
			a.counts.read.SetTime(at, name)
		}
	}
	return nil
}
