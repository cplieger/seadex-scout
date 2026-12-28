package scout

import (
	"context"
	"errors"
	"time"

	"github.com/cplieger/seadex-scout/internal/arrwalk"
	"github.com/cplieger/seadex-scout/internal/passes"
	"github.com/cplieger/seadex-scout/internal/store"
)

// SkipReason is why a full check skipped an arr.
type SkipReason string

// The skip reasons, as the run row records them.
const (
	SkipWalkFailed SkipReason = "walk-failed"
	SkipWalkEmpty  SkipReason = "walk-empty"
	// SkipSettingsUnreadable skips every arr while the settings the arr walk
	// is built from cannot be read.
	SkipSettingsUnreadable SkipReason = "settings-unreadable"
)

// SkippedArr is one arr a pass skipped: its stored library rows and its
// copies stand. Failure is set for SkipWalkFailed.
type SkippedArr struct {
	Arr     string
	Reason  SkipReason
	Failure arrwalk.ArrFailure
}

// Report is what one pass did, for its run row.
type Report struct {
	// Reason is a failed pass's run reason when the scout knows it:
	// passes.ReasonStoreCorrupt when its publish met a corrupt row.
	Reason string
	// Degraded is a healthy pass's degraded reason, which the executor
	// writes only when the pass stored no finish of its own; "" for a clean
	// pass.
	Degraded string
	Skipped  []SkippedArr
	// Failed reports an unhealthy pass; the executor answers it as not OK.
	Failed bool
	// Reevaluate reports a pass a settings save overtook (State.Overtaken):
	// a re-evaluate judges the stored inputs under the saved settings.
	Reevaluate bool
}

// Run runs one pass of req's kind; its publish writes req's finish. Until a full check has published in this
// process, a quick check runs a full check in its place, at most
// reconcileRetryLatch times: a quick check judges against a stored library
// only a full check's walk refreshes, and publishes nothing before one.
func (s *Scout) Run(ctx context.Context, req passes.Request) Report {
	s.beginFetch()
	s.req, s.saveErr, s.degraded, s.overtaken = req, nil, "", false
	defer func() { s.req = passes.Request{} }()
	kind := req.Kind
	s.fetchAt = time.Time{}
	if kind != passes.KindReevaluate {
		s.fetchAt = s.now()
	}
	var rep Report
	switch {
	case kind == passes.KindReevaluate:
		req.Follow(passes.PipelineReevaluate)
		rep.Failed = !s.reevaluate(ctx)
	case kind == passes.KindEntry:
		req.Follow(passes.PipelineEntry)
		rep.Failed = !s.recheck(ctx, req.AniListIDs)
	case kind == passes.KindQuick && !s.reconcileRetryDue():
		req.Follow(passes.PipelineQuick)
		rep.Failed = !s.tick(ctx)
	default:
		req.Follow(passes.PipelineFull)
		s.skipped = nil
		rep.Failed = !s.reconcileCounted(ctx)
		rep.Skipped = append(rep.Skipped, s.skipped...)
	}
	switch {
	case s.overtaken:
		rep.Degraded, rep.Reevaluate = passes.ReasonSettingsChanged, true
	case !rep.Failed:
		rep.Degraded = s.degraded
	case errors.Is(s.saveErr, store.ErrDamaged):
		rep.Reason = passes.ReasonStoreCorrupt
	}
	return rep
}

// reevaluate judges every stored copy from the stored inputs, rebuilds the
// feed from them with no harvest, and publishes both with no input, judging
// inside the publish under the policy its transaction holds: it fetches
// nothing, so an entry whose title the memo does not hold is kept. It
// reports whether the publish committed; with no stored catalogue it
// publishes nothing and is degraded.
func (s *Scout) reevaluate(ctx context.Context) bool {
	st, err := s.load(ctx)
	if err != nil {
		if ctx.Err() == nil {
			s.warnUnlogged("stored state not read; re-evaluate skipped", err)
		}
		return false
	}
	if len(st.StoredCatalogue) == 0 {
		s.log.Warn("no stored catalogue; re-evaluate skipped")
		s.degraded = reasonNoStoredCatalogue
		return true
	}
	in := &storedInputs{catalogue: st.StoredCatalogue, library: &st.Library, memo: st.Memo, cache: &st.Mapping}
	if st.SeadexFailures > 0 {
		in.staleAt = st.StoredCatalogueAt
	}
	st.KeepInputs = true
	st.Finish = s.finishOf(passes.ResultOK, "")
	st.Finish.Compared = true
	st.Finish.Counts = passes.Counts{Items: len(st.Library.Items), Specials: specialsUnread(st.Library.Items)}
	var out judged
	st.Judge = func(ctx context.Context, r *store.ReadTx, pol *Policy, att *State) (err error) {
		if out, err = s.judgeStored(ctx, r, pol, in); err != nil {
			return err
		}
		att.Judgement, att.Feed = out.j, out.feed
		att.Finish.Counts.Judged, att.Finish.Counts.Findings = len(out.j.Copies), len(out.findings)
		return nil
	}
	saved := s.publish(ctx, &st, nil)
	s.logComplete("re-evaluate complete", "library_items", len(st.Library.Items), "findings", len(out.findings))
	return saved
}

// logComplete logs a pass's completion line, unless a save overtook the
// pass and its publish judged nothing.
func (s *Scout) logComplete(msg string, attrs ...any) {
	if !s.overtaken {
		s.log.Info(msg, attrs...)
	}
}

// reasonNoStoredCatalogue degrades a re-evaluate that had no stored
// catalogue to judge against.
const reasonNoStoredCatalogue = "no-stored-catalogue"
