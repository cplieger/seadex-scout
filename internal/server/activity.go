package server

import (
	"context"

	"github.com/cplieger/go/httpwire"
	"github.com/cplieger/seadex-scout/internal/activity"
	"github.com/cplieger/seadex-scout/internal/arrtext"
	"github.com/cplieger/seadex-scout/internal/healthstate"
	"github.com/cplieger/seadex-scout/internal/passes"
	"github.com/cplieger/seadex-scout/internal/store"
	"github.com/cplieger/seadex-scout/internal/wire"
)

func (rd *Reads) activity(ctx context.Context, c httpwire.Call[none, wire.ActivityQuery, none, none]) (wire.Activity, error) {
	q, err := rd.activityQueryOf(&c)
	if err != nil {
		return wire.Activity{}, err
	}
	out := wire.Activity{List: httpwire.List[wire.ActivityRow]{Items: []wire.ActivityRow{}}}
	var p activity.Page
	err = rd.read(ctx, &out.Envelope, func(r *store.ReadTx) error {
		if q.SinceMark {
			mark, serr := rd.mark(r, userIDOf(ctx))
			if serr != nil {
				return serr
			}
			q.Mark = mark.Seq
		}
		var rerr error
		if p, rerr = rd.Activity.Read(r, &q); rerr != nil {
			return rerr
		}
		out.Offset, out.Total, out.Totals = int64(p.Offset), int64(p.Total), activityTotals(p.Totals)
		for i := range p.Rows {
			row, rerr := rd.activityRow(r, &p.Rows[i])
			if rerr != nil {
				return rerr
			}
			out.Items = append(out.Items, row)
		}
		return nil
	})
	if err != nil {
		return out, err
	}
	if out.NextCursor, err = rd.sealPlace(c.SealNext, placeText(p.Next())); err != nil {
		return out, err
	}
	out.PrevCursor, err = rd.sealPlace(c.SealPrev, placeText(p.Prev()))
	return out, err
}

func activityTotals(t *activity.Totals) *wire.ActivityTotals {
	if t == nil {
		return nil
	}
	return &wire.ActivityTotals{
		Grabs: wire.Count(t.Grabs), ProblemsOpen: wire.Count(t.ProblemsOpen), ProblemsEnded: wire.Count(t.ProblemsEnded), CopiesRemoved: wire.Count(t.CopiesRemoved),
	}
}

func placeText(c *activity.Cursor) []byte {
	if c == nil {
		return nil
	}
	return []byte(c.String())
}

// activityQueryOf is c's page as the activity log reads it; the binder has
// already held each field to its type and range.
func (rd *Reads) activityQueryOf(c *httpwire.Call[none, wire.ActivityQuery, none, none]) (activity.Query, error) {
	out := activity.Query{Limit: c.Limit, Backward: c.Backward, SinceMark: c.Query.Since != nil}
	for _, k := range c.Query.Kind {
		out.Kinds = append(out.Kinds, activity.Kind(k))
	}
	if c.Query.Entry != nil {
		out.Entry = int(*c.Query.Entry)
	}
	place, err := rd.placeOf(c.Position)
	if err != nil || place == nil {
		return out, err
	}
	at, err := activity.ParseCursor(string(place))
	out.At = &at
	return out, err
}

func (rd *Reads) activityRow(r *store.ReadTx, row *activity.Row) (wire.ActivityRow, error) {
	out := wire.ActivityRow{Seq: wire.FromStore[wire.StoreSeq](row.Seq)}
	switch row.Source {
	case activity.SourceRun:
		out.Kind, out.Run = wire.ActivityPass, projectRun(rd.redactor(), row.Run)
	case activity.SourceProblem:
		e := projectEpisode(rd.redactor(), row.Problem)
		out.Kind, out.Problem = wire.ActivityProblem, &e
	case activity.SourceGrab:
		if b := row.Backfill; b != nil {
			out.Kind, out.Backfill = wire.ActivityGrabBackfill, &wire.GrabBackfill{
				At: b.At, Oldest: b.Oldest, Arr: wire.Arr(b.Arr), TopID: wire.FromStore[wire.RowID](b.TopID), Count: wire.Count(b.Count),
			}
			return out, nil
		}
		g, err := rd.grab(r, row.Grab)
		if err != nil {
			return out, err
		}
		out.Kind, out.Grab = wire.ActivityGrab, &g
	}
	return out, nil
}

// passKinds are the wire's names of the stored pass kinds.
var passKinds = map[passes.Kind]wire.PassKind{
	passes.KindFull: wire.PassReconcile, passes.KindQuick: wire.PassTick, passes.KindReevaluate: wire.PassReevaluate,
	passes.KindEntry: wire.PassEntry,
}

func projectRun(red *arrtext.Redactor, rec *passes.Record) *wire.RunRow {
	f := &rec.Finish
	out := &wire.RunRow{
		Queued: rec.Queued, Started: timePtr(rec.Started), Finished: timePtr(f.At), Kind: passKinds[rec.Kind],
		Trigger: string(rec.Trigger), Outcome: wire.RunOutcome(f.Result), Phase: wire.PassPhase(rec.Phase),
		Step: wire.Count(rec.Step.N), Steps: wire.Count(rec.Step.Of), Class: f.Class,
		Reasons: f.Reasons, ID: wire.FromStore[wire.PassID](rec.ID), Judged: wire.Count(f.Counts.Judged), Changed: wire.Count(f.Counts.Changed),
		Removed: wire.Count(f.Counts.Removed), Findings: wire.Count(f.Counts.Findings), NewItems: wire.Count(f.Feed.New), Baseline: f.Baseline,
	}
	for _, d := range rec.PhaseDurations() {
		out.PhaseDurations = append(out.PhaseDurations, wire.PhaseDuration{
			Phase: wire.PassPhase(d.Phase), DurationMS: wire.Millis(d.Duration.Milliseconds()),
		})
	}
	for i := range f.Skipped {
		s := &f.Skipped[i]
		skip := wire.SkippedArr{Arr: wire.Arr(s.Arr), Reason: s.Reason}
		skip.Failure = failurePtr(red, &s.Failure)
		out.Skipped = append(out.Skipped, skip)
	}
	return out
}

func projectEpisode(red *arrtext.Redactor, e *healthstate.Episode) wire.ProblemEpisode {
	return wire.ProblemEpisode{
		Started: e.Started, Ended: timePtr(e.Ended), Component: e.Component, Arr: wire.Arr(e.Arr),
		Reason: e.Reason, Condition: string(e.Condition), Worst: wire.HealthState(e.Worst), ID: wire.FromStore[wire.RowID](e.ID),
		Failure: failurePtr(red, &e.Failure),
	}
}
