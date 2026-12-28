package server

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"log/slog"
	"maps"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/cplieger/go/errcode"
	"github.com/cplieger/go/httpwire"
	"github.com/cplieger/go/masked"
	"github.com/cplieger/seadex-scout/internal/settings"
	"github.com/cplieger/seadex-scout/internal/store"
	"github.com/cplieger/seadex-scout/internal/wire"
	"github.com/cplieger/seadex-scout/internal/wirespec"
)

var opSavesFixture = store.Op{Name: "test.saves"}

// applyWriter commits a save straight through the settings table, its guard
// first, the way the composition's writer does.
type applyWriter struct{ f *readsFixture }

func (a applyWriter) SaveSettings(ctx context.Context, s *PartSave) (settings.Saved, error) {
	var saved settings.Saved
	err := a.f.st.Write(ctx, opSavesFixture, func(tx *store.Tx) error {
		if s.Guard != nil {
			next, err := settings.Validate(s.Part)
			if err != nil {
				return err
			}
			stored, err := a.f.rd.Settings.Part(tx.Read(), s.Part.PartName())
			if err != nil {
				return err
			}
			if err := s.Guard(stored, next, &s.Secrets); err != nil {
				return err
			}
		}
		var err error
		saved, err = a.f.rd.Settings.ApplySave(tx, &settings.Save{Part: s.Part, Secrets: s.Secrets, Loaded: s.Loaded}, readsT0)
		return err
	})
	return saved, err
}

// savesFixture is the reads fixture with a server whose saves commit through
// applyWriter.
type savesFixture struct {
	*readsFixture
	level *slog.LevelVar
	logs  *bytes.Buffer
}

func newSavesFixture(t *testing.T) *savesFixture {
	t.Helper()
	f := newReadsFixture(t)
	level := new(slog.LevelVar)
	logs := new(bytes.Buffer)
	f.srv = f.server(t, &Config{
		Log:  slog.New(slog.NewTextHandler(logs, nil)),
		Deps: Deps{Reads: f.rd, Settings: applyWriter{f: f}, LogLevel: level},
	})
	return &savesFixture{readsFixture: f, level: level, logs: logs}
}

// send serves an unsafe request as the web UI sends it.
func (f *savesFixture) send(t *testing.T, method, target, ifMatch, body string) *httptest.ResponseRecorder {
	t.Helper()
	return f.serve(t, unsafeRequest(method, target, ifMatch, body))
}

// tag is the quoted If-Match of a row at version in the fixture's store.
func (f *readsFixture) tag(version uint64) string {
	return strconv.Quote(rowTag(f.rd.Store.Epoch(), version))
}

func unsafeRequest(method, target, ifMatch, body string) *http.Request {
	r := httptest.NewRequest(method, target, strings.NewReader(body))
	r.Host = "192.0.2.10:9118"
	r.Header.Set("Wire-Version", wireVersion)
	r.Header.Set("Content-Type", "application/json")
	if ifMatch != "" {
		r.Header.Set("If-Match", ifMatch)
	}
	return r
}

func decodeSaved(t *testing.T, w *httptest.ResponseRecorder) wire.SettingsSaved {
	t.Helper()
	if w.Code != http.StatusOK {
		t.Fatalf("save = %d %s", w.Code, w.Body)
	}
	var s wire.SettingsSaved
	if err := decodeStrict(w.Body.Bytes(), &s); err != nil {
		t.Fatal(err)
	}
	return s
}

const checksBody = `{"checks":{"quick_interval_minutes":60,"trigger_only":false}}`

