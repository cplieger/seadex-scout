package grablog_test

import (
	"fmt"
	"log/slog"
	"slices"
	"testing"
	"time"

	"github.com/cplieger/go/slogx/capture"
	"github.com/cplieger/seadex-scout/internal/arrwatch"
	"github.com/cplieger/seadex-scout/internal/grablog"
	"github.com/cplieger/seadex-scout/internal/view"
	"github.com/cplieger/seadex-scout/internal/wire"
)

var watchStart = time.Date(2026, 11, 1, 12, 0, 0, 0, time.UTC)

const blockedMessage = "One or more episodes expected in this release were not imported or missing from the release"

// pack is a grabbed record per episode of eps for download, ids from id.
func pack(id int, date time.Time, download string, eps []int) []entry {
	out := make([]entry, 0, len(eps))
	for i, ep := range eps {
		out = append(out, grabbed(id+i, date.Add(time.Duration(i)*time.Millisecond), download, ep))
	}
	return out
}

// imports is an import record per episode of eps for download, ids from id.
func imports(id int, date time.Time, download string, eps []int) []entry {
	out := make([]entry, 0, len(eps))
	for i, ep := range eps {
		out = append(out, importedEntry(id+i, date.Add(time.Duration(i)*time.Millisecond), download, ep))
	}
	return out
}

func span(from, to int) []int {
	var out []int
	for i := from; i <= to; i++ {
		out = append(out, i)
	}
	return out
}

func wantCounts(t *testing.T, rec *grablog.Record, episodes, imported int) {
	t.Helper()
	if e, i := grablog.Counts(rec); e != episodes || i != imported {
		t.Errorf("record %d counts %d of %d imported, want %d of %d", rec.ID, i, e, imported, episodes)
	}
}

// testWatchReads drives TestGrabLog's fixed cases through the arr watch's
// real reads: arrapi's clients over each wire's answers, the cursor and
// Commit, so the events the store sees are the ones the watch plans.
func testWatchReads(t *testing.T) {
	for _, w := range sonarrWires {
		t.Run(w.name, func(t *testing.T) { testSonarrWatch(t, w) })
	}
	t.Run(radarrWire.name, testRadarrWatch)
	t.Run("a first read of 214 grabs is one baseline backfill", testFirstRead)
	t.Run("a first read that finds no grab", testEmptyFirstRead)
	t.Run("two copies of one series", testCopyJoin)
	t.Run("the arr watch component", testWatchComponent)
	t.Run("a corrupt record under the watch", testCorruptOnWatch)
	t.Run("the backfill under the daily care", testBackfillRetention)
	t.Run("the loop", testWatchLoop)
}

