package server

import (
	"context"
	"slices"
	"strings"

	"github.com/cplieger/go/core/errcode"
	"github.com/cplieger/go/httpwire"
	"github.com/cplieger/seadex-scout/internal/copyquery"
	"github.com/cplieger/seadex-scout/internal/grablog"
	"github.com/cplieger/seadex-scout/internal/library"
	"github.com/cplieger/seadex-scout/internal/settings"
	"github.com/cplieger/seadex-scout/internal/store"
	"github.com/cplieger/seadex-scout/internal/triage"
	"github.com/cplieger/seadex-scout/internal/view"
	"github.com/cplieger/seadex-scout/internal/wire"
)

// libraryRead is the Library as one read transaction saw it: every copy as
// the copy rule reads it, beside the stored copy and dismissal it came from.
type libraryRead struct {
	copies     map[view.Key]view.Copy
	dismissals map[view.Key]triage.Dismissal
	rows       []copyquery.Row
	q          copyquery.Query
}

func rowKey(r *copyquery.Row) view.Key { return view.Key{Arr: r.Arr, AniListID: r.ALID} }

// readLibrary reads every copy in r and resolves f and sort against the
// owner's Display setting and mark.
func (rd *Reads) readLibrary(ctx context.Context, r *store.ReadTx, f *wire.LibraryFilters, sort *wire.LibrarySort) (libraryRead, error) {
	out := libraryRead{copies: map[view.Key]view.Copy{}}
	q, err := queryOf(f, sort)
	if err != nil {
		return out, err
	}
	if f.Alt == nil {
		d, derr := settings.Valid(rd.Settings.Display.Get(r.SQL()))
		if derr != nil {
			return out, derr
		}
		q.Alt = d.IncludeAltUpgrades
	}
	mark, err := rd.Triage.Visit(r, visitorOf(ctx))
	if err != nil {
		return out, err
	}
	q.Mark = mark.Seq
	filters, err := settings.Valid(rd.Settings.Filters.Get(r.SQL()))
	if err != nil {
		return out, err
	}
	ignored := filters.IgnoreSet()
	if out.dismissals, err = rd.Triage.Dismissals(r); err != nil {
		return out, err
	}
	var items map[arrItem]*library.Item
	if q.Q != "" {
		if items, err = rd.arrItems(r); err != nil {
			return out, err
		}
	}
	eachErr := rd.View.Each(r, func(k view.Key, c *view.Copy) bool {
		out.copies[k] = *c
		row := rowOf(k, c)
		_, row.Dismissed = out.dismissals[k]
		_, row.Ignored = ignored[k.AniListID]
		if it := items[arrItem{k.Arr, c.Item}]; it != nil {
			row.AltTitles = it.AltTitles
		}
		out.rows = append(out.rows, row)
		return true
	})
	out.q = q
	return out, eachErr
}

type arrItem struct {
	arr string
	id  int
}

// arrItems are the stored items of both arrs.
func (rd *Reads) arrItems(r *store.ReadTx) (map[arrItem]*library.Item, error) {
	out := map[arrItem]*library.Item{}
	for _, arr := range arrs {
		items, err := rd.Inputs.Library(r, string(arr))
		if err != nil {
			return nil, err
		}
		for i := range items {
			out[arrItem{items[i].Arr, items[i].ArrID}] = &items[i]
		}
	}
	return out, nil
}

// rowOf is c as the copy rule reads it. A special is a copy hidden as a
// special, or one judged on season-0 episodes alone.
func rowOf(k view.Key, c *view.Copy) copyquery.Row {
	j := &c.Judged
	row := copyquery.Row{
		Arr: k.Arr, ALID: k.AniListID, Title: c.Title, Shape: string(c.Shape), LastChange: string(c.LastChange),
		StateSeq: c.StateSeq, Baseline: c.Baseline, Groups: j.Holds.Groups,
		Special: c.HiddenReason == string(wire.HiddenSpecialsOff) || seasonZero(&j.Scope),
	}
	if c.Shape != view.ShapeHidden {
		row.Verdict, row.Action = j.Verdict, j.Action
	}
	if j.Monitored != nil {
		row.Monitored = copyquery.TriOf(*j.Monitored)
	}
	row.SizeDelta, row.SizeKnown = sizeChange(j)
	return row
}

