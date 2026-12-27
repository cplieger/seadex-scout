package server

import (
	"encoding/json"
	"net/http"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/cplieger/access"
)

// TestPrincipalOnTheContext: a handler reads the principal the guard
// admitted, and a public row's is no one.
func TestPrincipalOnTheContext(t *testing.T) {
	rig := newGuardRig(t)
	seen := func(t *testing.T, path string, c caller) guardSeen {
		t.Helper()
		w := rig.serve(t, http.MethodGet, path, c, nil)
		var got guardSeen
		if err := json.Unmarshal(w.Body.Bytes(), &got); w.Code != http.StatusOK || err != nil {
			t.Fatalf("GET %s = %d %s", path, w.Code, w.Body)
		}
		return got
	}
	session, sessionID := rig.c.newSession(t, time.Now(), time.Time{})
	t.Run("a public row runs as no one", func(t *testing.T) {
		if got := seen(t, "/public", session); got != (guardSeen{}) {
			t.Errorf("= %+v, want no one", got)
		}
	})
	t.Run("the owner's session", func(t *testing.T) {
		got := seen(t, "/read", session)
		if got.SessionID != sessionID || got.User != ownerKey() || got.KeyID != 0 {
			t.Errorf("= %+v, want session %s of %s", got, sessionID, ownerKey())
		}
	})
	t.Run("an operate key", func(t *testing.T) {
		key, keyID := rig.c.bearer(t, time.Time{}, "operate")
		got := seen(t, "/read", key)
		if got.KeyID != keyID || got.User != ownerKey() || got.SessionID != "" {
			t.Errorf("= %+v, want key %d of %s", got, keyID, ownerKey())
		}
	})
}

func TestPrincipalNamesTheWriteActor(t *testing.T) {
	c := mustCredentials(t)
	actor := func(ap access.Principal) string { return actorOf(t.Context(), ap, c.store) }

	t.Run("no principal names no actor", func(t *testing.T) {
		if a := actor(access.Principal{}); a != "" {
			t.Errorf("actor = %q, want none", a)
		}
	})
	t.Run("the owner's session acts as owner", func(t *testing.T) {
		ap, err := c.session(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		if a := actor(ap); a != "owner" {
			t.Errorf("actor = %q, want owner", a)
		}
	})
	t.Run("an API key acts under its name", func(t *testing.T) {
		ap, err := c.labelledKey(t.Context(), "nightly sync", "operate")
		if err != nil {
			t.Fatal(err)
		}
		if a := actor(ap); a != "nightly sync" {
			t.Errorf("actor = %q, want the key's name", a)
		}
	})
	t.Run("a key name is one printable line", func(t *testing.T) {
		ap, err := c.labelledKey(t.Context(), "sync\nlevel=ERROR msg=forged", "operate")
		if err != nil {
			t.Fatal(err)
		}
		if a := actor(ap); strings.ContainsAny(a, "\n\r") || !strings.HasPrefix(a, "sync") {
			t.Errorf("actor = %q, want the name on one line", a)
		}
	})
	t.Run("a key the account store no longer lists acts under its id", func(t *testing.T) {
		ap, err := c.key(t.Context(), "operate")
		if err != nil {
			t.Fatal(err)
		}
		other := mustCredentials(t)
		if a, want := actorOf(t.Context(), ap, other.store), "key-"+strconv.FormatInt(ap.KeyID, 10); a != want {
			t.Errorf("actor = %q, want %q", a, want)
		}
	})
}
