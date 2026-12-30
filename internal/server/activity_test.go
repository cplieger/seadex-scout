package server

import (
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/cplieger/go/core/errcode"
	"github.com/cplieger/seadex-scout/internal/arrwalk"
	"github.com/cplieger/seadex-scout/internal/grablog"
	"github.com/cplieger/seadex-scout/internal/passes"
	"github.com/cplieger/seadex-scout/internal/store"
	"github.com/cplieger/seadex-scout/internal/triage"
	"github.com/cplieger/seadex-scout/internal/wire"
)

// passkeySentinel stands for a tracker passkey an arr quotes in an error;
// no configured secret names it, so only the URL cut keeps it off the wire.
const passkeySentinel = "PASSKEY-SENTINEL-7f3a"

// leakyFailure is a Sonarr 500 whose message quotes a tracker feed URL.
func leakyFailure() *arrwalk.ArrFailure {
	return &arrwalk.ArrFailure{
		Code: arrwalk.FailureStatus, Status: 500, Transient: true,
		Detail: "indexer failed: https://tracker.example/rss/" + passkeySentinel + "/feed",
	}
}

const cutDetail = "indexer failed: https://tracker.example…"

// seedActivity stores a full check that skipped Sonarr on a failed walk and
// removed two copies, three minutes ago, and a quick check that removed one,
// two minutes ago; Sonarr says of a grab a minute ago.
func seedActivity(t *testing.T, f *readsFixture) {
	t.Helper()
	f.write(t, func(tx *store.Tx) error {
		for _, rec := range []passes.Record{
			{
				ID: 1, Kind: passes.KindFull,
				At: readsT0.Add(-3 * time.Minute), Result: passes.ResultDegraded, Reasons: []string{"walk-failed"},
				Skipped: []passes.Skip{{Arr: "sonarr", Reason: "walk-failed", Failure: *leakyFailure()}},
				Counts:  passes.Counts{Judged: 5, Changed: 1, Removed: 2, Findings: 1}, Feed: passes.FeedCounts{New: 3},
			},
			{ID: 2, Kind: passes.KindQuick, At: readsT0.Add(-2 * time.Minute), Result: passes.ResultOK, Counts: passes.Counts{Removed: 1}},
		} {
			rec.Trigger, rec.Queued, rec.Started = passes.SourceTimer, readsT0.Add(-5*time.Minute), readsT0.Add(-5*time.Minute)
			if _, err := f.rd.Runs.Finish(tx, &rec); err != nil {
				return err
			}
		}
		return nil
	})
	f.rd.Grabs.Heard("sonarr", []grablog.Download{frierenGrab(3, readsT0.Add(-time.Minute))})
}

// frierenGrab is Sonarr's history record id of a grab of Frieren at at.
func frierenGrab(id int, at time.Time) grablog.Download {
	return grablog.Download{
		RecordID: id, At: at, GrabbedAt: at, State: grablog.Grabbed, Copy: frierenKey, Item: 501,
		GUID: fmt.Sprint("guid-", id), DownloadID: fmt.Sprint("dl-", id), Title: "[Best] Frieren\u202e", Release: "rk-best",
	}
}

func (f *readsFixture) activityPage(t *testing.T, query string) wire.Activity {
	t.Helper()
	var p wire.Activity
	if w := f.get(t, "/api/activity?"+query, &p); w.Code != http.StatusOK {
		t.Fatalf("GET /api/activity?%s = %d %s", query, w.Code, w.Body)
	}
	return p
}

func kinds(p *wire.Activity) []string {
	out := make([]string, 0, len(p.Items))
	for _, r := range p.Items {
		switch {
		case r.Run != nil:
			out = append(out, fmt.Sprintf("%s %d", r.Kind, r.Run.ID))
		case r.Grab != nil:
			out = append(out, fmt.Sprintf("%s %s", r.Kind, r.Grab.ID))
		}
	}
	return out
}

// allActivity are seedActivity's rows, newest first.
var allActivity = []string{"grab sonarr-3", "pass 2", "pass 1"}

func TestActivityRead(t *testing.T) {
	f := newReadsFixture(t)
	seedActivity(t, f)
	p := f.activityPage(t, "")
	t.Run("newest first", func(t *testing.T) {
		if got, want := kinds(&p), allActivity; !slices.Equal(got, want) {
			t.Fatalf("rows = %v, want %v", got, want)
		}
		if p.NextCursor != "" || p.Totals != nil {
			t.Errorf("next = %q, totals = %+v; want neither on one page without since", p.NextCursor, p.Totals)
		}
	})
	if len(p.Items) != 3 {
		return
	}
	t.Run("the run row", func(t *testing.T) {
		r := p.Items[2].Run
		if r == nil || r.Kind != wire.PassReconcile || r.Trigger != "timer" || r.Outcome != wire.RunDegraded {
			t.Fatalf("run = %+v", r)
		}
		if r.Judged != 5 || r.Changed != 1 || r.Removed != 2 || r.Findings != 1 || r.NewItems != 3 {
			t.Errorf("counts = %+v", r)
		}
		if len(r.Skipped) != 1 || r.Skipped[0].Arr != wire.ArrSonarr || r.Skipped[0].Failure == nil {
			t.Fatalf("skipped = %+v", r.Skipped)
		}
		if d := r.Skipped[0].Failure.Detail; d != cutDetail {
			t.Errorf("skipped failure detail = %q, want %q", d, cutDetail)
		}
	})
	t.Run("the grab row is the wire's grab", func(t *testing.T) {
		g := p.Items[0].Grab
		if g == nil || g.State != wire.GrabGrabbed || g.Title != "[Best] Frieren " || g.ALID != frieren || g.Item != 501 ||
			g.Arr != wire.ArrSonarr || g.Source != wire.SourceArr || !g.InProgress || g.At == nil || !g.At.Equal(readsT0.Add(-time.Minute)) {
			t.Errorf("grab = %+v", g)
		}
	})
	t.Run("no passkey crosses", func(t *testing.T) {
		w := f.get(t, "/api/activity", nil)
		if strings.Contains(w.Body.String(), passkeySentinel) {
			t.Errorf("the answer carries the passkey: %s", w.Body)
		}
	})
}

