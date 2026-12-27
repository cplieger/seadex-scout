package server

import (
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/cplieger/go/errcode"
	"github.com/cplieger/seadex-scout/internal/activity"
	"github.com/cplieger/seadex-scout/internal/arrwalk"
	"github.com/cplieger/seadex-scout/internal/grablog"
	"github.com/cplieger/seadex-scout/internal/healthstate"
	"github.com/cplieger/seadex-scout/internal/passes"
	"github.com/cplieger/seadex-scout/internal/store"
	"github.com/cplieger/seadex-scout/internal/view"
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

// seedActivity commits, seq 1 to 3: a full check that skipped Sonarr on a
// failed walk and removed two copies; Sonarr's walk failing, which opens its
// problem episode; and a grab record.
func seedActivity(t *testing.T, f *readsFixture) {
	t.Helper()
	f.write(t, func(tx *store.Tx) error {
		rec := passes.Record{Queued: readsT0, Started: readsT0, Kind: passes.KindFull, Trigger: passes.SourceTimer, Phase: passes.PhaseStarted, ID: 1}
		if err := f.rd.Runs.Begin(tx, &rec); err != nil {
			return err
		}
		rec.Finish = passes.Finish{
			At: readsT0.Add(time.Minute), Result: passes.ResultDegraded, Reasons: []string{"walk-failed"},
			Skipped: []passes.Skip{{Arr: "sonarr", Reason: "walk-failed", Failure: *leakyFailure()}},
			Counts:  passes.Counts{Judged: 5, Changed: 1, Removed: 2, Findings: 1}, Feed: passes.FeedCounts{New: 3},
		}
		_, err := f.rd.Runs.Finish(tx, &rec)
		return err
	})
	f.write(t, func(tx *store.Tx) error {
		_, err := f.rd.Health.ObserveArr(tx, "sonarr", healthstate.ArrFacts{Configured: true, Walk: healthstate.WalkFailed}, leakyFailure(), readsT0)
		return err
	})
	f.write(t, func(tx *store.Tx) error {
		_, err := f.rd.Grabs.Apply(tx, grablog.HistoryGrab{
			Date: readsT0, TickStart: readsT0, Arr: "sonarr", Copy: view.Key{Arr: "sonarr", AniListID: frieren}, ItemID: 501,
			Episode: 1, GUID: "guid-a", DownloadID: "dl-a", Title: "[Best] Frieren\u202e", Release: "rk-best",
		})
		return err
	})
}

func (f *readsFixture) activityPage(t *testing.T, query string) wire.Activity {
	t.Helper()
	var p wire.Activity
	if w := f.get(t, "/api/v1/activity?"+query, &p); w.Code != http.StatusOK {
		t.Fatalf("GET /api/v1/activity?%s = %d %s", query, w.Code, w.Body)
	}
	return p
}

func kinds(p *wire.Activity) []string {
	out := make([]string, 0, len(p.Items))
	for _, r := range p.Items {
		out = append(out, fmt.Sprintf("%d %s", r.Seq, r.Kind))
	}
	return out
}

func TestActivityRead(t *testing.T) {
	f := newReadsFixture(t)
	seedActivity(t, f)
	p := f.activityPage(t, "")
	t.Run("newest first, one row per source", func(t *testing.T) {
		if got, want := kinds(&p), []string{"3 grab", "2 problem", "1 pass"}; !slices.Equal(got, want) {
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
	t.Run("the problem row carries its failure cut to the host", func(t *testing.T) {
		e := p.Items[1].Problem
		if e == nil || e.Component != "arr:sonarr" || e.Worst != wire.HealthFailing || e.Ended != nil || e.Failure == nil {
			t.Fatalf("problem = %+v", e)
		}
		if e.Failure.Code != wire.ArrStatus || e.Failure.Status != 500 || e.Failure.Detail != cutDetail {
			t.Errorf("failure = %+v", e.Failure)
		}
	})
	t.Run("the grab row is the wire's grab record", func(t *testing.T) {
		g := p.Items[0].Grab
		if g == nil || g.State != wire.GrabState(grablog.Grabbed) || g.Title != "[Best] Frieren " || g.ALID != frieren {
			t.Errorf("grab = %+v", g)
		}
	})
	t.Run("no passkey crosses", func(t *testing.T) {
		w := f.get(t, "/api/v1/activity", nil)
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
		if want := []string{"3 grab", "2 problem", "1 pass"}; !slices.Equal(got, want) {
			t.Errorf("pages = %v, want %v", got, want)
		}
	})
	for query, want := range map[string][]string{
		"kind=pass":              {"1 pass"},
		"kind=problem":           {"2 problem"},
		"kind=grab":              {"3 grab"},
		"kind=grab&kind=pass":    {"3 grab", "1 pass"},
		"entry=154587":           {"3 grab"},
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
	seedActivity(t, f)
	f.write(t, func(tx *store.Tx) error {
		_, err := f.rd.Triage.MarkSeen(tx, ownerKey(), 1, readsT0)
		return err
	})
	p := f.activityPage(t, "since=mark")
	t.Run("only the rows above the owner's mark", func(t *testing.T) {
		if got, want := kinds(&p), []string{"3 grab", "2 problem"}; !slices.Equal(got, want) {
			t.Errorf("rows = %v, want %v", got, want)
		}
	})
	t.Run("the totals above the mark", func(t *testing.T) {
		want := wire.ActivityTotals{Grabs: 1, ProblemsOpen: 1}
		if p.Totals == nil || *p.Totals != want {
			t.Errorf("totals = %+v, want %+v", p.Totals, want)
		}
	})
	t.Run("another user's mark is not the owner's", func(t *testing.T) {
		f.write(t, func(tx *store.Tx) error {
			_, err := f.rd.Triage.MarkSeen(tx, "someone else", 3, readsT0)
			return err
		})
		if p := f.activityPage(t, "since=mark"); len(p.Items) != 2 {
			t.Errorf("rows = %v, want the two above the owner's mark", kinds(&p))
		}
	})
}

// TestActivityFoldsAFirstRead seeds, at seq 4, a first read's one baseline
// record of Frieren and its summary, under an owner's mark at 0.
func TestActivityFoldsAFirstRead(t *testing.T) {
	f := newReadsFixture(t)
	seedActivity(t, f)
	at, oldest := readsT0.Add(time.Hour), readsT0.Add(-60*24*time.Hour)
	var top uint64
	f.write(t, func(tx *store.Tx) (err error) {
		if _, err = f.rd.Triage.MarkSeen(tx, ownerKey(), 0, readsT0); err != nil {
			return err
		}
		top, err = f.rd.Grabs.Apply(tx, grablog.HistoryGrab{
			Date: oldest, TickStart: at, Arr: "sonarr", Copy: view.Key{Arr: "sonarr", AniListID: frieren}, ItemID: 501,
			Episode: 2, GUID: "guid-b", DownloadID: "dl-b", Title: "[Best] Frieren 02", FirstRead: true,
		})
		return err
	})
	*f.folds = []activity.Backfill{{At: at, Oldest: oldest, Arr: "sonarr", Seq: 4, TopID: top, Count: 1}}

	p := f.activityPage(t, "")
	t.Run("the head answers the read as one grab_backfill row", func(t *testing.T) {
		if got, want := kinds(&p), []string{"4 grab_backfill", "3 grab", "2 problem", "1 pass"}; !slices.Equal(got, want) {
			t.Fatalf("rows = %v, want %v", got, want)
		}
		r := p.Items[0]
		want := wire.GrabBackfill{At: at, Oldest: oldest, Arr: wire.ArrSonarr, TopID: wire.RowID(top), Count: 1}
		if r.Grab != nil || r.Backfill == nil || *r.Backfill != want {
			t.Errorf("row = grab %+v, backfill %+v; want no grab and backfill %+v", r.Grab, r.Backfill, want)
		}
	})
	t.Run("limit=1 continues below the row", func(t *testing.T) {
		first := f.activityPage(t, "limit=1")
		next := f.activityPage(t, "limit=1&cursor="+url.QueryEscape(first.NextCursor))
		if got, want := append(kinds(&first), kinds(&next)...), []string{"4 grab_backfill", "3 grab"}; !slices.Equal(got, want) {
			t.Errorf("rows = %v, want %v", got, want)
		}
	})
	for query, want := range map[string][]string{
		"kind=grab":                      {"4 grab_backfill", "3 grab"},
		"entry=154587":                   {"4 grab", "3 grab"},
		"since=mark":                     {"3 grab", "2 problem", "1 pass"},
		"since=mark&kind=grab":           {"3 grab"},
		"since=mark&entry=154587":        {"3 grab"},
		"kind=grab&entry=154587":         {"4 grab", "3 grab"},
		"kind=problem&kind=pass&limit=5": {"2 problem", "1 pass"},
	} {
		t.Run(query, func(t *testing.T) {
			p := f.activityPage(t, query)
			if got := kinds(&p); !slices.Equal(got, want) {
				t.Errorf("rows = %v, want %v", got, want)
			}
		})
	}
}

func TestActivityRefusals(t *testing.T) {
	f := newReadsFixture(t)
	seedActivity(t, f)
	for query, code := range map[string]errcode.Code{
		"cursor=garbage": wire.CodeCursorInvalid,
		"limit=0":        wire.CodeBadQuery,
		"kind=runs":      wire.CodeBadQuery,
		"kind=pass,":     wire.CodeBadQuery,
		"since=always":   wire.CodeBadQuery,
		"entry=0":        wire.CodeBadQuery,
		"page=2":         wire.CodeBadQuery,
	} {
		t.Run(query, func(t *testing.T) {
			w := f.get(t, "/api/v1/activity?"+query, nil)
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
