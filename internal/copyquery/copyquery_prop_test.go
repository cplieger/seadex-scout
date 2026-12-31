package copyquery

import (
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/cplieger/go/httpwire"
	"github.com/cplieger/go/textfold"
	"pgregory.net/rapid"
)

var (
	verdicts = []string{
		"have_best", "have_alt", "have_older_revision", "have_unlisted", "unverified",
		"unattributed", "withheld", "no_file", "not_on_seadex",
	}
	actions = []string{
		"better_release", "newer_revision", "mixed_group_manual", "unverifiable", "incomplete",
		"theoretical_best", "none_at_best", "none_filtered", "none_unobtainable", "none_not_judged",
	}
	arrCodes    = []string{"sonarr", "radarr"}
	lastChanges = []string{"added", "found", "resolved", "cleared", "verdict", "hidden", "kept"}
	titles      = []string{"Frieren", "Frieren: Beyond", "frieren 2", "Bebop", "ＢＥＢＯＰ Movie", "Haruhi", "Ａ Silent Voice"}
	groupPool   = []string{"Arid", "SubsPlease", "Vodes", "Frieren-Fans"}
	needles     = []string{"", "frie", "FRIEREN", "bebop", "12", "subs", " haru ", "zzz"}
)

func rowsGen() *rapid.Generator[[]Row] {
	return rapid.Custom(func(t *rapid.T) []Row {
		n := rapid.IntRange(0, 40).Draw(t, "n")
		seen := map[[2]any]bool{}
		var rows []Row
		for range n {
			r := Row{
				ALID:       rapid.IntRange(1, 30).Draw(t, "alid"),
				Arr:        rapid.SampledFrom(arrCodes).Draw(t, "arr"),
				Title:      rapid.SampledFrom(titles).Draw(t, "title"),
				Shape:      rapid.SampledFrom([]string{"judged", "judged", "kept", shapeHidden}).Draw(t, "shape"),
				LastChange: rapid.SampledFrom(lastChanges).Draw(t, "change"),
				AltTitles:  rapid.SliceOfN(rapid.SampledFrom(titles), 0, 2).Draw(t, "alt"),
				Groups:     rapid.SliceOfN(rapid.SampledFrom(groupPool), 0, 2).Draw(t, "groups"),
				StateSeq:   rapid.Uint64Range(1, 20).Draw(t, "seq"),
				SizeDelta:  rapid.Int64Range(-5, 5).Draw(t, "size"),
				SizeKnown:  rapid.Bool().Draw(t, "sizeKnown"),
				Baseline:   rapid.Bool().Draw(t, "baseline"),
				Special:    rapid.Bool().Draw(t, "special"),
				Monitored:  Tri(rapid.IntRange(0, 2).Draw(t, "monitored")),
				Dismissed:  rapid.Bool().Draw(t, "dismissed"),
				Ignored:    rapid.Bool().Draw(t, "ignored"),
			}
			if r.Shape != shapeHidden {
				r.Verdict = rapid.SampledFrom(verdicts).Draw(t, "verdict")
				r.Action = rapid.SampledFrom(actions).Draw(t, "action")
			}
			if k := [2]any{r.ALID, r.Arr}; !seen[k] {
				seen[k] = true
				rows = append(rows, r)
			}
		}
		return rows
	})
}

// subset leaves most filters open, so a query keeps enough rows to page.
func subset(t *rapid.T, label string, pool []string) []string {
	if rapid.Float64Range(0, 1).Draw(t, label+"Set") < 0.75 {
		return nil
	}
	return rapid.SliceOfNDistinct(rapid.SampledFrom(pool), 1, 2, rapid.ID[string]).Draw(t, label)
}

