package grablog_test

import (
	"errors"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/cplieger/bolttable"
	"github.com/cplieger/go/slogx/capture"
	"github.com/cplieger/seadex-scout/internal/grablog"
	"github.com/cplieger/seadex-scout/internal/logattr"
	"github.com/cplieger/seadex-scout/internal/store"
)

// bubble runs fn on testing/synctest's clock, which time.Sleep advances.
func bubble(t *testing.T, name string, fn func(t *testing.T, f *fixture)) {
	t.Run(name, func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) { fn(t, openFixture(t)) })
	})
}

func wantState(t *testing.T, f *fixture, id uint64, want grablog.State) {
	t.Helper()
	if got := f.state(id); got != want {
		t.Errorf("record %d is %s, want %s", id, got, want)
	}
}

func TestGrabLog(t *testing.T) {
	t.Run("the generated runs equal the Events table", testGeneratedRuns)
	t.Run("the arr watch's reads", testWatchReads)

	bubble(t, "a refused attempt is never joined by its retry's grab", func(t *testing.T, f *fixture) {
		a := f.apply(request(sonarr1, "g1"))
		f.apply(refused(a))
		b := f.apply(request(sonarr1, "g1"))
		f.apply(accepted(b))
		f.tick(grab(sonarr1, "g1", "H1", 1), grab(sonarr1, "g1", "H1", 2), listed("sonarr", "H1", "downloading"))
		wantState(t, f, a, grablog.Refused)
		wantState(t, f, b, grablog.Downloading)
		if got := f.rec(b).Episodes; !slices.Equal(got, []int{1, 2}) {
			t.Errorf("the retry holds episodes %v, want [1 2]", got)
		}
	})

	bubble(t, "a committed answer wakes the arr watch", func(t *testing.T, f *fixture) {
		woken := func() bool {
			select {
			case <-f.g.Answered():
				return true
			default:
				return false
			}
		}
		a := f.apply(request(sonarr1, "g1"))
		if woken() {
			t.Error("a G1 woke the watch")
		}
		f.apply(accepted(a))
		if !woken() {
			t.Error("a G2 did not wake the watch")
		}
		f.apply(accepted(a))
		if woken() {
			t.Error("a second answer of one attempt, which changes nothing, woke the watch")
		}
		b, c := f.apply(request(sonarr1, "g2")), f.apply(request(sonarr2, "g3"))
		f.apply(refused(b))
		f.apply(doubt(c))
		if !woken() {
			t.Error("a G3 and a G4 did not wake the watch")
		}
		if woken() {
			t.Error("two answers left two wake-ups, want one pending")
		}
		d := f.apply(request(radarr3, "g4"))
		err := f.st.Write(t.Context(), opTick, func(tx *store.Tx) error {
			if _, err := f.g.Apply(tx, accepted(d)); err != nil {
				return err
			}
			return errors.New("rolled back")
		})
		if err == nil {
			t.Fatal("the rolled-back write committed")
		}
		if woken() {
			t.Error("a G2 whose write rolled back woke the watch")
		}
		wantState(t, f, d, grablog.Sending)
	})

	bubble(t, "a new grab of an imported torrent is its own record", func(t *testing.T, f *fixture) {
		a := f.apply(request(radarr3, "g1"))
		f.apply(accepted(a))
		f.tick(grab(radarr3, "g1", "H1", 0))
		f.tick(imported("radarr", "H1", 0))
		wantState(t, f, a, grablog.Imported)
		before := f.rec(a)
		b := f.apply(request(radarr3, "g1"))
		f.apply(accepted(b))
		f.tick(grab(radarr3, "g1", "H1", 0), listed("radarr", "H1", "downloading"))
		wantState(t, f, b, grablog.Downloading)
		f.tick(imported("radarr", "H1", 0))
		wantState(t, f, b, grablog.Imported)
		if after := f.rec(a); fmt.Sprint(after) != fmt.Sprint(before) {
			t.Errorf("the imported record changed:\n%+v\n%+v", before, after)
		}
	})

	bubble(t, "a grab of a refused attempt's guid is a new feed record", func(t *testing.T, f *fixture) {
		a := f.apply(request(sonarr1, "g1"))
		f.apply(refused(a))
		before := f.rec(a)
		g := grab(sonarr1, "g1", "H1", 1)
		g.FeedItem = "item-1"
		f.tick(g)
		if after := f.rec(a); fmt.Sprint(after) != fmt.Sprint(before) {
			t.Errorf("the refused attempt changed:\n%+v\n%+v", before, after)
		}
		recs := f.copyRecords(sonarr1)
		if len(recs) != 2 || recs[0].Source != grablog.SourceFeed || grablog.StateOf(&recs[0]) != grablog.Grabbed {
			t.Errorf("the copy's records = %+v, want a new grabbed feed record above the attempt", recs)
		}
	})

	bubble(t, "a doubt holds until the call window or the grab", func(t *testing.T, f *fixture) {
		start := time.Now()
		a := f.apply(request(sonarr1, "g1"))
		time.Sleep(time.Minute)
		f.apply(doubt(a))
		time.Sleep(30 * time.Second)
		if got := guardState(f.guard(sonarr1)); got != grablog.Unconfirmed {
			t.Errorf("Guard at t+90s refuses with %q, want unconfirmed", got)
		}
		time.Sleep(time.Until(start.Add(grablog.CallWindow - time.Second)))
		f.apply(window("sonarr"))
		wantState(t, f, a, grablog.Unconfirmed)
		time.Sleep(time.Second)
		f.apply(window("sonarr"))
		wantState(t, f, a, grablog.NotSeen)
		if err := f.guard(sonarr1); err != nil {
			t.Errorf("Guard after not_seen = %v, want none", err)
		}
	})

	bubble(t, "a doubt whose grab shows at t+25min is grabbed", func(t *testing.T, f *fixture) {
		a := f.apply(request(sonarr1, "g1"))
		time.Sleep(time.Minute)
		f.apply(doubt(a))
		time.Sleep(9 * time.Minute)
		f.apply(window("sonarr"))
		wantState(t, f, a, grablog.Unconfirmed)
		time.Sleep(15 * time.Minute)
		f.tick(grab(sonarr1, "g1", "H1", 1), window("sonarr"))
		wantState(t, f, a, grablog.Grabbed)
	})

	bubble(t, "an unconfirmed attempt with no good read stays in progress", func(t *testing.T, f *fixture) {
		a := f.apply(request(sonarr1, "g1"))
		f.apply(doubt(a))
		time.Sleep(32 * time.Minute)
		if got := guardState(f.guard(sonarr1)); got != grablog.Unconfirmed {
			t.Errorf("Guard at t+32min with no read refuses with %q, want unconfirmed", got)
		}
	})

	bubble(t, "an older record in progress speaks for the copy over a newer ended one", func(t *testing.T, f *fixture) {
		a := f.apply(request(sonarr1, "g1"))
		f.apply(accepted(a))
		f.tick(grab(sonarr1, "g1", "H1", 1), listed("sonarr", "H1", "downloading"))
		f.tick(queue("sonarr"))
		wantState(t, f, a, grablog.NotInQueue)
		time.Sleep(time.Minute)
		f.tick(grab(sonarr1, "g2", "H2", 2), grablog.HistoryEnd{Date: time.Now(), Arr: "sonarr", DownloadID: "H2", End: grablog.EndFailed})
		f.tick(listed("sonarr", "H1", "downloading"))
		if cur, _ := f.current(sonarr1); cur.ID != a {
			t.Errorf("Current = record %d, want the older one in progress, %d", cur.ID, a)
		}
		if got := guardState(f.guard(sonarr1)); got != grablog.Downloading {
			t.Errorf("Guard refuses with %q, want downloading", got)
		}
		f.tick(queue("sonarr"))
		cur, found := f.current(sonarr1)
		if !found || cur.ID == a || grablog.StateOf(&cur) != grablog.Failed {
			t.Errorf("Current with nothing in progress = %+v, want the newest record, failed", cur)
		}
	})

	bubble(t, "an older record in progress speaks for the feed item over a newer ended one", func(t *testing.T, f *fixture) {
		const item = "item-1"
		ra := request(sonarr1, "g1")
		ra.FeedItem = item
		a := f.apply(ra)
		f.apply(accepted(a))
		f.tick(grab(sonarr1, "g1", "H1", 1), listed("sonarr", "H1", "downloading"))
		f.tick(queue("sonarr"))
		time.Sleep(time.Minute)
		gb := grab(sonarr1, "g2", "H2", 2)
		gb.FeedItem = item
		f.tick(gb, grablog.HistoryEnd{Date: time.Now(), Arr: "sonarr", DownloadID: "H2", End: grablog.EndFailed})
		b := f.newest(sonarr1).ID
		time.Sleep(time.Minute)
		gr := grab(radarr3, "g3", "H3", 0)
		gr.FeedItem = item
		f.tick(gr, listed("radarr", "H3", "downloading"))
		f.tick(listed("sonarr", "H1", "downloading"))
		if cur, _ := f.currentForItem(item, "sonarr"); cur.ID != a {
			t.Errorf("CurrentForItem = record %d, want the older one in progress, %d", cur.ID, a)
		}
		if got := f.itemRecords(item, "sonarr"); len(got) != 2 || got[0] != b || got[1] != a {
			t.Errorf("ByItem = records %v, want [%d %d], newest first and none of radarr's", got, b, a)
		}
		f.tick(queue("sonarr"))
		if cur, found := f.currentForItem(item, "sonarr"); !found || cur.ID != b {
			t.Errorf("CurrentForItem with nothing in progress = record %d (found %t), want the newest, %d", cur.ID, found, b)
		}
	})

	bubble(t, "an attempt and its grab are one record whichever commits first", func(t *testing.T, f *fixture) {
		a := f.apply(request(sonarr1, "g1"))
		f.apply(accepted(a))
		f.tick(grab(sonarr1, "g1", "H1", 1))
		b := f.apply(request(sonarr2, "g2"))
		f.tick(grab(sonarr2, "g2", "H2", 1))
		f.apply(accepted(b))
		for _, k := range []struct {
			id  uint64
			key string
		}{{a, "sonarr1"}, {b, "sonarr2"}} {
			wantState(t, f, k.id, grablog.Grabbed)
			if r := f.rec(k.id); r.Answer.Code != grablog.AnswerGrabbed || r.DownloadID == "" {
				t.Errorf("%s's record = %+v, want the answer and the grab on it", k.key, r)
			}
		}
		if n := len(f.all()); n != 2 {
			t.Errorf("the log holds %d records, want 2", n)
		}
	})

	bubble(t, "the queue moves a grab out of progress and back", func(t *testing.T, f *fixture) {
		rec := capture.Default(t)
		f.tick(grab(sonarr1, "g1", "H1", 1), listed("sonarr", "H1", "downloading"))
		id := f.newest(sonarr1).ID
		f.tick(queue("sonarr"))
		wantState(t, f, id, grablog.NotInQueue)
		if err := f.guard(sonarr1); err != nil {
			t.Errorf("Guard on not_in_queue = %v, want none", err)
		}
		f.tick(listed("sonarr", "H1", "importBlocked"))
		wantState(t, f, id, grablog.ImportBlocked)

		seen := time.Now()
		f.tick(grab(radarr3, "g3", "H3", 0))
		film := f.newest(radarr3).ID
		time.Sleep(grablog.QueueGrace - time.Second)
		f.tick(queue("radarr"))
		wantState(t, f, film, grablog.Grabbed)
		time.Sleep(time.Until(seen.Add(grablog.QueueGrace)))
		f.tick(queue("radarr"))
		wantState(t, f, film, grablog.NeverQueued)
		if err := f.guard(radarr3); err != nil {
			t.Errorf("Guard on never_queued = %v, want none", err)
		}
		f.tick(queue("sonarr"))
		before := rec.Len()
		f.tick(queue("sonarr"), queue("radarr"))
		if rec.Len() != before {
			t.Errorf("a queue read over not_in_queue and never_queued rows logged %v", rec.Messages()[before:])
		}
		f.tick(listed("radarr", "H3", "downloading"))
		wantState(t, f, film, grablog.Downloading)
	})

	bubble(t, "an import between the reads ends the record in that tick", func(t *testing.T, f *fixture) {
		f.tick(grab(sonarr1, "g1", "H1", 1), listed("sonarr", "H1", "downloading"))
		f.tick(grab(sonarr2, "g2", "H2", 1), listed("sonarr", "H1", "downloading"), listed("sonarr", "H2", "downloading"))
		// The queue read listed H1, then the history read returned its import.
		f.tick(imported("sonarr", "H1", 1), listed("sonarr", "H1", "downloading"), queue("sonarr", "H1"))
		// H2 imported before the queue read, which no longer listed it.
		f.tick(imported("sonarr", "H2", 1), queue("sonarr"))
		for _, r := range f.all() {
			if s := grablog.StateOf(&r); s != grablog.Imported {
				t.Errorf("record %d (%s) is %s, want imported", r.ID, r.DownloadID, s)
			}
		}
	})

	bubble(t, "the answer's may-have-run bit picks G3 or G4", func(t *testing.T, f *fixture) {
		a := f.apply(request(sonarr1, "g1"))
		temp := doubt(a)
		temp.Answer.Failure.MayHaveRun = false
		f.apply(temp)
		wantState(t, f, a, grablog.Refused)
		b := f.apply(request(sonarr2, "g2"))
		f.apply(doubt(b))
		wantState(t, f, b, grablog.Unconfirmed)
	})

	bubble(t, "a grab the arr made on its own never joins an open attempt", func(t *testing.T, f *fixture) {
		a := f.apply(request(sonarr1, "g1"))
		f.apply(doubt(a))
		rss := grab(sonarr1, "g1", "H1", 1)
		rss.Origin, rss.FeedItem = grablog.OriginAutomatic, "item-1"
		f.tick(rss)
		wantState(t, f, a, grablog.Unconfirmed)
		recs := f.all()
		if len(recs) != 2 || recs[1].Source != grablog.SourceFeed || recs[1].DownloadID != "H1" {
			t.Fatalf("records %+v, want the attempt and a feed record of H1", recs)
		}
		picked := grab(sonarr1, "g1", "H2", 1)
		picked.Origin = grablog.OriginInteractive
		f.tick(picked)
		if got := f.rec(a).DownloadID; got != "H2" {
			t.Errorf("the attempt holds download %q, want the interactive grab H2", got)
		}
		b := f.apply(request(sonarr2, "g2"))
		f.apply(doubt(b))
		f.tick(grab(sonarr2, "g2", "H3", 1))
		if got := f.rec(b).DownloadID; got != "H3" {
			t.Errorf("an origin-less grab left the attempt with download %q, want H3", got)
		}
	})

	bubble(t, "a grab with no download id is untracked", func(t *testing.T, f *fixture) {
		a := f.apply(request(sonarr1, "g1"))
		f.apply(accepted(a))
		f.tick(grab(sonarr1, "g1", "", 1))
		wantState(t, f, a, grablog.Untracked)
		if err := f.guard(sonarr1); err != nil {
			t.Errorf("Guard on untracked = %v, want none", err)
		}
		time.Sleep(time.Second)
		f.tick(grab(sonarr1, "g1", "", 2))
		if got := f.rec(a).Episodes; !slices.Equal(got, []int{1, 2}) {
			t.Errorf("the untracked grab holds %v, want the second episode's record on it", got)
		}
		feed := grab(radarr3, "g3", "", 0)
		feed.FeedItem = "item-3"
		f.tick(feed)
		fid := f.newest(radarr3).ID
		wantState(t, f, fid, grablog.Untracked)
		f.tick(imported("radarr", "Blackhole_ab12", 0))
		wantState(t, f, fid, grablog.Untracked)
		time.Sleep(time.Hour)
		f.tick(grab(sonarr1, "g1", "", 3))
		if n := len(f.copyRecords(sonarr1)); n != 2 {
			t.Errorf("the copy holds %d records after the same guid an hour later, want 2", n)
		}
	})

	bubble(t, "a partial import holds at its step and leaves the queue as not_in_queue", func(t *testing.T, f *fixture) {
		pack := make([]grablog.Delta, 0, 16)
		for e := 1; e <= 16; e++ {
			pack = append(pack, grab(sonarr1, "g1", "H1", e))
		}
		f.tick(pack...)
		id := f.newest(sonarr1).ID
		ends := make([]grablog.Delta, 0, 15)
		for e := 1; e <= 14; e++ {
			ends = append(ends, imported("sonarr", "H1", e))
		}
		blocked := listed("sonarr", "H1", "importBlocked")
		blocked.Messages = []string{"One or more episodes expected in this release were not imported or missing from the release"}
		f.tick(append(ends, blocked)...)
		wantState(t, f, id, grablog.ImportBlocked)
		r := f.rec(id)
		if e, i := grablog.Counts(&r); e != 16 || i != 14 || len(r.StepMessage) != 1 {
			t.Errorf("import_blocked counts %d of %d with messages %v, want 14 of 16 and the arr's message", i, e, r.StepMessage)
		}
		f.tick(queue("sonarr"))
		wantState(t, f, id, grablog.NotInQueue)
		r = f.rec(id)
		if e, i := grablog.Counts(&r); e != 16 || i != 14 {
			t.Errorf("not_in_queue counts %d of %d, want 14 of 16", i, e)
		}
		if err := f.guard(sonarr1); err != nil {
			t.Errorf("Guard on not_in_queue = %v, want none", err)
		}
		f.tick(imported("sonarr", "H1", 15))
		wantState(t, f, id, grablog.NotInQueue)
		f.tick(imported("sonarr", "H1", 16))
		wantState(t, f, id, grablog.Imported)
	})

	for _, end := range []struct {
		name  string
		setup func(f *fixture)
	}{
		{"not_in_queue", func(f *fixture) {
			f.tick(listed("sonarr", "H1", "downloading"))
			f.tick(queue("sonarr"))
		}},
		{"download_failed", func(f *fixture) { f.tick(listed("sonarr", "H1", "failed")) }},
	} {
		bubble(t, "a later grab of a "+end.name+" download replaces the record", func(t *testing.T, f *fixture) {
			f.tick(grab(sonarr1, "g1", "H1", 1))
			old := f.newest(sonarr1).ID
			end.setup(f)
			rss := grab(sonarr1, "g9", "H1", 1)
			rss.FeedItem = "item-9"
			f.tick(rss)
			recs := f.copyRecords(sonarr1)
			if len(recs) != 2 {
				t.Fatalf("the copy holds %d records, want 2", len(recs))
			}
			wantState(t, f, old, grablog.Replaced)
			wantState(t, f, recs[0].ID, grablog.Grabbed)
			f.tick(listed("sonarr", "H1", "downloading"))
			wantState(t, f, recs[0].ID, grablog.Downloading)
			wantState(t, f, old, grablog.Replaced)
		})
	}

	bubble(t, "the queue grace runs from the tick that joined a late grab", func(t *testing.T, f *fixture) {
		a := f.apply(request(sonarr1, "g1"))
		f.apply(doubt(a))
		time.Sleep(20 * time.Minute)
		joined := time.Now()
		f.tick(grab(sonarr1, "g1", "H1", 1), queue("sonarr"))
		wantState(t, f, a, grablog.Grabbed)
		if got := f.rec(a).DownloadSeenAt; !got.Equal(joined) {
			t.Errorf("download_seen_at = %v, want the joining tick's start %v", got, joined)
		}
		time.Sleep(grablog.QueueGrace - time.Second)
		f.tick(queue("sonarr"))
		if got := guardState(f.guard(sonarr1)); got != grablog.Grabbed {
			t.Errorf("Guard inside the grace refuses with %q, want grabbed", got)
		}
		time.Sleep(time.Second)
		f.tick(queue("sonarr"))
		wantState(t, f, a, grablog.NeverQueued)
	})

	for _, download := range []string{"H1", ""} {
		bubble(t, fmt.Sprintf("two copies' attempts of one guid share one grab (download id %q)", download), func(t *testing.T, f *fixture) {
			older := f.apply(request(sonarr1, "g1"))
			younger := f.apply(request(sonarr2, "g1"))
			f.apply(doubt(older))
			f.apply(doubt(younger))
			second := grab(sonarr1, "g1", download, 2)
			second.Date = second.Date.Add(time.Second)
			f.tick(grab(sonarr1, "g1", download, 1), second)
			want := grablog.Grabbed
			if download == "" {
				want = grablog.Untracked
			}
			wantState(t, f, older, want)
			if got := f.rec(older).Episodes; !slices.Equal(got, []int{1, 2}) {
				t.Errorf("the older attempt holds %v, want both episodes", got)
			}
			wantState(t, f, younger, grablog.Unconfirmed)
			if download != "" {
				var live map[string][]uint64
				f.view(func(r *bolttable.ReadTx) (err error) { live, err = f.g.LiveDownloads(r); return err })
				if got := live["sonarr/H1"]; len(got) != 1 {
					t.Errorf("(sonarr, H1) has live rows %v, want one", got)
				}
			}
			time.Sleep(grablog.CallWindow)
			f.tick(window("sonarr"))
			wantState(t, f, younger, grablog.NotSeen)
		})
	}

	bubble(t, "a pack's import records end it once whether in one tick or two", func(t *testing.T, f *fixture) {
		pack := make([]grablog.Delta, 0, 16)
		for e := 1; e <= 16; e++ {
			pack = append(pack, grab(sonarr1, "g1", "H1", e), grab(sonarr2, "g2", "H2", e))
		}
		f.tick(pack...)
		one := make([]grablog.Delta, 0, 17)
		for e := 1; e <= 16; e++ {
			one = append(one, imported("sonarr", "H1", e))
		}
		f.tick(append(one, queue("sonarr", "H2"))...)
		r := f.newest(sonarr1)
		if s := grablog.StateOf(&r); s != grablog.Imported || len(r.ImportedEpisodes) != 16 {
			t.Errorf("the one-tick pack is %s with %d imported, want imported with 16", s, len(r.ImportedEpisodes))
		}
		if e, i := grablog.Counts(&r); e != i {
			t.Errorf("imported_count %d, episode_count %d, want equal", i, e)
		}
		for half := range 2 {
			ds := []grablog.Delta{}
			for e := 1 + 8*half; e <= 8+8*half; e++ {
				ds = append(ds, imported("sonarr", "H2", e))
			}
			f.tick(append(ds, listed("sonarr", "H2", "importing"))...)
		}
		r = f.newest(sonarr2)
		if s := grablog.StateOf(&r); s != grablog.Imported || len(r.ImportedEpisodes) != 16 {
			t.Errorf("the two-tick pack is %s with %d imported, want imported with 16", s, len(r.ImportedEpisodes))
		}
	})

	bubble(t, "a film's one import record ends its grab", func(t *testing.T, f *fixture) {
		f.tick(grab(radarr3, "g3", "H3", 0))
		f.tick(imported("radarr", "H3", 0), queue("radarr"))
		r := f.newest(radarr3)
		if s := grablog.StateOf(&r); s != grablog.Imported {
			t.Errorf("the film is %s, want imported", s)
		}
		if e, i := grablog.Counts(&r); e != 1 || i != 1 {
			t.Errorf("the film counts %d of %d, want 1 of 1", i, e)
		}
	})

	bubble(t, "Sonarr's count branch finishes a pack mapped outside its set", func(t *testing.T, f *fixture) {
		var ds []grablog.Delta
		for e := 1; e <= 12; e++ {
			ds = append(ds, grab(sonarr1, "g1", "H1", e), grab(sonarr2, "g2", "H2", e))
		}
		f.tick(ds...)
		ds = ds[:0]
		for e := 1; e <= 11; e++ {
			ds = append(ds, imported("sonarr", "H1", e))
		}
		f.tick(append(ds, imported("sonarr", "H1", 99))...)
		r := f.newest(sonarr1)
		if s := grablog.StateOf(&r); s != grablog.Imported {
			t.Errorf("12 imports, 11 in the set: %s, want imported", s)
		}
		if _, i := grablog.Counts(&r); i != 11 {
			t.Errorf("imported_count = %d, want 11", i)
		}
		ds = ds[:0]
		for e := 1; e <= 10; e++ {
			ds = append(ds, imported("sonarr", "H2", e))
		}
		f.tick(append(ds, imported("sonarr", "H2", 99), listed("sonarr", "H2", "importBlocked"))...)
		r = f.newest(sonarr2)
		if s := grablog.StateOf(&r); s != grablog.ImportBlocked {
			t.Errorf("11 imports, 10 in the set: %s, want import_blocked", s)
		}
		f.tick(queue("sonarr"))
		r = f.newest(sonarr2)
		if e, i := grablog.Counts(&r); grablog.StateOf(&r) != grablog.NotInQueue || e != 12 || i != 10 {
			t.Errorf("after the queue drop: %s, %d of %d; want not_in_queue, 10 of 12", grablog.StateOf(&r), i, e)
		}
	})

	bubble(t, "a first read's records are baseline until their state changes", func(t *testing.T, f *fixture) {
		attempt := f.apply(request(radarr3, "web"))
		f.apply(accepted(attempt))
		time.Sleep(time.Hour)
		read := time.Now()
		ds := []grablog.Delta{}
		web := grab(radarr3, "web", "HW", 0)
		web.FirstRead = true
		ds = append(ds, web)
		for i := range 214 {
			g := grab(radarr3, fmt.Sprintf("g%d", i), fmt.Sprintf("H%d", i), 0)
			g.Date = read.Add(-time.Duration(i) * time.Hour)
			g.FirstRead = true
			ds = append(ds, g)
		}
		for i := 2; i < 214; i++ {
			end := imported("radarr", fmt.Sprintf("H%d", i), 0)
			end.FirstRead = true
			ds = append(ds, end)
		}
		down := listed("radarr", "H0", "downloading")
		down.FirstRead = true
		ds = append(ds, down, grablog.QueueRead{Start: read, Arr: "radarr", Listed: []string{"H0"}, FirstRead: true})
		f.tick(ds...)

		var seq uint64
		baseline := 0
		for _, r := range f.all() {
			if r.ID == attempt {
				if r.Baseline {
					t.Errorf("the joined web UI attempt is baseline")
				}
				continue
			}
			baseline++
			if !r.Baseline || (seq != 0 && r.Seq != seq) {
				t.Errorf("record %d: baseline %v at seq %d, want baseline at the read's one seq %d", r.ID, r.Baseline, r.Seq, seq)
			}
			seq = r.Seq
			want := grablog.Imported
			switch r.DownloadID {
			case "H0":
				want = grablog.Downloading
			case "H1":
				want = grablog.NeverQueued
			}
			if s := grablog.StateOf(&r); s != want {
				t.Errorf("first-read record %s is %s, want %s", r.DownloadID, s, want)
			}
		}
		if baseline != 214 {
			t.Errorf("%d baseline records, want 214", baseline)
		}

		time.Sleep(24 * time.Hour)
		f.tick(imported("radarr", "H0", 0))
		next := time.Now()
		for _, r := range f.all() {
			switch {
			case r.DownloadID == "H0":
				if r.Baseline || r.Seq == seq || !r.StateAt.Equal(next) || grablog.StateOf(&r) != grablog.Imported {
					t.Errorf("the next day's import: baseline %v, seq %d, state_at %v; want cleared, a new seq, %v", r.Baseline, r.Seq, r.StateAt, next)
				}
			case r.ID != attempt && !r.Baseline:
				t.Errorf("record %d lost baseline with no change of its own", r.ID)
			}
		}

		time.Sleep(grablog.Kept - 24*time.Hour)
		if f.prune(time.Now()) {
			t.Error("the prune reports more after removing 215 records")
		}
		if n := len(f.all()); n != 0 {
			t.Errorf("%d records remain 365 days after the read, want none", n)
		}
		f.tick(grab(radarr3, "new", "HN", 0))
		if r := f.all(); len(r) != 1 || r[0].Baseline {
			t.Errorf("the next grab = %+v, want one ordinary record", r)
		}
	})

	bubble(t, "a prune removes at most 1,000 records per transaction", func(t *testing.T, f *fixture) {
		ds := make([]grablog.Delta, 0, 2500)
		for i := range 2500 {
			g := grab(radarr3, fmt.Sprintf("g%d", i), fmt.Sprintf("H%d", i), 0)
			g.FirstRead = true
			ds = append(ds, g)
		}
		f.tick(ds...)
		time.Sleep(grablog.Kept)
		for i, want := range []struct {
			left int
			more bool
		}{{1500, true}, {500, true}, {0, false}} {
			more := f.prune(time.Now())
			if n := len(f.all()); n != want.left || more != want.more {
				t.Errorf("after prune %d: %d left, more %v; want %d, %v", i+1, n, more, want.left, want.more)
			}
		}
	})

	bubble(t, "an ordinary feed grab gets the queue grace", func(t *testing.T, f *fixture) {
		g := grab(radarr3, "g3", "H3", 0)
		g.FeedItem = "item-3"
		f.tick(g)
		r := f.newest(radarr3)
		if r.Baseline || r.Source != grablog.SourceFeed {
			t.Errorf("the RSS grab = %+v, want an ordinary feed record", r)
		}
		f.tick(queue("radarr"))
		wantState(t, f, r.ID, grablog.Grabbed)
		time.Sleep(grablog.QueueGrace)
		f.tick(queue("radarr"))
		wantState(t, f, r.ID, grablog.NeverQueued)
	})

	bubble(t, "a reopen rebuilds arr.grab_open from the log", func(t *testing.T, f *fixture) {
		a := f.apply(request(sonarr1, "g1"))
		f.apply(accepted(a))
		f.tick(grab(sonarr1, "g1", "H1", 1), listed("sonarr", "H1", "downloading"))
		b := f.apply(request(sonarr2, "g2"))
		c := f.apply(request(radarr3, "g3"))
		f.apply(refused(c))
		err := f.st.Write(t.Context(), opTick, func(tx *store.Tx) error {
			if err := f.g.CorruptOpen(tx, a, grablog.NotInQueue); err != nil {
				return err
			}
			return f.g.CorruptOpen(tx, c, grablog.Sending)
		})
		if err != nil {
			t.Fatal(err)
		}
		if len(f.drift()) != 2 {
			t.Fatalf("the corrupted rows show drift %v, want 2 entries", f.drift())
		}
		for _, reset := range []bool{false, true} {
			f.restart(reset)
			if d := f.drift(); len(d) != 0 {
				t.Errorf("after a reopen (arr reset %v): %v", reset, d)
			}
		}
		wantState(t, f, a, grablog.Downloading)
		wantState(t, f, b, grablog.Unconfirmed)
		if got := guardState(f.guard(sonarr1)); got != grablog.Downloading {
			t.Errorf("Guard after the reopens refuses with %q, want downloading", got)
		}
	})

	bubble(t, "a write that keeps the state stamps neither seq nor state_at", func(t *testing.T, f *fixture) {
		a := f.apply(request(sonarr1, "g1"))
		f.tick(grab(sonarr1, "g1", "H1", 1))
		joined := f.rec(a)
		time.Sleep(time.Minute)
		f.apply(accepted(a))
		f.tick(grab(sonarr1, "g1", "H1", 2))
		f.tick(imported("sonarr", "H1", 1))
		f.tick(listed("sonarr", "H1", "importBlocked"))
		moved := f.rec(a)
		blocked := listed("sonarr", "H1", "importBlocked")
		blocked.Messages = []string{"another message"}
		blocked.SizeLeft = 100
		time.Sleep(time.Minute)
		f.tick(blocked)
		r := f.rec(a)
		if r.Seq != moved.Seq || !r.StateAt.Equal(moved.StateAt) || moved.Seq == joined.Seq {
			t.Errorf("seq %d→%d→%d, state_at %v→%v; want only the step change to move them", joined.Seq, moved.Seq, r.Seq, moved.StateAt, r.StateAt)
		}
		if r.Answer.Code != grablog.AnswerGrabbed || !slices.Equal(r.Episodes, []int{1, 2}) || len(r.StepMessage) != 1 {
			t.Errorf("the unchanged-state writes did not land: %+v", r)
		}
		if pct, _ := f.progress(a); pct != 90 {
			t.Errorf("progress = %d, want 90", pct)
		}
	})

	bubble(t, "the percentage follows the queue and goes with the record", func(t *testing.T, f *fixture) {
		f.tick(grab(sonarr1, "g1", "H1", 1), grab(sonarr2, "g2", "H2", 1))
		one, two := f.newest(sonarr1).ID, f.newest(sonarr2).ID
		empty := listed("sonarr", "H2", "downloading")
		empty.Size = 0
		f.tick(grablog.Listed{Arr: "sonarr", DownloadID: "H1", Tracked: "downloading", Size: 3, SizeLeft: 2}, empty)
		if pct, found := f.progress(one); !found || pct != 33 {
			t.Errorf("1 of 3 bytes = %d %%, want 33 (rounded down)", pct)
		}
		if _, found := f.progress(two); found {
			t.Error("a size of 0 wrote a percentage")
		}
		f.tick(queue("sonarr", "H2"))
		if _, found := f.progress(one); found {
			t.Error("G9 kept the percentage")
		}
		f.tick(listed("sonarr", "H2", "downloading"))
		f.tick(imported("sonarr", "H2", 1))
		if _, found := f.progress(two); found {
			t.Error("G7 kept the percentage")
		}
		f.tick(listed("sonarr", "H1", "downloading"))
		time.Sleep(grablog.Kept)
		f.prune(time.Now())
		if _, found := f.progress(one); found {
			t.Error("G12 kept the percentage")
		}
	})

	bubble(t, "a delta from a state its event does not name changes nothing", func(t *testing.T, f *fixture) {
		rec := capture.Default(t)
		a := f.apply(request(sonarr1, "g1"))
		f.apply(refused(a))
		before := f.rec(a)
		f.apply(accepted(a))
		if after := f.rec(a); fmt.Sprint(after) != fmt.Sprint(before) {
			t.Errorf("a second answer changed the record:\n%+v\n%+v", before, after)
		}
		if n := rec.CountLevel(slog.LevelWarn, "grab delta from a state its event does not name"); n != 1 {
			t.Errorf("WARN lines = %d, want 1: %v", n, rec.Messages())
		}
		f.tick(grab(sonarr1, "g2", "H2", 1))
		f.tick(listed("sonarr", "H2", "paused"), listed("sonarr", "H2", "paused"))
		if n := rec.CountLevel(slog.LevelWarn, "grab queue state unknown"); n != 1 {
			t.Errorf("WARN lines for an unknown queue state = %d, want 1 per value per process", n)
		}
	})

	bubble(t, "a refused answer's line is WARN, any other answer's INFO", func(t *testing.T, f *fixture) {
		rec := capture.Default(t)
		f.apply(refused(f.apply(request(sonarr1, "g1"))))
		f.apply(accepted(f.apply(request(sonarr2, "g2"))))
		f.apply(doubt(f.apply(request(radarr3, "g3"))))
		if n := rec.CountLevel(slog.LevelWarn, "grab answered"); n != 1 {
			t.Errorf("WARN grab answered lines = %d, want 1 (the refusal): %v", n, rec.Messages())
		}
		if n := rec.CountLevel(slog.LevelInfo, "grab answered"); n != 2 {
			t.Errorf("INFO grab answered lines = %d, want 2 (the accepted and the doubtful answer): %v", n, rec.Messages())
		}
	})

	bubble(t, "the arr's text on a grab's lines is capped", func(t *testing.T, f *fixture) {
		rec := capture.Default(t)
		long := strings.Repeat("x", 2*logattr.MaxBytes)
		limit := logattr.MaxBytes + len(logattr.TruncMarker)
		g := grab(sonarr1, "g1", "H1", 1)
		g.Title, g.Indexer = long, long
		f.tick(g, listed("sonarr", "H1", long))
		for _, a := range []struct {
			msg capture.Message
			key capture.AttrName
		}{
			{"grab state", "title"},
			{"grab state", "indexer"},
			{"grab queue state unknown", "tracked_download_state"},
		} {
			got, ok := rec.AttrValueExact(a.msg, a.key)
			if !ok || len(got) > limit || !strings.HasSuffix(got, logattr.TruncMarker) {
				t.Errorf("%s %s = %d bytes (logged %t), want at most %d ending %q", a.msg, a.key, len(got), ok, limit, logattr.TruncMarker)
			}
		}
	})

	t.Run("the wire's states are grablog's", func(t *testing.T) {
		var got []string
		for _, s := range grablog.States() {
			got = append(got, string(s))
		}
		want := wireConstants(t, "GrabState")
		slices.Sort(got)
		slices.Sort(want)
		if !slices.Equal(got, want) {
			t.Errorf("grablog's states %v, the wire's GrabState %v", got, want)
		}
	})
}

// wireConstants reads internal/wire's source for the values of the
// constants declared with type typ.
func wireConstants(t *testing.T, typ string) []string {
	t.Helper()
	dir := filepath.Join("..", "wire")
	files, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, e := range files {
		if filepath.Ext(e.Name()) != ".go" || strings.HasSuffix(e.Name(), "_test.go") {
			continue
		}
		f, err := parser.ParseFile(token.NewFileSet(), filepath.Join(dir, e.Name()), nil, 0)
		if err != nil {
			t.Fatal(err)
		}
		ast.Inspect(f, func(n ast.Node) bool {
			vs, ok := n.(*ast.ValueSpec)
			if !ok {
				return true
			}
			if id, ok := vs.Type.(*ast.Ident); !ok || id.Name != typ {
				return true
			}
			for _, v := range vs.Values {
				if lit, ok := v.(*ast.BasicLit); ok && lit.Kind == token.STRING {
					s, _ := strconv.Unquote(lit.Value)
					out = append(out, s)
				}
			}
			return true
		})
	}
	return out
}