func TestActivityPagingAndKinds(t *testing.T) {
	f := newReadsFixture(t)
	seedActivity(t, f)
	t.Run("limit=1 walks every row once", func(t *testing.T) {
		var got []string
		p := f.activityPage(t, "limit=1")
		for i := 0; ; i++ {
			got = append(got, kinds(&p)...)
			if p.NextCursor == "" || i > 3 {
				break
			}
			p = f.activityPage(t, "limit=1&cursor="+url.QueryEscape(p.NextCursor))
		}
		if want := allActivity; !slices.Equal(got, want) {
			t.Errorf("pages = %v, want %v", got, want)
		}
	})
	for query, want := range map[string][]string{
		"kind=pass":              allActivity[1:],
		"kind=grab":              allActivity[:1],
		"kind=grab&kind=pass":    allActivity,
		"entry=154587":           allActivity[:1],
		"entry=7":                {},
		"entry=154587&kind=pass": {},
	} {
		t.Run(query, func(t *testing.T) {
			p := f.activityPage(t, query)
			if got := kinds(&p); !slices.Equal(got, want) {
				t.Errorf("rows = %v, want %v", got, want)
			}
		})
	}
}

func TestActivitySinceMark(t *testing.T) {
	f := newReadsFixture(t)
	seedLibrary(t, f)
	seedActivity(t, f)
	f.write(t, func(tx *store.Tx) error {
		_, err := f.rd.Triage.MarkSeen(tx, f.creds.ownerVisit(), 1, readsT0.Add(-150*time.Second))
		return err
	})
	p := f.activityPage(t, "since=mark")
	t.Run("only the rows after the owner's mark", func(t *testing.T) {
		if got, want := kinds(&p), allActivity[:2]; !slices.Equal(got, want) {
			t.Errorf("rows = %v, want %v", got, want)
		}
	})
	t.Run("the totals after the mark", func(t *testing.T) {
		want := wire.ActivityTotals{Grabs: 1, CopiesRemoved: 1}
		if p.Totals == nil || *p.Totals != want {
			t.Errorf("totals = %+v, want %+v", p.Totals, want)
		}
	})
	t.Run("another user's mark is not the owner's", func(t *testing.T) {
		f.write(t, func(tx *store.Tx) error {
			_, err := f.rd.Triage.MarkSeen(tx, triage.Visitor{ID: "someone else"}, 3, readsT0)
			return err
		})
		if p := f.activityPage(t, "since=mark"); len(p.Items) != 2 {
			t.Errorf("rows = %v, want the two after the owner's mark", kinds(&p))
		}
	})
}

func TestActivityRefusals(t *testing.T) {
	f := newReadsFixture(t)
	seedActivity(t, f)
	for query, code := range map[string]errcode.Code{
		"cursor=garbage": wire.CodeCursorInvalid,
		"limit=0":        wire.CodeBadQuery,
		"kind=runs":      wire.CodeBadQuery,
		"kind=problem":   wire.CodeBadQuery,
		"kind=pass,":     wire.CodeBadQuery,
		"since=always":   wire.CodeBadQuery,
		"entry=0":        wire.CodeBadQuery,
		"page=2":         wire.CodeBadQuery,
	} {
		t.Run(query, func(t *testing.T) {
			w := f.get(t, "/api/activity?"+query, nil)
			if w.Code != http.StatusBadRequest {
				t.Fatalf("= %d %s, want 400", w.Code, w.Body)
			}
			if env := decodeEnvelope(t, w.Body); env.Code != code {
				t.Errorf("code = %s, want %s", env.Code, code)
			}
		})
	}
}

func TestProjectRunKinds(t *testing.T) {
	for kind, want := range map[passes.Kind]wire.PassKind{
		passes.KindFull:       "reconcile",
		passes.KindQuick:      "tick",
		passes.KindReevaluate: "reevaluate",
		passes.KindEntry:      "entry",
	} {
		t.Run(string(kind), func(t *testing.T) {
			if got := projectRun(nil, &passes.Record{Kind: kind}).Kind; got != want {
				t.Errorf("a %s run's wire kind = %q, want %q", kind, got, want)
			}
		})
	}
}
