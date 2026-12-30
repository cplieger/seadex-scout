package server

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/cplieger/seadex-scout/internal/settings"
	"github.com/cplieger/seadex-scout/internal/store"
	"github.com/cplieger/seadex-scout/internal/store/storetest"
	"github.com/cplieger/seadex-scout/internal/wire"
)

// savesFixture is the reads fixture with a server whose log is read.
type savesFixture struct {
	*readsFixture
	logs *bytes.Buffer
}

func newSavesFixture(t *testing.T) *savesFixture {
	t.Helper()
	f, logs := newReadsFixture(t), new(bytes.Buffer)
	f.srv = f.server(t, &Config{Log: slog.New(slog.NewTextHandler(logs, nil)), Keys: f.keys, Deps: Deps{Reads: f.rd}})
	return &savesFixture{readsFixture: f, logs: logs}
}

// send serves an unsafe request as the web UI sends it.
func (f *savesFixture) send(t *testing.T, method, target, ifMatch, body string) *httptest.ResponseRecorder {
	t.Helper()
	return f.serve(t, unsafeRequest(method, target, ifMatch, body))
}

// tag stands for the If-Match of the override a request names while it is at
// version: serve puts its own tag in the place, or one that no state has where it
// is at another version.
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
		id, err := strconv.Atoi(path.Base(r.URL.Path))
		if err != nil {
			return err
		}
		o, _, err := f.rd.Overrides.Get(tx, id)
		if err == nil && o.Version == want {
			tag, err = f.rd.Overrides.Tag(tx, id)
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

func TestWrongMethodBesideAWildcard(t *testing.T) {
	f := newSavesFixture(t)
	cases := []struct {
		method, target, allow string
	}{
		{http.MethodPut, "/api/settings/sonarr/test", "POST"},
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
	f.save(t, "checks", checksBody(60))
	storetest.Save(t, f.st, f.rd.Settings.Sonarr, settings.ArrConnection{}, "api_key", keySentinel)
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
		if err := dl.QueryRowContext(t.Context(), `select (select body from settings_sections where name = 'checks'),
			(select count(*) from settings_secrets where text is not null)`).Scan(&body, &sealed); err != nil {
			t.Fatalf("the download does not open: %v", err)
		}
		var c settings.Checks
		if err := json.Unmarshal([]byte(body), &c); err != nil || c.QuickIntervalMinutes != 60 {
			t.Errorf("the download's checks = %s, %v; want the saved 60 minutes", body, err)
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
