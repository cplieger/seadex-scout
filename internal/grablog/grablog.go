// Package grablog is the grabs of the last week: what each arr's history
// and queue say of a download, held in memory as the arr watch last read it,
// with the attempts the scout sent itself, the one part it stores.
package grablog

import (
	"cmp"
	"slices"
	"time"

	"github.com/cplieger/seadex-scout/internal/view"
)

// State is what a grab looks like now.
type State string

// The states. The first four are an attempt's own, while the arr shows no
// grab of it.
const (
	Sending        State = "sending"
	Unconfirmed    State = "unconfirmed"
	Refused        State = "refused"
	NotSeen        State = "not_seen"
	Grabbed        State = "grabbed"
	Downloading    State = "downloading"
	Downloaded     State = "downloaded"
	ImportBlocked  State = "import_blocked"
	DownloadFailed State = "download_failed"
	NotInQueue     State = "not_in_queue"
	Imported       State = "imported"
	Failed         State = "failed"
	Ignored        State = "ignored"
)

// States lists every state.
func States() []State {
	return []State{
		Sending, Unconfirmed, Refused, NotSeen, Grabbed, Downloading, Downloaded, ImportBlocked,
		DownloadFailed, NotInQueue, Imported, Failed, Ignored,
	}
}

// Kept is how far back grabs are read and how long an attempt is kept.
const Kept = 7 * 24 * time.Hour

// Event is the kind of a history record.
type Event int

// The history events that say something of a grab.
const (
	EventGrabbed Event = iota + 1
	EventImported
	EventFailed
	EventIgnored
)

// EventFilesChanged is a file of the item imported from a folder or deleted,
// which says nothing of a grab.
const EventFilesChanged = EventIgnored + 1

// HistoryRecord is one history record of an arr. Item is the Sonarr series
// or Radarr movie it names; Episode is the Sonarr episode id, 0 for a film.
type HistoryRecord struct {
	Date       time.Time
	GUID       string
	DownloadID string
	Title      string
	Indexer    string
	InfoURL    string
	Message    string
	Event      Event
	ID         int
	Item       int
	Episode    int
}

// QueueItem is one download the arr's queue lists. Tracked is the
// trackedDownloadState token, empty for one arrapi does not know.
type QueueItem struct {
	DownloadID string
	Title      string
	Tracked    string
	Messages   []string
	Size       int64
	SizeLeft   int64
	Item       int
	Episode    int
}

// Download is what an arr says of one download: its history records, which
// share a download id, and its queue entry. At is the newest record's date,
// zero for a download older than Kept that only the queue still lists;
// GrabbedAt is the newest grab's. Message is the arr's word on how it ended,
// Messages what its queue says now. Copy, FeedItem, Release and Tier are the
// watch's joins.
type Download struct {
	At         time.Time
	GrabbedAt  time.Time
	Percent    *int
	State      State
	GUID       string
	InfoURL    string
	DownloadID string
	Title      string
	Indexer    string
	Message    string
	FeedItem   string
	Release    string
	Tier       string
	Messages   []string
	Copy       view.Key
	RecordID   int
	Item       int
	Episode    int
}

// steps is the state of a download the queue lists, by its
// trackedDownloadState.
var steps = map[string]State{
	"downloading": Downloading, "importPending": Downloaded, "importing": Downloaded, "importBlocked": ImportBlocked,
	"failedPending": DownloadFailed, "failed": DownloadFailed,
}

// group is what one tick read of one download: its history records, the
// newest grab among them, its newest record and its queue entry, each nil for
// none.
type group struct {
	grab    *HistoryRecord
	newest  *HistoryRecord
	queued  *QueueItem
	records []*HistoryRecord
}

func (g *group) add(h *HistoryRecord) {
	g.records = append(g.records, h)
	if h.Event == EventGrabbed && (g.grab == nil || newer(h, g.grab)) {
		g.grab = h
	}
	if g.newest == nil || newer(h, g.newest) {
		g.newest = h
	}
}

