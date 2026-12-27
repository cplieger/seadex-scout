// Package activity reads the activity log: finished runs and problem
// episodes merged newest first in the one change sequence order.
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

	"github.com/cplieger/bolttable"
	"github.com/cplieger/seadex-scout/internal/grablog"
	"github.com/cplieger/seadex-scout/internal/healthstate"
	"github.com/cplieger/seadex-scout/internal/passes"
	"github.com/cplieger/seadex-scout/internal/store"
)

// errBadCursor is ParseCursor's refusal.
var errBadCursor = errors.New("activity: bad cursor")

// Source is a row's source, as the cursor names it.
type Source string

// The sources. Inside one seq a grab sorts above a problem above a run.
const (
	SourceRun     Source = "run"
	SourceProblem Source = "problem"
	SourceGrab    Source = "grab"
)

// Kind is a query's kind filter, as the wire names it.
type Kind string

// The kinds.
const (
	KindPass    Kind = "pass"
	KindProblem Kind = "problem"
	KindGrab    Kind = "grab"
)

// Query is one page's request. At, when set, is a place a previous page
// answered (Page.Next or Page.Prev): the page is the Limit rows below it,
// or under Backward the Limit rows above it, which is the head page when
// fewer than Limit rows are above it. Limit is required, above 0. Kinds
// empty is every kind. Entry, when set, keeps only the grab records of that AniList
// id. SinceMark keeps the rows above Mark and answers Totals. A first
// read's baseline grab record is a row only under Entry without SinceMark.
type Query struct {
	At        *Cursor
	Kinds     []Kind
	Entry     int
	Limit     int
	Mark      uint64
	Backward  bool
	SinceMark bool
}

// Row is one activity row: Run, Problem or Grab, by Source. A grab-source
// row with Backfill set stands for an arr's first read, at its Seq and with
// its TopID as ID, in the place of the baseline records it created.
type Row struct {
	Run      *passes.Record
	Grab     *grablog.Record
	Backfill *Backfill
	Problem  *healthstate.Episode
	Source   Source
	Seq      uint64
	ID       uint64
}

// Backfill is an arr's first-read summary: Count baseline records written
// At, at Seq, TopID the highest of their ids and Oldest the earliest
// grabbed_at among them.
type Backfill struct {
	At     time.Time
	Oldest time.Time
	Arr    string
	Seq    uint64
	TopID  uint64
	Count  int
}

// Backfills reads every arr's first-read summary.
type Backfills func(r *bolttable.ReadTx) ([]Backfill, error)

// Totals are the Since box's counts above the mark.
type Totals struct {
	Grabs         int
	ProblemsOpen  int
	ProblemsEnded int
	CopiesRemoved int
}

// Page is one page of rows, newest first, read with Total, the rows the
// query matches, and Offset, those above the page's first row. Totals is
// set for a SinceMark query.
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
	return p.Rows[len(p.Rows)-1].place()
}

// Prev is the place of the page's first row while rows are above it, else
// nil.
func (p *Page) Prev() *Cursor {
	if len(p.Rows) == 0 || p.Offset == 0 {
		return nil
	}
	return p.Rows[0].place()
}

func (r *Row) place() *Cursor { return &Cursor{Seq: r.Seq, Source: r.Source, ID: r.ID} }

// Log reads the activity sources.
type Log struct {
	runs      *passes.Tables
	problems  *healthstate.Tables
	grabs     *grablog.Tables
	backfills Backfills
}

// New returns the log over the runs, problem and grab tables and the arrs'
// first-read summaries backfills reads.
func New(runs *passes.Tables, problems *healthstate.Tables, grabs *grablog.Tables, backfills Backfills) *Log {
	return &Log{runs: runs, problems: problems, grabs: grabs, backfills: backfills}
}

