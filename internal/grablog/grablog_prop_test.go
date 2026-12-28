package grablog_test

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/cplieger/bolttable"
	"github.com/cplieger/seadex-scout/internal/grablog"
	"github.com/cplieger/seadex-scout/internal/view"
	"pgregory.net/rapid"
)

// mrec is a record of the model: the fields the Events table reads and
// writes, kept apart from grablog's own types.
type mrec struct {
	createdAt, grabbedAt, seenAt time.Time
	copy                         view.Key
	source                       grablog.Source
	arr, item, guid, download    string
	answer                       string
	step                         grablog.Step
	queue                        grablog.Queue
	end                          grablog.End
	episodes, imported           []int
	id                           uint64
	importedAt                   bool
}

// state is the States table of the lifecycle.
func (m *mrec) state() grablog.State {
	if m.end != "" {
		return map[grablog.End]grablog.State{
			grablog.EndImported: grablog.Imported, grablog.EndFailed: grablog.Failed, grablog.EndIgnored: grablog.Ignored,
			grablog.EndReplaced: grablog.Replaced, grablog.EndRefused: grablog.Refused, grablog.EndNotSeen: grablog.NotSeen,
		}[m.end]
	}
	if m.grabbedAt.IsZero() {
		switch m.answer {
		case "":
			return grablog.Sending
		case grablog.AnswerGrabbed:
			return grablog.Grabbed
		}
		return grablog.Unconfirmed
	}
	if m.download == "" {
		return grablog.Untracked
	}
	switch m.queue {
	case grablog.QueueListed:
		return map[grablog.Step]grablog.State{
			grablog.StepDownloading: grablog.Downloading, grablog.StepDownloaded: grablog.Downloaded,
			grablog.StepImportBlocked: grablog.ImportBlocked, grablog.StepDownloadFailed: grablog.DownloadFailed,
		}[m.step]
	case grablog.QueueGone:
		return grablog.NotInQueue
	case grablog.QueueNever:
		return grablog.NeverQueued
	}
	return grablog.Grabbed
}

func (m *mrec) inProgress() bool {
	switch m.state() {
	case grablog.Sending, grablog.Unconfirmed, grablog.Grabbed, grablog.Downloading, grablog.Downloaded, grablog.ImportBlocked:
		return true
	case grablog.DownloadFailed, grablog.NotInQueue, grablog.NeverQueued, grablog.Untracked, grablog.Imported, grablog.Failed, grablog.Ignored, grablog.Replaced, grablog.Refused, grablog.NotSeen:
	}
	return false
}

func (m *mrec) covered() bool {
	if len(m.episodes) == 0 {
		return m.importedAt
	}
	if len(m.imported) >= len(m.episodes) {
		return true
	}
	for _, e := range m.episodes {
		if !slices.Contains(m.imported, e) {
			return false
		}
	}
	return true
}

func (m *mrec) live() bool { return m.end == "" }

type model struct {
	recs map[uint64]*mrec
	next uint64
}

// ids returns the model's records in id order, which is created order.
func (md *model) ids() []uint64 {
	out := make([]uint64, 0, len(md.recs))
	for id := range md.recs {
		out = append(out, id)
	}
	slices.Sort(out)
	return out
}

func (md *model) where(keep func(*mrec) bool) []*mrec {
	var out []*mrec
	for _, id := range md.ids() {
		if r := md.recs[id]; keep(r) {
			out = append(out, r)
		}
	}
	return out
}

func (md *model) add(r *mrec) *mrec {
	md.next++
	r.id = md.next
	md.recs[r.id] = r
	return r
}

func (md *model) current(k view.Key) *mrec {
	var newest, open *mrec
	for _, r := range md.where(func(r *mrec) bool { return r.copy == k }) {
		if newest == nil || !r.createdAt.Before(newest.createdAt) {
			newest = r
		}
		if r.inProgress() && (open == nil || !r.createdAt.Before(open.createdAt)) {
			open = r
		}
	}
	if open != nil {
		return open
	}
	return newest
}

func (md *model) answer(id uint64, code string, mayHaveRun bool) {
	r := md.recs[id]
	if r == nil || r.source != grablog.SourceUI || r.answer != "" || (r.grabbedAt.IsZero() && r.state() != grablog.Sending) {
		return
	}
	r.answer = code
	if code != grablog.AnswerGrabbed && !mayHaveRun && r.grabbedAt.IsZero() {
		r.end = grablog.EndRefused
	}
}

