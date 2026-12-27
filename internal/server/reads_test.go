package server

import (
	"encoding/hex"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"testing"
	"time"

	"github.com/cplieger/seadex-scout/internal/arrtext"
	"github.com/cplieger/seadex-scout/internal/arrwalk"
	"github.com/cplieger/seadex-scout/internal/grablog"
	"github.com/cplieger/seadex-scout/internal/library"
	"github.com/cplieger/seadex-scout/internal/mapping"
	"github.com/cplieger/seadex-scout/internal/overrides"
	"github.com/cplieger/seadex-scout/internal/passes"
	"github.com/cplieger/seadex-scout/internal/seadex"
	"github.com/cplieger/seadex-scout/internal/settings"
	"github.com/cplieger/seadex-scout/internal/store"
	"github.com/cplieger/seadex-scout/internal/view"
	"github.com/cplieger/seadex-scout/internal/wire"
)

const (
	frieren    = 154587
	hiddenALID = 2
	// grabCount is one in-progress grab and 21 newer ended ones, so the
	// copy's current record is older than its newest 20.
	grabCount = 22
)

var frierenKey = view.Key{Arr: "sonarr", AniListID: frieren}

// seedLibrary writes a judged Sonarr copy of Frieren holding a finding, its
// series, its dismissal and its grab records, a hidden Radarr copy,
// Frieren's SeaDex, animap and override records, and a feed pass offering
// its best release. Upstream strings carry a
// bidi override or a control character, and two links fail the display
// rule, so the projections' sanitizing is visible.
func seedLibrary(t *testing.T, f *readsFixture) {
	t.Helper()
	newFeedPublisher(f).publish(t, readsT0, []seadex.Entry{
		release(frieren, "Nyaa", "https://nyaa.si/view/11", "[Best] Frieren\u202e - 01 (1080p).mkv", true),
	})
	f.write(t, func(tx *store.Tx) error {
		if err := f.rd.Inputs.ReplaceLibrary(tx, "sonarr", []library.Item{{
			Arr: "sonarr", ArrID: 501, Title: "Frieren\u202e", AltTitles: []string{"Sousou no Frieren\u0007"},
			ArrURL: "https://user:pass@sonarr.example/series/frieren", Groups: []string{"SubsPlease"},
			TvdbID: 424536, Year: 2023, HasFile: true,
		}}); err != nil {
			return err
		}
		if err := f.rd.Inputs.ReplaceCatalogue(tx, []seadex.Entry{
			{AniListID: frieren, Notes: "Best: the BD remux.\x1b[31m\nAlt: the web release.", TheoreticalBest: "BD remux"},
			{AniListID: 7, Notes: "only on SeaDex"},
		}, 1, readsT0); err != nil {
			return err
		}
		if err := f.rd.Inputs.ReplaceMappingCache(tx, &mapping.Cache{Records: []mapping.Record{
			{AniListID: frieren, TvdbID: 424536, SeasonTvdb: 1, AniDBID: 17617},
		}}); err != nil {
			return err
		}
		if _, err := f.rd.Overrides.Apply(tx, &overrides.Save{
			AniListID: frieren, Now: readsT0, Body: fmt.Appendf(nil, `{"anilist_id":%d,"tvdb_id":424536,"season_tvdb":2}`, frieren),
		}); err != nil {
			return err
		}
		if _, err := f.rd.View.Put(tx, frierenKey, frierenCopy(), view.PutOptions{Now: readsT0}); err != nil {
			return err
		}
		hidden := &view.Copy{Shape: view.ShapeHidden, Title: "A special", Item: 77, HiddenReason: "specials_off"}
		if _, err := f.rd.View.Put(tx, view.Key{Arr: "radarr", AniListID: hiddenALID}, hidden, view.PutOptions{Now: readsT0}); err != nil {
			return err
		}
		return f.rd.Triage.Dismiss(tx, frierenKey, "rk-best", readsT0)
	})
	f.write(t, func(tx *store.Tx) error {
		for i := range grabCount {
			at := readsT0.Add(time.Duration(i) * time.Hour)
			name, title := fmt.Sprintf("grab-%02d", i), fmt.Sprintf("grab-%02d", i)
			if i == 0 {
				title += "\u202e"
			}
			if _, err := f.rd.Grabs.Apply(tx, grablog.HistoryGrab{
				Date: at, TickStart: at, Arr: "sonarr", Copy: frierenKey, ItemID: 501, Episode: 1,
				GUID: "guid-" + name, DownloadID: "dl-" + name, Title: title, Release: "rk-best",
			}); err != nil {
				return err
			}
			if i == 0 {
				continue
			}
			if _, err := f.rd.Grabs.Apply(tx, grablog.HistoryEnd{
				Date: at.Add(time.Minute), Arr: "sonarr", DownloadID: "dl-" + name, End: grablog.EndImported, Episode: 1,
			}); err != nil {
				return err
			}
		}
		_, err := f.rd.Grabs.Apply(tx, grablog.Listed{
			Arr: "sonarr", DownloadID: "dl-grab-00", Tracked: "downloading", Size: 100, SizeLeft: 58,
		})
		return err
	})
}

