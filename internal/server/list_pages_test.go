package server

import (
	"encoding/json"
	"net/http"
	"net/url"
	"slices"
	"testing"
	"time"

	"github.com/cplieger/go/errcode"
	"github.com/cplieger/seadex-scout/internal/grablog"
	"github.com/cplieger/seadex-scout/internal/seadex"
	"github.com/cplieger/seadex-scout/internal/store"
	"github.com/cplieger/seadex-scout/internal/view"
)

// listPage is the page every List row answers, its items left raw.
type listPage struct {
	Items []struct {
		Seq  json.Number `json:"seq"`
		Kind string      `json:"kind"`
		Key  string      `json:"key"`
	} `json:"items"`
	NextCursor string `json:"next_cursor"`
	PrevCursor string `json:"prev_cursor"`
	Offset     *int64 `json:"offset"`
	Total      *int64 `json:"total"`
}

// rows are p's items as "<seq> <kind>" for the activity log and as the
// item key for Releases.
func (p *listPage) rows() []string {
	out := []string{}
	for _, it := range p.Items {
		if it.Key != "" {
			out = append(out, it.Key)
			continue
		}
		out = append(out, it.Seq.String()+" "+it.Kind)
	}
	return out
}

func (f *readsFixture) listPage(t *testing.T, path, query string) listPage {
	t.Helper()
	w := f.get(t, path+"?"+query, nil)
	var p listPage
	if w.Code != http.StatusOK || json.Unmarshal(w.Body.Bytes(), &p) != nil {
		t.Fatalf("GET %s?%s = %d %s, want a 200 page", path, query, w.Code, w.Body)
	}
	if p.Offset == nil || p.Total == nil {
		t.Fatalf("GET %s?%s answered no offset or total: %s", path, query, w.Body)
	}
	return p
}

// checkPage checks p holds want at offset of total, with a prev_cursor
// exactly when offset is above 0 and a next_cursor exactly when more follow.
func checkPage(t *testing.T, what string, p *listPage, want []string, offset, total int64) {
	t.Helper()
	if got := p.rows(); !slices.Equal(got, want) || *p.Offset != offset || *p.Total != total {
		t.Errorf("%s = %v at offset %d of %d, want %v at %d of %d", what, got, *p.Offset, *p.Total, want, offset, total)
	}
	if (p.PrevCursor != "") != (offset > 0) {
		t.Errorf("%s: prev_cursor %q at offset %d", what, p.PrevCursor, offset)
	}
	if (p.NextCursor != "") != (offset+int64(len(want)) < total) {
		t.Errorf("%s: next_cursor %q at offset %d of %d", what, p.NextCursor, offset, total)
	}
}

func refusedAs(t *testing.T, f *readsFixture, target string, code errcode.Code) {
	t.Helper()
	w := f.get(t, target, nil)
	if env := decodeEnvelope(t, w.Body); w.Code != http.StatusBadRequest || env.Code != code {
		t.Errorf("GET %s = %d %s, want 400 %s", target, w.Code, w.Body, code)
	}
}

// TestActivityListPages: the activity log is one cursor page whose cursor
// holds its place while rows commit and opens only for its own query and
// caller.
func TestActivityListPages(t *testing.T) {
	f := newReadsFixture(t)
	seedActivity(t, f)
	first := f.listPage(t, "/api/v1/activity", "limit=1")
	checkPage(t, "the first page", &first, []string{"3 grab"}, 0, 3)
	if first.NextCursor == "" {
		return
	}
	f.write(t, func(tx *store.Tx) error {
		_, err := f.rd.Grabs.Apply(tx, grablog.HistoryGrab{
			Date: readsT0.Add(time.Hour), TickStart: readsT0.Add(time.Hour), Arr: "sonarr", Copy: view.Key{Arr: "sonarr", AniListID: frieren},
			ItemID: 501, Episode: 2, GUID: "guid-c", DownloadID: "dl-c", Title: "[Best] Frieren 02", Release: "rk-best",
		})
		return err
	})
	second := f.listPage(t, "/api/v1/activity", "limit=1&cursor="+url.QueryEscape(first.NextCursor))
	checkPage(t, "the page after a commit at the head", &second, []string{"2 problem"}, 2, 4)
	third := f.listPage(t, "/api/v1/activity", "limit=1&cursor="+url.QueryEscape(second.NextCursor))
	checkPage(t, "the last page", &third, []string{"1 pass"}, 3, 4)
	back := f.listPage(t, "/api/v1/activity", "limit=1&cursor="+url.QueryEscape(third.PrevCursor))
	checkPage(t, "the page before the last", &back, []string{"2 problem"}, 2, 4)

	t.Run("a cursor opens only for its own query and caller", func(t *testing.T) {
		refusedAs(t, f, "/api/v1/activity?limit=1&kind=grab&cursor="+url.QueryEscape(first.NextCursor), "cursor_invalid")
		f.as, _ = f.creds.bearer(t, time.Time{}, "read")
		refusedAs(t, f, "/api/v1/activity?limit=1&cursor="+url.QueryEscape(first.NextCursor), "cursor_invalid")
	})
}

