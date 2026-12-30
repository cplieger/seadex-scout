package main

import (
	"cmp"
	"encoding/json"
	"fmt"
	"maps"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/cplieger/access"
	"github.com/cplieger/access/account"
	"github.com/cplieger/animap/mapread"
	"github.com/cplieger/go/core/masked"
	"github.com/cplieger/seadex-scout/internal/arrcmd"
	"github.com/cplieger/seadex-scout/internal/grablog"
	"github.com/cplieger/seadex-scout/internal/passes"
	"github.com/cplieger/seadex-scout/internal/seadex"
	"github.com/cplieger/seadex-scout/internal/settings"
	"github.com/cplieger/seadex-scout/internal/store"
	"github.com/cplieger/seadex-scout/internal/store/storetest"
	"github.com/cplieger/seadex-scout/internal/view"
	"github.com/cplieger/seadex-scout/internal/wire"
)

// toldBy is each table some page shows and the lists that show it, which must
// move when one of its rows does.
var toldBy = map[string][]string{
	"copies":           {"copy", "library"},
	"copy_items":       {"copy", "library"},
	"feed_offers":      {"copy", "library"}, // a copy shows what the feed offers for it
	"dismissals":       {"dismissal", "library"},
	"catalogue":        {"entry", "library"},
	"map_entries":      {"entry", "library"},
	"map_anidb":        {"entry", "library"},
	"library_items":    {"entry", "library"},
	"catalogue_fetch":  {"upstream"},
	"map_release":      {"upstream"},
	"libraries":        {"arr_tags", "upstream"},
	"feed_items":       {"feed"},
	"feed_owners":      {"feed"},
	"grab_attempts":    {"grabs", "library", "activity"},
	"runs":             {"activity", "start"},
	"seen":             {"start", "library", "activity"},
	"settings":         {"settings", "start", "library"},
	"settings_secrets": {"settings"},
	"overrides":        {"overrides"},
	"overrides_gone":   {"overrides"}, // the tag a new override names
	"feed_keys":        {"feed_keys"},
	"gate_disables":    {"health"}, // when a key was turned off, which its gate tells of before it is stored
	findingsRead:       {"finding"},
	healthRead:         {"health"},
	grabsRead:          {"grabs", "library", "activity"},
}

// together are the tables whose rows never move without those of another of
// their kind: a part's secrets with the part, a copy's items with the copy, an
// attempt with the grabs as read, a removed override's tag with the override, a
// refused key with the arr it fails.
var together = map[string]bool{"gate_disables": true, "settings_secrets": true, "copy_items": true, "grab_attempts": true, "overrides_gone": true}

// What the pages show of health is each component's state and of the grabs
// what the arrs said last, so these stand for the health table, whose other
// facts move with every pass, for the findings no alert told of, and for what
// is in memory alone.
const (
	healthRead   = "health, as read"
	grabsRead    = "grabs, as read"
	findingsRead = "findings, as read"
)

// untold is each table whose rows no page shows, with why.
var untold = map[string]string{
	"health":        "its states are " + healthRead,
	"meta":          "counters of the store, and the restore a start tells of",
	"view_inputs":   "what the copies were judged from, for the next start",
	"library_reads": "when a title was read, for the next look at the imports",
	"anilist_memo":  "AniList's titles, for the next check",
	"feed_state":    "its generation moves only with feed_items or feed_owners; the cursor is the title search's own",
	"feed_titles":   "titles of the trackers, which a served item carries",
	"feed_ledger":   "what the feed took note of, so it is new once",
	"alerts":        "those that were told are " + findingsRead,
	"grab_batches":  "no read shows a batch yet",
}

// shown is every table's rows and the two reads as text, by name.
func (p *passHarness) shown(t *testing.T) map[string]string {
	t.Helper()
	var tables, findings []string
	var health strings.Builder
	p.read(t, func(r *store.ReadTx) (err error) {
		if tables, err = store.All(r, store.Column[string], "select name from sqlite_schema where type = 'table' and name not like 'sqlite%'"); err != nil {
			return err
		}
		if findings, err = store.All(r, store.Column[string], "select concat_ws(' ', finding, facts, resolved_at) from alerts where not forfeited order by finding"); err != nil {
			return err
		}
		conds, err := p.c.schema.health.Conditions(r, p.clock.now())
		for i := range conds {
			c := &conds[i]
			fmt.Fprintf(&health, "%s %+v since %v, %s %d\n", c.ID, c.Verdict, c.Since, c.Failure.Code, c.Failure.Status)
		}
		return err
	})
	out := map[string]string{healthRead: health.String(), findingsRead: strings.Join(findings, "\n")}
	for _, table := range tables {
		out[table] = p.rows(t, table)
	}
	grabs, err := json.Marshal(p.grabs(t))
	if err != nil {
		t.Fatal(err)
	}
	out[grabsRead] = string(grabs)
	return out
}

