package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/cplieger/access/accesswire"
	"github.com/cplieger/go/storewire/backupapi"
	"github.com/cplieger/seadex-scout/internal/store"
)

// setupCode is the code that the command on the server prints.
func (p *passHarness) setupCode(t *testing.T) string {
	t.Helper()
	code, out, errs := adminRun(t, p.adminSocket(t), "setup-token")
	if code != 0 {
		t.Fatalf("setup-token: exit %d, %s", code, errs)
	}
	return strings.TrimSpace(out)
}

// askSetup asks a call over the backups of the first setup, with code when there is one. Nobody
// has an account yet, so the call may name none.
func askSetup(t *testing.T, b *browser, code, method, call, body string) *httptest.ResponseRecorder {
	t.Helper()
	b.hint = ""
	hdr := http.Header{}
	if code != "" {
		hdr.Set(accesswire.SetupTokenHeader, code)
	}
	return b.askWith(t, method, "/api/backups/setup/"+call, body, hdr)
}

// TestABackupComesBackInTheFirstSetup: on a new server whoever has the code of the setup finds
// the share with the backups, sees them and brings one back, by the calls alone, and then sets
// the app up. Nobody else sees that there are any, and with an owner these calls are over.
func TestABackupComesBackInTheFirstSetup(t *testing.T) {
	t.Parallel()
	old := newPassHarness(t, newUpstreamFakes(t), harnessOptions{noSeed: true, emptyFolder: true})
	old.atHomeBrowser().setUp(t, "")
	old.saveOverride(t, 1, movieOverride(1, 11))
	run := old.madeByCall(t, old.ownerSession(t, time.Now()))
	old.close(t)
	place := t.TempDir()
	if err := os.CopyFS(filepath.Join(place, "nas"), os.DirFS(store.BackupsDir(old.dir))); err != nil {
		t.Fatal(err)
	}

	o := harnessOptions{noSeed: true, emptyFolder: true, place: place}
	p := openPassHarness(t, t.TempDir(), newUpstreamFakes(t), o)
	b := p.atHomeBrowser()
	if !asksForTheCode(t, b) {
		t.Error("beside a backup somebody at home is not asked for the code")
	}
	code := p.setupCode(t)
	restore := `{"run":"` + run + `","agreed":["other_store"],"wish":"made-up-wish-0123456789"}`
	for _, c := range [][3]string{
		{http.MethodGet, "runs", ""},
		{http.MethodGet, "state", ""},
		{http.MethodGet, "folders", ""},
		{http.MethodPost, "move", `{"folder":"nas"}`},
		{http.MethodPost, "restore", restore},
	} {
		for with, reason := range map[string]string{"": "setup_token_required", "made-up-wrong-code": "setup_token_invalid"} {
			if w := askSetup(t, b, with, c[0], c[1], c[2]); w.Code != http.StatusForbidden || envelopeOf(w).Code != "auth_setup_refused" || envelopeOf(w).Reason != reason {
				t.Errorf("%s with the code %q = %d %s, want 403 %s", c[1], with, w.Code, w.Body, reason)
			}
		}
	}
	if w := b.askWith(t, http.MethodGet, "/api/backups/runs", "", http.Header{accesswire.SetupTokenHeader: {code}}); w.Code != http.StatusUnauthorized {
		t.Errorf("the owner's own list with the code of the setup = %d %s, want 401", w.Code, w.Body)
	}

	ask := func(method, call, body string, want int, out any) {
		t.Helper()
		w := askSetup(t, b, code, method, call, body)
		if w.Code != want {
			t.Fatalf("%s %s = %d %s, want %d", method, call, w.Code, w.Body, want)
		}
		if out != nil {
			if err := json.Unmarshal(w.Body.Bytes(), out); err != nil {
				t.Fatal(err)
			}
		}
	}
	var folders backupapi.Folders
	ask(http.MethodGet, "folders", "", http.StatusOK, &folders)
	if !slices.ContainsFunc(folders.Folders, func(f backupapi.Folder) bool { return f.Folder == "nas" }) {
		t.Fatalf("the folders = %+v, want nas among them", folders)
	}
	ask(http.MethodPost, "move", `{"folder":"nas"}`, http.StatusNoContent, nil)
	var runs backupapi.Runs
	ask(http.MethodGet, "runs", "", http.StatusOK, &runs)
	if len(runs.Runs) != 1 || string(runs.Runs[0].Run) != run {
		t.Fatalf("the backups = %+v, want %s alone", runs, run)
	}
	if want := []backupapi.Agreement{"other_store"}; !slices.Equal(runs.Runs[0].Asks, want) {
		t.Errorf("the backup of another server asks %q, want %q", runs.Runs[0].Asks, want)
	}
	if w := askSetup(t, b, code, http.MethodPost, "restore", `{"run":"`+run+`","wish":"made-up-wish-0000000001"}`); w.Code != http.StatusConflict || envelopeOf(w).Code != "backup_not_agreed" {
		t.Errorf("a restore without agreeing = %d %s, want 409 backup_not_agreed", w.Code, w.Body)
	}
	if n := p.again.Load(); n != 0 {
		t.Errorf("the app begins to end %d times before anybody has agreed", n)
	}
	var asked backupapi.Asked
	ask(http.MethodPost, "restore", restore, http.StatusAccepted, &asked)
	if n := p.again.Load(); n != 1 {
		t.Errorf("after the restore was asked for the app begins to end %d times, want once", n)
	}

	p.reopen(t, o)
	if w := askSetup(t, b, code, http.MethodGet, "state", ""); w.Code != http.StatusForbidden {
		t.Errorf("the code of before the restore = %d %s, want 403", w.Code, w.Body)
	}
	code = p.setupCode(t)
	var state backupapi.State
	ask(http.MethodGet, "state", "", http.StatusOK, &state)
	if ch := state.Change; ch == nil || ch.Ended == nil || ch.Refused != "" || ch.Wish != "made-up-wish-0123456789" || !ch.Asked.Equal(asked.Asked) {
		t.Errorf("how the restore went = %+v, want it done", ch)
	}
	if p.c.db.db.Lost() {
		t.Error("the store counts as gone, though somebody has brought it back")
	}
	b.setUp(t, code)
	if _, found := p.storedOverride(t, 1); !found {
		t.Error("the override of before is not there")
	}
	if w := askSetup(t, b, code, http.MethodGet, "runs", ""); w.Code != http.StatusForbidden || envelopeOf(w).Reason != "setup_complete" {
		t.Errorf("the calls of the setup beside an owner = %d %s, want 403 setup_complete", w.Code, w.Body)
	}
	log := p.call(t, p.ownerSession(t, time.Now()), http.MethodGet, "/api/auth/security-log", nil)
	if !strings.Contains(log.Body.String(), "accounts_restored") {
		t.Errorf("the security log = %d %s, want that the accounts came back", log.Code, log.Body)
	}
}
