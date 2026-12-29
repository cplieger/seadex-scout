package server

import (
	"bytes"
	"encoding/csv"
	"encoding/json"
	"fmt"
	"maps"
	"net/http"
	"net/url"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/cplieger/seadex-scout/internal/store"
	"github.com/cplieger/seadex-scout/internal/store/storetest"
	"github.com/cplieger/seadex-scout/internal/view"
	"github.com/cplieger/seadex-scout/internal/wire"
)

// libCopy is one copy the Library query fixtures write.
type libCopy struct {
	title, verdict, action string
	alid                   int
	hidden                 bool
}

func (c libCopy) id() string { return strconv.Itoa(c.alid) + ":sonarr" }

func seedCopies(t *testing.T, f *readsFixture, copies []libCopy) {
	t.Helper()
	f.write(t, func(tx *store.Tx) error {
		for _, c := range copies {
			if err := putCopy(tx, f, c); err != nil {
				return err
			}
		}
		return nil
	})
}

func putCopy(tx *store.Tx, f *readsFixture, c libCopy) error {
	k := view.Key{Arr: "sonarr", AniListID: c.alid}
	cp := frierenCopy()
	cp.Title, cp.Item = c.title, 1000+c.alid
	cp.Judged.Verdict, cp.Judged.Action = c.verdict, c.action
	if c.hidden {
		cp = &view.Copy{Shape: view.ShapeHidden, Title: c.title, Item: 1000 + c.alid, HiddenReason: "specials_off"}
	}
	_, err := f.rd.View.Put(tx, k, cp, view.PutOptions{Now: readsT0})
	return err
}

func upgrade(alid int, title string) libCopy {
	return libCopy{alid: alid, title: title, verdict: "have_alt", action: "better_release"}
}

// libPage is a library.get page, its items read only for their identity
// and their dismissal.
type libPage struct {
	Items []struct {
		Dismissal *json.RawMessage `json:"dismissal"`
		ID        string           `json:"id"`
	} `json:"items"`
	NextCursor string `json:"next_cursor"`
	PrevCursor string `json:"prev_cursor"`
	Offset     *int64 `json:"offset"`
	Total      *int64 `json:"total"`
}

func (p *libPage) ids() []string {
	out := []string{}
	for _, it := range p.Items {
		out = append(out, it.ID)
	}
	return out
}

func (f *readsFixture) libPage(t *testing.T, query string) libPage {
	t.Helper()
	w := f.get(t, "/api/library?"+query, nil)
	var p libPage
	if w.Code != http.StatusOK || json.Unmarshal(w.Body.Bytes(), &p) != nil || p.Offset == nil || p.Total == nil {
		t.Fatalf("GET /api/library?%s = %d %s, want a 200 page with offset and total", query, w.Code, w.Body)
	}
	return p
}

func checkLibPage(t *testing.T, what string, p *libPage, want []string, offset, total int64) {
	t.Helper()
	if got := p.ids(); !slices.Equal(got, want) || *p.Offset != offset || *p.Total != total {
		t.Errorf("%s = %v at offset %d of %d, want %v at %d of %d", what, got, *p.Offset, *p.Total, want, offset, total)
	}
	if (p.PrevCursor != "") != (offset > 0) {
		t.Errorf("%s: prev_cursor %q at offset %d", what, p.PrevCursor, offset)
	}
	if (p.NextCursor != "") != (offset+int64(len(want)) < total) {
		t.Errorf("%s: next_cursor %q at offset %d of %d", what, p.NextCursor, offset, total)
	}
}

func ids(copies ...libCopy) []string {
	out := make([]string, len(copies))
	for i, c := range copies {
		out[i] = c.id()
	}
	return out
}