func frierenCopy() *view.Copy {
	return &view.Copy{
		Shape: view.ShapeJudged, Title: "Frieren\u202e", Item: 501, Year: 2023,
		Judged: view.Judged{
			Verdict: "have_alt", Action: "better_release", ReleaseKey: "rk-best", MatchedBy: "mapping",
			Numbering: "same", Monitored: true,
			Scope: view.Scope{Kind: "season", Season: 1},
			Holds: view.Holds{Groups: []string{"SubsPlease"}, Bytes: 1 << 30, BytesKnown: true, Episodes: 28, EpisodesKnown: true},
			Offers: []view.Offer{
				{Pos: 1, Group: "Alt\u0007", Tracker: "Nyaa", URL: "https://nyaa.si/view/2"},
				{Pos: 0, Group: "Best", Tracker: "Nyaa", URL: "javascript:alert(1)", Best: true},
			},
			Releases: []view.FeedRelease{{Release: "rk-best", Item: "nyaa:11"}},
		},
	}
}

func TestBootstrapRead(t *testing.T) {
	f := newReadsFixture(t)
	finished := readsT0.Add(30 * time.Minute)
	f.write(t, func(tx *store.Tx) error {
		sec := &settings.Security{PublicURL: "HTTPS://Scout.Example:443/"}
		if _, err := f.rd.Settings.Apply(tx, sec, 0, readsT0); err != nil {
			return err
		}
		if _, err := f.rd.Settings.Apply(tx, &settings.Display{Columns: []string{"verdict"}}, 0, readsT0); err != nil {
			return err
		}
		rec := passes.Record{Queued: readsT0, Started: readsT0, Kind: passes.KindFull, Trigger: passes.SourceTimer, Phase: passes.PhaseStarted, ID: 1}
		if err := f.rd.Runs.Begin(tx, &rec); err != nil {
			return err
		}
		rec.Finish = passes.Finish{At: finished, Result: passes.ResultOK}
		_, err := f.rd.Runs.Finish(tx, &rec)
		return err
	})
	f.write(t, func(tx *store.Tx) error {
		if _, err := f.rd.Triage.MarkSeen(tx, ownerKey(), 1, readsT0.Add(time.Hour)); err != nil {
			return err
		}
		_, err := f.rd.Triage.MarkSeen(tx, "someone else", 3, readsT0.Add(2*time.Hour))
		return err
	})
	f.rd.Deadline = func(l *passes.Latest) time.Time { return l.Finished.Add(2 * time.Hour) }

	var got wire.Bootstrap
	w := f.get(t, "/api/v1/bootstrap", &got)
	if w.Code != http.StatusOK {
		t.Fatalf("GET /api/v1/bootstrap = %d %s", w.Code, w.Body)
	}
	t.Run("it links the OpenAPI document", func(t *testing.T) {
		if l := w.Header().Values("Link"); !slices.Equal(l, []string{serviceDescLink}) {
			t.Errorf("Link = %q, want only %q", l, serviceDescLink)
		}
	})
	t.Run("the owner's own mark", func(t *testing.T) {
		if got.LastSeen.Seq != 1 || got.LastSeen.At == nil || !got.LastSeen.At.Equal(readsT0.Add(time.Hour)) {
			t.Errorf("last_seen = %d at %v, want 1 at %v", got.LastSeen.Seq, got.LastSeen.At, readsT0.Add(time.Hour))
		}
	})
	t.Run("the deadline over the stored runs_latest", func(t *testing.T) {
		if want := finished.Add(2 * time.Hour); got.DeadlineAt == nil || !got.DeadlineAt.Equal(want) {
			t.Errorf("deadline_at = %v, want %v", got.DeadlineAt, want)
		}
	})
	t.Run("the public URL's origin and the display part", func(t *testing.T) {
		if got.PublicOrigin != "https://scout.example" {
			t.Errorf("public_origin = %q, want https://scout.example", got.PublicOrigin)
		}
		if !slices.Equal(got.Display.Columns, []string{"verdict"}) {
			t.Errorf("display = %+v, want the saved columns [verdict]", got.Display)
		}
	})
	t.Run("the envelope is the read's position", func(t *testing.T) {
		var rev, seq uint64
		err := f.rd.Store.View(t.Context(), func(r *store.ReadTx) error {
			var err error
			if rev, err = r.Rev(); err != nil {
				return err
			}
			seq, err = f.rd.Store.SeqHead(r)
			return err
		})
		if err != nil {
			t.Fatal(err)
		}
		epoch := f.rd.Store.Epoch()
		want := wire.Envelope{StoreEpoch: hex.EncodeToString(epoch[:]), Rev: wire.StoreSeq(rev), Seq: wire.StoreSeq(seq), Wire: wire.Version, Build: "v3.0.0-test"}
		if got.Envelope != want {
			t.Errorf("envelope = %+v, want %+v", got.Envelope, want)
		}
	})
	t.Run("no deadline source leaves deadline_at out", func(t *testing.T) {
		f.rd.Deadline = nil
		var bare wire.Bootstrap
		f.get(t, "/api/v1/bootstrap", &bare)
		if bare.DeadlineAt != nil {
			t.Errorf("deadline_at = %v, want absent", bare.DeadlineAt)
		}
	})
}

