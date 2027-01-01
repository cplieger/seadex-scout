//go:build functional

package functional

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"maps"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/cplieger/access"
	"github.com/cplieger/access/accesshttp"
	"github.com/cplieger/go/httpwire"
	"github.com/cplieger/seadex-scout/internal/fakeup"
	"github.com/cplieger/seadex-scout/internal/passes"
	"github.com/cplieger/seadex-scout/internal/wire"
)

// TestGatedRoutesOverHTTP runs the product routes' admission cases against
// the built binary over HTTPS: the owner's browser, and scripts
// holding API keys of several rights.
func TestGatedRoutesOverHTTP(t *testing.T) {
	u := startUpstream(t)
	site := startAuthSite(t, u)
	owner := site.setUp(t)
	owner.saveSection(t, "sonarr", arrSave(u.Sonarr.URL(), sonarrKey))
	owner.saveSection(t, "indexer", map[string]any{
		"value":   map[string]any{"nyaa_torznab_url": u.Prowlarr.URL() + "/1/api", "ab_torznab_url": ""},
		"secrets": map[string]string{"prowlarr_key": prowlarrKey},
	})
	// The save turned the Nyaa feed on, so a re-evaluate follows it.
	site.d.waitPass(t, passes.KindReevaluate, 1)
	reader, readerID := owner.mintScoped(t, "reader", access.RightView)
	operator, _ := owner.mintScoped(t, "operator", access.RightView, "triage")
	admin, _ := owner.mintScoped(t, "admin", access.RightView, access.RightConnections)
	script := site.browser(t)

	t.Run("a read needs a credential, and the owner's session reads", func(t *testing.T) {
		resp, body := script.send(t, http.MethodGet, "/api/library", nil, nil)
		if code := refusalCode(t, body); resp.StatusCode != http.StatusUnauthorized || code != "auth_required" ||
			!strings.HasPrefix(resp.Header.Get("WWW-Authenticate"), "Bearer") {
			t.Errorf("GET /api/library with no credential = %d %s, WWW-Authenticate %q; want 401 auth_required with a Bearer challenge",
				resp.StatusCode, body, resp.Header.Get("WWW-Authenticate"))
		}
		if resp, body := owner.send(t, http.MethodGet, "/api/library", nil, nil); resp.StatusCode != http.StatusOK {
			t.Errorf("GET /api/library as the owner = %d %s, want 200", resp.StatusCode, body)
		}
	})

	t.Run("a key that may run checks starts and cancels a pass, and a read key is refused", func(t *testing.T) {
		// Sonarr holds its answers, so the full check stays running until
		// it is cancelled.
		if err := u.Sonarr.Set(fakeup.SonarrState{APIKey: sonarrKey, DelayMS: int(waitTimeout / time.Millisecond)}); err != nil {
			t.Fatal(err)
		}
		defer u.serveLibrary(t)
		full := mustJSON(t, wire.PassStart{Kind: wire.StartReconcile})
		resp, body := script.send(t, http.MethodPost, "/api/passes", full, bearer(operator))
		if resp.StatusCode != http.StatusAccepted {
			t.Fatalf("POST /api/passes with the key that may run checks = %d %s, want 202", resp.StatusCode, body)
		}
		started := decodeAs[wire.PassStarted](t, "the started pass", body)
		resp, body = script.send(t, http.MethodPost, "/api/passes", full, bearer(operator))
		if code := refusalCode(t, body); resp.StatusCode != http.StatusConflict || code != "job_running" {
			t.Errorf("a second full check while one runs = %d %s, want 409 job_running", resp.StatusCode, body)
		}
		resp, body = script.send(t, http.MethodPost, "/api/passes", full, bearer(reader))
		if code := refusalCode(t, body); resp.StatusCode != http.StatusForbidden || code != "auth_right_required" {
			t.Errorf("POST /api/passes with the read key = %d %s, want 403 auth_right_required", resp.StatusCode, body)
		}
		resp, body = script.send(t, http.MethodPost, fmt.Sprintf("/api/passes/%d/cancel", started.PassID), nil, bearer(operator))
		if resp.StatusCode != http.StatusAccepted || decodeAs[wire.PassCancelled](t, "the cancel", body).State != wire.CancelStopping {
			t.Fatalf("cancelling the running pass with the key that may run checks = %d %s, want 202 stopping", resp.StatusCode, body)
		}
		site.d.waitPass(t, passes.KindFull, 2)
	})

	t.Run("a key with the connections manages feed keys: shown once, revoked from the next read", func(t *testing.T) {
		resp, body := script.send(t, http.MethodPost, "/api/feed/keys", mustJSON(t, wire.FeedKeyName{Name: "Sonarr"}), bearer(operator))
		if code := refusalCode(t, body); resp.StatusCode != http.StatusForbidden || code != "auth_right_required" {
			t.Errorf("POST /api/feed/keys with the key that may run checks = %d %s, want 403 auth_right_required", resp.StatusCode, body)
		}
		create := func(name string) wire.FeedKeyCreated {
			t.Helper()
			resp, body := script.send(t, http.MethodPost, "/api/feed/keys", mustJSON(t, wire.FeedKeyName{Name: name}), bearer(admin))
			if resp.StatusCode != http.StatusCreated {
				t.Fatalf("POST /api/feed/keys for %s with the key with the connections = %d %s, want 201", name, resp.StatusCode, body)
			}
			return decodeAs[wire.FeedKeyCreated](t, "the created feed key", body)
		}
		created, other := create("Sonarr"), create("Radarr")
		if !strings.HasPrefix(created.Key, "seadex_scout_feed_") || created.Prefix != created.Key[:len("seadex_scout_feed_")+4] || created.Suffix != created.Key[len(created.Key)-4:] {
			t.Fatalf("created %+v, want a seadex_scout_feed_ key with 4 characters after that and its last 4", created)
		}
		resp, body = script.send(t, http.MethodGet, "/api/feed/keys/all", nil, bearer(admin))
		if resp.StatusCode != http.StatusOK || strings.Contains(string(body), created.Key) || !strings.Contains(string(body), created.Prefix) {
			t.Errorf("GET /api/feed/keys/all = %d %s, want the key's ends and never the key", resp.StatusCode, body)
		}
		if got := site.d.feedRead(t, created.Key); got != "feed" {
			t.Errorf("a feed read with the created key = %s, want the feed", got)
		}
		resp, body = script.send(t, http.MethodDelete, fmt.Sprintf("/api/feed/keys/%d", created.ID), nil, bearer(admin))
		if resp.StatusCode != http.StatusOK || decodeAs[wire.FeedKey](t, "the revoked feed key", body).RevokedAt == nil {
			t.Fatalf("DELETE the feed key with the key with the connections = %d %s, want 200 with revoked_at", resp.StatusCode, body)
		}
		if got := site.d.feedRead(t, created.Key); got != "100" {
			t.Errorf("a feed read with the revoked key = %s, want the bad-key answer (100)", got)
		}
		if got := site.d.feedRead(t, other.Key); got != "feed" {
			t.Errorf("a feed read with the other key = %s, want the feed", got)
		}
	})

	t.Run("the line of the live lists: a session's and a read key's, the key's ending at its revocation", func(t *testing.T) {
		session := owner.openEvents(t, nil)
		key := script.openEvents(t, bearer(reader))
		resp, body := owner.send(t, http.MethodPost, "/api/passes", mustJSON(t, wire.PassStart{Kind: wire.StartReevaluate}), nil)
		if resp.StatusCode != http.StatusAccepted {
			t.Fatalf("POST /api/passes as the owner = %d %s, want 202", resp.StatusCode, body)
		}
		for name, s := range map[string]*eventStream{"the session's stream": session, "the read key's stream": key} {
			var said []string
			for range 2 { // where the list is, and that it moved
				data, ok := s.next("lists", waitTimeout)
				if !ok {
					t.Fatalf("%s ended or said nothing within %s", name, waitTimeout)
				}
				said = append(said, string(decodeAs[httpwire.ListsWord](t, "a word", []byte(data)).At["activity"]))
			}
			if said[0] == "" || said[0] == said[1] {
				t.Errorf("%s said %q, want two versions of the activity", name, said)
			}
		}
		resp, body = owner.send(t, http.MethodDelete, fmt.Sprintf("/api/auth/apikeys/%d", readerID), nil, nil)
		if resp.StatusCode != http.StatusNoContent {
			t.Fatalf("revoking the read key = %d %s, want 204", resp.StatusCode, body)
		}
		if !key.endsWithin(10 * time.Second) {
			t.Error("the revoked key's stream stayed open")
		}
		if session.endsWithin(time.Second) {
			t.Error("the session's stream ended at the key's revocation")
		}
	})

	site.d.stop(t)
}

