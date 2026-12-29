package server

import (
	"bytes"
	"context"
	"encoding/csv"
	"encoding/json"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"

	"github.com/cplieger/go/errcode"
	"github.com/cplieger/go/httpwire"
	"github.com/cplieger/seadex-scout/internal/copyquery"
	"github.com/cplieger/seadex-scout/internal/grablog"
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
		d, derr := rd.Settings.Display(r)
		if derr != nil {
			return out, derr
		}
		q.Alt = d.IncludeAltUpgrades
	}
	mark, err := rd.mark(r, userIDOf(ctx))
	if err != nil {
		return out, err
	}
	q.Mark = mark.Seq
	filters, err := rd.Settings.Filters(r)
	if err != nil {
		return out, err
	}
	ignored := filters.IgnoreSet()
	if out.dismissals, err = rd.Triage.Dismissals(r); err != nil {
		return out, err
	}
	titles := map[arrItem][]string{}
	if q.Q != "" {
		if titles, err = rd.altTitles(r); err != nil {
			return out, err
		}
	}
	eachErr := rd.View.Each(r, func(k view.Key, c *view.Copy) bool {
		out.copies[k] = *c
		row := rowOf(k, c)
		_, row.Dismissed = out.dismissals[k]
		_, row.Ignored = ignored[k.AniListID]
		row.AltTitles = titles[arrItem{k.Arr, c.Item}]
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

// altTitles are the alternative titles of every stored arr item.
func (rd *Reads) altTitles(r *store.ReadTx) (map[arrItem][]string, error) {
	out := map[arrItem][]string{}
	for _, arr := range arrs {
		items, err := rd.Inputs.Library(r, string(arr))
		if err != nil {
			return nil, err
		}
		for i := range items {
			out[arrItem{items[i].Arr, items[i].ArrID}] = items[i].AltTitles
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
		row.Monitored = copyquery.TriOf(strconv.FormatBool(*j.Monitored))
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
		q.Q = string(*f.Q)
	}
	if f.Alt != nil {
		q.Alt = *f.Alt == wire.FlagOn
	}
	if f.Special != nil {
		q.Special = copyquery.TriOf(string(*f.Special))
	}
	if f.Monitored != nil {
		q.Monitored = copyquery.TriOf(string(*f.Monitored))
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

// LibraryGet answers GET /api/library: one page of the query's match.
func (rd *Reads) LibraryGet(ctx context.Context, c httpwire.Call[none, wire.LibraryQuery, none, none]) (wire.Library, error) {
	var at *copyquery.Row
	place, err := rd.placeOf(c.Position)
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
		page, rerr = rd.libraryPage(ctx, r, &c, at, &out)
		return rerr
	})
	if err != nil || len(page) == 0 {
		return out, err
	}
	if out.Offset+int64(len(page)) < out.Total {
		if out.NextCursor, err = rd.sealPlace(c.SealNext, copyquery.Position(&page[len(page)-1])); err != nil {
			return out, err
		}
	}
	if out.Offset > 0 {
		out.PrevCursor, err = rd.sealPlace(c.SealPrev, copyquery.Position(&page[0]))
	}
	return out, err
}

// libraryPage fills out with the page of the query's match at at, read in r,
// and answers its rows. A backward read short of the limit at the top answers
// the first page, as releases.list does.
func (rd *Reads) libraryPage(ctx context.Context, r *store.ReadTx, c *httpwire.Call[none, wire.LibraryQuery, none, none], at *copyquery.Row, out *wire.Library) ([]copyquery.Row, error) {
	lib, err := rd.readLibrary(ctx, r, &c.Query.LibraryFilters, c.Query.Sort)
	if err != nil {
		return nil, err
	}
	page, offset, total := copyquery.Page(lib.rows, &lib.q, at, c.Backward, c.Limit)
	if c.Backward && offset == 0 && len(page) < c.Limit {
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
	out := wire.LibraryCopy{Copy: wc, New: copyquery.IsNew(row, lib.q.Mark)}
	if d, ok := lib.dismissals[k]; ok {
		out.Dismissal = &wire.CopyDismissal{
			At: d.At, ReleaseKey: d.ReleaseKey, Action: wire.Action(d.Action), HeldGroups: lines(d.Groups),
		}
	}
	return out, err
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
			Monitored: facet[wire.Switch](n, copyquery.FacetMonitored),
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

// exportSchemaVersion is the JSON export's schema_version, bumped when a
// row field changes meaning.
const exportSchemaVersion = 1

// exportRow is one copy in an export file.
type exportRow struct {
	HiddenReason *string `json:"hidden_reason,omitempty"`
	Hidden       *bool   `json:"hidden,omitempty"`
	Monitored    *bool   `json:"monitored,omitempty"`
	Arr          string  `json:"arr"`
	Title        string  `json:"title"`
	Verdict      string  `json:"verdict,omitempty"`
	Action       string  `json:"action,omitempty"`
	LastChange   string  `json:"last_change"`
	ALID         int     `json:"al_id"`
	Special      bool    `json:"special"`
}

// libraryExport answers GET /api/library/export. The rows are read out
// of the transaction before the first byte goes out.
func (rd *Reads) libraryExport(w http.ResponseWriter, req *http.Request) error {
	q, err := exportQueryOf(req.URL.Query())
	if err != nil {
		return err
	}
	withHidden := q.WithHidden != nil
	var rows []exportRow
	err = rd.Store.View(req.Context(), func(r *store.ReadTx) error {
		lib, rerr := rd.readLibrary(req.Context(), r, &q.LibraryFilters, q.Sort)
		if rerr != nil {
			return rerr
		}
		match := copyquery.Export(lib.rows, &lib.q, withHidden)
		rows = make([]exportRow, 0, len(match))
		for i := range match {
			c := lib.copies[rowKey(&match[i])]
			rows = append(rows, exportRowOf(&match[i], &c, withHidden))
		}
		return nil
	})
	if err != nil {
		return err
	}
	body, ctype, ext, err := encodeExport(q.Format, rows, withHidden)
	if err != nil {
		return err
	}
	h := w.Header()
	h.Set("Content-Type", ctype)
	h.Set("Content-Disposition", `attachment; filename="seadex-scout-library.`+ext+`"`)
	_, err = w.Write(body)
	return err
}

func exportRowOf(row *copyquery.Row, c *view.Copy, withHidden bool) exportRow {
	out := exportRow{
		ALID: row.ALID, Arr: row.Arr, Title: text(row.Title), Verdict: row.Verdict, Action: row.Action,
		LastChange: row.LastChange, Monitored: c.Judged.Monitored, Special: row.Special,
	}
	if withHidden {
		hidden := row.Shape == copyquery.ShapeHidden
		out.Hidden = &hidden
		if hidden {
			out.HiddenReason = &c.HiddenReason
		}
	}
	return out
}

// exportQueryOf reads the export's query from v by name: a Raw row's
// producer gets the request, not the bound query. It checks only what it
// converts; the values' vocabularies are the binder's.
func exportQueryOf(v url.Values) (wire.LibraryExportQuery, error) {
	one := func(name string) *string {
		if !v.Has(name) {
			return nil
		}
		s := v.Get(name)
		return &s
	}
	q := wire.LibraryExportQuery{
		Format: wire.ExportFormat(v.Get("format")),
		Sort:   typed[wire.LibrarySort](one("sort")), WithHidden: typed[wire.Only](one("with_hidden")),
	}
	f := &q.LibraryFilters
	f.Q, f.Alt, f.Special = typed[wire.SearchText](one("q")), typed[wire.Flag](one("alt")), typed[wire.Flag](one("special"))
	f.Monitored = typed[wire.Switch](one("monitored"))
	f.Ignored, f.Dismissed, f.Hidden = typed[wire.Only](one("ignored")), typed[wire.Only](one("dismissed")), typed[wire.Only](one("hidden"))
	if s := one("changes"); s != nil {
		n, err := strconv.ParseInt(*s, 10, 64)
		if err != nil {
			return q, &httpwire.Error{
				Code: wire.CodeBadQuery, Message: "changes is not a sequence",
				Fields: []errcode.Field{{Path: "changes", Code: errcode.FieldMalformed}},
			}
		}
		seq := wire.StoreSeq(n)
		f.Changes = &seq
	}
	f.Need, f.Seen = list[wire.NeedFilter](v["need"]), list[wire.SeenFilter](v["seen"])
	f.Arr, f.Verdict, f.Action = list[wire.Arr](v["arr"]), list[wire.Verdict](v["verdict"]), list[wire.Action](v["action"])
	return q, nil
}

func typed[T ~string](s *string) *T {
	if s == nil {
		return nil
	}
	v := T(*s)
	return &v
}

func list[T ~string](in []string) []T {
	if len(in) == 0 {
		return nil
	}
	out := make([]T, 0, len(in))
	for _, s := range in {
		if !slices.Contains(out, T(s)) {
			out = append(out, T(s))
		}
	}
	return out
}

func encodeExport(format wire.ExportFormat, rows []exportRow, withHidden bool) (body []byte, ctype, ext string, err error) {
	switch format {
	case wire.ExportJSON:
		body, err = json.MarshalIndent(struct {
			Copies        []exportRow `json:"copies"`
			SchemaVersion int         `json:"schema_version"`
		}{rows, exportSchemaVersion}, "", "  ")
		return body, "application/json", "json", err
	case wire.ExportCSV:
		body, err = exportCSV(rows, withHidden)
		return body, "text/csv; charset=utf-8", "csv", err
	case wire.ExportMarkdown:
		return exportMarkdown(rows, withHidden), "text/markdown; charset=utf-8", "md", nil
	}
	return nil, "", "", &httpwire.Error{Code: wire.CodeBadQuery, Message: "unknown export format"}
}

func yesNo(b bool) string {
	if b {
		return "yes"
	}
	return "no"
}

// yesNoOf is yesNo of b, empty where it is not known.
func yesNoOf(b *bool) string {
	if b == nil {
		return ""
	}
	return yesNo(*b)
}

func hiddenReasonOf(r *exportRow) string {
	if r.HiddenReason == nil {
		return ""
	}
	return *r.HiddenReason
}

// exportCells is a row's CSV cells in exportHeader's order, as codes.
func exportCells(r *exportRow, withHidden bool) []string {
	cells := []string{strconv.Itoa(r.ALID), r.Arr, r.Title, r.Verdict, r.Action}
	if withHidden {
		cells = append(cells, hiddenReasonOf(r))
	}
	return append(cells, yesNoOf(r.Monitored), yesNo(r.Special), r.LastChange)
}

func exportHeader(withHidden bool) []string {
	h := []string{"al_id", "arr", "title", "verdict", "action"}
	if withHidden {
		h = append(h, "hidden_reason")
	}
	return append(h, "monitored", "special", "change")
}

// markdownCells is a row's Markdown cells in markdownHeader's order, in the
// on-screen words.
func markdownCells(r *exportRow, withHidden bool) []string {
	cells := []string{
		strconv.Itoa(r.ALID), wire.Arr(r.Arr).Label(), r.Title,
		wire.Verdict(r.Verdict).Label(), wire.Action(r.Action).Label(),
	}
	if withHidden {
		cells = append(cells, wire.HiddenReason(hiddenReasonOf(r)).Label())
	}
	return append(cells, yesNoOf(r.Monitored), yesNo(r.Special), wire.LastChange(r.LastChange).Label())
}

func markdownHeader(withHidden bool) []string {
	h := []string{"AniList id", "Arr", "Title", "Verdict", "Action"}
	if withHidden {
		h = append(h, "Hidden")
	}
	return append(h, "Monitored", "Special", "Change")
}

func exportCSV(rows []exportRow, withHidden bool) ([]byte, error) {
	var b bytes.Buffer
	cw := csv.NewWriter(&b)
	cw.UseCRLF = true
	_ = cw.Write(exportHeader(withHidden))
	for i := range rows {
		_ = cw.Write(exportCells(&rows[i], withHidden))
	}
	cw.Flush()
	return b.Bytes(), cw.Error()
}

// exportMarkdown is a Markdown table of the rows in their on-screen words.
func exportMarkdown(rows []exportRow, withHidden bool) []byte {
	cell := strings.NewReplacer(`\`, `\\`, "|", `\|`, "\r\n", " ", "\r", " ", "\n", " ")
	var b bytes.Buffer
	line := func(cells []string) {
		b.WriteString("|")
		for _, c := range cells {
			b.WriteString(" " + cell.Replace(c) + " |")
		}
		b.WriteString("\n")
	}
	head := markdownHeader(withHidden)
	line(head)
	b.WriteString("|" + strings.Repeat(" --- |", len(head)) + "\n")
	for i := range rows {
		line(markdownCells(&rows[i], withHidden))
	}
	return b.Bytes()
}