func TestLibraryRead(t *testing.T) {
	f := newReadsFixture(t)
	seedLibrary(t, f)
	page := func(query string) []wire.LibraryCopy {
		var got wire.Library
		if w := f.get(t, "/api/v1/library"+query, &got); w.Code != http.StatusOK {
			t.Fatalf("GET /api/v1/library%s = %d %s", query, w.Code, w.Body)
		}
		if len(got.Items) != 1 {
			t.Fatalf("GET /api/v1/library%s: %d copies, want 1", query, len(got.Items))
		}
		return got.Items
	}
	row := page("")[0]
	judged, hidden := row.Copy, page("?hidden=1")[0].Copy

	t.Run("a judged copy carries its judgement, its offers and its item's titles", func(t *testing.T) {
		if judged.ID != "154587:sonarr" || judged.Verdict != wire.VerdictHaveAlt || judged.Action != wire.ActionBetterRelease {
			t.Errorf("copy = %s %s %s", judged.ID, judged.Verdict, judged.Action)
		}
		if judged.ReleaseKey != "rk-best" || !judged.Monitored || judged.Scope.Kind != wire.ScopeSeason || judged.Scope.Season != 1 {
			t.Errorf("release_key %q monitored %v scope %+v", judged.ReleaseKey, judged.Monitored, judged.Scope)
		}
		if judged.Offers != (wire.CopyOffers{}) {
			t.Errorf("offers = %+v, want neither grab nor search", judged.Offers)
		}
		if judged.Title != "Frieren " || !slices.Equal(judged.AltTitles, []string{"Sousou no Frieren "}) {
			t.Errorf("title %q alt_titles %q, want the arr's text with its bidi and control runes cut", judged.Title, judged.AltTitles)
		}
	})
	t.Run("unknown sizes are absent", func(t *testing.T) {
		h := judged.Holds
		if h.Bytes == nil || *h.Bytes != 1<<30 || h.Episodes == nil || *h.Episodes != 28 || h.Specials != nil {
			t.Errorf("holds = %+v", h)
		}
	})
	t.Run("SeaDex's releases in SeaDex's order, a link that fails the display rule left out", func(t *testing.T) {
		want := []wire.SeaDexRelease{
			{Group: "Best", Tracker: "Nyaa", Best: true},
			{Group: "Alt ", Tracker: "Nyaa", URL: "https://nyaa.si/view/2"},
		}
		if !slices.Equal(judged.SeaDex, want) {
			t.Errorf("seadex = %+v, want %+v", judged.SeaDex, want)
		}
		wantRel := []wire.CopyRelease{{ReleaseKey: "rk-best", Title: "[Best] Frieren  - 01 (1080p)", Category: 5070}}
		if !slices.Equal(judged.Releases, wantRel) {
			t.Errorf("releases = %+v, want %+v", judged.Releases, wantRel)
		}
	})
	t.Run("the current grab record is the one in progress", func(t *testing.T) {
		g := judged.Grab
		if g == nil {
			t.Fatal("no grab record")
		}
		if g.Title != "grab-00 " || g.State != wire.GrabState(grablog.Downloading) || !g.InProgress {
			t.Errorf("grab = %q %s in_progress %v, want grab-00 downloading in progress", g.Title, g.State, g.InProgress)
		}
		if g.Progress == nil || *g.Progress != 42 || g.EpisodeCount != 1 || g.ImportedCount != 0 {
			t.Errorf("progress %v, %d of %d imported", g.Progress, g.ImportedCount, g.EpisodeCount)
		}
	})
	t.Run("a hidden copy carries its reason and no judgement", func(t *testing.T) {
		if hidden.HiddenReason != wire.HiddenSpecialsOff || hidden.Verdict != "" || hidden.Action != "" || hidden.Grab != nil {
			t.Errorf("hidden copy = %+v", hidden)
		}
		if hidden.SeaDex == nil || hidden.Releases == nil || hidden.AltTitles == nil {
			t.Errorf("hidden copy lists null where the wire lists []")
		}
	})
	t.Run("a dismissed copy carries its dismissal", func(t *testing.T) {
		want := wire.CopyDismissal{At: readsT0, ReleaseKey: "rk-best", Action: wire.ActionBetterRelease, HeldGroups: []string{"SubsPlease"}}
		d := row.Dismissal
		if d == nil || !d.At.Equal(want.At) || d.ReleaseKey != want.ReleaseKey || d.Action != want.Action || !slices.Equal(d.HeldGroups, want.HeldGroups) {
			t.Errorf("dismissal = %+v, want %+v", d, want)
		}
	})
}