func seasonZero(s *view.Scope) bool {
	return len(s.Episodes) > 0 && !slices.ContainsFunc(s.Episodes, func(e view.Episode) bool { return e.Season != 0 })
}

// sizeChange is the headline release's size minus the files it replaces,
// read from the offer the headline links to; unknown while either size is.
func sizeChange(j *view.Judged) (int64, bool) {
	if j.Headline.Link == "" {
		return 0, false
	}
	i := slices.IndexFunc(j.Offers, func(o view.Offer) bool { return o.URL == j.Headline.Link })
	if i < 0 || j.Offers[i].Bytes <= 0 || j.Offers[i].CurrentBytes <= 0 {
		return 0, false
	}
	return j.Offers[i].Bytes - j.Offers[i].CurrentBytes, true
}

// queryOf is f and sort as the copy rule reads them, before the Display
// setting and the mark. need=any stands alone, as do seen=new and
// seen=changed; any other mix is refused bad_query.
func queryOf(f *wire.LibraryFilters, sort *wire.LibrarySort) (copyquery.Query, error) {
	q := copyquery.Query{
		Arr: codes(f.Arr), Verdict: codes(f.Verdict), Action: codes(f.Action),
		Ignored: f.Ignored != nil, Dismissed: f.Dismissed != nil, Hidden: f.Hidden != nil,
	}
	if f.Q != nil {
		q.Q = *f.Q
	}
	if f.Alt != nil {
		q.Alt = *f.Alt == wire.FlagOn
	}
	if f.Special != nil {
		q.Special = copyquery.TriOf(*f.Special == wire.FlagOn)
	}
	if f.Monitored != nil {
		q.Monitored = copyquery.TriOf(*f.Monitored == wire.FlagOn)
	}
	if f.Changes != nil {
		q.Changes, q.HasChanges = wire.ToStore(*f.Changes), true
	}
	if sort != nil {
		col, desc := strings.CutPrefix(string(*sort), "-")
		q.Sort = copyquery.Sort{Column: col, Desc: desc}
	}
	switch {
	case slices.Contains(f.Need, wire.NeedAny) && len(f.Need) > 1:
		return q, badMix("need", "need=any")
	case slices.Contains(f.Need, wire.NeedAny):
		q.Need = copyquery.NeedGroups
	default:
		q.Need = codes(f.Need)
	}
	alone := slices.ContainsFunc(f.Seen, func(s wire.SeenFilter) bool { return s == wire.SeenNew || s == wire.SeenChanged })
	switch {
	case alone && len(f.Seen) > 1:
		return q, badMix("seen", "seen=new and seen=changed")
	case alone:
		q.Seen = string(f.Seen[0])
	case len(f.Seen) > 0:
		q.Seen, q.SeenGroups = copyquery.SeenGroups, codes(f.Seen)
	}
	return q, nil
}

func badMix(param, what string) error {
	return &httpwire.Error{
		Code: wire.CodeBadQuery, Message: what + " is given alone",
		Fields: []errcode.Field{{Path: param, Code: errcode.FieldMalformed}},
	}
}

func codes[T ~string](in []T) []string {
	if len(in) == 0 {
		return nil
	}
	out := make([]string, len(in))
	for i, v := range in {
		out[i] = string(v)
	}
	return out
}

var errLibraryCursor = &httpwire.Error{Code: wire.CodeCursorInvalid, Message: "the cursor names no place in the Library"}

// libraryGet answers GET /api/library: one page of the query's match.
func (rd *Reads) libraryGet(ctx context.Context, c httpwire.Call[none, wire.LibraryQuery, none, none]) (wire.Library, error) {
	var at *copyquery.Row
	place, backward, err := openPlace(rd, &c)
	if err != nil {
		return wire.Library{}, err
	}
	if place != nil {
		row, perr := copyquery.ParsePosition(place)
		if perr != nil {
			return wire.Library{}, errLibraryCursor
		}
		at = &row
	}
	out := wire.Library{List: httpwire.List[wire.LibraryCopy]{Items: []wire.LibraryCopy{}}}
	var page []copyquery.Row
	err = rd.read(ctx, &out.Envelope, func(r *store.ReadTx) (rerr error) {
		page, rerr = rd.libraryPage(ctx, r, &c, at, backward, &out)
		return rerr
	})
	if err != nil || len(page) == 0 {
		return out, err
	}
	if out.Offset+int64(len(page)) < out.Total {
		if out.NextCursor, err = sealPlace(c.SealNext, copyquery.Position(&page[len(page)-1])); err != nil {
			return out, err
		}
	}
	if out.Offset > 0 {
		out.PrevCursor, err = sealPlace(c.SealPrev, copyquery.Position(&page[0]))
	}
	return out, err
}

