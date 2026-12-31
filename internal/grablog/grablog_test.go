package grablog_test

import (
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/cplieger/seadex-scout/internal/grablog"
	"github.com/cplieger/seadex-scout/internal/view"
	"github.com/cplieger/seadex-scout/internal/wire"
)

// TestGrabState: what an arr's history and queue say of one download, read a
// minute after its grab unless the case says otherwise. The arr lists a grab
// in its history at once and in its queue some seconds later.
func TestGrabState(t *testing.T) {
	const import1, failed, ignored = grablog.EventImported, grablog.EventFailed, grablog.EventIgnored
	later := t0.Add(time.Hour)
	grab := []grablog.HistoryRecord{grabbed(1, t0, "H", 1)}
	pack := episodes(1, 16, func(i int) grablog.HistoryRecord { return grabbed(i, t0, "H", i) })
	packImports := func(from, first, last int, at time.Time) []grablog.HistoryRecord {
		return episodes(first, last, func(i int) grablog.HistoryRecord { return ended(from+i, at, "H", import1, i) })
	}
	blocked := queued("H", "importBlocked")
	blocked.Messages = []string{"One or more episodes expected in this release were not imported"}
	noSize := queued("H", "downloading")
	noSize.Size = 0
	third := noSize
	third.Size, third.SizeLeft = 3, 2
	for name, tc := range map[string]struct {
		at         time.Time
		percent    *int
		state      grablog.State
		message    string
		history    []grablog.HistoryRecord
		queue      []grablog.QueueItem
		messages   []string
		inProgress bool
	}{
		"grabbed after the queue was read":     {at: t0.Add(-time.Second), history: grab, state: grablog.Grabbed, inProgress: true},
		"grabbed as the queue was read":        {at: t0, history: grab, state: grablog.Grabbed, inProgress: true},
		"two minutes old and not in the queue": {at: t0.Add(2 * time.Minute), history: grab, state: grablog.Grabbed, inProgress: true},
		"gone from the queue or never in":      {at: t0.Add(2*time.Minute + time.Second), history: grab, state: grablog.NotInQueue},
		"with no download id":                  {history: []grablog.HistoryRecord{grabbed(1, t0, "", 1), ended(2, later, "Blackhole_ab12", import1, 1)}, state: grablog.Grabbed},
		"downloading":                          {history: grab, queue: []grablog.QueueItem{third}, state: grablog.Downloading, percent: new(33), inProgress: true},
		"downloading, no size yet":             {history: grab, queue: []grablog.QueueItem{noSize}, state: grablog.Downloading, inProgress: true},
		"import pending":                       {history: grab, queue: []grablog.QueueItem{queued("H", "importPending")}, state: grablog.Downloaded, inProgress: true},
		"importing":                            {history: grab, queue: []grablog.QueueItem{queued("H", "importing")}, state: grablog.Downloaded, inProgress: true},
		"import blocked":                       {history: grab, queue: []grablog.QueueItem{blocked}, state: grablog.ImportBlocked, messages: blocked.Messages, inProgress: true},
		"about to be marked failed":            {history: grab, queue: []grablog.QueueItem{queued("H", "failedPending")}, state: grablog.DownloadFailed},
		"failed in the client":                 {history: grab, queue: []grablog.QueueItem{queued("H", "failed")}, state: grablog.DownloadFailed},
		"in a queue step nobody knows":         {history: grab, queue: []grablog.QueueItem{queued("H", "")}, state: grablog.Grabbed, inProgress: true},
		"imported by the queue alone":          {history: grab, queue: []grablog.QueueItem{queued("H", "imported")}, state: grablog.Grabbed, inProgress: true},
		"imported":                             {history: append(grab[:1:1], ended(2, later, "H", import1, 1)), state: grablog.Imported},
		"imported between the two reads":       {history: append(grab[:1:1], ended(2, later, "H", import1, 1)), queue: []grablog.QueueItem{queued("H", "importing")}, state: grablog.Imported},
		"failed and blocklisted":               {history: append(grab[:1:1], ended(2, later, "H", failed, 1)), queue: []grablog.QueueItem{queued("H", "failed")}, state: grablog.Failed, message: "the arr's words"},
		"ignored":                              {history: append(grab[:1:1], ended(2, later, "H", ignored, 1)), state: grablog.Ignored, message: "the arr's words"},
		"imported, its grab over a week old":   {history: []grablog.HistoryRecord{ended(2, later, "H", import1, 1)}, state: grablog.Imported},
		"a film imported":                      {history: []grablog.HistoryRecord{grabbed(1, t0, "H", 0), ended(2, later, "H", import1, 0)}, state: grablog.Imported},

		"a pack held for two of its episodes": {
			history: slices.Concat(pack, packImports(16, 1, 14, later)), queue: []grablog.QueueItem{blocked},
			state: grablog.ImportBlocked, messages: blocked.Messages, inProgress: true,
		},
		"a pack half imported": {
			history: slices.Concat(pack, packImports(16, 1, 8, later)), queue: []grablog.QueueItem{queued("H", "importing")},
			state: grablog.Downloaded, inProgress: true,
		},
		"a pack imported in part, then dropped from the queue": {
			history: slices.Concat(pack, packImports(16, 1, 14, later)), state: grablog.Imported,
		},
		"a pack imported whole": {
			history: slices.Concat(pack, packImports(16, 1, 16, later)), queue: []grablog.QueueItem{queued("H", "importing")},
			state: grablog.Imported,
		},
		"a pack imported whole, one file as an episode nobody grabbed": {
			history: slices.Concat(pack, packImports(16, 2, 17, later)), queue: []grablog.QueueItem{queued("H", "importing")},
			state: grablog.Imported,
		},
		"grabbed again after its import": {
			history: append(grab[:1:1], ended(2, later, "H", import1, 1), grabbed(3, later.Add(time.Hour), "H", 1)), queue: []grablog.QueueItem{third},
			state: grablog.Downloading, percent: new(33), inProgress: true,
		},
		"a pack grabbed again, one episode of it imported again": {
			history: slices.Concat(
				pack, packImports(16, 1, 16, later),
				episodes(1, 16, func(i int) grablog.HistoryRecord { return grabbed(40+i, later.Add(time.Hour), "H", i) }),
				packImports(60, 1, 1, later.Add(2*time.Hour)),
			),
			queue: []grablog.QueueItem{queued("H", "importing")}, state: grablog.Downloaded, inProgress: true,
		},
	} {
		t.Run(name, func(t *testing.T) {
			f := newFixture()
			f.now = tc.at
			if f.now.IsZero() {
				f.now = t0.Add(time.Minute)
			}
			slices.Reverse(tc.history)
			f.hear("sonarr", tc.history, tc.queue...)
			grabs := f.log.Read().Since(time.Time{})
			i := slices.IndexFunc(grabs, func(g grablog.Grab) bool { return !g.GrabbedAt.IsZero() || len(grabs) == 1 })
			g := grabs[i]
			if g.State != tc.state || g.InProgress != tc.inProgress || g.Message != tc.message {
				t.Errorf("grab is %s, in progress %t, message %q; want %s, %t, %q", g.State, g.InProgress, g.Message, tc.state, tc.inProgress, tc.message)
			}
			if !slices.Equal(g.Messages, tc.messages) || !reflect.DeepEqual(g.Percent, tc.percent) {
				t.Errorf("messages %q, percent %v; want %q, %v", g.Messages, g.Percent, tc.messages, tc.percent)
			}
		})
	}
}

