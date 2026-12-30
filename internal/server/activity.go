package server

import (
	"cmp"
	"context"

	"github.com/cplieger/go/httpwire"
	"github.com/cplieger/seadex-scout/internal/activity"
	"github.com/cplieger/seadex-scout/internal/arrtext"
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
	err = rd.read(ctx, &out.Envelope, func(r *store.ReadTx) (err error) {
		if c.Query.Since != nil {
			mark, merr := rd.Triage.Visit(r, visitorOf(ctx))
			if merr != nil {
				return merr
			}
			// Before the first mark nothing reads as new.
			q.Since = new(cmp.Or(mark.At, rd.now()))
		}
		p, err = rd.Activity.Read(r, &q)
		return err
	})
	if err != nil {
		return out, err
	}
	out.Offset, out.Total = int64(p.Offset), int64(p.Total)
	if p.Totals != nil {
		out.Totals = &wire.ActivityTotals{Grabs: wire.Count(p.Totals.Grabs), CopiesRemoved: wire.Count(p.Totals.CopiesRemoved)}
	}
	for i := range p.Rows {
		out.Items = append(out.Items, rd.activityRow(&p.Rows[i]))
	}
	if out.NextCursor, err = sealPlace(c.SealNext, placeText(p.Next())); err != nil {
		return out, err
	}
	out.PrevCursor, err = sealPlace(c.SealPrev, placeText(p.Prev()))
	return out, err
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
	out := activity.Query{Limit: c.Limit}
	for _, k := range c.Query.Kind {
		out.Kinds = append(out.Kinds, activity.Kind(k))
	}
	if c.Query.Entry != nil {
		out.Entry = int(*c.Query.Entry)
	}
	place, backward, err := openPlace(rd, c)
	if err != nil || place == nil {
		return out, err
	}
	out.Backward = backward
	at, err := activity.ParseCursor(string(place))
	out.At = &at
	return out, err
}

func (rd *Reads) activityRow(row *activity.Row) wire.ActivityRow {
	if row.Run != nil {
		return wire.ActivityRow{Kind: wire.ActivityPass, Run: projectRun(rd.redactor(), row.Run)}
	}
	return wire.ActivityRow{Kind: wire.ActivityGrab, Grab: new(projectGrab(rd.redactor(), row.Grab))}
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
