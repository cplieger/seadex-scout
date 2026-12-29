package server

import (
	"context"
	"slices"
	"strings"

	"github.com/cplieger/go/httpwire"
	"github.com/cplieger/seadex-scout/internal/grablog"
	"github.com/cplieger/seadex-scout/internal/indexer"
	"github.com/cplieger/seadex-scout/internal/store"
	"github.com/cplieger/seadex-scout/internal/view"
	"github.com/cplieger/seadex-scout/internal/wire"
)

// releaseFilter is GET /api/releases's filters. An item matches when its
// own filters hold and, with a line filter set, one of its copy lines
// meets every line filter.
type releaseFilter struct {
	status  map[wire.ReleaseStatus]bool
	text    string
	tracker wire.TrackerFilter
	seadex  wire.SeaDexFilter
	arr     wire.Arr
	library wire.LibraryFilter
}

func releaseFilterOf(q *wire.ReleasesQuery) releaseFilter {
	var f releaseFilter
	if q.Q != nil {
		f.text = strings.ToLower(string(*q.Q))
	}
	if q.Tracker != nil {
		f.tracker = *q.Tracker
	}
	if q.SeaDex != nil {
		f.seadex = *q.SeaDex
	}
	if q.Arr != nil {
		f.arr = *q.Arr
	}
	if q.Library != nil {
		f.library = *q.Library
	}
	if len(q.Status) > 0 {
		f.status = map[wire.ReleaseStatus]bool{}
		for _, s := range q.Status {
			f.status[s] = true
		}
	}
	return f
}

func (f *releaseFilter) item(it *wire.ReleaseItem) bool {
	return (f.text == "" || strings.Contains(strings.ToLower(it.Title), f.text)) &&
		(f.tracker == "" || it.Tracker == string(f.tracker)) &&
		(f.seadex == "" || it.Seadex == string(f.seadex))
}

func (f *releaseFilter) lines(copies []wire.ReleaseCopy, grabs *grablog.Grabs) bool {
	if f.arr == "" && f.library == "" && f.status == nil {
		return true
	}
	return slices.ContainsFunc(copies, func(c wire.ReleaseCopy) bool { return f.line(&c, !grabs.Heard(string(c.Arr))) })
}

func (f *releaseFilter) line(c *wire.ReleaseCopy, unreadable bool) bool {
	if f.arr != "" && c.Arr != f.arr {
		return false
	}
	switch f.library {
	case "in":
		if c.ID == "" {
			return false
		}
	case "out":
		if c.ID != "" {
			return false
		}
	case "unmonitored":
		if c.Monitored == nil || *c.Monitored {
			return false
		}
	}
	return f.status == nil || f.status[lineStatus(c, unreadable)]
}

// lineStatus is a copy line's status filter name: its current grab's
// state, else unknown while its arr's history cannot be read,
// else not_grabbed.
func lineStatus(c *wire.ReleaseCopy, unreadable bool) wire.ReleaseStatus {
	switch {
	case c.Grab != nil:
		return wire.ReleaseStatus(c.Grab.State)
	case unreadable:
		return wire.ReleaseUnknown
	}
	return wire.ReleaseNotGrabbed
}

func (rd *Reads) releases(ctx context.Context, c httpwire.Call[none, wire.ReleasesQuery, none, none]) (wire.Releases, error) {
	f := releaseFilterOf(&c.Query)
	place, err := rd.placeOf(c.Position)
	if err != nil {
		return wire.Releases{}, err
	}
	page := indexer.ReleaseQuery{Now: rd.now(), Limit: c.Limit}
	if c.Backward {
		page.After = place
	} else {
		page.Before = place
	}
	out := wire.Releases{List: httpwire.List[wire.ReleaseItem]{Items: []wire.ReleaseItem{}}}
	var p indexer.ReleasePage[wire.ReleaseItem]
	err = rd.read(ctx, &out.Envelope, func(r *store.ReadTx) error {
		var rerr error
		p, rerr = rd.releasesIn(r, &page, &f)
		out.Items = append(out.Items, p.Rows...)
		out.Total, out.Offset = int64(p.Total), int64(p.Offset)
		return rerr
	})
	if err != nil {
		return out, err
	}
	if p.Offset+len(p.Rows) < p.Total {
		if out.NextCursor, err = rd.sealPlace(c.SealNext, p.Older); err != nil {
			return out, err
		}
	}
	if p.Offset > 0 {
		out.PrevCursor, err = rd.sealPlace(c.SealPrev, p.Newer)
	}
	return out, err
}

// releasesIn is q's page in r. A page above a place with fewer than Limit
// matches above it is the first page, as a prev_cursor answers.
func (rd *Reads) releasesIn(r *store.ReadTx, q *indexer.ReleaseQuery, f *releaseFilter) (indexer.ReleasePage[wire.ReleaseItem], error) {
	grabs, err := rd.Grabs.Read(r)
	if err != nil {
		return indexer.ReleasePage[wire.ReleaseItem]{}, err
	}
	page := func(q *indexer.ReleaseQuery) (indexer.ReleasePage[wire.ReleaseItem], error) {
		return indexer.Releases(r, q, func(rel *indexer.Release) (wire.ReleaseItem, bool, error) {
			it := projectRelease(rel)
			if !f.item(&it) {
				return it, false, nil
			}
			cerr := rd.releaseCopies(r, grabs, rel, &it)
			return it, cerr == nil && f.lines(it.Copies, grabs), cerr
		})
	}
	p, err := page(q)
	if err != nil || q.After == nil || len(p.Rows) >= q.Limit {
		return p, err
	}
	head := *q
	head.After = nil
	return page(&head)
}

func projectRelease(rel *indexer.Release) wire.ReleaseItem {
	it := wire.ReleaseItem{
		FirstSeen: rel.FirstSeen, Key: rel.Key, Title: text(rel.Title), Tracker: rel.Tracker(),
		Seadex: "alt", Bytes: wire.ByteSize(rel.Size), ALID: wire.ALID(rel.AniListID), Copies: []wire.ReleaseCopy{},
	}
	if rel.Best {
		it.Seadex = "best"
	}
	return it
}

// releaseCopies adds a line to it for each arr the release is for: the
// entry's copy there when the library holds one, and that arr's current
// grab of the item.
func (rd *Reads) releaseCopies(r *store.ReadTx, grabs *grablog.Grabs, rel *indexer.Release, it *wire.ReleaseItem) error {
	for _, arr := range arrs {
		if (arr == wire.ArrRadarr && !rel.Radarr) || (arr == wire.ArrSonarr && !rel.Sonarr) {
			continue
		}
		line, err := rd.releaseLine(r, grabs, rel, arr)
		if err != nil {
			return err
		}
		it.Copies = append(it.Copies, line)
	}
	return nil
}

// releaseLine is rel's line for arr: the entry's copy there, when the
// library holds one, and arr's current grab of the item.
func (rd *Reads) releaseLine(r *store.ReadTx, grabs *grablog.Grabs, rel *indexer.Release, arr wire.Arr) (wire.ReleaseCopy, error) {
	line := wire.ReleaseCopy{Arr: arr}
	k := view.Key{Arr: string(arr), AniListID: rel.AniListID}
	cp, found, err := rd.View.Get(r, k)
	if err != nil {
		return line, err
	}
	if found {
		line.ID, line.Title, line.Monitored = copyID(k), text(cp.Title), cp.Judged.Monitored
	}
	if g, found := grabs.ForItem(rel.Key, string(arr)); found {
		line.Grab = new(projectGrab(rd.redactor(), &g))
	}
	return line, nil
}