// libraryPage fills out with the page of the query's match at at, read in r,
// and answers its rows. A backward read short of the limit at the top answers
// the first page, as releases.list does.
func (rd *Reads) libraryPage(ctx context.Context, r *store.ReadTx, c *httpwire.Call[none, wire.LibraryQuery, none, none], at *copyquery.Row, backward bool, out *wire.Library) ([]copyquery.Row, error) {
	lib, err := rd.readLibrary(ctx, r, &c.Query.LibraryFilters, c.Query.Sort)
	if err != nil {
		return nil, err
	}
	page, offset, total := copyquery.Page(lib.rows, &lib.q, at, backward, c.Limit)
	if backward && offset == 0 && len(page) < c.Limit {
		page, offset, total = copyquery.Page(lib.rows, &lib.q, nil, false, c.Limit)
	}
	out.Offset, out.Total = int64(offset), int64(total)
	grabs, err := rd.Grabs.Read(r)
	if err != nil {
		return nil, err
	}
	for i := range page {
		item, err := rd.libraryCopy(r, grabs, &lib, &page[i])
		if err != nil {
			return nil, err
		}
		out.Items = append(out.Items, item)
	}
	return page, nil
}

func (rd *Reads) libraryCopy(r *store.ReadTx, grabs *grablog.Grabs, lib *libraryRead, row *copyquery.Row) (wire.LibraryCopy, error) {
	k := rowKey(row)
	cp := lib.copies[k]
	wc, err := rd.copy(r, grabs, k, &cp)
	return wire.LibraryCopy{Copy: wc, New: copyquery.IsNew(row, lib.q.Mark), Dismissal: lib.dismissal(k)}, err
}

func (lib *libraryRead) dismissal(k view.Key) *wire.CopyDismissal {
	d, ok := lib.dismissals[k]
	if !ok {
		return nil
	}
	return &wire.CopyDismissal{At: d.At, ReleaseKey: d.ReleaseKey, Action: wire.Action(d.Action), HeldGroups: lines(d.Groups)}
}

// libraryCounts answers GET /api/library/counts.
func (rd *Reads) libraryCounts(ctx context.Context, c httpwire.Call[none, wire.LibraryCountsQuery, none, none]) (wire.LibraryCounts, error) {
	var out wire.LibraryCounts
	err := rd.read(ctx, &out.Envelope, func(r *store.ReadTx) error {
		lib, err := rd.readLibrary(ctx, r, &c.Query.LibraryFilters, nil)
		if err != nil {
			return err
		}
		n := copyquery.Count(lib.rows, &lib.q)
		out.Total, out.Matched = wire.Count(n.Total), wire.Count(n.Matched)
		out.Facets = wire.LibraryFacets{
			Need: facet[wire.NeedFilter](n, copyquery.FacetNeed), Verdict: facet[wire.Verdict](n, copyquery.FacetVerdict),
			Action: facet[wire.Action](n, copyquery.FacetAction), Arr: facet[wire.Arr](n, copyquery.FacetArr),
			Seen: facet[wire.SeenFilter](n, copyquery.FacetSeen), Special: facet[wire.Flag](n, copyquery.FacetSpecial),
			Monitored: facet[wire.Flag](n, copyquery.FacetMonitored),
			Ignored:   facet[wire.Only](n, copyquery.FacetIgnored), Dismissed: facet[wire.Only](n, copyquery.FacetDismissed),
			Hidden: facet[wire.Only](n, copyquery.FacetHidden),
		}
		return nil
	})
	return out, err
}

func facet[K ~string](n copyquery.Counts, group string) map[K]wire.Count {
	out := make(map[K]wire.Count, len(n.Facets[group]))
	for v, count := range n.Facets[group] {
		out[K(v)] = wire.Count(count)
	}
	return out
}
