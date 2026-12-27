//go:build functional || seadex_scout_e2e

package fakeup

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strconv"
	"time"
)

// SeaDex fakes SeaDex's PocketBase entries collection, with each entry's
// torrents relation expanded.
type SeaDex struct{ fake[SeaDexState] }

// SeaDexState is the SeaDex fake's catalogue.
type SeaDexState struct {
	// Entries are served in this order, which is the collection's
	// (created, id) order: every record shares one created time.
	Entries []SeaDexEntry `json:"entries"`
	// Status, when non-zero, answers every entries request with it.
	Status int `json:"status,omitempty"`
}

// SeaDexEntry is one entries record.
type SeaDexEntry struct {
	Updated         time.Time       `json:"updated"`
	Notes           string          `json:"notes,omitempty"`
	TheoreticalBest string          `json:"theoreticalBest,omitempty"`
	Torrents        []SeaDexTorrent `json:"trs"`
	AniListID       int             `json:"alID"`
	Incomplete      bool            `json:"incomplete,omitempty"`
}

// SeaDexTorrent is one torrents record of an entry.
type SeaDexTorrent struct {
	ReleaseGroup string       `json:"releaseGroup"`
	Tracker      string       `json:"tracker"`
	InfoHash     string       `json:"infoHash"`
	URL          string       `json:"url"`
	Files        []SeaDexFile `json:"files"`
	Tags         []string     `json:"tags"`
	IsBest       bool         `json:"isBest"`
	DualAudio    bool         `json:"dualAudio"`
}

// SeaDexFile is one file of a torrent.
type SeaDexFile struct {
	Name   string `json:"name"`
	Length int64  `json:"length"`
}

const (
	seadexEntriesPath = "/api/collections/entries/records"
	seadexCreated     = "2024-01-01 00:00:00.000Z"
)

// The PocketBase filter clauses the app sends: the keyset cursor's id, a
// window's updated bound and an id set's alID terms. The fake reads only
// these, so a filter the app starts sending is visibly ignored.
var (
	pbCursorID = regexp.MustCompile(`id>"([^"]*)"`)
	pbUpdated  = regexp.MustCompile(`updated>"([^"]*)"`)
	pbAlID     = regexp.MustCompile(`alID=(\d+)`)
)

func newSeaDex() *SeaDex {
	f := &SeaDex{}
	f.srv = httptest.NewServer(f.handler(serveSeaDex))
	return f
}

// pbTime is PocketBase's timestamp text, which orders as the time does.
func pbTime(t time.Time) string { return t.UTC().Format("2006-01-02 15:04:05.000Z") }

type pbRecord struct {
	ID              string `json:"id"`
	Created         string `json:"created"`
	Updated         string `json:"updated"`
	Notes           string `json:"notes"`
	TheoreticalBest string `json:"theoreticalBest"`
	Expand          struct {
		Trs []SeaDexTorrent `json:"trs"`
	} `json:"expand"`
	AlID       int  `json:"alID"`
	Incomplete bool `json:"incomplete"`
}

func serveSeaDex(w http.ResponseWriter, r *http.Request, s *SeaDexState) {
	if r.URL.Path != seadexEntriesPath {
		http.NotFound(w, r)
		return
	}
	if s.Status != 0 {
		http.Error(w, "seadex fake failure", s.Status)
		return
	}
	q := r.URL.Query()
	after, since, ids := pbFilter(q.Get("filter"))
	perPage, err := strconv.Atoi(q.Get("perPage"))
	if err != nil || perPage < 1 {
		perPage = 30
	}
	selected := []pbRecord{}
	for i := range s.Entries {
		e := &s.Entries[i]
		id, updated := fmt.Sprintf("%015d", i+1), pbTime(e.Updated)
		if id <= after || (since != "" && updated <= since) || (ids != nil && !ids[e.AniListID]) {
			continue
		}
		rec := pbRecord{
			ID: id, Created: seadexCreated, Updated: updated, Notes: e.Notes,
			TheoreticalBest: e.TheoreticalBest, AlID: e.AniListID, Incomplete: e.Incomplete,
		}
		rec.Expand.Trs = wireTorrents(e.Torrents)
		selected = append(selected, rec)
	}
	total := len(selected)
	if len(selected) > perPage {
		selected = selected[:perPage]
	}
	writeJSON(w, "", map[string]any{
		"page": 1, "perPage": perPage, "totalItems": total,
		"totalPages": (total + perPage - 1) / perPage, "items": selected,
	})
}

// pbFilter reads the filter clauses the app sends: the keyset cursor's id,
// the window's updated time, and the id set (nil when none is named).
func pbFilter(filter string) (after, since string, ids map[int]bool) {
	if m := pbCursorID.FindStringSubmatch(filter); m != nil {
		after = m[1]
	}
	if m := pbUpdated.FindStringSubmatch(filter); m != nil {
		since = m[1]
	}
	for _, m := range pbAlID.FindAllStringSubmatch(filter, -1) {
		if ids == nil {
			ids = map[int]bool{}
		}
		id, _ := strconv.Atoi(m[1])
		ids[id] = true
	}
	return after, since, ids
}

// wireTorrents is ts as PocketBase sends them: a list member is always an
// array, never null.
func wireTorrents(ts []SeaDexTorrent) []SeaDexTorrent {
	out := make([]SeaDexTorrent, len(ts))
	for i, t := range ts {
		if t.Files == nil {
			t.Files = []SeaDexFile{}
		}
		if t.Tags == nil {
			t.Tags = []string{}
		}
		out[i] = t
	}
	return out
}