func TestSettingsSaveAnswersThePartAsAReadDoes(t *testing.T) {
	f := newSavesFixture(t)
	t.Run("a checks save", func(t *testing.T) {
		saved := decodeSaved(t, f.send(t, http.MethodPut, "/api/v1/settings/checks", f.tag(0), checksBody))
		read, _ := f.part(t, "checks")
		if !jsonEqual(t, saved.PartSettings, read.PartSettings) {
			t.Errorf("save answered %+v, a following GET %+v", saved.PartSettings, read.PartSettings)
		}
		if saved.Version != 1 || saved.Checks == nil || saved.Checks.QuickIntervalMinutes != 60 {
			t.Errorf("saved = %+v, want version 1 at 60 minutes", saved)
		}
		if saved.Changed != nil || saved.Seq != nil {
			t.Errorf("a save that judges nothing carries changed %v and seq %v", saved.Changed, saved.Seq)
		}
	})
	t.Run("a resave against the answered version", func(t *testing.T) {
		saved := decodeSaved(t, f.send(t, http.MethodPut, "/api/v1/settings/checks", f.tag(1), checksBody))
		if saved.Version != 2 {
			t.Errorf("version = %d, want 2", saved.Version)
		}
	})
	t.Run("a display save", func(t *testing.T) {
		saved := decodeSaved(t, f.send(t, http.MethodPut, "/api/v1/me/display", f.tag(0),
			`{"columns":["verdict"],"include_alt_upgrades":true,"shortcuts_off":false}`))
		read, _ := f.part(t, "display")
		if !jsonEqual(t, saved.PartSettings, read.PartSettings) {
			t.Errorf("save answered %+v, a following GET %+v", saved.PartSettings, read.PartSettings)
		}
		if saved.Version != 1 || saved.Display == nil || !saved.Display.IncludeAltUpgrades {
			t.Errorf("saved = %+v", saved)
		}
	})
}

func TestSettingsSaveCarriesTheRejudge(t *testing.T) {
	f := newSavesFixture(t)
	f.rd.Settings.Bind(settings.Hooks{
		Rejudge:     func(*store.Tx) (settings.Rejudged, error) { return settings.Rejudged{Changed: 3, Seq: 77}, nil },
		Unconfigure: func(*store.Tx, settings.Removed, time.Time) error { return nil },
	})
	saved := decodeSaved(t, f.send(t, http.MethodPut, "/api/v1/settings/filters", f.tag(0),
		`{"filters":{"exclude_tags":{},"arr_tags_include":[],"arr_tags_exclude":[],"ignore":[],`+
			`"exclude_remux":false,"require_dual_audio":true,"exclude_specials":false,"animebytes":false}}`))
	if saved.Changed == nil || *saved.Changed != 3 || saved.Seq == nil || *saved.Seq != 77 {
		t.Errorf("changed %v, seq %v; want 3 and 77", saved.Changed, saved.Seq)
	}
	read, _ := f.part(t, "filters")
	if !jsonEqual(t, saved.PartSettings, read.PartSettings) {
		t.Errorf("save answered %+v, a following GET %+v", saved.PartSettings, read.PartSettings)
	}
}

func jsonEqual(t *testing.T, a, b any) bool {
	t.Helper()
	ja, err := json.Marshal(a)
	if err != nil {
		t.Fatal(err)
	}
	jb, err := json.Marshal(b)
	if err != nil {
		t.Fatal(err)
	}
	return string(ja) == string(jb)
}