func testSonarrWatch(t *testing.T, w arrWire) {
	t.Run("an import between the reads ends the grab in that tick", func(t *testing.T) {
		f, a := watchFixture(t, w, watchStart)
		at := watchStart.Add(time.Minute)
		a.set([]download{{id: "D1", state: "downloading", episodes: []int{11}, size: 1000, left: 500}}, grabbed(1, at, "D1", 11))
		f.watchTick(t, a, time.Minute)
		d1 := f.only(t, "D1")
		wantRecordState(t, &d1, grablog.Downloading)
		a.list(download{id: "D1", state: "importing", episodes: []int{11}, size: 1000})
		a.add(importedEntry(2, at.Add(time.Minute), "D1", 11))
		f.watchTick(t, a, time.Minute)
		d1 = f.only(t, "D1")
		wantRecordState(t, &d1, grablog.Imported)

		a.add(grabbed(3, at.Add(2*time.Minute), "D2", 12))
		a.list(download{id: "D2", state: "downloading", episodes: []int{12}, size: 1000, left: 900})
		f.watchTick(t, a, time.Minute)
		a.list()
		a.add(importedEntry(4, at.Add(3*time.Minute), "D2", 12))
		f.watchTick(t, a, time.Minute)
		d2 := f.only(t, "D2")
		wantRecordState(t, &d2, grablog.Imported)
	})

	t.Run("a pack held for two episodes, then dropped, then finished", func(t *testing.T) {
		f, a := watchFixture(t, w, watchStart)
		at := watchStart.Add(time.Minute)
		eps := span(1, 16)
		a.set([]download{{id: "P1", state: "downloading", episodes: eps, size: 1600, left: 800}}, pack(10, at, "P1", eps)...)
		f.watchTick(t, a, time.Minute)
		rec := f.only(t, "P1")
		wantRecordState(t, &rec, grablog.Downloading)
		if !slices.Equal(rec.Episodes, eps) {
			t.Errorf("the pack's record holds episodes %v, want 1 to 16", rec.Episodes)
		}
		if pct, ok := f.progress(rec.ID); !ok || pct != 50 {
			t.Errorf("progress = %d (%t), want 50 %% from size 1600 and %s 800", pct, ok, "sizeleft")
		}

		a.add(imports(30, at.Add(time.Minute), "P1", span(1, 14))...)
		a.list(download{id: "P1", state: "importBlocked", episodes: eps, size: 1600, messages: []string{blockedMessage}})
		f.watchTick(t, a, time.Minute)
		rec = f.only(t, "P1")
		wantRecordState(t, &rec, grablog.ImportBlocked)
		wantCounts(t, &rec, 16, 14)
		if !slices.Equal(rec.StepMessage, []string{blockedMessage}) {
			t.Errorf("step_message = %q, want the queue's status message as sent", rec.StepMessage)
		}

		a.list()
		f.watchTick(t, a, time.Minute)
		rec = f.only(t, "P1")
		wantRecordState(t, &rec, grablog.NotInQueue)
		wantCounts(t, &rec, 16, 14)

		last := at.Add(3 * time.Minute)
		a.add(importedEntry(44, last.Add(-time.Second), "P1", 15), importedEntry(45, last, "P1", 16))
		f.watchTick(t, a, time.Minute)
		rec = f.only(t, "P1")
		wantRecordState(t, &rec, grablog.Imported)
		if !rec.ImportedAt.Equal(last) || !rec.EndedAt.Equal(last) {
			t.Errorf("imported_at %s, ended_at %s; want the 16th import record's date %s", rec.ImportedAt, rec.EndedAt, last)
		}
	})

	t.Run("a later grab of a dropped or failed download is a record of its own", func(t *testing.T) {
		for _, gone := range []struct {
			name  string
			queue []download
			want  grablog.State
		}{
			{name: "not in the queue", want: grablog.NotInQueue},
			{name: "failed", queue: []download{{id: "H1", state: "failed", episodes: []int{1}, size: 1000}}, want: grablog.DownloadFailed},
		} {
			t.Run(gone.name, func(t *testing.T) {
				f, a := watchFixture(t, w, watchStart)
				at := watchStart.Add(time.Minute)
				a.set([]download{{id: "H1", state: "downloading", episodes: []int{1}, size: 1000, left: 10}}, grabbed(1, at, "H1", 1))
				f.watchTick(t, a, time.Minute)
				a.list(gone.queue...)
				f.watchTick(t, a, time.Minute)
				old := f.only(t, "H1")
				wantRecordState(t, &old, gone.want)

				a.list()
				a.add(grabbed(2, at.Add(2*time.Minute), "H1", 1))
				f.watchTick(t, a, time.Minute)
				recs := f.byDownload("H1")
				if len(recs) != 2 {
					t.Fatalf("download H1 has %d records, want the old one and the new grab", len(recs))
				}
				wantRecordState(t, &recs[0], grablog.Replaced)
				wantRecordState(t, &recs[1], grablog.Grabbed)

				a.list(download{id: "H1", state: "downloading", episodes: []int{1}, size: 1000, left: 500})
				f.watchTick(t, a, time.Minute)
				recs = f.byDownload("H1")
				wantRecordState(t, &recs[0], grablog.Replaced)
				wantRecordState(t, &recs[1], grablog.Downloading)
			})
		}
	})

	t.Run("the cursor applies each history record once", func(t *testing.T) {
		rec := capture.Default(t)
		f, a := watchFixture(t, w, watchStart)
		at := watchStart.Add(time.Minute)
		a.set(nil, grabbed(1, at, "C1", 1), importedEntry(2, at.Add(time.Second), "C1", 1))
		f.watchTick(t, a, time.Minute)
		ended := f.only(t, "C1")
		wantRecordState(t, &ended, grablog.Imported)
		f.watchTick(t, a, time.Minute)
		if again := f.only(t, "C1"); again.Seq != ended.Seq {
			t.Errorf("the overlap's re-read of an ended grab moved its seq from %d to %d", ended.Seq, again.Seq)
		}

		a.add(grabbed(11, at.Add(2*time.Minute), "C2", 2), grabbed(10, at.Add(2*time.Minute+time.Second), "C3", 3))
		f.watchTick(t, a, time.Minute)
		f.watchTick(t, a, time.Minute)
		if c2, c3 := f.byDownload("C2"), f.byDownload("C3"); len(c2) != 1 || len(c3) != 1 {
			t.Errorf("records out of date order made %d and %d records, want one each", len(c2), len(c3))
		}

		a.add(grabbed(101, at.Add(3*time.Minute), "C5", 5))
		f.watchTick(t, a, time.Minute)
		a.add(grabbed(100, at.Add(3*time.Minute-2*time.Second), "C4", 4))
		f.watchTick(t, a, time.Minute)
		f.watchTick(t, a, time.Minute)
		if c4, c5 := f.byDownload("C4"), f.byDownload("C5"); len(c4) != 1 || len(c5) != 1 {
			t.Errorf("a late commit inside the overlap made %d records of 100 and %d of 101, want one each", len(c4), len(c5))
		}

		total := len(f.all())
		f.restart(true)
		f.watchTick(t, a, time.Minute)
		if got := len(f.all()); got != total {
			t.Errorf("a read after an arr reset made %d records, want %d", got, total)
		}

		a.add(grabbed(50, at.Add(30*time.Minute), "C6", 6))
		f.watchTick(t, a, 30*time.Minute)
		if got := len(f.byDownload("C6")); got != 1 {
			t.Errorf("a renumbered history's new grab made %d records, want 1", got)
		}
		if n := rec.CountLevel(slog.LevelWarn, "arr history renumbered"); n != 1 {
			t.Errorf("logged %d renumber WARN lines, want 1", n)
		}
		if got, _ := rec.AttrValueExact("arr history renumbered", "arr"); got != w.arr {
			t.Errorf("the renumber WARN names arr %q, want %q", got, w.arr)
		}
	})

	t.Run("a pack's import records over one or two reads", func(t *testing.T) {
		f, a := watchFixture(t, w, watchStart)
		at := watchStart.Add(time.Minute)
		eps := span(1, 16)
		a.set([]download{{id: "S1", state: "downloading", episodes: eps, size: 1600, left: 100}}, pack(10, at, "S1", eps)...)
		f.watchTick(t, a, time.Minute)
		a.list()
		a.add(imports(30, at.Add(time.Minute), "S1", eps)...)
		f.watchTick(t, a, time.Minute)
		one := f.only(t, "S1")
		wantRecordState(t, &one, grablog.Imported)
		wantCounts(t, &one, 16, 16)

		a.add(pack(50, at.Add(2*time.Minute), "S2", eps)...)
		a.list(download{id: "S2", state: "importing", episodes: eps, size: 1600})
		f.watchTick(t, a, time.Minute)
		a.add(imports(70, at.Add(3*time.Minute), "S2", span(1, 8))...)
		f.watchTick(t, a, time.Minute)
		split := f.only(t, "S2")
		wantRecordState(t, &split, grablog.Downloaded)
		a.add(imports(80, at.Add(4*time.Minute), "S2", span(9, 16))...)
		f.watchTick(t, a, time.Minute)
		split = f.only(t, "S2")
		wantRecordState(t, &split, grablog.Imported)
		wantCounts(t, &split, 16, 16)
	})

	t.Run("an import record outside the grabbed set counts for the arr's rule", func(t *testing.T) {
		f, a := watchFixture(t, w, watchStart)
		at := watchStart.Add(time.Minute)
		eps := span(1, 12)
		a.set([]download{
			{id: "X1", state: "importing", episodes: eps, size: 1200},
			{id: "X2", state: "importing", episodes: eps, size: 1200},
		}, append(pack(10, at, "X1", eps), pack(30, at, "X2", eps)...)...)
		f.watchTick(t, a, time.Minute)
		a.add(imports(50, at.Add(time.Minute), "X1", append(span(1, 11), 99))...)
		a.add(imports(70, at.Add(time.Minute), "X2", append(span(1, 10), 99))...)
		a.list(download{id: "X2", state: "importBlocked", episodes: eps, size: 1200, messages: []string{blockedMessage}})
		f.watchTick(t, a, time.Minute)
		full := f.only(t, "X1")
		wantRecordState(t, &full, grablog.Imported)
		wantCounts(t, &full, 12, 11)
		held := f.only(t, "X2")
		wantRecordState(t, &held, grablog.ImportBlocked)
		wantCounts(t, &held, 12, 10)
		a.list()
		f.watchTick(t, a, time.Minute)
		held = f.only(t, "X2")
		wantRecordState(t, &held, grablog.NotInQueue)
		wantCounts(t, &held, 12, 10)
	})
}

