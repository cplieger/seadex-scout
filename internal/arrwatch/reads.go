package arrwatch

import (
	"context"
	"time"

	"github.com/cplieger/arrapi/v4"
	"github.com/cplieger/arrapi/v4/radarr"
	"github.com/cplieger/arrapi/v4/sonarr"
	"github.com/cplieger/go/callgate"
	"github.com/cplieger/seadex-scout/internal/view"
)

// Event is the kind of a history record the watch applies.
type Event int

// The history events the watch reads, by arrapi's named constants: each
// arr numbers them differently.
const (
	EventGrabbed Event = iota + 1
	EventImported
	EventFailed
	EventIgnored
)

// HistoryRecord is one history record of an arr, either wire. Item is the
// Sonarr series or Radarr movie it names; Episode is the Sonarr episode id,
// 0 for a film.
type HistoryRecord struct {
	Date       time.Time
	GUID       string
	DownloadID string
	Title      string
	Indexer    string
	InfoURL    string
	Message    string
	Source     arrapi.ReleaseSource
	Event      Event
	ID         int
	Item       int
	Episode    int
}

// QueueItem is one download the arr's queue lists. Tracked is the
// trackedDownloadState token, empty for one arrapi does not know.
type QueueItem struct {
	DownloadID string
	Tracked    string
	Messages   []string
	Size       int64
	SizeLeft   int64
}

// Arr is what the watch reads of one arr. Commands reads the arr's
// command list; a tick needs only that the read answered.
type Arr interface {
	Queue(ctx context.Context) ([]QueueItem, error)
	History(ctx context.Context, since time.Time) ([]HistoryRecord, error)
	Commands(ctx context.Context) error
}

// episodeReader is the extra read a Sonarr gives: its episode ids' season
// and number, which pick between two copies of one series.
type episodeReader interface {
	Episodes(ctx context.Context, series int) (map[int]view.Episode, error)
}

// maxStepMessages is how many of a queue item's status lines a record keeps.
const maxStepMessages = 10

// stepMessages flattens a queue item's status messages to the lines the
// arr sent, a group's title standing in for a group with no lines.
func stepMessages(groups []arrapi.StatusMessage) []string {
	var out []string
	for _, g := range groups {
		lines := g.Messages
		if len(lines) == 0 && g.Title != "" {
			lines = []string{g.Title}
		}
		for _, l := range lines {
			if len(out) == maxStepMessages {
				return out
			}
			out = append(out, l)
		}
	}
	return out
}

// gated is fn as one background call on b: each of the watch's reads is a
// call of its own on the arr's gate.
func gated[T any](ctx context.Context, b *callgate.Binding, fn func(context.Context) (T, error)) (v T, err error) {
	err = b.Call(ctx, callgate.Background, func(ctx context.Context) (err error) {
		v, err = fn(ctx)
		return err
	})
	return v, err
}

// Sonarr is the watch's reads of c, either Sonarr wire, each a call on b,
// the binding of c's key on the arr's gate.
func Sonarr(c *sonarr.Client, b *callgate.Binding) Arr { return sonarrReads{c: c, b: b} }

type sonarrReads struct {
	c *sonarr.Client
	b *callgate.Binding
}

var _ episodeReader = sonarrReads{}

func (s sonarrReads) Queue(ctx context.Context) ([]QueueItem, error) {
	items, err := gated(ctx, s.b, s.c.Queue)
	if err != nil {
		return nil, err
	}
	out := make([]QueueItem, 0, len(items))
	for i := range items {
		q := &items[i]
		out = append(out, QueueItem{DownloadID: q.DownloadID, Tracked: string(q.State), Messages: stepMessages(q.Messages), Size: q.Size, SizeLeft: q.SizeLeft})
	}
	return out, nil
}

var sonarrEvents = map[sonarr.EventType]Event{
	sonarr.EventGrabbed: EventGrabbed, sonarr.EventDownloadImported: EventImported,
	sonarr.EventDownloadFailed: EventFailed, sonarr.EventDownloadIgnored: EventIgnored,
}