// TestEveryChangeMovesItsLists drives the daemon through what changes its
// store and checks, step by step, that every list which shows a row that moved
// has another version: a page reads again only what moved, so what no list
// tells of stays stale on it.
func TestEveryChangeMovesItsLists(t *testing.T) {
	t.Parallel()
	up := newUpstreamFakes(t)
	p := newPassHarness(t, up, harnessOptions{feed: true})
	owner := p.ownerSession(t, time.Now())
	call := func(method, target, body string, status int) []byte {
		t.Helper()
		w := p.call(t, owner, method, target, []byte(body))
		if w.Code != status {
			t.Fatalf("%s %s = %d %s, want %d", method, target, w.Code, w.Body, status)
		}
		return w.Body.Bytes()
	}
	after := libraryAfter()
	after.entries[4] = gib // a release the feed has not seen yet
	check := func(f libraryFixture) {
		t.Helper()
		f.serve(t, up, p.clock.now())
		p.runExecuted(t, passes.KindFull)
	}
	// place runs a full check over a release of the map that places the one
	// episode of anime 7 on a series' second season.
	place := func(tag string, episode int) {
		t.Helper()
		doc := fixtureDocument([]int{1, 2, 3, 4, 7, 1001})
		for i := range doc.Anime {
			if a := &doc.Anime[i]; a.AniDBID == 7 {
				a.Episodes[0].TVDB = &[]mapread.Target{{Season: 2, Episode: episode}}
			}
		}
		up.setMappingRelease(t, doc, tag)
		p.runExecuted(t, passes.KindFull)
	}
	var (
		dismissed view.Key
		attempt   uint64
		batch     uint64
		key       wire.FeedKeyCreated
	)
	// wait is how long after the step before it one comes, an hour for 0.
	steps := []struct {
		do   func()
		name string
		wait time.Duration
	}{
		{name: "the first full check", do: func() { check(libraryBefore()) }},
		{name: "a check where a copy goes, one comes and one changes", do: func() { check(after) }},
		{name: "a quick check with nothing new", do: func() { p.runExecuted(t, passes.KindQuick) }},
		{name: "a dismissal", do: func() {
			for k, c := range p.copies(t) {
				if c.Judged.Finding != "" {
					dismissed = k
				}
			}
			c := p.copies(t)[dismissed]
			decodeAnswer[wire.Dismissal](t, "dismiss", p.dismiss(t, owner, dismissed, c.ReleaseKey()), http.StatusOK)
		}},
		{name: "Show again", do: func() { call(http.MethodPost, dismissalPath(dismissed)+"/restore", "", http.StatusNoContent) }},
		{name: "Mark all seen", do: func() {
			call(http.MethodPost, "/api/me/last-seen/mark", fmt.Sprintf(`{"seq":%d}`, p.seqHead(t)), http.StatusOK)
		}},
		{name: "an ignored entry", do: func() { call(http.MethodPost, "/api/entries/3/ignore", "", http.StatusOK) }},
		{name: "an entry no longer ignored", do: func() { call(http.MethodPost, "/api/entries/3/unignore", "", http.StatusOK) }},
		{name: "a Filters save", do: func() { p.saveSettings(t, &settings.Filters{RequireDualAudio: true}) }},
		{name: "a new Sonarr key", do: func() {
			var conn settings.Connections
			p.read(t, func(r *store.ReadTx) (err error) { conn, err = p.c.schema.settings.Connections(r); return err })
			_, path, _ := settings.SecretField(settings.SecretSonarrAPIKey)
			edit := settings.SecretEdit{Set: map[string]masked.Secret{path: masked.NewSecret("another-key")}}
			if _, err := p.c.SaveSettings(t.Context(), p.settingsSave(t, &conn, edit)); err != nil {
				t.Fatal(err)
			}
		}},
		{name: "an override", do: func() { p.saveOverride(t, 1001, movieOverride(1001, movedTMDB(1001))) }},
		{name: "its removal", do: func() { p.removeOverride(t, 1001) }},
		{name: "a new feed key", do: func() {
			if err := json.Unmarshal(call(http.MethodPost, "/api/feed/keys", string(nameBody("Sonarr")), http.StatusCreated), &key); err != nil {
				t.Fatal(err)
			}
		}},
		{name: "a feed key's new name", do: func() {
			call(http.MethodPost, feedKeyPath(uint64(key.ID))+"/rename", string(nameBody("Anime")), http.StatusOK)
		}},
		{name: "a revoked feed key", do: func() { call(http.MethodDelete, feedKeyPath(uint64(key.ID)), "", http.StatusOK) }},
		{name: "a key Sonarr refuses", do: func() {
			up.mu.Lock()
			up.sonarrStatus = http.StatusUnauthorized
			up.mu.Unlock()
			p.runExecuted(t, passes.KindFull)
		}},
		{name: "the key Sonarr takes again", do: func() {
			up.mu.Lock()
			up.sonarrStatus = 0
			up.mu.Unlock()
			if status, got, env := p.testConnection(t, owner, "sonarr", `{}`); got.Outcome != wire.ConnectionConnected {
				t.Fatalf("the test = %d %+v %+v, want connected", status, got, env)
			}
			p.runExecuted(t, passes.KindFull)
		}},
		{name: "an arr that fails", do: func() {
			up.failLists(0, http.StatusServiceUnavailable, 0)
			p.runExecuted(t, passes.KindFull)
		}},
		{name: "an arr that answers again", do: func() {
			up.failLists(0, 0, 0)
			p.runExecuted(t, passes.KindFull)
		}},
		{name: "SeaDex edits an entry no copy has", do: func() {
			up.editEntry(2, p.clock.now(), func(e *seadex.Entry) { e.Torrents[0].Files[0].Name = "Series 2 - 01v2 [Best].mkv" })
			p.runExecuted(t, passes.KindFull)
		}},
		{name: "a film nobody maps comes to Radarr", do: func() {
			known := after.copies[2]
			file := known.file()
			up.setMovies(fakeMovie{File: &file, Title: known.title(), ID: known.ID, TMDBID: known.ID * 10}, fakeMovie{Title: "Not an anime", ID: 1900, TMDBID: 1})
			p.runExecuted(t, passes.KindFull)
		}},
		{name: "a release of the map with one entry more", do: func() {
			up.setMappingRelease(t, fixtureDocument([]int{1, 2, 3, 4, 7, 1001}), "v2026.11.02")
			p.runExecuted(t, passes.KindFull)
		}},
		{name: "a release of the map that places its episode elsewhere", do: func() { place("v2026.11.03", 1) }},
		{name: "one that corrects only the episode", do: func() { place("v2026.11.04", 2) }},
		{name: "a feed item two weeks old", wait: 15 * 24 * time.Hour, do: func() { p.runExecuted(t, passes.KindFull) }},
		{name: "a grab batch", do: func() {
			p.write(t, func(tx *store.Tx) (err error) {
				batch, err = p.c.schema.batches.Begin(tx, arrcmd.Credential{Kind: arrcmd.CredentialSession, ID: "s"}, []view.Key{dismissed})
				return err
			})
		}},
		{name: "a line of the batch", do: func() {
			p.write(t, func(tx *store.Tx) error {
				return p.c.schema.batches.SetLine(tx, batch, 0, &arrcmd.Line{State: arrcmd.LineSearching})
			})
		}},
		{name: "a grab about to be sent", do: func() {
			attempt = p.sendGrab(t, &grablog.Attempt{Copy: dismissed, GUID: "https://nyaa.si/view/1", Title: "Series 1"})
		}},
		{name: "the arr's answer to it", do: func() {
			p.write(t, func(tx *store.Tx) error {
				return p.c.schema.grabs.Answer(tx, attempt, grablog.Answer{Code: grablog.AnswerGrabbed})
			})
		}},
		{name: "a first arr watch round", do: func() {
			up.setReads(fakeRadarr, []fakeDownload{{ID: "dl-1", State: "downloading", Item: 1001, Size: 100, Left: 90}},
				fakeHistory{Date: p.clock.now(), Event: "grabbed", DownloadID: "dl-1", Title: "Movie 1001", GUID: "https://nyaa.si/view/1001", Source: "Rss", ID: 1, Item: 1001})
			p.watchRound(t)
		}},
		{name: "a download that went on", do: func() {
			up.listQueue(fakeRadarr, fakeDownload{ID: "dl-1", State: "downloading", Item: 1001, Size: 100, Left: 10})
			p.watchRound(t)
		}},
		{name: "the end of the batch", do: func() { p.write(t, p.c.schema.batches.CloseInterrupted) }},
		{name: "the care that drops what is too old", wait: passes.RunsKept + time.Hour, do: func() {
			p.c.db.db.RunCare(t.Context(), p.clock.now(), func() {})
			for _, table := range []string{"runs", "grab_attempts", "grab_batches"} {
				if n := storetest.Count(t, p.c.db.db, table, ""); n != 0 {
					t.Errorf("%d old rows of %s are left", n, table)
				}
			}
		}},
	}

	every := everyList(t)
	// alone is each table that once was the only one to move of those a list
	// shows: only then does that list's move prove the table's own.
	alone := map[string]bool{}
	before := p.shown(t)
	for table := range before {
		if _, told := toldBy[table]; told == (untold[table] != "") {
			t.Errorf("the table %s must stand in exactly one of toldBy and untold", table)
		}
	}
	for _, step := range steps {
		p.clock.advance(cmp.Or(step.wait, time.Hour))
		// The time alone may turn a component or a grab, which is no change of
		// the store.
		before = p.shown(t)
		at := p.listsNow(t, owner, every)
		step.do()
		now := p.shown(t)
		spokenFor := map[string][]string{}
		for _, table := range slices.Sorted(maps.Keys(now)) {
			if now[table] == before[table] {
				continue
			}
			for _, list := range toldBy[table] {
				spokenFor[list] = append(spokenFor[list], table)
			}
			if still := p.unmoved(t, owner, at, toldBy[table]); len(still) > 0 {
				t.Errorf("%s: %s changed and the lists %v did not move:\n%s", step.name, table, still, lineDiff(before[table], now[table]))
			}
		}
		for _, tables := range spokenFor {
			if len(tables) == 1 {
				alone[tables[0]] = true
			}
		}
	}
	for _, table := range slices.Sorted(maps.Keys(toldBy)) {
		if !alone[table] && !together[table] {
			t.Errorf("%s never moved alone, so nothing here says that its own changes are told", table)
		}
	}
}