func testRadarrWatch(t *testing.T) {
	t.Run("a film's one import record ends its grab", func(t *testing.T) {
		f, a := watchFixture(t, radarrWire, watchStart)
		at := watchStart.Add(time.Minute)
		a.set([]download{{id: "F1", state: "downloading", size: 1000, left: 400}}, grabbed(1, at, "F1", 0))
		f.watchTick(t, a, time.Minute)
		film := f.only(t, "F1")
		wantRecordState(t, &film, grablog.Downloading)
		if film.ItemID != movieItem {
			t.Errorf("the film's record names item %d, want the history's movie %d", film.ItemID, movieItem)
		}
		a.list()
		a.add(importedEntry(2, at.Add(time.Minute), "F1", 0))
		f.watchTick(t, a, time.Minute)
		film = f.only(t, "F1")
		wantRecordState(t, &film, grablog.Imported)
		wantCounts(t, &film, 1, 1)
	})

	t.Run("an import between the reads ends the grab in that tick", func(t *testing.T) {
		f, a := watchFixture(t, radarrWire, watchStart)
		at := watchStart.Add(time.Minute)
		a.set([]download{{id: "F2", state: "downloading", size: 1000, left: 500}}, grabbed(1, at, "F2", 0))
		f.watchTick(t, a, time.Minute)
		a.list(download{id: "F2", state: "importing", size: 1000})
		a.add(importedEntry(2, at.Add(time.Minute), "F2", 0))
		f.watchTick(t, a, time.Minute)
		film := f.only(t, "F2")
		wantRecordState(t, &film, grablog.Imported)
	})
}

