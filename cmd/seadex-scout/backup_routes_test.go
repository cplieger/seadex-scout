package main

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/cplieger/access"
	"github.com/cplieger/go/sqlitestore/backup"
	"github.com/cplieger/go/storewire/backupapi"
	"github.com/cplieger/seadex-scout/internal/healthmark"
	"github.com/cplieger/seadex-scout/internal/server"
	"github.com/cplieger/seadex-scout/internal/settings"
	"github.com/cplieger/seadex-scout/internal/store"
	"github.com/cplieger/seadex-scout/internal/store/storetest"
)

// backupCall sends body to a call over the backups as c, and puts the answer into out.
func (p *passHarness) backupCall(t *testing.T, c credential, method, call, body string, want int, out any) {
	t.Helper()
	var sent []byte
	if body != "" {
		sent = []byte(body)
	}
	w := p.call(t, c, method, "/api/backups/"+call, sent)
	if w.Code != want {
		t.Fatalf("%s %s = %d %s, want %d", method, call, w.Code, w.Body, want)
	}
	if out != nil {
		if err := json.Unmarshal(w.Body.Bytes(), out); err != nil {
			t.Fatal(err)
		}
	}
}

// madeByCall is the name of a backup that c makes by the calls.
func (p *passHarness) madeByCall(t *testing.T, c credential) string {
	t.Helper()
	var a backupapi.Attempt
	p.backupCall(t, c, http.MethodPost, "make", "", http.StatusAccepted, &a)
	for range 600 {
		if a.Ended != nil {
			if a.Failed != "" {
				t.Fatalf("the backup = %+v, want it made", a)
			}
			return string(a.Run)
		}
		time.Sleep(100 * time.Millisecond)
		p.backupCall(t, c, http.MethodGet, "attempts/"+string(a.Attempt), "", http.StatusOK, &a)
	}
	t.Fatal("the backup was not made within a minute")
	return ""
}

// lastChange is how the last restore went, as c reads it.
func (p *passHarness) lastChange(t *testing.T, c credential) backupapi.Change {
	t.Helper()
	var s backupapi.State
	p.backupCall(t, c, http.MethodGet, "state", "", http.StatusOK, &s)
	if s.Change == nil {
		t.Fatalf("the state of the backups = %+v, want a change in it", s)
	}
	return *s.Change
}

// TestARestoreOverTheAPI: a script makes a backup, and only the owner who has just signed in
// brings it back. The app begins to end, and its next start has the data of then and the
// people and keys of today, to the row what the command on the server makes of the same
// folder.
func TestARestoreOverTheAPI(t *testing.T) {
	t.Parallel()
	p := newPassHarness(t, newUpstreamFakes(t), harnessOptions{noSeed: true})
	b := p.atHomeBrowser()
	b.setUp(t, "")
	owner := p.ownerSession(t, time.Now())
	p.saveOverride(t, 1, movieOverride(1, 11))
	script := p.ownerKey(t, access.RightSettings)
	run := p.madeByCall(t, script)
	p.removeOverride(t, 1)
	p.saveOverride(t, 2, movieOverride(2, 22))
	since := p.ownerKey(t, reading...)
	p.close(t)
	command := t.TempDir()
	if err := os.CopyFS(command, os.DirFS(p.dir)); err != nil {
		t.Fatal(err)
	}
	p.compose(t, harnessOptions{noSeed: true})

	body := `{"run":"` + run + `","wish":"made-up-wish-0123456789"}`
	for who, c := range map[string]struct {
		as   credential
		code string
	}{
		"a key": {script, string(access.CodePersonRequired)}, "a sign-in of 20 minutes ago": {p.ownerSession(t, time.Now().Add(-20*time.Minute)), string(access.CodeRecentAuthRequired)},
	} {
		if w := p.call(t, c.as, http.MethodPost, "/api/backups/restore", []byte(body)); w.Code != http.StatusForbidden || !strings.Contains(w.Body.String(), c.code) {
			t.Errorf("a restore by %s = %d %s, want 403 %s", who, w.Code, w.Body, c.code)
		}
	}
	if n := p.again.Load(); n != 0 {
		t.Fatalf("the app begins to end %d times before anybody may ask for it", n)
	}
	var asked backupapi.Asked
	p.backupCall(t, owner, http.MethodPost, "restore", body, http.StatusAccepted, &asked)
	if n := p.again.Load(); n != 1 {
		t.Errorf("after the restore was asked for the app begins to end %d times, want once", n)
	}
	log := p.call(t, owner, http.MethodGet, "/api/auth/security-log", nil)
	if !strings.Contains(log.Body.String(), "backup.restore") || !strings.Contains(log.Body.String(), run) {
		t.Errorf("the security log = %d %s, want who asked for which backup", log.Code, log.Body)
	}
	p.reopen(t, harnessOptions{noSeed: true})
	if ch := p.lastChange(t, owner); !ch.Asked.Equal(asked.Asked) || ch.Ended == nil || ch.Refused != "" || string(ch.Run) != run || ch.Wish != "made-up-wish-0123456789" || ch.By == "" {
		t.Errorf("how the restore went = %+v, want it done", ch)
	}
	wantBack(t, p, since, b)
	kept := []string{"settings_sections", "overrides", "feed_keys", "dismissals", "runs", "alerts"}
	byAPI := p.rows(t, kept...)

	other := &passHarness{up: p.up, clock: p.clock, armed: &armedFault{}, dir: command, ownerUser: p.ownerUser}
	names := []string{"restore"}
	f, err := os.ReadDir(store.BackupsDir(command))
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range f {
		if strings.HasSuffix(e.Name(), ".db") {
			names = append(names, e.Name())
		}
	}
	if code := runStoreCommand(names, command, io.Discard, t.Output()); code != 0 {
		t.Fatalf("store %v exits %d", names, code)
	}
	other.compose(t, harnessOptions{noSeed: true})
	t.Cleanup(func() { other.close(t) })
	wantBack(t, other, since, nil)
	if d := lineDiff(byAPI, other.rows(t, kept...)); d != "" {
		t.Errorf("the command makes something else of the same backup: %s", d)
	}
}