func TestSettingsSaveRefusals(t *testing.T) {
	f := newSavesFixture(t)
	cases := []struct {
		name, method, target, ifMatch, body string
		status                              int
		code                                errcode.Code
		fields                              []string
	}{
		{"no If-Match", http.MethodPut, "/api/v1/settings/checks", "", checksBody, 428, wire.CodeIfMatchRequired, nil},
		{"a weak If-Match", http.MethodPut, "/api/v1/settings/checks", `W/"0"`, checksBody, 400, codeIfMatchInvalid, nil},
		{"If-Match any", http.MethodPut, "/api/v1/settings/checks", "*", checksBody, 400, codeIfMatchInvalid, nil},
		{"a padded version", http.MethodPut, "/api/v1/settings/checks", strings.Replace(f.tag(0), ".0", ".00", 1), checksBody, 412, wire.CodeStaleVersion, nil},
		{"a stale version", http.MethodPut, "/api/v1/settings/checks", f.tag(4), checksBody, 412, wire.CodeStaleVersion, nil},
		{"a bare version", http.MethodPut, "/api/v1/settings/checks", `"0"`, checksBody, 412, wire.CodeStaleVersion, nil},
		{"another open's tag", http.MethodPut, "/api/v1/settings/checks", `"0000000000000000.0"`, checksBody, 412, wire.CodeStaleVersion, nil},
		{"the body misses the named part", http.MethodPut, "/api/v1/settings/connections", f.tag(0), checksBody, 422, wire.CodeSettingsInvalid, []string{"connections", "checks"}},
		{
			"an invalid part", http.MethodPut, "/api/v1/settings/checks", f.tag(0),
			`{"checks":{"quick_interval_minutes":100000,"trigger_only":false}}`, 422, wire.CodeSettingsInvalid,
			[]string{"quick_interval_minutes"},
		},
		{
			"a password sign-in setting", http.MethodPut, "/api/v1/settings/security", f.tag(0),
			`{"security":{"public_url":"https://scout.example.com","oidc":{"issuer":"https://id.example.com","client_id":"seadex-scout",` +
				`"label":"","multi_factor_claim":"","multi_factor_values":[],"enabled":true},"session_idle_minutes":0,"session_absolute_minutes":0,"require_second_factor":true,"password_sign_in_off":true}}`,
			400, codeInvalidBody,
			[]string{"security.password_sign_in_off"},
		},
		{"display through the settings route", http.MethodPut, "/api/v1/settings/display", f.tag(0), `{}`, 404, wire.CodeNotFound, nil},
		{"the retired alerting part", http.MethodPut, "/api/v1/settings/alerting", f.tag(0), `{}`, 404, wire.CodeNotFound, nil},
		{"display without If-Match", http.MethodPut, "/api/v1/me/display", "", `{"columns":[],"include_alt_upgrades":false,"shortcuts_off":false}`, 428, wire.CodeIfMatchRequired, nil},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			w := f.send(t, c.method, c.target, c.ifMatch, c.body)
			env := decodeEnvelope(t, w.Body)
			if w.Code != c.status || env.Code != c.code {
				t.Fatalf("%s %s = %d %s, want %d %s", c.method, c.target, w.Code, env.Code, c.status, c.code)
			}
			var paths []string
			for _, fe := range env.Fields {
				paths = append(paths, fe.Path)
			}
			if c.fields != nil && strings.Join(paths, ",") != strings.Join(c.fields, ",") {
				t.Errorf("fields = %v, want %v", paths, c.fields)
			}
		})
	}
	if s, _ := f.part(t, "checks"); s.Version != 0 {
		t.Errorf("checks version = %d after only refused saves, want 0", s.Version)
	}
}

func TestSettingsSaveRunsTheKeyGuardForKeysOnly(t *testing.T) {
	const securityBody = `{"security":{"public_url":"https://scout.example.com","oidc":{"issuer":"","client_id":"",` +
		`"label":"","multi_factor_claim":"","multi_factor_values":[],"enabled":false},"session_idle_minutes":0,"session_absolute_minutes":0,"require_second_factor":true}}`
	t.Run("an admin key", func(t *testing.T) {
		f := newSavesFixture(t)
		f.as, _ = f.creds.bearer(t, time.Time{}, "admin")
		w := f.send(t, http.MethodPut, "/api/v1/settings/security", f.tag(0), securityBody)
		env := decodeEnvelope(t, w.Body)
		if w.Code != http.StatusForbidden || env.Code != wire.CodePersonRequired || env.Reason != wirespec.PersonSecurityPart {
			t.Fatalf("security save as a key = %d %s %s, want 403 person_required security_part", w.Code, env.Code, env.Reason)
		}
		if s, _ := f.part(t, "security"); s.Version != 0 {
			t.Errorf("security version = %d after the refusal, want 0", s.Version)
		}
		if w := f.send(t, http.MethodPut, "/api/v1/settings/checks", f.tag(0), checksBody); w.Code != http.StatusOK {
			t.Errorf("checks save as a key = %d %s, want 200", w.Code, w.Body)
		}
	})
	t.Run("the owner's session", func(t *testing.T) {
		f := newSavesFixture(t)
		saved := decodeSaved(t, f.send(t, http.MethodPut, "/api/v1/settings/security", f.tag(0), securityBody))
		if saved.Security == nil || saved.Security.PublicURL != "https://scout.example.com" {
			t.Errorf("saved = %+v", saved.Security)
		}
	})
}