func queryGen() *rapid.Generator[Query] {
	return rapid.Custom(func(t *rapid.T) Query {
		q := Query{
			Need:      subset(t, "need", NeedGroups),
			Arr:       subset(t, "arr", arrCodes),
			Verdict:   subset(t, "verdict", verdicts),
			Action:    subset(t, "action", actions),
			Q:         httpwire.Search(rapid.SampledFrom(append(slices.Repeat([]string{""}, 8), needles...)).Draw(t, "q")),
			Mark:      rapid.Uint64Range(0, 20).Draw(t, "mark"),
			Special:   Tri(rapid.IntRange(0, 2).Draw(t, "special")),
			Monitored: Tri(rapid.IntRange(0, 2).Draw(t, "monitored")),
			Alt:       rapid.Bool().Draw(t, "alt"),
			Ignored:   rapid.Float64Range(0, 1).Draw(t, "ignored") < 0.2,
			Dismissed: rapid.Float64Range(0, 1).Draw(t, "dismissed") < 0.2,
			Hidden:    rapid.Float64Range(0, 1).Draw(t, "hidden") < 0.1,
		}
		switch rapid.IntRange(0, 7).Draw(t, "seen") {
		case 1:
			q.Seen = seenNew
		case 2:
			q.Seen = seenChanged
		case 3:
			q.Seen, q.SeenGroups = SeenGroups, rapid.SliceOfNDistinct(rapid.SampledFrom(sinceGroups), 1, 2, rapid.ID[string]).Draw(t, "since")
		}
		if rapid.Float64Range(0, 1).Draw(t, "hasChanges") < 0.2 {
			q.Changes, q.HasChanges = rapid.Uint64Range(1, 20).Draw(t, "changes"), true
		}
		if rapid.Bool().Draw(t, "sorted") {
			q.Sort = Sort{Column: rapid.SampledFrom([]string{"title", "arr", "verdict", "action", "size", "change", "special"}).Draw(t, "column"), Desc: rapid.Bool().Draw(t, "desc")}
		}
		return q
	})
}

type key struct {
	arr  string
	alid int
}

func keyOf(r *Row) key { return key{r.Arr, r.ALID} }

func keys(rows []Row) []key {
	out := make([]key, len(rows))
	for i := range rows {
		out[i] = keyOf(&rows[i])
	}
	return out
}

func TestMatchIsSubsetInOrder(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		rows, q := rowsGen().Draw(t, "rows"), queryGen().Draw(t, "q")
		got := match(rows, &q)
		in := map[key]bool{}
		for _, k := range keys(rows) {
			in[k] = true
		}
		for _, k := range keys(got) {
			if !in[k] {
				t.Fatalf("Match kept %v, which is not in its input", k)
			}
		}
		less := compare(&q)
		for i := 1; i < len(got); i++ {
			if less(&got[i-1], &got[i]) >= 0 {
				t.Fatalf("Match rows %d and %d out of order: %v then %v", i-1, i, keyOf(&got[i-1]), keyOf(&got[i]))
			}
		}
	})
}

func TestMatchIsIdempotent(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		rows, q := rowsGen().Draw(t, "rows"), queryGen().Draw(t, "q")
		once := match(rows, &q)
		if twice := match(once, &q); !slices.Equal(keys(twice), keys(once)) {
			t.Fatalf("Match twice = %v, once = %v", keys(twice), keys(once))
		}
	})
}

// seen=new alone keeps exactly the copies above the mark, not
// baseline, last change found, not held, not hidden.
func TestSeenNewExcludesBaseline(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		rows := rowsGen().Draw(t, "rows")
		q := Query{Seen: seenNew, Mark: rapid.Uint64Range(0, 20).Draw(t, "mark")}
		kept := map[key]bool{}
		for _, k := range keys(match(rows, &q)) {
			kept[k] = true
		}
		for i := range rows {
			r := &rows[i]
			want := !r.Baseline && r.StateSeq > q.Mark && r.LastChange == "found" && !r.Ignored && !r.Dismissed && r.Shape != shapeHidden
			if kept[keyOf(r)] != want {
				t.Fatalf("seen=new at mark %d keeps %+v = %v, want %v", q.Mark, *r, kept[keyOf(r)], want)
			}
		}
	})
}

func TestHeldCopiesLeaveEveryNeedGroup(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		rows, q := rowsGen().Draw(t, "rows"), queryGen().Draw(t, "q")
		q.Need = rapid.SliceOfNDistinct(rapid.SampledFrom(NeedGroups), 1, 4, rapid.ID[string]).Draw(t, "need")
		for _, r := range match(rows, &q) {
			if r.Ignored || r.Dismissed || r.Shape == shapeHidden {
				t.Fatalf("need=%v kept a held or hidden copy %+v", q.Need, r)
			}
		}
	})
}

// facetValues is the rail's groups and their values, written apart from
// the package so the facet property checks Count against Match.
var facetValues = map[string][]string{
	FacetNeed: NeedGroups, FacetVerdict: verdicts, FacetAction: actions, FacetArr: arrCodes,
	FacetSeen:    append([]string{seenNew, seenChanged}, sinceGroups...),
	FacetSpecial: {"1", "0"}, FacetMonitored: {"1", "0"},
	FacetIgnored: {"1"}, FacetDismissed: {"1"}, FacetHidden: {"1"},
}

func tri(v string) Tri {
	if v == "1" {
		return triYes
	}
	return triNo
}