func (s sonarrReads) History(ctx context.Context, since time.Time) ([]HistoryRecord, error) {
	recs, err := gated(ctx, s.b, func(ctx context.Context) ([]sonarr.HistoryRecord, error) {
		return s.c.HistorySince(ctx, since, sonarr.EventGrabbed, sonarr.EventDownloadImported, sonarr.EventDownloadFailed, sonarr.EventDownloadIgnored)
	})
	if err != nil {
		return nil, err
	}
	out := make([]HistoryRecord, 0, len(recs))
	for i := range recs {
		h := &recs[i]
		out = append(out, HistoryRecord{
			Date: h.Date, GUID: h.GUID, DownloadID: h.DownloadID, Title: h.SourceTitle, Indexer: h.Indexer, InfoURL: h.InfoURL,
			Message: h.Message, Source: h.Source, Event: sonarrEvents[h.EventType], ID: h.ID, Item: h.SeriesID, Episode: h.EpisodeID,
		})
	}
	return out, nil
}

func (s sonarrReads) Commands(ctx context.Context) error {
	_, err := gated(ctx, s.b, s.c.Commands)
	return err
}

func (s sonarrReads) Episodes(ctx context.Context, series int) (map[int]view.Episode, error) {
	eps, err := gated(ctx, s.b, func(ctx context.Context) ([]sonarr.Episode, error) { return s.c.Episodes(ctx, series) })
	if err != nil {
		return nil, err
	}
	out := make(map[int]view.Episode, len(eps))
	for i := range eps {
		out[eps[i].ID] = view.Episode{Season: eps[i].Season, Episode: eps[i].Number}
	}
	return out, nil
}

// Radarr is the watch's reads of c, each a call on b as Sonarr's are.
func Radarr(c *radarr.Client, b *callgate.Binding) Arr { return radarrReads{c: c, b: b} }

type radarrReads struct {
	c *radarr.Client
	b *callgate.Binding
}

func (r radarrReads) Queue(ctx context.Context) ([]QueueItem, error) {
	items, err := gated(ctx, r.b, r.c.Queue)
	if err != nil {
		return nil, err
	}
	out := make([]QueueItem, 0, len(items))
	for i := range items {
		q := &items[i]
		out = append(out, QueueItem{DownloadID: q.DownloadID, Tracked: string(q.State), Messages: stepMessages(q.Messages), Size: q.Size, SizeLeft: q.SizeLeft})
	}
	return out, nil
}

func (r radarrReads) Commands(ctx context.Context) error {
	_, err := gated(ctx, r.b, r.c.Commands)
	return err
}

var radarrEvents = map[radarr.EventType]Event{
	radarr.EventGrabbed: EventGrabbed, radarr.EventDownloadImported: EventImported,
	radarr.EventDownloadFailed: EventFailed, radarr.EventDownloadIgnored: EventIgnored,
}

func (r radarrReads) History(ctx context.Context, since time.Time) ([]HistoryRecord, error) {
	recs, err := gated(ctx, r.b, func(ctx context.Context) ([]radarr.HistoryRecord, error) {
		return r.c.HistorySince(ctx, since, radarr.EventGrabbed, radarr.EventDownloadImported, radarr.EventDownloadFailed, radarr.EventDownloadIgnored)
	})
	if err != nil {
		return nil, err
	}
	out := make([]HistoryRecord, 0, len(recs))
	for i := range recs {
		h := &recs[i]
		out = append(out, HistoryRecord{
			Date: h.Date, GUID: h.GUID, DownloadID: h.DownloadID, Title: h.SourceTitle, Indexer: h.Indexer, InfoURL: h.InfoURL,
			Message: h.Message, Source: h.Source, Event: radarrEvents[h.EventType], ID: h.ID, Item: h.MovieID,
		})
	}
	return out, nil
}