// TestLibraryGetRefusals: a query library.get or library.counts does not
// take answers 400 bad_query.
func TestLibraryGetRefusals(t *testing.T) {
	f := newReadsFixture(t)
	seedCopies(t, f, []libCopy{upgrade(1, "Alpha")})
	for _, query := range []string{
		"foo=1", "need=nope", "verdict=bogus", "arr=lidarr", "seen=later", "sort=size:sideways", "special=2",
		"batch=1", "page=2", "limit=0", "limit=201", "monitored=1", "monitored=yes", "monitored=true&monitored=false", "need=upgrade,manual",
		"format=csv", "with_hidden=1", "need=any&need=upgrade", "seen=new&seen=resolved", "seen=new&seen=changed",
	} {
		t.Run("library.get "+query, func(t *testing.T) { refusedAs(t, f, "/api/library?"+query, "bad_query") })
	}
	for _, query := range []string{
		"", "format=xml", "format=csv&limit=10", "format=csv&cursor=abc", "with_hidden=1", "format=csv&with_hidden=2",
		"format=csv&foo=1", "format=csv&need=nope", "format=csv&monitored=1",
	} {
		t.Run("library.export "+query, func(t *testing.T) { refusedAs(t, f, "/api/library/export?"+query, "bad_query") })
	}
	for _, query := range []string{"foo=1", "limit=10", "cursor=abc", "sort=title", "format=csv", "need=nope", "monitored=1"} {
		t.Run("library.counts "+query, func(t *testing.T) { refusedAs(t, f, "/api/library/counts?"+query, "bad_query") })
	}
	refusedAs(t, f, "/api/library?cursor=garbage", "cursor_invalid")
}

// TestLibraryGetPages: library.get is one page whose offset counts the
// matches before it, whose prev_cursor reads the page before, and whose
// cursor keeps its place while copies commit and opens only for its own
// query and caller.
func TestLibraryGetPages(t *testing.T) {
	f := newReadsFixture(t)
	a, b, c, d, e := upgrade(1, "Alpha"), upgrade(2, "Bravo"), upgrade(3, "Charlie"), upgrade(4, "Delta"), upgrade(5, "Echo")
	seedCopies(t, f, []libCopy{e, c, a, d, b})
	first := f.libPage(t, "limit=2")
	checkLibPage(t, "the first page", &first, ids(a, b), 0, 5)
	second := f.libPage(t, "limit=2&cursor="+url.QueryEscape(first.NextCursor))
	checkLibPage(t, "the second page", &second, ids(c, d), 2, 5)
	bob := upgrade(6, "Bob")
	seedCopies(t, f, []libCopy{bob})
	last := f.libPage(t, "limit=2&cursor="+url.QueryEscape(second.NextCursor))
	checkLibPage(t, "the page after a commit above it", &last, ids(e), 5, 6)
	back := f.libPage(t, "limit=2&cursor="+url.QueryEscape(second.PrevCursor))
	checkLibPage(t, "the page ending before the second's first row", &back, ids(bob, b), 1, 6)
	head := f.libPage(t, "limit=2&cursor="+url.QueryEscape(back.PrevCursor))
	checkLibPage(t, "the page before that, short of a page and so the first", &head, ids(a, bob), 0, 6)
	if def := f.libPage(t, ""); len(def.Items) != 6 {
		t.Errorf("no limit = %d rows, want all 6 under the default 50", len(def.Items))
	}
	if p := f.libPage(t, "limit=200"); len(p.Items) != 6 {
		t.Errorf("limit=200 = %d rows, want 6", len(p.Items))
	}

	t.Run("a cursor opens only for its own query and caller", func(t *testing.T) {
		refusedAs(t, f, "/api/library?limit=2&need=upgrade&cursor="+url.QueryEscape(first.NextCursor), "cursor_invalid")
		f.as, _ = f.creds.bearer(t, time.Time{}, "read")
		refusedAs(t, f, "/api/library?limit=2&cursor="+url.QueryEscape(first.NextCursor), "cursor_invalid")
	})
}

