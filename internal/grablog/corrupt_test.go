package grablog_test

import (
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/cplieger/bolttable"
	"github.com/cplieger/go/slogx/capture"
	"github.com/cplieger/seadex-scout/internal/grablog"
	"github.com/cplieger/seadex-scout/internal/store"
	"github.com/cplieger/seadex-scout/internal/view"
)

const corruptLine = "grab record does not decode"

func corruptRequest(k view.Key, guid string) grablog.Request {
	r := request(k, guid)
	r.Title = corruptTitle
	return r
}

func corruptGrab(k view.Key, guid, download string, episode int) grablog.HistoryGrab {
	g := grab(k, guid, download, episode)
	g.Title = corruptTitle
	return g
}

func wantCorrupt(t *testing.T, what string, err error) {
	t.Helper()
	if !errors.Is(err, bolttable.ErrCorrupt) || !strings.Contains(err.Error(), "grabs.log") {
		t.Errorf("%s = %v, want ErrCorrupt naming grabs.log", what, err)
	}
}

func ids(recs []grablog.Record) []uint64 {
	out := make([]uint64, 0, len(recs))
	for i := range recs {
		out = append(out, recs[i].ID)
	}
	return out
}

// TestCorruptRecord plants a grabs.log record that does not decode beside
// readable ones and runs each grablog walk over many records across it:
// every walk completes over the readable records, a by-id read of the
// corrupt record still fails naming the table, and the process logs one
// ERROR for it. Each row names the walk it runs.
func TestCorruptRecord(t *testing.T) {
	for _, c := range []struct {
		name string
		run  func(t *testing.T, f *fixture)
	}{
		{"RebuildOpen", func(t *testing.T, f *fixture) {
			f.apply(corruptRequest(sonarr1, "c"))
			f.apply(refused(f.apply(request(sonarr1, "newer"))))
			r := f.apply(request(sonarr2, "r"))
			f.apply(refused(r))
			err := f.st.Write(t.Context(), opTick, func(tx *store.Tx) error { return f.g.CorruptOpen(tx, r, grablog.Sending) })
			if err != nil {
				t.Fatal(err)
			}
			f.corrupt()
			var sets map[string][]uint64
			f.view(func(rd *bolttable.ReadTx) (err error) { sets, err = f.g.OpenSets(rd); return err })
			for name, held := range sets {
				if slices.Contains(held, r) {
					t.Errorf("the ended record's stale row is still in %s after the start", name)
				}
			}
			var gerr error
			f.view(func(rd *bolttable.ReadTx) error { gerr = f.g.Guard(rd, sonarr1); return nil })
			wantCorrupt(t, "Guard over the corrupt record's kept row", gerr)
		}},
		{"interrupted (G5)", func(t *testing.T, f *fixture) {
			f.apply(corruptRequest(sonarr1, "c"))
			f.corrupt()
			r := f.apply(request(sonarr2, "r"))
			f.tick(grablog.Interrupted{})
			wantState(t, f, r, grablog.Unconfirmed)
		}},
		{"prune (G12)", func(t *testing.T, f *fixture) {
			r := f.apply(request(sonarr2, "r"))
			c := f.apply(corruptRequest(sonarr1, "c"))
			f.corrupt()
			time.Sleep(grablog.Kept)
			if f.prune(time.Now()) {
				t.Error("the prune reports more, want none")
			}
			if _, found := f.lookup(r); found {
				t.Error("the readable record 365 days old is still in the log")
			}
			wantCorrupt(t, "reading the corrupt record after the prune", f.readErr(c))
		}},
		{"prune (G12) counts no corrupt record toward its batch", func(t *testing.T, f *fixture) {
			f.tick(corruptGrab(radarr3, "c", "HC", 0))
			ds := make([]grablog.Delta, 0, 1000)
			for i := range 1000 {
				ds = append(ds, grab(radarr3, fmt.Sprintf("g%d", i), fmt.Sprintf("H%d", i), 0))
			}
			f.tick(ds...)
			f.corrupt()
			time.Sleep(grablog.Kept)
			if more := f.prune(time.Now()); more {
				t.Error("the prune reports more, want the 1,000 readable records removed in one batch")
			}
			if n := len(f.all()); n != 0 {
				t.Errorf("%d readable records left after one prune, want 0", n)
			}
		}},
		{"grabbed's attempts (G6a)", func(t *testing.T, f *fixture) {
			f.apply(corruptRequest(sonarr1, "g"))
			r := f.apply(request(sonarr2, "g"))
			f.corrupt()
			f.tick(grab(sonarr2, "g", "H", 1))
			if got := f.rec(r); got.DownloadID != "H" {
				t.Errorf("the readable attempt's download = %q, want H joined", got.DownloadID)
			}
		}},
		{"grabbed's attempts (G6a) over a corrupt attempt alone", func(t *testing.T, f *fixture) {
			f.apply(accepted(f.apply(corruptRequest(sonarr1, "c"))))
			r := f.apply(request(sonarr2, "r"))
			f.apply(accepted(r))
			f.corrupt()
			f.tick(grab(sonarr1, "c", "HC", 1), grab(sonarr2, "r", "HR", 1))
			if got := f.copyRecords(sonarr1); len(got) != 0 {
				t.Errorf("the corrupt attempt's grab wrote records %v, want none", ids(got))
			}
			wantCorrupt(t, "Guard over the corrupt attempt after its grab", f.guard(sonarr1))
			if got := f.rec(r); got.DownloadID != "HR" {
				t.Errorf("the readable attempt's download = %q, want HR joined", got.DownloadID)
			}
		}},
		{"grabbed's attempts (G6a) over a corrupt attempt alone, no download id", func(t *testing.T, f *fixture) {
			f.apply(accepted(f.apply(corruptRequest(sonarr1, "c"))))
			f.corrupt()
			f.tick(grab(sonarr1, "c", "", 1))
			if got := f.copyRecords(sonarr1); len(got) != 0 {
				t.Errorf("the corrupt attempt's grab wrote records %v, want none", ids(got))
			}
			wantCorrupt(t, "Guard over the corrupt attempt after its grab", f.guard(sonarr1))
		}},
		{"liveDownload (G6b)", func(t *testing.T, f *fixture) {
			f.tick(corruptGrab(sonarr1, "c", "HC", 1), grab(sonarr2, "r", "HR", 1))
			r := f.newest(sonarr2).ID
			f.corrupt()
			f.tick(grab(sonarr1, "c", "HC", 2), grab(sonarr2, "r", "HR", 2))
			if got := f.rec(r).Episodes; !slices.Equal(got, []int{1, 2}) {
				t.Errorf("the readable grab's episodes = %v, want [1 2]", got)
			}
			if got := f.copyRecords(sonarr1); len(got) != 0 {
				t.Errorf("the corrupt grab's next episode wrote records %v, want none", ids(got))
			}
			wantCorrupt(t, "Guard over the corrupt grab after its next episode", f.guard(sonarr1))
		}},
		{"liveDownload (G6b) before a readable attempt of the guid (G6a)", func(t *testing.T, f *fixture) {
			f.tick(corruptGrab(sonarr1, "g", "HC", 1))
			r := f.apply(request(sonarr2, "g"))
			f.corrupt()
			f.tick(grab(sonarr1, "g", "HC", 2))
			if got := f.rec(r); got.DownloadID != "" {
				t.Errorf("the attempt joined download %q, want the corrupt grab's episode to join nothing", got.DownloadID)
			}
			if got := f.copyRecords(sonarr1); len(got) != 0 {
				t.Errorf("the corrupt grab's next episode wrote records %v, want none", ids(got))
			}
		}},
		{"replace (G6)", func(t *testing.T, f *fixture) {
			f.tick(corruptGrab(sonarr1, "c", "HC", 1), listed("sonarr", "HC", "downloading"))
			f.tick(queue("sonarr"))
			c := f.newest(sonarr1).ID
			wantState(t, f, c, grablog.NotInQueue)
			f.corrupt()
			f.tick(grab(sonarr1, "n", "HC", 1))
			got := f.copyRecords(sonarr1)
			if len(got) != 1 || got[0].ID == c || got[0].DownloadID != "HC" || grablog.StateOf(&got[0]) != grablog.Grabbed {
				t.Errorf("copy records after a later grab of the download = %+v, want one new grabbed record of HC", got)
			}
			wantCorrupt(t, "reading the corrupt record after the later grab", f.readErr(c))
		}},
		{"anotherEpisode by guid (G6b)", func(t *testing.T, f *fixture) {
			f.tick(corruptGrab(sonarr1, "h", "", 1))
			time.Sleep(time.Hour)
			f.tick(grab(sonarr2, "h", "", 1))
			r := f.newest(sonarr2).ID
			f.corrupt()
			f.tick(grab(sonarr2, "h", "", 2))
			if got := f.rec(r).Episodes; !slices.Equal(got, []int{1, 2}) {
				t.Errorf("the readable grab's episodes = %v, want [1 2]", got)
			}
		}},
		{"historyEnd (G7)", func(t *testing.T, f *fixture) {
			f.tick(corruptGrab(sonarr1, "c", "HC", 1), grab(sonarr2, "r", "HR", 1))
			r := f.newest(sonarr2).ID
			f.corrupt()
			f.tick(imported("sonarr", "HC", 1), imported("sonarr", "HR", 1))
			wantState(t, f, r, grablog.Imported)
		}},
		{"listed (G8)", func(t *testing.T, f *fixture) {
			f.tick(corruptGrab(sonarr1, "c", "HC", 1), grab(sonarr2, "r", "HR", 1))
			r := f.newest(sonarr2).ID
			f.corrupt()
			f.tick(listed("sonarr", "HC", "downloading"), listed("sonarr", "HR", "downloading"))
			wantState(t, f, r, grablog.Downloading)
		}},
		{"queueRead (G9)", func(t *testing.T, f *fixture) {
			f.tick(corruptGrab(sonarr1, "c", "HC", 1), grab(sonarr2, "r", "HR", 1), listed("sonarr", "HR", "downloading"))
			r := f.newest(sonarr2).ID
			f.corrupt()
			f.tick(queue("sonarr"))
			wantState(t, f, r, grablog.NotInQueue)
		}},
		{"window (G10)", func(t *testing.T, f *fixture) {
			f.apply(corruptRequest(sonarr1, "c"))
			r := f.apply(request(sonarr2, "r"))
			f.apply(accepted(r))
			f.corrupt()
			time.Sleep(grablog.CallWindow)
			f.tick(window("sonarr"))
			wantState(t, f, r, grablog.NotSeen)
		}},
		{"ByCopy", func(t *testing.T, f *fixture) {
			f.apply(corruptRequest(sonarr1, "c"))
			r := f.apply(request(sonarr1, "r"))
			f.corrupt()
			if got := ids(f.copyRecords(sonarr1)); !slices.Equal(got, []uint64{r}) {
				t.Errorf("ByCopy lists %v, want the readable record [%d]", got, r)
			}
		}},
		{"ByItem", func(t *testing.T, f *fixture) {
			c := corruptRequest(sonarr1, "c")
			c.FeedItem = "item"
			f.apply(c)
			rq := request(sonarr2, "r")
			rq.FeedItem = "item"
			r := f.apply(rq)
			f.corrupt()
			if got := f.itemRecords("item", "sonarr"); !slices.Equal(got, []uint64{r}) {
				t.Errorf("ByItem lists %v, want the readable record [%d]", got, r)
			}
		}},
		{"BySeq", func(t *testing.T, f *fixture) {
			f.apply(corruptRequest(sonarr1, "c"))
			r := f.apply(request(sonarr2, "r"))
			f.corrupt()
			if got := ids(f.all()); !slices.Equal(got, []uint64{r}) {
				t.Errorf("BySeq lists %v, want the readable record [%d]", got, r)
			}
		}},
	} {
		bubble(t, c.name, c.run)
	}

	bubble(t, "a by-id read of the corrupt record fails naming the table", func(t *testing.T, f *fixture) {
		c := f.apply(corruptRequest(sonarr1, "c"))
		f.corrupt()
		wantCorrupt(t, "Record", f.readErr(c))
		var cerr, gerr error
		f.view(func(rd *bolttable.ReadTx) error {
			_, _, cerr = f.g.Current(rd, sonarr1)
			gerr = f.g.Guard(rd, sonarr1)
			return nil
		})
		wantCorrupt(t, "Current", cerr)
		wantCorrupt(t, "Guard", gerr)
	})

	bubble(t, "a corrupt record logs one ERROR per process", func(t *testing.T, f *fixture) {
		rec := capture.Default(t)
		c := f.apply(corruptRequest(sonarr1, "c"))
		f.apply(request(sonarr2, "r"))
		f.corrupt()
		want := func(when string, n int) {
			t.Helper()
			if got := rec.CountLevel(slog.LevelError, corruptLine); got != n {
				t.Errorf("%s: %d ERROR lines %q, want %d", when, got, corruptLine, n)
			}
		}
		want("after the start", 1)
		if got, ok := rec.AttrValueExact(corruptLine, "record"); !ok || got != strconv.FormatUint(c, 10) {
			t.Errorf("the ERROR names record %q (logged %t), want %d", got, ok, c)
		}
		if got, ok := rec.AttrValueExact(corruptLine, "table"); !ok || got != "grabs.log" {
			t.Errorf("the ERROR names table %q (logged %t), want grabs.log", got, ok)
		}
		for range 3 {
			time.Sleep(grablog.CallWindow)
			f.tick(grablog.Interrupted{}, window("sonarr"))
			f.copyRecords(sonarr1)
			f.all()
		}
		time.Sleep(grablog.Kept)
		f.prune(time.Now())
		f.prune(time.Now())
		want("after three more passes and two prunes", 1)
		f.restart(false)
		want("after a restart", 2)
	})
}
