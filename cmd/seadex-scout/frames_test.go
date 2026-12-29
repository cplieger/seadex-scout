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

	"github.com/cplieger/animap/mapread"
	"github.com/cplieger/go/masked"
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

// toldBy is each table some page shows and the kinds a changed frame must
// name when one of its rows moves, since the pages that read it follow them
// (internal/server's reads, web/src/data's kinds).
var toldBy = map[string][]wire.ChangeKind{
	"copies":           {wire.KindCopy, wire.KindDismissal}, // whether a dismissal stands is read from its copy
	"copy_items":       {wire.KindCopy},
	"feed_offers":      {wire.KindCopy}, // a copy shows what the feed offers for it
	"dismissals":       {wire.KindDismissal},
	"catalogue":        {wire.KindEntry},
	"map_entries":      {wire.KindEntry},
	"map_anidb":        {wire.KindEntry},
	"library_items":    {wire.KindEntry},
	"catalogue_fetch":  {wire.KindUpstream},
	"map_release":      {wire.KindUpstream},
	"libraries":        {wire.KindArrTags, wire.KindUpstream},
	"feed_items":       {wire.KindFeed},
	"feed_owners":      {wire.KindFeed},
	"grab_attempts":    {wire.KindGrabs},
	"grab_batches":     {wire.KindGrabBatch},
	"runs":             {wire.KindRuns},
	"seen":             {wire.KindLastSeen},
	"settings":         {wire.KindSettings},
	"settings_secrets": {wire.KindSettings},
	"overrides":        {wire.KindOverrides},
	"feed_keys":        {wire.KindFeedKeys},
	healthRead:         {wire.KindHealth},
	grabsRead:          {wire.KindGrabs},
}

// together are the tables whose rows never move without those of another of
// their kind: a part's secrets with the part, a copy's items with the copy, an
// attempt with the grabs as read.
var together = map[string]bool{"settings_secrets": true, "copy_items": true, "grab_attempts": true}

// What the pages show of health is each component's state and of the grabs
// what the arrs said last, so these stand for the health table, whose other
// facts move with every pass, and for what is in memory alone.
const (
	healthRead = "health, as read"
	grabsRead  = "grabs, as read"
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
	"alerts":        "told as metrics",
	"gate_disables": "a gate's state is read from memory, and gate_state tells of it",
}

