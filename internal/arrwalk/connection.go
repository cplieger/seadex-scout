package arrwalk

import (
	"context"
	"errors"
	"net/http"
	"time"

	"github.com/cplieger/arrapi/v4"
	"github.com/cplieger/arrapi/v4/radarr"
	"github.com/cplieger/arrapi/v4/sonarr"
	"github.com/cplieger/go/callgate"
	"github.com/cplieger/go/masked"
)

// ClearReserve is what a connection check keeps after its budget for the
// gate to clear a passed key's records: a check ends within its budget plus
// ClearReserve.
const ClearReserve = 2 * time.Second

// Connection is one connection check of an arr: arrapi's classified
// detection, then, only once it passed, the item list for its count. Failure
// is the failed detection's class with Reason, arrapi's check reason, zero
// for a call the gate refused; ListFailure is the list's class after a
// passed detection. AnimeIDs is Sonarr's feature flag.
type Connection struct {
	Failure     *ArrFailure
	ListFailure *ArrFailure
	Version     string
	API         arrapi.API
	Items       int
	Reason      arrapi.CheckReason
	AnimeIDs    bool
}

// Prober runs a connection test of a credential on its gate.
type Prober interface {
	Probe(ctx context.Context, credential masked.Secret, fn func(context.Context) error) (cleared bool, err error)
}

var _ Prober = (*callgate.Gate)(nil)

// CheckSonarr checks Sonarr at baseURL with key, sending through hc, as one
// Probe on g: a passed detection ends the key's wait or disable unless the
// list then has the key refused, and a failure counts nothing against it.
// The slot wait, the detection and the list share budget, and the step its
// end cuts fails as arr_timeout carrying budget. err is ctx's error once ctx
// ended, or the gate's failure to clear the key's records after a passed
// detection.
func CheckSonarr(ctx context.Context, g Prober, baseURL string, key masked.Secret, hc *http.Client, budget time.Duration) (Connection, error) {
	return check(ctx, g, key, budget, func(ctx context.Context, c *Connection) error {
		info, err := sonarr.Check(ctx, baseURL, key, sonarr.WithHTTPClient(hc))
		c.Version, c.API, c.AnimeIDs = info.Version, info.API, info.Features.AnimeIDs
		return err
	}, func(ctx context.Context) (int, error) {
		cl, err := sonarr.New(baseURL, key, sonarr.WithMaxAttempts(1), sonarr.WithHTTPClient(hc))
		if err != nil {
			return 0, err
		}
		series, err := cl.Series(ctx)
		return len(series), err
	})
}

// CheckRadarr is CheckSonarr for Radarr.
func CheckRadarr(ctx context.Context, g Prober, baseURL string, key masked.Secret, hc *http.Client, budget time.Duration) (Connection, error) {
	return check(ctx, g, key, budget, func(ctx context.Context, c *Connection) error {
		info, err := radarr.Check(ctx, baseURL, key, radarr.WithHTTPClient(hc))
		c.Version, c.API = info.Version, info.API
		return err
	}, func(ctx context.Context) (int, error) {
		cl, err := radarr.New(baseURL, key, radarr.WithMaxAttempts(1), radarr.WithHTTPClient(hc))
		if err != nil {
			return 0, err
		}
		movies, err := cl.Movies(ctx)
		return len(movies), err
	})
}

// check runs detect, then list, as one Probe of key on g within budget. A
// list failure leaves the probe passed, since the detection proved the key,
// except a refusal of the key, which fn returns so the probe clears nothing.
func check(ctx context.Context, g Prober, key masked.Secret, budget time.Duration, detect func(context.Context, *Connection) error,
	list func(context.Context) (int, error),
) (Connection, error) {
	pctx, cancel := context.WithTimeout(ctx, budget+ClearReserve)
	defer cancel()
	deadline, _ := pctx.Deadline()
	end := deadline.Add(-ClearReserve)
	var c Connection
	detected, cut := false, false
	_, err := g.Probe(pctx, key, func(ctx context.Context) error {
		fctx, stop := context.WithDeadline(ctx, end)
		defer stop()
		defer func() { cut = errors.Is(fctx.Err(), context.DeadlineExceeded) }()
		if err := detect(fctx, &c); err != nil {
			return err
		}
		detected = true
		n, err := list(fctx)
		f, failed := Classify(err)
		switch {
		case err == nil:
			c.Items = n
		case !failed:
			return err
		default:
			c.ListFailure = timed(&f, budget, errors.Is(fctx.Err(), context.DeadlineExceeded))
			if f.Code == FailureUnauthorized {
				return err
			}
		}
		return nil
	})
	switch {
	case ctx.Err() != nil:
		return Connection{}, ctx.Err()
	case err == nil, detected && c.ListFailure != nil && c.ListFailure.Code == FailureUnauthorized:
		return c, nil
	case detected:
		return Connection{}, err
	}
	f, _ := Classify(err)
	failed := Connection{Failure: timed(&f, budget, cut || errors.Is(pctx.Err(), context.DeadlineExceeded))}
	if ce, ok := errors.AsType[*arrapi.CheckError](err); ok {
		failed.Reason = ce.Reason
	}
	return failed, nil
}

// timed is f, naming budget as its deadline when f is the timeout the
// budget's end caused (cut).
func timed(f *ArrFailure, budget time.Duration, cut bool) *ArrFailure {
	if cut && f.Code == FailureTimeout {
		f.DeadlineMS = budget.Milliseconds()
	}
	return f
}