// wantBack holds p to the data of then and the people and keys of today.
func wantBack(t *testing.T, p *passHarness, since credential, b *browser) {
	t.Helper()
	_, then := p.storedOverride(t, 1)
	_, later := p.storedOverride(t, 2)
	if !then || later {
		t.Errorf("the override of then is there: %t, and that of later: %t; want the first alone", then, later)
	}
	if w := p.call(t, since, http.MethodGet, "/api/library", nil); w.Code != http.StatusOK {
		t.Errorf("a key made after the backup = %d %s, want 200", w.Code, w.Body)
	}
	if b == nil {
		return
	}
	if w := b.ask(t, http.MethodGet, "/api/library", ""); w.Code != http.StatusOK {
		t.Errorf("today's session = %d %s, want 200", w.Code, w.Body)
	}
}

// held is a start of p over a store that does not open, in which p answers calls until end.
func (p *passHarness) held(t *testing.T) (end func()) {
	t.Helper()
	_, end = p.heldFiles(t)
	return end
}

// heldFiles is held with the files of that store.
func (p *passHarness) heldFiles(t *testing.T) (files *store.Files, end func()) {
	t.Helper()
	p.deps.marks = healthmark.New()
	_, oerr, err := openOrHold(t.Context(), &p.deps)
	if err != nil || oerr == nil || oerr.Reason != store.ReasonUnreadable {
		t.Fatalf("open = hold %v, error %v; want the hold state", oerr, err)
	}
	re, kf, err := holdReach(t.Context(), &p.deps, oerr)
	if err != nil {
		t.Fatal(err)
	}
	srv, err := holdServer(&p.deps, oerr, re, newConditionLog())
	if err != nil {
		t.Fatal(err)
	}
	p.c.reach, p.c.server = re, func() (*server.Server, error) { return srv, nil }
	return oerr.Files, func() {
		if err := errors.Join(re.close(), oerr.Release()); err != nil {
			t.Error(err)
		}
		closeKeyFile(kf)
		p.deps.marks.Close()
	}
}

