package arrwalk

import (
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"sync"
	"testing"
	"time"

	"github.com/cplieger/arrapi/v4"
	"github.com/cplieger/arrapi/v4/sonarr"
	"github.com/cplieger/go/callgate"
	"github.com/cplieger/go/core/masked"
	"github.com/cplieger/go/httpclient/v2"
)

func TestGateAnswer(t *testing.T) {
	cases := []struct {
		err  error
		name string
		want callgate.Answer
	}{
		{name: "attributed 401", err: &arrapi.StatusError{Code: 401, Attributed: true}, want: callgate.Answer{Kind: callgate.Refused, Status: 401, Attributed: true}},
		{name: "header-less 401", err: &arrapi.StatusError{Code: 401}, want: callgate.Answer{Kind: callgate.Refused, Status: 401}},
		{name: "wrapped 401", err: fmt.Errorf("walking sonarr: %w", &arrapi.StatusError{Code: 401}), want: callgate.Answer{Kind: callgate.Refused, Status: 401}},
		{name: "403", err: &arrapi.StatusError{Code: 403, Attributed: true}, want: callgate.Answer{Kind: callgate.OK, Status: 403, Attributed: true}},
		{name: "429", err: &arrapi.StatusError{Code: 429}, want: callgate.Answer{Kind: callgate.Limited, Status: 429}},
		{name: "502", err: &arrapi.StatusError{Code: 502}, want: callgate.Answer{Kind: callgate.Transient, Status: 502}},
		{name: "attributed 503", err: &arrapi.StatusError{Code: 503, Attributed: true}, want: callgate.Answer{Kind: callgate.Transient, Status: 503, Attributed: true}},
		{name: "504", err: &arrapi.StatusError{Code: 504}, want: callgate.Answer{Kind: callgate.Transient, Status: 504}},
		{name: "500", err: &arrapi.StatusError{Code: 500}, want: callgate.Answer{Kind: callgate.OK, Status: 500}},
		{name: "408", err: &arrapi.StatusError{Code: 408}, want: callgate.Answer{Kind: callgate.OK, Status: 408}},
		{name: "404", err: &arrapi.StatusError{Code: 404}, want: callgate.Answer{Kind: callgate.OK, Status: 404}},
		{name: "429 at headers", err: httpclient.NewStatusError(429, 120*time.Second), want: callgate.Answer{Kind: callgate.Limited, Status: 429, RetryAfter: 120 * time.Second}},
		{name: "503 at headers with Retry-After", err: httpclient.NewStatusError(503, 30*time.Second), want: callgate.Answer{Kind: callgate.Limited, Status: 503, RetryAfter: 30 * time.Second}},
		{name: "503 at headers with none", err: httpclient.NewStatusError(503, 0), want: callgate.Answer{Kind: callgate.Transient, Status: 503}},
		{name: "401 at headers", err: httpclient.NewStatusError(401, 0), want: callgate.Answer{Kind: callgate.Refused, Status: 401}},
		{name: "2xx not attributed", err: fmt.Errorf("%w: %w", arrapi.ErrCommandOutcomeUnknown, &arrapi.UnsupportedAPIError{Reason: arrapi.ReasonNoVersionHeader}), want: callgate.Answer{Kind: callgate.OK, Unsure: true}},
		{name: "header-less 502 under the outcome sentinel", err: fmt.Errorf("%w: %w", arrapi.ErrCommandOutcomeUnknown, &arrapi.StatusError{Code: 502}), want: callgate.Answer{Kind: callgate.Transient, Status: 502, Unsure: true}},
		{name: "server changed", err: &arrapi.ServerChangedError{Status: &arrapi.StatusError{Code: 502}, From: "4.0.1", To: "4.0.2"}, want: callgate.Answer{Kind: callgate.OK, Status: 502}},
		{name: "unsupported", err: &arrapi.UnsupportedAPIError{Reason: arrapi.ReasonWrongApp}, want: callgate.Answer{Kind: callgate.OK}},
		{name: "decode", err: &arrapi.DecodeError{}, want: callgate.Answer{Kind: callgate.OK}},
		{name: "too large", err: &arrapi.ResponseTooLargeError{}, want: callgate.Answer{Kind: callgate.OK}},
		{name: "reset", err: resetErr(), want: callgate.Answer{Kind: callgate.Transient, Cause: httpclient.CauseReset}},
		{name: "dns", err: dnsErr(), want: callgate.Answer{Kind: callgate.Transient, Cause: httpclient.CauseDNS}},
		{name: "deadline", err: context.DeadlineExceeded, want: callgate.Answer{Kind: callgate.Transient, Cause: httpclient.CauseTimeout}},
		{name: "unnamed transport error", err: errors.New("boom"), want: callgate.Answer{Kind: callgate.Transient, Cause: httpclient.CauseUnknown}},
		{name: "no episode list of any series", err: fmt.Errorf("walking sonarr: %w", &EpisodeBudgetError{Failed: 5, Kept: 9}), want: callgate.Answer{Kind: callgate.OK}},
		{name: "canceled", err: context.Canceled, want: callgate.Answer{Kind: callgate.OK}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := GateAnswer(tc.err); got != tc.want {
				t.Errorf("GateAnswer(%v) = %+v, want %+v", tc.err, got, tc.want)
			}
		})
	}
}