func (md *model) grab(d *grablog.HistoryGrab) {
	addEpisode := func(r *mrec) {
		if d.Episode != 0 && !slices.Contains(r.episodes, d.Episode) {
			r.episodes = append(r.episodes, d.Episode)
		}
	}
	if d.DownloadID != "" {
		rows := md.where(func(r *mrec) bool { return r.live() && r.arr == d.Arr && r.download == d.DownloadID && r.inProgress() })
		if len(rows) > 0 {
			addEpisode(rows[len(rows)-1])
			return
		}
	} else {
		rows := md.where(func(r *mrec) bool {
			gap := d.Date.Sub(r.grabbedAt)
			return r.live() && r.arr == d.Arr && r.download == "" && r.guid == d.GUID && !r.grabbedAt.IsZero() &&
				gap <= 5*time.Second && gap >= -5*time.Second
		})
		if len(rows) > 0 {
			addEpisode(rows[len(rows)-1])
			return
		}
	}
	if d.DownloadID != "" {
		for _, r := range md.where(func(r *mrec) bool { return r.live() && r.arr == d.Arr && r.download == d.DownloadID }) {
			if !r.inProgress() {
				r.end = grablog.EndReplaced
			}
		}
	}
	join := func(r *mrec) {
		r.grabbedAt, r.download, r.seenAt = d.Date, d.DownloadID, d.TickStart
		if d.Episode != 0 {
			r.episodes = []int{d.Episode}
		}
	}
	attempts := md.where(func(r *mrec) bool {
		return r.live() && r.arr == d.Arr && r.download == "" && r.guid == d.GUID && r.source == grablog.SourceUI && r.grabbedAt.IsZero()
	})
	if len(attempts) > 0 && d.Origin != grablog.OriginAutomatic {
		join(attempts[0])
		return
	}
	src := grablog.SourceArr
	if d.FeedItem != "" {
		src = grablog.SourceFeed
	}
	join(md.add(&mrec{createdAt: now(), source: src, arr: d.Arr, copy: d.Copy, item: d.FeedItem, guid: d.GUID}))
}

func (md *model) historyEnd(d *grablog.HistoryEnd) {
	if d.DownloadID == "" {
		return
	}
	for _, r := range md.where(func(r *mrec) bool { return r.live() && r.arr == d.Arr && r.download == d.DownloadID }) {
		if d.End == grablog.EndImported {
			if d.Episode != 0 && !slices.Contains(r.imported, d.Episode) {
				r.imported = append(r.imported, d.Episode)
			}
			r.importedAt = true
			if !r.covered() {
				continue
			}
		}
		r.end = d.End
	}
}

var trackedSteps = map[string]grablog.Step{
	"downloading": grablog.StepDownloading, "importPending": grablog.StepDownloaded, "importing": grablog.StepDownloaded,
	"importBlocked": grablog.StepImportBlocked, "failedPending": grablog.StepDownloadFailed, "failed": grablog.StepDownloadFailed,
}

func (md *model) listed(d *grablog.Listed) {
	step, ok := trackedSteps[d.Tracked]
	if !ok {
		return
	}
	for _, r := range md.where(func(r *mrec) bool { return r.live() && r.arr == d.Arr && r.download == d.DownloadID }) {
		r.step, r.queue = step, grablog.QueueListed
	}
}

func (md *model) queueRead(d *grablog.QueueRead) {
	for _, r := range md.where(func(r *mrec) bool { return r.live() && r.arr == d.Arr && r.download != "" }) {
		if slices.Contains(d.Listed, r.download) {
			continue
		}
		switch r.state() {
		case grablog.Downloading, grablog.Downloaded, grablog.ImportBlocked, grablog.DownloadFailed:
			r.queue = grablog.QueueGone
		case grablog.Grabbed:
			if d.Start.Sub(r.seenAt) >= grablog.QueueGrace {
				r.queue = grablog.QueueNever
			}
		case grablog.Sending, grablog.Unconfirmed, grablog.NotInQueue, grablog.NeverQueued, grablog.Untracked, grablog.Imported, grablog.Failed, grablog.Ignored, grablog.Replaced, grablog.Refused, grablog.NotSeen:
		}
	}
}

func (md *model) window(d *grablog.Window) {
	for _, r := range md.where(func(r *mrec) bool {
		return r.live() && r.arr == d.Arr && r.download == "" && r.source == grablog.SourceUI && r.grabbedAt.IsZero()
	}) {
		if d.Start.Sub(r.createdAt) >= grablog.CallWindow {
			r.end = grablog.EndNotSeen
		}
	}
}

func (md *model) interrupted() {
	for _, r := range md.where(func(r *mrec) bool { return r.state() == grablog.Sending }) {
		r.answer = grablog.AnswerInterrupted
	}
}

func (md *model) prune(before time.Time) {
	for _, r := range md.where(func(r *mrec) bool { return !r.createdAt.After(before) }) {
		delete(md.recs, r.id)
	}
}

