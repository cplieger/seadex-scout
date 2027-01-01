package server

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/cplieger/arrapi/v4"
	"github.com/cplieger/go/core/errcode"
	"github.com/cplieger/go/core/masked"
	"github.com/cplieger/go/httpserver/v3"
	"github.com/cplieger/go/httpwire"
	libsettings "github.com/cplieger/go/sqlitestore/settings"
	"github.com/cplieger/go/storewire/settingsapi"
	"github.com/cplieger/seadex-scout/internal/arrtext"
	"github.com/cplieger/seadex-scout/internal/arrwalk"
	"github.com/cplieger/seadex-scout/internal/indexer"
	"github.com/cplieger/seadex-scout/internal/logattr"
	"github.com/cplieger/seadex-scout/internal/settings"
	"github.com/cplieger/seadex-scout/internal/store"
	"github.com/cplieger/seadex-scout/internal/wire"
)

// ArrTarget is an arr to test: where it is, and the key to send there.
type ArrTarget struct {
	Key      masked.Secret
	Arr, URL string
}

// ConnectionTester runs the connection tests.
type ConnectionTester interface {
	// TestArr checks t within budget, as arrwalk's checks do. What the app
	// sends to now is checked as the arr gate's Probe. err is ctx's error once
	// ctx ended, or a fault the check could not report.
	TestArr(ctx context.Context, t ArrTarget, budget time.Duration) (arrwalk.Connection, error)
	// TestProwlarr checks the address of a tracker in Prowlarr in the same way.
	TestProwlarr(ctx context.Context, tracker, address string, key masked.Secret) (indexer.Checked, error)
}

// testsPerSection spaces the connection tests of a section: one per 10 seconds.
var testsPerSection = httpserver.KeyedRate{Burst: 1, Interval: 10 * time.Second, MaxKeys: 16}

// testBudget is a connection test's budget: with arrwalk.ClearReserve it
// ends before routeWriteTimeout, so a check its end cuts is still answered.
const testBudget = 25 * time.Second

// connectionRoutes are sonarr.test, radarr.test and indexer.test.
type connectionRoutes struct {
	rd     *Reads
	tester ConnectionTester
	limit  *httpserver.KeyedRateLimiter
	log    *slog.Logger
}

func newConnectionRoutes(rd *Reads, tester ConnectionTester, log *slog.Logger) *connectionRoutes {
	limit, err := httpserver.NewKeyedRateLimiter(testsPerSection)
	if err != nil {
		panic(err) // testsPerSection is a constant within KeyedRate's bounds
	}
	return &connectionRoutes{rd: rd, tester: tester, limit: limit, log: log}
}

// tried is a section as a save of body would leave it, with its secrets, beside the
// one that is stored. A stored key goes with an address that was typed: whoever may
// test may save that address too.
func tried[T, S any](ctx context.Context, db Store, s *libsettings.Section[T], body *settingsapi.Save[T, S]) (is, was T, secrets map[string]masked.Secret, err error) {
	err = db.View(ctx, func(r *store.ReadTx) error {
		_, q := r.SQL()
		stored, terr := s.Stored(ctx, q)
		if terr != nil {
			return terr
		}
		was = stored.Value
		is, secrets, terr = s.Try(ctx, q, body.Input(ctx, ""))
		return terr
	})
	if bad, refused := errors.AsType[errcode.FieldErrors](err); refused {
		err = invalidBody(bad)
	}
	return is, was, secrets, err
}

// invalidBody refuses fields of a section by their paths in a call's body.
func invalidBody(bad errcode.FieldErrors) error {
	fields := slices.Clone(bad)
	for i := range fields {
		if !strings.HasPrefix(fields[i].Path, "secrets.") {
			fields[i].Path = libsettings.Join("value", fields[i].Path)
		}
	}
	return &httpwire.Error{Code: wire.CodeInvalidBody, Message: "some fields are not right", Fields: fields}
}

func required(paths ...string) error {
	fields := make([]errcode.Field, len(paths))
	for i, p := range paths {
		fields[i] = errcode.Field{Path: p, Code: errcode.FieldRequired}
	}
	return &httpwire.Error{Code: wire.CodeInvalidBody, Message: "a test needs an address and a key", Fields: fields}
}

// begin admits a test of section and writes its line, before anything is sent.
func (cr *connectionRoutes) begin(ctx context.Context, section string, saved bool, addresses ...slog.Attr) error {
	if wait, ok := cr.limit.Take(section); !ok {
		return &httpwire.Error{Code: wire.CodeCooldownActive, Message: "this was tested in the last 10 seconds", RetryAfter: max(wait, time.Second)}
	}
	if err := cr.logTest(ctx, section, saved, addresses...); err != nil {
		return fmt.Errorf("connection test of %s: the line before the send: %w", section, err)
	}
	return nil
}

