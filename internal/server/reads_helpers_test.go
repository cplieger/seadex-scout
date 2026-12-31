package server

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/cplieger/go/core/sealed"
	"github.com/cplieger/go/httpwire"
	"github.com/cplieger/go/sqlitestore"
	"github.com/cplieger/go/storewire/settingsapi"
	"github.com/cplieger/seadex-scout/internal/activity"
	"github.com/cplieger/seadex-scout/internal/alerting"
	"github.com/cplieger/seadex-scout/internal/arrtext"
	"github.com/cplieger/seadex-scout/internal/feedkeys"
	"github.com/cplieger/seadex-scout/internal/grablog"
	"github.com/cplieger/seadex-scout/internal/healthstate"
	"github.com/cplieger/seadex-scout/internal/inputs"
	"github.com/cplieger/seadex-scout/internal/overrides"
	"github.com/cplieger/seadex-scout/internal/passes"
	"github.com/cplieger/seadex-scout/internal/settings"
	"github.com/cplieger/seadex-scout/internal/store"
	"github.com/cplieger/seadex-scout/internal/store/storetest"
	"github.com/cplieger/seadex-scout/internal/triage"
	"github.com/cplieger/seadex-scout/internal/view"
)

// readsT0 is the fixture's clock.
var readsT0 = time.Date(2026, 11, 9, 12, 0, 0, 0, time.UTC)

// readsFixture is a store with every table the read endpoints read and a
// server over it behind the guard, over an account side of one owner.
type readsFixture struct {
	rd *Reads
	// st is the store rd reads, for the fixture's own writes.
	st    *store.Store
	srv   *Server
	creds *credentials
	// keys seal the settings' secrets.
	keys *sealed.Sealer
	// saves are what the settings' calls brought about, and landErr is what putting
	// them in force answers.
	saves   []settingsSaved
	landed  int
	landErr error
	// as is the credential each request carries: the owner's session
	// unless a test sets another; nil sends none.
	as caller
}

func newReadsFixture(t *testing.T) *readsFixture {
	t.Helper()
	same := func(s string) string { return s }
	now := func() time.Time { return readsT0 }
	keys := sealed.NewEphemeral()
	f := &readsFixture{st: storetest.Open(t), keys: keys}
	f.creds = newCredentials(t, f.st)
	rd := &Reads{
		Build: "v3.0.0-test", Now: now, Store: f.st, Requests: feedRequests{},
		Inputs: &inputs.Tables{}, View: &view.Tables{}, Settings: settings.New(keys), FeedKeys: &feedkeys.Tables{}, Overrides: &overrides.Tables{},
		Runs: passes.New(now, same), Grabs: grablog.New(),
	}
	rd.Triage = triage.New(rd.View)
	rd.Alerts = alerting.New(alerting.Sources{View: rd.View, Inputs: rd.Inputs})
	rd.Health = healthstate.New(same)
	rd.Activity = activity.New(rd.Runs, rd.Grabs)
	rd.Overrides.Bind(overrides.Hooks{Rejudge: func(*store.Tx) (overrides.Rejudged, error) { return overrides.Rejudged{}, nil }})
	f.rd, f.as = rd, f.creds.ownerCaller(t)
	f.srv = f.server(t, &Config{Log: slog.New(slog.DiscardHandler), Deps: Deps{Reads: rd, Dismissals: rd.Triage.Commands(f.st, rd.now)}})
	return f
}

// settingsSaved is what a settings call told of a save.
type settingsSaved struct {
	section string
	changed []string
	follows settings.Follows
}

func (f *readsFixture) SettingsSaved(ctx context.Context, tx *sqlitestore.Tx, section string, changed []string, follows *settings.Follows) error {
	return f.st.Join(ctx, tx, store.OpSettings, func(*store.Tx) error {
		f.saves = append(f.saves, settingsSaved{section, changed, *follows})
		return nil
	})
}

func (f *readsFixture) SettingsLosses(ctx context.Context, q sqlitestore.Queryer, kept time.Duration) (loss settingsapi.Loss, err error) {
	loss.Count, loss.OldestAt, err = passes.Old(ctx, q, readsT0.Add(-kept))
	return loss, err
}

func (f *readsFixture) TakeOver(ctx context.Context) error {
	f.landed++
	return errors.Join(f.landErr, f.st.Settle(ctx))
}

// arrs turns on each arr that has an address, and the other off.
func (f *readsFixture) arrs(t *testing.T, sonarr, radarr settings.Address) {
	t.Helper()
	storetest.Save(t, f.st, f.rd.Settings.Sonarr, settings.ArrConnection{URL: sonarr, Enabled: sonarr != ""})
	storetest.Save(t, f.st, f.rd.Settings.Radarr, settings.ArrConnection{URL: radarr, Enabled: radarr != ""})
}

// indexer saves Prowlarr's two addresses.
func (f *readsFixture) indexer(t *testing.T, nyaa, ab settings.TorznabAddress) {
	t.Helper()
	storetest.Save(t, f.st, f.rd.Settings.Indexer, settings.Indexer{NyaaTorznabURL: nyaa, ABTorznabURL: ab})
}

// exclude leaves the releases with each of tags out of the feed.
func (f *readsFixture) exclude(t *testing.T, tags ...settings.Tag) {
	t.Helper()
	v := f.rd.Settings.Filters.Default()
	for _, tag := range tags {
		v.ExcludeTags[tag] = []settings.Surface{"feed"}
	}
	storetest.Save(t, f.st, f.rd.Settings.Filters, v)
}

// server is testServer over cfg with the fixture's sign-in and settings.
func (f *readsFixture) server(t *testing.T, cfg *Config) *Server {
	t.Helper()
	cfg.People, cfg.Sections, cfg.File, cfg.Deps.Settings = f.creds.people, f.rd.Settings, f.st.File, f
	srv, _ := testServer(t, cfg)
	return srv
}

func (f *readsFixture) write(t *testing.T, fn func(tx *store.Tx) error) {
	t.Helper()
	storetest.Write(t, f.st, fn)
}

// gate runs the alert ledger over the stored copies keys, as a publish at now
// does.
func (f *readsFixture) gate(t *testing.T, now time.Time, keys ...view.Key) {
	t.Helper()
	f.write(t, func(tx *store.Tx) error { return f.rd.Alerts.Gate(tx, alerting.Scope{Now: now, Copies: keys}) })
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

// serve serves r over HTTPS as f.as and fails t when an error answer is not
// the error envelope.
func (f *readsFixture) serve(t *testing.T, r *http.Request) *httptest.ResponseRecorder {
	t.Helper()
	f.prepare(r)
	f.resolve(t, r)
	w := httptest.NewRecorder()
	secure(t, f.srv).ServeHTTP(w, r)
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
	r.Host = "192.0.2.10:9119"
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
