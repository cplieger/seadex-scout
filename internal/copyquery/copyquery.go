// Package copyquery is the Library's copy rule as pure functions
// over values: which copies a query keeps, their order, a keyset page of them
// and the rail's facet counts. library.get and library.counts both call it
// over the rows of one read transaction.
package copyquery

import (
	"cmp"
	"encoding/binary"
	"errors"
	"slices"
	"sort"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/cplieger/go/httpwire"
	"github.com/cplieger/go/textfold"
	"golang.org/x/text/collate"
	"golang.org/x/text/language"
)

// shapeHidden is the shape of a hidden copy, as the view stores it.
const shapeHidden = "hidden"

// Need groups, in the rail's order.
const (
	needUpgrade  = "upgrade"
	needManual   = "manual"
	needMaybe    = "maybe"
	needWithheld = "withheld"
)

// The verdict, action and column codes the rule branches on.
const (
	verdictHaveAlt      = "have_alt"
	verdictUnattributed = "unattributed"
	verdictWithheld     = "withheld"
	actionBetter        = "better_release"
	actionNewerRevision = "newer_revision"
	columnVerdict       = "verdict"
)

// The code vocabularies the rule reads, in their wire order.
var (
	NeedGroups   = []string{needUpgrade, needManual, needMaybe, needWithheld}
	sinceGroups  = []string{"resolved", "verdict", "cleared", "added", "hidden", "kept"}
	arrOrder     = []string{"sonarr", "radarr"}
	verdictCodes = []string{
		"have_best", verdictHaveAlt, "have_older_revision", "have_unlisted", "unverified",
		verdictUnattributed, verdictWithheld, "no_file", "not_on_seadex",
	}
	actionCodes = []string{
		actionBetter, actionNewerRevision, "mixed_group_manual", "unverifiable", "incomplete",
		"theoretical_best", "none_at_best", "none_filtered", "none_unobtainable", "none_not_judged",
	}
)

// verdictOrder is the report's most-actionable-first verdict order.
var verdictOrder = []string{
	"have_unlisted", verdictHaveAlt, "have_older_revision", "unverified", verdictUnattributed,
	verdictWithheld, "no_file", "have_best", "not_on_seadex",
}

// Facet groups, the keys of [Counts.Facets].
const (
	FacetNeed      = "need"
	FacetVerdict   = "verdict"
	FacetAction    = "action"
	FacetArr       = "arr"
	FacetSeen      = "seen"
	FacetSpecial   = "special"
	FacetMonitored = "monitored"
	FacetIgnored   = "ignored"
	FacetDismissed = "dismissed"
	FacetHidden    = "hidden"
)

// Row is one copy as the rule reads it. Verdict and Action are empty on a
// hidden copy; Dismissed and Ignored are the caller's joins; Monitored is Any
// where it is not known.
type Row struct {
	Arr        string
	Title      string
	Shape      string
	Verdict    string
	Action     string
	LastChange string
	AltTitles  []string
	Groups     []string
	ALID       int
	StateSeq   uint64
	SizeDelta  int64
	Monitored  Tri
	SizeKnown  bool
	Baseline   bool
	Special    bool
	Dismissed  bool
	Ignored    bool
}

// Tri is a 1-or-0 filter that absent leaves open.
type Tri int8

// The Tri values.
const (
	triAny Tri = iota
	triYes
	triNo
)

func (t Tri) holds(v bool) bool { return t == triAny || (t == triYes) == v }

// Seen kinds.
const (
	seenNone    = ""
	seenNew     = "new"
	seenChanged = "changed"
	SeenGroups  = "groups"
)

// Sort is a column sort; a zero Sort is the default order.
type Sort struct {
	Column string
	Desc   bool
}

// Query is a resolved Library query: Alt and Mark carry the owner's Display
// setting and stored mark when the URL leaves them absent, and SeenGroups is
// read only when Seen is [SeenGroups].
type Query struct {
	Seen       string
	Q          httpwire.Search
	Sort       Sort
	Need       []string
	SeenGroups []string
	Arr        []string
	Verdict    []string
	Action     []string
	Mark       uint64
	Changes    uint64
	Special    Tri
	Monitored  Tri
	Alt        bool
	Ignored    bool
	Dismissed  bool
	Hidden     bool
	HasChanges bool
}

// Counts is library.counts' answer before projection: Total counts every
// copy the matcher does not hide, and each facet value is the match of the
// query with that group's filter set to that value alone.
type Counts struct {
	Facets  map[string]map[string]int
	Total   int
	Matched int
}

