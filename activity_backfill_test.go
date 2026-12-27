package main

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/cplieger/seadex-scout/internal/arrwatch"
	"github.com/cplieger/seadex-scout/internal/grablog"
	"github.com/cplieger/seadex-scout/internal/passes"
	"github.com/cplieger/seadex-scout/internal/store"
	"github.com/cplieger/seadex-scout/internal/wire"
)

// watchRound ticks the composed arr watch once for each arr it reads, each
// from the harness clock's now, as one round of its loop does.
func (p *passHarness) watchRound(t harnessT) {
	t.Helper()
	for _, tg := range p.c.fetch.watched() {
		if err := p.c.watch.Tick(t.Context(), p.clock.now(), tg.Name, tg.Arr, func() {}); err != nil {
			t.Fatalf("the %s tick: %v", tg.Name, err)
		}
	}
}

// watchTarget is the arr the composed watch reads under name.
func (p *passHarness) watchTarget(t harnessT, name string) arrwatch.Target {
	t.Helper()
	for _, tg := range p.c.fetch.watched() {
		if tg.Name == name {
			return tg
		}
	}
	t.Fatalf("the arr watch reads no %s", name)
	return arrwatch.Target{}
}

// activityPage is one GET of target as c.
func (p *passHarness) activityPage(t *testing.T, c credential, target string) wire.Activity {
	t.Helper()
	var page wire.Activity
	p.readAPI(t, c, target, &page)
	return page
}

// activityPages are the rows of target and of every page after it, as c.
func (p *passHarness) activityPages(t *testing.T, c credential, target string) []wire.ActivityRow {
	t.Helper()
	sep := "?"
	if strings.Contains(target, "?") {
		sep = "&"
	}
	var rows []wire.ActivityRow
	for next := target; next != ""; {
		page := p.activityPage(t, c, next)
		rows = append(rows, page.Items...)
		next = ""
		if page.NextCursor != "" {
			next = target + sep + "cursor=" + url.QueryEscape(page.NextCursor)
		}
	}
	return rows
}

// markSeenAtHead moves c's seen mark to the sequence head through PUT
// /api/v1/me/last-seen.
func (p *passHarness) markSeenAtHead(t *testing.T, c credential) {
	t.Helper()
	w := p.call(t, c, http.MethodPut, "/api/v1/me/last-seen", fmt.Appendf(nil, `{"seq":%d}`, p.seqHead(t)))
	if w.Code != http.StatusOK {
		t.Fatalf("PUT /api/v1/me/last-seen = %d %s", w.Code, w.Body)
	}
}

// activityLabel names a row by its kind and, for a grab, its title and
// state, or, for a first read's row, its arr and count.
func activityLabel(r *wire.ActivityRow) string {
	switch {
	case r.Backfill != nil:
		return fmt.Sprintf("%s %s %d", r.Kind, r.Backfill.Arr, r.Backfill.Count)
	case r.Grab != nil:
		return fmt.Sprintf("%s %s %s", r.Kind, r.Grab.Title, r.Grab.State)
	}
	return string(r.Kind)
}

func activityLabels(rows []wire.ActivityRow) []string {
	out := make([]string, len(rows))
	for i := range rows {
		out[i] = activityLabel(&rows[i])
	}
	return out
}

func grabbedHistory(id int, date time.Time, download string, item, episode int) fakeHistory {
	return fakeHistory{
		Date: date, Event: "grabbed", DownloadID: download, Title: download, GUID: "https://tracker.example/" + download,
		Source: "Rss", ID: id, Item: item, Episode: episode,
	}
}

func importedHistory(id int, date time.Time, download string, item, episode int) fakeHistory {
	return fakeHistory{Date: date, Event: "downloadFolderImported", DownloadID: download, Title: download, ID: id, Item: item, Episode: episode}
}

// Sonarr's one-episode series of skipFixture: series 1 and 2, whose S01E01
// episode ids upstreamFakes numbers 11001 and 21001.
const (
	firstReadSeries1, firstReadEpisode1 = 1, 11001
	firstReadSeries2, firstReadEpisode2 = 2, 21001
)