// TestAMarkMovesItsPersonsListsAlone: what somebody has seen is theirs, so
// nobody else's page reads again for it.
func TestAMarkMovesItsPersonsListsAlone(t *testing.T) {
	t.Parallel()
	p := newPassHarness(t, newUpstreamFakes(t), harnessOptions{})
	owner := p.ownerSession(t, time.Now())
	bob := access.User{CreatedAt: p.clock.now(), UpdatedAt: p.clock.now(), Username: "bob@example.com", Enabled: true, Rights: reading}
	p.savePeople(t, func(tx account.Tx) error { return tx.CreateUser(t.Context(), &bob) })
	anna := p.ownerUser
	p.ownerUser = &bob
	bobs := p.ownerSession(t, time.Now())
	p.ownerUser = anna
	p.clock.advance(time.Hour) // what comes from here on is new to both
	f := libraryAfter()
	f.serve(t, p.up, p.clock.now())
	p.runExecuted(t, passes.KindFull)

	mine := []string{"start", "library", "activity"}
	annas, theirs := p.listsNow(t, owner, mine), p.listsNow(t, bobs, mine)
	if w := p.call(t, owner, http.MethodPost, "/api/me/last-seen/mark", fmt.Appendf(nil, `{"seq":%d}`, p.seqHead(t))); w.Code != http.StatusOK {
		t.Fatalf("the mark = %d %s", w.Code, w.Body)
	}
	if still := p.unmoved(t, owner, annas, mine); len(still) > 0 {
		t.Errorf("after her mark anna's %v did not move", still)
	}
	if now := p.listsNow(t, bobs, mine); !maps.Equal(now, theirs) {
		t.Errorf("after anna's mark bob's lists are at %v, want %v as before", now, theirs)
	}
}