// TestSettingsSaveSecrets: a save's write-only secret fields and clear list
// (rule 7.2) reach the store as sealed rows and come back as states and
// changes by path, never as values; a key's save that sets or clears a
// secret is person-only (G-SECRET).
func TestSettingsSaveSecrets(t *testing.T) {
	const conn = `"sonarr":{"url":"http://sonarr:8989","public_url":"","enabled":true%s},"radarr":{"url":"","public_url":"","enabled":false}`
	body := func(sonarrKey, clear string) string {
		return `{"connections":{` + fmt.Sprintf(conn, sonarrKey) + clear + `}}`
	}
	t.Run("the owner's session sets a key and reads it back as a state", func(t *testing.T) {
		f := newSavesFixture(t)
		w := f.send(t, http.MethodPut, "/api/v1/settings/connections", f.tag(0), body(`,"api_key":"`+keySentinel+`"`, ""))
		if strings.Contains(w.Body.String(), keySentinel) {
			t.Fatalf("the save answer carries the key: %s", w.Body)
		}
		saved := decodeSaved(t, w)
		want := map[string]wire.SecretEntry{
			"sonarr.api_key": {State: wire.SecretSet, Change: wire.SecretReplaced}, "radarr.api_key": {State: wire.SecretNotSet, Change: wire.SecretKept},
		}
		if !maps.Equal(saved.Secrets, want) {
			t.Errorf("secrets = %v, want %v", saved.Secrets, want)
		}
		cleared := decodeSaved(t, f.send(t, http.MethodPut, "/api/v1/settings/connections", f.tag(1), body("", `,"clear":["sonarr.api_key"]`)))
		if got := cleared.Secrets["sonarr.api_key"]; got != (wire.SecretEntry{State: wire.SecretNotSet, Change: wire.SecretCleared}) {
			t.Errorf("cleared = %+v", got)
		}
	})
	t.Run("an admin key's save that sets or clears a secret is person-only and writes nothing", func(t *testing.T) {
		for name, b := range map[string]string{
			"set":   body(`,"api_key":"`+keySentinel+`"`, ""),
			"clear": body("", `,"clear":["radarr.api_key"]`),
		} {
			t.Run(name, func(t *testing.T) {
				f := newSavesFixture(t)
				decodeSaved(t, f.send(t, http.MethodPut, "/api/v1/settings/connections", f.tag(0), body("", "")))
				f.as, _ = f.creds.bearer(t, time.Time{}, "admin")
				w := f.send(t, http.MethodPut, "/api/v1/settings/connections", f.tag(1), b)
				env := decodeEnvelope(t, w.Body)
				if w.Code != http.StatusForbidden || env.Code != wire.CodePersonRequired || env.Reason != wirespec.PersonSecretRetarget {
					t.Fatalf("= %d %s %s, want 403 person_required secret_retarget", w.Code, env.Code, env.Reason)
				}
				if len(env.Fields) != 1 || !strings.HasSuffix(env.Fields[0].Path, "api_key") {
					t.Errorf("fields = %+v, want the one secret's path", env.Fields)
				}
				if s, _ := f.part(t, "connections"); s.Version != 1 {
					t.Errorf("connections version = %d after the refusal, want 1", s.Version)
				}
			})
		}
	})
	t.Run("an admin key's save that leaves every secret alone commits", func(t *testing.T) {
		f := newSavesFixture(t)
		f.as, _ = f.creds.bearer(t, time.Time{}, "admin")
		if w := f.send(t, http.MethodPut, "/api/v1/settings/connections", f.tag(0), `{"connections":{"sonarr":{"url":"","public_url":"https://sonarr.example","enabled":false},"radarr":{"url":"","public_url":"","enabled":false}}}`); w.Code != http.StatusOK {
			t.Errorf("= %d %s, want 200", w.Code, w.Body)
		}
	})
	t.Run("a null, an empty value and an unknown clear entry are refused by path, naming no value", func(t *testing.T) {
		f := newSavesFixture(t)
		for name, c := range map[string]struct {
			body, path, code string
			status           int
		}{
			"null":          {body(`,"api_key":null`, ""), "connections.sonarr.api_key", "malformed", http.StatusBadRequest},
			"empty":         {body(`,"api_key":""`, ""), "sonarr.api_key", settings.CodeRequired, http.StatusUnprocessableEntity},
			"a line ending": {body(`,"api_key":"0123456789abcdef\n"`, ""), "sonarr.api_key", "malformed", http.StatusUnprocessableEntity},
			"edge spaces":   {body(`,"api_key":" 0123456789abcdef "`, ""), "sonarr.api_key", "malformed", http.StatusUnprocessableEntity},
			"unknown clear": {body("", `,"clear":["sonarr.url"]`), "clear[0]", "enum", http.StatusUnprocessableEntity},
		} {
			t.Run(name, func(t *testing.T) {
				w := f.send(t, http.MethodPut, "/api/v1/settings/connections", f.tag(0), c.body)
				env := decodeEnvelope(t, w.Body)
				if w.Code != c.status || !slices.ContainsFunc(env.Fields, func(fe httpwire.EnvelopeField) bool { return fe.Path == c.path && string(fe.Code) == c.code }) {
					t.Errorf("= %d %+v, want %d with %s %s", w.Code, env.Fields, c.status, c.path, c.code)
				}
			})
		}
	})
}

