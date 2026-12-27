package indexer

import (
	"net/http"
	"net/url"
	"strings"

	"github.com/cplieger/go/httpserver/v3"
	"github.com/cplieger/seadex-scout/internal/telemetry"
)

// RequestSink takes one record per Torznab request serve answers. Record
// is called on the request path, so it must not block.
type RequestSink interface {
	Record(r *telemetry.Request)
}

// startRecord is r's record before serve decides anything: its time,
// function, class, terms and client, answered until a path says otherwise.
func (ix *Indexer) startRecord(r *http.Request, q url.Values) telemetry.Request {
	return telemetry.Request{
		At:       ix.now(),
		Function: functionOf(q),
		Class:    requesterOf(q).class(),
		Outcome:  telemetry.OutcomeAnswered,
		Query:    logParam(q.Get("q")),
		Season:   logParam(q.Get("season")),
		Episode:  logParam(q.Get("ep")),
		Client:   ix.clientIP(r),
	}
}

// clientIP is r's caller resolved over the trusted proxies, the one answer
// the request log, the refusal lines and the request record carry.
func (ix *Indexer) clientIP(r *http.Request) string {
	return httpserver.ClientIP(r, ix.trusted...)
}

// finishRecord hands rec to the sink with its duration. A request whose
// handler did not return panicked, and is recorded as a fault.
func (ix *Indexer) finishRecord(rec *telemetry.Request, returned bool) {
	if ix.requests == nil {
		return
	}
	if !returned {
		rec.Outcome, rec.Reason = telemetry.OutcomeFault, telemetry.ReasonPanic
	}
	rec.Duration = ix.now().Sub(rec.At)
	ix.requests.Record(rec)
}

func reject(rec *telemetry.Request, reason string) {
	rec.Outcome, rec.Reason = telemetry.OutcomeRejected, reason
}

// functionOf is what q asks for; isFeedRequest decides RSS against search.
func functionOf(q url.Values) telemetry.Function {
	switch {
	case isCaps(q):
		return telemetry.FunctionCaps
	case isFeedRequest(q):
		return telemetry.FunctionRSS
	default:
		return telemetry.FunctionSearch
	}
}

func isCaps(q url.Values) bool { return strings.EqualFold(strings.TrimSpace(q.Get("t")), "caps") }

func (r requester) class() telemetry.Class {
	switch r {
	case requesterTV:
		return telemetry.ClassTV
	case requesterMovies:
		return telemetry.ClassMovies
	default:
		return telemetry.ClassNone
	}
}