// TestFullGetEnvelope: every full GET answers the store's head, the build and
// at which version the lists it shows are, which a write and a restart change.
func TestFullGetEnvelope(t *testing.T) {
	t.Parallel()
	p := newPassHarness(t, newUpstreamFakes(t), harnessOptions{feed: true})
	owner := p.ownerSession(t, time.Now())
	f := libraryAfter()
	f.serve(t, p.up, p.clock.now())
	p.runExecuted(t, passes.KindFull)
	for _, target := range []string{
		"/bootstrap", "/library", "/library/counts", "/entries/1", "/entries/1/grabs", "/health", "/health/arr:sonarr", "/activity", "/releases", "/feed",
		"/tags/all", "/arr-tags/all", "/feed/keys/all", "/settings/filters", "/overrides/all",
	} {
		w := p.call(t, owner, http.MethodGet, "/api"+target, nil)
		e := decodeAnswer[wire.Envelope](t, target, w, http.StatusOK)
		if uint64(e.Seq) != p.seqHead(t) || e.Seq == 0 || e.Wire != wire.Version || e.Build == "" {
			t.Errorf("GET %s envelope = %+v, want the head %d, wire %d and the build", target, e, p.seqHead(t), wire.Version)
		}
		if w.Header().Get("List-Version") == "" {
			t.Errorf("GET %s says no List-Version", target)
		}
	}
	before := p.listsNow(t, owner, []string{"settings"})
	p.saveSettings(t, &settings.Display{ShortcutsOff: true})
	if still := p.unmoved(t, owner, before, []string{"settings"}); len(still) > 0 {
		t.Error("a save of the settings did not move their list")
	}
	before = p.listsNow(t, owner, []string{"settings"})
	p.reopen(t, harnessOptions{feed: true})
	if still := p.unmoved(t, owner, before, []string{"settings"}); len(still) > 0 {
		t.Error("after a restart the list is at the version of before")
	}
}