// TestLibraryGetQuery: the Library parameters choose and order the rows on the
// server, and each row carries its own dismissal.
func TestLibraryGetQuery(t *testing.T) {
	f := newReadsFixture(t)
	idCopy := upgrade(100, "Zulu")
	prefix := upgrade(7, "100 Days")
	inside := upgrade(8, "Season 100")
	best := libCopy{alid: 9, title: "Best One", verdict: "have_best", action: "none_at_best"}
	dismissed := upgrade(10, "Dismissed One")
	hidden := libCopy{alid: 11, title: "Hidden One", hidden: true}
	seedCopies(t, f, []libCopy{inside, prefix, idCopy, best, dismissed, hidden})
	f.write(t, func(tx *store.Tx) error {
		return f.rd.Triage.Dismiss(tx, view.Key{Arr: "sonarr", AniListID: dismissed.alid}, "rk-best", readsT0)
	})
	for query, want := range map[string][]string{
		"q=100":              ids(idCopy, prefix, inside),
		"q=100&sort=title":   ids(prefix, inside, idCopy),
		"need=upgrade":       {},
		"need=upgrade&alt=1": ids(prefix, inside, idCopy),
		"verdict=have_best":  ids(best),
		"verdict=have_best&verdict=have_alt&q=one": ids(best, dismissed),
		"dismissed=1":                   ids(dismissed),
		"hidden=1":                      ids(hidden),
		"q=%EF%BC%91%EF%BC%90%EF%BC%90": ids(idCopy, prefix, inside),
	} {
		t.Run(query, func(t *testing.T) {
			p := f.libPage(t, query)
			if got := p.ids(); !slices.Equal(got, want) {
				t.Errorf("rows = %v, want %v", got, want)
			}
		})
	}
	t.Run("a dismissed copy carries its dismissal", func(t *testing.T) {
		p := f.libPage(t, "dismissed=1")
		if len(p.Items) != 1 || p.Items[0].Dismissal == nil {
			t.Fatalf("items = %+v, want the dismissed copy with its dismissal", p.Items)
		}
		other := f.libPage(t, "q=zulu")
		if len(other.Items) != 1 || other.Items[0].Dismissal != nil {
			t.Errorf("items = %+v, want Zulu with no dismissal", other.Items)
		}
	})
}

// libCounts is library.counts' answer.
type libCounts struct {
	Facets  map[string]map[string]int64 `json:"facets"`
	Total   *int64                      `json:"total"`
	Matched *int64                      `json:"matched"`
}

func (f *readsFixture) libCounts(t *testing.T, query string) libCounts {
	t.Helper()
	w := f.get(t, "/api/library/counts?"+query, nil)
	var c libCounts
	if w.Code != http.StatusOK || json.Unmarshal(w.Body.Bytes(), &c) != nil || c.Total == nil || c.Matched == nil {
		t.Fatalf("GET /api/library/counts?%s = %d %s, want 200 counts", query, w.Code, w.Body)
	}
	return c
}

// TestLibraryCounts: matched is library.get's total for the same filters,
// and each facet drops its own group's filter.
func TestLibraryCounts(t *testing.T) {
	f := newReadsFixture(t)
	seedCopies(t, f, []libCopy{
		upgrade(1, "Alpha"), upgrade(2, "Bravo"),
		{alid: 3, title: "Charlie", verdict: "have_best", action: "none_at_best"},
		{alid: 4, title: "Hidden", hidden: true},
	})
	c := f.libCounts(t, "verdict=have_alt&alt=1")
	if *c.Total != 3 || *c.Matched != 2 {
		t.Errorf("total %d matched %d, want 3 and 2", *c.Total, *c.Matched)
	}
	if v := c.Facets["verdict"]; v["have_alt"] != 2 || v["have_best"] != 1 {
		t.Errorf("verdict facet = %v, want have_alt 2 and have_best 1 with the verdict filter dropped", v)
	}
	if n := c.Facets["need"]["upgrade"]; n != 2 {
		t.Errorf("need upgrade = %d, want 2", n)
	}
	if h := c.Facets["hidden"]["1"]; h != 0 {
		t.Errorf("hidden = %d under a verdict filter, want 0: a hidden copy has no verdict", h)
	}
	if h := f.libCounts(t, "").Facets["hidden"]["1"]; h != 1 {
		t.Errorf("hidden = %d, want 1", h)
	}
	if n := f.libCounts(t, "verdict=have_alt").Facets["need"]["upgrade"]; n != 0 {
		t.Errorf("need upgrade with alt absent = %d, want 0 under the Display setting's default", n)
	}
	if p := f.libPage(t, "verdict=have_alt"); *p.Total != *c.Matched {
		t.Errorf("library.get total %d, library.counts matched %d", *p.Total, *c.Matched)
	}
	f.as, _ = f.creds.bearer(t, time.Time{}, "read")
	if k := f.libCounts(t, "verdict=have_alt"); *k.Matched != 2 {
		t.Errorf("a read key's matched = %d, want 2", *k.Matched)
	}
}