// TestARestoreBesideADamagedStore: the app's own file is damaged and the accounts are whole,
// so the owner still signs in, sees the state of the backups and brings one back by the calls.
// They have to agree that what only today's file has is lost.
func TestARestoreBesideADamagedStore(t *testing.T) {
	t.Parallel()
	p := newPassHarness(t, newUpstreamFakes(t), harnessOptions{noSeed: true})
	p.atHomeBrowser().setUp(t, "")
	owner := p.ownerSession(t, time.Now())
	p.saveOverride(t, 1, movieOverride(1, 11))
	run := p.madeByCall(t, owner)
	p.close(t)
	f, err := os.OpenFile(filepath.Join(store.LiveDir(p.dir), store.FileName+".db"), os.O_RDWR, 0)
	if err == nil {
		_, err = f.WriteAt([]byte(strings.Repeat("damage", 4096)), 0)
		err = errors.Join(err, f.Close())
	}
	if err != nil {
		t.Fatal(err)
	}

	end := p.held(t)
	if w := p.call(t, owner, http.MethodGet, "/api/status", nil); w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `"reason":"store_unreadable"`) {
		t.Errorf("the health beside the damaged store = %d %s, want 200 and store_unreadable", w.Code, w.Body)
	}
	var all backupapi.Runs
	p.backupCall(t, owner, http.MethodGet, "runs", "", http.StatusOK, &all)
	asks := []backupapi.Agreement{"today_unreadable:" + store.FileName}
	if !slices.ContainsFunc(all.Runs, func(r backupapi.Run) bool {
		return string(r.Run) == run && r.Refused == "" && slices.Equal(r.Asks, asks)
	}) {
		t.Fatalf("the backups = %+v, want %s among them, which asks %v", all.Runs, run, asks)
	}
	var state backupapi.State
	p.backupCall(t, owner, http.MethodGet, "state", "", http.StatusOK, &state)
	if len(state.Counts) != 0 || state.Change != nil {
		t.Errorf("the state of the backups = %+v, want no number of what nobody can read, and no change", state)
	}
	p.backupCall(t, owner, http.MethodPost, "restore", `{"run":"`+run+`","wish":"made-up-wish-0000000001"}`, http.StatusConflict, nil)
	p.backupCall(t, owner, http.MethodPost, "restore",
		`{"run":"`+run+`","wish":"made-up-wish-0000000002","agreed":["today_unreadable:`+store.FileName+`"]}`, http.StatusAccepted, nil)
	end()

	p.closed = false
	p.compose(t, harnessOptions{noSeed: true})
	if ch := p.lastChange(t, owner); ch.Refused != "" || ch.Ended == nil {
		t.Errorf("how the restore went = %+v, want it done", ch)
	}
	if _, found := p.storedOverride(t, 1); !found {
		t.Error("the override of the backup did not come back")
	}
}

// TestTheHoldStateTellsOfTheBackups: the app's own file does not open, and the folder that
// somebody has chosen for the backups is away. The page and the figures say both.
func TestTheHoldStateTellsOfTheBackups(t *testing.T) {
	t.Parallel()
	place := t.TempDir()
	nas := filepath.Join(place, "nas")
	if err := os.Mkdir(nas, 0o700); err != nil {
		t.Fatal(err)
	}
	p := newPassHarness(t, newUpstreamFakes(t), harnessOptions{noSeed: true, place: place})
	owner := p.ownerSession(t, time.Now())
	p.backupCall(t, owner, http.MethodPost, "move", `{"folder":"nas"}`, http.StatusNoContent, nil)
	p.close(t)
	if err := errors.Join(os.WriteFile(filepath.Join(store.LiveDir(p.dir), store.FileName+".db"), []byte("damaged"), 0o600), os.RemoveAll(nas)); err != nil {
		t.Fatal(err)
	}
	files, end := p.heldFiles(t)
	defer end()
	lookAtBackups(t.Context(), files)
	w := p.call(t, owner, http.MethodGet, "/api/status/components/store", nil)
	for _, code := range []string{"store_unreadable", backup.CondFolderGone} {
		if !strings.Contains(w.Body.String(), `"code":"`+code+`"`) {
			t.Errorf("GET /api/status/components/store = %d %s, want %s in it", w.Code, w.Body, code)
		}
	}
}

// TestAKeySetsTheBackupsUp: an agent with the right `settings` chooses the hour and the folder and
// has more backups stay. Whatever takes a backup away, or brings one back, is for a person.
func TestAKeySetsTheBackupsUp(t *testing.T) {
	t.Parallel()
	place := t.TempDir()
	if err := os.Mkdir(filepath.Join(place, "nas"), 0o700); err != nil {
		t.Fatal(err)
	}
	p := newPassHarness(t, newUpstreamFakes(t), harnessOptions{place: place})
	p.owner(t)
	key := p.ownerKey(t, access.RightView, access.RightSettings)
	save := func(s backupapi.Settings) *httptest.ResponseRecorder {
		t.Helper()
		return p.putSection(t, key, settings.SectionBackups, section[backupapi.Settings](t, p, key, settings.SectionBackups).Tag, s)
	}
	if w := save(backupapi.Settings{Hour: 4, Nightly: 9, ByHand: 7, ByKey: 3}); w.Code != http.StatusOK {
		t.Errorf("a key that has more backups stay = %d %s, want 200", w.Code, w.Body)
	}
	w := save(backupapi.Settings{Hour: 4, Nightly: 5, ByHand: 7, ByKey: 3})
	if said := envelopeOf(w); w.Code != http.StatusForbidden || said.Code != "person_required" || !strings.Contains(w.Body.String(), "value.nightly") {
		t.Errorf("a key that has fewer stay = %d %s, want 403 person_required at value.nightly", w.Code, w.Body)
	}
	if got := section[backupapi.Settings](t, p, key, settings.SectionBackups).Value; got.Nightly != 9 {
		t.Errorf("after it %d nightly ones stay, want the 9 of before", got.Nightly)
	}
	p.backupCall(t, key, http.MethodGet, "folders", "", http.StatusOK, nil)
	p.backupCall(t, key, http.MethodPost, "move", `{"folder":"nas"}`, http.StatusNoContent, nil)
	for method, call := range map[string]string{http.MethodPost: "restore", http.MethodDelete: "runs/" + p.madeByCall(t, key)} {
		if w := p.call(t, key, method, "/api/backups/"+call, []byte(`{"run":"x","wish":"made-up-wish-0000000001"}`)); w.Code != http.StatusForbidden || envelopeOf(w).Code != "person_required" {
			t.Errorf("a key on %s %s = %d %s, want 403 person_required", method, call, w.Code, w.Body)
		}
	}
}