// shown is every table's rows and the two reads as text, by name.
func (p *passHarness) shown(t *testing.T) map[string]string {
	t.Helper()
	var tables []string
	var health strings.Builder
	p.read(t, func(r *store.ReadTx) (err error) {
		if tables, err = store.All(r, store.Column[string], "select name from sqlite_schema where type = 'table' and name not like 'sqlite%'"); err != nil {
			return err
		}
		conds, err := p.c.schema.health.Conditions(r, p.clock.now())
		for i := range conds {
			c := &conds[i]
			fmt.Fprintf(&health, "%s %+v since %v, %s %d\n", c.ID, c.Verdict, c.Since, c.Failure.Code, c.Failure.Status)
		}
		return err
	})
	out := map[string]string{healthRead: health.String()}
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

// framesOf is every changed frame of the open store that s carries from
// before up to the revision now, and those of a kind in memory.
func (p *passHarness) framesOf(t *testing.T, s *harnessStream, before, step uint64) []wire.Changed {
	t.Helper()
	now := p.rev(t)
	// A save's frame is sent by a goroutine of the store's, one of a kind in
	// memory at once; the mark is behind all of these, and carries no rev of
	// the store's.
	p.c.live.OnSaved(store.Change{Epoch: "mark", Topics: []string{"mark"}, Rev: step})
	var out []wire.Changed
	for marked, seen := false, before; !marked || seen < now; {
		f, _ := s.nextChanged(t, 10*time.Second)
		switch {
		case f.StoreEpoch == "mark":
			marked = marked || uint64(f.Rev) == step
		case f.StoreEpoch != p.c.db.db.Epoch():
		case f.Rev == 0 || uint64(f.Rev) > before:
			out, seen = append(out, f), max(seen, uint64(f.Rev))
		}
	}
	return out
}

// TestFramesNameEveryChange drives the daemon through what changes its
// store and checks, step by step, that every row a page shows and that moved
// is named by a changed frame: a page reads nothing but its own GET, so what
// no frame names stays stale on it.
func TestFramesNameEveryChange(t *testing.T) {
	up := newUpstreamFakes(t)
	p := newPassHarness(t, up, harnessOptions{feed: true})
	owner := p.ownerSession(t, time.Now())
	waitFor(t, "the owner's first mark", func() bool {
		return strings.Contains(p.rows(t, "seen"), "\n") && len(p.rows(t, "seen")) > len("seen:\n\n")
	})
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
		{name: "Show again", do: func() { call(http.MethodDelete, dismissalPath(dismissed), "", http.StatusNoContent) }},
		{name: "Mark all seen", do: func() {
			call(http.MethodPut, "/api/me/last-seen", fmt.Sprintf(`{"seq":%d}`, p.seqHead(t)), http.StatusOK)
		}},
		{name: "an ignored entry", do: func() { call(http.MethodPut, "/api/settings/filters/ignore/3", "", http.StatusOK) }},
		{name: "an entry no longer ignored", do: func() { call(http.MethodDelete, "/api/settings/filters/ignore/3", "", http.StatusOK) }},
		{name: "a Filters save", do: func() { p.saveSettings(t, &settings.Filters{RequireDualAudio: true}) }},
		{name: "a new Sonarr key", do: func() {
			var conn settings.Connections
			p.read(t, func(r *store.ReadTx) (err error) { conn, err = p.c.schema.settings.Connections(r); return err })
			_, path, _ := settings.SecretField(settings.SecretSonarrAPIKey)
			edit := settings.SecretEdit{Set: map[string]masked.Secret{path: masked.NewSecret("another-key")}}
			if _, err := p.c.saveSettings(t.Context(), &conn, edit, p.settingsMeta(t, settings.PartConnections).Version, &saveBy{actor: p.ownerActor(t)}); err != nil {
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
			call(http.MethodPatch, feedKeyPath(uint64(key.ID)), string(nameBody("Anime")), http.StatusOK)
		}},
		{name: "a revoked feed key", do: func() { call(http.MethodDelete, feedKeyPath(uint64(key.ID)), "", http.StatusOK) }},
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

	s := p.openStream(t, owner)
	// alone is each table that once was the only one to move of those a kind
	// speaks for: only then does the frame's kind prove that table's own.
	alone := map[string]bool{}
	before, rev := p.shown(t), p.rev(t)
	for table := range before {
		if _, told := toldBy[table]; told == (untold[table] != "") {
			t.Errorf("the table %s must stand in exactly one of toldBy and untold", table)
		}
	}
	for i, step := range steps {
		p.clock.advance(cmp.Or(step.wait, time.Hour))
		// The time alone may turn a component or a grab, which is no change of
		// the store.
		before = p.shown(t)
		step.do()
		now := p.shown(t)
		named := map[wire.ChangeKind]bool{}
		for _, f := range p.framesOf(t, s, rev, uint64(i)+1) {
			for _, k := range f.Kinds {
				named[k] = true
			}
		}
		spokenFor := map[wire.ChangeKind][]string{}
		for _, table := range slices.Sorted(maps.Keys(now)) {
			if now[table] == before[table] {
				continue
			}
			for _, k := range toldBy[table] {
				spokenFor[k] = append(spokenFor[k], table)
				if !named[k] {
					t.Errorf("%s: %s changed and no frame names %s (named %v):\n%s", step.name, table, k, slices.Sorted(maps.Keys(named)), lineDiff(before[table], now[table]))
				}
			}
		}
		for _, tables := range spokenFor {
			if len(tables) == 1 {
				alone[tables[0]] = true
			}
		}
		rev = p.rev(t)
	}
	for _, table := range slices.Sorted(maps.Keys(toldBy)) {
		if !alone[table] && !together[table] {
			t.Errorf("%s never moved alone, so nothing here says that its own changes are told", table)
		}
	}
}

// wantPosition fails t unless e is at the open store's epoch and its head.
func (p *passHarness) wantPosition(t *testing.T, target string, e *wire.Envelope) {
	t.Helper()
	if want := p.rev(t); e.StoreEpoch != p.c.db.db.Epoch() || uint64(e.Rev) != want {
		t.Errorf("GET %s is at %s, rev %d; want the open store's %s, rev %d", target, e.StoreEpoch, e.Rev, p.c.db.db.Epoch(), want)
	}
}

// nextOfStore is the next changed frame of the open store: the accounts' file
// sends its own, of another epoch.
func (p *passHarness) nextOfStore(t *testing.T, s *harnessStream) wire.Changed {
	t.Helper()
	for {
		if f, _ := s.nextChanged(t, 10*time.Second); f.StoreEpoch != "accounts" {
			return f
		}
	}
}

// TestFullGetPosition: every full GET answers the open store's epoch and the
// revision it was read at, so a client reads again after a frame past its
// own revision and need not after one at it, and a restart gives another
// epoch, whose revisions do not compare with the old one's.
func TestFullGetPosition(t *testing.T) {
	p := newPassHarness(t, newUpstreamFakes(t), harnessOptions{feed: true})
	owner := p.ownerSession(t, time.Now())
	f := libraryAfter()
	f.serve(t, p.up, p.clock.now())
	p.runExecuted(t, passes.KindFull)
	k := view.Key{Arr: "sonarr", AniListID: 1}
	judged := p.copies(t)[k]
	release := judged.ReleaseKey()

	targets := []string{
		"/bootstrap", "/library", "/library/counts", "/entries/1", "/entries/1/grabs", "/health", "/health/arr:sonarr", "/activity", "/releases", "/feed",
		"/tags", "/arr-tags", "/feed/keys", "/settings/filters", "/overrides",
	}
	everyGet := func(t *testing.T) {
		t.Helper()
		for _, target := range targets {
			var e wire.Envelope
			p.readAPI(t, owner, "/api"+target, &e)
			if p.wantPosition(t, target, &e); e.Seq == 0 || e.Wire != wire.Version || e.Build == "" {
				t.Errorf("GET %s envelope = %+v, want a seq, wire %d and the build", target, e, wire.Version)
			}
		}
	}
	t.Run("every full GET answers the store's head", everyGet)

	// library is the library with the dismissed copies, and whether k is one.
	library := func(t *testing.T) (lib wire.Library, dismissed bool) {
		t.Helper()
		p.readAPI(t, owner, "/api/library?dismissed=1&limit=200", &lib)
		id := fmt.Sprintf("%d:%s", k.AniListID, k.Arr)
		return lib, slices.ContainsFunc(lib.Items, func(c wire.LibraryCopy) bool { return c.ID == id && c.Dismissal != nil })
	}
	t.Run("a write between two reads is past the first and in the second", func(t *testing.T) {
		s := p.openStream(t, owner)
		first, dismissed := library(t)
		if dismissed {
			t.Fatal("the copy is dismissed before the test did it")
		}
		decodeAnswer[wire.Dismissal](t, "dismiss", p.dismiss(t, owner, k, release), http.StatusOK)
		frame := p.nextOfStore(t, s)
		second, dismissed := library(t)
		if frame.StoreEpoch != first.StoreEpoch || frame.Rev <= first.Rev || !slices.Contains(frame.Kinds, wire.KindDismissal) {
			t.Errorf("the frame = %+v, want a dismissal past the first read's rev %d", frame, first.Rev)
		}
		if second.StoreEpoch != frame.StoreEpoch || second.Rev != frame.Rev || !dismissed {
			t.Errorf("the second read is at rev %d (dismissed %t), want the frame's %d with the dismissal in it", second.Rev, dismissed, frame.Rev)
		}
	})

	t.Run("a read beside writes shows the revision it names", func(t *testing.T) {
		// at[rev] is whether k is dismissed from rev on, the writes' own record.
		at := map[uint64]bool{p.rev(t): true}
		writes := make(chan map[uint64]bool, 1)
		go func() {
			for i := range 40 {
				dismiss := i%2 == 1
				err := p.c.db.db.Write(t.Context(), opHarness, func(tx *store.Tx) error {
					if dismiss {
						return p.c.schema.triage.Dismiss(tx, k, release, p.clock.now())
					}
					_, err := p.c.schema.triage.ShowAgain(tx, k, p.clock.now())
					return err
				})
				var rev uint64
				if err == nil {
					err = p.c.db.db.View(t.Context(), func(r *store.ReadTx) (err error) { rev, err = r.Rev(); return err })
				}
				if err != nil {
					t.Errorf("write %d: %v", i, err)
					break
				}
				at[rev] = dismiss
			}
			writes <- at
		}()
		type answer struct {
			rev       uint64
			dismissed bool
		}
		var answers []answer
		for done := false; !done; {
			lib, dismissed := library(t)
			answers = append(answers, answer{uint64(lib.Rev), dismissed})
			select {
			case at = <-writes:
				done = true
			default:
			}
		}
		for _, a := range answers {
			if want, known := at[a.rev]; !known || a.dismissed != want {
				t.Errorf("an answer at rev %d reads dismissed %t, want %t (a revision of the writes: %t)", a.rev, a.dismissed, want, known)
			}
		}
	})

	t.Run("a restart gives another epoch", func(t *testing.T) {
		old, _ := library(t)
		p.reopen(t, harnessOptions{feed: true})
		owner = p.ownerSession(t, time.Now())
		everyGet(t)
		if now, _ := library(t); now.StoreEpoch == old.StoreEpoch {
			t.Errorf("the epoch after the restart is still %s", now.StoreEpoch)
		}
		s := p.openStream(t, owner)
		p.saveSettings(t, &settings.Display{ShortcutsOff: true})
		if frame := p.nextOfStore(t, s); frame.StoreEpoch == old.StoreEpoch || frame.StoreEpoch != p.c.db.db.Epoch() {
			t.Errorf("a frame after the restart is of epoch %s, want the new one's", frame.StoreEpoch)
		}
	})
}