// TestDownloads: one row for each download, newest first, each with the
// times and names of its own records. A file deleted since is not one of them.
func TestDownloads(t *testing.T) {
	got := grablog.Downloads(t0.Add(time.Hour), []grablog.HistoryRecord{
		grabbed(1, t0, "A", 1), grabbed(2, t0, "A", 2),
		ended(3, t0.Add(30*time.Minute), "A", grablog.EventImported, 1),
		grabbed(4, t0.Add(10*time.Minute), "B", 3),
		grabbed(5, t0.Add(20*time.Minute), "", 4), grabbed(6, t0.Add(20*time.Minute), "", 5),
		ended(7, t0.Add(40*time.Minute), "A", grablog.EventFilesChanged, 1), ended(8, t0.Add(40*time.Minute), "C", grablog.EventFilesChanged, 1),
	}, []grablog.QueueItem{
		queued("A", "importing"), queued("A", "importing"), queued("OLD", "downloading"), {Title: "not tracked yet"},
	})
	type row struct {
		at, grabbedAt time.Time
		download      string
		guid          string
		record        int
	}
	var rows []row
	for i := range got {
		d := &got[i]
		rows = append(rows, row{at: d.At, grabbedAt: d.GrabbedAt, download: d.DownloadID, guid: d.GUID, record: d.RecordID})
	}
	want := []row{
		{at: t0.Add(30 * time.Minute), grabbedAt: t0, download: "A", guid: "g-A", record: 2},
		{at: t0.Add(20 * time.Minute), grabbedAt: t0.Add(20 * time.Minute), guid: "g-", record: 6},
		{at: t0.Add(20 * time.Minute), grabbedAt: t0.Add(20 * time.Minute), guid: "g-", record: 5},
		{at: t0.Add(10 * time.Minute), grabbedAt: t0.Add(10 * time.Minute), download: "B", guid: "g-B", record: 4},
		{download: "OLD"},
	}
	if !slices.Equal(rows, want) {
		t.Errorf("downloads =\n%+v\nwant\n%+v", rows, want)
	}
	if old := got[len(got)-1]; old.State != grablog.Downloading || old.Title != "release OLD" || old.Item != 100 {
		t.Errorf("the download only the queue lists = %+v, want its step, title and item", old)
	}
}