func TestClassifyNotSent(t *testing.T) {
	until := time.Date(2026, 12, 14, 14, 5, 0, 0, time.UTC)
	cases := []struct {
		err  error
		name string
		want ArrFailure
	}{
		{name: "held", err: &callgate.RefusedError{Code: callgate.CodeHeld, Service: "sonarr", Until: until}, want: ArrFailure{Code: FailureNotSent, Reason: "upstream_held", Until: until}},
		{name: "cooling inside arrapi's error", err: fmt.Errorf("series: %w", &url503{err: &callgate.RefusedError{Code: callgate.CodeCooling, Until: until}}), want: ArrFailure{Code: FailureNotSent, Reason: "upstream_cooling", Until: until}},
		{name: "credential wait", err: &callgate.RefusedError{Code: callgate.CodeCredentialWait, Until: until}, want: ArrFailure{Code: FailureNotSent, Reason: "upstream_credential_wait", Until: until}},
		{name: "credential disabled", err: &callgate.RefusedError{Code: callgate.CodeCredentialDisabled}, want: ArrFailure{Code: FailureNotSent, Reason: "upstream_credential_disabled"}},
		{name: "destination refused", err: &callgate.RefusedError{Code: callgate.CodeDestinationRefused}, want: ArrFailure{Code: FailureNotSent, Reason: "destination_refused"}},
		{name: "a code no arr gate meets", err: &callgate.RefusedError{Code: callgate.CodeWriteUnclassified}, want: ArrFailure{Code: FailureNotSent, Reason: "unknown"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, ok := Classify(tc.err)
			if !ok || got != tc.want {
				t.Errorf("Classify(%v) = %+v, %v, want %+v, true", tc.err, got, ok, tc.want)
			}
		})
	}
}

// url503 stands for a transport error arrapi carries through Unwrap.
type url503 struct{ err error }

func (e *url503) Error() string { return "get: " + e.err.Error() }
func (e *url503) Unwrap() error { return e.err }

