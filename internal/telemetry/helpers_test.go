package telemetry_test

import (
	"path/filepath"
	"testing"
	"time"

	"github.com/cplieger/bolttable"
	"github.com/cplieger/seadex-scout/internal/store"
	"github.com/cplieger/seadex-scout/internal/telemetry"
)

type fixture struct {
	st *store.Store
	t  *telemetry.Tables
}

func openTelemetry(t *testing.T) *fixture {
	t.Helper()
	return openTelemetryWith(t, store.Options{Build: "test"})
}

func openTelemetryWith(t *testing.T, opts store.Options) *fixture {
	t.Helper()
	s, err := store.NewSchema()
	if err != nil {
		t.Fatal(err)
	}
	tables, err := telemetry.Declare(s)
	if err != nil {
		t.Fatalf("Declare: %v", err)
	}
	st, err := store.Open(filepath.Join(t.TempDir(), "seadex-scout.db"), s, opts)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	return &fixture{st: st, t: tables}
}

// records reads every stored row, oldest first.
func (f *fixture) records(t *testing.T) []telemetry.Record {
	t.Helper()
	var out []telemetry.Record
	err := f.st.View(t.Context(), func(r *bolttable.ReadTx) error {
		return f.t.Since(r, time.Time{}, func(rec *telemetry.Record) (bool, error) {
			out = append(out, *rec)
			return true, nil
		})
	})
	if err != nil {
		t.Fatal(err)
	}
	return out
}

func (f *fixture) count(t *testing.T) int64 {
	t.Helper()
	var n int64
	err := f.st.View(t.Context(), func(r *bolttable.ReadTx) error {
		var err error
		n, err = f.t.Count(r)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	return n
}

// appendAt writes recs as one flush at at.
func (f *fixture) appendAt(t *testing.T, recs []telemetry.Request, dropped int64, at time.Time) {
	t.Helper()
	err := f.st.Write(t.Context(), telemetry.OpFlush, func(tx *store.Tx) error {
		return f.t.Append(tx, recs, dropped, at)
	})
	if err != nil {
		t.Fatal(err)
	}
}

// rss is an answered RSS read with key and class at at.
func rss(at time.Time, key telemetry.Key, class telemetry.Class) telemetry.Request {
	return telemetry.Request{
		At: at, Scope: "nyaa", Function: telemetry.FunctionRSS, Class: class, Key: key,
		Outcome: telemetry.OutcomeAnswered, Client: "192.0.2.10",
	}
}
