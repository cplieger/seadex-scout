package server

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/cplieger/arrapi/v4"
	"github.com/cplieger/go/core/errcode"
	"github.com/cplieger/go/core/masked"
	"github.com/cplieger/go/httpwire"
	libsettings "github.com/cplieger/go/sqlitestore/settings"
	"github.com/cplieger/go/storewire/settingsapi"
	"github.com/cplieger/seadex-scout/internal/arrtext"
	"github.com/cplieger/seadex-scout/internal/arrwalk"
	"github.com/cplieger/seadex-scout/internal/indexer"
	"github.com/cplieger/seadex-scout/internal/settings"
	"github.com/cplieger/seadex-scout/internal/store/storetest"
	"github.com/cplieger/seadex-scout/internal/wire"
)

// stubTester answers every connection test with conn and err, first
// calling onTest with the target.
type stubTester struct {
	onTest func(ArrTarget)
	err    error
	conn   arrwalk.Connection
}

func (s *stubTester) TestArr(_ context.Context, t ArrTarget, _ time.Duration) (arrwalk.Connection, error) {
	s.onTest(t)
	return s.conn, s.err
}

func (*stubTester) TestProwlarr(context.Context, string, string, masked.Secret) (indexer.Checked, error) {
	return indexer.Checked{}, errors.New("no test of Prowlarr was asked for")
}

// sonarrTest tests the connection to Sonarr at url with key over f's settings.
func sonarrTest(t *testing.T, f *readsFixture, tester ConnectionTester, log *slog.Logger, url, key string) (wire.ConnectionCheck, error) {
	t.Helper()
	test := newConnectionRoutes(f.rd, tester, log).testArr(wire.ArrSonarr, func(s *settings.Sections) *libsettings.Section[settings.ArrConnection] { return s.Sonarr })
	var c httpwire.Call[none, none, settingsapi.Save[settings.ArrConnection, settings.ArrSecrets], none]
	if err := c.Body.Value.URL.UnmarshalText([]byte(url)); err != nil {
		t.Fatal(err)
	}
	c.Body.Secrets.APIKey = settings.Key{Secret: httpwire.NewSecret(key)}
	return test(t.Context(), c)
}

// failingHandler refuses every record.
type failingHandler struct{ slog.Handler }

func (failingHandler) Handle(context.Context, slog.Record) error {
	return errors.New("log volume full")
}

// TestConnectionTestLineGuardsTheSend: a line that cannot be written sends nothing, and
// a test with no address or no key is refused at its field, with no line.
func TestConnectionTestLineGuardsTheSend(t *testing.T) {
	never := &stubTester{onTest: func(ArrTarget) { t.Error("a refused test ran its check") }}
	t.Run("an unwritable line sends nothing", func(t *testing.T) {
		if _, err := sonarrTest(t, newReadsFixture(t), never, slog.New(failingHandler{slog.DiscardHandler}), "http://other:8989", "made-up"); err == nil {
			t.Error("a test with an unwritable line passed")
		}
	})
	for _, c := range []struct{ url, key, want string }{{"", "made-up", "value.url"}, {"http://other:8989", "", "secrets.api_key"}} {
		t.Run("without "+c.want, func(t *testing.T) {
			var buf bytes.Buffer
			f := newReadsFixture(t)
			for range 2 {
				_, err := sonarrTest(t, f, never, slog.New(slog.NewJSONHandler(&buf, nil)), c.url, c.key)
				if e, ok := errors.AsType[*httpwire.Error](err); !ok || e.Code != wire.CodeInvalidBody || len(e.Fields) != 1 || e.Fields[0].Path != c.want || e.Fields[0].Code != errcode.FieldRequired {
					t.Errorf("= %v, want %s required each time", err, c.want)
				}
			}
			if buf.Len() != 0 {
				t.Errorf("the log holds %s, want no line for a test that sends nothing", buf.String())
			}
		})
	}
}

