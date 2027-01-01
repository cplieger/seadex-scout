// Package arrwatch is the arr watch: each enabled arr's queue and last week
// of history read every 60 seconds and handed to the grab log, and when a
// failing watch turns its component Degraded.
package arrwatch

import (
	"context"
	"maps"
	"slices"
	"time"

	"github.com/cplieger/arrapi/v4"
	"github.com/cplieger/arrapi/v4/radarr"
	"github.com/cplieger/arrapi/v4/sonarr"
	"github.com/cplieger/go/callgate"
	"github.com/cplieger/seadex-scout/internal/grablog"
	"github.com/cplieger/seadex-scout/internal/view"
)

// Arr is what the watch reads of one arr.
type Arr interface {
	Queue(ctx context.Context) ([]grablog.QueueItem, error)
	History(ctx context.Context, since time.Time) ([]grablog.HistoryRecord, error)
	// ItemHistory is the whole history of one series or movie.
	ItemHistory(ctx context.Context, item int) ([]grablog.HistoryRecord, error)
}

// episodeReader is the extra read a Sonarr gives: its episode ids' season
// and number, which tell whose copy a download is.
type episodeReader interface {
	Episodes(ctx context.Context, series int) (map[int]view.Episode, error)
}

func firstOf(ids []int) int {
	if len(ids) == 0 {
		return 0
	}
	return ids[0]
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
func gated[T any](ctx context.Context, b *callgate.Binding, fn func(context.Context) (T, error)) (T, error) {
	return as(ctx, callgate.Background, b, fn)
}

// first is fn as the first call of a tick. It passes the cooldown that keeps the checks away from
// an arr that fails: one small question a minute is no load, and it finds out that the arr is back.
func first[T any](ctx context.Context, b *callgate.Binding, fn func(context.Context) (T, error)) (T, error) {
	return as(ctx, callgate.Person, b, fn)
}

func as[T any](ctx context.Context, class callgate.Class, b *callgate.Binding, fn func(context.Context) (T, error)) (v T, err error) {
	err = b.Call(ctx, class, func(ctx context.Context) (err error) {
		v, err = fn(ctx)
		return err
	})
	return v, err
}

// asked is fn as one call on b that a person waits for, bounded by itemTimeout.
func asked[T any](ctx context.Context, b *callgate.Binding, fn func(context.Context) (T, error)) (T, error) {
	v, _, err := callgate.ReadSource(ctx, itemTimeout, b, func(ctx context.Context) (T, bool, error) {
		v, err := fn(ctx)
		return v, err == nil, err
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

func (s sonarrReads) Queue(ctx context.Context) ([]grablog.QueueItem, error) {
	items, err := first(ctx, s.b, s.c.Queue)
	if err != nil {
		return nil, err
	}
	out := make([]grablog.QueueItem, 0, len(items))
	for i := range items {
		q := &items[i]
		out = append(out, grablog.QueueItem{DownloadID: q.DownloadID, Title: q.Title, Tracked: string(q.State), Messages: stepMessages(q.Messages), Size: q.Size, SizeLeft: q.SizeLeft, Item: q.SeriesID, Episode: firstOf(q.EpisodeIDs)})
	}
	return out, nil
}

var sonarrEvents = map[sonarr.EventType]grablog.Event{
	sonarr.EventGrabbed: grablog.EventGrabbed, sonarr.EventDownloadImported: grablog.EventImported,
	sonarr.EventDownloadFailed: grablog.EventFailed, sonarr.EventDownloadIgnored: grablog.EventIgnored,
	sonarr.EventFolderImported: grablog.EventFilesChanged, sonarr.EventFileDeleted: grablog.EventFilesChanged,
}

func (s sonarrReads) History(ctx context.Context, since time.Time) ([]grablog.HistoryRecord, error) {
	recs, err := gated(ctx, s.b, func(ctx context.Context) ([]sonarr.HistoryRecord, error) {
		return s.c.HistorySince(ctx, since, slices.Collect(maps.Keys(sonarrEvents))...)
	})
	return sonarrRecords(recs), err
}

func (s sonarrReads) ItemHistory(ctx context.Context, series int) ([]grablog.HistoryRecord, error) {
	recs, err := asked(ctx, s.b, func(ctx context.Context) ([]sonarr.HistoryRecord, error) {
		return s.c.HistoryForSeries(ctx, series, slices.Collect(maps.Keys(sonarrEvents))...)
	})
	return sonarrRecords(recs), err
}

func sonarrRecords(recs []sonarr.HistoryRecord) []grablog.HistoryRecord {
	out := make([]grablog.HistoryRecord, 0, len(recs))
	for i := range recs {
		h := &recs[i]
		out = append(out, grablog.HistoryRecord{
			Date: h.Date, GUID: h.GUID, DownloadID: h.DownloadID, Title: h.SourceTitle, Indexer: h.Indexer, InfoURL: h.InfoURL,
			Message: h.Message, Event: sonarrEvents[h.EventType], ID: h.ID, Item: h.SeriesID, Episode: h.EpisodeID,
		})
	}
	return out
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

func (r radarrReads) Queue(ctx context.Context) ([]grablog.QueueItem, error) {
	items, err := first(ctx, r.b, r.c.Queue)
	if err != nil {
		return nil, err
	}
	out := make([]grablog.QueueItem, 0, len(items))
	for i := range items {
		q := &items[i]
		out = append(out, grablog.QueueItem{DownloadID: q.DownloadID, Title: q.Title, Tracked: string(q.State), Messages: stepMessages(q.Messages), Size: q.Size, SizeLeft: q.SizeLeft, Item: q.MovieID})
	}
	return out, nil
}

var radarrEvents = map[radarr.EventType]grablog.Event{
	radarr.EventGrabbed: grablog.EventGrabbed, radarr.EventDownloadImported: grablog.EventImported,
	radarr.EventDownloadFailed: grablog.EventFailed, radarr.EventDownloadIgnored: grablog.EventIgnored,
	radarr.EventFolderImported: grablog.EventFilesChanged, radarr.EventFileDeleted: grablog.EventFilesChanged,
}

func (r radarrReads) History(ctx context.Context, since time.Time) ([]grablog.HistoryRecord, error) {
	recs, err := gated(ctx, r.b, func(ctx context.Context) ([]radarr.HistoryRecord, error) {
		return r.c.HistorySince(ctx, since, slices.Collect(maps.Keys(radarrEvents))...)
	})
	return radarrRecords(recs), err
}

func (r radarrReads) ItemHistory(ctx context.Context, movie int) ([]grablog.HistoryRecord, error) {
	recs, err := asked(ctx, r.b, func(ctx context.Context) ([]radarr.HistoryRecord, error) {
		return r.c.HistoryForMovie(ctx, movie, slices.Collect(maps.Keys(radarrEvents))...)
	})
	return radarrRecords(recs), err
}

func radarrRecords(recs []radarr.HistoryRecord) []grablog.HistoryRecord {
	out := make([]grablog.HistoryRecord, 0, len(recs))
	for i := range recs {
		h := &recs[i]
		out = append(out, grablog.HistoryRecord{
			Date: h.Date, GUID: h.GUID, DownloadID: h.DownloadID, Title: h.SourceTitle, Indexer: h.Indexer, InfoURL: h.InfoURL,
			Message: h.Message, Event: radarrEvents[h.EventType], ID: h.ID, Item: h.MovieID,
		})
	}
	return out
}
