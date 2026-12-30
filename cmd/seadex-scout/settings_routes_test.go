package main

import (
	"bytes"
	jsonv1 "encoding/json"
	"encoding/json/v2"
	"errors"
	"log/slog"
	"maps"
	"net/http"
	"net/http/httptest"
	"os"
	"path"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/cplieger/go/core/slogx"
	"github.com/cplieger/go/core/slogx/capture"
	"github.com/cplieger/go/httpclient/v2"
	"github.com/cplieger/go/httpwire"
	"github.com/cplieger/go/sqlitestore/storetest"
	"github.com/cplieger/seadex-scout/internal/gates"
	"github.com/cplieger/seadex-scout/internal/overrides"
	"github.com/cplieger/seadex-scout/internal/passes"
	"github.com/cplieger/seadex-scout/internal/settings"
	"github.com/cplieger/seadex-scout/internal/store"
	"github.com/cplieger/seadex-scout/internal/wire"
)

// putVersioned sends PUT target with body as c, naming the tag of version
// in If-Match as the shipped client does.
func (p *passHarness) putVersioned(t harnessT, c credential, target string, version uint64, body string) *httptest.ResponseRecorder {
	t.Helper()
	r := p.request(t, c, http.MethodPut, target, []byte(body))
	r.Header.Set("If-Match", strconv.Quote(p.tagOf(t, target, version)))
	return p.serveDaemon(t, r)
}

// tagOf is the tag of what target saves while that is at version, and one of
// another state when it is not.
func (p *passHarness) tagOf(t harnessT, target string, version uint64) string {
	t.Helper()
	tag, name := "another-state", path.Base(target)
	p.read(t, func(r *store.ReadTx) error {
		if id, err := strconv.Atoi(name); err == nil {
			o, _, err := p.deps.schema.overrides.Get(r, id)
			if err == nil && o.Version == version {
				tag, err = p.deps.schema.overrides.Tag(r, id)
			}
			return err
		}
		m, err := p.deps.schema.settings.Meta(r, settings.PartName(name))
		if err == nil && m.Version == version {
			tag = m.Stamp.Tag
		}
		return err
	})
	return tag
}

// getPart is GET /api/settings/{name} as c.
func (p *passHarness) getPart(t harnessT, c credential, name settings.PartName) wire.Settings {
	t.Helper()
	return decodeAnswer[wire.Settings](t, "GET "+string(name), p.call(t, c, http.MethodGet, "/api/settings/"+string(name), nil), http.StatusOK)
}