// TestConnectionTestSendsTheStoredKeyToATypedAddress: whoever may test may save the
// address too, so a key that is left out is the stored one, for another address as well.
func TestConnectionTestSendsTheStoredKeyToATypedAddress(t *testing.T) {
	f := newReadsFixture(t)
	storetest.Save(t, f.st, f.rd.Settings.Sonarr, settings.ArrConnection{URL: "http://sonarr:8989", Enabled: true}, "api_key", keySentinel)
	for url, saved := range map[string]bool{"http://sonarr:8989": true, "http://other:8989": false} {
		var buf bytes.Buffer
		var sent ArrTarget
		stub := &stubTester{onTest: func(t ArrTarget) { sent = t }, conn: arrwalk.Connection{Version: "4.0.20.3014", API: arrapi.APIv3}}
		if _, err := sonarrTest(t, f, stub, slog.New(slog.NewJSONHandler(&buf, nil)), url, ""); err != nil {
			t.Fatal(err)
		}
		if sent.URL != url || sent.Key.Reveal() != keySentinel {
			t.Errorf("sent to %q, the stored key %t; want %q with it", sent.URL, sent.Key.Reveal() == keySentinel, url)
		}
		if line := buf.String(); !strings.Contains(line, `"saved":`+strconv.FormatBool(saved)) || strings.Contains(line, keySentinel) {
			t.Errorf("the line %s, want saved %t and no key", line, saved)
		}
	}
}

// TestConnectionTestLogsFirst: an admitted test writes its one line before
// the check runs, so it stays when the check then ends early or faults, and
// a raised log level drops it as little as any other outcome.
func TestConnectionTestLogsFirst(t *testing.T) {
	cases := []struct {
		err  error
		name string
		conn arrwalk.Connection
	}{
		{name: "the client leaves once the arr has the key", err: context.Canceled},
		{name: "the gate fails to clear the key", err: errors.New("clear failed")},
		{name: "the answer has no wire form", conn: arrwalk.Connection{Failure: &arrwalk.ArrFailure{Code: arrwalk.FailureOutcomeUnknown}}},
		{name: "a pass", conn: arrwalk.Connection{Version: "4.0.20.3014", API: arrapi.APIv3}},
	}
	f := newReadsFixture(t)
	for _, tc := range cases {
		for _, level := range []slog.Level{slog.LevelInfo, slog.LevelError} {
			t.Run(tc.name+" at "+level.String(), func(t *testing.T) {
				var buf bytes.Buffer
				log := slog.New(slog.NewJSONHandler(&buf, &slog.HandlerOptions{Level: level}))
				stub := &stubTester{err: tc.err, conn: tc.conn, onTest: func(ArrTarget) {
					if buf.Len() == 0 {
						t.Error("the check ran before the test's line was written")
					}
				}}
				_, _ = sonarrTest(t, f, stub, log, "http://other:8989", "made-up")
				var line map[string]any
				if err := json.Unmarshal(buf.Bytes(), &line); err != nil {
					t.Fatalf("the log holds %q, want one JSON line: %v", buf.String(), err)
				}
				if line["msg"] != "connection test" || line["level"] != "INFO" || line["section"] != "sonarr" ||
					line["url"] != "http://other:8989" || line["saved"] != false {
					t.Errorf("the line = %v, want the INFO connection test of sonarr at http://other:8989, not saved", line)
				}
			})
		}
	}
}

// TestConnectionTestLineAddress: the line names the tested address as
// logattr.URL renders it, and names none when that rendering holds a secret
// the arr's Redactor holds.
func TestConnectionTestLineAddress(t *testing.T) {
	const key = "0123456789abcdef0123456789abcdef"
	f := newReadsFixture(t)
	for _, c := range []struct {
		want    any
		name    string
		address string
		held    string
	}{
		{name: "a secret in the path", address: "http://other:8989/" + key, held: key, want: "http://other:8989"},
		{name: "a secret in the host", address: "http://" + key + ".lan:8989", held: key},
		{name: "a held value as the port", address: "http://other:8989", held: "8989"},
		{name: "a name in other letters", address: "http://éxample.lan:8989", held: key, want: "http://xn--xample-9ua.lan:8989"},
	} {
		t.Run(c.name, func(t *testing.T) {
			var buf bytes.Buffer
			stub := &stubTester{onTest: func(ArrTarget) {}, conn: arrwalk.Connection{Version: "4.0.20.3014", API: arrapi.APIv3}}
			f.rd.Held = redacting(c.held)
			_, _ = sonarrTest(t, f, stub, slog.New(slog.NewJSONHandler(&buf, nil)), c.address, "made-up")
			var line map[string]any
			if err := json.Unmarshal(buf.Bytes(), &line); err != nil {
				t.Fatalf("the log holds %q, want one JSON line: %v", buf.String(), err)
			}
			if got, ok := line["url"]; ok != (c.want != nil) || got != c.want {
				t.Errorf("the line's url = %v (present %t), want %v", got, ok, c.want)
			}
		})
	}
}

