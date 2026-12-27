//go:build functional || seadex_scout_e2e

package fakeup

import (
	"net/http"
	"net/http/httptest"
	"slices"
	"strconv"
	"strings"
	"time"
)

// Sonarr fakes Sonarr 4 over its API v3: detection, tags, the series list,
// a series by id, a series' episodes and episode files, and the arr watch's
// reads.
type Sonarr struct{ fake[SonarrState] }

// Radarr fakes Radarr over its API v3: detection, tags, the movie list, a
// movie by id, and the arr watch's reads.
type Radarr struct{ fake[RadarrState] }

// ArrAccess is how an arr fake answers before it reads its library.
type ArrAccess struct {
	// APIKey, when set, is the one X-Api-Key accepted; any other request
	// answers 401.
	APIKey string `json:"apiKey,omitempty"`
	// Status, when non-zero, answers the library list with it.
	Status int `json:"status,omitempty"`
	// DelayMS holds every answer this long, or until the request ends, so
	// the client's own timeout fires first.
	DelayMS int `json:"delayMs,omitempty"`
}

// SonarrState is the Sonarr fake's library.
type SonarrState struct {
	Series []Series `json:"series"`
	ArrReads
	ArrAccess
}

// RadarrState is the Radarr fake's library.
type RadarrState struct {
	Movies []Movie `json:"movies"`
	ArrReads
	ArrAccess
}

// Series is one Sonarr series with its files.
type Series struct {
	Title string    `json:"title"`
	Files []ArrFile `json:"files"`
	// Episodes, when set, is the episode list served and decides the
	// seasons; otherwise each file's Episodes are served as its own.
	Episodes []Episode `json:"episodes,omitempty"`
	ID       int       `json:"id"`
	TVDBID   int       `json:"tvdbId"`
	Year     int       `json:"year,omitempty"`
}

// Episode is one Sonarr episode; FileID 0 is an episode with no file.
type Episode struct {
	ID     int `json:"id"`
	Season int `json:"season"`
	Number int `json:"number"`
	TVDBID int `json:"tvdbId,omitempty"`
	FileID int `json:"fileId,omitempty"`
}

// Movie is one Radarr movie, with its file when File is set.
type Movie struct {
	File   *ArrFile `json:"file,omitempty"`
	Title  string   `json:"title"`
	ID     int      `json:"id"`
	TMDBID int      `json:"tmdbId"`
	Year   int      `json:"year,omitempty"`
}

// ArrFile is one file an arr holds. A series file covers Episodes of
// Season; a movie file leaves both unset.
type ArrFile struct {
	Path     string `json:"path"`
	Group    string `json:"group,omitempty"`
	Episodes []int  `json:"episodes,omitempty"`
	Season   int    `json:"season,omitempty"`
	Size     int64  `json:"size"`
	// ID is the arr's file id; 0 numbers it from its owner's id.
	ID int `json:"id,omitempty"`
}

const (
	headerAppVersion = "X-Application-Version"
	headerAPIKey     = "X-Api-Key" //nolint:gosec // G101: a header name, not a credential
	sonarrVersion    = "4.0.20.3014"
	radarrVersion    = "6.4.4.10685"
	arrAPI           = "/api/v3/"
)

func newSonarr() *Sonarr {
	f := &Sonarr{}
	f.srv = httptest.NewServer(f.handler(serveSonarr))
	return f
}

func newRadarr() *Radarr {
	f := &Radarr{}
	f.srv = httptest.NewServer(f.handler(serveRadarr))
	return f
}

// admit holds the answer for DelayMS and refuses a wrong API key; false
// means the request is answered.
func (a *ArrAccess) admit(w http.ResponseWriter, r *http.Request, version string) bool {
	if a.DelayMS > 0 {
		t := time.NewTimer(time.Duration(a.DelayMS) * time.Millisecond)
		defer t.Stop()
		select {
		case <-r.Context().Done():
			return false
		case <-t.C:
		}
	}
	if a.APIKey != "" && r.Header.Get(headerAPIKey) != a.APIKey {
		arrError(w, version, http.StatusUnauthorized, "Unauthorized")
		return false
	}
	return true
}

// arrError is the arr's own error answer: it carries the version header,
// which is how arrapi tells the arr's answer from a proxy's.
func arrError(w http.ResponseWriter, version string, status int, msg string) {
	w.Header().Set(headerAppVersion, version)
	http.Error(w, msg, status)
}

// serveDetection answers the routes every arr shares; false leaves r to the
// caller.
func serveDetection(w http.ResponseWriter, r *http.Request, app, version string) bool {
	switch r.URL.Path {
	case "/api":
		writeJSON(w, version, map[string]any{"current": "v3", "deprecated": []string{}})
	case arrAPI + "system/status":
		writeJSON(w, version, map[string]string{"appName": app, "version": version})
	case arrAPI + "tag":
		writeJSON(w, version, []any{})
	default:
		return false
	}
	return true
}

func serveSonarr(w http.ResponseWriter, r *http.Request, s *SonarrState) {
	if !s.admit(w, r, sonarrVersion) || serveDetection(w, r, "Sonarr", sonarrVersion) ||
		s.serve(w, r, sonarrVersion, sonarrReads) {
		return
	}
	seriesID, _ := strconv.Atoi(r.URL.Query().Get("seriesId"))
	switch r.URL.Path {
	case arrAPI + "series":
		if s.Status != 0 {
			arrError(w, sonarrVersion, s.Status, "sonarr fake failure")
			return
		}
		out := []map[string]any{}
		for i := range s.Series {
			out = append(out, s.Series[i].wire())
		}
		writeJSON(w, sonarrVersion, out)
	case arrAPI + "episodefile":
		writeJSON(w, sonarrVersion, s.episodeFiles(seriesID))
	case arrAPI + "episode":
		out := []map[string]any{}
		if x := s.find(seriesID); x != nil {
			out = x.episodes()
		}
		writeJSON(w, sonarrVersion, out)
	default:
		id, ok := byIDPath(r.URL.Path, arrAPI+"series/")
		switch x := s.find(id); {
		case !ok:
			http.NotFound(w, r)
		case x == nil:
			arrError(w, sonarrVersion, http.StatusNotFound, "not found")
		default:
			writeJSON(w, sonarrVersion, x.wire())
		}
	}
}