func bearer(key string) http.Header { return http.Header{"Authorization": {"Bearer " + key}} }

// refusalCode is the code of the error envelope body holds, "" for any other
// body.
func refusalCode(t *testing.T, body []byte) string {
	t.Helper()
	var env httpwire.Envelope
	if json.Unmarshal(body, &env) != nil {
		return ""
	}
	return string(env.Code)
}

// mintScoped creates a key with rights through b's session and returns its
// plaintext and id.
func (b *browser) mintScoped(t *testing.T, label string, rights ...string) (string, int64) {
	t.Helper()
	resp, body := b.send(t, http.MethodPost, "/api/auth/apikeys", mustJSON(t, map[string]any{"label": label, "rights": rights}), nil)
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("POST /api/auth/apikeys for %v = %d %s", rights, resp.StatusCode, body)
	}
	created := decodeAs[accesshttp.KeyCreatedResponse](t, "key created", body)
	return created.Key, int64(created.Details.ID)
}

// saveSection sends save for the section name of the settings as b's session, at the
// state a read of it answers, failing the test unless it is saved. Its secrets are clear
// text, as a form sends them.
func (b *browser) saveSection(t *testing.T, name string, save map[string]any) {
	t.Helper()
	path := "/api/settings/" + name
	resp, body := b.send(t, http.MethodGet, path, nil, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET %s = %d %s", path, resp.StatusCode, body)
	}
	var is struct {
		Tag string `json:"tag"`
	}
	if err := json.Unmarshal(body, &is); err != nil {
		t.Fatal(err)
	}
	resp, body = b.send(t, http.MethodPut, path, mustJSON(t, save), http.Header{"If-Match": {strconv.Quote(is.Tag)}})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("PUT %s = %d %s, want 200", path, resp.StatusCode, body)
	}
}