// exportFixture is more than one page of upgrades, two copies the query
// leaves out and two hidden copies.
func exportFixture(t *testing.T, f *readsFixture) (matched, hiddenCopies []libCopy) {
	t.Helper()
	for i := range 205 {
		matched = append(matched, upgrade(1000+i, fmt.Sprintf("Show %03d", i)))
	}
	others := []libCopy{
		{alid: 1, title: "Show best", verdict: "have_best", action: "none_at_best"},
		{alid: 2, title: "Show best 2", verdict: "have_best", action: "none_at_best"},
	}
	hiddenCopies = []libCopy{{alid: 3, title: "Show hidden", hidden: true}, {alid: 4, title: "Show hidden 2", hidden: true}}
	seedCopies(t, f, slices.Concat(matched, others, hiddenCopies))
	return matched, hiddenCopies
}

func (f *readsFixture) export(t *testing.T, query string) (body []byte, contentType string) {
	t.Helper()
	w := f.get(t, "/api/library/export?"+query, nil)
	if w.Code != http.StatusOK {
		t.Fatalf("GET /api/library/export?%s = %d %s", query, w.Code, w.Body)
	}
	if cd := w.Header().Get("Content-Disposition"); !strings.HasPrefix(cd, "attachment") {
		t.Errorf("Content-Disposition = %q, want an attachment", cd)
	}
	return w.Body.Bytes(), w.Header().Get("Content-Type")
}

func exportBody(t *testing.T, f *readsFixture, query, format string) []byte {
	t.Helper()
	body, _ := f.export(t, strings.TrimPrefix(query+"&"+format, "&"))
	return body
}

func csvRecords(t *testing.T, body []byte) [][]string {
	t.Helper()
	recs, err := csv.NewReader(bytes.NewReader(body)).ReadAll()
	if err != nil || len(recs) == 0 {
		t.Fatalf("csv: %v (%d records)", err, len(recs))
	}
	return recs
}

func column(t *testing.T, recs [][]string, name string) []string {
	t.Helper()
	i := slices.Index(recs[0], name)
	if i < 0 {
		t.Fatalf("csv header %v has no %s", recs[0], name)
	}
	out := []string{}
	for _, r := range recs[1:] {
		out = append(out, r[i])
	}
	return out
}

