// Package activity reads the activity log: the finished runs and the last
// week's grabs, merged newest first.
package activity

import (
	"cmp"
	"errors"
	"fmt"
	"math"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/cplieger/seadex-scout/internal/grablog"
	"github.com/cplieger/seadex-scout/internal/passes"
	"github.com/cplieger/seadex-scout/internal/store"
)

// errBadCursor is ParseCursor's refusal.
var errBadCursor = errors.New("activity: bad cursor")

// Kind is a query's kind filter, as the wire names it.
type Kind string

// The kinds.
const (
	KindPass Kind = "pass"
	KindGrab Kind = "grab"
)

// Query is one page's request. At, when set, is a place a previous page
// answered (Page.Next or Page.Prev): the page is the Limit rows below it,
// or under Backward the Limit rows above it, which is the head page when
// fewer than Limit rows are above it. Limit is required, above 0. Kinds
// empty is every kind. Entry, when set, keeps only the grabs of that AniList
// id. Since, when set, keeps the rows after it and answers Totals.
type Query struct {
	At       *Cursor
	Since    *time.Time
	Kinds    []Kind
	Entry    int
	Limit    int
	Backward bool
}

func (q *Query) wants(k Kind) bool {
	return (len(q.Kinds) == 0 || slices.Contains(q.Kinds, k)) && (k == KindGrab || q.Entry == 0)
}

// Row is one activity row: a finished run or a grab.
type Row struct {
	Run  *passes.Record
	Grab *grablog.Grab
}

// Totals are the Since box's counts.
type Totals struct {
	Grabs         int
	CopiesRemoved int
}

// Page is one page of rows, newest first, read with Total, the rows the
// query matches, and Offset, those above the page's first row. Totals is
// set for a Since query.
type Page struct {
	Totals *Totals
	Rows   []Row
	Offset int
	Total  int
}

// Next is the place of the page's last row while rows follow it, else nil.
func (p *Page) Next() *Cursor {
	if len(p.Rows) == 0 || p.Offset+len(p.Rows) >= p.Total {
		return nil
	}
	return new(p.Rows[len(p.Rows)-1].Place())
}

// Prev is the place of the page's first row while rows are above it, else
// nil.
func (p *Page) Prev() *Cursor {
	if len(p.Rows) == 0 || p.Offset == 0 {
		return nil
	}
	return new(p.Rows[0].Place())
}

// Log reads the activity sources.
type Log struct {
	runs  *passes.Tables
	grabs *grablog.Log
}

// New returns the log over the runs and the grabs.
func New(runs *passes.Tables, grabs *grablog.Log) *Log { return &Log{runs: runs, grabs: grabs} }

// head stands above every row.
var head = Cursor{At: time.UnixMilli(math.MaxInt64 / 2)}

// Read answers q in r, counting Total and Offset over every row the query
// matches.
func (l *Log) Read(r *store.ReadTx, q *Query) (Page, error) {
	at := head
	if q.At != nil {
		at = *q.At
	}
	var since time.Time
	if q.Since != nil {
		since = *q.Since
	}
	n, err := l.runs.Tally(r, since, at.runs())
	if err != nil {
		return Page{}, err
	}
	totals := Totals{CopiesRemoved: n.Removed}
	if !q.wants(KindPass) {
		n = passes.Tally{}
	}
	grabs, err := l.grabs.Read(r)
	if err != nil {
		return Page{}, err
	}
	recent := grabs.Since(since)
	totals.Grabs = len(recent)
	rows := grabRows(recent, q, at, &n)
	if q.wants(KindPass) {
		runs, rerr := l.runRows(r, q, since, at)
		if rerr != nil {
			return Page{}, rerr
		}
		rows = append(rows, runs...)
	}
	if q.Backward && n.Above < q.Limit {
		first := *q
		first.At, first.Backward = nil, false
		return l.Read(r, &first)
	}
	p := pageOf(rows, q, &n)
	if q.Since != nil {
		p.Totals = &totals
	}
	return p, nil
}