// sets is what the four partial indexes of arr.grab_open must hold.
func (md *model) sets() map[string][]uint64 {
	ids := func(keep func(*mrec) bool) []uint64 {
		var out []uint64
		for _, r := range md.where(keep) {
			out = append(out, r.id)
		}
		return out
	}
	return map[string][]uint64{
		grablog.SetCopyOpen:     ids(func(r *mrec) bool { return r.copy.AniListID != 0 && r.inProgress() }),
		grablog.SetItemOpen:     ids(func(r *mrec) bool { return r.item != "" && r.inProgress() }),
		grablog.SetGUIDLive:     ids(func(r *mrec) bool { return r.live() && r.download == "" && r.guid != "" }),
		grablog.SetDownloadLive: ids(func(r *mrec) bool { return r.live() && r.download != "" }),
	}
}

var (
	copyKeys  = []view.Key{sonarr1, sonarr2, radarr3, {}}
	guids     = []string{"g1", "g2", "g3"}
	downloads = []string{"", "H1", "H2", "H3"}
	feedItems = []string{"", "item-1", "item-2"}
)

// fakeClock is a generated run's clock: rapid cannot run inside a synctest
// bubble, which refuses t.Deadline.
type fakeClock struct{ at time.Time }

func (c *fakeClock) now() time.Time { return c.at }

func testGeneratedRuns(t *testing.T) {
	root := t.TempDir()
	clk := &fakeClock{}
	now = clk.now
	t.Cleanup(func() { now = time.Now })
	rapid.Check(t, func(rt *rapid.T) {
		clk.at = time.Date(2000, 1, 1, 0, 0, 0, 0, time.UTC)
		dir, err := os.MkdirTemp(root, "run")
		if err != nil {
			rt.Fatal(err)
		}
		f := &fixture{tb: rt, clock: clk.now, path: filepath.Join(dir, "seadex-scout.db")}
		f.open()
		defer f.close()
		md := &model{recs: map[uint64]*mrec{}}
		arrOf := func(k view.Key) string {
			if k.Arr != "" {
				return k.Arr
			}
			return rapid.SampledFrom([]string{"sonarr", "radarr"}).Draw(rt, "arr")
		}
		rt.Repeat(map[string]func(*rapid.T){
			"request": func(rt *rapid.T) {
				k := rapid.SampledFrom(copyKeys[:3]).Draw(rt, "copy")
				req := request(k, rapid.SampledFrom(guids).Draw(rt, "guid"))
				req.FeedItem = rapid.SampledFrom(feedItems).Draw(rt, "item")
				cur := md.current(k)
				refused := f.guard(k) != nil
				if want := cur != nil && cur.inProgress(); refused != want {
					rt.Fatalf("Guard(%v) refuses %v, the model %v", k, refused, want)
				}
				if refused {
					return
				}
				id := f.apply(req)
				r := md.add(&mrec{createdAt: now(), source: grablog.SourceUI, arr: k.Arr, copy: k, item: req.FeedItem, guid: req.GUID})
				if id != r.id {
					rt.Fatalf("G1 created record %d, the model %d", id, r.id)
				}
			},
			"answer": func(rt *rapid.T) {
				if md.next == 0 {
					rt.Skip("no record")
				}
				id := rapid.Uint64Range(1, md.next).Draw(rt, "id")
				var a grablog.Answered
				switch rapid.IntRange(0, 2).Draw(rt, "class") {
				case 0:
					a = accepted(id)
				case 1:
					a = refused(id)
				default:
					a = doubt(id)
				}
				f.apply(a)
				md.answer(id, a.Answer.Code, a.Answer.Failure.MayHaveRun)
			},
			"history grab": func(rt *rapid.T) {
				k := rapid.SampledFrom(copyKeys).Draw(rt, "copy")
				arr := arrOf(k)
				g := grab(k, rapid.SampledFrom(guids).Draw(rt, "guid"), rapid.SampledFrom(downloads).Draw(rt, "download"), 0)
				g.Arr = arr
				if arr == "sonarr" {
					g.Episode = rapid.IntRange(1, 3).Draw(rt, "episode")
				}
				g.FeedItem = rapid.SampledFrom(feedItems).Draw(rt, "item")
				g.Origin = rapid.SampledFrom([]grablog.Origin{grablog.OriginUnknown, grablog.OriginInteractive, grablog.OriginAutomatic}).Draw(rt, "origin")
				g.Date = g.Date.Add(-rapid.SampledFrom([]time.Duration{0, time.Second, 4 * time.Second, 10 * time.Second}).Draw(rt, "age"))
				f.apply(g)
				md.grab(&g)
			},
			"history end": func(rt *rapid.T) {
				arr := rapid.SampledFrom([]string{"sonarr", "radarr"}).Draw(rt, "arr")
				e := imported(arr, rapid.SampledFrom(downloads[1:]).Draw(rt, "download"), 0)
				e.End = rapid.SampledFrom([]grablog.End{grablog.EndImported, grablog.EndImported, grablog.EndFailed, grablog.EndIgnored}).Draw(rt, "end")
				if arr == "sonarr" {
					e.Episode = rapid.IntRange(1, 4).Draw(rt, "episode")
				}
				f.apply(e)
				md.historyEnd(&e)
			},
			"queue lists": func(rt *rapid.T) {
				l := listed(rapid.SampledFrom([]string{"sonarr", "radarr"}).Draw(rt, "arr"), rapid.SampledFrom(downloads[1:]).Draw(rt, "download"),
					rapid.SampledFrom([]string{"downloading", "importPending", "importBlocked", "failed", "imported", "queued"}).Draw(rt, "tracked"))
				f.apply(l)
				md.listed(&l)
			},
			"queue read": func(rt *rapid.T) {
				q := queue(rapid.SampledFrom([]string{"sonarr", "radarr"}).Draw(rt, "arr"))
				for _, d := range downloads[1:] {
					if rapid.Bool().Draw(rt, "lists "+d) {
						q.Listed = append(q.Listed, d)
					}
				}
				f.apply(q)
				md.queueRead(&q)
			},
			"window": func(rt *rapid.T) {
				w := window(rapid.SampledFrom([]string{"sonarr", "radarr"}).Draw(rt, "arr"))
				f.apply(w)
				md.window(&w)
			},
			"time passes": func(rt *rapid.T) {
				clk.at = clk.at.Add(rapid.SampledFrom([]time.Duration{time.Second, time.Minute, grablog.QueueGrace, 10 * time.Minute, grablog.CallWindow}).Draw(rt, "sleep"))
			},
			"restart": func(rt *rapid.T) {
				f.restart(rapid.Bool().Draw(rt, "reset arr"))
				md.interrupted()
			},
			"prune": func(rt *rapid.T) {
				off := rapid.SampledFrom([]time.Duration{0, time.Minute, 10 * time.Minute, time.Hour}).Draw(rt, "offset")
				now := now().Add(grablog.Kept - off)
				for f.prune(now) {
				}
				md.prune(now.Add(-grablog.Kept))
			},
			"": func(rt *rapid.T) { checkAgainstModel(rt, f, md) },
		})
	})
}