// TestActivityAnswersAFirstRead runs the arr watch's first reads on the
// composed daemon and reads what GET /api/v1/activity answers of them.
func TestActivityAnswersAFirstRead(t *testing.T) {
	t.Run("a Sonarr first read of 214 grabs is one row", testSonarrFirstRead)
	t.Run("a Radarr first read that finds no grab answers no row", testEmptyRadarrFirstRead)
}

func testSonarrFirstRead(t *testing.T) {
	up := newUpstreamFakes(t)
	p := newPassHarness(t, up, harnessOptions{})
	f := skipFixture()
	f.serve(t, up, p.clock.now())
	if run := p.runExecuted(t, passes.KindFull); run.Result != passes.ResultOK {
		t.Fatalf("the first full check = %+v, want a clean pass", run)
	}
	owner := p.ownerSession(t, time.Now())
	p.markSeenAtHead(t, owner)

	// 212 grabs the history ended, one the queue lists downloading and one
	// it does not, over 89 days; one grab in ten is series 1's.
	read := p.clock.now()
	from := read.Add(-89 * 24 * time.Hour)
	var history []fakeHistory
	wantEntry1 := 2
	for i := range 212 {
		d, date := fmt.Sprintf("B%d", i), from.Add(time.Duration(i)*10*time.Hour)
		item, ep := firstReadSeries2, firstReadEpisode2
		if i%10 == 0 {
			item, ep = firstReadSeries1, firstReadEpisode1
			wantEntry1++
		}
		history = append(history, grabbedHistory(2*i+1, date, d, item, ep), importedHistory(2*i+2, date.Add(time.Hour), d, item, ep))
	}
	history = append(history,
		grabbedHistory(500, read.Add(-2*time.Hour), "LISTED", firstReadSeries1, firstReadEpisode1),
		grabbedHistory(501, read.Add(-time.Hour), "UNLISTED", firstReadSeries1, firstReadEpisode1),
	)
	listed := fakeDownload{ID: "LISTED", State: "downloading", Episodes: []int{firstReadEpisode1}, Item: firstReadSeries1, Size: 1000, Left: 900}
	up.setReads(fakeSonarr, []fakeDownload{listed}, history...)
	up.setReads(fakeRadarr, nil)

	// Sonarr's reads take 30 seconds, and a quick check finishes 10 seconds
	// in, so its run row is committed below the read's records.
	reached, release := up.hold(fakeSonarr)
	t.Cleanup(release)
	sonarr := p.watchTarget(t, fakeSonarr)
	ticked := make(chan error, 1)
	go func() { ticked <- p.c.watch.Tick(t.Context(), read, sonarr.Name, sonarr.Arr, func() {}) }()
	<-reached
	p.clock.advance(10 * time.Second)
	during := p.runExecuted(t, passes.KindQuick)
	p.clock.advance(20 * time.Second)
	release()
	if err := <-ticked; err != nil {
		t.Fatalf("the sonarr tick: %v", err)
	}
	if err := p.c.watch.Tick(t.Context(), p.clock.now(), fakeRadarr, p.watchTarget(t, fakeRadarr).Arr, func() {}); err != nil {
		t.Fatalf("the radarr tick: %v", err)
	}
	committed := read.Add(30 * time.Second)

	head := []string{"grab_backfill sonarr 214", "pass", "pass"}
	page := p.activityPage(t, owner, "/api/v1/activity?limit=5")
	if got := activityLabels(page.Items); !slices.Equal(got, head) {
		t.Fatalf("the status panel's read = %q, want %q", got, head)
	}
	fold, foldSeq := *page.Items[0].Backfill, page.Items[0].Seq
	if !fold.At.Equal(committed) || !fold.Oldest.Equal(from) || fold.Arr != wire.Arr(fakeSonarr) || fold.Count != 214 {
		t.Errorf("the first read's row = %+v, want sonarr's 214 grabs from %s at the records' state_at %s, not the read's start %s",
			fold, from, committed, read)
	}
	if page.Items[1].Run == nil || page.Items[1].Run.ID != wire.PassID(during.ID) {
		t.Errorf("the row below the first read's = %+v, want the quick check committed during the read, run %d", page.Items[1].Run, during.ID)
	}

	t.Run("pages of one continue below the row and list no backfilled record", func(t *testing.T) {
		if got := activityLabels(p.activityPages(t, owner, "/api/v1/activity?limit=1")); !slices.Equal(got, head) {
			t.Errorf("pages of one = %q, want %q", got, head)
		}
	})

	var baselineIDs []uint64
	t.Run("entry lists that entry's backfilled records one by one", func(t *testing.T) {
		rows := p.activityPages(t, owner, fmt.Sprintf("/api/v1/activity?entry=%d", firstReadSeries1))
		if len(rows) != wantEntry1 {
			t.Fatalf("entry %d lists %d rows %q, want its %d backfilled records", firstReadSeries1, len(rows), activityLabels(rows), wantEntry1)
		}
		states := map[string]wire.GrabState{}
		for i := range rows {
			g := rows[i].Grab
			if rows[i].Kind != wire.ActivityGrab || g == nil || !g.Baseline || g.Seq != foldSeq || g.ID > fold.TopID {
				t.Fatalf("entry row %q = %+v, want a baseline record of the read's seq %d at or below its top id %d", activityLabel(&rows[i]), g, foldSeq, fold.TopID)
			}
			states[g.Title] = g.State
		}
		if states["LISTED"] != wire.GrabDownloading || states["UNLISTED"] != wire.GrabNeverQueued {
			t.Errorf("LISTED is %s and UNLISTED %s, want the queue's downloading and never_queued inside the fold", states["LISTED"], states["UNLISTED"])
		}
		for _, entry := range []int{firstReadSeries1, firstReadSeries2} {
			for _, r := range p.activityPages(t, owner, fmt.Sprintf("/api/v1/activity?entry=%d", entry)) {
				baselineIDs = append(baselineIDs, uint64(r.Grab.ID))
			}
		}
		if len(baselineIDs) != 214 || wire.RowID(slices.Max(baselineIDs)) != fold.TopID {
			t.Errorf("the two entries list %d records with top id %d, want the fold's 214 and top id %d", len(baselineIDs), slices.Max(baselineIDs), fold.TopID)
		}
	})

	t.Run("two minutes on, no backfilled record is a row of its own", func(t *testing.T) {
		p.clock.advance(grablog.QueueGrace)
		p.watchRound(t)
		if got := activityLabels(p.activityPage(t, owner, "/api/v1/activity?limit=5").Items); !slices.Equal(got, head) {
			t.Errorf("the status panel's read = %q, want %q", got, head)
		}
	})

	t.Run("the next day's import is a grab row of its own and the row keeps its count", func(t *testing.T) {
		p.clock.advance(24 * time.Hour)
		up.listQueue(fakeSonarr)
		up.addHistory(fakeSonarr, importedHistory(600, p.clock.now(), "LISTED", firstReadSeries1, firstReadEpisode1))
		p.watchRound(t)
		page := p.activityPage(t, owner, "/api/v1/activity?limit=5")
		want := []string{"grab LISTED imported", "grab_backfill sonarr 214", "pass", "pass"}
		if got := activityLabels(page.Items); !slices.Equal(got, want) {
			t.Fatalf("the status panel's read = %q, want %q", got, want)
		}
		if g := page.Items[0].Grab; g.Baseline || g.Seq <= foldSeq {
			t.Errorf("the imported record is baseline %t at seq %d, want an ordinary record above the read's seq %d", g.Baseline, g.Seq, foldSeq)
		}
		if got := *page.Items[1].Backfill; got != fold {
			t.Errorf("the first read's row after the import = %+v, want %+v", got, fold)
		}

		since := p.activityPage(t, owner, "/api/v1/activity?since=mark&kind=grab")
		if got, want := activityLabels(since.Items), []string{"grab LISTED imported"}; !slices.Equal(got, want) {
			t.Errorf("since the mark, kind grab = %q, want %q: no first read's row and no backfilled record", got, want)
		}
		if since.Totals == nil || since.Totals.Grabs != 1 {
			t.Errorf("since the mark, totals = %+v, want 1 grab", since.Totals)
		}
		all := p.activityPage(t, owner, "/api/v1/activity?kind=grab")
		if got, want := activityLabels(all.Items), []string{"grab LISTED imported", "grab_backfill sonarr 214"}; !slices.Equal(got, want) {
			t.Errorf("kind grab = %q, want %q", got, want)
		}
	})
}