// arrSave is what a save or a test of an arr sends, turned on.
func arrSave(url, key string) map[string]any {
	return map[string]any{"value": map[string]any{"enabled": true, "url": url, "public_url": ""}, "secrets": map[string]string{"api_key": key}}
}

// eventStream is one GET /api/lists/live held open.
type eventStream struct {
	// frames carries each frame as it arrives and closes at the stream's
	// end.
	frames <-chan sseFrame
}

type sseFrame struct{ event, data string }

// openEvents opens the line of the activity's list as b with header added.
func (b *browser) openEvents(t *testing.T, header http.Header) *eventStream {
	t.Helper()
	ctx, cancel := context.WithCancel(t.Context())
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, b.site.public+"/api/lists/live?kind=activity", http.NoBody)
	if err != nil {
		t.Fatal(err)
	}
	maps.Copy(req.Header, header)
	client := *b.client
	client.Timeout = 0
	resp, err := client.Do(req)
	if err != nil {
		cancel()
		t.Fatalf("GET /api/lists/live: %v", err)
	}
	t.Cleanup(func() {
		cancel()
		_ = resp.Body.Close()
	})
	if resp.StatusCode != http.StatusOK || resp.Header.Get("Content-Type") != "text/event-stream" {
		body, _ := io.ReadAll(resp.Body)
		t.Fatalf("GET /api/lists/live = %d %q %s, want 200 text/event-stream", resp.StatusCode, resp.Header.Get("Content-Type"), body)
	}
	frames := make(chan sseFrame, 64)
	go func() {
		defer close(frames)
		var f sseFrame
		for sc := bufio.NewScanner(resp.Body); sc.Scan(); {
			line := sc.Text()
			switch {
			case line == "":
				if f.event != "" || f.data != "" {
					frames <- f
				}
				f = sseFrame{}
			case strings.HasPrefix(line, "event:"):
				f.event = strings.TrimSpace(strings.TrimPrefix(line, "event:"))
			case strings.HasPrefix(line, "data:"):
				f.data += strings.TrimSpace(strings.TrimPrefix(line, "data:"))
			}
		}
	}()
	return &eventStream{frames: frames}
}

// next is the data of the next frame named event within d, false when the
// stream ends or none arrives.
func (s *eventStream) next(event string, d time.Duration) (string, bool) {
	deadline := time.After(d)
	for {
		select {
		case f, ok := <-s.frames:
			if !ok {
				return "", false
			}
			if f.event == event {
				return f.data, true
			}
		case <-deadline:
			return "", false
		}
	}
}

// endsWithin reports whether the stream ends within d.
func (s *eventStream) endsWithin(d time.Duration) bool {
	deadline := time.After(d)
	for {
		select {
		case _, ok := <-s.frames:
			if !ok {
				return true
			}
		case <-deadline:
			return false
		}
	}
}

// feedRead is the Nyaa Torznab feed's answer to a search with key: "feed"
// for a feed, the Torznab error code for an error, else the status and body.
func (d *daemon) feedRead(t *testing.T, key string) string {
	t.Helper()
	code, body := d.plainGet(t, "/nyaa/api?"+url.Values{"t": {"tvsearch"}, "cat": {"5000,5070"}, "apikey": {key}}.Encode(), nil)
	if code == http.StatusOK && strings.Contains(string(body), "<rss") {
		return "feed"
	}
	if m := torznabErrorCode.FindSubmatch(body); code == http.StatusOK && m != nil {
		return string(m[1])
	}
	return fmt.Sprintf("%d %s", code, body)
}

var torznabErrorCode = regexp.MustCompile(`<error code="(\d+)"`)
