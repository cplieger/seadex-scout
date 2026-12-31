package main

import (
	"bytes"
	"encoding/json/v2"
	"errors"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/cplieger/go/core/slogx"
	"github.com/cplieger/go/core/slogx/capture"
	"github.com/cplieger/go/sqlitestore/storetest"
	"github.com/cplieger/go/storewire/settingsapi"
	"github.com/cplieger/seadex-scout/internal/gates"
	"github.com/cplieger/seadex-scout/internal/library"
	"github.com/cplieger/seadex-scout/internal/overrides"
	"github.com/cplieger/seadex-scout/internal/passes"
	"github.com/cplieger/seadex-scout/internal/settings"
	"github.com/cplieger/seadex-scout/internal/store"
	"github.com/cplieger/seadex-scout/internal/view"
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
		id, err := strconv.Atoi(name)
		if err != nil {
			return err
		}
		o, _, err := p.deps.schema.overrides.Get(r, id)
		if err == nil && o.Version == version {
			tag, err = p.deps.schema.overrides.Tag(r, id)
		}
		return err
	})
	return tag
}

func asJSON(t harnessT, v any) string {
	t.Helper()
	b, err := json.Marshal(v, json.Deterministic(true))
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// TestSectionsSavedThroughTheAPIAreInForce: a person and an API key save each section,
// and once that is answered the app goes by it: a read answers the same, and nothing waits
// for a restart.
func TestSectionsSavedThroughTheAPIAreInForce(t *testing.T) {
	t.Parallel()
	up := newUpstreamFakes(t)
	p := newPassHarness(t, up, harnessOptions{})
	other := settings.ArrConnection{Enabled: true, URL: settings.Address(up.radarr.URL + "/other")}
	for who, c := range map[string]credential{"a person": p.ownerSession(t, time.Now()), "a key": p.ownerKey(t, allOfThe...)} {
		inForce := func(name string, is bool) {
			t.Helper()
			if !is {
				t.Errorf("%s: the save of %s was answered before it was in force", who, name)
			}
		}
		saveThrough(t, p, c, settings.SectionSonarr, other)
		inForce("sonarr", p.c.fetch.applied.connections.Sonarr == other)
		saveThrough(t, p, c, settings.SectionIndexer, settings.Indexer{NyaaTorznabURL: settings.TorznabAddress(up.prowlarr.URL + "/2/api")})
		inForce("indexer", p.c.fetch.upstream().NyaaTorznabURL == up.prowlarr.URL+"/2/api")
		saveThrough(t, p, c, settings.SectionChecks, settings.Checks{QuickIntervalMinutes: 60, KeepDays: 90})
		inForce("checks", p.c.cadence.Load() == passes.Scheduled(time.Hour))
		saveThrough(t, p, c, settings.SectionFilters, wholeFilters(&settings.Filters{ArrTagsExclude: []settings.ArrTag{"4k"}}))
		inForce("filters", slices.Equal(p.c.fetch.arrs.tags.exclude, []string{"4k"}))
		saveThrough(t, p, c, settings.SectionDisplay, settings.Display{Columns: []settings.Column{"title", "verdict"}})
		saveThrough(t, p, c, settings.SectionLog, settings.Log{Level: "debug"})
		inForce("log", p.c.level.Level() == slog.LevelDebug)

		saveThrough(t, p, c, settings.SectionSonarr, settings.ArrConnection{Enabled: true, URL: settings.Address(up.sonarr.URL)})
		saveThrough(t, p, c, settings.SectionIndexer, settings.Indexer{})
		saveThrough(t, p, c, settings.SectionChecks, settings.Checks{QuickIntervalMinutes: 15, KeepDays: 90})
		saveThrough(t, p, c, settings.SectionFilters, wholeFilters(&settings.Filters{}))
		saveThrough(t, p, c, settings.SectionLog, settings.Log{Level: "info"})
	}
}

// saveThrough saves v as section name through the API, and holds the answer to what a
// read answers then.
func saveThrough[T any](t harnessT, p *passHarness, c credential, name string, v T, secrets ...string) {
	t.Helper()
	w := p.putSection(t, c, name, section[T](t, p, c, name).Tag, v, secrets...)
	saved := decodeAnswer[settingsapi.View[T]](t, "the save of "+name, w, http.StatusOK)
	if got, want := asJSON(t, saved), asJSON(t, section[T](t, p, c, name)); got != want || asJSON(t, saved.Value) != asJSON(t, v) {
		t.Errorf("the save of %s answered %s, a read then %s", name, got, want)
	}
}

// TestAFileOfSettingsMovesToAnotherInstallation: a second, empty one takes the exported
// file and goes by it at once. It asks for the keys, which the file does not have, and
// keeps what belongs to it.
func TestAFileOfSettingsMovesToAnotherInstallation(t *testing.T) {
	t.Parallel()
	const key = "sentinel-sonarr-key"
	up := newUpstreamFakes(t)
	from := newPassHarness(t, up, harnessOptions{})
	owner := from.ownerSession(t, time.Now())
	saveThrough(t, from, owner, settings.SectionSonarr, settings.ArrConnection{Enabled: true, URL: settings.Address(up.sonarr.URL + "/moved")}, "api_key", key)
	saveThrough(t, from, owner, settings.SectionChecks, settings.Checks{QuickIntervalMinutes: 60, KeepDays: 120})
	saveThrough(t, from, owner, settings.SectionLog, settings.Log{Level: "debug"})
	file := from.call(t, owner, http.MethodGet, "/api/settings/export", nil)
	if file.Code != http.StatusOK || strings.Contains(file.Body.String(), key) {
		t.Fatalf("the export = %d, with the key in it %t", file.Code, strings.Contains(file.Body.String(), key))
	}

	to := newPassHarness(t, newUpstreamFakes(t), harnessOptions{noSeed: true})
	owner = to.ownerSession(t, time.Now())
	got := decodeAnswer[settingsapi.Imported](t, "the import", to.call(t, owner, http.MethodPost, "/api/settings/import", file.Body.Bytes()), http.StatusOK)
	if !slices.Contains(got.SecretsMissing, "sonarr.api_key") || !slices.Equal(got.Kept, []string{settings.SectionLog}) {
		t.Errorf("the import answered %+v, want Sonarr's key asked for and the log kept", got)
	}
	is := to.c.fetch.applied
	if string(is.connections.Sonarr.URL) != up.sonarr.URL+"/moved" || is.checks.KeepDays != 120 || to.c.cadence.Load() != passes.Scheduled(time.Hour) || to.c.level.Level() != slog.LevelInfo {
		t.Errorf("in force are %+v, %+v and the log level %v", is.connections, is.checks, to.c.level.Level())
	}
	if v := section[settings.ArrConnection](t, to, owner, settings.SectionSonarr); v.Secrets["api_key"] != "again" {
		t.Errorf("Sonarr's key is %q, want it to be typed again", v.Secrets["api_key"])
	}
}

// TestAFiltersSaveJudgesAnew: once a save of the filters is answered, every copy stands
// as they judge it, changed in one step.
func TestAFiltersSaveJudgesAnew(t *testing.T) {
	t.Parallel()
	p := newPassHarness(t, newUpstreamFakes(t), harnessOptions{})
	triageFixture(t, p)
	owner, before := p.ownerSession(t, time.Now()), p.copies(t)
	saveThrough(t, p, owner, settings.SectionFilters, wholeFilters(&settings.Filters{RequireDualAudio: true}))
	steps := map[uint64]bool{}
	for k, c := range p.copies(t) {
		if before[k].StateSeq != c.StateSeq {
			steps[c.StateSeq] = true
		}
	}
	if len(steps) != 1 {
		t.Errorf("require_dual_audio changed copies in the steps %v, want one", steps)
	}
}

// TestASavedKeyIsUsedAtOnce: a session's save of a new arr key is used by the next walk
// with no restart, its gate accepts it, and the old key's disable record goes.
func TestASavedKeyIsUsedAtOnce(t *testing.T) {
	t.Parallel()
	const rotated = "rotated-sonarr-key"
	up := newUpstreamFakes(t)
	p := newPassHarness(t, up, harnessOptions{})
	owner := p.ownerSession(t, time.Now())
	serveFactsLibrary(t, up, p.clock.now(), false)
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

	is := section[settings.ArrConnection](t, p, owner, settings.SectionSonarr)
	saveThrough(t, p, owner, settings.SectionSonarr, is.Value, "api_key", rotated)
	calls := up.fakeCalls(fakeSonarr)
	if rep := p.run(t.Context(), passes.KindFull); rep.Failed || rep.Degraded != "" || up.fakeCalls(fakeSonarr) == calls {
		t.Fatalf("the next full check = %+v, want Sonarr walked with the saved key", rep)
	}
	if v := p.keyVerdict(t, owner, settings.SecretSonarrAPIKey); v.Verdict != wire.KeyAccepted || v.DisabledAt != nil {
		t.Errorf("the saved key = %+v, want accepted", v)
	}
	at, err := p.c.fetch.gates.DisabledAt(t.Context(), gates.Sonarr, harnessKeys.outbound().sonarr)
	if err != nil || !at.IsZero() {
		t.Errorf("the replaced key's disable record = %v, %v, want none", at, err)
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
	is := section[settings.ArrConnection](t, p, owner, settings.SectionSonarr)
	saveThrough(t, p, owner, settings.SectionSonarr, is.Value, "api_key", harnessKeys.sonarrKey)
	at, err := p.c.fetch.gates.DisabledAt(t.Context(), gates.Sonarr, harnessKeys.outbound().sonarr)
	if err != nil || at.IsZero() {
		t.Errorf("the key saved again has disable record %v, %v; want it kept", at, err)
	}
	if v := p.keyVerdict(t, owner, settings.SecretSonarrAPIKey); v.Verdict != wire.KeyCredentialDisabled || v.DisabledAt == nil {
		t.Errorf("the key saved again = %+v, want still credential_disabled with its time", v)
	}
}

// TestAClearedIndexerKeyIsNoLongerJudged: a save applies at once,
// so once the Prowlarr key is cleared in Settings no gate sends a key and
// the credentials detail shows it not set, with no verdict.
func TestAClearedIndexerKeyIsNoLongerJudged(t *testing.T) {
	t.Parallel()
	up := newUpstreamFakes(t)
	p := newPassHarness(t, up, harnessOptions{feed: true})
	owner := p.ownerSession(t, time.Now())
	is := section[settings.Indexer](t, p, owner, settings.SectionIndexer)
	r := p.request(t, owner, http.MethodPut, "/api/settings/indexer", []byte(`{"value":`+asJSON(t, is.Value)+`,"clear":["prowlarr_key"]}`))
	r.Header.Set("If-Match", strconv.Quote(is.Tag))
	if saved := decodeAnswer[settingsapi.View[settings.Indexer]](t, "the save", p.serveDaemon(t, r), http.StatusOK); saved.Secrets["prowlarr_key"] != "not_set" {
		t.Fatalf("the save answered the secrets %v, want no Prowlarr key", saved.Secrets)
	}
	if v := p.keyVerdict(t, owner, settings.SecretProwlarrKey); v.State != "not_set" || v.Verdict != "" || v.Upstream != "" {
		t.Errorf("the cleared Prowlarr key's line = %+v, want not_set with no verdict", v)
	}
}

// TestLogLevelHoldsFromTheNextLineOn: the level of the logger the daemon installed is the
// saved one at once, and after a restart.
func TestLogLevelHoldsFromTheNextLineOn(t *testing.T) {
	prevLogger, prevLevel := slog.Default(), logLevel
	t.Cleanup(func() {
		slog.SetDefault(prevLogger)
		logLevel = prevLevel
	})
	var out lockedBuffer
	setLogger(slogx.Options{Format: slogx.JSON, Output: &out})
	o := harnessOptions{level: logLevel}
	p := newPassHarness(t, newUpstreamFakes(t), o)
	owner := p.ownerSession(t, time.Now())
	const probe = "log level probe"
	logged := func(level slog.Level) bool {
		out.take()
		slog.Log(t.Context(), level, probe)
		return bytes.Contains(out.take(), []byte(probe))
	}
	if logged(slog.LevelDebug) || !logged(slog.LevelInfo) {
		t.Fatal("before any save the log is not at info")
	}
	saveThrough(t, p, owner, settings.SectionLog, settings.Log{Level: "debug"})
	if !logged(slog.LevelDebug) {
		t.Error("the debug line after the debug save did not log")
	}
	saveThrough(t, p, owner, settings.SectionLog, settings.Log{Level: "error"})
	if logged(slog.LevelWarn) {
		t.Error("a warning logged after the error save")
	}
	logLevel.Set(slog.LevelInfo)
	p.reopen(t, o)
	if logged(slog.LevelWarn) || !logged(slog.LevelError) {
		t.Error("after a restart the log is not at the saved level")
	}
}

func TestStoreRoutes(t *testing.T) {
	t.Parallel()
	up := newUpstreamFakes(t)
	p := newPassHarness(t, up, harnessOptions{})
	owner := p.ownerSession(t, time.Now())
	saveThrough(t, p, owner, settings.SectionChecks, settings.Checks{QuickIntervalMinutes: 60, KeepDays: 90})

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
			c, err = settings.Valid(s.settings.Checks.Get(r.SQL()))
			return err
		}); err != nil {
			t.Fatal(err)
		}
		if c.QuickIntervalMinutes != 60 {
			t.Errorf("the download's checks = %+v, want the saved 60 minutes", c)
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
		tag := section[settings.Filters](t, p, owner, settings.SectionFilters).Tag
		storetest.LoseTrack(t, p.armed.db, storetest.Lost)
		wantRouteError(t, "the re-judging save", p.putSection(t, owner, settings.SectionFilters, tag, wholeFilters(&settings.Filters{RequireDualAudio: true})),
			http.StatusBadGateway, wire.CodeOutcomeUnknown)
		// The store hears of a save the library made just after its answer.
		for end := time.Now().Add(10 * time.Second); p.armed.unknown.Load() == 0 && time.Now().Before(end); {
			time.Sleep(5 * time.Millisecond)
		}
		wantOneWriteFailed(t, rec, store.OpSettings)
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

// TestAnImportJudgesOnce: a file that turns Radarr off and brings another filter has the
// copies judged once, under both.
func TestAnImportJudgesOnce(t *testing.T) {
	t.Parallel()
	up := newUpstreamFakes(t)
	p := newPassHarness(t, up, harnessOptions{feed: true})
	owner := p.ownerSession(t, time.Now())
	f := skipFixture()
	firstFullCheck(t, p, &f)
	arrs := settings.Connections{
		Sonarr: settings.ArrConnection{Enabled: true, URL: settings.Address(up.sonarr.URL)},
		Radarr: settings.ArrConnection{URL: settings.Address(up.radarr.URL)},
	}
	p.saveSettings(t, &arrs)
	p.saveSettings(t, &settings.Filters{RequireDualAudio: true})
	file := p.call(t, owner, http.MethodGet, "/api/settings/export", nil)
	arrs.Radarr.Enabled = true
	p.saveSettings(t, &arrs)
	p.saveSettings(t, &settings.Filters{})
	p.feed.take()

	decodeAnswer[settingsapi.Imported](t, "the import", p.call(t, owner, http.MethodPost, "/api/settings/import", file.Body.Bytes()), http.StatusOK)
	if n := len(p.feed.take()); n != 1 {
		t.Errorf("the import judged %d times, want once", n)
	}
	got := p.copies(t)
	if n := len(copiesOf(got, library.ArrRadarr)); n != 0 {
		t.Errorf("%d copies of Radarr after the import, want none", n)
	}
	k := view.Key{Arr: library.ArrSonarr, AniListID: 2}
	if a := got[k].Judged.Action; a != string(wire.ActionNoneFiltered) {
		t.Errorf("%v after the import = %q, want %s as the imported filter judges it", k, a, wire.ActionNoneFiltered)
	}
	p.saveSettings(t, &settings.Filters{})
	if n := len(p.feed.take()); n != 1 {
		t.Errorf("the save after the import judged %d times, want once", n)
	}
}