// testFirstRead is TestGrabLog case 20's first read: 212 grabs the history
// ended, one the queue lists and one it does not, plus a web UI attempt the
// read joins.
func testFirstRead(t *testing.T) {
	f, a := startWatch(t, sonarr4Wire, watchStart)
	attempt := f.apply(grablog.Request{Copy: sonarr1, ItemID: seriesItem, GUID: "https://nyaa.si/view/UI", Title: "[Group] Show - UI"})
	f.apply(accepted(attempt))

	from := watchStart.Add(-89 * 24 * time.Hour)
	var history []entry
	for i := range 212 {
		d := fmt.Sprintf("B%d", i)
		date := from.Add(time.Duration(i) * 10 * time.Hour)
		history = append(history, grabbed(2*i+1, date, d, 1), importedEntry(2*i+2, date.Add(time.Hour), d, 1))
	}
	history = append(history,
		grabbed(500, watchStart.Add(-2*time.Hour), "LISTED", 1),
		grabbed(501, watchStart.Add(-time.Hour), "UNLISTED", 1),
		entry{id: 502, date: watchStart.Add(-time.Minute), event: "grabbed", download: "UI", guid: "https://nyaa.si/view/UI", source: "InteractiveSearch", episode: 1},
	)
	a.set([]download{{id: "LISTED", state: "downloading", episodes: []int{1}, size: 1000, left: 900}, {id: "UI", state: "downloading", episodes: []int{1}, size: 1000, left: 900}}, history...)
	read := f.watchTick(t, a, time.Minute)
	if got, want := a.lastAsked(), read.Add(-arrwatch.FirstReadSpan); !got.Equal(want) {
		t.Errorf("the first read asked from %s, want 90 days before its start, %s", got, want)
	}

	b, found := f.backfill(t, "sonarr")
	if !found {
		t.Fatal("the first read wrote no backfill summary")
	}
	var baseline []grablog.Record
	for _, rec := range f.all() {
		if rec.Baseline {
			baseline = append(baseline, rec)
		}
	}
	if len(baseline) != 214 {
		t.Fatalf("the first read left %d baseline records, want 214", len(baseline))
	}
	for i := range baseline {
		if rec := &baseline[i]; rec.Seq != b.Seq || !rec.StateAt.Equal(read) {
			t.Errorf("baseline record %d has seq %d at %s, want the read's seq %d at %s", rec.ID, rec.Seq, rec.StateAt, b.Seq, read)
		}
	}
	top := slices.MaxFunc(baseline, func(x, y grablog.Record) int { return int(x.ID) - int(y.ID) }).ID
	want := arrwatch.Backfill{ReadAt: read, At: read, Oldest: from, Seq: b.Seq, TopID: top, Count: 214}
	if b != want || b.Seq == 0 {
		t.Errorf("backfill = %+v, want %+v", b, want)
	}
	unlisted := f.only(t, "UNLISTED")
	wantRecordState(t, &unlisted, grablog.NeverQueued)
	listedRec := f.only(t, "LISTED")
	wantRecordState(t, &listedRec, grablog.Downloading)
	ui := f.rec(attempt)
	if ui.Baseline || ui.DownloadID != "UI" {
		t.Errorf("the joined attempt is baseline %t with download %q, want an ordinary record of UI", ui.Baseline, ui.DownloadID)
	}

	a.list()
	a.add(importedEntry(600, watchStart.Add(24*time.Hour), "LISTED", 1))
	next := f.watchTick(t, a, 24*time.Hour)
	listedRec = f.only(t, "LISTED")
	wantRecordState(t, &listedRec, grablog.Imported)
	if listedRec.Baseline || listedRec.Seq <= b.Seq || !listedRec.StateAt.Equal(next) {
		t.Errorf("the import left baseline %t, seq %d, state_at %s; want an ordinary record at a new seq above %d at %s",
			listedRec.Baseline, listedRec.Seq, listedRec.StateAt, b.Seq, next)
	}
	still := 0
	for _, rec := range f.all() {
		if rec.Baseline {
			still++
		}
	}
	if still != 213 {
		t.Errorf("%d records keep baseline after the import, want 213", still)
	}
	if after, _ := f.backfill(t, "sonarr"); after != b {
		t.Errorf("the backfill moved to %+v after the import, want %+v", after, b)
	}
}