// match is the rows q keeps, in q's order.
func match(rows []Row, q *Query) []Row {
	find := finder(q.Q)
	kept := make([]*Row, 0, len(rows))
	for i := range rows {
		if keeps(&rows[i], q) && find(&rows[i]) {
			kept = append(kept, &rows[i])
		}
	}
	slices.SortFunc(kept, compare(q))
	out := make([]Row, len(kept))
	for i, r := range kept {
		out[i] = *r
	}
	return out
}

// Export is the rows an export of q holds: q's match, then with withHidden
// the copies hidden=1 matches under q's other filters, each part in q's
// order. The hidden part is the one the hidden facet counts.
func Export(rows []Row, q *Query, withHidden bool) []Row {
	out := match(rows, q)
	if withHidden && !q.Hidden {
		h := *q
		h.Hidden = true
		out = append(out, match(rows, &h)...)
	}
	return out
}

// Page is the limit rows of q's match after at, or before it when backward,
// with offset the count of matched rows ahead of the page's first and total
// the match's size. A nil at is the start, or the end when backward. at need
// not be a current row: its place in the order is read from its fields, so a
// page stays exact while rows commit.
func Page(rows []Row, q *Query, at *Row, backward bool, limit int) (items []Row, offset, total int) {
	all := match(rows, q)
	i := len(all)
	if at != nil {
		c := compare(q)
		i = sort.Search(len(all), func(k int) bool { return c(&all[k], at) >= 0 })
		if !backward && i < len(all) && c(&all[i], at) == 0 {
			i++
		}
	} else if !backward {
		i = 0
	}
	if backward {
		start := max(0, i-limit)
		return all[start:i], start, len(all)
	}
	return all[i:min(i+limit, len(all))], i, len(all)
}

// Count is q's counts over rows.
func Count(rows []Row, q *Query) Counts {
	find := finder(q.Q)
	found := make([]*Row, 0, len(rows))
	out := Counts{Facets: make(map[string]map[string]int, len(facets))}
	for i := range rows {
		if rows[i].Shape != shapeHidden {
			out.Total++
		}
		if find(&rows[i]) {
			found = append(found, &rows[i])
		}
	}
	out.Matched = kept(found, q)
	for _, f := range facets {
		counts := make(map[string]int, len(f.values))
		for _, v := range f.values {
			fq := *q
			f.set(&fq, v)
			counts[v] = kept(found, &fq)
		}
		out.Facets[f.group] = counts
	}
	return out
}

// kept is how many of rows meet q's filters.
func kept(rows []*Row, q *Query) (n int) {
	for _, r := range rows {
		if keeps(r, q) {
			n++
		}
	}
	return n
}

type facet struct {
	set    func(q *Query, v string)
	group  string
	values []string
}

// TriOf is on as a Tri.
func TriOf(on bool) Tri {
	if on {
		return triYes
	}
	return triNo
}

var facets = []facet{
	{group: FacetNeed, values: NeedGroups, set: func(q *Query, v string) { q.Need = []string{v} }},
	{group: FacetVerdict, values: verdictCodes, set: func(q *Query, v string) { q.Verdict = []string{v} }},
	{group: FacetAction, values: actionCodes, set: func(q *Query, v string) { q.Action = []string{v} }},
	{group: FacetArr, values: arrOrder, set: func(q *Query, v string) { q.Arr = []string{v} }},
	{group: FacetSeen, values: append([]string{seenNew, seenChanged}, sinceGroups...), set: func(q *Query, v string) {
		q.Seen, q.SeenGroups = v, nil
		if v != seenNew && v != seenChanged {
			q.Seen, q.SeenGroups = SeenGroups, []string{v}
		}
	}},
	{group: FacetSpecial, values: []string{"1", "0"}, set: func(q *Query, v string) { q.Special = TriOf(v == "1") }},
	{group: FacetMonitored, values: []string{"1", "0"}, set: func(q *Query, v string) { q.Monitored = TriOf(v == "1") }},
	{group: FacetIgnored, values: []string{"1"}, set: func(q *Query, _ string) { q.Ignored = true }},
	{group: FacetDismissed, values: []string{"1"}, set: func(q *Query, _ string) { q.Dismissed = true }},
	{group: FacetHidden, values: []string{"1"}, set: func(q *Query, _ string) { q.Hidden = true }},
}

// IsNew is the "● New" test: a non-baseline copy above the mark whose
// current state began with a new finding.
func IsNew(r *Row, mark uint64) bool {
	return aboveMark(r, mark) && r.LastChange == "found"
}

func aboveMark(r *Row, mark uint64) bool { return !r.Baseline && r.StateSeq > mark }

func held(r *Row) bool { return r.Dismissed || r.Ignored }