// TestSettingsSaveEchoesNoClearText: a clear entry is the client's text, so
// an admin key's entry that names no secret of the part is refused by its
// index alone, and nothing names the text.
func TestSettingsSaveEchoesNoClearText(t *testing.T) {
	const entry = "sonarr.api_key.probe7f3a"
	f := newSavesFixture(t)
	decodeSaved(t, f.send(t, http.MethodPut, "/api/v1/settings/connections", f.tag(0),
		`{"connections":{"sonarr":{"url":"","public_url":"","enabled":false},"radarr":{"url":"","public_url":"","enabled":false}}}`))
	f.as, _ = f.creds.bearer(t, time.Time{}, "admin")
	w := f.send(t, http.MethodPut, "/api/v1/settings/connections", f.tag(1),
		`{"connections":{"sonarr":{"url":"","public_url":"","enabled":false},"radarr":{"url":"","public_url":"","enabled":false},"clear":["`+entry+`"]}}`)
	env := decodeEnvelope(t, w.Body)
	if w.Code != http.StatusUnprocessableEntity || len(env.Fields) != 1 || env.Fields[0].Path != "clear[0]" || strings.Contains(w.Body.String(), entry) {
		t.Errorf("= %d %s, want 422 on clear[0] alone, naming no entry text", w.Code, w.Body)
	}
}

func TestLogLevelSetsTheProcessLevel(t *testing.T) {
	f := newSavesFixture(t)
	if w := f.send(t, http.MethodPut, "/api/v1/log-level", "", `{"level":"debug"}`); w.Code != http.StatusNoContent {
		t.Fatalf("log level = %d %s, want 204", w.Code, w.Body)
	}
	if got := f.level.Level(); got != slog.LevelDebug {
		t.Errorf("level = %v, want debug", got)
	}
	w := f.send(t, http.MethodPut, "/api/v1/log-level", "", `{"level":"loud"}`)
	if env := decodeEnvelope(t, w.Body); w.Code != http.StatusBadRequest || env.Code != codeInvalidBody {
		t.Errorf("an unknown level = %d %s, want 400 invalid_body", w.Code, env.Code)
	}
	if got := f.level.Level(); got != slog.LevelDebug {
		t.Errorf("level after a refused set = %v, want debug", got)
	}
}

