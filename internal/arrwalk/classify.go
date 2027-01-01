package arrwalk

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"slices"
	"time"

	"github.com/cplieger/arrapi/v4"
	"github.com/cplieger/go/callgate"
	"github.com/cplieger/go/httpclient/v2"
	"github.com/cplieger/seadex-scout/internal/logattr"
)

// FailureCode names the one class of a failed arr call.
type FailureCode string

// The failure classes. FailureNotSent is a call that sent nothing: the arr's gate
// refused it, or the arr has no usable API key.
const (
	FailureChanged        FailureCode = "arr_changed"
	FailureUnsupported    FailureCode = "arr_unsupported"
	FailureUnauthorized   FailureCode = "arr_unauthorized"
	FailureStatus         FailureCode = "arr_status"
	FailureBadAnswer      FailureCode = "arr_bad_answer"
	FailureTimeout        FailureCode = "arr_timeout"
	FailureUnreachable    FailureCode = "arr_unreachable"
	FailureEpisodesFailed FailureCode = "arr_episodes_failed"
	FailureNotSent        FailureCode = "arr_not_sent"
)

// ArrFailure is a classified arr failure. Status is set for FailureUnauthorized and
// FailureStatus, Transient for FailureStatus, Cause (httpclient's cause name) for
// FailureUnreachable, Reason with App, Version and Current for FailureUnsupported, Reason
// and Until for FailureNotSent, and Failed and Kept for FailureEpisodesFailed. DeadlineMS
// is the caller's to set on a FailureTimeout when its own deadline passed.
type ArrFailure struct {
	Until   time.Time   `json:"until,omitzero"`
	Code    FailureCode `json:"code"`
	Reason  string      `json:"reason,omitempty"`
	App     string      `json:"app,omitempty"`
	Version string      `json:"version,omitempty"`
	Current string      `json:"current,omitempty"`
	// Detail is the arr's own message with the API key redacted
	// (TestClassifyDetailHoldsNoKey), for a 403 and FailureStatus, or the scheme and host
	// a refused redirect leads to.
	Detail string `json:"detail,omitempty"`
	Cause  string `json:"cause,omitempty"`
	// Sentence is httpclient's where it says more than the other fields do (Says).
	Sentence   string `json:"sentence,omitempty"`
	Status     int    `json:"status,omitempty"`
	DeadlineMS int64  `json:"deadline_ms,omitempty"`
	Failed     int    `json:"failed,omitempty"`
	Kept       int    `json:"kept,omitempty"`
	Transient  bool   `json:"transient,omitempty"`
}

// passing are the causes that an arr most often gives for some minutes only.
var passing = []string{httpclient.CauseDNS.String(), httpclient.CauseRefused.String(), httpclient.CauseReset.String()}

// Unanswered reports a failure that passes by itself most often, as while the arr starts or was
// just updated, so that nobody has to do anything yet. Any other one needs somebody at once.
func (f *ArrFailure) Unanswered() bool {
	switch f.Code {
	case FailureTimeout, FailureChanged:
		return true
	case FailureUnreachable:
		return slices.Contains(passing, f.Cause)
	case FailureStatus:
		return away(f.Status)
	case FailureNotSent:
		return f.heldBack()
	case FailureUnsupported, FailureUnauthorized, FailureBadAnswer, FailureEpisodesFailed:
	}
	return false
}

// Late reports an answer that took longer than somebody waits, which an arr that is there all the
// time gives too, such as for a long list. Any other Unanswered failure means that the arr was away
// for a moment, which can be shorter than anybody looks.
func (f *ArrFailure) Late() bool {
	return f.Code == FailureTimeout || f.Code == FailureStatus && late(f.Status)
}

// late reports the status of a proxy whose arr took too long.
func late(status int) bool { return status == http.StatusGatewayTimeout }

// away reports a status of an arr that starts, or of a proxy whose arr does not answer.
func away(status int) bool {
	return status == http.StatusBadGateway || status == http.StatusServiceUnavailable || status == http.StatusGatewayTimeout
}

// heldBack reports that the arr's gate did not send the call because those before it failed.
func (f *ArrFailure) heldBack() bool {
	return f.Code == FailureNotSent && (f.Reason == string(callgate.CodeHeld) || f.Reason == string(callgate.CodeCooling))
}

