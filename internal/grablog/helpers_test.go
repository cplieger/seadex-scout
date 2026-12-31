package grablog_test

import (
	"time"

	"github.com/cplieger/seadex-scout/internal/grablog"
	"github.com/cplieger/seadex-scout/internal/view"
)

var t0 = time.Date(2026, 11, 1, 12, 0, 0, 0, time.UTC)

var (
	sonarr1 = view.Key{Arr: "sonarr", AniListID: 1}
	sonarr2 = view.Key{Arr: "sonarr", AniListID: 2}
	radarr3 = view.Key{Arr: "radarr", AniListID: 3}
)

// fixture is the grab log at the time now.
type fixture struct {
	log *grablog.Log
	now time.Time
}

func newFixture() *fixture { return &fixture{log: grablog.New(), now: t0} }

// hear is a tick of arr now.
func (f *fixture) hear(arr string, history []grablog.HistoryRecord, queue ...grablog.QueueItem) {
	f.log.Heard(arr, grablog.Downloads(f.now, history, queue))
}

// grabbed is a grabbed record of download at at, its guid "g-" and the
// download's id.
func grabbed(id int, at time.Time, download string, episode int) grablog.HistoryRecord {
	return grablog.HistoryRecord{ID: id, Date: at, Event: grablog.EventGrabbed, DownloadID: download, GUID: "g-" + download, Item: 100, Episode: episode, Title: "release " + download}
}

func ended(id int, at time.Time, download string, event grablog.Event, episode int) grablog.HistoryRecord {
	return grablog.HistoryRecord{ID: id, Date: at, Event: event, DownloadID: download, Item: 100, Episode: episode, Message: "the arr's words"}
}

func queued(download, tracked string) grablog.QueueItem {
	return grablog.QueueItem{DownloadID: download, Tracked: tracked, Size: 1000, SizeLeft: 500, Item: 100, Title: "release " + download}
}

// episodes is record once for each episode from first to last, a
// millisecond apart.
func episodes(first, last int, record func(i int) grablog.HistoryRecord) []grablog.HistoryRecord {
	var out []grablog.HistoryRecord
	for i := first; i <= last; i++ {
		h := record(i)
		h.Date = h.Date.Add(time.Duration(i) * time.Millisecond)
		out = append(out, h)
	}
	return out
}