// needGroup is the copy's not-aligned group, "" when it is in none.
func needGroup(r *Row, alt bool) string {
	if r.Shape == shapeHidden || held(r) {
		return ""
	}
	switch r.Verdict {
	case verdictWithheld:
		return needWithheld
	case verdictUnattributed:
		return needMaybe
	}
	switch r.Action {
	case actionNewerRevision:
		return needUpgrade
	case actionBetter:
		if r.Verdict == verdictHaveAlt && !alt {
			return ""
		}
		return needUpgrade
	case "mixed_group_manual", "unverifiable":
		return needManual
	case "incomplete", "theoretical_best", "none_unobtainable":
		return needMaybe
	}
	return ""
}

// keeps reports whether r meets q's filters, but for its text (finder).
func keeps(r *Row, q *Query) bool {
	return (r.Shape == shapeHidden) == q.Hidden && keepsCodes(r, q) && keepsState(r, q)
}

func keepsCodes(r *Row, q *Query) bool {
	if len(q.Need) > 0 {
		if g := needGroup(r, q.Alt); g == "" || !slices.Contains(q.Need, g) {
			return false
		}
	}
	return inSet(q.Arr, r.Arr) && inSet(q.Verdict, r.Verdict) && inSet(q.Action, r.Action) && q.Special.holds(r.Special) &&
		(q.Monitored == triAny || q.Monitored == r.Monitored)
}

func keepsState(r *Row, q *Query) bool {
	return seenHolds(r, q) && (!q.Ignored || r.Ignored) && (!q.Dismissed || r.Dismissed) &&
		(!q.HasChanges || r.StateSeq == q.Changes)
}

func inSet(set []string, v string) bool { return len(set) == 0 || slices.Contains(set, v) }

func seenHolds(r *Row, q *Query) bool {
	if q.Seen == seenNone {
		return true
	}
	if !aboveMark(r, q.Mark) {
		return false
	}
	switch q.Seen {
	case seenNew:
		return r.LastChange == "found" && !held(r)
	case seenChanged:
		return true
	}
	return slices.Contains(q.SeenGroups, r.LastChange)
}

// finder reports whether text finds a row: by its AniList id, or by each of its pieces
// standing in the title, another title or a release group.
func finder(text httpwire.Search) func(*Row) bool {
	pieces := text.Pieces()
	id := strings.Join(pieces, " ")
	if len(pieces) == 0 {
		return func(*Row) bool { return true }
	}
	return func(r *Row) bool {
		if strconv.Itoa(r.ALID) == id {
			return true
		}
		fields := make([]string, 0, 1+len(r.AltTitles)+len(r.Groups))
		for _, f := range slices.Concat([]string{r.Title}, r.AltTitles, r.Groups) {
			fields = append(fields, textfold.Fold(f))
		}
		return !slices.ContainsFunc(pieces, func(p string) bool {
			return !slices.ContainsFunc(fields, func(f string) bool { return strings.Contains(f, p) })
		})
	}
}

// maxTitleKey bounds the title a [Position] carries, so a position fits
// httpwire's 1,024-byte cursor; every order reads the same bound, so a
// cursor's place is exact whatever the title's length.
const maxTitleKey = 768

func titleKey(t string) string {
	if len(t) <= maxTitleKey {
		return t
	}
	end := maxTitleKey
	for end > 0 && !utf8.RuneStart(t[end]) {
		end--
	}
	return t[:end]
}

// compare is q's order over rows: total, so two rows compare 0 only when
// they name one copy.
func compare(q *Query) func(a, b *Row) int {
	col := collate.New(language.Und, collate.Loose, collate.Numeric)
	byTitle := func(a, b *Row) int {
		ta, tb := titleKey(a.Title), titleKey(b.Title)
		return cmp.Or(col.CompareString(ta, tb), strings.Compare(ta, tb), cmp.Compare(a.ALID, b.ALID), strings.Compare(a.Arr, b.Arr))
	}
	first := primary(q, byTitle)
	return func(a, b *Row) int { return cmp.Or(first(a, b), byTitle(a, b)) }
}

func primary(q *Query, byTitle func(a, b *Row) int) func(a, b *Row) int {
	switch q.Sort.Column {
	case "":
	case "size":
		return bySize(q.Sort.Desc)
	default:
		by := column(q.Sort.Column, byTitle)
		if q.Sort.Desc {
			return func(a, b *Row) int { return -by(a, b) }
		}
		return by
	}
	if pieces := q.Q.Pieces(); len(pieces) > 0 {
		text := strings.Join(pieces, " ")
		return func(a, b *Row) int { return cmp.Compare(textRank(a, text), textRank(b, text)) }
	}
	if len(q.Need) > 0 {
		return func(a, b *Row) int {
			return cmp.Or(
				cmp.Compare(rank(IsNew(b, q.Mark)), rank(IsNew(a, q.Mark))),
				cmp.Compare(rank(b.Action == actionNewerRevision), rank(a.Action == actionNewerRevision)),
				bySize(true)(a, b),
			)
		}
	}
	return func(a, b *Row) int {
		return cmp.Compare(indexIn(verdictOrder, a.Verdict), indexIn(verdictOrder, b.Verdict))
	}
}