func TestEntryRead(t *testing.T) {
	f := newReadsFixture(t)
	seedLibrary(t, f)

	t.Run("an id the store holds nothing for is not_found", func(t *testing.T) {
		w := f.get(t, "/api/v1/entries/99", nil)
		if w.Code != http.StatusNotFound {
			t.Fatalf("GET /api/v1/entries/99 = %d %s", w.Code, w.Body)
		}
		if env := decodeEnvelope(t, w.Body); env.Code != wire.CodeNotFound {
			t.Errorf("code = %s, want not_found", env.Code)
		}
	})
	t.Run("an id only SeaDex lists is an entry with no copies", func(t *testing.T) {
		var e wire.Entry
		if w := f.get(t, "/api/v1/entries/7", &e); w.Code != http.StatusOK {
			t.Fatalf("GET /api/v1/entries/7 = %d %s", w.Code, w.Body)
		}
		if e.SeaDex == nil || e.SeaDex.Notes != "only on SeaDex" || len(e.Copies) != 0 || e.Copies == nil {
			t.Errorf("entry 7 = %+v", e)
		}
	})

	var e wire.Entry
	if w := f.get(t, "/api/v1/entries/154587", &e); w.Code != http.StatusOK {
		t.Fatalf("GET /api/v1/entries/154587 = %d %s", w.Code, w.Body)
	}
	t.Run("its copies, dismissals and arr items", func(t *testing.T) {
		if len(e.Copies) != 1 || e.Copies[0].ID != "154587:sonarr" || len(e.Dismissals) != 1 {
			t.Fatalf("copies %d dismissals %d", len(e.Copies), len(e.Dismissals))
		}
		want := wire.ArrItem{
			Arr: wire.ArrSonarr, ID: 501, Title: "Frieren ", AltTitles: []string{"Sousou no Frieren "},
			Groups: []string{"SubsPlease"}, TvdbID: 424536, Year: 2023, HasFile: true,
		}
		if len(e.Items) != 1 || fmt.Sprint(e.Items[0]) != fmt.Sprint(want) {
			t.Errorf("items = %+v, want %+v (a link carrying user info is left out)", e.Items, want)
		}
	})
	t.Run("SeaDex's own record, sanitized, with its page", func(t *testing.T) {
		want := wire.SeaDexRecord{
			Notes: "Best: the BD remux. [31m\nAlt: the web release.", TheoreticalBest: "BD remux",
			URL: "https://seadex.moe/154587/",
		}
		if e.SeaDex == nil || *e.SeaDex != want {
			t.Errorf("seadex = %+v, want %+v", e.SeaDex, want)
		}
	})
	t.Run("the mapping and the override", func(t *testing.T) {
		if e.Mapping == nil || e.Mapping.TvdbID != 424536 || e.Mapping.SeasonTvdb != 1 || e.Mapping.AniDBID != 17617 {
			t.Errorf("mapping = %+v", e.Mapping)
		}
		if e.Override == nil || e.Override.Version != 1 || e.Override.Mapping.SeasonTvdb != 2 || !e.Override.SavedAt.Equal(readsT0) {
			t.Errorf("override = %+v", e.Override)
		}
	})
	t.Run("the newest 20 grab records, then the current one older than them", func(t *testing.T) {
		if len(e.Grabs) != 1 {
			t.Fatalf("grabs = %d copies, want 1", len(e.Grabs))
		}
		recs := e.Grabs[0].Records
		if len(recs) != entryGrabs+1 {
			t.Fatalf("records = %d, want %d", len(recs), entryGrabs+1)
		}
		if recs[0].Title != fmt.Sprintf("grab-%02d", grabCount-1) || recs[entryGrabs-1].Title != "grab-02" {
			t.Errorf("records run %q to %q, want grab-21 to grab-02", recs[0].Title, recs[entryGrabs-1].Title)
		}
		last := recs[entryGrabs]
		if last.Title != "grab-00 " || e.Copies[0].Grab == nil || last.ID != e.Copies[0].Grab.ID || !last.InProgress {
			t.Errorf("the 21st record = %q in_progress %v, want the copy's current grab-00", last.Title, last.InProgress)
		}
	})
}

