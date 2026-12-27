package server

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/cplieger/arrapi/v4"
	"github.com/cplieger/go/httpwire"
	"github.com/cplieger/go/masked"
	"github.com/cplieger/seadex-scout/internal/arrtext"
	"github.com/cplieger/seadex-scout/internal/arrwalk"
	"github.com/cplieger/seadex-scout/internal/logattr"
	"github.com/cplieger/seadex-scout/internal/wire"
)

// stubTester answers every connection test with conn and err, first
// calling onTest; unkeyed reports the arr's key unset.
type stubTester struct {
	onTest  func()
	err     error
	conn    arrwalk.Connection
	unkeyed bool
}

func (s *stubTester) Saved(arr string) ArrTarget {
	t := ArrTarget{Arr: arr, URL: "http://sonarr:8989"}
	if !s.unkeyed {
		t.Key = masked.NewSecret("stub-key")
	}
	return t
}

func (s *stubTester) TestConnection(context.Context, ArrTarget, string, time.Duration) (arrwalk.Connection, error) {
	s.onTest()
	return s.conn, s.err
}

// testOf is the connection test of Sonarr at url.
func testOf(url string) httpwire.Call[wire.ConnectionParams, none, wire.ConnectionTest, none] {
	return httpwire.Call[wire.ConnectionParams, none, wire.ConnectionTest, none]{
		Params: wire.ConnectionParams{Arr: wire.ArrSonarr}, Body: wire.ConnectionTest{URL: url},
	}
}

// failingHandler refuses every record.
type failingHandler struct{ slog.Handler }

func (failingHandler) Handle(context.Context, slog.Record) error {
	return errors.New("log volume full")
}

// TestConnectionTestLineGuardsTheSend: the line shows the address as
// logattr.URL renders it, so a secret typed into its path does not reach the
// log;
// a line that cannot be written sends nothing; and an arr with no key answers
// 404 before the line or the cooldown, so a retry after setting the key is
// not refused.
func TestConnectionTestLineGuardsTheSend(t *testing.T) {
	const key = "0123456789abcdef0123456789abcdef"
	allow := func(context.Context, string) error { return nil }
	t.Run("a secret in the path is not shown", func(t *testing.T) {
		var buf bytes.Buffer
		stub := &stubTester{onTest: func() {}, conn: arrwalk.Connection{Version: "4.0.20.3014", API: arrapi.APIv3}}
		cr := newConnectionRoutes(&Reads{Held: redacting(key)}, stub, allow, slog.New(slog.NewJSONHandler(&buf, nil)))
		_, _ = cr.test(t.Context(), testOf("http://other:8989/"+key))
		if strings.Contains(buf.String(), key) || !strings.Contains(buf.String(), `"url":"http://other:8989"`) {
			t.Errorf("the line = %s, want the url as scheme, host and port alone", buf.String())
		}
	})
	t.Run("an unwritable line sends nothing", func(t *testing.T) {
		sent := false
		stub := &stubTester{onTest: func() { sent = true }}
		log := slog.New(failingHandler{slog.DiscardHandler})
		cr := newConnectionRoutes(&Reads{Held: redacting()}, stub, allow, log)
		if _, err := cr.test(t.Context(), testOf("http://other:8989")); err == nil || sent {
			t.Errorf("the test with an unwritable line = %v, sent %t; want an error and nothing sent", err, sent)
		}
	})
	t.Run("no key answers 404 before the line and the cooldown", func(t *testing.T) {
		var buf bytes.Buffer
		stub := &stubTester{onTest: func() { t.Error("a test with no key ran its check") }, unkeyed: true}
		cr := newConnectionRoutes(&Reads{Held: redacting()}, stub, allow, slog.New(slog.NewJSONHandler(&buf, nil)))
		for range 2 {
			_, err := cr.test(t.Context(), testOf(""))
			if e, ok := errors.AsType[*httpwire.Error](err); !ok || e.Code != wire.CodeNotFound {
				t.Errorf("the test with no key = %v, want 404 not_found each time", err)
			}
		}
		if buf.Len() != 0 {
			t.Errorf("the log holds %s, want no line for a test that sends nothing", buf.String())
		}
	})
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
	for _, tc := range cases {
		for _, level := range []slog.Level{slog.LevelInfo, slog.LevelError} {
			t.Run(tc.name+" at "+level.String(), func(t *testing.T) {
				var buf bytes.Buffer
				log := slog.New(slog.NewJSONHandler(&buf, &slog.HandlerOptions{Level: level}))
				stub := &stubTester{err: tc.err, conn: tc.conn}
				stub.onTest = func() {
					if buf.Len() == 0 {
						t.Error("the check ran before the test's line was written")
					}
				}
				cr := newConnectionRoutes(&Reads{Held: redacting()}, stub, func(context.Context, string) error { return nil }, log)
				_, _ = cr.test(t.Context(), testOf("http://other:8989"))
				var line map[string]any
				if err := json.Unmarshal(buf.Bytes(), &line); err != nil {
					t.Fatalf("the log holds %q, want one JSON line: %v", buf.String(), err)
				}
				if line["msg"] != "connection test" || line["level"] != "INFO" || line["arr"] != "sonarr" ||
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
	for _, c := range []struct {
		want    any
		name    string
		address string
		held    string
	}{
		{name: "a secret in the path", address: "http://other:8989/" + key, held: key, want: "http://other:8989"},
		{name: "a secret in the host", address: "http://" + key + ".lan:8989", held: key},
		{name: "a held value as the port", address: "http://other:8989", held: "8989"},
		{name: "an address that is not plain", address: "http://%C3%A9xample.lan:8989", held: key, want: logattr.NotShown},
	} {
		t.Run(c.name, func(t *testing.T) {
			var buf bytes.Buffer
			stub := &stubTester{onTest: func() {}, conn: arrwalk.Connection{Version: "4.0.20.3014", API: arrapi.APIv3}}
			cr := newConnectionRoutes(&Reads{Held: redacting(c.held)}, stub, func(context.Context, string) error { return nil },
				slog.New(slog.NewJSONHandler(&buf, nil)))
			_, _ = cr.test(t.Context(), testOf(c.address))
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