// TestActivityListQuery: kind is a repeated parameter of the log's kinds,
// and the old cursor parameters are unknown.
func TestActivityListQuery(t *testing.T) {
	f := newReadsFixture(t)
	seedActivity(t, f)
	for query, want := range map[string][]string{
		"kind=pass&kind=grab":              {"3 grab", "1 pass"},
		"kind=grab&kind=pass":              {"3 grab", "1 pass"},
		"kind=problem":                     {"2 problem"},
		"kind=problem&kind=problem":        {"2 problem"},
		"kind=pass&kind=problem&kind=grab": {"3 grab", "2 problem", "1 pass"},
	} {
		t.Run(query, func(t *testing.T) {
			p := f.listPage(t, "/api/v1/activity", query)
			checkPage(t, query, &p, want, 0, int64(len(want)))
		})
	}
	for _, query := range []string{
		"kind=pass&kind=problem&kind=grab&kind=other", "kind=grab,pass", "before=3.grab.1", "next=3.grab.1", "limit=201",
	} {
		t.Run(query, func(t *testing.T) { refusedAs(t, f, "/api/v1/activity?"+query, "bad_query") })
	}
	t.Run("a cursor opens under its kinds in any order", func(t *testing.T) {
		first := f.listPage(t, "/api/v1/activity", "limit=1&kind=pass&kind=grab")
		next := f.listPage(t, "/api/v1/activity", "limit=1&kind=grab&kind=pass&kind=grab&cursor="+url.QueryEscape(first.NextCursor))
		checkPage(t, "the next page under the other order", &next, []string{"1 pass"}, 1, 2)
	})
	t.Run("limit reaches 200", func(t *testing.T) {
		if p := f.listPage(t, "/api/v1/activity", "limit=200"); len(p.Items) != 3 {
			t.Errorf("limit=200 = %d rows, want 3", len(p.Items))
		}
	})
}

// TestReleasesListPages: the Releases table is one cursor page whose cursor
// holds its place while items are published and opens only for its own
// query and caller.
func TestReleasesListPages(t *testing.T) {
	f := newReadsFixture(t)
	seedReleases(t, f)
	first := f.listPage(t, "/api/v1/releases", "limit=1")
	checkPage(t, "the first page", &first, []string{"nyaa:4"}, 0, 4)
	if first.NextCursor == "" {
		return
	}
	newRel := release(6, "Nyaa", "https://nyaa.si/view/6", "[G] Show 6 - 01 (1080p).mkv", true)
	newFeedPublisher(f).publish(t, readsT0, []seadex.Entry{seedRelease, frierenRel, lookBackRel, abRel, monoRel, newRel})
	second := f.listPage(t, "/api/v1/releases", "limit=1&cursor="+url.QueryEscape(first.NextCursor))
	checkPage(t, "the page after a newer item", &second, []string{"ab:3"}, 2, 5)
	back := f.listPage(t, "/api/v1/releases", "limit=1&cursor="+url.QueryEscape(second.PrevCursor))
	checkPage(t, "the page before it", &back, []string{"nyaa:4"}, 1, 5)
	var keys []string
	for p, i := second, 0; i < 5; i++ {
		keys = append(keys, p.rows()...)
		if p.NextCursor == "" {
			break
		}
		p = f.listPage(t, "/api/v1/releases", "limit=1&cursor="+url.QueryEscape(p.NextCursor))
	}
	if want := []string{"ab:3", "nyaa:2", "nyaa:1"}; !slices.Equal(keys, want) {
		t.Errorf("the pages after the first = %v, want %v", keys, want)
	}

	t.Run("a cursor opens only for its own query and caller", func(t *testing.T) {
		refusedAs(t, f, "/api/v1/releases?limit=1&tracker=nyaa&cursor="+url.QueryEscape(first.NextCursor), "cursor_invalid")
		f.as, _ = f.creds.bearer(t, time.Time{}, "read")
		refusedAs(t, f, "/api/v1/releases?limit=1&cursor="+url.QueryEscape(first.NextCursor), "cursor_invalid")
	})
	for query, code := range map[string]errcode.Code{
		"before=" + url.QueryEscape(first.NextCursor): "bad_query",
		"after=" + url.QueryEscape(first.NextCursor):  "bad_query",
		"limit=201":      "bad_query",
		"cursor=garbage": "cursor_invalid",
	} {
		t.Run(query, func(t *testing.T) { refusedAs(t, f, "/api/v1/releases?"+query, code) })
	}
}
