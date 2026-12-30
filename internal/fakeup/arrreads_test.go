//go:build functional || seadex_scout_e2e

package fakeup_test

import (
	"errors"
	"net/http"
	"reflect"
	"testing"
	"time"

	"github.com/cplieger/arrapi/v4"
	"github.com/cplieger/arrapi/v4/radarr"
	"github.com/cplieger/arrapi/v4/sonarr"
	"github.com/cplieger/go/core/masked"
	"github.com/cplieger/seadex-scout/internal/fakeup"
)

var watchAt = time.Date(2026, 11, 1, 12, 0, 0, 0, time.UTC)

// wantStatus checks err is an answer of code with message.
func wantStatus(t *testing.T, what string, err error, code int, message string) {
	t.Helper()
	se, ok := errors.AsType[*arrapi.StatusError](err)
	if !ok || se.Code != code || se.Message != message {
		t.Errorf("%s error = %v, want a %d with message %q", what, err, code, message)
	}
}

// TestArrReadsServeTheRealClients reads each arr fake's queue, history and
// command list through arrapi, so a fake that drifts from the arr's wire
// shape fails here.
func TestArrReadsServeTheRealClients(t *testing.T) {
	f := start(t)
	history := []fakeup.HistoryRecord{
		{ID: 5, Date: watchAt.Add(-time.Hour), Event: "grabbed", GUID: "old"},
		{
			ID: 9, Date: watchAt.Add(time.Minute), Event: "grabbed", DownloadID: "HASH1", SourceTitle: "[Group] Show - 01",
			GUID: "https://tracker.example/view/1", Indexer: "Nyaa", InfoURL: "https://tracker.example/view/1", ReleaseSource: "InteractiveSearch",
			SeriesID: 7, EpisodeID: 11, MovieID: 9,
		},
		{ID: 8, Date: watchAt.Add(2 * time.Minute), Event: "downloadFailed", DownloadID: "HASH1", Message: "stalled", SeriesID: 7, EpisodeID: 11, MovieID: 9},
		{ID: 10, Date: watchAt.Add(2 * time.Minute), Event: "downloadIgnored", DownloadID: "HASH2", SeriesID: 7, EpisodeID: 12, MovieID: 9},
	}
	queue := []fakeup.QueueItem{
		{
			DownloadID: "HASH1", Title: "[Group] Show - 01-02", Client: "qBittorrent", State: "importBlocked",
			Messages:   []fakeup.StatusMessage{{Title: "Show - 01.mkv", Messages: []string{"Not an upgrade"}}},
			EpisodeIDs: []int{11, 12}, SeriesID: 7, MovieID: 9, Size: 1000, SizeLeft: 250,
		},
		{Title: "held back", State: ""},
	}
	ended := watchAt.Add(3 * time.Minute)
	commands := []fakeup.Command{{ID: 40, Name: "RefreshSeries", Status: "completed", Queued: watchAt, Ended: ended, IDs: []int{7}, New: true}}
	reads := fakeup.ArrReads{Queue: queue, History: history, Commands: commands}

	t.Run("sonarr", func(t *testing.T) {
		if err := f.Sonarr.Set(fakeup.SonarrState{ArrReads: reads}); err != nil {
			t.Fatal(err)
		}
		c, err := sonarr.New(f.Sonarr.URL(), masked.NewSecret("test-key"), sonarr.WithMaxAttempts(1))
		if err != nil {
			t.Fatal(err)
		}
		defer c.Close()
		gotQueue, err := c.Queue(t.Context())
		wantQueue := []sonarr.QueueItem{
			{
				Title: "[Group] Show - 01-02", DownloadID: "HASH1", DownloadClient: "qBittorrent", State: arrapi.DownloadImportBlocked,
				Messages:   []arrapi.StatusMessage{{Title: "Show - 01.mkv", Messages: []string{"Not an upgrade"}}},
				EpisodeIDs: []int{11, 12}, SeriesID: 7, Size: 1000, SizeLeft: 250,
			},
			{Title: "held back"},
		}
		if err != nil || !reflect.DeepEqual(gotQueue, wantQueue) {
			t.Errorf("Queue = %+v, %v\nwant %+v", gotQueue, err, wantQueue)
		}
		if got, err := c.HistoryForSeries(t.Context(), 7); err != nil || len(got) != 3 || got[0].ID != 9 {
			t.Errorf("HistoryForSeries = %+v, %v; want series 7's three records", got, err)
		}
		gotHistory, err := c.HistorySince(t.Context(), watchAt)
		wantHistory := []sonarr.HistoryRecord{
			{
				Date: watchAt.Add(time.Minute), DownloadID: "HASH1", SourceTitle: "[Group] Show - 01", GUID: "https://tracker.example/view/1",
				Indexer: "Nyaa", InfoURL: "https://tracker.example/view/1", Source: arrapi.SourceInteractiveSearch, EventType: sonarr.EventGrabbed,
				ID: 9, SeriesID: 7, EpisodeID: 11,
			},
			{Date: watchAt.Add(2 * time.Minute), DownloadID: "HASH1", Message: "stalled", EventType: sonarr.EventDownloadFailed, ID: 8, SeriesID: 7, EpisodeID: 11},
			{Date: watchAt.Add(2 * time.Minute), DownloadID: "HASH2", EventType: sonarr.EventDownloadIgnored, ID: 10, SeriesID: 7, EpisodeID: 12},
		}
		if err != nil || !reflect.DeepEqual(gotHistory, wantHistory) {
			t.Errorf("HistorySince = %+v, %v\nwant %+v", gotHistory, err, wantHistory)
		}
		gotCommands, err := c.Commands(t.Context())
		wantCommands := []sonarr.Command{{Queued: watchAt, Ended: ended, Name: "RefreshSeries", Status: arrapi.CommandCompleted, SeriesIDs: []int{7}, ID: 40, NewSeries: true}}
		if err != nil || !reflect.DeepEqual(gotCommands, wantCommands) {
			t.Errorf("Commands = %+v, %v\nwant %+v", gotCommands, err, wantCommands)
		}
	})
	t.Run("radarr", func(t *testing.T) {
		if err := f.Radarr.Set(fakeup.RadarrState{ArrReads: reads}); err != nil {
			t.Fatal(err)
		}
		c, err := radarr.New(f.Radarr.URL(), masked.NewSecret("test-key"), radarr.WithMaxAttempts(1))
		if err != nil {
			t.Fatal(err)
		}
		defer c.Close()
		gotQueue, err := c.Queue(t.Context())
		wantQueue := []radarr.QueueItem{
			{
				Title: "[Group] Show - 01-02", DownloadID: "HASH1", DownloadClient: "qBittorrent", State: arrapi.DownloadImportBlocked,
				Messages: []arrapi.StatusMessage{{Title: "Show - 01.mkv", Messages: []string{"Not an upgrade"}}},
				MovieID:  9, Size: 1000, SizeLeft: 250,
			},
			{Title: "held back"},
		}
		if err != nil || !reflect.DeepEqual(gotQueue, wantQueue) {
			t.Errorf("Queue = %+v, %v\nwant %+v", gotQueue, err, wantQueue)
		}
		if got, err := c.HistoryForMovie(t.Context(), 9); err != nil || len(got) != 3 || got[0].ID != 9 {
			t.Errorf("HistoryForMovie = %+v, %v; want movie 9's three records", got, err)
		}
		gotHistory, err := c.HistorySince(t.Context(), watchAt)
		wantHistory := []radarr.HistoryRecord{
			{
				Date: watchAt.Add(time.Minute), DownloadID: "HASH1", SourceTitle: "[Group] Show - 01", GUID: "https://tracker.example/view/1",
				Indexer: "Nyaa", InfoURL: "https://tracker.example/view/1", Source: arrapi.SourceInteractiveSearch, EventType: radarr.EventGrabbed,
				ID: 9, MovieID: 9,
			},
			{Date: watchAt.Add(2 * time.Minute), DownloadID: "HASH1", Message: "stalled", EventType: radarr.EventDownloadFailed, ID: 8, MovieID: 9},
			{Date: watchAt.Add(2 * time.Minute), DownloadID: "HASH2", EventType: radarr.EventDownloadIgnored, ID: 10, MovieID: 9},
		}
		if err != nil || !reflect.DeepEqual(gotHistory, wantHistory) {
			t.Errorf("HistorySince = %+v, %v\nwant %+v", gotHistory, err, wantHistory)
		}
		radarrCommands := []fakeup.Command{{ID: 41, Name: "RefreshMovie", Status: "started", Queued: watchAt, Started: watchAt, IDs: []int{9}, New: true}}
		if err := f.Radarr.Set(fakeup.RadarrState{Commands: radarrCommands}); err != nil {
			t.Fatal(err)
		}
		gotCommands, err := c.Commands(t.Context())
		wantCommands := []radarr.Command{{Queued: watchAt, Started: watchAt, Name: "RefreshMovie", Status: arrapi.CommandStarted, MovieIDs: []int{9}, ID: 41, NewMovie: true}}
		if err != nil || !reflect.DeepEqual(gotCommands, wantCommands) {
			t.Errorf("Commands = %+v, %v\nwant %+v", gotCommands, err, wantCommands)
		}
	})
	t.Run("each read fails on its own", func(t *testing.T) {
		if err := f.Sonarr.Set(fakeup.SonarrState{
			Series:          []fakeup.Series{{ID: 7, Title: "Show", TVDBID: 70}},
			Queue:           queue,
			QueueFailure:    &fakeup.ReadFailure{Status: http.StatusInternalServerError, Message: "queue broke"},
			HistoryFailure:  &fakeup.ReadFailure{Status: http.StatusServiceUnavailable},
			CommandsFailure: &fakeup.ReadFailure{Status: http.StatusBadGateway, Message: "commands broke"},
		}); err != nil {
			t.Fatal(err)
		}
		c, err := sonarr.New(f.Sonarr.URL(), masked.NewSecret("test-key"), sonarr.WithMaxAttempts(1))
		if err != nil {
			t.Fatal(err)
		}
		defer c.Close()
		_, err = c.Queue(t.Context())
		wantStatus(t, "Queue", err, http.StatusInternalServerError, "queue broke")
		_, err = c.HistorySince(t.Context(), watchAt)
		wantStatus(t, "HistorySince", err, http.StatusServiceUnavailable, "")
		_, err = c.Commands(t.Context())
		wantStatus(t, "Commands", err, http.StatusBadGateway, "commands broke")
		if series, err := c.Series(t.Context()); err != nil || len(series) != 1 {
			t.Errorf("Series beside the failing reads = %+v, %v", series, err)
		}
	})
}
