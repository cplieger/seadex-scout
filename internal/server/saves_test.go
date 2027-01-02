package server

import (
	"bytes"
	"errors"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"path"
	"strconv"
	"strings"
	"testing"

	"github.com/cplieger/go/httpwire"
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
	r.Host = "192.0.2.10:29300"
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
	}
	for _, c := range cases {
		t.Run(c.method+" "+c.target, func(t *testing.T) {
			w := f.serve(t, unsafeRequest(c.method, c.target, "", ""))
			env := decodeEnvelope(t, w.Body)
			if w.Code != http.StatusMethodNotAllowed || env.Code != httpwire.CodeMethodNotAllowed || w.Header().Get("Allow") != c.allow {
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

// TestOneVerifyAtATime: a second one is refused at once and changes nothing, and the next
// answers again.
func TestOneVerifyAtATime(t *testing.T) {
	f := newSavesFixture(t)
	v := &verifyStore{rd: f.rd}
	v.one.Lock()
	_, err := v.run(t.Context(), httpwire.Call[none, none, none, none]{})
	if e, is := errors.AsType[*httpwire.Error](err); !is || e.Code != wire.CodeJobRunning {
		t.Errorf("a verify while one runs = %v, want job_running", err)
	}
	v.one.Unlock()
	if out, err := v.run(t.Context(), httpwire.Call[none, none, none, none]{}); err != nil || len(out.Faults) != 0 {
		t.Errorf("a verify after it = %+v, %v; want a sound store", out, err)
	}
}