// testEmptyFirstRead is TestGrabLog case 21: a Radarr whose 90 days hold
// no record.
func testEmptyFirstRead(t *testing.T) {
	f, a := startWatch(t, radarrWire, watchStart)
	read := f.watchTick(t, a, time.Minute)
	b, found := f.backfill(t, "radarr")
	if want := (arrwatch.Backfill{ReadAt: read}); !found || b != want {
		t.Fatalf("backfill = %+v (%t), want %+v", b, found, want)
	}
	f.restart(false)

	f.feedItems["https://nyaa.si/view/RSS"] = "nyaa:RSS"
	grab := f.advance(time.Minute)
	a.set(nil, grabbed(1, grab, "RSS", 0))
	f.tickAt(t, a, grab)
	if got, want := a.lastAsked(), read.Add(-arrwatch.FirstReadSpan); !got.Equal(want) {
		t.Errorf("the tick after the restart asked from %s, want the first read's date %s", got, want)
	}
	if again, _ := f.backfill(t, "radarr"); again != b {
		t.Errorf("the tick after the restart rewrote the backfill to %+v", again)
	}
	rec := f.only(t, "RSS")
	if rec.Baseline || rec.Source != grablog.SourceFeed || rec.FeedItem != "nyaa:RSS" {
		t.Errorf("the RSS grab is baseline %t, source %s, feed item %q; want an ordinary feed record of nyaa:RSS", rec.Baseline, rec.Source, rec.FeedItem)
	}
	wantRecordState(t, &rec, grablog.Grabbed)
	f.watchTick(t, a, grablog.QueueGrace-time.Second)
	rec = f.only(t, "RSS")
	wantRecordState(t, &rec, grablog.Grabbed)
	f.watchTick(t, a, time.Second)
	rec = f.only(t, "RSS")
	wantRecordState(t, &rec, grablog.NeverQueued)
}