// TestNoChangesRoute: every change kind is a signal whose view reads its own
// full GET again, so a position a full GET answered has no catch-up route.
func TestNoChangesRoute(t *testing.T) {
	f := newReadsFixture(t)
	var pos wire.Activity
	f.get(t, "/api/v1/activity", &pos)
	q := url.Values{"epoch": {pos.StoreEpoch}, "since": {strconv.FormatUint(uint64(pos.Rev), 10)}}
	if w := f.get(t, "/api/v1/changes?"+q.Encode(), nil); w.Code != http.StatusNotFound {
		t.Errorf("GET /api/v1/changes = %d %s, want 404", w.Code, w.Body)
	}
}

func TestFeedRead(t *testing.T) {
	f := newReadsFixture(t)
	f.write(t, func(tx *store.Tx) error {
		_, err := f.rd.Settings.Apply(tx, &settings.Indexer{NyaaTorznabURL: "http://prowlarr:9696/1/api"}, 0, readsT0)
		return err
	})
	var got wire.Feed
	f.get(t, "/api/v1/feed", &got)
	want := []wire.FeedScope{{Scope: "nyaa", Configured: true}, {Scope: "ab"}}
	if got.Generation != 0 || !slices.Equal(got.Scopes, want) {
		t.Errorf("feed = gen %d %+v, want gen 0 %+v (no snapshot serves before the indexer is set up)", got.Generation, got.Scopes, want)
	}
}