// whole reports whether the arr imported as many episodes since the newest
// grab as it grabbed. It counts them and compares no ids, as Sonarr does: a
// pack's file may turn out to be another episode.
func (g *group) whole() bool {
	grabbed, imported := map[int]bool{}, map[int]bool{}
	for _, h := range g.records {
		switch {
		case h.Event == EventGrabbed:
			grabbed[h.Episode] = true
		case h.Event == EventImported && (g.grab == nil || !h.Date.Before(g.grab.Date)):
			imported[h.Episode] = true
		}
	}
	return len(imported) >= len(grabbed)
}

// Downloads is one tick's answers of an arr as downloads, newest first:
// queue as read after queueRead, and the history of the last week.
func Downloads(queueRead time.Time, history []HistoryRecord, queue []QueueItem) []Download {
	groups := map[string]*group{}
	out := []Download{}
	at := func(id string) *group {
		if groups[id] == nil {
			groups[id] = &group{}
		}
		return groups[id]
	}
	for i := range history {
		h := &history[i]
		if h.Event == EventFilesChanged {
			continue
		}
		if h.DownloadID != "" {
			at(h.DownloadID).add(h)
		} else if h.Event == EventGrabbed {
			out = append(out, download(queueRead, &group{grab: h, newest: h}))
		}
	}
	for i := range queue {
		if q := &queue[i]; q.DownloadID != "" && at(q.DownloadID).queued == nil {
			at(q.DownloadID).queued = q
		}
	}
	for _, g := range groups {
		out = append(out, download(queueRead, g))
	}
	slices.SortFunc(out, func(a, b Download) int {
		return cmp.Or(b.At.Compare(a.At), cmp.Compare(b.RecordID, a.RecordID), cmp.Compare(a.DownloadID, b.DownloadID))
	})
	return out
}

func newer(a, b *HistoryRecord) bool {
	return cmp.Or(a.Date.Compare(b.Date), cmp.Compare(a.ID, b.ID)) > 0
}

func download(queueRead time.Time, g *group) Download {
	var d Download
	for _, h := range []*HistoryRecord{g.newest, g.grab} {
		if h != nil {
			d.GUID, d.InfoURL, d.DownloadID, d.Title, d.Indexer = h.GUID, h.InfoURL, h.DownloadID, h.Title, h.Indexer
			d.RecordID, d.Item, d.Episode = h.ID, h.Item, h.Episode
		}
	}
	if g.grab != nil {
		d.GrabbedAt = g.grab.Date
	}
	event, q := EventGrabbed, g.queued
	if g.newest != nil {
		d.At, event = g.newest.Date, g.newest.Event
	} else {
		d.DownloadID, d.Title, d.Item, d.Episode = q.DownloadID, q.Title, q.Item, q.Episode
	}
	var step State
	if q != nil {
		step = steps[q.Tracked]
	}
	switch {
	case event == EventImported && (step == "" || g.whole()):
		d.State = Imported
	case event == EventFailed:
		d.State, d.Message = Failed, g.newest.Message
	case event == EventIgnored:
		d.State, d.Message = Ignored, g.newest.Message
	case q != nil:
		d.State = cmp.Or(step, Grabbed)
		d.Messages, d.Percent = q.Messages, percent(q)
	case d.DownloadID == "" || !queueRead.After(d.GrabbedAt.Add(clockSlack)):
		d.State = Grabbed
	default:
		d.State = NotInQueue
	}
	return d
}

// percent is how much of q the client has, nil while it has not reported a
// size.
func percent(q *QueueItem) *int {
	if q.Size <= 0 || steps[q.Tracked] != Downloading {
		return nil
	}
	return new(int(100 * float64(max(q.Size-q.SizeLeft, 0)) / float64(q.Size)))
}

// inProgress reports whether the arr may still bring the release: while it
// does, the copy offers no Grab and Guard refuses one.
func (d *Download) inProgress() bool {
	switch d.State {
	case Downloading, Downloaded, ImportBlocked:
		return true
	case Grabbed:
		return d.DownloadID != ""
	default:
		return false
	}
}