// testCopyJoin: a grab joins the one copy of its
// item; of two copies of one series, the one placed on the grab's episode,
// else the one listing the feed item, else none.
func testCopyJoin(t *testing.T) {
	f, a := watchFixture(t, sonarr5Wire, watchStart)
	season := func(n int) view.Judged {
		return view.Judged{Verdict: "have_best", Action: "none", Tier: "best", Scope: view.Scope{Kind: string(wire.ScopeSeason), Season: n}}
	}
	f.putCopy(t, sonarr1, seriesItem, season(1))
	at := watchStart.Add(time.Minute)
	a.set(nil, grabbed(1, at, "J1", 1))
	f.watchTick(t, a, time.Minute)
	if rec := f.only(t, "J1"); rec.Copy != sonarr1 {
		t.Errorf("a grab of the one copy's series joins %v, want %v", rec.Copy, sonarr1)
	}

	two := season(2)
	two.Releases = []view.FeedRelease{{Release: "release-2", Item: "nyaa:J3"}}
	f.putCopy(t, sonarr2, seriesItem, two)
	a.mu.Lock()
	a.episodes = []view.Episode{{Season: 1, Episode: 1}, {Season: 2, Episode: 1}, {Season: 3, Episode: 1}}
	a.mu.Unlock()
	f.feedItems["https://nyaa.si/view/J3"] = "nyaa:J3"
	a.add(grabbed(2, at.Add(time.Minute), "J2", 2), grabbed(3, at.Add(time.Minute), "J3", 3), grabbed(4, at.Add(time.Minute), "J4", 3))
	f.watchTick(t, a, time.Minute)
	if rec := f.only(t, "J2"); rec.Copy != sonarr2 {
		t.Errorf("a grab of season 2's episode joins %v, want the copy placed on it, %v", rec.Copy, sonarr2)
	}
	if rec := f.only(t, "J3"); rec.Copy != sonarr2 || rec.Release != "release-2" || rec.Tier != "best" {
		t.Errorf("a grab of the listed feed item joins %v with release %q tier %q, want %v, release-2, best", rec.Copy, rec.Release, rec.Tier, sonarr2)
	}
	if rec := f.only(t, "J4"); rec.Copy != (view.Key{}) || rec.ItemID != seriesItem {
		t.Errorf("a grab neither copy is placed on or lists joins %v (item %d), want no copy and item %d", rec.Copy, rec.ItemID, seriesItem)
	}
}