// TestProjectGrabArrText pins that the arr's own words on a grab record
// cross the wire through the one redactor: a passkey link cut to its host,
// the configured secret replaced, the failure built by wireFailure.
func TestProjectGrabArrText(t *testing.T) {
	const sentinel = "passkey-sentinel"
	red := arrtext.New(sentinel)
	rec := &grablog.Record{
		ID: 9, Arr: "sonarr", Source: grablog.SourceUI, Title: "a release", CreatedAt: readsT0,
		Answer: grablog.Answer{Code: "arr_status", Failure: arrwalk.ArrFailure{
			Code: arrwalk.FailureStatus, Status: 500, Detail: "boom at https://tracker.example/rss/" + sentinel + "/feed",
		}},
		Attempt:     grablog.Attempt{Rejections: []string{"key " + sentinel + " refused"}},
		StepMessage: []string{"see https://tracker.example/" + sentinel},
		EndMessage:  sentinel,
	}
	got := projectGrab(red, rec, nil)
	want := wire.ArrFailure{Code: wire.ArrStatus, Status: 500, Detail: "boom at https://tracker.example…"}
	if got.Failure == nil || *got.Failure != want {
		t.Errorf("failure = %+v, want %+v", got.Failure, want)
	}
	if !slices.Equal(got.Rejections, []string{"key [redacted] refused"}) ||
		!slices.Equal(got.StepMessage, []string{"see https://tracker.example…"}) || got.EndMessage != "[redacted]" {
		t.Errorf("rejections %q step_message %q end_message %q", got.Rejections, got.StepMessage, got.EndMessage)
	}
	if got.State != wire.GrabState(grablog.Unconfirmed) || !got.InProgress {
		t.Errorf("state = %s in_progress %v, want an answered, unconfirmed attempt in progress", got.State, got.InProgress)
	}
}

// reportValues are the query of each of r's links, by kind, in link order.
func reportValues(t *testing.T, r wire.CopyReport) ([]wire.ReportKind, map[wire.ReportKind]url.Values) {
	t.Helper()
	var kinds []wire.ReportKind
	values := map[wire.ReportKind]url.Values{}
	for _, l := range r.Links {
		u, err := url.Parse(l.URL)
		if err != nil {
			t.Fatalf("%s link %q: %v", l.Kind, l.URL, err)
		}
		if u.Host != "github.com" || u.Path != "/cplieger/animap/issues/new" {
			t.Errorf("%s link opens %s%s, want animap's new-issue form", l.Kind, u.Host, u.Path)
		}
		kinds = append(kinds, l.Kind)
		values[l.Kind] = u.Query()
	}
	return kinds, values
}

