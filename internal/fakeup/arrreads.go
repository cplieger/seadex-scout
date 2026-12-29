//go:build functional || seadex_scout_e2e

package fakeup

import (
	"cmp"
	"encoding/json"
	"maps"
	"net/http"
	"slices"
	"strconv"
	"time"
)

// keyMessage is the JSON key of a message in the arrs' and AniList's answers.
const keyMessage = "message"

// ArrReads is what an arr fake answers to the arr watch's reads: its queue,
// its history and its command list.
type ArrReads struct {
	// QueueFailure, HistoryFailure and CommandsFailure, when set, answer
	// that read with the arr's own error; the other reads still answer.
	QueueFailure    *ReadFailure    `json:"queueFailure,omitempty"`
	HistoryFailure  *ReadFailure    `json:"historyFailure,omitempty"`
	CommandsFailure *ReadFailure    `json:"commandsFailure,omitempty"`
	Queue           []QueueItem     `json:"queue,omitempty"`
	History         []HistoryRecord `json:"history,omitempty"`
	Commands        []Command       `json:"commands,omitempty"`
}

// ReadFailure is an arr's error answer: Status, with Message as the
// message of the arr's error body when set.
type ReadFailure struct {
	Message string `json:"message,omitempty"`
	Status  int    `json:"status"`
}

// QueueItem is one download the arr's queue lists. A Sonarr 4 item is
// served as one row per episode, as Sonarr's queue details are.
type QueueItem struct {
	DownloadID string `json:"downloadId"`
	Title      string `json:"title"`
	Client     string `json:"downloadClient,omitempty"`
	// State is the trackedDownloadState token: downloading, importPending,
	// importing, importBlocked, imported, failedPending, failed, ignored.
	State      string          `json:"state"`
	Messages   []StatusMessage `json:"statusMessages,omitempty"`
	EpisodeIDs []int           `json:"episodeIds,omitempty"`
	SeriesID   int             `json:"seriesId,omitempty"`
	MovieID    int             `json:"movieId,omitempty"`
	Size       int64           `json:"size"`
	SizeLeft   int64           `json:"sizeLeft"`
}

// StatusMessage is one of a queue item's statusMessages.
type StatusMessage struct {
	Title    string   `json:"title"`
	Messages []string `json:"messages"`
}

// HistoryRecord is one record of the arr's history. The history read
// answers the records dated at or after its date, in date order, keeping
// the state's order between records of one date.
type HistoryRecord struct {
	Date time.Time `json:"date"`
	// Event is the eventType token as the arr sends it: grabbed,
	// downloadFolderImported, downloadFailed, downloadIgnored, ...
	Event         string `json:"event"`
	DownloadID    string `json:"downloadId,omitempty"`
	SourceTitle   string `json:"sourceTitle,omitempty"`
	GUID          string `json:"guid,omitempty"`
	Indexer       string `json:"indexer,omitempty"`
	InfoURL       string `json:"infoUrl,omitempty"`
	ReleaseSource string `json:"releaseSource,omitempty"`
	Message       string `json:"message,omitempty"`
	ID            int    `json:"id"`
	SeriesID      int    `json:"seriesId,omitempty"`
	EpisodeID     int    `json:"episodeId,omitempty"`
	MovieID       int    `json:"movieId,omitempty"`
}

// Command is one command the arr holds in memory.
type Command struct {
	Queued  time.Time `json:"queued"`
	Started time.Time `json:"started,omitzero"`
	Ended   time.Time `json:"ended,omitzero"`
	Name    string    `json:"name"`
	// Status is the arr's token: queued, started, completed, failed, ...
	Status  string `json:"status"`
	Message string `json:"message,omitempty"`
	// IDs are the series or movies the command's body names.
	IDs []int `json:"ids,omitempty"`
	ID  int   `json:"id"`
	// New is the body's isNewSeries or isNewMovie.
	New bool `json:"new,omitempty"`
}

// The wires of the two arrs' reads: Sonarr names series and episodes, and
// lists a download once per episode; Radarr names a movie.
type readsWire int

const (
	sonarrReads readsWire = iota
	radarrReads
)