// TestLibraryExport: format answers every copy the query matches, in its
// order, as one file.
func TestLibraryExport(t *testing.T) {
	f := newReadsFixture(t)
	matched, hiddenCopies := exportFixture(t, f)
	var order []string
	for _, c := range matched {
		order = append(order, strconv.Itoa(c.alid))
	}

	t.Run("csv answers every match in the query's order and nothing else", func(t *testing.T) {
		body, ct := f.export(t, "verdict=have_alt&format=csv")
		if !strings.HasPrefix(ct, "text/csv") {
			t.Errorf("Content-Type = %q, want text/csv", ct)
		}
		if got := column(t, csvRecords(t, body), "al_id"); !slices.Equal(got, order) {
			t.Errorf("al_id column = %d rows %v..., want the %d matches in order", len(got), got[:min(3, len(got))], len(order))
		}
	})
	t.Run("with_hidden adds exactly the hidden copies with their reason", func(t *testing.T) {
		body, _ := f.export(t, "format=csv&with_hidden=1")
		recs := csvRecords(t, body)
		alids, reasons := column(t, recs, "al_id"), column(t, recs, "hidden_reason")
		tail := []string{strconv.Itoa(hiddenCopies[0].alid), strconv.Itoa(hiddenCopies[1].alid)}
		if len(alids) != len(order)+2+len(tail) || !slices.Equal(alids[len(alids)-len(tail):], tail) {
			t.Errorf("al_id column = %d rows ending %v, want every copy, then the hidden copies %v", len(alids), alids[max(0, len(alids)-2):], tail)
		}
		for i, r := range reasons {
			if hidden := i >= len(alids)-len(tail); (r != "") != hidden || (hidden && r != "specials_off") {
				t.Errorf("row %d hidden_reason = %q", i, r)
			}
		}
	})
	t.Run("with_hidden adds the copies hidden=1 matches and the hidden facet counts", func(t *testing.T) {
		for _, query := range []string{"verdict=have_alt", "q=hidden", "q=hidden+2", "need=any", "action=none_at_best", ""} {
			plain := column(t, csvRecords(t, exportBody(t, f, query, "format=csv")), "al_id")
			with := column(t, csvRecords(t, exportBody(t, f, query, "format=csv&with_hidden=1")), "al_id")
			added := int64(len(with) - len(plain))
			facet := f.libCounts(t, query).Facets["hidden"]["1"]
			listed := *f.libPage(t, strings.TrimPrefix(query+"&hidden=1", "&")).Total
			if added != facet || added != listed {
				t.Errorf("%q: with_hidden adds %d rows, facets.hidden = %d, hidden=1 lists %d: want one count", query, added, facet, listed)
			}
		}
	})
	t.Run("hidden=1 exports the hidden copies", func(t *testing.T) {
		body, _ := f.export(t, "hidden=1&format=csv")
		if got := column(t, csvRecords(t, body), "al_id"); len(got) != len(hiddenCopies) {
			t.Errorf("al_id column = %v, want the %d hidden copies", got, len(hiddenCopies))
		}
	})
	t.Run("json carries the schema version", func(t *testing.T) {
		body, ct := f.export(t, "verdict=have_alt&format=json")
		var doc struct {
			Copies        []map[string]any `json:"copies"`
			SchemaVersion int              `json:"schema_version"`
		}
		if !strings.HasPrefix(ct, "application/json") || json.Unmarshal(body, &doc) != nil {
			t.Fatalf("Content-Type %q body %.200s, want a JSON document", ct, body)
		}
		if doc.SchemaVersion < 1 || len(doc.Copies) != len(matched) {
			t.Errorf("schema_version %d, %d copies, want >= 1 and %d", doc.SchemaVersion, len(doc.Copies), len(matched))
		}
	})
	t.Run("md lists each match once", func(t *testing.T) {
		body, ct := f.export(t, "verdict=have_alt&format=md")
		if !strings.HasPrefix(ct, "text/markdown") {
			t.Errorf("Content-Type = %q, want text/markdown", ct)
		}
		for _, c := range matched {
			if n := bytes.Count(body, []byte("| "+c.title+" |")); n != 1 {
				t.Fatalf("%s appears %d times, want once", c.title, n)
			}
		}
		if bytes.Contains(body, []byte("Show best")) || bytes.Contains(body, []byte("Show hidden")) {
			t.Error("the file holds a copy the query leaves out")
		}
	})
	t.Run("md is in the on-screen words", func(t *testing.T) {
		g := newReadsFixture(t)
		seedCopies(t, g, []libCopy{
			{alid: 7, title: "Older", verdict: "have_older_revision", action: "newer_revision"},
			{alid: 8, title: "Gone", hidden: true},
		})
		body, _ := g.export(t, "format=md&with_hidden=1")
		want := []string{
			"| AniList id | Arr | Title | Verdict | Action | Hidden | Monitored | Special | Change |",
			"| --- | --- | --- | --- | --- | --- | --- | --- | --- |",
			"| 7 | Sonarr | Older | Older revision of the best | Newer revision |  | yes | no | Added |",
			"| 8 | Sonarr | Gone |  |  | hidden: specials off |  | yes | Added |",
		}
		if got := strings.Split(strings.TrimSuffix(string(body), "\n"), "\n"); !slices.Equal(got, want) {
			t.Errorf("md =\n%s\nwant\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
		}
	})
	t.Run("json keeps its keys", func(t *testing.T) {
		g := newReadsFixture(t)
		seedCopies(t, g, []libCopy{upgrade(7, "Older"), {alid: 8, title: "Gone", hidden: true}})
		keysOf := func(query string) (doc []string, rows [][]string) {
			body, _ := g.export(t, query)
			var d map[string]json.RawMessage
			if err := json.Unmarshal(body, &d); err != nil {
				t.Fatalf("%s: %v", query, err)
			}
			var copies []map[string]any
			if err := json.Unmarshal(d["copies"], &copies); err != nil {
				t.Fatalf("%s copies: %v", query, err)
			}
			doc = slices.Sorted(maps.Keys(d))
			for _, c := range copies {
				rows = append(rows, slices.Sorted(maps.Keys(c)))
			}
			return doc, rows
		}
		judged := []string{"action", "al_id", "arr", "last_change", "monitored", "special", "title", "verdict"}
		doc, rows := keysOf("format=json")
		if !slices.Equal(doc, []string{"copies", "schema_version"}) || len(rows) != 1 || !slices.Equal(rows[0], judged) {
			t.Errorf("format=json keys %v, rows %v", doc, rows)
		}
		_, rows = keysOf("format=json&with_hidden=1")
		hidden := []string{"al_id", "arr", "hidden", "hidden_reason", "last_change", "special", "title"}
		if len(rows) != 2 || !slices.Equal(rows[0], slices.Sorted(slices.Values(append(slices.Clone(judged), "hidden")))) || !slices.Equal(rows[1], hidden) {
			t.Errorf("with_hidden=1 row keys %v, want %v then %v", rows, append(slices.Clone(judged), "hidden"), hidden)
		}
	})
	t.Run("a read key downloads the same bytes as a session", func(t *testing.T) {
		session, _ := f.export(t, "verdict=have_alt&format=csv&with_hidden=1")
		f.as, _ = f.creds.bearer(t, time.Time{}, "read")
		key, _ := f.export(t, "verdict=have_alt&format=csv&with_hidden=1")
		if !bytes.Equal(session, key) {
			t.Error("a read key's file differs from the session's")
		}
	})
}

// TestExportQueryOfReadsEveryField: each field of the export's query, set
// in a URL, reaches the query exportQueryOf answers.
func TestExportQueryOfReadsEveryField(t *testing.T) {
	values := map[string]string{
		"q": "show", "alt": "1", "special": "0", "monitored": "false", "ignored": "1", "dismissed": "1", "hidden": "1",
		"changes": "7", "need": "upgrade", "seen": "resolved", "arr": "radarr", "verdict": "have_alt",
		"action": "better_release", "sort": "-title", "with_hidden": "1", "format": "csv",
	}
	var walk func(t *testing.T, typ reflect.Type, at []int)
	walk = func(t *testing.T, typ reflect.Type, at []int) {
		for i := range typ.NumField() {
			sf := typ.Field(i)
			path := append(slices.Clone(at), i)
			if sf.Anonymous {
				walk(t, sf.Type, path)
				continue
			}
			name, _, _ := strings.Cut(sf.Tag.Get("json"), ",")
			t.Run(name, func(t *testing.T) {
				v, ok := values[name]
				if !ok {
					t.Fatalf("no test value for %s", name)
				}
				q, err := exportQueryOf(url.Values{name: {v}})
				if err != nil {
					t.Fatalf("exportQueryOf(%s=%s): %v", name, v, err)
				}
				if reflect.ValueOf(q).FieldByIndex(path).IsZero() {
					t.Errorf("%s=%s did not reach the query", name, v)
				}
			})
		}
	}
	walk(t, reflect.TypeFor[wire.LibraryExportQuery](), nil)
	if _, err := exportQueryOf(url.Values{"changes": {"x"}}); err == nil {
		t.Error("changes=x parsed")
	}
}

// TestAbsentMarkReadsAsTheHead: before the owner's mark is stored, every
// read of it answers the sequence head, so nothing reads as new.
func TestAbsentMarkReadsAsTheHead(t *testing.T) {
	f := newReadsFixture(t)
	seedActivity(t, f)
	seedCopies(t, f, []libCopy{upgrade(1, "Alpha"), upgrade(2, "Bravo")})
	var head uint64
	storetest.Read(t, f.st, func(r *store.ReadTx) (err error) {
		head, err = r.SeqHead()
		return err
	})
	t.Run("library", func(t *testing.T) {
		for _, query := range []string{"seen=new", "seen=changed", "seen=added"} {
			if p := f.libPage(t, query); *p.Total != 0 {
				t.Errorf("%s matches %v, want none", query, p.ids())
			}
		}
		var page wire.Library
		if w := f.get(t, "/api/library", &page); w.Code != http.StatusOK || len(page.Items) != 2 {
			t.Fatalf("GET /api/library = %d, %d items", w.Code, len(page.Items))
		}
		for _, it := range page.Items {
			if it.New {
				t.Errorf("%s carries new", it.ID)
			}
		}
	})
	t.Run("bootstrap", func(t *testing.T) {
		var got wire.Bootstrap
		if w := f.get(t, "/api/bootstrap", &got); w.Code != http.StatusOK || uint64(got.LastSeen.Seq) != head {
			t.Errorf("last_seen.seq = %d (%d), want the head %d", got.LastSeen.Seq, w.Code, head)
		}
	})
	t.Run("activity since=mark", func(t *testing.T) {
		if p := f.activityPage(t, "since=mark"); len(p.Items) != 0 {
			t.Errorf("rows = %v, want none above the head", kinds(&p))
		}
	})
}