// partBody is a settings save's body carrying v as the part named name.
func partBody(t harnessT, name settings.PartName, v any) string {
	t.Helper()
	// A secret prints as a mark everywhere but here, where a form sends it.
	b, err := json.Marshal(map[string]any{string(name): v}, json.WithMarshalers(json.MarshalFunc(func(s httpwire.Secret) ([]byte, error) {
		return json.Marshal(s.Reveal())
	})), jsonv1.DefaultOptionsV1())
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func asJSON(t harnessT, v any) string {
	t.Helper()
	b, err := json.Marshal(v, json.Deterministic(true))
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func connectionsSave(c *wire.ConnectionsSettings) wire.ConnectionsSave {
	arr := func(a wire.ArrConnection) wire.ArrConnectionSave {
		return wire.ArrConnectionSave{URL: a.URL, PublicURL: a.PublicURL, Enabled: a.Enabled}
	}
	return wire.ConnectionsSave{Sonarr: arr(c.Sonarr), Radarr: arr(c.Radarr)}
}

func indexerSave(x *wire.IndexerSettings) wire.IndexerSave {
	return wire.IndexerSave{NyaaTorznabURL: x.NyaaTorznabURL, ABTorznabURL: x.ABTorznabURL}
}

// settingsEdit is one save of a part through its route: the body it sends,
// edited from the part a GET answered.
type settingsEdit struct {
	name   settings.PartName
	target string
	body   func(t harnessT, got *wire.PartSettings) string
}

// settingsEdits change one field of each savable part.
func settingsEdits(up *upstreamFakes) []settingsEdit {
	return []settingsEdit{
		{settings.PartConnections, "/api/settings/connections", func(t harnessT, got *wire.PartSettings) string {
			c := connectionsSave(got.Connections)
			c.Sonarr.URL = up.radarr.URL
			return partBody(t, settings.PartConnections, c)
		}},
		{settings.PartChecks, "/api/settings/checks", func(t harnessT, _ *wire.PartSettings) string {
			return partBody(t, settings.PartChecks, wire.ChecksSettings{QuickIntervalMinutes: 60})
		}},
		{settings.PartFilters, "/api/settings/filters", func(t harnessT, got *wire.PartSettings) string {
			f := *got.Filters
			f.ArrTagsExclude = []string{"4k"}
			return partBody(t, settings.PartFilters, f)
		}},
		{settings.PartIndexer, "/api/settings/indexer", func(t harnessT, got *wire.PartSettings) string {
			x := indexerSave(got.Indexer)
			x.NyaaTorznabURL = up.prowlarr.URL + "/2/api"
			return partBody(t, settings.PartIndexer, x)
		}},
		{settings.PartDisplay, "/api/me/display", func(t harnessT, got *wire.PartSettings) string {
			d := *got.Display
			d.Columns = []string{"title", "verdict"}
			return asJSON(t, d)
		}},
	}
}

func TestSettingsRoutesAnswerThePartAsAReadDoes(t *testing.T) {
	t.Parallel()
	up := newUpstreamFakes(t)
	p := newPassHarness(t, up, harnessOptions{})
	owner := p.ownerSession(t, time.Now())
	for _, e := range settingsEdits(up) {
		t.Run(string(e.name), func(t *testing.T) {
			before := p.getPart(t, owner, e.name)
			saved := decodeAnswer[wire.SettingsSaved](t, "PUT "+e.target, p.putVersioned(t, owner, e.target, uint64(before.Version), e.body(t, &before.PartSettings)), http.StatusOK)
			after := p.getPart(t, owner, e.name)
			read := saved.PartSettings
			read.Secrets = maps.Clone(read.Secrets)
			for path, s := range read.Secrets {
				if s.Change != wire.SecretKept {
					t.Errorf("the save answered %s %s, want kept: it sent no secret", path, s.Change)
				}
				s.Change = ""
				read.Secrets[path] = s
			}
			if got, want := asJSON(t, read), asJSON(t, after.PartSettings); got != want {
				t.Errorf("the save answered %s, a following GET %s, beside each secret's change", got, want)
			}
			if saved.Version != before.Version+1 || saved.SavedAt == nil {
				t.Errorf("the save answered version %d saved at %v, want %d with its time", saved.Version, saved.SavedAt, before.Version+1)
			}
			rejudges := e.name == settings.PartFilters
			if (saved.Changed != nil) != rejudges || (saved.Seq != nil) != rejudges {
				t.Errorf("the save answered changed %v and seq %v, want both set only on the Filters save", saved.Changed, saved.Seq)
			}
		})
	}
}

// TestSettingsSaveRejudgeAnswer: a Filters save that re-judges copies
// answers how many began a state and the seq they carry.
func TestSettingsSaveRejudgeAnswer(t *testing.T) {
	t.Parallel()
	p := newPassHarness(t, newUpstreamFakes(t), harnessOptions{})
	triageFixture(t, p)
	owner := p.ownerSession(t, time.Now())
	before := p.copies(t)
	got := p.getPart(t, owner, settings.PartFilters)
	f := *got.Filters
	f.RequireDualAudio = true
	saved := decodeAnswer[wire.SettingsSaved](t, "the Filters save", p.putVersioned(t, owner, "/api/settings/filters", uint64(got.Version), partBody(t, settings.PartFilters, f)), http.StatusOK)
	if saved.Changed == nil || saved.Seq == nil || *saved.Changed == 0 {
		t.Fatalf("the save answered changed %v and seq %v, want the copies require_dual_audio re-judged", saved.Changed, saved.Seq)
	}
	wantRejudgeStamped(t, "the Filters save", before, p.copies(t), int(*saved.Changed), uint64(*saved.Seq))
}

// TestAKeySavesEachPart: a key with the part's right saves what a person does,
// the address a stored key is sent to included.
func TestAKeySavesEachPart(t *testing.T) {
	t.Parallel()
	up := newUpstreamFakes(t)
	p := newPassHarness(t, up, harnessOptions{})
	owner, key := p.ownerSession(t, time.Now()), p.ownerKey(t, allOfThe...)
	for _, e := range settingsEdits(up) {
		t.Run(string(e.name), func(t *testing.T) {
			before := p.getPart(t, owner, e.name)
			saved := decodeAnswer[wire.SettingsSaved](t, "the key's save", p.putVersioned(t, key, e.target, uint64(before.Version), e.body(t, &before.PartSettings)), http.StatusOK)
			if saved.Version != before.Version+1 {
				t.Errorf("the key's save answered version %d, want %d", saved.Version, before.Version+1)
			}
		})
	}
}

func TestSettingsRoutesRefusals(t *testing.T) {
	t.Parallel()
	up := newUpstreamFakes(t)
	p := newPassHarness(t, up, harnessOptions{})
	owner := p.ownerSession(t, time.Now())
	for _, e := range settingsEdits(up) {
		t.Run("a stale "+string(e.name)+" save answers stale_version", func(t *testing.T) {
			before := p.getPart(t, owner, e.name)
			body := e.body(t, &before.PartSettings)
			decodeAnswer[wire.SettingsSaved](t, "the first save", p.putVersioned(t, owner, e.target, uint64(before.Version), body), http.StatusOK)
			// Somebody else's save in between: without it the first save sent
			// again is one that got no answer.
			decodeAnswer[wire.SettingsSaved](t, "the save in between", p.putVersioned(t, owner, e.target, uint64(before.Version)+1, body), http.StatusOK)
			mid := p.getPart(t, owner, e.name)
			wantRouteError(t, "the save against the old version", p.putVersioned(t, owner, e.target, uint64(before.Version), body), http.StatusPreconditionFailed, wire.CodeStaleVersion)
			if after := p.getPart(t, owner, e.name); asJSON(t, after.PartSettings) != asJSON(t, mid.PartSettings) {
				t.Errorf("the stale save changed the part: %s, want %s", asJSON(t, after.PartSettings), asJSON(t, mid.PartSettings))
			}
		})
	}
	t.Run("an invalid part answers invalid_body naming the field", func(t *testing.T) {
		before := p.getPart(t, owner, settings.PartChecks)
		w := p.putVersioned(t, owner, "/api/settings/checks", uint64(before.Version), partBody(t, settings.PartChecks, wire.ChecksSettings{QuickIntervalMinutes: 10}))
		env := decodeAnswer[httpwire.Envelope](t, "the invalid save", w, http.StatusBadRequest)
		if env.Code != wire.CodeInvalidBody || len(env.Fields) != 1 || env.Fields[0].Path != "quick_interval_minutes" {
			t.Errorf("the invalid save answered %s, want invalid_body naming quick_interval_minutes", w.Body)
		}
		if after := p.getPart(t, owner, settings.PartChecks); after.Version != before.Version {
			t.Errorf("the invalid save left version %d, want %d", after.Version, before.Version)
		}
	})
	t.Run("an address the client refuses is answered in its words", func(t *testing.T) {
		before := p.getPart(t, owner, settings.PartConnections)
		w := p.putVersioned(t, owner, "/api/settings/connections", uint64(before.Version),
			partBody(t, settings.PartConnections, wire.ConnectionsSettings{Sonarr: wire.ArrConnection{Enabled: true, URL: "http://nas/a%2Fb"}}))
		env := decodeAnswer[httpwire.Envelope](t, "the invalid save", w, http.StatusBadRequest)
		if want := "sonarr.url: " + (&httpclient.BaseURLError{Reason: httpclient.BaseURLPath}).Advice(); env.Message != want {
			t.Errorf("the save answered %q, want %q", env.Message, want)
		}
	})
	for _, target := range []string{"/api/settings/alerting", "/api/settings/display"} {
		t.Run("PUT "+strings.ReplaceAll(target, "/", " ")+" answers not_found", func(t *testing.T) {
			wantRouteError(t, target, p.putVersioned(t, owner, target, 0, `{}`), http.StatusNotFound, wire.CodeNotFound)
		})
	}
}

// TestSettingsSecretsCrossAsStates: a part's stored secrets answer as
// states by path, never as values; a session's save of a new arr key is
// used by the next walk with no restart, its gate accepts it, and the old
// key's disable record goes.
func TestSettingsSecretsCrossAsStates(t *testing.T) {
	t.Parallel()
	const rotated = "rotated-sonarr-key"
	up := newUpstreamFakes(t)
	p := newPassHarness(t, up, harnessOptions{})
	owner := p.ownerSession(t, time.Now())
	serveFactsLibrary(t, up, p.clock.now(), false)
	before := p.getPart(t, owner, settings.PartConnections)
	if got := before.Secrets["sonarr.api_key"]; got != (wire.SecretEntry{State: wire.SecretSet}) {
		t.Fatalf("the Sonarr key reads %+v, want set", got)
	}

	up.mu.Lock()
	up.sonarrStatus = http.StatusUnauthorized
	up.mu.Unlock()
	p.run(t.Context(), passes.KindFull)
	if v := p.keyVerdict(t, owner, settings.SecretSonarrAPIKey); v.Verdict != wire.KeyCredentialDisabled {
		t.Fatalf("the old key after Sonarr signed a 401 = %+v, want credential_disabled", v)
	}
	up.mu.Lock()
	up.sonarrStatus = 0
	up.mu.Unlock()
	up.rotateSonarrKey(rotated)

	c := connectionsSave(before.Connections)
	c.Sonarr.APIKey = new(httpwire.NewSecret(rotated))
	w := p.putVersioned(t, owner, "/api/settings/connections", uint64(before.Version), partBody(t, settings.PartConnections, c))
	if strings.Contains(w.Body.String(), rotated) || strings.Contains(w.Body.String(), harnessKeys.sonarrKey) {
		t.Errorf("the save answered a key's value: %s", w.Body)
	}
	saved := decodeAnswer[wire.SettingsSaved](t, "the Connections save", w, http.StatusOK)
	if got := saved.Secrets["sonarr.api_key"]; got != (wire.SecretEntry{State: wire.SecretSet, Change: wire.SecretReplaced}) {
		t.Errorf("the save answered the Sonarr key as %+v, want set and replaced", got)
	}

	before = p.getPart(t, owner, settings.PartConnections)
	calls := up.fakeCalls(fakeSonarr)
	if rep := p.run(t.Context(), passes.KindFull); rep.Failed || len(rep.Skipped) != 0 || up.fakeCalls(fakeSonarr) == calls {
		t.Fatalf("the next full check = %+v, want Sonarr walked with the saved key", rep)
	}
	if v := p.keyVerdict(t, owner, settings.SecretSonarrAPIKey); v.Verdict != wire.KeyAccepted || v.DisabledAt != nil {
		t.Errorf("the saved key = %+v, want accepted", v)
	}
	at, err := p.c.gates.DisabledAt(t.Context(), gates.Sonarr, harnessKeys.outbound().sonarr)
	if err != nil || !at.IsZero() {
		t.Errorf("the replaced key's disable record = %v, %v, want none", at, err)
	}
	if before.Version != saved.Version {
		t.Errorf("the walk wrote the Connections part: version %d, want %d", before.Version, saved.Version)
	}
}

// TestAKeySavedAgainKeepsItsRecord: saving an arr's key again unchanged
// forgets none of its gate's records, so a turned-off key stays off.
func TestAKeySavedAgainKeepsItsRecord(t *testing.T) {
	t.Parallel()
	up := newUpstreamFakes(t)
	p := newPassHarness(t, up, harnessOptions{})
	owner := p.ownerSession(t, time.Now())
	serveFactsLibrary(t, up, p.clock.now(), false)
	up.mu.Lock()
	up.sonarrStatus = http.StatusUnauthorized
	up.mu.Unlock()
	p.run(t.Context(), passes.KindFull)
	if v := p.keyVerdict(t, owner, settings.SecretSonarrAPIKey); v.Verdict != wire.KeyCredentialDisabled {
		t.Fatalf("the key after Sonarr signed a 401 = %+v, want credential_disabled", v)
	}
	got := p.getPart(t, owner, settings.PartConnections)
	c := connectionsSave(got.Connections)
	c.Sonarr.APIKey = new(httpwire.NewSecret(harnessKeys.sonarrKey))
	w := p.putVersioned(t, owner, "/api/settings/connections", uint64(got.Version), partBody(t, settings.PartConnections, c))
	decodeAnswer[wire.SettingsSaved](t, "the Connections save", w, http.StatusOK)
	at, err := p.c.gates.DisabledAt(t.Context(), gates.Sonarr, harnessKeys.outbound().sonarr)
	if err != nil || at.IsZero() {
		t.Errorf("the key saved again has disable record %v, %v; want it kept", at, err)
	}
	if v := p.keyVerdict(t, owner, settings.SecretSonarrAPIKey); v.Verdict != wire.KeyCredentialDisabled || v.DisabledAt == nil {
		t.Errorf("the key saved again = %+v, want still credential_disabled with its time", v)
	}
}

// TestAClearedIndexerKeyIsNoLongerJudged: an Indexer save applies at once,
// so once the Prowlarr key is cleared in Settings no gate sends a key and
// the credentials detail shows it not set, with no verdict.
func TestAClearedIndexerKeyIsNoLongerJudged(t *testing.T) {
	t.Parallel()
	up := newUpstreamFakes(t)
	p := newPassHarness(t, up, harnessOptions{feed: true})
	owner := p.ownerSession(t, time.Now())
	got := p.getPart(t, owner, settings.PartIndexer)
	x := indexerSave(got.Indexer)
	x.Clear = []string{"prowlarr_key"}
	w := p.putVersioned(t, owner, "/api/settings/indexer", uint64(got.Version), partBody(t, settings.PartIndexer, x))
	saved := decodeAnswer[wire.SettingsSaved](t, "the Indexer save", w, http.StatusOK)
	if e := saved.Secrets["prowlarr_key"]; e.Change != wire.SecretCleared {
		t.Fatalf("the save answered the Prowlarr key as %+v, want cleared", e)
	}
	if v := p.keyVerdict(t, owner, settings.SecretProwlarrKey); v.State != wire.SecretNotSet || v.Verdict != "" || v.Upstream != "" {
		t.Errorf("the cleared Prowlarr key's line = %+v, want not_set with no verdict", v)
	}
}

// TestLogLevelSaveTakesEffectOnTheNextLine sets the level of the logger
// the daemon installed: the next line logs at the new level.
func TestLogLevelSaveTakesEffectOnTheNextLine(t *testing.T) {
	prevLogger, prevLevel := slog.Default(), logLevel
	t.Cleanup(func() {
		slog.SetDefault(prevLogger)
		logLevel = prevLevel
	})
	var out lockedBuffer
	configureLogger(&out, slog.LevelInfo, slogx.JSON)
	p := newPassHarness(t, newUpstreamFakes(t), harnessOptions{})
	owner := p.ownerSession(t, time.Now())
	set := func(level string) {
		t.Helper()
		if w := p.call(t, owner, http.MethodPost, "/api/log-level/set", []byte(`{"level":"`+level+`"}`)); w.Code != http.StatusNoContent {
			t.Fatalf("PUT log-level %s = %d %s, want 204", level, w.Code, w.Body)
		}
	}
	const probe = "log level probe"
	out.take()
	slog.Debug(probe)
	if bytes.Contains(out.take(), []byte(probe)) {
		t.Fatal("a debug line logged at the info level")
	}
	set("debug")
	slog.Debug(probe)
	if !bytes.Contains(out.take(), []byte(probe)) {
		t.Error("the debug line after the debug save did not log")
	}
	set("error")
	slog.Warn(probe)
	if bytes.Contains(out.take(), []byte(probe)) {
		t.Error("a warning logged after the error save")
	}
}

func TestStoreRoutes(t *testing.T) {
	t.Parallel()
	up := newUpstreamFakes(t)
	p := newPassHarness(t, up, harnessOptions{})
	owner := p.ownerSession(t, time.Now())
	checks := p.getPart(t, owner, settings.PartChecks)
	p.putVersioned(t, owner, "/api/settings/checks", uint64(checks.Version), partBody(t, settings.PartChecks, wire.ChecksSettings{QuickIntervalMinutes: 60}))

	t.Run("verify answers no fault on a sound store", func(t *testing.T) {
		for name, c := range map[string]credential{"the session": owner, "an admin key": p.ownerKey(t, allOfThe...)} {
			got := decodeAnswer[wire.StoreVerify](t, "verify as "+name, p.call(t, c, http.MethodPost, "/api/store/verify", nil), http.StatusOK)
			if len(got.Faults) != 0 {
				t.Errorf("verify as %s = %+v, want no fault", name, got.Faults)
			}
		}
	})
	t.Run("the backup download is a backup of the store", func(t *testing.T) {
		w := p.call(t, owner, http.MethodGet, "/api/store/backup", nil)
		if w.Code != http.StatusOK || w.Header().Get("Content-Type") != "application/octet-stream" {
			t.Fatalf("the backup download = %d %q, want 200 application/octet-stream", w.Code, w.Header().Get("Content-Type"))
		}
		s, dir := newStoreSchema(time.Now), t.TempDir()
		if err := os.Mkdir(store.BackupsDir(dir), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(store.BackupsDir(dir), "download.db"), w.Body.Bytes(), 0o600); err != nil {
			t.Fatal(err)
		}
		if code := runStoreCommand([]string{"restore", "download.db"}, dir, t.Output(), t.Output()); code != 0 {
			t.Fatalf("restoring the download exits %d", code)
		}
		dl, err := store.Open(t.Context(), dir, store.Options{Build: "test"})
		if err != nil {
			t.Fatalf("the download does not open: %v", err)
		}
		defer func() { _ = dl.Close() }()
		if _, err := dl.People(); err != nil {
			t.Errorf("beside the download the people's file = %v, want an empty one", err)
		}
		var c settings.Checks
		if err := dl.View(t.Context(), func(r *store.ReadTx) (err error) {
			c, err = s.settings.Checks(r)
			return err
		}); err != nil {
			t.Fatal(err)
		}
		if c.QuickIntervalMinutes != 60 {
			t.Errorf("the download's Checks part = %+v, want the saved 60 minutes", c)
		}
	})
}

// TestRejudgingWriteNamesOneOp: a Filters save that re-judges, and an
// override removal, are each one op whose unknown end answers
// outcome_unknown and logs one ERROR naming it.
func TestRejudgingWriteNamesOneOp(t *testing.T) {
	t.Run("a Filters save that re-judges", func(t *testing.T) {
		rec := capture.Default(t)
		p := newPassHarness(t, newUpstreamFakes(t), harnessOptions{})
		triageFixture(t, p)
		owner := p.ownerSession(t, time.Now())
		filters := p.getPart(t, owner, settings.PartFilters)
		f := *filters.Filters
		f.RequireDualAudio = true
		storetest.LoseTrack(t, p.armed.db, storetest.Lost)
		wantRouteError(t, "the re-judging save", p.putVersioned(t, owner, "/api/settings/filters", uint64(filters.Version), partBody(t, settings.PartFilters, f)),
			http.StatusBadGateway, wire.CodeOutcomeUnknown)
		wantOneWriteFailed(t, rec, settings.OpSave)
	})
	t.Run("an override removal", func(t *testing.T) {
		rec := capture.Default(t)
		p := newPassHarness(t, newUpstreamFakes(t), harnessOptions{})
		triageFixture(t, p)
		p.saveOverride(t, 1001, movieOverride(1001, movedTMDB(1001)))
		o, _ := p.storedOverride(t, 1001)
		storetest.LoseTrack(t, p.armed.db, storetest.Lost)
		if err := p.c.RemoveOverride(t.Context(), 1001, o.Stamp.Tag); !errors.Is(err, store.ErrUnknown) {
			t.Fatalf("the removal whose end nobody knows = %v, want ErrUnknown", err)
		}
		wantOneWriteFailed(t, rec, overrides.OpRemove)
	})
}