// TestWhoReadsHowTheBackupsAreSet: whoever may look at the app sees when a backup is made and how
// many stay, and whoever may set it up as well changes them. One right without the other reads
// or changes nothing, and the answer names the one that is missing.
func TestWhoReadsHowTheBackupsAreSet(t *testing.T) {
	t.Parallel()
	p := newPassHarness(t, newUpstreamFakes(t), harnessOptions{})
	p.owner(t)
	owner := p.ownerSession(t, time.Now())
	const path = "/api/settings/" + settings.SectionBackups
	more := backupapi.Settings{Hour: 2, Nightly: 7, ByHand: 7, ByKey: 3}
	for who, tt := range map[string]struct {
		rights       []string
		reads, saves int
		missing      string
	}{
		"view":              {[]string{access.RightView}, http.StatusOK, http.StatusForbidden, access.RightSettings},
		"view and settings": {[]string{access.RightView, access.RightSettings}, http.StatusOK, http.StatusOK, ""},
		"settings alone":    {[]string{access.RightSettings}, http.StatusForbidden, 0, access.RightView},
	} {
		key := p.ownerKey(t, tt.rights...)
		r := p.call(t, key, http.MethodGet, path, nil)
		if r.Code != tt.reads {
			t.Errorf("a key with %s reads how the backups are set = %d %s, want %d", who, r.Code, r.Body, tt.reads)
		}
		if r.Code == http.StatusOK && !strings.Contains(r.Body.String(), `"hour":2`) {
			t.Errorf("a key with %s reads %s, want the values", who, r.Body)
		}
		refused := r
		if tt.saves != 0 {
			more.Nightly++
			w := p.putSection(t, key, settings.SectionBackups, section[backupapi.Settings](t, p, owner, settings.SectionBackups).Tag, more)
			if w.Code != tt.saves {
				t.Errorf("a key with %s has more backups stay = %d %s, want %d", who, w.Code, w.Body, tt.saves)
			}
			refused = w
		}
		if said := envelopeOf(refused); tt.missing != "" && (said.Code != "auth_right_required" || !strings.Contains(said.Message, tt.missing)) {
			t.Errorf("a key with %s is answered %q %q, want auth_right_required and the right %s named", who, said.Code, said.Message, tt.missing)
		}
	}
}

// TestWhoSaysThatTheSettingsAreRight: to confirm numbers that delete is to save them. So it takes
// a person who has signed in a moment ago, and no key.
func TestWhoSaysThatTheSettingsAreRight(t *testing.T) {
	t.Parallel()
	p := newPassHarness(t, newUpstreamFakes(t), harnessOptions{noSeed: true})
	storetest.Backup(t, p.c.db.db)
	p.write(t, func(tx *store.Tx) error { _, err := tx.Exec("delete from settingsapi_confirmed"); return err })
	p.reopen(t, harnessOptions{noSeed: true})
	confirm := func(c credential) *httptest.ResponseRecorder {
		t.Helper()
		tag := decodeAnswer[struct {
			Tag string `json:"tag"`
		}](t, "the sections", p.call(t, c, http.MethodGet, "/api/settings/sections", nil), http.StatusOK).Tag
		return p.gated(t, c, http.MethodPost, "/api/settings/confirm", nil, http.Header{"If-Match": {`"` + tag + `"`}})
	}
	for who, c := range map[string]credential{
		"a key with every right":                p.ownerKey(t, access.RightSettings, access.RightConnections, access.RightView),
		"a person who signed in 20 minutes ago": p.ownerSession(t, time.Now().Add(-20*time.Minute)),
	} {
		if w := confirm(c); w.Code != http.StatusForbidden || p.confirmed(t) {
			t.Errorf("%s confirms the settings = %d %s, want 403", who, w.Code, w.Body)
		}
	}
	if w := confirm(p.ownerSession(t, time.Now())); w.Code >= 300 || !p.confirmed(t) {
		t.Errorf("a person who has just signed in confirms the settings = %d %s, want it done", w.Code, w.Body)
	}
}
