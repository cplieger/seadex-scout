package main

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"log/slog"
	"maps"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/cplieger/bolttable"
	"github.com/cplieger/go/httpwire"
	"github.com/cplieger/go/slogx"
	"github.com/cplieger/go/slogx/capture"
	"github.com/cplieger/seadex-scout/internal/gates"
	"github.com/cplieger/seadex-scout/internal/inputs"
	"github.com/cplieger/seadex-scout/internal/overrides"
	"github.com/cplieger/seadex-scout/internal/passes"
	"github.com/cplieger/seadex-scout/internal/settings"
	"github.com/cplieger/seadex-scout/internal/store"
	"github.com/cplieger/seadex-scout/internal/wire"
	"github.com/cplieger/seadex-scout/internal/wirespec"
)

// putVersioned sends PUT target with body as c, naming the tag of version
// in If-Match as the shipped client does.
func (p *passHarness) putVersioned(t harnessT, c credential, target string, version uint64, body string) *httptest.ResponseRecorder {
	t.Helper()
	r := p.request(t, c, http.MethodPut, target, []byte(body))
	r.Header.Set("If-Match", strconv.Quote(p.tagAt(version)))
	return p.serveDaemon(r)
}

// tagAt is the If-Match tag of a row at version in the harness's store
// open, written out here so TestStaleTag's read tags check the server's.
func (p *passHarness) tagAt(version uint64) string {
	epoch := p.c.db.db.Epoch()
	sum := sha256.Sum256(append([]byte("httpwire tag\x00"), epoch[:]...))
	return hex.EncodeToString(sum[:8]) + "." + strconv.FormatUint(version, 10)
}

// getPart is GET /api/v1/settings/{name} as c.
func (p *passHarness) getPart(t harnessT, c credential, name settings.PartName) wire.Settings {
	t.Helper()
	return decodeAnswer[wire.Settings](t, "GET "+string(name), p.call(t, c, http.MethodGet, "/api/v1/settings/"+string(name), nil), http.StatusOK)
}