func TestWrongMethodBesideAWildcard(t *testing.T) {
	f := newSavesFixture(t)
	cases := []struct {
		method, target, allow string
	}{
		{http.MethodPost, "/api/v1/log-level", "PUT"},
		{http.MethodDelete, "/api/v1/settings/checks", "GET, HEAD, PUT"},
		{http.MethodPost, "/api/v1/store/backup", "GET, HEAD"},
	}
	for _, c := range cases {
		t.Run(c.method+" "+c.target, func(t *testing.T) {
			w := f.serve(t, unsafeRequest(c.method, c.target, "", ""))
			env := decodeEnvelope(t, w.Body)
			if w.Code != http.StatusMethodNotAllowed || env.Code != wire.CodeMethodNotAllowed || w.Header().Get("Allow") != c.allow {
				t.Errorf("= %d %s Allow %q, want 405 Allow %q", w.Code, env.Code, w.Header().Get("Allow"), c.allow)
			}
		})
	}
}

func TestStoreVerifyRepairsNothing(t *testing.T) {
	f := newSavesFixture(t)
	w := f.send(t, http.MethodPost, "/api/v1/store/verify", "", "")
	if w.Code != http.StatusOK {
		t.Fatalf("verify = %d %s", w.Code, w.Body)
	}
	var v wire.StoreVerify
	if err := decodeStrict(w.Body.Bytes(), &v); err != nil {
		t.Fatal(err)
	}
	if v.Faults == nil || len(v.Faults) != 0 {
		t.Errorf("a sound store's verify = %+v, want an empty list", v)
	}
}

// blockedWriter holds a response's first body write until release closes,
// telling started once the handler reaches it.
type blockedWriter struct {
	*httptest.ResponseRecorder
	started chan struct{}
	release chan struct{}
	once    sync.Once
}

func (w *blockedWriter) Write(b []byte) (int, error) {
	w.once.Do(func() { close(w.started) })
	<-w.release
	return w.ResponseRecorder.Write(b)
}

func (w *blockedWriter) WriteString(s string) (int, error) { return w.Write([]byte(s)) }