func checkAgainstModel(rt *rapid.T, f *fixture, md *model) {
	stored := f.all()
	if len(stored) != len(md.recs) {
		rt.Fatalf("the log holds %d records, the model %d", len(stored), len(md.recs))
	}
	for i := range stored {
		r := &stored[i]
		m := md.recs[r.ID]
		if m == nil {
			rt.Fatalf("record %d is not in the model", r.ID)
		}
		if got, want := grablog.StateOf(r), m.state(); got != want {
			rt.Fatalf("record %d is %s, the model %s", r.ID, got, want)
		}
		if got, want := sortedInts(r.Episodes), sortedInts(m.episodes); !slices.Equal(got, want) {
			rt.Fatalf("record %d holds episodes %v, the model %v", r.ID, got, want)
		}
		if got, want := sortedInts(r.ImportedEpisodes), sortedInts(m.imported); !slices.Equal(got, want) {
			rt.Fatalf("record %d holds imported episodes %v, the model %v", r.ID, got, want)
		}
	}
	var sets, live map[string][]uint64
	f.view(func(r *bolttable.ReadTx) (err error) {
		if sets, err = f.g.OpenSets(r); err != nil {
			return err
		}
		live, err = f.g.LiveDownloads(r)
		return err
	})
	for name, want := range md.sets() {
		if got := sets[name]; !slices.Equal(got, want) {
			rt.Fatalf("%s holds %v, the model %v", name, got, want)
		}
	}
	for k, ids := range live {
		if len(ids) > 1 {
			rt.Fatalf("%s has live rows %v, want at most one", k, ids)
		}
	}
	for _, k := range copyKeys[:3] {
		cur := md.current(k)
		want := cur != nil && cur.inProgress()
		if got := f.guard(k) != nil; got != want {
			rt.Fatalf("Guard(%v) refuses %v, the model %v (%s)", k, got, want, fmt.Sprint(cur))
		}
		rec, found := f.current(k)
		if found != (cur != nil) || (found && rec.ID != cur.id) {
			rt.Fatalf("Current(%v) = %d %v, the model %v", k, rec.ID, found, cur)
		}
		if found && grablog.InProgress(grablog.StateOf(&rec)) != want {
			rt.Fatalf("Current(%v)'s in_progress disagrees with Guard", k)
		}
	}
}

func sortedInts(xs []int) []int {
	out := slices.Clone(xs)
	slices.Sort(out)
	return slices.Compact(out)
}
