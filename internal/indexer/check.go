package indexer

import (
	"cmp"
	"context"
	"encoding/xml"
	"errors"
	"log/slog"
	"net/http"
	"net/url"

	"github.com/cplieger/go/callgate"
	"github.com/cplieger/go/core/masked"
	"github.com/cplieger/go/httpclient/v2"
	"github.com/cplieger/seadex-scout/internal/callfail"
)

// Checked is what a check of an address found: the failure class, "" where Prowlarr
// answered, httpclient's words for it, and Prowlarr's HTTP status where there was one.
type Checked struct {
	Call   callfail.Failure
	Class  string
	Status int
}

// Check asks Prowlarr at address with key what the indexer behind it can do, which asks
// no tracker, as one Probe on g. The error is ctx's, or one of g after an answer.
func Check(ctx context.Context, g *callgate.Gate, client *http.Client, scope, address string, key masked.Secret) (Checked, error) {
	gated := *client
	gated.Transport = g.Wrap(cmp.Or(client.Transport, http.DefaultTransport))
	u := &upstream{http: &gated, log: slog.New(slog.DiscardHandler), name: scope, feed: address, apiKey: key.Reveal()}
	var failed error
	_, err := g.Probe(ctx, key, func(ctx context.Context) error {
		failed = u.caps(ctx)
		return failed
	})
	switch {
	case ctx.Err() != nil && !errors.Is(ctx.Err(), context.DeadlineExceeded):
		return Checked{}, ctx.Err()
	case err == nil:
		return Checked{}, nil
	case failed == nil && !isRefused(err):
		return Checked{}, err
	}
	status, _ := statusOf(err)
	return Checked{Class: callClass(err), Call: callfail.Of(err), Status: status}, nil
}

func isRefused(err error) bool {
	_, is := errors.AsType[*callgate.RefusedError](err)
	return is
}

// caps reads the capabilities of u's indexer once.
func (u *upstream) caps(ctx context.Context) error {
	target, err := u.target(url.Values{"t": {fnCaps}})
	if err != nil {
		return err
	}
	body, err := httpclient.GetBytes(ctx, u.http, target.String(),
		httpclient.WithMaxAttempts(1), httpclient.WithHeaders(u.setHeaders), httpclient.WithMaxBodyBytes(upstreamMaxBytes), httpclient.WithLogger(u.log))
	if err != nil {
		return attemptError(err)
	}
	if err := preflightTorznab(body); err != nil {
		return &transientUpstreamError{err: err, malformedBody: true}
	}
	var root struct{ XMLName xml.Name }
	if err := xml.Unmarshal(body, &root); err == nil && root.XMLName.Local == fnCaps { //nolint:gosec,nolintlint // G709: as parseTorznab
		return nil
	}
	if doc, err := parseErrorDocument(body); err == nil {
		return doc
	}
	return &transientUpstreamError{err: errors.New("no answer of a Torznab indexer"), malformedBody: true}
}