func TestCurrent(t *testing.T) {
	const item = "nyaa:1"
	f := newFixture()
	// tick is one of sonarr's: H1 of an hour ago as step, or gone for "", and
	// H2, newer and failed. Both are the feed's item, and copy 1's.
	tick := func(step string) {
		var queue []grablog.QueueItem
		if step != "" {
			queue = append(queue, queued("H1", step))
		}
		ds := grablog.Downloads(f.now, []grablog.HistoryRecord{
			grabbed(1, t0.Add(-time.Hour), "H1", 1), grabbed(2, t0.Add(-time.Minute), "H2", 1), ended(3, t0.Add(-time.Second), "H2", grablog.EventFailed, 1),
		}, queue)
		for i := range ds {
			ds[i].Copy, ds[i].FeedItem = sonarr1, item
		}
		f.log.Heard("sonarr", ds)
	}
	film := grablog.Downloads(f.now, []grablog.HistoryRecord{grabbed(9, t0.Add(-time.Second), "H3", 0)}, []grablog.QueueItem{queued("H3", "downloading")})
	film[0].Copy, film[0].FeedItem = radarr3, item
	f.log.Heard("radarr", film)
	want := func(download string) {
		t.Helper()
		g := f.log.Read()
		byCopy, _ := g.Current(sonarr1)
		byItem, _ := g.ForItem(item, "sonarr")
		if byCopy.DownloadID != download || byItem.DownloadID != download {
			t.Errorf("%q speaks for the copy and %q for the item, want %q", byCopy.DownloadID, byItem.DownloadID, download)
		}
	}

	tick("downloading")
	want("H1")
	tick("failed")
	want("H2")
	tick("")
	want("H2")

	if g, found := f.log.Read().Current(sonarr2); found {
		t.Errorf("a copy with no grab answers %+v", g)
	}
	if g, found := f.log.Read().ForItem("nyaa:2", "sonarr"); found {
		t.Errorf("an item with no grab answers %+v", g)
	}
	if g, _ := f.log.Read().ForItem(item, "radarr"); g.DownloadID != "H3" || g.Copy != (view.Key{Arr: "radarr", AniListID: 3}) {
		t.Errorf("the item's grab in radarr = %+v, want H3", g)
	}
}

func TestSince(t *testing.T) {
	f := newFixture()
	f.hear("sonarr", []grablog.HistoryRecord{grabbed(1, t0, "A", 1), grabbed(2, t0.Add(2*time.Hour), "B", 1)}, queued("OLD", "downloading"))
	f.hear("radarr", []grablog.HistoryRecord{grabbed(1, t0.Add(time.Hour), "C", 0)})
	for name, tc := range map[string]struct {
		since time.Time
		want  []string
	}{
		"from the start, without the one older than a week": {want: []string{"sonarr-2", "radarr-1", "sonarr-1"}},
		"after one grab's own time":                         {since: t0, want: []string{"sonarr-2", "radarr-1"}},
		"after the newest":                                  {since: t0.Add(2 * time.Hour)},
	} {
		t.Run(name, func(t *testing.T) {
			var got []string
			for _, g := range f.log.Read().Since(tc.since) {
				got = append(got, g.ID)
			}
			if !slices.Equal(got, tc.want) {
				t.Errorf("grabs = %v, want %v", got, tc.want)
			}
		})
	}
	var all []string
	for _, k := range []string{"sonarr", "radarr"} {
		for _, g := range f.log.Read().OfCopy(view.Key{Arr: k}) {
			all = append(all, g.ID)
		}
	}
	if want := []string{"sonarr-2", "sonarr-1", "sonarr-OLD", "radarr-1"}; !slices.Equal(all, want) {
		t.Errorf("every grab = %v, want %v: the one older than a week is still read", all, want)
	}
}