func withFacet(q Query, group, v string) Query {
	switch group {
	case FacetNeed:
		q.Need = []string{v}
	case FacetVerdict:
		q.Verdict = []string{v}
	case FacetAction:
		q.Action = []string{v}
	case FacetArr:
		q.Arr = []string{v}
	case FacetSeen:
		q.Seen, q.SeenGroups = v, nil
		if v != seenNew && v != seenChanged {
			q.Seen, q.SeenGroups = SeenGroups, []string{v}
		}
	case FacetSpecial:
		q.Special = tri(v)
	case FacetMonitored:
		q.Monitored = tri(v)
	case FacetIgnored:
		q.Ignored = true
	case FacetDismissed:
		q.Dismissed = true
	case FacetHidden:
		q.Hidden = true
	}
	return q
}

func TestFacetsCountTheirOwnURL(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		rows, q := rowsGen().Draw(t, "rows"), queryGen().Draw(t, "q")
		c := Count(rows, &q)
		if c.Matched != len(match(rows, &q)) {
			t.Fatalf("Matched = %d, want %d", c.Matched, len(match(rows, &q)))
		}
		var counted int
		for i := range rows {
			if rows[i].Shape != shapeHidden {
				counted++
			}
		}
		if c.Total != counted {
			t.Fatalf("Total = %d, want the %d copies the matcher does not hide", c.Total, counted)
		}
		for group, values := range facetValues {
			if len(c.Facets[group]) != len(values) {
				t.Fatalf("facets[%s] = %v, want one count per value of %v", group, c.Facets[group], values)
			}
			for _, v := range values {
				fq := withFacet(q, group, v)
				if want := len(match(rows, &fq)); c.Facets[group][v] != want {
					t.Fatalf("facets[%s][%s] = %d, want %d", group, v, c.Facets[group][v], want)
				}
			}
		}
	})
}

func TestTextRank(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		rows, q := rowsGen().Draw(t, "rows"), queryGen().Draw(t, "q")
		q.Sort = Sort{}
		q.Q = rapid.SampledFrom([]httpwire.Search{"frie", "bebop", "12", "7"}).Draw(t, "needle")
		rank := func(r *Row) int {
			switch {
			case strconv.Itoa(r.ALID) == string(q.Q):
				return 0
			case strings.HasPrefix(textfold.Fold(r.Title), string(q.Q)):
				return 1
			}
			return 2
		}
		got := match(rows, &q)
		for i := 1; i < len(got); i++ {
			if rank(&got[i-1]) > rank(&got[i]) {
				t.Fatalf("q=%q ranks %v (%d) before %v (%d)", q.Q, keyOf(&got[i-1]), rank(&got[i-1]), keyOf(&got[i]), rank(&got[i]))
			}
		}
	})
}

func TestPagesWalkTheMatch(t *testing.T) {
	walks := 0
	defer func() {
		if walks == 0 {
			t.Error("no generated match spanned two pages")
		}
	}()
	rapid.Check(t, func(t *rapid.T) {
		rows, q := rowsGen().Draw(t, "rows"), queryGen().Draw(t, "q")
		if rapid.Bool().Draw(t, "open") {
			q = Query{Sort: q.Sort, Need: q.Need, Mark: q.Mark}
		}
		limit := rapid.IntRange(1, 7).Draw(t, "limit")
		all := match(rows, &q)
		var walked []Row
		var at *Row
		for {
			page, offset, _ := Page(rows, &q, at, false, limit)
			if offset != len(walked) {
				t.Fatalf("forward offset = %d, want %d", offset, len(walked))
			}
			if len(page) > limit || (len(page) == 0 && len(walked) < len(all)) {
				t.Fatalf("forward page of %d rows at offset %d of %d, limit %d", len(page), offset, len(all), limit)
			}
			if len(page) > 0 && offset > 0 {
				back, boff, _ := Page(rows, &q, &page[0], true, limit)
				lo := max(0, offset-limit)
				if boff != lo || !slices.Equal(keys(back), keys(all[lo:offset])) {
					t.Fatalf("backward from offset %d = %v at %d, want %v at %d", offset, keys(back), boff, keys(all[lo:offset]), lo)
				}
			}
			walked = append(walked, page...)
			if len(page) == 0 || len(walked) == len(all) {
				break
			}
			at = &walked[len(walked)-1]
		}
		if len(all) > limit {
			walks++
		}
		if !slices.Equal(keys(walked), keys(all)) {
			t.Fatalf("pages walked %v, want %v", keys(walked), keys(all))
		}
		if last, off, _ := Page(rows, &q, nil, true, limit); len(all) > 0 && off+len(last) != len(all) {
			t.Fatalf("backward from the end = %d rows at %d, want the page ending at %d", len(last), off, len(all))
		}
	})
}