// Because is f, or last, why the calls before it failed, for one that was only held back.
func (f *ArrFailure) Because(last *ArrFailure) *ArrFailure {
	if last != nil && f.heldBack() {
		return last
	}
	return f
}

// OfKey reports that the arr refuses the API key, or that it is sent no more for that.
func (f *ArrFailure) OfKey() bool {
	return f.Code == FailureUnauthorized ||
		f.Code == FailureNotSent && (f.Reason == string(callgate.CodeCredentialWait) || f.Reason == string(callgate.CodeCredentialDisabled))
}

// Redact makes arr-written text fit to store. The composition root hands
// its held Redactor's Text (internal/arrtext) to every table that stores
// such text, so a secret an arr's reply quotes never sits outside its seal.
type Redact func(string) string

// Redacted is f with the arr's own words through redact: Detail, the arr's
// message, and App, Version and Current, which the arr reports about
// itself. Code, Reason and Cause are the classifier's own names
// (TestRedactedTakesEveryArrText).
func (f *ArrFailure) Redacted(redact Redact) ArrFailure {
	g := *f
	g.Detail, g.App, g.Version, g.Current = redact(g.Detail), redact(g.App), redact(g.Version), redact(g.Current)
	return g
}

// Says is httpclient's sentence for the failure, "" for one that is not of the call
// itself, such as an arr whose version is not supported.
func (f *ArrFailure) Says() string {
	switch {
	case f.Sentence != "":
		return f.Sentence
	case f.Code == FailureUnauthorized, f.Code == FailureStatus:
		return httpclient.NewStatusError(f.Status, 0).Describe()
	case f.Code == FailureTimeout:
		return httpclient.CauseTimeout.Describe()
	case f.Code != FailureUnreachable:
		return ""
	case f.Cause == causeRedirect:
		return httpclient.RedirectNotAllowed.Describe()
	}
	var c httpclient.Cause
	if err := c.UnmarshalText([]byte(f.Cause)); err != nil {
		c = httpclient.CauseUnknown
	}
	return c.Describe()
}

// SameClass reports whether f and g are one kind of failure: a new Detail, Sentence or
// Until alone is not a change.
func (f *ArrFailure) SameClass(g *ArrFailure) bool {
	a, b := *f, *g
	a.Detail, b.Detail, a.Sentence, b.Sentence, a.Until, b.Until = "", "", "", "", time.Time{}, time.Time{}
	return a == b
}

// episodeBudgetError is a Sonarr walk stopped by its own episode reads: Failed
// of its Kept series failed, reaching the walk's failure budget or every kept
// series. It wraps no arr error; each series' own read failure is logged.
type episodeBudgetError struct {
	Failed int
	Kept   int
}

func (e *episodeBudgetError) Error() string {
	if e.Failed >= episodeFailureBudget {
		return fmt.Sprintf("episode fetches: %d of %d kept series failed, hitting the walk failure budget of %d", e.Failed, e.Kept, episodeFailureBudget)
	}
	return fmt.Sprintf("episode fetches: all %d kept series failed", e.Failed)
}

// LogAttrs is the one builder of an arr-fault diagnostics line's attributes,
// from the result of the classifier the call itself used: class, then status,
// cause, leads_to, reason, until, failed and kept, each only when
// set, and none when ok is false. It classifies nothing, and leads_to is its
// only text of a server.
func LogAttrs(f ArrFailure, ok bool) []any { //nolint:gocritic // by value, so LogAttrs(Classify(err)) passes the classifier's results as returned
	if !ok {
		return nil
	}
	attrs := []any{"class", string(f.Code)}
	if f.Status != 0 {
		attrs = append(attrs, "status", f.Status)
	}
	switch {
	case f.Cause != "":
		attrs = append(attrs, "cause", f.Cause)
	case f.Code == FailureTimeout:
		attrs = append(attrs, "cause", httpclient.CauseTimeout.String())
	}
	if f.Cause == causeRedirect {
		attrs = append(attrs, "leads_to", logattr.Text(f.Detail))
	}
	if f.Code == FailureUnsupported || f.Code == FailureNotSent {
		attrs = append(attrs, "reason", f.Reason)
	}
	if !f.Until.IsZero() {
		attrs = append(attrs, "until", f.Until)
	}
	if f.Code == FailureEpisodesFailed {
		attrs = append(attrs, "failed", f.Failed, "kept", f.Kept)
	}
	return attrs
}

