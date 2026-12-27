package indexer

import (
	"context"
	"errors"
	"fmt"
	"net"
	"syscall"
	"testing"
	"time"

	"github.com/cplieger/go/callgate"
	"github.com/cplieger/go/httpclient"
	httpclientv2 "github.com/cplieger/go/httpclient/v2"
)

func TestGateAnswer(t *testing.T) {
	refused := &net.OpError{Op: "dial", Net: "tcp", Err: syscall.ECONNREFUSED}
	for _, tc := range []struct {
		err  error
		name string
		want callgate.Answer
	}{
		{
			name: "a 401 refuses the key, unattributed", err: &httpclient.StatusError{Code: 401},
			want: callgate.Answer{Kind: callgate.Refused, Status: 401},
		},
		{
			name: "a Torznab code 99 is OK", err: newUpstreamDocError("99", "x"),
			want: callgate.Answer{Kind: callgate.OK},
		},
		{
			name: "a Torznab code 100 refuses the key", err: newUpstreamDocError("100", "Incorrect user credentials"),
			want: callgate.Answer{Kind: callgate.Refused},
		},
		{
			name: "a Torznab code 199 refuses the key", err: fmt.Errorf("search: %w", newUpstreamDocError(" 199 ", "x")),
			want: callgate.Answer{Kind: callgate.Refused},
		},
		{
			name: "a Torznab code 200 is OK", err: newUpstreamDocError("200", "Missing parameter"),
			want: callgate.Answer{Kind: callgate.OK},
		},
		{
			name: "a Torznab code 900 is OK", err: &transientUpstreamError{err: newUpstreamDocError("900", "Unknown error")},
			want: callgate.Answer{Kind: callgate.OK},
		},
		{
			name: "an undecodable body is OK", err: &transientUpstreamError{err: errors.New("xml"), malformedBody: true},
			want: callgate.Answer{Kind: callgate.OK},
		},
		{
			name: "a body over its cap is OK", err: &httpclient.ResponseTooLargeError{Limit: upstreamMaxBytes},
			want: callgate.Answer{Kind: callgate.OK},
		},
		{
			name: "a 403 is OK", err: &httpclient.StatusError{Code: 403},
			want: callgate.Answer{Kind: callgate.OK, Status: 403},
		},
		{
			name: "a 404 is OK", err: &httpclient.StatusError{Code: 404},
			want: callgate.Answer{Kind: callgate.OK, Status: 404},
		},
		{
			name: "a 429 is Limited with its wait", err: &httpclient.StatusError{Code: 429, RetryAfter: 30 * time.Second},
			want: callgate.Answer{Kind: callgate.Limited, Status: 429, RetryAfter: 30 * time.Second},
		},
		{
			name: "a 503 with a Retry-After is Limited", err: &transientUpstreamError{err: &httpclient.StatusError{Code: 503, RetryAfter: time.Minute}},
			want: callgate.Answer{Kind: callgate.Limited, Status: 503, RetryAfter: time.Minute},
		},
		{
			name: "a 503 without one is Transient", err: &transientUpstreamError{err: &httpclient.StatusError{Code: 503}},
			want: callgate.Answer{Kind: callgate.Transient, Status: 503},
		},
		{
			name: "a 502 is Transient", err: &httpclient.StatusError{Code: 502},
			want: callgate.Answer{Kind: callgate.Transient, Status: 502},
		},
		{
			name: "a 504 is Transient", err: &httpclient.StatusError{Code: 504},
			want: callgate.Answer{Kind: callgate.Transient, Status: 504},
		},
		{
			name: "a 500 is OK", err: &httpclient.StatusError{Code: 500},
			want: callgate.Answer{Kind: callgate.OK, Status: 500},
		},
		{
			name: "a 429 at headers is Limited", err: httpclientv2.NewStatusError(429, 2*time.Minute),
			want: callgate.Answer{Kind: callgate.Limited, Status: 429, RetryAfter: 2 * time.Minute},
		},
		{
			name: "a 401 at headers refuses the key", err: httpclientv2.NewStatusError(401, 0),
			want: callgate.Answer{Kind: callgate.Refused, Status: 401},
		},
		{
			name: "a transport error is Transient with its cause", err: fmt.Errorf("search: %w", refused),
			want: callgate.Answer{Kind: callgate.Transient, Cause: httpclientv2.CauseRefused},
		},
		{
			name: "a cancelled call is OK", err: context.Canceled,
			want: callgate.Answer{Kind: callgate.OK},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := GateAnswer(tc.err); got != tc.want {
				t.Errorf("GateAnswer = %+v, want %+v", got, tc.want)
			}
		})
	}
}
