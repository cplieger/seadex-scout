package server

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/cplieger/arrapi/v4"
	"github.com/cplieger/go/errcode"
	"github.com/cplieger/go/httpserver/v3"
	"github.com/cplieger/go/httpwire"
	"github.com/cplieger/go/masked"
	"github.com/cplieger/seadex-scout/internal/arrtext"
	"github.com/cplieger/seadex-scout/internal/arrwalk"
	"github.com/cplieger/seadex-scout/internal/logattr"
	"github.com/cplieger/seadex-scout/internal/settings"
	"github.com/cplieger/seadex-scout/internal/wire"
	"github.com/cplieger/seadex-scout/internal/wirespec"
)

// ArrTarget is an arr's saved URL and API key, read together: a test is
// decided on its URL and sends its key, so a save landing between the two
// never sends a new key to an old URL.
type ArrTarget struct {
	// Key is the arr's API key, zero while none is set.
	Key masked.Secret
	Arr string
	// URL is the URL the arr's gate sends to, "" while none is saved.
	URL string
}

// ConnectionTester runs an arr's connection test with its API key.
type ConnectionTester interface {
	// Saved is arr's saved URL and key now.
	Saved(arr string) ArrTarget
	// TestConnection checks saved's arr at address with saved's key within
	// budget, as arrwalk's checks do. At saved's URL, while it is still
	// saved, it runs as the arr gate's Probe. err is ctx's error once ctx
	// ended, or a fault the check could not report.
	TestConnection(ctx context.Context, saved ArrTarget, address string, budget time.Duration) (arrwalk.Connection, error)
}

// testsPerArr spaces an arr's connection tests: one per 10 seconds.
var testsPerArr = httpserver.KeyedRate{Burst: 1, Interval: 10 * time.Second, MaxKeys: 16}

// testBudget is a connection test's budget: with arrwalk.ClearReserve it
// ends before routeWriteTimeout, so a check its end cuts is still answered.
const testBudget = 25 * time.Second

// connectionRoutes is settings.test_connection.
type connectionRoutes struct {
	rd     *Reads
	tester ConnectionTester
	limit  *httpserver.KeyedRateLimiter
	// person decides a person-only action of the request's row.
	person func(ctx context.Context, action string) error
	log    *slog.Logger
}

func newConnectionRoutes(rd *Reads, tester ConnectionTester, person func(context.Context, string) error, log *slog.Logger) *connectionRoutes {
	limit, err := httpserver.NewKeyedRateLimiter(testsPerArr)
	if err != nil {
		panic(err) // testsPerArr is a constant within KeyedRate's bounds
	}
	return &connectionRoutes{rd: rd, tester: tester, limit: limit, person: person, log: log}
}

func (cr *connectionRoutes) test(ctx context.Context, c httpwire.Call[wire.ConnectionParams, none, wire.ConnectionTest, none]) (wire.ConnectionCheck, error) {
	arr := string(c.Params.Arr)
	saved := cr.tester.Saved(arr)
	target := saved.URL
	if c.Body.URL != "" {
		candidate, err := settings.ArrURL(c.Body.URL)
		if err != nil {
			return wire.ConnectionCheck{}, &httpwire.Error{
				Code: wire.CodeSettingsInvalid, Message: "url is not a URL a save accepts",
				Fields: []errcode.Field{{Path: "url", Code: errcode.FieldMalformed}},
			}
		}
		// A person may send the key to an address a save of theirs could
		// move it to anyway; a key may not.
		if candidate != saved.URL {
			if err := cr.person(ctx, wirespec.PersonSecretRetarget); err != nil {
				return wire.ConnectionCheck{}, onURL(err)
			}
		}
		target = candidate
	}
	if target == "" {
		return wire.ConnectionCheck{}, &httpwire.Error{Code: wire.CodeNotFound, Message: "no URL is saved for this arr and none was sent"}
	}
	if saved.Key.IsZero() {
		return wire.ConnectionCheck{}, keyUnset(arr)
	}
	if wait, ok := cr.limit.Take(arr); !ok {
		return wire.ConnectionCheck{}, &httpwire.Error{Code: wire.CodeCooldownActive, Message: "this arr was tested in the last 10 seconds", RetryAfter: max(wait, time.Second)}
	}
	if err := cr.logTest(ctx, arr, target, target == saved.URL); err != nil {
		return wire.ConnectionCheck{}, fmt.Errorf("connection test of %s: the line before the send: %w", arr, err)
	}
	conn, err := cr.tester.TestConnection(ctx, saved, target, testBudget)
	if err != nil {
		return wire.ConnectionCheck{}, err
	}
	return projectConnection(cr.rd.redactor(), c.Params.Arr, &conn)
}