// unsupportedReasons names arrapi's UnsupportedReason values; any other value
// is "unknown", since arrapi may add reasons.
var unsupportedReasons = map[arrapi.UnsupportedReason]string{
	arrapi.ReasonV5Unreachable:      "v5_unreachable",
	arrapi.ReasonUnsupportedVersion: "unsupported_version",
	arrapi.ReasonUnknownGeneration:  "unknown_generation",
	arrapi.ReasonWrongApp:           "wrong_app",
	arrapi.ReasonNotAPI:             "not_api",
	arrapi.ReasonNoVersionHeader:    "no_version_header",
}

// notSentReasons are the refusals an arr gate gives, each with its code by
// name; any other refusal is "unknown", a fault in the app's build.
var notSentReasons = []struct {
	sentinel error
	reason   string
}{
	{callgate.ErrHeld, string(callgate.CodeHeld)},
	{callgate.ErrCooling, string(callgate.CodeCooling)},
	{callgate.ErrCredentialWait, string(callgate.CodeCredentialWait)},
	{callgate.ErrCredentialDisabled, string(callgate.CodeCredentialDisabled)},
	{callgate.ErrDestinationRefused, string(callgate.CodeDestinationRefused)},
}

// errNoFilePayload is a movie that Radarr says has a file and sends none of.
var errNoFilePayload = errors.New("arrwalk: the movie has a file and the answer holds none")

// causeRedirect is a server that sent the call on to another address, as a
// sign-in page in front of the arr does.
const causeRedirect = "redirect"

// reasonKeyMissing is why nothing was sent to an arr without a usable API key.
const reasonKeyMissing = "key_missing"

// notSentReason is refused's reason by the sentinel it matches.
func notSentReason(refused *callgate.RefusedError) (string, bool) {
	for _, r := range notSentReasons {
		if errors.Is(refused, r.sentinel) {
			return r.reason, true
		}
	}
	return "unknown", false
}

// Classify names a failed arr call. ok is false for a nil error and for a
// cancelled context, which the caller records and shows nothing for.
func Classify(err error) (f ArrFailure, ok bool) {
	if err == nil || errors.Is(err, context.Canceled) {
		return ArrFailure{}, false
	}
	if errors.Is(err, errNoFilePayload) {
		return ArrFailure{Code: FailureBadAnswer}, true
	}
	if errors.Is(err, ErrNoKey) {
		return ArrFailure{Code: FailureNotSent, Reason: reasonKeyMissing}, true
	}
	if e, ok := errors.AsType[*episodeBudgetError](err); ok {
		return ArrFailure{Code: FailureEpisodesFailed, Failed: e.Failed, Kept: e.Kept}, true
	}
	if e, ok := errors.AsType[*callgate.RefusedError](err); ok {
		reason, known := notSentReason(e)
		if !known {
			slog.Error("arr.gate.code_unknown", "detail", "an arr gate refused a call with a code no arr gate gives", "code", string(e.Code))
		}
		return ArrFailure{Code: FailureNotSent, Reason: reason, Until: e.Until}, true
	}
	if f, ok := classifyArrapi(err); ok {
		return f, true
	}
	return classifyTransport(err), true
}

