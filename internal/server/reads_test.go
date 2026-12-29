package server

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"reflect"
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
	"github.com/cplieger/seadex-scout/internal/store/storetest"
	"github.com/cplieger/seadex-scout/internal/view"
	"github.com/cplieger/seadex-scout/internal/wire"
)

const (
	frieren    = 154587
	hiddenALID = 2
)

var frierenKey = view.Key{Arr: "sonarr", AniListID: frieren}

// seedLibrary writes a judged Sonarr copy of Frieren holding a finding, its
// series, its dismissal and its grabs, a hidden Radarr copy,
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
		}, readsT0); err != nil {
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
	grabs := make([]grablog.Download, 3)
	for i := range grabs {
		grabs[i] = frierenGrab(3-i, readsT0.Add(-time.Duration(i)*time.Hour))
		grabs[i].State = grablog.Imported
	}
	oldest := &grabs[2]
	oldest.State, oldest.Percent, oldest.Messages = grablog.Downloading, new(42), []string{"Downloading"}
	f.rd.Grabs.Heard("sonarr", grabs)
}

func frierenCopy() *view.Copy {
	return &view.Copy{
		Shape: view.ShapeJudged, Title: "Frieren\u202e", Item: 501, Year: 2023,
		Judged: view.Judged{
			Verdict: "have_alt", Action: "better_release", ReleaseKey: "rk-best", MatchedBy: "mapping",
			Numbering: "same", Monitored: new(true),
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
		if _, err := tx.Seq(); err != nil {
			return err
		}
		if _, err := f.rd.Triage.MarkSeen(tx, ownerKey(), 1, readsT0.Add(time.Hour)); err != nil {
			return err
		}
		_, err := f.rd.Triage.MarkSeen(tx, "someone else", 3, readsT0.Add(2*time.Hour))
		return err
	})
	f.rd.Deadline = func(l *passes.Latest) time.Time { return l.Finished.Add(2 * time.Hour) }

	var got wire.Bootstrap
	w := f.get(t, "/api/bootstrap", &got)
	if w.Code != http.StatusOK {
		t.Fatalf("GET /api/bootstrap = %d %s", w.Code, w.Body)
	}
	t.Run("it links the OpenAPI document", func(t *testing.T) {
		if l := w.Header().Values("Link"); !slices.Equal(l, []string{descriptionLinks}) {
			t.Errorf("Link = %q, want only %q", l, descriptionLinks)
		}
	})
	t.Run("the owner's own mark", func(t *testing.T) {
		if got.LastSeen.Seq != 1 || got.LastSeen.At == nil || !got.LastSeen.At.Equal(readsT0.Add(time.Hour)) {
			t.Errorf("last_seen = %d at %v, want 1 at %v", got.LastSeen.Seq, got.LastSeen.At, readsT0.Add(time.Hour))
		}
	})
	t.Run("the deadline over the newest stored run", func(t *testing.T) {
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
		storetest.Read(t, f.st, func(r *store.ReadTx) (err error) {
			if rev, err = r.Rev(); err != nil {
				return err
			}
			seq, err = r.SeqHead()
			return err
		})
		want := wire.Envelope{StoreEpoch: f.rd.Store.Epoch(), Rev: wire.StoreSeq(rev), Seq: wire.StoreSeq(seq), Wire: wire.Version, Build: "v3.0.0-test"}
		if got.Envelope != want {
			t.Errorf("envelope = %+v, want %+v", got.Envelope, want)
		}
	})
	t.Run("no deadline source leaves deadline_at out", func(t *testing.T) {
		f.rd.Deadline = nil
		var bare wire.Bootstrap
		f.get(t, "/api/bootstrap", &bare)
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
		if w := f.get(t, "/api/library"+query, &got); w.Code != http.StatusOK {
			t.Fatalf("GET /api/library%s = %d %s", query, w.Code, w.Body)
		}
		if len(got.Items) != 1 {
			t.Fatalf("GET /api/library%s: %d copies, want 1", query, len(got.Items))
		}
		return got.Items
	}
	row := page("")[0]
	judged, hidden := row.Copy, page("?hidden=1")[0].Copy

	t.Run("a judged copy carries its judgement, its offers and its item's titles", func(t *testing.T) {
		if judged.ID != "154587:sonarr" || judged.Verdict != wire.VerdictHaveAlt || judged.Action != wire.ActionBetterRelease {
			t.Errorf("copy = %s %s %s", judged.ID, judged.Verdict, judged.Action)
		}
		if judged.ReleaseKey != "rk-best" || judged.Monitored == nil || !*judged.Monitored || judged.Scope.Kind != wire.ScopeSeason || judged.Scope.Season != 1 {
			t.Errorf("release_key %q monitored %v scope %+v", judged.ReleaseKey, judged.Monitored, judged.Scope)
		}
		if judged.Offers != (wire.CopyOffers{}) {
			t.Errorf("offers = %+v, want neither grab nor search", judged.Offers)
		}
		if judged.Title != "Frieren " || !slices.Equal(judged.AltTitles, []string{"Sousou no Frieren "}) {
			t.Errorf("title %q alt_titles %q, want the arr's text with its bidi and control runes cut", judged.Title, judged.AltTitles)
		}
	})
	t.Run("q finds a copy by its arr item's alternative title", func(t *testing.T) {
		if got := page("?q=sousou")[0].ID; got != judged.ID {
			t.Errorf("q=sousou = %s, want %s", got, judged.ID)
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
		wantRel := []wire.CopyRelease{{ReleaseKey: "rk-best", Title: "[Best] Frieren  (1080p)", Category: 5070}}
		if !slices.Equal(judged.Releases, wantRel) {
			t.Errorf("releases = %+v, want %+v", judged.Releases, wantRel)
		}
	})
	t.Run("the current grab is the one in progress", func(t *testing.T) {
		g := judged.Grab
		if g == nil {
			t.Fatal("no grab")
		}
		if g.ID != "sonarr-1" || g.State != wire.GrabDownloading || !g.InProgress {
			t.Errorf("grab = %q %s in_progress %v, want sonarr-1 downloading in progress", g.ID, g.State, g.InProgress)
		}
		if g.Progress == nil || *g.Progress != 42 || !slices.Equal(g.StepMessage, []string{"Downloading"}) {
			t.Errorf("progress %v, step_message %q; want 42 and the queue's word", g.Progress, g.StepMessage)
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
		w := f.get(t, "/api/entries/99", nil)
		if w.Code != http.StatusNotFound {
			t.Fatalf("GET /api/entries/99 = %d %s", w.Code, w.Body)
		}
		if env := decodeEnvelope(t, w.Body); env.Code != wire.CodeNotFound {
			t.Errorf("code = %s, want not_found", env.Code)
		}
	})
	t.Run("an id only SeaDex lists is an entry with no copies", func(t *testing.T) {
		var e wire.Entry
		if w := f.get(t, "/api/entries/7", &e); w.Code != http.StatusOK {
			t.Fatalf("GET /api/entries/7 = %d %s", w.Code, w.Body)
		}
		if e.SeaDex == nil || e.SeaDex.Notes != "only on SeaDex" || len(e.Copies) != 0 || e.Copies == nil {
			t.Errorf("entry 7 = %+v", e)
		}
	})

	var e wire.Entry
	if w := f.get(t, "/api/entries/154587", &e); w.Code != http.StatusOK {
		t.Fatalf("GET /api/entries/154587 = %d %s", w.Code, w.Body)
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
	t.Run("its grabs, newest first, the current one in progress among them", func(t *testing.T) {
		if len(e.Grabs) != 1 || e.Grabs[0].Arr != wire.ArrSonarr {
			t.Fatalf("grabs = %+v, want sonarr's", e.Grabs)
		}
		var ids []string
		for _, g := range e.Grabs[0].Records {
			ids = append(ids, g.ID)
		}
		if want := []string{"sonarr-3", "sonarr-2", "sonarr-1"}; !slices.Equal(ids, want) {
			t.Errorf("records = %v, want %v", ids, want)
		}
		if cur := e.Copies[0].Grab; cur == nil || cur.ID != "sonarr-1" || !cur.InProgress {
			t.Errorf("the copy's current grab = %+v, want sonarr-1 in progress", cur)
		}
	})
}

// TestEntryHistory: an entry lists what its arr's history knows, and its copy's
// current grab stays the week's, as the Library shows it. An arr that does not
// answer leaves the week's, or no record at all, and the list says so.
func TestEntryHistory(t *testing.T) {
	old := frierenGrab(9, readsT0.Add(-720*time.Hour))
	old.State = grablog.Imported
	for name, tc := range map[string]struct {
		history     []grablog.Download
		err         error
		empty       bool
		want        []string
		unavailable bool
	}{
		"the whole history":                  {history: []grablog.Download{old, frierenGrab(3, readsT0)}, want: []string{"sonarr-3", "sonarr-9"}},
		"an arr that does not answer":        {err: errors.New("no answer"), want: []string{"sonarr-3", "sonarr-2", "sonarr-1"}, unavailable: true},
		"none that answers, and no record":   {err: errors.New("no answer"), empty: true, unavailable: true},
		"an arr the watch lost in the while": {history: []grablog.Download{old}, empty: true, unavailable: true},
	} {
		t.Run(name, func(t *testing.T) {
			f := newReadsFixture(t)
			seedLibrary(t, f)
			if tc.empty {
				f.rd.Grabs.Heard("sonarr", nil)
			}
			f.rd.History = func(_ context.Context, arr string, item int) ([]grablog.Download, error) {
				if arr != "sonarr" || item != 501 {
					t.Errorf("asked for %s's item %d, want sonarr's 501", arr, item)
				}
				return tc.history, tc.err
			}
			var e wire.Entry
			if w := f.get(t, "/api/entries/154587", &e); w.Code != http.StatusOK || len(e.Grabs) != 1 {
				t.Fatalf("the entry = %d, grabs %+v; want sonarr's list", w.Code, e.Grabs)
			}
			var ids []string
			for _, g := range e.Grabs[0].Records {
				ids = append(ids, g.ID)
			}
			if !slices.Equal(ids, tc.want) || e.Grabs[0].HistoryUnavailable != tc.unavailable {
				t.Errorf("records %v, history unavailable %t; want %v and %t", ids, e.Grabs[0].HistoryUnavailable, tc.want, tc.unavailable)
			}
			if cur := e.Copies[0].Grab; !tc.empty && (cur == nil || cur.ID != "sonarr-1") {
				t.Errorf("the copy's current grab = %+v, want the week's sonarr-1", cur)
			}
		})
	}
}

// TestNoChangesRoute: every change kind is a signal whose view reads its own
// full GET again, so a position a full GET answered has no catch-up route.
func TestNoChangesRoute(t *testing.T) {
	f := newReadsFixture(t)
	var pos wire.Activity
	f.get(t, "/api/activity", &pos)
	q := url.Values{"epoch": {pos.StoreEpoch}, "since": {strconv.FormatUint(uint64(pos.Rev), 10)}}
	if w := f.get(t, "/api/changes?"+q.Encode(), nil); w.Code != http.StatusNotFound {
		t.Errorf("GET /api/changes = %d %s, want 404", w.Code, w.Body)
	}
}

func TestFeedRead(t *testing.T) {
	f := newReadsFixture(t)
	f.write(t, func(tx *store.Tx) error {
		_, err := f.rd.Settings.Apply(tx, &settings.Indexer{NyaaTorznabURL: "http://prowlarr:9696/1/api"}, 0, readsT0)
		return err
	})
	var got wire.Feed
	f.get(t, "/api/feed", &got)
	want := []wire.FeedScope{{Scope: "nyaa", Configured: true}, {Scope: "ab"}}
	if got.Generation != 0 || !slices.Equal(got.Scopes, want) {
		t.Errorf("feed = gen %d %+v, want gen 0 %+v (no snapshot serves before the indexer is set up)", got.Generation, got.Scopes, want)
	}
}

// TestProjectGrabArrText pins that the arr's own words on a grab
// cross the wire through the one redactor: a passkey link cut to its host,
// the configured secret replaced, the failure built by wireFailure.
func TestProjectGrabArrText(t *testing.T) {
	const sentinel = "passkey-sentinel"
	red := arrtext.New(sentinel)
	got := projectGrab(red, &grablog.Grab{
		ID: "attempt-9", Source: grablog.SourceUI, InProgress: true, Copy: frierenKey,
		State: grablog.Unconfirmed, Title: "a release", Message: sentinel, Messages: []string{"see https://tracker.example/" + sentinel},
		Attempt: &grablog.Attempt{
			Rejections: []string{"key " + sentinel + " refused"},
			Answer: &grablog.Answer{Code: "arr_status", Failure: arrwalk.ArrFailure{
				Code: arrwalk.FailureStatus, Status: 500, Detail: "boom at https://tracker.example/rss/" + sentinel + "/feed",
			}},
		},
	})
	want := wire.ArrFailure{Code: wire.ArrStatus, Status: 500, Detail: "boom at https://tracker.example…"}
	if got.Failure == nil || *got.Failure != want {
		t.Errorf("failure = %+v, want %+v", got.Failure, want)
	}
	if !slices.Equal(got.Rejections, []string{"key [redacted] refused"}) ||
		!slices.Equal(got.StepMessage, []string{"see https://tracker.example…"}) || got.Message != "[redacted]" {
		t.Errorf("rejections %q step_message %q message %q", got.Rejections, got.StepMessage, got.Message)
	}
	if got.State != wire.GrabState(grablog.Unconfirmed) || !got.InProgress {
		t.Errorf("state = %s in_progress %v, want an answered, unconfirmed attempt in progress", got.State, got.InProgress)
	}
}

// TestEntryReportURL: the link opens animap's own form with the entry's
// address, and with nothing else, so no title and no file name leaves the app.
func TestEntryReportURL(t *testing.T) {
	f := newReadsFixture(t)
	f.write(t, func(tx *store.Tx) error {
		c := &view.Copy{Shape: view.ShapeJudged, Title: "Frieren", Item: 9, Judged: view.Judged{Verdict: "have_best", Action: "none_at_best", MatchedBy: "title"}}
		_, err := f.rd.View.Put(tx, view.Key{Arr: "radarr", AniListID: frieren}, c, view.PutOptions{Now: readsT0})
		return err
	})
	var e wire.Entry
	if w := f.get(t, "/api/entries/"+strconv.Itoa(frieren), &e); w.Code != http.StatusOK {
		t.Fatalf("the entry = %d %s", w.Code, w.Body)
	}
	u, err := url.Parse(e.ReportURL)
	if err != nil || u.Scheme != "https" || u.Host != "github.com" || u.Path != "/cplieger/animap/issues/new" {
		t.Fatalf("report_url = %q, %v; want animap's new-issue form", e.ReportURL, err)
	}
	want := url.Values{"template": {"mapping.yml"}, "anime": {"https://anilist.co/anime/154587"}}
	if got := u.Query(); !reflect.DeepEqual(got, want) {
		t.Errorf("report_url fills in %v, want %v", got, want)
	}
}