func TestEntryReports(t *testing.T) {
	f := newReadsFixture(t)
	f.write(t, func(tx *store.Tx) error {
		if err := f.rd.Inputs.ReplaceMappingCache(tx, &mapping.Cache{
			Tag: "v2026.11.02",
			Records: []mapping.Record{
				{AniListID: frieren, TvdbID: 424536, SeasonKind: mapping.SeasonPresent, SeasonTvdb: 1, AniDBID: 17617},
			},
			Mappings: map[int]mapping.Mapping{17617: {Seasons: []mapping.SeasonRange{{Season: 1, First: 1, Last: 28}}, SeasonsTvdb: 424536}},
		}); err != nil {
			return err
		}
		if _, err := f.rd.Overrides.Apply(tx, &overrides.Save{
			AniListID: frieren, Now: readsT0,
			Body: fmt.Appendf(nil, `{"anilist_id":%d,"tvdb_id":1,"season_kind":"present","season_tvdb":2}`, frieren),
		}); err != nil {
			return err
		}
		sonarr := &view.Copy{Shape: view.ShapeJudged, Title: "Frieren", Item: 501, Judged: view.Judged{
			Verdict: "unattributed", PlaceCause: "not_placed", MatchedBy: "mapping", Scope: view.Scope{Kind: "season", Season: 1},
		}}
		if _, err := f.rd.View.Put(tx, frierenKey, sonarr, view.PutOptions{Now: readsT0}); err != nil {
			return err
		}
		radarr := &view.Copy{Shape: view.ShapeJudged, Title: "Frieren", Item: 9, Judged: view.Judged{
			Verdict: "have_best", Action: "none_at_best", MatchedBy: "title",
		}}
		_, err := f.rd.View.Put(tx, view.Key{Arr: "radarr", AniListID: frieren}, radarr, view.PutOptions{Now: readsT0})
		return err
	})
	var e wire.Entry
	if w := f.get(t, "/api/v1/entries/154587", &e); w.Code != http.StatusOK {
		t.Fatalf("GET /api/v1/entries/154587 = %d %s", w.Code, w.Body)
	}
	if len(e.Reports) != 2 || e.Reports[0].Arr != wire.ArrSonarr || e.Reports[1].Arr != wire.ArrRadarr {
		t.Fatalf("reports = %+v, want one per copy, Sonarr then Radarr", e.Reports)
	}
	cases := []struct {
		name      string
		r         wire.CopyReport
		suggested wire.ReportKind
		arr       string
		state     string
	}{
		{"a copy not placed on its episodes", e.Reports[0], wire.ReportNotPlaced, "sonarr", "unattributed"},
		{"a film the title fallback matched", e.Reports[1], wire.ReportMissingTMDB, "radarr", "have_best"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if tc.r.Suggested != tc.suggested {
				t.Errorf("suggested = %q, want %q", tc.r.Suggested, tc.suggested)
			}
			kinds, values := reportValues(t, tc.r)
			if len(kinds) != 6 || kinds[0] != tc.suggested {
				t.Fatalf("links = %v, want six with %s first", kinds, tc.suggested)
			}
			for k, q := range values {
				want := map[string]string{
					"kind": string(k), "anilist_id": "154587", "anidb_id": "17617", "arr": tc.arr, "tvdb_id": "424536",
					"tvdb_season": "1", "episode_first": "1", "episode_last": "28", "scout_state": tc.state,
					"animap_release": "v2026.11.02", "source": "seadex-scout/v3.0.0-test", "template": "report.yml",
				}
				for field, v := range want {
					if got := q.Get(field); got != v {
						t.Errorf("%s link: %s = %q, want %q (animap's own record)", k, field, got, v)
					}
				}
			}
		})
	}

	feedCases := []struct {
		name      string
		releases  []view.FeedRelease
		suggested wire.ReportKind
		state     string
		id        int
	}{
		{
			"a copy whose one release the feed withholds for no stated run",
			[]view.FeedRelease{{Release: "rk-1", Item: "nyaa:21"}},
			wire.ReportNotPlaced, "no_file,no_stated_run", 200001,
		},
		{
			"a copy the feed offers one release of and withholds another",
			[]view.FeedRelease{
				{Release: "rk-1", Item: "nyaa:22"},
				{Release: "rk-2", Item: "nyaa:23"},
			},
			"", "no_file", 200002,
		},
	}
	newFeedPublisher(f).publish(t, readsT0, []seadex.Entry{
		release(200001, "Nyaa", "https://nyaa.si/view/21", "[G] Show - 01 (1080p).mkv", true),
		release(200002, "Nyaa", "https://nyaa.si/view/22", "[Best] Show - 01 (1080p).mkv", true),
		release(200003, "Nyaa", "https://nyaa.si/view/23", "[G] Show - 01 (1080p).mkv", true),
	})
	for _, tc := range feedCases {
		t.Run(tc.name, func(t *testing.T) {
			f.write(t, func(tx *store.Tx) error {
				c := &view.Copy{Shape: view.ShapeJudged, Title: "Show", Item: 600 + tc.id%10, Judged: view.Judged{
					Verdict: "no_file", Action: "better_release", MatchedBy: "mapping", Scope: view.Scope{Kind: "season", Season: 1},
					Releases: tc.releases,
				}}
				_, err := f.rd.View.Put(tx, view.Key{Arr: "sonarr", AniListID: tc.id}, c, view.PutOptions{Now: readsT0})
				return err
			})
			var got wire.Entry
			path := "/api/v1/entries/" + strconv.Itoa(tc.id)
			if w := f.get(t, path, &got); w.Code != http.StatusOK {
				t.Fatalf("GET %s = %d %s", path, w.Code, w.Body)
			}
			if len(got.Reports) != 1 {
				t.Fatalf("reports = %+v, want one", got.Reports)
			}
			if got.Reports[0].Suggested != tc.suggested {
				t.Errorf("suggested = %q, want %q", got.Reports[0].Suggested, tc.suggested)
			}
			_, values := reportValues(t, got.Reports[0])
			for k, q := range values {
				if s := q.Get("scout_state"); s != tc.state {
					t.Errorf("%s link: scout_state = %q, want %q", k, s, tc.state)
				}
			}
		})
	}
}