// TestAReadThatChangesIsTold: whatever makes a read answer something else
// moves one of the lists that read shows, so a page that stays open shows it
// too, also where only the clock or a request of the feed changed it.
func TestAReadThatChangesIsTold(t *testing.T) {
	t.Parallel()
	at := func(target string) func(*testing.T, *passHarness) string {
		return func(*testing.T, *passHarness) string { return target }
	}
	for name, tc := range map[string]struct {
		do     func(t *testing.T, p *passHarness)
		target func(t *testing.T, p *passHarness) string
		row    string
	}{
		"a Prowlarr key saved elsewhere": {
			row: "health.component.get", target: at("/api/health/credentials"),
			do: func(t *testing.T, p *passHarness) {
				var ix settings.Indexer
				p.read(t, func(r *store.ReadTx) (err error) { ix, err = p.c.schema.settings.Indexer(r); return err })
				_, path, _ := settings.SecretField(settings.SecretABPasskey)
				edit := settings.SecretEdit{Set: map[string]masked.Secret{path: masked.NewSecret("made-up-passkey")}}
				if _, err := p.c.SaveSettings(t.Context(), p.settingsSave(t, &ix, edit)); err != nil {
					t.Fatal(err)
				}
			},
		},
		"the entry of a finding is ignored": {
			row: "findings.get", target: toldFinding,
			do: func(t *testing.T, p *passHarness) {
				for _, id := range []int{1, 2, 3, 4, 1001} {
					if _, err := p.c.SetIgnored(t.Context(), id, true); err != nil {
						t.Fatal(err)
					}
				}
			},
		},
		"the first use of a feed key": {
			row: "feed_keys.all", target: at("/api/feed/keys/all"),
			do: func(t *testing.T, p *passHarness) {
				p.rssRead(t, "test-key")
				p.c.feedRound(t.Context())
			},
		},
		"a feed request with no known key": {
			row: "health.component.get", target: at("/api/health/credentials"),
			do: func(t *testing.T, p *passHarness) {
				p.feedRead(t, "ssf_unknown")
				p.c.feedRound(t.Context())
			},
		},
		"a check that misses its deadline": {
			row: "health.get", target: at("/api/health"),
			do: func(t *testing.T, p *passHarness) {
				p.clock.advance(100 * time.Hour)
				p.c.feedRound(t.Context())
			},
		},
		"another time of the next check": {
			row: "bootstrap.get", target: at("/api/bootstrap"),
			do: func(t *testing.T, p *passHarness) { p.saveSettings(t, &settings.Checks{QuickIntervalMinutes: 90}) },
		},
	} {
		t.Run(name, func(t *testing.T) {
			keys := harnessKeys
			keys.feedKey = "test-key"
			p := newPassHarness(t, newUpstreamFakes(t), harnessOptions{feed: true, keys: &keys})
			owner := p.ownerSession(t, time.Now())
			for _, f := range []libraryFixture{libraryBefore(), libraryAfter()} {
				p.clock.advance(time.Hour)
				f.serve(t, p.up, p.clock.now())
				p.runExecuted(t, passes.KindFull)
			}
			p.c.feedRound(t.Context())
			target := tc.target(t, p)
			read := func() string {
				w := p.call(t, owner, http.MethodGet, target, nil)
				var data map[string]any
				if err := json.Unmarshal(w.Body.Bytes(), &data); err != nil || w.Code != http.StatusOK {
					t.Fatalf("GET %s = %d %s", target, w.Code, w.Body)
				}
				delete(data, "seq")
				delete(data, "lists")
				return fmt.Sprint(data)
			}
			lists := listsShownBy(t, tc.row)
			before, were := read(), p.listsNow(t, owner, lists)
			tc.do(t, p)
			if read() == before {
				t.Fatalf("%s answers what it did before, so nothing here is tested: %s", target, before)
			}
			if len(p.unmoved(t, owner, were, lists)) == len(lists) {
				t.Errorf("%s answers something else and none of its lists %v moved", target, lists)
			}
		})
	}
}