// textRank is Jump to an entry's rank: an equal AniList id, then a title that
// begins with the folded text, then any other match.
func textRank(r *Row, text string) int {
	switch {
	case strconv.Itoa(r.ALID) == text:
		return 0
	case strings.HasPrefix(textfold.Fold(titleKey(r.Title)), text):
		return 1
	}
	return 2
}

func column(name string, byTitle func(a, b *Row) int) func(a, b *Row) int {
	switch name {
	case "arr":
		return func(a, b *Row) int { return cmp.Compare(indexIn(arrOrder, a.Arr), indexIn(arrOrder, b.Arr)) }
	case columnVerdict:
		return func(a, b *Row) int {
			return cmp.Compare(indexIn(verdictOrder, a.Verdict), indexIn(verdictOrder, b.Verdict))
		}
	case "action":
		return func(a, b *Row) int {
			return cmp.Compare(indexIn(actionCodes, a.Action), indexIn(actionCodes, b.Action))
		}
	case "change":
		return func(a, b *Row) int { return cmp.Compare(a.StateSeq, b.StateSeq) }
	case "special":
		return func(a, b *Row) int { return cmp.Compare(rank(a.Special), rank(b.Special)) }
	}
	return byTitle
}

// bySize orders by size change, an unknown one last in either direction.
func bySize(desc bool) func(a, b *Row) int {
	return func(a, b *Row) int {
		switch {
		case !a.SizeKnown || !b.SizeKnown:
			return cmp.Compare(rank(b.SizeKnown), rank(a.SizeKnown))
		case desc:
			return cmp.Compare(b.SizeDelta, a.SizeDelta)
		}
		return cmp.Compare(a.SizeDelta, b.SizeDelta)
	}
}

func rank(b bool) int {
	if b {
		return 1
	}
	return 0
}

// indexIn places a code absent from list, a hidden copy's empty verdict or
// action among them, after every listed one.
func indexIn(list []string, v string) int {
	if i := slices.Index(list, v); i >= 0 {
		return i
	}
	return len(list)
}

// Position is r's place in every order, for a page cursor; [ParsePosition]
// reads it back. With the view's short codes it is under 1,024 bytes.
func Position(r *Row) []byte {
	b := make([]byte, 0, 64+len(r.Title))
	for _, s := range []string{r.Arr, titleKey(r.Title), r.Shape, r.Verdict, r.Action, r.LastChange} {
		b = binary.AppendUvarint(b, uint64(len(s)))
		b = append(b, s...)
	}
	b = binary.AppendVarint(b, int64(r.ALID))
	b = binary.AppendUvarint(b, r.StateSeq)
	b = binary.AppendVarint(b, r.SizeDelta)
	var flags byte
	for i, set := range []bool{r.SizeKnown, r.Baseline, r.Special} {
		if set {
			flags |= 1 << i
		}
	}
	return append(b, flags)
}

var errPosition = errors.New("copyquery: malformed position")

// ParsePosition is the row a [Position] names, holding only the fields the
// orders read.
func ParsePosition(b []byte) (Row, error) {
	p := positionReader{b: b}
	var r Row
	for _, s := range []*string{&r.Arr, &r.Title, &r.Shape, &r.Verdict, &r.Action, &r.LastChange} {
		*s = p.str()
	}
	r.ALID = int(p.varint())
	r.StateSeq = p.uvarint()
	r.SizeDelta = p.varint()
	flags := p.flags()
	if p.bad || len(p.b) != 0 || flags > 7 {
		return Row{}, errPosition
	}
	r.SizeKnown, r.Baseline, r.Special = flags&1 != 0, flags&2 != 0, flags&4 != 0
	return r, nil
}

type positionReader struct {
	b   []byte
	bad bool
}

func (p *positionReader) uvarint() uint64 {
	v, n := binary.Uvarint(p.b)
	if n <= 0 {
		p.bad = true
		return 0
	}
	p.b = p.b[n:]
	return v
}

func (p *positionReader) varint() int64 {
	v, n := binary.Varint(p.b)
	if n <= 0 {
		p.bad = true
		return 0
	}
	p.b = p.b[n:]
	return v
}

func (p *positionReader) str() string {
	n := p.uvarint()
	if p.bad || n > uint64(len(p.b)) {
		p.bad = true
		return ""
	}
	s := string(p.b[:n])
	p.b = p.b[n:]
	return s
}

func (p *positionReader) flags() byte {
	if len(p.b) == 0 {
		p.bad = true
		return 0
	}
	f := p.b[0]
	p.b = p.b[1:]
	return f
}