func TestClassifyCommand(t *testing.T) {
	until := time.Date(2026, 12, 14, 14, 5, 0, 0, time.UTC)
	unknownChanged := fmt.Errorf("%w: %w", arrapi.ErrCommandOutcomeUnknown, &arrapi.ServerChangedError{From: "4.0.1", To: "4.0.2"})
	cases := []struct {
		res  callgate.Result
		name string
		want ArrFailure
	}{
		{name: "2xx not attributed, changed", res: callgate.Result{Err: unknownChanged, Outcome: callgate.OutcomeUnknown}, want: ArrFailure{Code: FailureOutcomeUnknown, MayHaveRun: true}},
		{name: "2xx not attributed, unsupported", res: callgate.Result{Err: fmt.Errorf("%w: %w", arrapi.ErrCommandOutcomeUnknown, &arrapi.UnsupportedAPIError{Reason: arrapi.ReasonNoVersionHeader}), Outcome: callgate.OutcomeUnknown}, want: ArrFailure{Code: FailureOutcomeUnknown, MayHaveRun: true}},
		{name: "header-less 502 under the sentinel", res: callgate.Result{Err: fmt.Errorf("%w: %w", arrapi.ErrCommandOutcomeUnknown, &arrapi.StatusError{Code: 502}), Outcome: callgate.OutcomeUnknown}, want: ArrFailure{Code: FailureStatus, Status: 502, Transient: true, MayHaveRun: true}},
		{name: "header-less 502", res: callgate.Result{Err: &arrapi.StatusError{Code: 502, Message: "Bad Gateway"}, Outcome: callgate.OutcomeUnknown}, want: ArrFailure{Code: FailureStatus, Status: 502, Transient: true, Detail: "Bad Gateway", MayHaveRun: true}},
		{name: "attributed 502", res: callgate.Result{Err: &arrapi.StatusError{Code: 502, Attributed: true}, Outcome: callgate.OutcomeRefused}, want: ArrFailure{Code: FailureStatus, Status: 502, Transient: true}},
		{name: "status inside server changed", res: callgate.Result{Err: &arrapi.ServerChangedError{Status: &arrapi.StatusError{Code: 500}, From: "4.0.1", To: "4.0.2"}, Outcome: callgate.OutcomeRefused}, want: ArrFailure{Code: FailureChanged}},
		{name: "fresh detection unsupported", res: callgate.Result{Err: &arrapi.UnsupportedAPIError{Reason: arrapi.ReasonWrongApp, App: "Radarr"}, Outcome: callgate.OutcomeRefused}, want: ArrFailure{Code: FailureUnsupported, Reason: "wrong_app", App: "Radarr"}},
		{name: "401", res: callgate.Result{Err: &arrapi.StatusError{Code: 401}, Outcome: callgate.OutcomeRefused}, want: ArrFailure{Code: FailureUnauthorized, Status: 401}},
		{name: "dns", res: callgate.Result{Err: dnsErr(), Outcome: callgate.OutcomeRefused}, want: ArrFailure{Code: FailureUnreachable, Cause: "dns", Sentence: "The server's name leads to no address."}},
		{name: "timeout after the POST", res: callgate.Result{Err: &net.OpError{Op: "read", Err: netTimeout{}}, Outcome: callgate.OutcomeUnknown}, want: ArrFailure{Code: FailureTimeout, MayHaveRun: true}},
		{name: "timeout before the POST", res: callgate.Result{Err: context.DeadlineExceeded, Outcome: callgate.OutcomeRefused}, want: ArrFailure{Code: FailureTimeout}},
		{name: "reset after the POST", res: callgate.Result{Err: resetErr(), Outcome: callgate.OutcomeUnknown}, want: ArrFailure{Code: FailureUnreachable, Cause: "reset", MayHaveRun: true}},
		{name: "unknown cause after the POST", res: callgate.Result{Err: errors.New("boom"), Outcome: callgate.OutcomeUnknown}, want: ArrFailure{Code: FailureUnreachable, Cause: "unknown", MayHaveRun: true}},
		{name: "gate held", res: callgate.Result{Err: &callgate.RefusedError{Code: callgate.CodeHeld, Until: until}, Outcome: callgate.OutcomeRefused}, want: ArrFailure{Code: FailureNotSent, Reason: "upstream_held", Until: until}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, ok := ClassifyCommand(tc.res)
			if !ok {
				t.Fatalf("ClassifyCommand(%+v) ok = false, want true", tc.res)
			}
			if got != tc.want {
				t.Errorf("ClassifyCommand(%+v) = %+v, want %+v", tc.res, got, tc.want)
			}
		})
	}
	if _, ok := ClassifyCommand(callgate.Result{Err: context.Canceled, Outcome: callgate.OutcomeRefused}); ok {
		t.Error("ClassifyCommand(canceled) ok = true, want false")
	}
	if _, ok := ClassifyCommand(callgate.Result{Outcome: callgate.OutcomeOK}); ok {
		t.Error("ClassifyCommand(OutcomeOK) ok = true, want false")
	}
}

