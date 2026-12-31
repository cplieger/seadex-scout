package server

import (
	"github.com/cplieger/seadex-scout/internal/arrtext"
	"github.com/cplieger/seadex-scout/internal/arrwalk"
	"github.com/cplieger/seadex-scout/internal/wire"
)

// wireFailure is the one builder of a wire.ArrFailure. It copies only the
// fields f's class carries on the wire, the arr's own words (Detail and the
// app and version strings) through r.Text, and MayHaveRun on an arr_status
// alone.
// ok is false for a code with no wire class, such as outcome_unknown, an
// envelope code.
func wireFailure(r *arrtext.Redactor, f *arrwalk.ArrFailure) (wire.ArrFailure, bool) {
	switch f.Code {
	case arrwalk.FailureChanged:
		return wire.ArrFailure{Code: wire.ArrChanged}, true
	case arrwalk.FailureUnsupported:
		return wire.ArrFailure{
			Code: wire.ArrUnsupported, Reason: wire.ArrFailureReason(f.Reason), App: r.Text(f.App),
			Version: r.Text(f.Version), Current: r.Text(f.Current),
		}, true
	case arrwalk.FailureUnauthorized:
		return wire.ArrFailure{Code: wire.ArrUnauthorized, Sentence: f.Says(), Status: wire.SafeInt(f.Status), Detail: r.Text(f.Detail)}, true
	case arrwalk.FailureStatus:
		return wire.ArrFailure{
			Code: wire.ArrStatus, Sentence: f.Says(), Status: wire.SafeInt(f.Status), Transient: f.Transient, MayHaveRun: f.MayHaveRun, Detail: r.Text(f.Detail),
		}, true
	case arrwalk.FailureBadAnswer:
		return wire.ArrFailure{Code: wire.ArrBadAnswer, Sentence: f.Says()}, true
	case arrwalk.FailureTimeout:
		return wire.ArrFailure{Code: wire.ArrTimeout, Sentence: f.Says(), DeadlineMS: wire.Millis(f.DeadlineMS)}, true
	case arrwalk.FailureUnreachable:
		return wire.ArrFailure{Code: wire.ArrUnreachable, Cause: wire.UnreachableCause(f.Cause), Sentence: f.Says(), Detail: r.Text(f.Detail)}, true
	case arrwalk.FailureEpisodesFailed:
		return wire.ArrFailure{Code: wire.ArrEpisodesFailed, Failed: wire.Count(f.Failed), Kept: wire.Count(f.Kept)}, true
	case arrwalk.FailureNotSent:
		return wire.ArrFailure{Code: wire.ArrNotSent, Reason: wire.ArrFailureReason(f.Reason), Until: f.Until}, true
	case arrwalk.FailureOutcomeUnknown:
	}
	return wire.ArrFailure{}, false
}

// failurePtr is f through wireFailure, or nil for no failure or one with no
// wire class.
func failurePtr(r *arrtext.Redactor, f *arrwalk.ArrFailure) *wire.ArrFailure {
	w, ok := wireFailure(r, f)
	if !ok {
		return nil
	}
	return &w
}