// TestConnectionTestEndsBeforeItsWriteDeadline: a check its budget cuts,
// the gate's clear included, still ends before the UI tree's write deadline,
// so its arr_timeout reaches the client.
func TestConnectionTestEndsBeforeItsWriteDeadline(t *testing.T) {
	if end := testBudget + arrwalk.ClearReserve; end >= routeWriteTimeout {
		t.Errorf("a connection test ends within %s, not before the %s write deadline", end, routeWriteTimeout)
	}
}

// TestConnectionReasonsNameEveryCheckReason: each reason arrapi's check
// gives has its own wire value, and the wire lists no other.
func TestConnectionReasonsNameEveryCheckReason(t *testing.T) {
	var named []string
	for r := arrapi.CheckKey; r <= arrapi.CheckServer; r++ {
		v, ok := connectionReasons[r]
		if !ok {
			t.Errorf("arrapi check reason %d has no wire value", r)
		}
		named = append(named, string(v))
	}
	slices.Sort(named)
	want := wire.ConnectionReason("").Values()
	slices.Sort(want)
	if !slices.Equal(named, want) {
		t.Errorf("mapped reasons %v, want each of %v once", named, want)
	}
}

func TestProjectConnection(t *testing.T) {
	r := arrtext.New()
	t.Run("a failed detection carries its class and reason, no list", func(t *testing.T) {
		got, err := projectConnection(r, wire.ArrSonarr, &arrwalk.Connection{
			Failure: &arrwalk.ArrFailure{Code: arrwalk.FailureStatus, Status: 404}, Reason: arrapi.CheckBasePath,
		})
		if err != nil || got.Outcome != wire.ConnectionFailed || got.Reason != wire.ConnectionBasePath ||
			got.Failure == nil || got.Failure.Code != wire.ArrStatus || got.Failure.Status != 404 || got.Items != nil || got.ListFailure != nil {
			t.Errorf("projected %+v, %v; want failed on the base path with arr_status 404", got, err)
		}
	})
	t.Run("a refusal of the gate carries no reason", func(t *testing.T) {
		got, err := projectConnection(r, wire.ArrRadarr, &arrwalk.Connection{
			Failure: &arrwalk.ArrFailure{Code: arrwalk.FailureNotSent, Reason: "upstream_held"},
		})
		if err != nil || got.Outcome != wire.ConnectionFailed || got.Reason != "" || got.Failure.Code != wire.ArrNotSent {
			t.Errorf("projected %+v, %v; want failed arr_not_sent with no reason", got, err)
		}
	})
	t.Run("a passed detection keeps its facts beside the list's failure", func(t *testing.T) {
		got, err := projectConnection(r, wire.ArrSonarr, &arrwalk.Connection{
			Version: "5.0.0.3119", API: arrapi.APIv5, AnimeIDs: true,
			ListFailure: &arrwalk.ArrFailure{Code: arrwalk.FailureTimeout, DeadlineMS: 30000},
		})
		if err != nil || got.Outcome != wire.ConnectionConnected || got.Version != "5.0.0.3119" || got.API != wire.ArrAPIv5 ||
			!got.AnimeIDs || got.Items != nil || got.ListFailure == nil || got.ListFailure.DeadlineMS != 30000 {
			t.Errorf("projected %+v, %v; want connected with the list's arr_timeout and no count", got, err)
		}
	})
	t.Run("a class with no wire form is a fault", func(t *testing.T) {
		if _, err := projectConnection(r, wire.ArrSonarr, &arrwalk.Connection{Failure: &arrwalk.ArrFailure{Code: arrwalk.FailureOutcomeUnknown}}); err == nil {
			t.Error("projected an outcome_unknown failure, want an error")
		}
		if _, err := projectConnection(r, wire.ArrSonarr, &arrwalk.Connection{Version: "4.0.20.3014", ListFailure: &arrwalk.ArrFailure{Code: arrwalk.FailureOutcomeUnknown}}); err == nil {
			t.Error("projected an outcome_unknown list failure, want an error")
		}
	})
}