// TestClassifyCommandMayHaveRun is the MayHaveRun table, each rescan sent
// through an arr gate's Act over the cmdSonarr fake: the bit is Act's
// OutcomeUnknown, so a failure before the command's POST never sets it.
func TestClassifyCommandMayHaveRun(t *testing.T) {
	cases := []struct {
		fake     *cmdSonarr
		want     ArrFailure
		name     string
		deadline time.Duration
		posts    int32
	}{
		{name: "2xx with no version header", fake: &cmdSonarr{answer: answers(201, "")}, posts: 1, want: ArrFailure{Code: FailureOutcomeUnknown, MayHaveRun: true}},
		{name: "hang past the deadline after the request was read", fake: &cmdSonarr{answer: hangs}, deadline: 50 * time.Millisecond, posts: 1, want: ArrFailure{Code: FailureTimeout, MayHaveRun: true}},
		{name: "reset after the request was read", fake: &cmdSonarr{answer: resets}, posts: 1, want: ArrFailure{Code: FailureUnreachable, Cause: "reset", MayHaveRun: true}},
		{name: "hang in the fresh detection", fake: &cmdSonarr{hangDetect: true}, deadline: 50 * time.Millisecond, want: ArrFailure{Code: FailureTimeout}},
		{name: "503 with no version header", fake: &cmdSonarr{answer: answers(503, "")}, posts: 1, want: ArrFailure{Code: FailureStatus, Status: 503, Transient: true, MayHaveRun: true}},
		{name: "502 with no version header", fake: &cmdSonarr{answer: answers(502, "")}, posts: 1, want: ArrFailure{Code: FailureStatus, Status: 502, Transient: true, MayHaveRun: true}},
		{name: "504 with no version header", fake: &cmdSonarr{answer: answers(504, "")}, posts: 1, want: ArrFailure{Code: FailureStatus, Status: 504, Transient: true, MayHaveRun: true}},
		{name: "500 with no version header", fake: &cmdSonarr{answer: answers(500, "")}, posts: 1, want: ArrFailure{Code: FailureStatus, Status: 500, Transient: true}},
		{name: "408 with no version header", fake: &cmdSonarr{answer: answers(408, "")}, posts: 1, want: ArrFailure{Code: FailureStatus, Status: 408, Transient: true}},
		{name: "400 with no version header", fake: &cmdSonarr{answer: answers(400, "")}, posts: 1, want: ArrFailure{Code: FailureStatus, Status: 400}},
		{name: "404 with no version header", fake: &cmdSonarr{answer: answers(404, "")}, posts: 1, want: ArrFailure{Code: FailureStatus, Status: 404}},
		{name: "401 with no version header", fake: &cmdSonarr{answer: answers(401, "")}, posts: 1, want: ArrFailure{Code: FailureUnauthorized, Status: 401}},
		{name: "403 with no version header", fake: &cmdSonarr{answer: answers(403, "")}, posts: 1, want: ArrFailure{Code: FailureUnauthorized, Status: 403}},
		{name: "500 under another version's header", fake: &cmdSonarr{answer: answers(500, "4.0.21.1")}, posts: 1, want: ArrFailure{Code: FailureChanged}},
		{name: "fresh detection unsupported", fake: &cmdSonarr{app: "Radarr"}, want: ArrFailure{Code: FailureUnsupported, Reason: "wrong_app", App: "Radarr", Version: cmdVersion, Current: "v3"}},
		{name: "dns", fake: &cmdSonarr{fail: dnsErr()}, want: ArrFailure{Code: FailureUnreachable, Cause: "dns", Sentence: "The server's name leads to no address."}},
		{name: "refused", fake: &cmdSonarr{fail: refusedErr()}, want: ArrFailure{Code: FailureUnreachable, Cause: "refused"}},
		{name: "503 with the detection's own version header", fake: &cmdSonarr{answer: answers(503, cmdVersion)}, posts: 1, want: ArrFailure{Code: FailureStatus, Status: 503, Transient: true}},
		{name: "502 with the detection's own version header", fake: &cmdSonarr{answer: answers(502, cmdVersion)}, posts: 1, want: ArrFailure{Code: FailureStatus, Status: 502, Transient: true}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			res := rescanResult(t, newArrGate(t), tc.fake, tc.deadline)
			got, ok := ClassifyCommand(res)
			if !ok {
				t.Fatalf("ClassifyCommand(%+v) ok = false, want true", res)
			}
			if got != tc.want {
				t.Errorf("ClassifyCommand(%+v) = %+v, want %+v", res, got, tc.want)
			}
			if n := tc.fake.posts.Load(); n != tc.posts {
				t.Errorf("command POSTs = %d, want %d", n, tc.posts)
			}
		})
	}
}

func TestClassifyCommandHeldGate(t *testing.T) {
	g := newArrGate(t)
	b := g.Bind(t.Context(), masked.NewSecret("test-key"))
	_ = b.Call(t.Context(), callgate.Background, func(context.Context) error {
		return &arrapi.StatusError{Code: 429}
	})
	before := time.Now()
	fake := &cmdSonarr{answer: answers(201, cmdVersion)}
	got, ok := ClassifyCommand(rescanResult(t, g, fake, 0))
	if !ok || got.Code != FailureNotSent || got.Reason != "upstream_held" || got.MayHaveRun {
		t.Errorf("ClassifyCommand = %+v, %v, want arr_not_sent upstream_held without MayHaveRun", got, ok)
	}
	if !got.Until.After(before) {
		t.Errorf("Until = %v, want after %v", got.Until, before)
	}
	if n := fake.requests.Load(); n != 0 {
		t.Errorf("requests at the fake = %d, want 0", n)
	}
}