// toldFinding is the read of a finding that is told and still open.
func toldFinding(t *testing.T, p *passHarness) string {
	t.Helper()
	var id string
	p.read(t, func(r *store.ReadTx) (err error) {
		id, err = store.Value[string](r, "select finding from alerts where not forfeited and resolved_at = 0 order by finding limit 1")
		return err
	})
	return "/api/findings/" + id
}

// TestASaveIsToldOnceItIsInForce: the time of the next check is new in memory
// only after the save's write, so an open page hears of the settings once more
// then.
func TestASaveIsToldOnceItIsInForce(t *testing.T) {
	t.Parallel()
	p := newPassHarness(t, newUpstreamFakes(t), harnessOptions{})
	owner := p.ownerSession(t, time.Now())
	lists := []string{store.TopicSettings, "start"}
	first := p.listsNow(t, owner, lists)
	p.c.fetch.applying.Lock() // holds the save back between its write and its force
	done := make(chan struct{})
	go func() {
		defer close(done)
		p.saveSettings(t, &settings.Checks{QuickIntervalMinutes: 90})
	}()
	if still := p.unmoved(t, owner, first, lists); len(still) > 0 {
		t.Errorf("the lists %v did not move with the write", still)
	}
	written := p.listsNow(t, owner, lists)
	p.c.fetch.applying.Unlock()
	<-done
	if still := p.unmoved(t, owner, written, lists); len(still) > 0 {
		t.Errorf("the lists %v did not move once the save was in force", still)
	}
}

// TestANewPersonHasSeenItAll: whoever gets an account on a store with a history
// is told of nothing in it as new.
func TestANewPersonHasSeenItAll(t *testing.T) {
	t.Parallel()
	p := newPassHarness(t, newUpstreamFakes(t), harnessOptions{})
	for _, f := range []libraryFixture{libraryBefore(), libraryAfter()} {
		p.clock.advance(time.Hour)
		f.serve(t, p.up, p.clock.now())
		p.runExecuted(t, passes.KindFull)
	}
	p.clock.advance(time.Hour)
	session := p.ownerSession(t, time.Now())
	var got wire.Bootstrap
	p.readAPI(t, session, "/api/bootstrap", &got)
	if head := p.seqHead(t); uint64(got.LastSeen.Seq) != head {
		t.Errorf("a new person's mark = %+v, want the store's head %d", got.LastSeen, head)
	}
}