// TestStoreVerifyRefusesWhileTheSlotIsTaken: over the mounted routes, a
// verify sent while a backup download streams answers 409 job_running at
// once and runs nothing, and the download still completes; once the slot
// is free a verify answers.
func TestStoreVerifyRefusesWhileTheSlotIsTaken(t *testing.T) {
	f := newSavesFixture(t)
	f.as, _ = f.creds.newSession(t, time.Now(), time.Time{})
	r := httptest.NewRequest(http.MethodGet, "/api/v1/store/backup", nil)
	r.Host = "192.0.2.10:9118"
	f.prepare(r)
	w := &blockedWriter{ResponseRecorder: httptest.NewRecorder(), started: make(chan struct{}), release: make(chan struct{})}
	var unblock sync.Once
	release := func() { unblock.Do(func() { close(w.release) }) }
	t.Cleanup(release)
	done := make(chan struct{})
	go func() {
		defer close(done)
		f.srv.Handler().ServeHTTP(w, r)
	}()
	select {
	case <-w.started:
	case <-time.After(10 * time.Second):
		t.Fatal("the backup download never started its body")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	vr := unsafeRequest(http.MethodPost, "/api/v1/store/verify", "", "").WithContext(ctx)
	f.prepare(vr)
	answered := make(chan *httptest.ResponseRecorder, 1)
	go func() {
		vw := httptest.NewRecorder()
		f.srv.Handler().ServeHTTP(vw, vr)
		answered <- vw
	}()
	var verify *httptest.ResponseRecorder
	select {
	case verify = <-answered:
	case <-time.After(10 * time.Second):
		t.Fatal("a verify during a download did not answer")
	}
	if verify.Code != http.StatusConflict || ctx.Err() != nil {
		t.Errorf("a verify during a download = %d %s (its context %v), want 409 at once", verify.Code, verify.Body, ctx.Err())
	} else if env := decodeEnvelope(t, verify.Body); env.Code != wire.CodeJobRunning {
		t.Errorf("a verify during a download answered %s, want job_running", env.Code)
	}
	release()
	select {
	case <-done:
	case <-time.After(10 * time.Second):
		t.Fatal("the backup download did not finish once released")
	}
	if w.Code != http.StatusOK {
		t.Errorf("the download = %d, want it to complete", w.Code)
	}
	if again := f.send(t, http.MethodPost, "/api/v1/store/verify", "", ""); again.Code != http.StatusOK {
		t.Errorf("a verify once the slot is free = %d %s, want its report", again.Code, again.Body)
	}
}

func TestStoreBackupDownload(t *testing.T) {
	f := newSavesFixture(t)
	if w := f.send(t, http.MethodPut, "/api/v1/settings/checks", f.tag(0), checksBody); w.Code != http.StatusOK {
		t.Fatalf("checks save = %d %s", w.Code, w.Body)
	}
	f.write(t, func(tx *store.Tx) error {
		_, err := f.rd.Settings.ApplySave(tx, &settings.Save{
			Part:    settings.Default(settings.PartConnections),
			Secrets: settings.SecretEdit{Set: map[string]masked.Secret{"sonarr.api_key": masked.NewSecret(keySentinel)}},
		}, readsT0)
		return err
	})
	var sessionID string
	f.as, sessionID = f.creds.newSession(t, time.Now(), time.Time{})
	r := httptest.NewRequest(http.MethodGet, "/api/v1/store/backup", nil)
	r.Host = "192.0.2.10:9118"
	w := f.serve(t, r)
	if w.Code != http.StatusOK {
		t.Fatalf("backup = %d %s", w.Code, w.Body)
	}
	if got, want := w.Header().Get("Content-Disposition"), `attachment; filename="`+store.BackupName(readsT0)+`"`; got != want {
		t.Errorf("Content-Disposition = %q, want %q", got, want)
	}
	if w.Body.Len() == 0 || w.Header().Get("Content-Length") != strconv.Itoa(w.Body.Len()) {
		t.Errorf("body %d bytes, Content-Length %q", w.Body.Len(), w.Header().Get("Content-Length"))
	}
	t.Run("the download is the store", func(t *testing.T) {
		path := filepath.Join(t.TempDir(), "download.db")
		if err := os.WriteFile(path, w.Body.Bytes(), 0o600); err != nil {
			t.Fatal(err)
		}
		dl, err := sql.Open("sqlite", path)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = dl.Close() }()
		var body string
		var sealed int
		if err := dl.QueryRowContext(t.Context(), `select (select body from settings where part = 'checks'),
			(select count(*) from settings_secrets where sealed is not null)`).Scan(&body, &sealed); err != nil {
			t.Fatalf("the download does not open: %v", err)
		}
		var c settings.Checks
		if err := json.Unmarshal([]byte(body), &c); err != nil || c.QuickIntervalMinutes != 60 {
			t.Errorf("the download's checks part = %s, %v; want the saved 60 minutes", body, err)
		}
		if sealed != 0 {
			t.Errorf("the download holds %d stored secrets, want none", sealed)
		}
	})
	t.Run("an INFO line names the session", func(t *testing.T) {
		want := "level=INFO msg=\"store backup download\" session_id=" + sessionID
		if !strings.Contains(f.logs.String(), want) {
			t.Errorf("the log lacks %q:\n%s", want, f.logs)
		}
	})
	t.Run("it leaves no file and no backup outcome", func(t *testing.T) {
		left, err := os.ReadDir(f.backupDir)
		if err != nil && !os.IsNotExist(err) {
			t.Fatal(err)
		}
		if len(left) != 0 {
			t.Errorf("the backup directory holds %v after the download", left)
		}
		if h := f.rd.Store.BackupHealth(); !h.LastOKAt.IsZero() || h.Err != nil {
			t.Errorf("BackupHealth = %+v, want no backup recorded", h)
		}
	})
}
