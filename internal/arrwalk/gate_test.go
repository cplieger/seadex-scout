package arrwalk

import (
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"errors"
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/cplieger/arrapi/v4"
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
		{name: "no episode list of any series", err: fmt.Errorf("walking sonarr: %w", &episodeBudgetError{Failed: 5, Kept: 9}), want: callgate.Answer{Kind: callgate.OK}},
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