// classifyArrapi names one of arrapi's own error types, in this order:
// a ServerChangedError first, because it unwraps to the StatusError it
// carries and errors.As walks depth-first.
func classifyArrapi(err error) (ArrFailure, bool) {
	if _, ok := errors.AsType[*arrapi.ServerChangedError](err); ok {
		return ArrFailure{Code: FailureChanged}, true
	}
	if e, ok := errors.AsType[*arrapi.UnsupportedAPIError](err); ok {
		reason, known := unsupportedReasons[e.Reason]
		if !known {
			reason = "unknown"
		}
		return ArrFailure{Code: FailureUnsupported, Reason: reason, App: e.App, Version: e.Version, Current: e.Current}, true
	}
	if e, ok := errors.AsType[*arrapi.StatusError](err); ok {
		switch e.Code {
		case http.StatusUnauthorized:
			return ArrFailure{Code: FailureUnauthorized, Status: e.Code}, true
		case http.StatusForbidden:
			return ArrFailure{Code: FailureUnauthorized, Status: e.Code, Detail: e.Message}, true
		}
		return ArrFailure{Code: FailureStatus, Status: e.Code, Transient: e.IsTransient(), Detail: e.Message}, true
	}
	if _, ok := errors.AsType[*arrapi.DecodeError](err); ok {
		return ArrFailure{Code: FailureBadAnswer}, true
	}
	if _, ok := errors.AsType[*arrapi.ResponseTooLargeError](err); ok {
		return ArrFailure{Code: FailureBadAnswer, Sentence: httpclient.CauseTooLarge.Describe()}, true
	}
	if e, ok := errors.AsType[*arrapi.RedirectRefusedError](err); ok {
		return ArrFailure{Code: FailureUnreachable, Cause: causeRedirect, Detail: e.Origin}, true
	}
	return ArrFailure{}, false
}

// classifyTransport names an error arrapi did not type by its httpclient cause. A
// capped body is a bad answer, as arrapi's own ResponseTooLargeError is.
func classifyTransport(err error) ArrFailure {
	cause, says := httpclient.CauseOf(err), httpclient.Describe(err)
	if cause == httpclient.CauseTooLarge {
		return ArrFailure{Code: FailureBadAnswer, Sentence: says}
	}
	if says == cause.Describe() {
		says = ""
	}
	if cause == httpclient.CauseTimeout {
		return ArrFailure{Code: FailureTimeout, Sentence: says}
	}
	return ArrFailure{Code: FailureUnreachable, Cause: cause.String(), Sentence: says}
}

// answered reports an error of an arr that did answer, though its answer
// could not be used.
func answered(err error) bool {
	_, unsupported := errors.AsType[*arrapi.UnsupportedAPIError](err)
	_, undecoded := errors.AsType[*arrapi.DecodeError](err)
	_, tooLarge := errors.AsType[*arrapi.ResponseTooLargeError](err)
	_, episodes := errors.AsType[*episodeBudgetError](err)
	return unsupported || undecoded || tooLarge || episodes || isTorn(err)
}

// GateAnswer is the arr gate's switch (its Config.Classify): a 401 is
// Refused; a 429, or a 503 with a Retry-After, is Limited on the whole gate; a
// 502, 503 or 504 is Transient, attributed as arrapi attributes it;
// a transport error is Transient with its cause; anything else, a 403 or a
// walk that got its series but not their episodes included, is OK. ErrCommandOutcomeUnknown sets Unsure.
func GateAnswer(err error) callgate.Answer {
	a := callgate.Answer{Unsure: errors.Is(err, arrapi.ErrCommandOutcomeUnknown)}
	var retryAfter time.Duration
	var attributed bool
	change, changed := errors.AsType[*arrapi.ServerChangedError](err)
	if changed && change.Status != nil {
		a.Status = change.Status.Code // the answer says that a command did not run, and nothing of the arr's health
	} else if ae, ok := errors.AsType[*arrapi.StatusError](err); ok && !changed {
		a.Status, attributed, retryAfter = ae.Code, ae.Attributed, ae.RetryAfterHint()
	} else if he, ok := errors.AsType[*httpclient.StatusError](err); ok {
		a.Status, retryAfter = he.Code, he.RetryAfter()
	}
	switch {
	case changed, a.Status == 0 && (answered(err) || errors.Is(err, context.Canceled)):
		a.Kind = callgate.OK
	case a.Status == 0:
		a.Kind, a.Cause = callgate.Transient, httpclient.CauseOf(err)
	case a.Status == http.StatusUnauthorized:
		a.Kind = callgate.Refused
	case a.Status == http.StatusTooManyRequests, a.Status == http.StatusServiceUnavailable && retryAfter > 0:
		a.Kind, a.RetryAfter = callgate.Limited, retryAfter
	case away(a.Status):
		a.Kind, a.Attributed = callgate.Transient, attributed
	default:
		a.Kind = callgate.OK
	}
	return a
}
