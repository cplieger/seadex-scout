package indexer

import (
	"context"
	"errors"
	"net/http"
	"time"

	"github.com/cplieger/go/callgate"
	"github.com/cplieger/go/httpclient"
	httpclientv2 "github.com/cplieger/go/httpclient/v2"
)

// GateAnswer is a Prowlarr scope gate's switch (its Config.Classify): a 401,
// or a Torznab error document whose code is 100 to 199 (the protocol's
// credential errors), refuses the key unattributed, since the scout cannot
// tell Prowlarr's answer from a proxy's; a 429, or a 503 with a Retry-After,
// is Limited; a 502, 503 or 504 and a transport error are Transient; any
// other document, an undecodable or oversized body, a 403 and every other
// status are OK.
func GateAnswer(err error) callgate.Answer {
	if doc, ok := errors.AsType[*upstreamDocError](err); ok {
		if doc.codeNum >= 100 && doc.codeNum < 200 {
			return callgate.Answer{Kind: callgate.Refused}
		}
		return callgate.Answer{Kind: callgate.OK}
	}
	if te, ok := errors.AsType[*transientUpstreamError](err); ok && te.malformedBody {
		return callgate.Answer{Kind: callgate.OK}
	}
	status, retryAfter := statusOf(err)
	a := callgate.Answer{Status: status}
	_, tooLarge := errors.AsType[*httpclient.ResponseTooLargeError](err)
	switch {
	case a.Status == 0 && (tooLarge || errors.Is(err, context.Canceled)):
		a.Kind = callgate.OK
	case a.Status == 0:
		a.Kind, a.Cause = callgate.Transient, httpclientv2.CauseOf(err)
	case a.Status == http.StatusUnauthorized:
		a.Kind = callgate.Refused
	case a.Status == http.StatusTooManyRequests, a.Status == http.StatusServiceUnavailable && retryAfter > 0:
		a.Kind, a.RetryAfter = callgate.Limited, retryAfter
	case a.Status == http.StatusBadGateway, a.Status == http.StatusServiceUnavailable, a.Status == http.StatusGatewayTimeout:
		a.Kind = callgate.Transient
	default:
		a.Kind = callgate.OK
	}
	return a
}

// statusOf is err's HTTP status and Retry-After from either httpclient
// major's StatusError, 0 for an error that carries no status.
func statusOf(err error) (int, time.Duration) {
	if he, ok := errors.AsType[*httpclientv2.StatusError](err); ok {
		return he.Code, he.RetryAfter()
	}
	if he, ok := errors.AsType[*httpclient.StatusError](err); ok {
		return he.Code, he.RetryAfter
	}
	return 0, 0
}