func (cr *connectionRoutes) testArr(arr wire.Arr, section func(*settings.Sections) *libsettings.Section[settings.ArrConnection]) httpwire.Handler[none, none, settingsapi.Save[settings.ArrConnection, settings.ArrSecrets], none, wire.ConnectionCheck] {
	return func(ctx context.Context, c httpwire.Call[none, none, settingsapi.Save[settings.ArrConnection, settings.ArrSecrets], none]) (wire.ConnectionCheck, error) {
		var out wire.ConnectionCheck
		is, was, secrets, err := tried(ctx, cr.rd.Store, section(cr.rd.Settings), &c.Body)
		key := secrets["api_key"]
		switch {
		case err != nil:
			return out, err
		case is.URL == "":
			return out, required("value.url")
		case key.IsZero():
			return out, required("secrets.api_key")
		}
		err = cr.begin(ctx, string(arr), is.URL == was.URL, slog.String("url", string(is.URL)))
		if err != nil {
			return out, err
		}
		conn, err := cr.tester.TestArr(ctx, ArrTarget{Arr: string(arr), URL: string(is.URL), Key: key}, testBudget)
		if err != nil {
			return out, err
		}
		return projectConnection(cr.rd.redactor(), arr, &conn)
	}
}

func (cr *connectionRoutes) testIndexer(ctx context.Context, c httpwire.Call[none, none, settingsapi.Save[settings.Indexer, settings.IndexerSecrets], none]) (wire.IndexerCheck, error) {
	var out wire.IndexerCheck
	is, was, secrets, err := tried(ctx, cr.rd.Store, cr.rd.Settings.Indexer, &c.Body)
	key := secrets["prowlarr_key"]
	switch {
	case err != nil:
		return out, err
	case !is.Configured():
		return out, required("value.nyaa_torznab_url", "value.ab_torznab_url")
	case key.IsZero():
		return out, required("secrets.prowlarr_key")
	}
	var lines []slog.Attr
	for _, t := range []struct {
		tracker wire.TrackerFilter
		address settings.TorznabAddress
	}{{wire.TrackerNyaa, is.NyaaTorznabURL}, {wire.TrackerAB, is.ABTorznabURL}} {
		if t.address != "" {
			out.Checks = append(out.Checks, wire.TrackerCheck{Tracker: t.tracker, Outcome: wire.ConnectionConnected})
			lines = append(lines, slog.String(string(t.tracker)+"_url", string(t.address)))
		}
	}
	if err := cr.begin(ctx, settings.SectionIndexer, is == was, lines...); err != nil {
		return out, err
	}
	ctx, cancel := context.WithTimeout(ctx, testBudget)
	defer cancel()
	errs := make([]error, len(out.Checks))
	var wg sync.WaitGroup
	for i := range out.Checks {
		wg.Go(func() {
			var found indexer.Checked
			found, errs[i] = cr.tester.TestProwlarr(ctx, string(out.Checks[i].Tracker), lines[i].Value.String(), key)
			if found.Class != "" {
				out.Checks[i].Outcome, out.Checks[i].Class = wire.ConnectionFailed, wire.ProwlarrClass(found.Class)
				out.Checks[i].Status, out.Checks[i].Call = wire.SafeInt(found.Status), callPtr(found.Call)
			}
		})
	}
	wg.Wait()
	return out, errors.Join(errs...)
}

// logTest writes a test's line before anything is sent and whatever the
// log's level, since it is the one trace of where a key went; a line
// that cannot be written sends nothing. A host label or port can still spell
// a secret the Redactor holds, so a rendering holding one names no address.
func (cr *connectionRoutes) logTest(ctx context.Context, section string, saved bool, addresses ...slog.Attr) error {
	shown := make([]any, 0, len(addresses))
	for _, a := range addresses {
		if url := logattr.URL(a.Value.String()); !cr.rd.redactor().Holds(url) {
			shown = append(shown, slog.String(a.Key, url))
		}
	}
	h := &everyLevel{Handler: cr.log.Handler()}
	log := slog.New(h)
	log.InfoContext(ctx, "connection.address.tested", "section", section, "saved", saved, slog.Group("", shown...))
	return h.err
}

// everyLevel writes each line whatever the log's level, and keeps why it could not.
type everyLevel struct {
	slog.Handler
	err error
}

func (*everyLevel) Enabled(context.Context, slog.Level) bool { return true }

func (h *everyLevel) Handle(ctx context.Context, r slog.Record) error { //nolint:gocritic // hugeParam: slog.Handler's own
	h.err = h.Handler.Handle(ctx, r)
	return h.err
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
