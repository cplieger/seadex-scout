package server

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"
	"time"

	"github.com/cplieger/bolttable"
	"github.com/cplieger/go/httpwire"
	"github.com/cplieger/go/sealed"
	"github.com/cplieger/seadex-scout/internal/activity"
	"github.com/cplieger/seadex-scout/internal/arrtext"
	"github.com/cplieger/seadex-scout/internal/feedkeys"
	"github.com/cplieger/seadex-scout/internal/grablog"
	"github.com/cplieger/seadex-scout/internal/healthstate"
	"github.com/cplieger/seadex-scout/internal/indexer"
	"github.com/cplieger/seadex-scout/internal/inputs"
	"github.com/cplieger/seadex-scout/internal/overrides"
	"github.com/cplieger/seadex-scout/internal/passes"
	"github.com/cplieger/seadex-scout/internal/settings"
	"github.com/cplieger/seadex-scout/internal/store"
	"github.com/cplieger/seadex-scout/internal/triage"
	"github.com/cplieger/seadex-scout/internal/view"
)

var opReadsFixture = store.Op{Name: "test.reads", Kind: store.KindPublish}

// readsT0 is the fixture's clock.
var readsT0 = time.Date(2026, 11, 9, 12, 0, 0, 0, time.UTC)

// readsFixture is a store with every table the read endpoints read and a
// server over it behind the guard, over an account side of one owner.
type readsFixture struct {
	rd *Reads
	// st is the store rd reads, for the fixture's own writes.
	st     *store.Store
	srv    *Server
	schema *store.Schema
	creds  *credentials
	// as is the credential each request carries: the owner's session
	// unless a test sets another; nil sends none.
	as caller
	// folds are the first-read summaries the activity log reads.
	folds *[]activity.Backfill
	// backupDir is the store's Options.BackupDir.
	backupDir string
}

func newReadsFixture(t *testing.T) *readsFixture {
	t.Helper()
	s, err := store.NewSchema()
	if err != nil {
		t.Fatal(err)
	}
	rd := &Reads{Build: "v3.0.0-test", Now: func() time.Time { return readsT0 }}
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	rd.Inputs, err = inputs.Declare(s)
	must(err)
	rd.FeedItems, err = indexer.Declare(s)
	must(err)
	rd.View, err = view.Declare(s, rd.FeedItems)
	must(err)
	rd.Triage, err = triage.Declare(s, rd.View)
	must(err)
	rd.Runs, err = passes.Declare(s, time.Now, func(s string) string { return s })
	must(err)
	rd.Grabs, err = grablog.Declare(s, time.Now, func(s string) string { return s })
	must(err)
	rd.Settings, err = settings.Declare(s)
	must(err)
	rd.Health, err = healthstate.Declare(s, func(r *bolttable.ReadTx) (bool, error) {
		sec, err := rd.Settings.Security(r)
		return sec.SecondFactorOff, err
	}, func(s string) string { return s })
	must(err)
	rd.FeedKeys, err = feedkeys.Declare(s)
	must(err)
	rd.Requests = feedRequests{}
	rd.Settings.BindKeys(sealed.NewEphemeral())
	rd.Settings.Bind(settings.Hooks{
		Rejudge:     func(*store.Tx) (settings.Rejudged, error) { return settings.Rejudged{}, nil },
		Unconfigure: func(*store.Tx, settings.Removed, time.Time) error { return nil },
		PruneTags:   rd.Inputs.PruneTags,
	})
	rd.Overrides, err = overrides.Declare(s)
	must(err)
	rd.Overrides.Bind(overrides.Hooks{Rejudge: func(*store.Tx) (overrides.Rejudged, error) { return overrides.Rejudged{}, nil }})
	dir := t.TempDir()
	backups := filepath.Join(dir, "backups")
	st, err := store.Open(filepath.Join(dir, "seadex-scout.db"), s, store.Options{Build: "test", BackupDir: backups})
	must(err)
	t.Cleanup(func() { _ = st.Close() })
	rd.Store = st.Reader()
	folds := &[]activity.Backfill{}
	rd.Activity = activity.New(rd.Runs, rd.Health, rd.Grabs, func(*bolttable.ReadTx) ([]activity.Backfill, error) { return *folds, nil })
	creds := mustCredentials(t)
	f := &readsFixture{rd: rd, st: st, schema: s, folds: folds, backupDir: backups, creds: creds, as: creds.ownerCaller(t)}
	f.srv = f.server(t, &Config{Log: slog.New(slog.DiscardHandler), Deps: Deps{Reads: rd, Dismissals: rd.Triage.Commands(st, rd.now)}})
	return f
}

// server is testServer over cfg with the fixture's account side.
func (f *readsFixture) server(t *testing.T, cfg *Config) *Server {
	t.Helper()
	cfg.Auth = f.creds.tree()
	srv, _ := testServer(t, cfg)
	return srv
}

func (f *readsFixture) write(t *testing.T, fn func(tx *store.Tx) error) {
	t.Helper()
	if err := f.st.Write(t.Context(), opReadsFixture, fn); err != nil {
		t.Fatal(err)
	}
}

// decodeStrict decodes body, one JSON value, into out, refusing a field
// out's type does not declare.
func decodeStrict(body []byte, out any) error {
	dec := json.NewDecoder(bytes.NewReader(body))
	dec.DisallowUnknownFields()
	if err := dec.Decode(out); err != nil {
		return err
	}
	if _, err := dec.Token(); !errors.Is(err, io.EOF) {
		return errors.New("data after the value")
	}
	return nil
}

// answerErr reports how w's error answer breaks the error envelope; a 2xx
// answer is the caller's to decode.
func answerErr(w *httptest.ResponseRecorder) error {
	if w.Code < http.StatusBadRequest {
		return nil
	}
	if _, err := httpwire.DecodeEnvelope(w.Body.Bytes()); err != nil {
		return fmt.Errorf("%d answer is not the error envelope: %w", w.Code, err)
	}
	return nil
}

// serve serves r over TLS as f.as and fails t when an error answer is not
// the error envelope.
func (f *readsFixture) serve(t *testing.T, r *http.Request) *httptest.ResponseRecorder {
	t.Helper()
	f.prepare(r)
	w := httptest.NewRecorder()
	f.srv.Handler().ServeHTTP(w, r)
	if err := answerErr(w); err != nil {
		t.Errorf("%s %s: %v", r.Method, r.URL.Path, err)
	}
	return w
}

// prepare sends r over TLS as f.as.
func (f *readsFixture) prepare(r *http.Request) {
	overTLS(r)
	if f.as != nil {
		f.as(r)
	}
}

// get serves GET target as f.as and decodes a 200's body into out.
func (f *readsFixture) get(t *testing.T, target string, out any) *httptest.ResponseRecorder {
	t.Helper()
	r := httptest.NewRequest(http.MethodGet, target, nil)
	r.Host = "192.0.2.10:9118"
	w := f.serve(t, r)
	if w.Code == http.StatusOK && out != nil {
		if err := decodeStrict(w.Body.Bytes(), out); err != nil {
			t.Fatalf("GET %s: %v", target, err)
		}
	}
	return w
}

// redacting is a Reads.Held holding values in its Redactor alone.
func redacting(values ...string) func() Held {
	return func() Held { return Held{Redactor: arrtext.New(values...)} }
}

// feedRequests are feed requests a test names.
type feedRequests struct {
	uses    map[uint64]time.Time
	last    time.Time
	refused int
}

func (f feedRequests) LastUses() map[uint64]time.Time { return f.uses }

func (f feedRequests) Refused() (n int, last time.Time) { return f.refused, f.last }