func TestLogAttrsNotSent(t *testing.T) {
	until := time.Date(2026, 12, 14, 14, 5, 0, 0, time.UTC)
	got := LogAttrs(Classify(&callgate.RefusedError{Code: callgate.CodeHeld, Until: until}))
	want := []any{"class", "arr_not_sent", "reason", "upstream_held", "until", until}
	if fmt.Sprint(got) != fmt.Sprint(want) {
		t.Errorf("LogAttrs = %#v, want %#v", got, want)
	}
	got = LogAttrs(Classify(&callgate.RefusedError{Code: callgate.CodeCredentialDisabled}))
	want = []any{"class", "arr_not_sent", "reason", "upstream_credential_disabled"}
	if fmt.Sprint(got) != fmt.Sprint(want) {
		t.Errorf("LogAttrs = %#v, want %#v", got, want)
	}
}

// newArrGate is an arr gate over GateAnswer whose only write is a command
// POST, as the composition root builds Sonarr's.
func newArrGate(t *testing.T) *callgate.Gate {
	t.Helper()
	dests, refused := callgate.ParseDestinations([]string{"http://sonarr.test/"})
	if refused != nil {
		t.Fatalf("ParseDestinations refused %v", refused)
	}
	g, err := callgate.New(callgate.Config{
		Service:      "sonarr",
		Classify:     GateAnswer,
		Disables:     &memDisables{},
		Destinations: dests,
		WriteOf: func(r *http.Request) (write, known bool) {
			return r.Method == http.MethodPost && r.URL.Path == "/api/v3/command", r.Method == http.MethodPost && r.URL.Path == "/api/v3/command"
		},
		Logger: slog.New(slog.DiscardHandler),
	})
	if err != nil {
		t.Fatalf("callgate.New: %v", err)
	}
	return g
}

// rescanResult sends one rescan through g's Act to f, bounded by deadline
// when one is set.
func rescanResult(t *testing.T, g *callgate.Gate, f *cmdSonarr, deadline time.Duration) callgate.Result {
	t.Helper()
	key := masked.NewSecret("test-key")
	c, err := sonarr.New("http://sonarr.test", key, sonarr.WithHTTPClient(&http.Client{Transport: g.Wrap(f)}),
		sonarr.WithMaxAttempts(1), sonarr.WithLogger(slog.New(slog.DiscardHandler)))
	if err != nil {
		t.Fatalf("sonarr.New: %v", err)
	}
	t.Cleanup(c.Close)
	ctx := t.Context()
	if deadline > 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, deadline)
		defer cancel()
	}
	return g.Bind(ctx, key).Act(ctx, callgate.Person, func(ctx context.Context) error { return c.RescanSeries(ctx, 1) })
}

// memDisables is an in-memory callgate.DisableStore over SHA-256.
type memDisables struct {
	recs map[string][]callgate.Record
	mu   sync.Mutex
}

func (m *memDisables) Disables(_ context.Context, gate string) ([]callgate.Record, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return append([]callgate.Record(nil), m.recs[gate]...), nil
}

func (m *memDisables) PutDisable(_ context.Context, gate string, r callgate.Record) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.recs == nil {
		m.recs = map[string][]callgate.Record{}
	}
	m.recs[gate] = append(m.recs[gate], r)
	return nil
}

func (m *memDisables) DeleteDisable(_ context.Context, gate, fingerprint string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	kept := m.recs[gate][:0]
	for _, r := range m.recs[gate] {
		if r.Fingerprint != fingerprint {
			kept = append(kept, r)
		}
	}
	m.recs[gate] = kept
	return nil
}

func (*memDisables) Hash(_ context.Context, credential masked.Secret) (string, error) {
	sum := sha256.Sum256([]byte(credential.Reveal()))
	return hex.EncodeToString(sum[:]), nil
}

func (m *memDisables) Verify(ctx context.Context, fingerprint string, credential masked.Secret) (bool, error) {
	h, err := m.Hash(ctx, credential)
	return subtle.ConstantTimeCompare([]byte(h), []byte(fingerprint)) == 1, err
}