// partBody is a settings save's body carrying v as the part named name.
func partBody(t harnessT, name settings.PartName, v any) string {
	t.Helper()
	b, err := json.Marshal(map[string]any{string(name): v})
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func asJSON(t harnessT, v any) string {
	t.Helper()
	b, err := json.Marshal(v)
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
	return wire.IndexerSave{NyaaTorznabURL: x.NyaaTorznabURL, ABTorznabURL: x.ABTorznabURL, ExpectedCallers: x.ExpectedCallers}
}

func securitySave(s *wire.SecuritySettings) wire.SecuritySave {
	return wire.SecuritySave{
		PublicURL: s.PublicURL, SessionIdleMinutes: s.SessionIdleMinutes, SessionAbsoluteMinutes: s.SessionAbsoluteMinutes,
		RequireSecondFactor: s.RequireSecondFactor,
		OIDC: wire.OIDCSave{
			Issuer: s.OIDC.Issuer, ClientID: s.OIDC.ClientID, Label: s.OIDC.Label, Enabled: s.OIDC.Enabled,
			MultiFactorClaim: s.OIDC.MultiFactorClaim, MultiFactorValues: s.OIDC.MultiFactorValues,
		},
	}
}

// settingsEdit is one save of a part through its route: the body it sends,
// edited from the part a GET answered.
type settingsEdit struct {
	name   settings.PartName
	target string
	body   func(t harnessT, got *wire.PartSettings) string
}

// settingsEdits change one field of each savable part. The Connections,
// Indexer and Security edits change a field an API key may not write.
func settingsEdits(up *upstreamFakes) []settingsEdit {
	return []settingsEdit{
		{settings.PartConnections, "/api/v1/settings/connections", func(t harnessT, got *wire.PartSettings) string {
			c := connectionsSave(got.Connections)
			c.Sonarr.URL = up.radarr.URL
			return partBody(t, settings.PartConnections, c)
		}},
		{settings.PartChecks, "/api/v1/settings/checks", func(t harnessT, _ *wire.PartSettings) string {
			return partBody(t, settings.PartChecks, wire.ChecksSettings{QuickIntervalMinutes: 60})
		}},
		{settings.PartFilters, "/api/v1/settings/filters", func(t harnessT, got *wire.PartSettings) string {
			f := *got.Filters
			f.ArrTagsExclude = []string{"4k"}
			return partBody(t, settings.PartFilters, f)
		}},
		{settings.PartIndexer, "/api/v1/settings/indexer", func(t harnessT, got *wire.PartSettings) string {
			x := indexerSave(got.Indexer)
			x.NyaaTorznabURL = up.prowlarr.URL + "/2/api"
			return partBody(t, settings.PartIndexer, x)
		}},
		{settings.PartSecurity, "/api/v1/settings/security", func(t harnessT, got *wire.PartSettings) string {
			s := securitySave(got.Security)
			s.SessionIdleMinutes = 30
			return partBody(t, settings.PartSecurity, s)
		}},
		{settings.PartDisplay, "/api/v1/me/display", func(t harnessT, got *wire.PartSettings) string {
			d := *got.Display
			d.Columns = []string{"title", "verdict"}
			return asJSON(t, d)
		}},
	}
}

func TestSettingsRoutesAnswerThePartAsAReadDoes(t *testing.T) {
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
	p := newPassHarness(t, newUpstreamFakes(t), harnessOptions{})
	triageFixture(t, p)
	owner := p.ownerSession(t, time.Now())
	before := p.copies(t)
	got := p.getPart(t, owner, settings.PartFilters)
	f := *got.Filters
	f.RequireDualAudio = true
	saved := decodeAnswer[wire.SettingsSaved](t, "the Filters save", p.putVersioned(t, owner, "/api/v1/settings/filters", uint64(got.Version), partBody(t, settings.PartFilters, f)), http.StatusOK)
	if saved.Changed == nil || saved.Seq == nil || *saved.Changed == 0 {
		t.Fatalf("the save answered changed %v and seq %v, want the copies require_dual_audio re-judged", saved.Changed, saved.Seq)
	}
	wantRejudgeStamped(t, "the Filters save", before, p.copies(t), int(*saved.Changed), uint64(*saved.Seq))
}

// TestFiltersSavePrunesTheTagCensus: a Filters save that removes the last
// filter naming a gone tag deletes its census row in the save's own
// transaction, so the next read no longer lists it.
func TestFiltersSavePrunesTheTagCensus(t *testing.T) {
	p := newPassHarness(t, newUpstreamFakes(t), harnessOptions{})
	owner := p.ownerSession(t, time.Now())
	got := p.getPart(t, owner, settings.PartFilters)
	f := *got.Filters
	f.ExcludeTags = map[string][]string{"old tag": {"feed"}, "kept tag": {"report"}}
	decodeAnswer[wire.SettingsSaved](t, "the first Filters save", p.putVersioned(t, owner, "/api/v1/settings/filters", uint64(got.Version), partBody(t, settings.PartFilters, f)), http.StatusOK)
	named := func(tag string) bool { return tag == "old tag" || tag == "kept tag" }
	err := p.c.db.db.Write(t.Context(), opTestInputs, func(tx *store.Tx) error {
		census := []inputs.TagCount{{Tag: "old tag", Label: "Old Tag", Torrents: 3}, {Tag: "kept tag", Label: "Kept Tag", Torrents: 1}}
		if err := p.deps.schema.inputs.ApplyCensus(tx, census, named, p.clock.now()); err != nil {
			return err
		}
		return p.deps.schema.inputs.ApplyCensus(tx, nil, named, p.clock.now())
	})
	if err != nil {
		t.Fatal(err)
	}
	tags := func(t *testing.T) map[string]wire.TagState {
		t.Helper()
		out := map[string]wire.TagState{}
		for _, tag := range decodeAnswer[wire.Tags](t, "GET /api/v1/tags", p.call(t, owner, http.MethodGet, "/api/v1/tags", nil), http.StatusOK).Tags {
			out[tag.Tag] = tag.State
		}
		return out
	}
	if before := tags(t); before["old tag"] != wire.TagNoLongerUsed || before["kept tag"] != wire.TagNoLongerUsed {
		t.Fatalf("before the save, /api/v1/tags = %v, want both tags no longer used", before)
	}

	got = p.getPart(t, owner, settings.PartFilters)
	f = *got.Filters
	delete(f.ExcludeTags, "old tag")
	decodeAnswer[wire.SettingsSaved](t, "the Filters save", p.putVersioned(t, owner, "/api/v1/settings/filters", uint64(got.Version), partBody(t, settings.PartFilters, f)), http.StatusOK)
	after := tags(t)
	if state, listed := after["old tag"]; listed {
		t.Errorf("after the save, old tag is listed %s, want its row deleted", state)
	}
	if after["kept tag"] != wire.TagNoLongerUsed {
		t.Errorf("after the save, kept tag = %q, want it no longer used: a filter still names it", after["kept tag"])
	}
}

func TestSettingsRoutesKeyGuards(t *testing.T) {
	up := newUpstreamFakes(t)
	p := newPassHarness(t, up, harnessOptions{})
	owner := p.ownerSession(t, time.Now())
	key := p.ownerKey(t, wirespec.ScopeAdmin)
	guarded := map[settings.PartName]struct {
		reason string
		field  string
	}{
		settings.PartConnections: {wirespec.PersonSecretRetarget, "sonarr.url"},
		settings.PartIndexer:     {wirespec.PersonSecretRetarget, "nyaa_torznab_url"},
		settings.PartSecurity:    {wirespec.PersonSecurityPart, ""},
	}
	for _, e := range settingsEdits(up) {
		want, isGuarded := guarded[e.name]
		if !isGuarded {
			continue
		}
		t.Run("an admin key's "+string(e.name)+" save is refused", func(t *testing.T) {
			before := p.getPart(t, owner, e.name)
			w := p.putVersioned(t, key, e.target, uint64(before.Version), e.body(t, &before.PartSettings))
			env := decodeAnswer[httpwire.Envelope](t, "the key's save", w, http.StatusForbidden)
			var fields []string
			for _, f := range env.Fields {
				fields = append(fields, f.Path)
			}
			if env.Code != wire.CodePersonRequired || env.Reason != want.reason || strings.Join(fields, " ") != want.field {
				t.Errorf("the key's save answered %s, want person_required %s naming %q", w.Body, want.reason, want.field)
			}
			if after := p.getPart(t, owner, e.name); asJSON(t, after.PartSettings) != asJSON(t, before.PartSettings) {
				t.Errorf("the refused save changed the part: %s, want %s", asJSON(t, after.PartSettings), asJSON(t, before.PartSettings))
			}
		})
		t.Run("the owner's "+string(e.name)+" save commits", func(t *testing.T) {
			before := p.getPart(t, owner, e.name)
			saved := decodeAnswer[wire.SettingsSaved](t, "the session's save", p.putVersioned(t, owner, e.target, uint64(before.Version), e.body(t, &before.PartSettings)), http.StatusOK)
			if saved.Version != before.Version+1 {
				t.Errorf("the session's save answered version %d, want %d", saved.Version, before.Version+1)
			}
		})
	}
	unguarded := []settingsEdit{
		{settings.PartConnections, "/api/v1/settings/connections", func(t harnessT, got *wire.PartSettings) string {
			c := connectionsSave(got.Connections)
			c.Radarr.Enabled = !c.Radarr.Enabled
			c.Sonarr.PublicURL = "https://sonarr.example.com"
			return partBody(t, settings.PartConnections, c)
		}},
		{settings.PartIndexer, "/api/v1/settings/indexer", func(t harnessT, got *wire.PartSettings) string {
			x := indexerSave(got.Indexer)
			x.ExpectedCallers = []wire.ExpectedCaller{{Arr: wire.ArrSonarr, Route: settings.RouteDirect, EnvKey: true}}
			return partBody(t, settings.PartIndexer, x)
		}},
	}
	for _, e := range settingsEdits(up) {
		if _, isGuarded := guarded[e.name]; !isGuarded {
			unguarded = append(unguarded, e)
		}
	}
	for _, e := range unguarded {
		t.Run("an admin key's unguarded "+string(e.name)+" save commits", func(t *testing.T) {
			before := p.getPart(t, owner, e.name)
			saved := decodeAnswer[wire.SettingsSaved](t, "the key's save", p.putVersioned(t, key, e.target, uint64(before.Version), e.body(t, &before.PartSettings)), http.StatusOK)
			if saved.Version != before.Version+1 {
				t.Errorf("the key's save answered version %d, want %d", saved.Version, before.Version+1)
			}
		})
	}
}

func TestSettingsRoutesRefusals(t *testing.T) {
	up := newUpstreamFakes(t)
	p := newPassHarness(t, up, harnessOptions{})
	owner := p.ownerSession(t, time.Now())
	for _, e := range settingsEdits(up) {
		t.Run("a stale "+string(e.name)+" save answers stale_version", func(t *testing.T) {
			before := p.getPart(t, owner, e.name)
			body := e.body(t, &before.PartSettings)
			decodeAnswer[wire.SettingsSaved](t, "the first save", p.putVersioned(t, owner, e.target, uint64(before.Version), body), http.StatusOK)
			mid := p.getPart(t, owner, e.name)
			wantRouteError(t, "the save against the old version", p.putVersioned(t, owner, e.target, uint64(before.Version), body), http.StatusPreconditionFailed, wire.CodeStaleVersion)
			if after := p.getPart(t, owner, e.name); asJSON(t, after.PartSettings) != asJSON(t, mid.PartSettings) {
				t.Errorf("the stale save changed the part: %s, want %s", asJSON(t, after.PartSettings), asJSON(t, mid.PartSettings))
			}
		})
	}
	t.Run("an invalid part answers settings_invalid naming the field", func(t *testing.T) {
		before := p.getPart(t, owner, settings.PartChecks)
		w := p.putVersioned(t, owner, "/api/v1/settings/checks", uint64(before.Version), partBody(t, settings.PartChecks, wire.ChecksSettings{QuickIntervalMinutes: 10}))
		env := decodeAnswer[httpwire.Envelope](t, "the invalid save", w, http.StatusUnprocessableEntity)
		if env.Code != wire.CodeSettingsInvalid || len(env.Fields) != 1 || env.Fields[0].Path != "quick_interval_minutes" {
			t.Errorf("the invalid save answered %s, want settings_invalid naming quick_interval_minutes", w.Body)
		}
		if after := p.getPart(t, owner, settings.PartChecks); after.Version != before.Version {
			t.Errorf("the invalid save left version %d, want %d", after.Version, before.Version)
		}
	})
	for _, target := range []string{"/api/v1/settings/alerting", "/api/v1/settings/display"} {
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
	c.Sonarr.APIKey = new(rotated)
	w := p.putVersioned(t, owner, "/api/v1/settings/connections", uint64(before.Version), partBody(t, settings.PartConnections, c))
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
	p.c.fetch.forgets.Wait()
	at, err := p.c.gates.DisabledAt(t.Context(), gates.Sonarr, harnessKeys.arrKeys().sonarr)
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
	c.Sonarr.APIKey = new(harnessKeys.sonarrKey)
	w := p.putVersioned(t, owner, "/api/v1/settings/connections", uint64(got.Version), partBody(t, settings.PartConnections, c))
	decodeAnswer[wire.SettingsSaved](t, "the Connections save", w, http.StatusOK)
	p.c.fetch.forgets.Wait()
	at, err := p.c.gates.DisabledAt(t.Context(), gates.Sonarr, harnessKeys.arrKeys().sonarr)
	if err != nil || at.IsZero() {
		t.Errorf("the key saved again has disable record %v, %v; want it kept", at, err)
	}
	if v := p.keyVerdict(t, owner, settings.SecretSonarrAPIKey); v.Verdict != wire.KeyCredentialDisabled || v.DisabledAt == nil {
		t.Errorf("the key saved again = %+v, want still credential_disabled with its time", v)
	}
}

// TestAClearedIndexerKeyKeepsItsVerdict: the Prowlarr key applies at the
// next start, so once it is cleared in Settings the credentials detail
// still judges the key the Prowlarr gates send, beside its saved state.
func TestAClearedIndexerKeyKeepsItsVerdict(t *testing.T) {
	up := newUpstreamFakes(t)
	p := newPassHarness(t, up, harnessOptions{feed: true})
	owner := p.ownerSession(t, time.Now())
	got := p.getPart(t, owner, settings.PartIndexer)
	x := indexerSave(got.Indexer)
	x.Clear = []string{"prowlarr_key"}
	w := p.putVersioned(t, owner, "/api/v1/settings/indexer", uint64(got.Version), partBody(t, settings.PartIndexer, x))
	saved := decodeAnswer[wire.SettingsSaved](t, "the Indexer save", w, http.StatusOK)
	if e := saved.Secrets["prowlarr_key"]; e.Change != wire.SecretCleared {
		t.Fatalf("the save answered the Prowlarr key as %+v, want cleared", e)
	}
	if v := p.keyVerdict(t, owner, settings.SecretProwlarrKey); v.State != wire.SecretNotSet || v.Verdict != wire.KeyAccepted || v.Upstream == "" {
		t.Errorf("the cleared Prowlarr key's line = %+v, want not_set with the bound key's accepted verdict", v)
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
		if w := p.call(t, owner, http.MethodPut, "/api/v1/log-level", []byte(`{"level":"`+level+`"}`)); w.Code != http.StatusNoContent {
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
	up := newUpstreamFakes(t)
	p := newPassHarness(t, up, harnessOptions{})
	owner := p.ownerSession(t, time.Now())
	checks := p.getPart(t, owner, settings.PartChecks)
	p.putVersioned(t, owner, "/api/v1/settings/checks", uint64(checks.Version), partBody(t, settings.PartChecks, wire.ChecksSettings{QuickIntervalMinutes: 60}))

	t.Run("verify answers no mismatch on a sound store", func(t *testing.T) {
		for name, c := range map[string]credential{"the session": owner, "an admin key": p.ownerKey(t, wirespec.ScopeAdmin)} {
			got := decodeAnswer[wire.StoreVerify](t, "verify as "+name, p.call(t, c, http.MethodPost, "/api/v1/store/verify", nil), http.StatusOK)
			if len(got.Mismatches) != 0 {
				t.Errorf("verify as %s = %+v, want no mismatch", name, got.Mismatches)
			}
		}
	})
	t.Run("the backup download is the store, and keeps nothing", func(t *testing.T) {
		backups := filepath.Join(p.dir, "backups")
		kept := func() []string {
			ents, err := os.ReadDir(backups)
			if err != nil && !os.IsNotExist(err) {
				t.Fatal(err)
			}
			var names []string
			for _, e := range ents {
				names = append(names, e.Name())
			}
			return names
		}
		keptBefore, healthBefore := kept(), p.c.db.db.BackupHealth()
		w := p.call(t, owner, http.MethodGet, "/api/v1/store/backup", nil)
		if w.Code != http.StatusOK || w.Header().Get("Content-Type") != "application/octet-stream" {
			t.Fatalf("the backup download = %d %q, want 200 application/octet-stream", w.Code, w.Header().Get("Content-Type"))
		}
		if got, want := w.Header().Get("Content-Disposition"), `attachment; filename="`+store.BackupName(p.clock.now())+`"`; got != want {
			t.Errorf("Content-Disposition = %q, want %q", got, want)
		}
		path := filepath.Join(t.TempDir(), "download.db")
		if err := os.WriteFile(path, w.Body.Bytes(), 0o600); err != nil {
			t.Fatal(err)
		}
		s, err := newStoreSchema(time.Now)
		if err != nil {
			t.Fatal(err)
		}
		dl, err := store.Open(path, s.schema, store.Options{Build: "test"})
		if err != nil {
			t.Fatalf("the download does not open: %v", err)
		}
		defer func() { _ = dl.Close() }()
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
		if got := kept(); !slices.Equal(got, keptBefore) {
			t.Errorf("the backups kept after the download = %v, want %v", got, keptBefore)
		}
		if got := p.c.db.db.BackupHealth(); got != healthBefore {
			t.Errorf("BackupHealth after the download = %+v, want %+v", got, healthBefore)
		}
	})
}

// TestRejudgingWriteNamesOneOp: a Filters save that re-judges, and an
// override removal, are each one op whose failed commit answers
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
		p.armed.arm(syscall.ENOSPC)
		wantRouteError(t, "the re-judging save", p.putVersioned(t, owner, "/api/v1/settings/filters", uint64(filters.Version), partBody(t, settings.PartFilters, f)),
			http.StatusBadGateway, wire.CodeOutcomeUnknown)
		wantOneWriteFailed(t, rec, settings.OpSave, "ENOSPC")
	})
	t.Run("an override removal", func(t *testing.T) {
		rec := capture.Default(t)
		p := newPassHarness(t, newUpstreamFakes(t), harnessOptions{})
		triageFixture(t, p)
		p.saveOverride(t, 1001, movieOverride(1001, movedTMDB(1001)))
		o, _ := p.storedOverride(t, 1001)
		p.armed.arm(syscall.ENOSPC)
		if _, err := p.c.RemoveOverride(t.Context(), 1001, o.Version); !errors.Is(err, bolttable.ErrCommit) {
			t.Fatalf("the removal whose commit failed = %v, want ErrCommit", err)
		}
		wantOneWriteFailed(t, rec, overrides.OpRemove, "ENOSPC")
	})
}