// Read answers q in r, counting Total and Offset over every row the query
// matches in r, so a page holds its place while rows commit; a row
// restamped with a newer seq moves above it.
func (l *Log) Read(r *bolttable.ReadTx, q *Query) (Page, error) {
	want := sourcesOf(q)
	pg := newPager(q)
	var after uint64
	if q.SinceMark {
		after = q.Mark
	}
	if err := l.scan(r, want, after, grabFilter(q), pg.add); err != nil {
		return Page{}, err
	}
	if want[SourceGrab] && q.Entry == 0 && !q.SinceMark {
		if err := l.fold(r, pg.add); err != nil {
			return Page{}, err
		}
	}
	if q.Backward && pg.near < q.Limit {
		head := *q
		head.At, head.Backward = nil, false
		return l.Read(r, &head)
	}
	p := pg.page()
	if q.SinceMark {
		t, err := l.totals(r, q.Mark)
		if err != nil {
			return Page{}, err
		}
		p.Totals = &t
	}
	return p, nil
}

// scan hands add every row of each wanted source above after.
func (l *Log) scan(r *bolttable.ReadTx, want map[Source]bool, after uint64, keep func(*grablog.Record) bool, add func(Row)) error {
	rg := store.SeqRange(store.SeqPos{Seq: math.MaxUint64, ID: math.MaxUint64}, after)
	if want[SourceRun] {
		err := l.runs.BySeq(r, &rg, func(rec *passes.Record) (bool, error) {
			add(Row{Run: rec, Source: SourceRun, Seq: rec.Seq, ID: rec.ID})
			return true, nil
		})
		if err != nil {
			return err
		}
	}
	if want[SourceProblem] {
		err := l.problems.BySeq(r, &rg, func(e *healthstate.Episode) (bool, error) {
			add(Row{Problem: e, Source: SourceProblem, Seq: e.Seq, ID: e.ID})
			return true, nil
		})
		if err != nil {
			return err
		}
	}
	if !want[SourceGrab] {
		return nil
	}
	return l.grabs.BySeq(r, &rg, func(rec *grablog.Record) (bool, error) {
		if keep(rec) {
			add(Row{Grab: rec, Source: SourceGrab, Seq: rec.Seq, ID: rec.ID})
		}
		return true, nil
	})
}

// fold hands add each first read with a baseline record as one grab row at
// its seq and top id. The baseline records themselves are left out by
// grabFilter.
func (l *Log) fold(r *bolttable.ReadTx, add func(Row)) error {
	bs, err := l.backfills(r)
	if err != nil {
		return err
	}
	for i := range bs {
		if b := &bs[i]; b.Count > 0 {
			add(Row{Backfill: b, Source: SourceGrab, Seq: b.Seq, ID: b.TopID})
		}
	}
	return nil
}

// pager keeps one page of the rows handed to it in any order and counts
// them. near counts the rows on the page's side of the query's place: below
// it, or above it under Backward.
type pager struct {
	at       *position
	kept     []Row
	limit    int
	total    int
	near     int
	backward bool
}

func newPager(q *Query) *pager {
	pg := &pager{limit: q.Limit, backward: q.Backward}
	if q.At != nil {
		at := position{seq: q.At.Seq, rank: rank[q.At.Source], id: q.At.ID}
		pg.at = &at
	}
	return pg
}

func (pg *pager) add(row Row) {
	pg.total++
	if pg.at != nil {
		c := order(&row).compare(*pg.at)
		if (pg.backward && c <= 0) || (!pg.backward && c >= 0) {
			return
		}
	}
	pg.near++
	if pg.kept = append(pg.kept, row); len(pg.kept) >= 2*pg.limit {
		pg.trim()
	}
}

// trim sorts the kept rows newest first and keeps the page's: the newest
// Limit below the place, or the oldest Limit above it.
func (pg *pager) trim() {
	slices.SortFunc(pg.kept, func(a, b Row) int { return order(&b).compare(order(&a)) })
	if len(pg.kept) <= pg.limit {
		return
	}
	if pg.backward {
		pg.kept = slices.Delete(pg.kept, 0, len(pg.kept)-pg.limit)
	} else {
		pg.kept = slices.Delete(pg.kept, pg.limit, len(pg.kept))
	}
}

