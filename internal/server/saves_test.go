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
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/cplieger/access"
	"github.com/cplieger/go/core/errcode"
	"github.com/cplieger/go/core/masked"
	"github.com/cplieger/go/httpwire"
	"github.com/cplieger/seadex-scout/internal/settings"
	"github.com/cplieger/seadex-scout/internal/store"
	"github.com/cplieger/seadex-scout/internal/store/storetest"
	"github.com/cplieger/seadex-scout/internal/wire"
)

var opSavesFixture = store.Op{Name: "test.saves"}

// applyWriter commits a save straight through the settings table, as the
// composition's writer does.
type applyWriter struct{ f *readsFixture }

func (a applyWriter) SaveSettings(ctx context.Context, s *settings.Save) (settings.Saved, error) {
	var saved settings.Saved
	err := a.f.st.Write(ctx, opSavesFixture, func(tx *store.Tx) (err error) {
		saved, err = a.f.rd.Settings.ApplySave(tx, s, readsT0)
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

// tag stands for the If-Match of the thing a request names while it is at
// version: serve puts the thing's own tag in its place, or one that no state
// has where the thing is at another version.
func (*readsFixture) tag(version uint64) string { return tagMark + strconv.FormatUint(version, 10) }

const tagMark = "version "

// resolve puts the tag a request's If-Match stands for in its place.
func (f *readsFixture) resolve(t *testing.T, r *http.Request) {
	t.Helper()
	text, marked := strings.CutPrefix(r.Header.Get("If-Match"), tagMark)
	if !marked {
		return
	}
	want, err := strconv.ParseUint(text, 10, 64)
	if err != nil {
		t.Fatal(err)
	}
	tag := "another-state"
	storetest.Read(t, f.st, func(tx *store.ReadTx) error {
		name := path.Base(r.URL.Path)
		if id, err := strconv.Atoi(name); err == nil {
			o, _, err := f.rd.Overrides.Get(tx, id)
			if err == nil && o.Version == want {
				tag, err = f.rd.Overrides.Tag(tx, id)
			}
			return err
		}
		m, err := f.rd.Settings.Meta(tx, settings.PartName(name))
		if err == nil && m.Version == want {
			tag = m.Stamp.Tag
		}
		return err
	})
	r.Header.Set("If-Match", strconv.Quote(tag))
}

func unsafeRequest(method, target, ifMatch, body string) *http.Request {
	r := httptest.NewRequest(method, target, strings.NewReader(body))
	r.Host = "192.0.2.10:9119"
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
		saved := decodeSaved(t, f.send(t, http.MethodPut, "/api/settings/checks", f.tag(0), checksBody))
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
		saved := decodeSaved(t, f.send(t, http.MethodPut, "/api/settings/checks", f.tag(1), checksBody))
		if saved.Version != 2 {
			t.Errorf("version = %d, want 2", saved.Version)
		}
	})
	t.Run("a display save", func(t *testing.T) {
		saved := decodeSaved(t, f.send(t, http.MethodPut, "/api/me/display", f.tag(0),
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
	saved := decodeSaved(t, f.send(t, http.MethodPut, "/api/settings/filters", f.tag(0),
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
		{"no If-Match", http.MethodPut, "/api/settings/checks", "", checksBody, 428, wire.CodeIfMatchRequired, nil},
		{"a weak If-Match", http.MethodPut, "/api/settings/checks", `W/"0"`, checksBody, 400, codeIfMatchInvalid, nil},
		{"If-Match any", http.MethodPut, "/api/settings/checks", "*", checksBody, 400, codeIfMatchInvalid, nil},
		{"a stale version", http.MethodPut, "/api/settings/checks", f.tag(4), checksBody, 412, wire.CodeStaleVersion, nil},
		{"a version for a tag", http.MethodPut, "/api/settings/checks", `"0"`, checksBody, 412, wire.CodeStaleVersion, nil},
		{"the body misses the named part", http.MethodPut, "/api/settings/connections", f.tag(0), checksBody, 400, codeInvalidBody, []string{"connections", "checks"}},
		{
			"an invalid part", http.MethodPut, "/api/settings/checks", f.tag(0),
			`{"checks":{"quick_interval_minutes":100000,"trigger_only":false}}`, 400, codeInvalidBody,
			[]string{"quick_interval_minutes"},
		},
		{"the retired security part", http.MethodPut, "/api/settings/security", f.tag(0), `{}`, 404, wire.CodeNotFound, nil},
		{"display through the settings route", http.MethodPut, "/api/settings/display", f.tag(0), `{}`, 404, wire.CodeNotFound, nil},
		{"the retired alerting part", http.MethodPut, "/api/settings/alerting", f.tag(0), `{}`, 404, wire.CodeNotFound, nil},
		{"display without If-Match", http.MethodPut, "/api/me/display", "", `{"columns":[],"include_alt_upgrades":false,"shortcuts_off":false}`, 428, wire.CodeIfMatchRequired, nil},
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

// TestSettingsPartsAskForTheirRight: where Sonarr, Radarr and Prowlarr are
// asks for connections, every other part for settings, a save and a read
// alike, and the refusal names the right that is missing. An API key with it
// may change an address a stored key is sent to.
func TestSettingsPartsAskForTheirRight(t *testing.T) {
	f := newSavesFixture(t)
	bodies := map[string]string{
		"connections": `{"connections":{"sonarr":{"url":"http://sonarr:8989","public_url":"","enabled":true},"radarr":{"url":"","public_url":"","enabled":false}}}`,
		"indexer":     `{"indexer":{"nyaa_torznab_url":"","ab_torznab_url":""}}`,
		"checks":      checksBody,
		"filters":     `{"filters":{"exclude_tags":{},"arr_tags_include":[],"arr_tags_exclude":[],"ignore":[],"exclude_remux":false,"require_dual_audio":false,"exclude_specials":false,"animebytes":false}}`,
	}
	for part, needs := range map[string]string{
		"connections": access.RightConnections, "indexer": access.RightConnections, "checks": access.RightSettings, "filters": access.RightSettings,
	} {
		other := map[string]string{access.RightConnections: access.RightSettings, access.RightSettings: access.RightConnections}[needs]
		t.Run(part, func(t *testing.T) {
			target := "/api/settings/" + part
			f.as, _ = f.creds.bearer(t, time.Time{}, access.RightView, other)
			for _, w := range []*httptest.ResponseRecorder{f.get(t, target, nil), f.send(t, http.MethodPut, target, f.tag(0), bodies[part])} {
				env := decodeEnvelope(t, w.Body)
				if w.Code != http.StatusForbidden || env.Code != wire.CodeAuthRightRequired || env.Reason != needs || !strings.Contains(env.Message, `"`+needs+`"`) {
					t.Errorf("without the right = %d %s %s %q, want 403 naming %s", w.Code, env.Code, env.Reason, env.Message, needs)
				}
			}
			f.as, _ = f.creds.bearer(t, time.Time{}, access.RightView, needs)
			if saved := decodeSaved(t, f.send(t, http.MethodPut, target, f.tag(0), bodies[part])); saved.Version != 1 {
				t.Errorf("with the right the save answers version %d, want 1", saved.Version)
			}
			if w := f.get(t, target, nil); w.Code != http.StatusOK {
				t.Errorf("with the right the read answers %d", w.Code)
			}
		})
	}
}

// TestSaveSentAgain: a client that got no answer sends its save again, and it
// runs once.
func TestSaveSentAgain(t *testing.T) {
	f := newSavesFixture(t)
	send := func(body string) *httptest.ResponseRecorder {
		return f.send(t, http.MethodPut, "/api/settings/checks", `"`+store.Unsaved+`"`, body)
	}
	first := decodeSaved(t, send(checksBody))
	again := decodeSaved(t, send(checksBody))
	if again.Version != 1 || again.Tag != first.Tag {
		t.Errorf("sent again = version %d, tag %q; want the first save's 1 and %q", again.Version, again.Tag, first.Tag)
	}
	w := send(`{"checks":{"quick_interval_minutes":90,"trigger_only":false}}`)
	if env := decodeEnvelope(t, w.Body); w.Code != http.StatusPreconditionFailed || env.Code != wire.CodeStaleVersion {
		t.Errorf("another save over the state before = %d %s, want 412 stale_version", w.Code, env.Code)
	}
}

// TestSettingsSaveNamesEachWrongField: a refused save names every field that
// is wrong and why, with the bounds of a number.
func TestSettingsSaveNamesEachWrongField(t *testing.T) {
	f := newSavesFixture(t)
	why := func(t *testing.T, target, body string) []string {
		t.Helper()
		w := f.send(t, http.MethodPut, target, f.tag(0), body)
		env := decodeEnvelope(t, w.Body)
		if w.Code != http.StatusBadRequest || env.Code != codeInvalidBody {
			t.Fatalf("= %d %s, want 400 invalid_body", w.Code, env.Code)
		}
		var out []string
		for _, fe := range env.Fields {
			said := fe.Path + " " + string(fe.Code)
			if r := fe.Range; r != nil {
				said += fmt.Sprintf(" %d to %d %s", *r.Min, *r.Max, r.Of)
			}
			out = append(out, said)
		}
		return out
	}
	got := why(t, "/api/settings/connections", `{"connections":{"sonarr":{"url":"","public_url":"ftp://x","enabled":true},"radarr":{"url":"http://user:made-up@radarr","public_url":"","enabled":true}}}`)
	if want := []string{"sonarr.url required", "sonarr.public_url malformed", "radarr.url malformed"}; !slices.Equal(got, want) {
		t.Errorf("connections: %q, want %q", got, want)
	}
	got = why(t, "/api/settings/checks", `{"checks":{"quick_interval_minutes":3,"trigger_only":false}}`)
	if want := []string{"quick_interval_minutes range 15 to 43200 value"}; !slices.Equal(got, want) {
		t.Errorf("checks: %q, want %q", got, want)
	}
}

// TestSettingsSaveSecrets: a save's write-only secret fields and clear list
// (rule 7.2) reach the store as sealed rows and come back as states and
// changes by path, never as values.
func TestSettingsSaveSecrets(t *testing.T) {
	const conn = `"sonarr":{"url":"http://sonarr:8989","public_url":"","enabled":true%s},"radarr":{"url":"","public_url":"","enabled":false}`
	body := func(sonarrKey, clear string) string {
		return `{"connections":{` + fmt.Sprintf(conn, sonarrKey) + clear + `}}`
	}
	t.Run("the owner's session sets a key and reads it back as a state", func(t *testing.T) {
		f := newSavesFixture(t)
		w := f.send(t, http.MethodPut, "/api/settings/connections", f.tag(0), body(`,"api_key":"`+keySentinel+`"`, ""))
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
		cleared := decodeSaved(t, f.send(t, http.MethodPut, "/api/settings/connections", f.tag(1), body("", `,"clear":["sonarr.api_key"]`)))
		if got := cleared.Secrets["sonarr.api_key"]; got != (wire.SecretEntry{State: wire.SecretNotSet, Change: wire.SecretCleared}) {
			t.Errorf("cleared = %+v", got)
		}
	})
	t.Run("a null, an empty value and an unknown clear entry are refused by path, naming no value", func(t *testing.T) {
		f := newSavesFixture(t)
		for name, c := range map[string]struct {
			body, path, code string
			status           int
		}{
			"null":          {body(`,"api_key":null`, ""), "connections.sonarr.api_key", "malformed", http.StatusBadRequest},
			"empty":         {body(`,"api_key":""`, ""), "sonarr.api_key", "required", http.StatusBadRequest},
			"a line ending": {body(`,"api_key":"made-up-key\n"`, ""), "sonarr.api_key", "malformed", http.StatusBadRequest},
			"edge spaces":   {body(`,"api_key":" made-up-key "`, ""), "sonarr.api_key", "malformed", http.StatusBadRequest},
			"unknown clear": {body("", `,"clear":["sonarr.url"]`), "clear[0]", "enum", http.StatusBadRequest},
		} {
			t.Run(name, func(t *testing.T) {
				w := f.send(t, http.MethodPut, "/api/settings/connections", f.tag(0), c.body)
				env := decodeEnvelope(t, w.Body)
				if w.Code != c.status || !slices.ContainsFunc(env.Fields, func(fe httpwire.EnvelopeField) bool { return fe.Path == c.path && string(fe.Code) == c.code }) {
					t.Errorf("= %d %+v, want %d with %s %s", w.Code, env.Fields, c.status, c.path, c.code)
				}
			})
		}
	})
}

// TestSettingsSaveEchoesNoClearText: a clear entry is the client's text, so
// one that names no secret of the part is refused by its
// index alone, and nothing names the text.
func TestSettingsSaveEchoesNoClearText(t *testing.T) {
	const entry = "sonarr.api_key.probe7f3a"
	f := newSavesFixture(t)
	decodeSaved(t, f.send(t, http.MethodPut, "/api/settings/connections", f.tag(0),
		`{"connections":{"sonarr":{"url":"","public_url":"","enabled":false},"radarr":{"url":"","public_url":"","enabled":false}}}`))
	f.as, _ = f.creds.bearer(t, time.Time{}, allOfThe...)
	w := f.send(t, http.MethodPut, "/api/settings/connections", f.tag(1),
		`{"connections":{"sonarr":{"url":"","public_url":"","enabled":false},"radarr":{"url":"","public_url":"","enabled":false},"clear":["`+entry+`"]}}`)
	env := decodeEnvelope(t, w.Body)
	if w.Code != http.StatusBadRequest || len(env.Fields) != 1 || env.Fields[0].Path != "clear[0]" || strings.Contains(w.Body.String(), entry) {
		t.Errorf("= %d %s, want 400 on clear[0] alone, naming no entry text", w.Code, w.Body)
	}
}

func TestLogLevelSetsTheProcessLevel(t *testing.T) {
	f := newSavesFixture(t)
	if w := f.send(t, http.MethodPost, "/api/log-level/set", "", `{"level":"debug"}`); w.Code != http.StatusNoContent {
		t.Fatalf("log level = %d %s, want 204", w.Code, w.Body)
	}
	if got := f.level.Level(); got != slog.LevelDebug {
		t.Errorf("level = %v, want debug", got)
	}
	w := f.send(t, http.MethodPost, "/api/log-level/set", "", `{"level":"loud"}`)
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
		{http.MethodPut, "/api/log-level/set", "POST"},
		{http.MethodDelete, "/api/settings/checks", "GET, HEAD, PUT"},
		{http.MethodPost, "/api/store/backup", "GET, HEAD"},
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
	w := f.send(t, http.MethodPost, "/api/store/verify", "", "")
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
	r := httptest.NewRequest(http.MethodGet, "/api/store/backup", nil)
	r.Host = "192.0.2.10:9119"
	f.prepare(r)
	w := &blockedWriter{ResponseRecorder: httptest.NewRecorder(), started: make(chan struct{}), release: make(chan struct{})}
	var unblock sync.Once
	release := func() { unblock.Do(func() { close(w.release) }) }
	t.Cleanup(release)
	done := make(chan struct{})
	go func() {
		defer close(done)
		secure(t, f.srv).ServeHTTP(w, r)
	}()
	select {
	case <-w.started:
	case <-time.After(10 * time.Second):
		t.Fatal("the backup download never started its body")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	vr := unsafeRequest(http.MethodPost, "/api/store/verify", "", "").WithContext(ctx)
	f.prepare(vr)
	answered := make(chan *httptest.ResponseRecorder, 1)
	go func() {
		vw := httptest.NewRecorder()
		secure(t, f.srv).ServeHTTP(vw, vr)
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
	if again := f.send(t, http.MethodPost, "/api/store/verify", "", ""); again.Code != http.StatusOK {
		t.Errorf("a verify once the slot is free = %d %s, want its report", again.Code, again.Body)
	}
}

func TestStoreBackupDownload(t *testing.T) {
	f := newSavesFixture(t)
	if w := f.send(t, http.MethodPut, "/api/settings/checks", f.tag(0), checksBody); w.Code != http.StatusOK {
		t.Fatalf("checks save = %d %s", w.Code, w.Body)
	}
	f.write(t, func(tx *store.Tx) error {
		_, err := f.rd.Settings.ApplySave(tx, &settings.Save{
			Part:    settings.Default(settings.PartConnections),
			Against: store.Against{Tag: store.Unsaved},
			Secrets: settings.SecretEdit{Set: map[string]masked.Secret{"sonarr.api_key": masked.NewSecret(keySentinel)}},
		}, readsT0)
		return err
	})
	var sessionID string
	f.as, sessionID = f.creds.newSession(t, time.Now(), time.Time{})
	r := httptest.NewRequest(http.MethodGet, "/api/store/backup", nil)
	r.Host = "192.0.2.10:9119"
	w := f.serve(t, r)
	if w.Code != http.StatusOK {
		t.Fatalf("backup = %d %s", w.Code, w.Body)
	}
	if got, want := w.Header().Get("Content-Disposition"), regexp.MustCompile(`^attachment; filename="seadex-scout-\d{8}T\d{6}Z\.db"$`); !want.MatchString(got) {
		t.Errorf("Content-Disposition = %q, want a match of %s", got, want)
	}
	if w.Body.Len() == 0 || w.Header().Get("Content-Length") != strconv.Itoa(w.Body.Len()) {
		t.Errorf("body %d bytes, Content-Length %q", w.Body.Len(), w.Header().Get("Content-Length"))
	}
	t.Run("the download is the store", func(t *testing.T) {
		file := filepath.Join(t.TempDir(), "download.db")
		if err := os.WriteFile(file, w.Body.Bytes(), 0o600); err != nil {
			t.Fatal(err)
		}
		dl, err := sql.Open("sqlite", file)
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
		want := "level=INFO msg=\"store backup download\" by=" + ownerName + " session_id=" + sessionID
		if !strings.Contains(f.logs.String(), want) {
			t.Errorf("the log lacks %q:\n%s", want, f.logs)
		}
	})
	t.Run("it leaves no file and no backup outcome", func(t *testing.T) {
		b := f.st.Backups()
		kept, err := b.List(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		if left, err := os.ReadDir(kept.Dir); err != nil || len(left) != 0 {
			t.Errorf("the backups' folder holds %v after the download, %v", left, err)
		}
		if s := b.State(time.Now()); len(s.Files) != 0 || len(s.Conditions) != 0 {
			t.Errorf("the backups stand at %+v, want none made", s)
		}
	})
}