func testEmptyRadarrFirstRead(t *testing.T) {
	up := newUpstreamFakes(t)
	keys := harnessKeys
	keys.feedKey = "test-key"
	o := harnessOptions{feed: true, keys: &keys}
	p := newPassHarness(t, up, o)
	f := skipFixture()
	firstFullCheck(t, p, &f)
	owner := p.ownerSession(t, time.Now())

	curateNewer(t, p)
	// Radarr grabs from its RSS sync, and records the item's title, guid and
	// comments link.
	items := p.rssRead(t, keys.feedKey)
	i := slices.IndexFunc(items, func(it rssItem) bool { return it.GUID == newerTracker })
	if i < 0 {
		t.Fatalf("Radarr's RSS read = %+v, want the curated release %s", items, newerTracker)
	}
	offered := items[i]

	up.setReads(fakeSonarr, nil)
	up.setReads(fakeRadarr, nil)
	p.clock.advance(time.Minute)
	read := p.clock.now()
	p.watchRound(t)
	if got := activityLabels(p.activityPages(t, owner, "/api/v1/activity")); slices.ContainsFunc(got, func(l string) bool { return strings.HasPrefix(l, string(wire.ActivityGrabBackfill)) }) {
		t.Errorf("after first reads that found no grab, the log = %q, want no first read's row", got)
	}
	p.markSeenAtHead(t, owner)

	p.close(t)
	var cursor map[string]json.RawMessage
	dumpRow(t, dumpFile(t, p.deps.path), store.GrabsCursors, []byte(fakeRadarr), &cursor)
	if want := fmt.Sprintf(`{"read_at":%d,"count":0}`, read.UnixMilli()); len(cursor) != 1 || string(cursor["backfill"]) != want {
		stored, _ := json.Marshal(cursor)
		t.Errorf("radarr's grabs.cursors row = %s, want only the backfill summary %s and no history cursor", stored, want)
	}
	p.compose(t, o)

	p.clock.advance(time.Minute)
	grabbed := p.clock.now()
	up.setReads(fakeRadarr, nil, fakeHistory{
		Date: grabbed, Event: "grabbed", DownloadID: "RSS", Title: offered.Title, GUID: offered.GUID, InfoURL: offered.Comments,
		Source: "Rss", ID: 1, Item: 1001,
	})
	p.watchRound(t)
	page := p.activityPage(t, owner, "/api/v1/activity?limit=5")
	want := "grab " + offered.Title + " grabbed"
	if len(page.Items) == 0 || activityLabel(&page.Items[0]) != want {
		t.Fatalf("the status panel's read = %q, want %q at its head", activityLabels(page.Items), want)
	}
	if g := page.Items[0].Grab; g.Baseline || g.Source != wire.SourceFeed || !g.StateAt.Equal(grabbed) {
		t.Errorf("the RSS grab is baseline %t, source %s, at %s; want an ordinary feed record at %s", g.Baseline, g.Source, g.StateAt, grabbed)
	}
	if got := activityLabels(p.activityPages(t, owner, "/api/v1/activity")); slices.ContainsFunc(got, func(l string) bool { return strings.HasPrefix(l, string(wire.ActivityGrabBackfill)) }) {
		t.Errorf("after the RSS grab, the log = %q, want no first read's row", got)
	}
	since := p.activityPage(t, owner, "/api/v1/activity?since=mark&kind=grab")
	if got := activityLabels(since.Items); !slices.Equal(got, []string{want}) || since.Totals == nil || since.Totals.Grabs != 1 {
		t.Errorf("since the mark, kind grab = %q with totals %+v, want %q and 1 grab", got, since.Totals, want)
	}

	for _, step := range []struct {
		advance time.Duration
		state   wire.GrabState
	}{
		{advance: grablog.QueueGrace - time.Second, state: wire.GrabGrabbed},
		{advance: time.Second, state: wire.GrabNeverQueued},
	} {
		p.clock.advance(step.advance)
		p.watchRound(t)
		rows := p.activityPage(t, owner, "/api/v1/activity?kind=grab&limit=1").Items
		if len(rows) != 1 || rows[0].Grab == nil || rows[0].Grab.State != step.state {
			t.Errorf("%s after the grab, the RSS grab's row = %q, want %s while the queue does not list it", p.clock.now().Sub(grabbed), activityLabels(rows), step.state)
		}
	}
}
