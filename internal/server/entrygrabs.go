package server

import (
	"context"
	"log/slog"
	"sync"

	"github.com/cplieger/go/httpwire"
	"github.com/cplieger/seadex-scout/internal/grablog"
	"github.com/cplieger/seadex-scout/internal/store"
	"github.com/cplieger/seadex-scout/internal/view"
	"github.com/cplieger/seadex-scout/internal/wire"
)

// entryGrabs is entries.grabs: each call asks the arrs of the entry's copies.
func (rd *Reads) entryGrabs(ctx context.Context, c httpwire.Call[wire.EntryParams, none, none, none]) (wire.EntryGrabs, error) {
	e, err := rd.entry(ctx, c)
	if err != nil {
		return wire.EntryGrabs{}, err
	}
	whole := rd.histories(ctx, e.Copies)
	if ctx.Err() != nil {
		return wire.EntryGrabs{}, ctx.Err()
	}
	out := wire.EntryGrabs{ALID: e.ALID, Grabs: []wire.CopyHistory{}}
	err = rd.read(ctx, &out.Envelope, func(r *store.ReadTx) error {
		grabs, rerr := rd.Grabs.ReadWith(r, whole)
		if rerr != nil {
			return rerr
		}
		for i := range e.Copies {
			cp := &e.Copies[i]
			_, answered := whole[string(cp.Arr)]
			// A copy of no arr item has no history to miss.
			h := wire.CopyHistory{
				Arr: cp.Arr, HistoryUnavailable: cp.Item > 0 && !answered,
				Records: rd.records(grabs.OfCopy(view.Key{Arr: string(cp.Arr), AniListID: int(e.ALID)})),
			}
			if len(h.Records) > 0 || h.HistoryUnavailable {
				out.Grabs = append(out.Grabs, h)
			}
		}
		return nil
	})
	return out, err
}

// histories asks the arrs of copies at once for the history of their items. An
// arr that does not answer has none.
func (rd *Reads) histories(ctx context.Context, copies []wire.Copy) map[string]grablog.ItemHistory {
	out := map[string]grablog.ItemHistory{}
	if rd.History == nil {
		return out
	}
	var mu sync.Mutex
	var wg sync.WaitGroup
	for i := range copies {
		arr, item := string(copies[i].Arr), int(copies[i].Item)
		if item < 1 {
			continue
		}
		wg.Go(func() {
			ds, err := rd.History(ctx, arr, item)
			if err != nil {
				if ctx.Err() == nil {
					slog.Warn("an arr's history of an entry could not be read", "al_id", int64(copies[i].ALID), "arr", arr, "error", err)
				}
				return
			}
			mu.Lock()
			defer mu.Unlock()
			out[arr] = grablog.ItemHistory{Item: item, Downloads: ds}
		})
	}
	wg.Wait()
	return out
}

func (rd *Reads) records(grabs []grablog.Grab) []wire.GrabRecord {
	red := rd.redactor()
	out := make([]wire.GrabRecord, len(grabs))
	for i := range grabs {
		out[i] = projectGrab(red, &grabs[i])
	}
	return out
}