func serveRadarr(w http.ResponseWriter, r *http.Request, s *RadarrState) {
	if !s.admit(w, r, radarrVersion) || serveDetection(w, r, "Radarr", radarrVersion) ||
		s.serve(w, r, radarrVersion, radarrReads) {
		return
	}
	id, byID := byIDPath(r.URL.Path, arrAPI+"movie/")
	switch {
	case r.URL.Path == arrAPI+"movie":
		if s.Status != 0 {
			arrError(w, radarrVersion, s.Status, "radarr fake failure")
			return
		}
		out := []map[string]any{}
		for i := range s.Movies {
			out = append(out, s.Movies[i].wire())
		}
		writeJSON(w, radarrVersion, out)
	case byID:
		i := slices.IndexFunc(s.Movies, func(m Movie) bool { return m.ID == id })
		if i < 0 {
			arrError(w, radarrVersion, http.StatusNotFound, "not found")
			return
		}
		writeJSON(w, radarrVersion, s.Movies[i].wire())
	default:
		http.NotFound(w, r)
	}
}

// byIDPath parses the id of a by-id path under prefix.
func byIDPath(path, prefix string) (int, bool) {
	rest, ok := strings.CutPrefix(path, prefix)
	if !ok {
		return 0, false
	}
	id, err := strconv.Atoi(rest)
	return id, err == nil
}

func (s *SonarrState) find(id int) *Series {
	i := slices.IndexFunc(s.Series, func(x Series) bool { return x.ID == id })
	if i < 0 {
		return nil
	}
	return &s.Series[i]
}

// id is the file's arr id: its own, or its owner's id times 1000 plus its
// index plus one.
func (f *ArrFile) id(owner, i int) int {
	if f.ID != 0 {
		return f.ID
	}
	return owner*1000 + i + 1
}

func (f *ArrFile) wire(id int) map[string]any {
	out := map[string]any{
		"id": id, "relativePath": f.Path, "path": "/media/" + f.Path, "releaseGroup": f.Group,
		"size": f.Size, "quality": map[string]any{"revision": map[string]int{"version": 1}},
	}
	if f.Season != 0 {
		out["seasonNumber"] = f.Season
	}
	return out
}

// episodeFiles are the episode files of series id, none for an unknown id.
func (s *SonarrState) episodeFiles(id int) []map[string]any {
	out := []map[string]any{}
	if x := s.find(id); x != nil {
		for i := range x.Files {
			out = append(out, x.Files[i].wire(x.Files[i].id(x.ID, i)))
		}
	}
	return out
}

func (x *Series) wire() map[string]any {
	nums := x.seasons()
	seasons := make([]map[string]int, 0, len(nums))
	for _, n := range nums {
		seasons = append(seasons, map[string]int{"seasonNumber": n})
	}
	return map[string]any{
		"id": x.ID, keyTitle: x.Title, "titleSlug": strconv.Itoa(x.ID), "tvdbId": x.TVDBID, keyYear: x.Year,
		"seasons": seasons, "tags": []int{}, "statistics": map[string]int{"episodeFileCount": x.episodeFileCount()},
	}
}

// seasons are the season numbers x's episodes name, ascending; season 1
// alone when Episodes is unset.
func (x *Series) seasons() []int {
	if x.Episodes == nil {
		return []int{1}
	}
	var nums []int
	for _, e := range x.Episodes {
		if !slices.Contains(nums, e.Season) {
			nums = append(nums, e.Season)
		}
	}
	slices.Sort(nums)
	return nums
}

// episodeFileCount is how many of x's episodes have a file.
func (x *Series) episodeFileCount() int {
	n := 0
	if x.Episodes == nil {
		for _, f := range x.Files {
			n += len(f.Episodes)
		}
		return n
	}
	for _, e := range x.Episodes {
		if e.FileID != 0 {
			n++
		}
	}
	return n
}

// episodes are x's episodes in Sonarr's wire shape: Episodes as given, or
// one episode per number each file covers.
func (x *Series) episodes() []map[string]any {
	ep := func(id, season, number, tvdb, file int) map[string]any {
		out := map[string]any{
			"id": id, "seriesId": x.ID, "seasonNumber": season, "episodeNumber": number,
			"episodeFileId": file, "hasFile": file != 0,
		}
		if tvdb != 0 {
			out["tvdbId"] = tvdb
		}
		return out
	}
	out := []map[string]any{}
	if x.Episodes != nil {
		for _, e := range x.Episodes {
			out = append(out, ep(e.ID, e.Season, e.Number, e.TVDBID, e.FileID))
		}
		return out
	}
	for i := range x.Files {
		f := &x.Files[i]
		for _, n := range f.Episodes {
			out = append(out, ep(x.ID*10000+f.Season*1000+n, f.Season, n, 0, f.id(x.ID, i)))
		}
	}
	return out
}

func (m *Movie) wire() map[string]any {
	out := map[string]any{"id": m.ID, keyTitle: m.Title, "tmdbId": m.TMDBID, keyYear: m.Year, "tags": []int{}, "hasFile": m.File != nil}
	if m.File != nil {
		out["movieFile"] = m.File.wire(m.File.id(m.ID, 0))
	}
	return out
}