func TestHeard(t *testing.T) {
	f := newFixture()
	tick := func(left int64) []grablog.Download {
		q := queued("H1", "downloading")
		q.SizeLeft = left
		return grablog.Downloads(t0, []grablog.HistoryRecord{grabbed(1, t0, "H1", 1)}, []grablog.QueueItem{q})
	}
	for i, step := range []struct {
		name    string
		ds      []grablog.Download
		grabs   int
		changed bool
		heard   bool
	}{
		{name: "a failed first tick", ds: nil},
		{name: "a first answer with no grab", ds: grablog.Downloads(t0, nil, nil), changed: true, heard: true},
		{name: "a grab", ds: tick(500), changed: true, heard: true, grabs: 1},
		{name: "the same answer", ds: tick(500), heard: true, grabs: 1},
		{name: "progress", ds: tick(100), changed: true, heard: true, grabs: 1},
		{name: "a failed tick", ds: nil, changed: true},
		{name: "another failed tick", ds: nil},
	} {
		if got := f.log.Heard("sonarr", step.ds); got != step.changed {
			t.Errorf("%d, %s: changed = %t, want %t", i, step.name, got, step.changed)
		}
		g := f.log.Read()
		if n := len(g.Since(time.Time{})); g.Heard("sonarr") != step.heard || n != step.grabs {
			t.Errorf("%d, %s: heard %t with %d grabs, want %t with %d", i, step.name, g.Heard("sonarr"), n, step.heard, step.grabs)
		}
	}
	if f.log.Read().Heard("radarr") {
		t.Error("radarr reads as heard after sonarr's ticks")
	}
}

// A whole history takes the place of its item's week and leaves every other
// item's.
func TestReadWithAWholeHistory(t *testing.T) {
	f := newFixture()
	download := func(record, item int, at time.Time) grablog.Download {
		return grablog.Download{RecordID: record, Item: item, Copy: sonarr1, State: grablog.Imported, At: at, GrabbedAt: at}
	}
	week, old := download(2, 7, t0), download(1, 7, t0.Add(-720*time.Hour))
	f.log.Heard("sonarr", []grablog.Download{week, download(9, 8, t0.Add(-time.Hour))})
	var got []string
	for _, x := range f.log.ReadWith(map[string]grablog.ItemHistory{"sonarr": {Item: 7, Downloads: []grablog.Download{week, old}}}).OfCopy(sonarr1) {
		got = append(got, x.ID)
	}
	if want := []string{"sonarr-2", "sonarr-9", "sonarr-1"}; !slices.Equal(got, want) {
		t.Errorf("the grabs = %q, want %q", got, want)
	}
}

// An answer stands though the arr's tick failed since: it is merged for itself
// and changes nothing the log keeps.
func TestReadWithAnAnswerOfAnArrLostSince(t *testing.T) {
	f := newFixture()
	f.log.Heard("sonarr", nil)
	old := grablog.Download{RecordID: 1, Item: 7, DownloadID: "old", Copy: sonarr1, State: grablog.Imported, At: t0, GrabbedAt: t0}
	if got := f.log.ReadWith(map[string]grablog.ItemHistory{"sonarr": {Item: 7, Downloads: []grablog.Download{old}}}).OfCopy(sonarr1); len(got) != 1 || got[0].ID != "sonarr-1" {
		t.Errorf("the grabs = %+v, want the answered one", got)
	}
	if week := f.log.Read(); week.Heard("sonarr") || len(week.OfCopy(sonarr1)) != 0 {
		t.Error("the week's grabs took over the answer of one item")
	}
}

func TestTheWiresStatesAndSourcesAreGrablogs(t *testing.T) {
	for typ, wired := range map[string][]string{"State": wire.GrabState("").Values(), "Source": wire.GrabSource("").Values()} {
		got := constants(t, typ)
		slices.Sort(got)
		slices.Sort(wired)
		if !slices.Equal(got, wired) {
			t.Errorf("grablog's %s is %v, the wire's %v", typ, got, wired)
		}
	}
}

// constants reads the package's source for the values of the constants
// declared with type typ.
func constants(t *testing.T, typ string) []string {
	t.Helper()
	files, err := os.ReadDir(".")
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, e := range files {
		if filepath.Ext(e.Name()) != ".go" || strings.HasSuffix(e.Name(), "_test.go") {
			continue
		}
		f, err := parser.ParseFile(token.NewFileSet(), e.Name(), nil, 0)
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
