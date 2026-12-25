package app

import (
	"context"
	"errors"
	"reflect"
	"time"

	"github.com/cplieger/bolttable/v2"
	"github.com/cplieger/go/process/job"
	"github.com/cplieger/seadex-scout/internal/indexer"
	"github.com/cplieger/seadex-scout/internal/seadex"
	"github.com/cplieger/seadex-scout/internal/seadexapi"
)

// quickOverlap is how far a quick check looks back behind what is known: the
// clocks of two machines differ, and an entry can be saved while it is read.
const quickOverlap = time.Hour

// quickCheck asks SeaDex only for what changed since the last check, lays it
// over the stored list and compares with the stored library. Entries SeaDex
// deleted stay until the next full check.
func (a *App) quickCheck(ctx context.Context, run *job.Run) error {
	p, err := a.policy(ctx)
	if err != nil {
		return err
	}
	w, err := loadWorld(ctx, a.db, p.conn.ids())
	if err != nil {
		return err
	}
	seen := w.readings[sourceSeaDex]
	if w.readings[comparison].At.IsZero() || seen.At.IsZero() {
		return nil // the first full check is still to come
	}
	run.Phase("seadex")
	at := time.Now().UTC()
	since := seen.At
	if seen.Since.After(since) {
		since = seen.Since
	}
	news, err := a.outside.changed(ctx, since.Add(-quickOverlap))
	if errors.Is(err, errManyChanges) {
		return job.Miss(missMany, err)
	}
	if err != nil {
		return job.Fail(failSeaDex, err)
	}
	seen.Since = at
	w.readings[sourceSeaDex] = seen
	if len(news) > 0 {
		if w.entries, err = lastEntries(ctx, a.db); err != nil {
			return err
		}
	}
	if w.entries, w.fresh = overlay(w.entries, news); !w.fresh {
		return a.db.Update(ctx, func(tx *bolttable.Tx) error { return readings.Put(tx, sourceSeaDex, &seen) })
	}
	delete(w.readings, sourceAniList) // the comparison says it anew
	return a.finish(ctx, run, &p, &w, w.idMap.Index(p.corrections), indexer.QuickPass)
}

// overlay puts news over list, and reports whether that changed anything.
func overlay(list, news []seadex.Entry) (out []seadex.Entry, changed bool) {
	at := make(map[int]int, len(list))
	for i := range list {
		at[list[i].AniListID] = i
	}
	for i := range news {
		switch j, known := at[news[i].AniListID]; {
		case !known:
			list, changed = append(list, news[i]), true
		case !reflect.DeepEqual(list[j], news[i]):
			list[j], changed = news[i], true
		}
	}
	return list, changed
}

// errManyChanges says that SeaDex changed more than one answer holds. The next
// full check reads it all.
var errManyChanges = errors.New("SeaDex changed more than a quick check reads")

// changesOf asks SeaDex for the entries changed since a time. The count comes
// first and is tiny, so that most quick checks load nothing.
func changesOf(c *seadexapi.Client) func(context.Context, time.Time) ([]seadex.Entry, error) {
	return func(ctx context.Context, since time.Time) ([]seadex.Entry, error) {
		n, err := c.CountWindow(ctx, since)
		if err != nil || n == 0 {
			return nil, err
		}
		if n > seadexapi.MaxWindowEntries {
			return nil, errManyChanges
		}
		window, err := c.FetchWindow(ctx, since)
		if err == nil && !window.Whole {
			return nil, errManyChanges
		}
		return window.Entries, err
	}
}