// logTest writes a test's line before anything is sent and whatever the
// log's level, since it is the one trace of where the arr's key went; a line
// that cannot be written sends nothing. A host label or port can still spell
// a secret the Redactor holds, so a rendering holding one names no address.
func (cr *connectionRoutes) logTest(ctx context.Context, arr, address string, saved bool) error {
	r := slog.NewRecord(cr.rd.now(), slog.LevelInfo, "connection test", 0)
	r.AddAttrs(slog.String("arr", arr), slog.Bool("saved", saved))
	if shown := logattr.URL(address); !cr.rd.redactor().Holds(shown) {
		r.AddAttrs(slog.String("url", shown))
	}
	return cr.log.Handler().Handle(ctx, r)
}

func keyUnset(arr string) error {
	return &httpwire.Error{Code: wire.CodeNotFound, Message: fmt.Sprintf("the %s API key is not set; save one in Settings, Connections", arr)}
}

// onURL is a person-only refusal naming the field url.
func onURL(err error) error {
	e, ok := errors.AsType[*httpwire.Error](err)
	if !ok || e == nil {
		return err
	}
	refusal := *e
	refusal.Fields = append(refusal.Fields, errcode.Field{Path: "url", Code: refusal.Code})
	return &refusal
}

// connectionReasons is each arrapi check reason's wire value.
var connectionReasons = map[arrapi.CheckReason]wire.ConnectionReason{
	arrapi.CheckKey: wire.ConnectionKey, arrapi.CheckBasePath: wire.ConnectionBasePath, arrapi.CheckURL: wire.ConnectionURL,
	arrapi.CheckWrongApp: wire.ConnectionWrongApp, arrapi.CheckUnsupported: wire.ConnectionUnsupported,
	arrapi.CheckNotArrAPI: wire.ConnectionNotArrAPI, arrapi.CheckServer: wire.ConnectionServer,
}

// projectConnection is c on the wire; a failure with no wire class is a
// fault, in either position.
func projectConnection(r *arrtext.Redactor, arr wire.Arr, c *arrwalk.Connection) (wire.ConnectionCheck, error) {
	if c.Failure != nil {
		f, ok := wireFailure(r, c.Failure)
		if !ok {
			return wire.ConnectionCheck{}, fmt.Errorf("connection test of %s: failure %q has no wire class", arr, c.Failure.Code)
		}
		return wire.ConnectionCheck{Outcome: wire.ConnectionFailed, Arr: arr, Failure: &f, Reason: connectionReasons[c.Reason]}, nil
	}
	out := wire.ConnectionCheck{
		Outcome: wire.ConnectionConnected, Arr: arr, Version: c.Version, API: wire.ArrAPI(c.API), AnimeIDs: c.AnimeIDs,
	}
	if c.ListFailure != nil {
		f, ok := wireFailure(r, c.ListFailure)
		if !ok {
			return wire.ConnectionCheck{}, fmt.Errorf("connection test of %s: list failure %q has no wire class", arr, c.ListFailure.Code)
		}
		out.ListFailure = &f
		return out, nil
	}
	items := wire.Count(c.Items)
	out.Items = &items
	return out, nil
}
