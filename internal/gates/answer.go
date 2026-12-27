package gates

import (
	"context"
	"errors"
	"net/http"
	"time"

	"github.com/cplieger/animap/mapread"
	"github.com/cplieger/go/callgate"
	"github.com/cplieger/go/httpclient"
	httpclientv2 "github.com/cplieger/go/httpclient/v2"
)

// httpAnswer is the switch of SeaDex, AniList and the animap release read:
// a 429, a 503 with a Retry-After, or a status mapread reads as a rate limit
// (GitHub's 403 with X-RateLimit-Remaining 0 or a Retry-After) is Limited
// with that wait; a 502, 503 or 504 and an error with a transport cause are
// Transient; anything else, an undecodable or oversized body included, is
// OK. A status arrives as httpclient v1's error from a client, v2's from
// Wrap at headers, or mapread's from a refresh.
func httpAnswer(err error) callgate.Answer {
	var a callgate.Answer
	var retryAfter time.Duration
	var rateLimited bool
	if he, ok := errors.AsType[*httpclientv2.StatusError](err); ok {
		a.Status, retryAfter = he.Code, he.RetryAfter()
	} else if he, ok := errors.AsType[*httpclient.StatusError](err); ok {
		a.Status, retryAfter = he.Code, he.RetryAfter
	} else if me, ok := errors.AsType[*mapread.StatusError](err); ok {
		a.Status, retryAfter, rateLimited = me.Code, me.RetryAfterHint(), me.RateLimited()
	}
	_, tooLarge := errors.AsType[*httpclient.ResponseTooLargeError](err)
	switch cause := httpclientv2.CauseOf(err); {
	case a.Status == 0 && (tooLarge || errors.Is(err, context.Canceled) || cause == httpclientv2.CauseUnknown):
		a.Kind = callgate.OK
	case a.Status == 0:
		a.Kind, a.Cause = callgate.Transient, cause
	case rateLimited, a.Status == http.StatusTooManyRequests, a.Status == http.StatusServiceUnavailable && retryAfter > 0:
		a.Kind, a.RetryAfter = callgate.Limited, retryAfter
	case a.Status == http.StatusBadGateway, a.Status == http.StatusServiceUnavailable, a.Status == http.StatusGatewayTimeout:
		a.Kind = callgate.Transient
	default:
		a.Kind = callgate.OK
	}
	return a
}

// aniListAnswer is httpAnswer, with a limit that states no wait held until
// the reset budget reports once its remaining figure is 0.
func aniListAnswer(budget func() []callgate.Pool) func(error) callgate.Answer {
	return func(err error) callgate.Answer {
		a := httpAnswer(err)
		if a.Kind != callgate.Limited || a.RetryAfter > 0 || budget == nil {
			return a
		}
		if pools := budget(); len(pools) > 0 && pools[0].Remaining == 0 {
			a.Reset = pools[0].Reset
		}
		return a
	}
}