func (pg *pager) page() Page {
	pg.trim()
	p := Page{Rows: pg.kept, Total: pg.total}
	if pg.backward {
		p.Offset = pg.near - len(pg.kept)
	} else {
		p.Offset = pg.total - pg.near
	}
	return p
}

// grabFilter is q's test of a grab record: its entry's, when q names one,
// and no baseline record except under Entry without SinceMark.
func grabFilter(q *Query) func(*grablog.Record) bool {
	baseline := q.Entry != 0 && !q.SinceMark
	return func(rec *grablog.Record) bool {
		if q.Entry != 0 && rec.Copy.AniListID != q.Entry {
			return false
		}
		return baseline || !rec.Baseline
	}
}

// totals counts every row above mark, whatever the page holds.
func (l *Log) totals(r *bolttable.ReadTx, mark uint64) (Totals, error) {
	var t Totals
	all := store.SeqRange(store.SeqPos{Seq: math.MaxUint64, ID: math.MaxUint64}, mark)
	err := l.runs.BySeq(r, &all, func(rec *passes.Record) (bool, error) {
		t.CopiesRemoved += rec.Counts.Removed
		return true, nil
	})
	if err != nil {
		return Totals{}, err
	}
	err = l.problems.BySeq(r, &all, func(e *healthstate.Episode) (bool, error) {
		if e.Ended.IsZero() {
			t.ProblemsOpen++
		} else {
			t.ProblemsEnded++
		}
		return true, nil
	})
	if err != nil {
		return Totals{}, err
	}
	err = l.grabs.BySeq(r, &all, func(rec *grablog.Record) (bool, error) {
		if !rec.Baseline {
			t.Grabs++
		}
		return true, nil
	})
	return t, err
}

// rank orders the sources inside one seq: a grab above a problem above a run.
var rank = map[Source]int{SourceRun: 1, SourceProblem: 2, SourceGrab: 3}

// position is a row's place in the log's order, (seq, source rank, id).
type position struct {
	seq  uint64
	rank int
	id   uint64
}

func order(r *Row) position { return position{seq: r.Seq, rank: rank[r.Source], id: r.ID} }

func (a position) compare(b position) int {
	if c := cmp.Compare(a.seq, b.seq); c != 0 {
		return c
	}
	if c := cmp.Compare(a.rank, b.rank); c != 0 {
		return c
	}
	return cmp.Compare(a.id, b.id)
}

// Cursor is a row's place in the log's order, as Page.Next and Page.Prev
// name it.
type Cursor struct {
	Source Source
	Seq    uint64
	ID     uint64
}

// String encodes c as "<seq>.<source>.<id>", both numbers decimal.
func (c Cursor) String() string { return fmt.Sprintf("%d.%s.%d", c.Seq, c.Source, c.ID) }

// ParseCursor reads a cursor String encoded.
func ParseCursor(s string) (Cursor, error) {
	parts := strings.Split(s, ".")
	if len(parts) != 3 {
		return Cursor{}, errBadCursor
	}
	seq, serr := strconv.ParseUint(parts[0], 10, 64)
	id, ierr := strconv.ParseUint(parts[2], 10, 64)
	if serr != nil || ierr != nil {
		return Cursor{}, errBadCursor
	}
	return Cursor{Source: Source(parts[1]), Seq: seq, ID: id}, nil
}

// sourcesOf is the sources q keeps: its kinds' (every one when it names
// none), and only grabs under Entry.
func sourcesOf(q *Query) map[Source]bool {
	out := map[Source]bool{}
	for _, k := range q.Kinds {
		switch k {
		case KindPass:
			out[SourceRun] = true
		case KindProblem:
			out[SourceProblem] = true
		case KindGrab:
			out[SourceGrab] = true
		}
	}
	if len(q.Kinds) == 0 {
		out = map[Source]bool{SourceRun: true, SourceProblem: true, SourceGrab: true}
	}
	if q.Entry != 0 {
		out = map[Source]bool{SourceGrab: out[SourceGrab]}
	}
	return out
}