// pageOf is q's page of rows, which are all on its side of its place, with n
// counting every row on either side.
func pageOf(rows []Row, q *Query, n *passes.Tally) Page {
	slices.SortFunc(rows, func(a, b Row) int { return b.Place().compare(a.Place()) })
	p := Page{Total: n.Total}
	if q.Backward {
		p.Rows = rows[max(len(rows)-q.Limit, 0):]
		p.Offset = n.Above - len(p.Rows)
	} else {
		p.Rows = rows[:min(len(rows), q.Limit)]
		p.Offset = n.Total - n.Below
	}
	return p
}

// grabRows are those of grabs a page of q at the place at can hold; it
// counts each that q wants into n.
func grabRows(grabs []grablog.Grab, q *Query, at Cursor, n *passes.Tally) []Row {
	var rows []Row
	for i := range grabs {
		g := &grabs[i]
		if !q.wants(KindGrab) || q.Entry != 0 && g.Copy.AniListID != q.Entry {
			continue
		}
		n.Total++
		row := Row{Grab: g}
		c := row.Place().compare(at)
		switch {
		case c > 0:
			n.Above++
		case c < 0:
			n.Below++
		}
		if q.Backward && c > 0 || !q.Backward && c < 0 {
			rows = append(rows, row)
		}
	}
	return rows
}

// runRows are the runs a page of q at the place at can hold.
func (l *Log) runRows(r *store.ReadTx, q *Query, since time.Time, at Cursor) ([]Row, error) {
	read := l.runs.Below
	if q.Backward {
		read = l.runs.Above
	}
	recs, err := read(r, at.runs(), q.Limit)
	if err != nil {
		return nil, err
	}
	rows := make([]Row, 0, len(recs))
	for i := range recs {
		if recs[i].At.After(since) {
			rows = append(rows, Row{Run: &recs[i]})
		}
	}
	return rows, nil
}

// Cursor is a row's place in the log's order: its time, then at one time a
// grab above a run, then the newer run's or the greater grab's id. A run has
// its Run set, a grab its Grab.
type Cursor struct {
	At   time.Time
	Grab string
	Run  uint64
}

// Place is r's place.
func (r *Row) Place() Cursor {
	if r.Run != nil {
		return Cursor{At: r.Run.At, Run: r.Run.ID}
	}
	return Cursor{At: r.Grab.At, Grab: r.Grab.ID}
}

func (c Cursor) compare(d Cursor) int {
	return cmp.Or(cmp.Compare(c.At.UnixMilli(), d.At.UnixMilli()), strings.Compare(c.Grab, d.Grab), cmp.Compare(c.Run, d.Run))
}

// runs is c among the runs alone.
func (c Cursor) runs() passes.Place {
	if c.Run == 0 {
		return passes.Place{At: c.At, ID: math.MaxInt64}
	}
	return passes.Place{At: c.At, ID: c.Run}
}

// String encodes c as "<milliseconds>.run.<id>" or "<milliseconds>.grab.<id>".
func (c Cursor) String() string {
	if c.Run != 0 {
		return fmt.Sprintf("%d.run.%d", c.At.UnixMilli(), c.Run)
	}
	return fmt.Sprintf("%d.grab.%s", c.At.UnixMilli(), c.Grab)
}

// ParseCursor reads a cursor String encoded.
func ParseCursor(s string) (Cursor, error) {
	parts := strings.SplitN(s, ".", 3)
	if len(parts) != 3 {
		return Cursor{}, errBadCursor
	}
	ms, err := strconv.ParseInt(parts[0], 10, 64)
	if err != nil {
		return Cursor{}, errBadCursor
	}
	c := Cursor{At: time.UnixMilli(ms)}
	switch parts[1] {
	case "grab":
		c.Grab = parts[2]
		return c, nil
	case "run":
		if c.Run, err = strconv.ParseUint(parts[2], 10, 64); err == nil && c.Run != 0 {
			return c, nil
		}
	}
	return Cursor{}, errBadCursor
}