// serve answers the arr watch's reads and an item's history; false leaves r to the caller.
func (a *ArrReads) serve(w http.ResponseWriter, r *http.Request, version string, wire readsWire) bool {
	switch r.URL.Path {
	case arrAPI + "queue/details":
		if !a.QueueFailure.answer(w, version) {
			writeJSON(w, version, wire.queue(a.Queue))
		}
	case arrAPI + "history/since":
		since, err := time.Parse(time.RFC3339, r.URL.Query().Get("date"))
		switch {
		case err != nil:
			arrError(w, version, http.StatusBadRequest, "date is not a date")
		case !a.HistoryFailure.answer(w, version):
			writeJSON(w, version, wire.history(a.History, since))
		}
	case arrAPI + "history/series", arrAPI + "history/movie":
		item, err := strconv.Atoi(cmp.Or(r.URL.Query().Get("seriesId"), r.URL.Query().Get("movieId")))
		switch {
		case err != nil:
			arrError(w, version, http.StatusBadRequest, "the item is not a number")
		case !a.HistoryFailure.answer(w, version):
			writeJSON(w, version, wire.history(a.ofItem(item), time.Time{}))
		}
	case arrAPI + "command":
		if r.Method != http.MethodGet {
			return false
		}
		if !a.CommandsFailure.answer(w, version) {
			writeJSON(w, version, wire.commands(a.Commands))
		}
	default:
		return false
	}
	return true
}

// ofItem is the history of one series or movie.
func (a *ArrReads) ofItem(item int) []HistoryRecord {
	return slices.DeleteFunc(slices.Clone(a.History), func(h HistoryRecord) bool { return h.SeriesID != item && h.MovieID != item })
}

// answer writes the failure when there is one; false means f is nil.
func (f *ReadFailure) answer(w http.ResponseWriter, version string) bool {
	switch {
	case f == nil:
		return false
	case f.Message == "":
		arrError(w, version, f.Status, "arr fake read failure")
	default:
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set(headerAppVersion, version)
		w.WriteHeader(f.Status)
		_ = json.NewEncoder(w).Encode(map[string]string{keyMessage: f.Message})
	}
	return true
}

func (wire readsWire) queue(items []QueueItem) []map[string]any {
	out := []map[string]any{}
	for i := range items {
		q := &items[i]
		row := map[string]any{
			"title": q.Title, "downloadId": q.DownloadID, "downloadClient": q.Client, "size": q.Size,
			"statusMessages": q.messages(),
		}
		if q.State != "" {
			row["trackedDownloadState"] = q.State
		}
		if wire == radarrReads {
			row["movieId"], row["sizeleft"] = q.MovieID, q.SizeLeft
			out = append(out, row)
			continue
		}
		row["seriesId"], row["sizeleft"] = q.SeriesID, q.SizeLeft
		if len(q.EpisodeIDs) == 0 {
			out = append(out, row)
			continue
		}
		for _, ep := range q.EpisodeIDs {
			perEpisode := maps.Clone(row)
			perEpisode["episodeId"] = ep
			out = append(out, perEpisode)
		}
	}
	return out
}

func (q *QueueItem) messages() []map[string]any {
	out := make([]map[string]any, 0, len(q.Messages))
	for _, m := range q.Messages {
		out = append(out, map[string]any{"title": m.Title, "messages": m.Messages})
	}
	return out
}

// history answers the records dated at or after since, in date order, as
// the arrs' history/since does.
func (wire readsWire) history(records []HistoryRecord, since time.Time) []map[string]any {
	kept := slices.DeleteFunc(slices.Clone(records), func(h HistoryRecord) bool { return h.Date.Before(since) })
	slices.SortStableFunc(kept, func(a, b HistoryRecord) int { return a.Date.Compare(b.Date) })
	out := make([]map[string]any, 0, len(kept))
	for i := range kept {
		h := &kept[i]
		data := map[string]string{}
		for k, v := range map[string]string{
			"guid": h.GUID, "indexer": h.Indexer, "nzbInfoUrl": h.InfoURL, "releaseSource": h.ReleaseSource, keyMessage: h.Message,
		} {
			if v != "" {
				data[k] = v
			}
		}
		row := map[string]any{
			"id": h.ID, "date": h.Date, "eventType": h.Event, "downloadId": h.DownloadID, "sourceTitle": h.SourceTitle, "data": data,
		}
		if wire == radarrReads {
			row["movieId"] = h.MovieID
		} else {
			row["seriesId"], row["episodeId"] = h.SeriesID, h.EpisodeID
		}
		out = append(out, row)
	}
	return out
}

func (wire readsWire) commands(commands []Command) []map[string]any {
	out := make([]map[string]any, 0, len(commands))
	for i := range commands {
		c := &commands[i]
		body := map[string]any{"seriesIds": c.IDs, "isNewSeries": c.New}
		if wire == radarrReads {
			body = map[string]any{"movieIds": c.IDs, "isNewMovie": c.New}
		}
		row := map[string]any{"id": c.ID, "name": c.Name, "status": c.Status, "queued": c.Queued, keyMessage: c.Message, "body": body}
		if !c.Started.IsZero() {
			row["started"] = c.Started
		}
		if !c.Ended.IsZero() {
			row["ended"] = c.Ended
		}
		out = append(out, row)
	}
	return out
}
