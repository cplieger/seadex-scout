package main

import (
	"cmp"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net"
	"net/http"
	"net/http/httptest"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/cplieger/animap/mapread"
	"github.com/cplieger/seadex-scout/internal/mapping"
	"github.com/cplieger/seadex-scout/internal/seadex"
)

// upstreamFakes are httptest fakes of SeaDex, AniList, the animap release,
// Sonarr, Radarr and Prowlarr's Torznab search. Each answers from the
// fixture its setters hold, in the upstream's wire shape, so the daemon's
// real clients decode it.
type upstreamFakes struct {
	seadex, anilist, animap, sonarr, radarr, prowlarr *httptest.Server

	// episodeStatus answers a series' episode files with the status, by
	// series id.
	episodeStatus map[int]int

	media map[int]fakeMedia
	// aniListTransient are the AniList ids whose lookups fail with a 503.
	aniListTransient map[int]bool
	catalogue        []fakeRecord
	series           []fakeSeries
	movies           []fakeMovie
	mappingDoc       []byte
	// mappingTag is the release mappingDoc is served as; "" is fakeAnimapTag.
	mappingTag string

	// Non-zero: that upstream's list answers this status.
	seadexStatus, sonarrStatus, radarrStatus int
	// away is the arr that answers none of the watch's reads.
	away string
	// sonarrError, when set, is the message of Sonarr's failing series
	// list, in Sonarr's error body.
	sonarrError string
	// sonarrKey, when set, is the only API key Sonarr accepts.
	sonarrKey string
	// sonarrRetryAfter, non-zero, answers every Sonarr request 429 with this
	// Retry-After in seconds.
	sonarrRetryAfter int
	// prowlarrStatus, non-zero, answers every Prowlarr request.
	prowlarrStatus int
	// prowlarrPathStatus, non-zero for a request path, answers the requests
	// to that path.
	prowlarrPathStatus map[string]int
	// prowlarrBody, when set, is the whole 200 answer of every search.
	prowlarrBody string
	// prowlarrSeen are the requests Prowlarr answered, in order.
	prowlarrSeen []prowlarrRequest
	// prowlarrItems are the <item> elements Prowlarr's searches answer, with
	// @ORIGIN@ for the fake's own origin and @KEY@ for the API key the request
	// sent, as Prowlarr writes both into its download links.
	prowlarrItems string
	// mappingStatus, non-zero, answers animap's latest-release lookup.
	mappingStatus int

	// sonarrV5 serves Sonarr 5 over /api/v5, whose series carry their
	// AniList ids and episode order; otherwise Sonarr 4 over /api/v3.
	sonarrV5 bool

	// held parks the next request to a fake, by fake name (hold).
	held map[string]*heldRequest

	// reads are what each arr answers the arr watch, by arr name.
	reads map[string]*arrReads
	// watchReads are the arr watch's reads each arr answered, in order.
	watchReads []watchRead

	anilistCalls int
	// calls counts the requests to every fake but AniList's, and writes
	// those of them that were not a GET.
	calls, writes int
	// byFake counts the requests to each fake, by fake name.
	byFake map[string]int
	mu     sync.Mutex
}

// heldRequest is one parked request: reached closes when it arrives, and it
// is answered once release closes, or dropped when its context ends.
type heldRequest struct {
	reached, release chan struct{}
}

// fakeRecord is one SeaDex entry with its PocketBase updated time.
type fakeRecord struct {
	updated string
	entry   seadex.Entry
}

// fakeMedia is one AniList media record.
type fakeMedia struct {
	Romaji string
	Format string
	Year   int
}

// fakeFile is one file an arr holds. A series file covers Episodes of Season.
type fakeFile struct {
	Path     string
	Group    string
	Episodes []int
	Season   int
	Size     int64
	// ID is the arr's file id; 0 numbers it by fileID.
	ID int
	// Revision is the quality revision's version: 0 is the arr's default 1,
	// and -1 sends no revision.
	Revision int
}

// fakeSeries is one Sonarr series with its files. Episodes, when set, is
// the episode list served and decides the seasons; otherwise each file's
// Episodes are served as its own.
type fakeSeries struct {
	Title    string
	Files    []fakeFile
	Episodes []fakeEpisode
	// AniListIDs are served by Sonarr 5 only.
	AniListIDs []int
	// OffSeasons are the seasons switched to not monitored, their episodes too.
	OffSeasons []int
	ID         int
	TVDBID     int
	Year       int
	Off        bool
}

// fakeEpisode is one Sonarr episode; FileID 0 is an episode with no file.
type fakeEpisode struct {
	ID, Season, Number, TVDBID, FileID int
	Off                                bool
}

// fakeMovie is one Radarr movie, with its file when File is set.
type fakeMovie struct {
	File   *fakeFile
	Title  string
	ID     int
	TMDBID int
	Year   int
	Off    bool
	// NoDetails leaves the file out of the answer, which says that there is one.
	NoDetails bool
}

// arrReads are an arr's queue and history, as the arr watch reads them; its
// command list is always empty.
type arrReads struct {
	queue   []fakeDownload
	history []fakeHistory
	// itemStatus, when set, answers the history of one item with that status.
	itemStatus int
}

// fakeDownload is one download an arr's queue lists, of Item (a series or a
// movie id) and, on Sonarr, of Episodes (episode ids). State is the
// trackedDownloadState token; Messages are its status lines.
type fakeDownload struct {
	ID       string
	State    string
	Episodes []int
	Messages []string
	Item     int
	Size     int64
	Left     int64
}

// fakeHistory is one history record of Item (a series or a movie id) and,
// on Sonarr, of Episode. Event is the eventType token; a grabbed record
// carries GUID, InfoURL and Source in its data, a failed or ignored one its
// Message.
type fakeHistory struct {
	Date       time.Time
	Event      string
	DownloadID string
	Title      string
	GUID       string
	InfoURL    string
	Source     string
	Message    string
	ID         int
	Item       int
	Episode    int
}

const (
	fakeSonarrVersion  = "4.0.20.3014"
	fakeRadarrVersion  = "6.4.4.10685"
	fakeSonarr5Version = "5.0.0.2701"
	fakeAnimapTag      = "v2026.10.17"
	fakeSeaDexCreated  = "2024-01-01 00:00:00.000Z"
)

// newUpstreamFakes starts the five fakes with an empty fixture: no SeaDex
// entry, an empty animap document, no series and no movie.
func newUpstreamFakes(t harnessT) *upstreamFakes {
	t.Helper()
	u := &upstreamFakes{media: map[int]fakeMedia{}}
	u.setMapping(t, &mapread.Document{})
	u.seadex = httptest.NewServer(u.gate(fakeSeaDex, u.serveSeaDex))
	u.anilist = httptest.NewServer(http.HandlerFunc(u.serveAniList))
	u.animap = httptest.NewTLSServer(u.gate(fakeAnimap, u.serveAnimap))
	u.sonarr = httptest.NewServer(u.gate(fakeSonarr, u.serveSonarr))
	u.radarr = httptest.NewServer(u.gate(fakeRadarr, u.serveRadarr))
	u.prowlarr = httptest.NewServer(u.gate(fakeProwlarr, u.serveProwlarr))
	for _, s := range []*httptest.Server{u.seadex, u.anilist, u.animap, u.sonarr, u.radarr, u.prowlarr} {
		t.Cleanup(s.Close)
	}
	return u
}

// refusePort closes s and keeps its port bound until the test ends, so that
// no fake of a test beside this one gets it and answers there.
func refusePort(t *testing.T, s *httptest.Server) {
	t.Helper()
	port := s.Listener.Addr().(*net.TCPAddr).Port
	s.Close()
	fd, err := syscall.Socket(syscall.AF_INET, syscall.SOCK_STREAM|syscall.SOCK_CLOEXEC, 0)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = syscall.Close(fd) })
	if err := syscall.SetsockoptInt(fd, syscall.SOL_SOCKET, syscall.SO_REUSEADDR, 1); err != nil {
		t.Fatal(err)
	}
	if err := syscall.Bind(fd, &syscall.SockaddrInet4{Port: port, Addr: [4]byte{127, 0, 0, 1}}); err != nil {
		t.Fatal(err)
	}
}

// The fakes hold can park, one per fetch of a full check.
const (
	fakeSeaDex   = "seadex"
	fakeSonarr   = "sonarr"
	fakeRadarr   = "radarr"
	fakeAnimap   = "animap"
	fakeProwlarr = "prowlarr"
)

// hold parks the next request to the named fake. reached closes when the
// request arrives; release answers it, and a second call does nothing.
func (u *upstreamFakes) hold(name string) (reached <-chan struct{}, release func()) {
	h := &heldRequest{reached: make(chan struct{}), release: make(chan struct{})}
	u.mu.Lock()
	if u.held == nil {
		u.held = map[string]*heldRequest{}
	}
	u.held[name] = h
	u.mu.Unlock()
	var once sync.Once
	return h.reached, func() { once.Do(func() { close(h.release) }) }
}

// gate serves next, first parking the request hold armed for name.
func (u *upstreamFakes) gate(name string, next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		u.mu.Lock()
		u.calls++
		if u.byFake == nil {
			u.byFake = map[string]int{}
		}
		u.byFake[name]++
		if r.Method != http.MethodGet {
			u.writes++
		}
		h := u.held[name]
		delete(u.held, name)
		u.mu.Unlock()
		if h != nil {
			close(h.reached)
			select {
			case <-h.release:
			case <-r.Context().Done():
				return
			}
		}
		next(w, r)
	}
}

// upstreams points compose at the fakes. The animap fake is TLS, as
// mapread.Source requires, so the transport trusts its certificate.
func (u *upstreamFakes) upstreams() upstreams {
	return upstreams{
		transport: u.animap.Client().Transport,
		seadex:    u.seadex.URL,
		anilist:   u.anilist.URL,
		mapping:   mapread.Source{Repo: mapping.DefaultRepo, Base: u.animap.URL},
	}
}

// Hosts the in-memory fakes answer on.
const (
	memorySeaDex  = "seadex.test"
	memoryAniList = "anilist.test"
	memoryAnimap  = "animap.test"
	// memoryProwlarr is the indexer's Prowlarr, which a test's Indexer part
	// names.
	memoryProwlarr = "prowlarr.test"
)

// newMemoryFakes are the fakes with no listener, which memoryUpstreams
// serves in memory: a synctest bubble's goroutines never park on a
// socket. No arr is served, so a harness over them disables both arrs.
func newMemoryFakes(t harnessT) *upstreamFakes {
	t.Helper()
	u := &upstreamFakes{media: map[int]fakeMedia{}}
	u.setMapping(t, &mapread.Document{})
	return u
}

// memoryUpstreams points compose at u's SeaDex, AniList, animap and
// Prowlarr handlers through transports that call them in process.
func (u *upstreamFakes) memoryUpstreams() upstreams {
	return upstreams{
		transport: memoryTransport{
			memorySeaDex:  u.gate(fakeSeaDex, u.serveSeaDex),
			memoryAniList: http.HandlerFunc(u.serveAniList),
			memoryAnimap:  u.gate(fakeAnimap, u.serveAnimap),
		},
		prowlarr: memoryTransport{memoryProwlarr: u.gate(fakeProwlarr, u.serveProwlarr)},
		seadex:   "http://" + memorySeaDex,
		anilist:  "http://" + memoryAniList,
		mapping:  mapread.Source{Repo: mapping.DefaultRepo, Base: "https://" + memoryAnimap},
	}
}

// memoryTransport answers each request with its host's handler.
type memoryTransport map[string]http.Handler

func (m memoryTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	h, ok := m[r.URL.Host]
	if !ok {
		return nil, fmt.Errorf("test: no in-memory fake at %s", r.URL.Host)
	}
	in := r.Clone(r.Context())
	in.Host, in.RequestURI = r.URL.Host, r.URL.RequestURI()
	w := httptest.NewRecorder()
	h.ServeHTTP(w, in)
	res := w.Result()
	res.Request = r
	return res, nil
}

// errNoIdP is every OIDC call of a harness given no IdP, so no test
// reaches the network.
var errNoIdP = errors.New("test: no IdP")

type noIdP struct{}

func (noIdP) RoundTrip(*http.Request) (*http.Response, error) { return nil, errNoIdP }

// setCatalogue replaces SeaDex's entries, each updated at updated.
func (u *upstreamFakes) setCatalogue(updated time.Time, entries ...seadex.Entry) {
	u.mu.Lock()
	defer u.mu.Unlock()
	u.catalogue = u.catalogue[:0]
	for i := range entries {
		u.catalogue = append(u.catalogue, fakeRecord{entry: entries[i], updated: pbTime(updated)})
	}
}

// editEntry applies edit to the served entry of aniListID and marks it
// updated at updated, the time a quick check's window reads.
func (u *upstreamFakes) editEntry(aniListID int, updated time.Time, edit func(*seadex.Entry)) {
	u.mu.Lock()
	defer u.mu.Unlock()
	for i := range u.catalogue {
		if r := &u.catalogue[i]; r.entry.AniListID == aniListID {
			edit(&r.entry)
			r.updated = pbTime(updated)
		}
	}
}

// setMapping serves doc as the latest animap release. The fixed header
// fields mapread.Encode requires are filled in when unset.
func (u *upstreamFakes) setMapping(t harnessT, doc *mapread.Document) {
	t.Helper()
	d := *doc
	d.Version = 2 // the format animap publishes
	if d.GeneratedAt == "" {
		d.GeneratedAt = "2026-10-17T00:00:00Z"
	}
	d.Sources = mapread.Sources{Mapping: mapread.MappingSource{Revision: "r"}, AniDB: mapread.AniDBSource{TitlesDump: "2026-10-17"}}
	d.Attribution = mapread.Attribution{License: "ODbL-1.0", LicenseURL: "u", ContentsLicense: "DbCL-1.0", ContentsLicenseURL: "u", Notice: "n"}
	if d.Anime == nil {
		d.Anime = []mapread.Anime{}
	}
	if d.Entries == nil {
		d.Entries = []mapread.Entry{}
	}
	b, err := mapread.Encode(&d)
	if err != nil {
		t.Fatal(err)
	}
	u.mu.Lock()
	defer u.mu.Unlock()
	u.mappingDoc = b
}

// setMappingRelease serves doc as a new animap release named tag.
func (u *upstreamFakes) setMappingRelease(t harnessT, doc *mapread.Document, tag string) {
	t.Helper()
	u.setMapping(t, doc)
	u.mu.Lock()
	defer u.mu.Unlock()
	u.mappingTag = tag
}

func (u *upstreamFakes) setSeries(series ...fakeSeries) {
	u.mu.Lock()
	defer u.mu.Unlock()
	u.series = slices.Clone(series)
}

func (u *upstreamFakes) setMovies(movies ...fakeMovie) {
	u.mu.Lock()
	defer u.mu.Unlock()
	u.movies = slices.Clone(movies)
}

func (u *upstreamFakes) setMedia(id int, m fakeMedia) {
	u.mu.Lock()
	defer u.mu.Unlock()
	u.media[id] = m
}

// failLists makes SeaDex's, Sonarr's and Radarr's lists answer the given
// statuses; 0 answers the fixture.
func (u *upstreamFakes) failLists(seadexStatus, sonarrStatus, radarrStatus int) {
	u.mu.Lock()
	defer u.mu.Unlock()
	u.seadexStatus, u.sonarrStatus, u.radarrStatus = seadexStatus, sonarrStatus, radarrStatus
}

// goesAway makes the named arr fake answer 503 to the arr watch; "" brings it back.
func (u *upstreamFakes) goesAway(arr string) {
	u.mu.Lock()
	defer u.mu.Unlock()
	u.away = arr
}

func (u *upstreamFakes) isAway(arr string) bool {
	u.mu.Lock()
	defer u.mu.Unlock()
	return u.away == arr
}

// failSonarrList makes Sonarr's series list answer status with Sonarr's
// error body carrying message.
func (u *upstreamFakes) failSonarrList(status int, message string) {
	u.mu.Lock()
	defer u.mu.Unlock()
	u.sonarrStatus, u.sonarrError = status, message
}

// rotateSonarrKey makes Sonarr answer an attributed 401 (its version header
// set) to every request whose X-Api-Key is not key; "" accepts any key again.
func (u *upstreamFakes) rotateSonarrKey(key string) {
	u.mu.Lock()
	defer u.mu.Unlock()
	u.sonarrKey = key
}

// limitSonarr makes Sonarr answer every request 429 with a Retry-After of
// seconds; 0 serves it again.
func (u *upstreamFakes) limitSonarr(seconds int) {
	u.mu.Lock()
	defer u.mu.Unlock()
	u.sonarrRetryAfter = seconds
}

// failMapping makes animap's latest-release lookup answer status; 0 serves
// the release again.
func (u *upstreamFakes) failMapping(status int) {
	u.mu.Lock()
	defer u.mu.Unlock()
	u.mappingStatus = status
}

// failProwlarr makes every Prowlarr request answer status; 0 serves the
// caps document and the empty feed again. A 401 ends a rebuild's title harvest at its first
// query, which keeps a test off the harvest's wall-clock pacing.
func (u *upstreamFakes) failProwlarr(status int) {
	u.mu.Lock()
	defer u.mu.Unlock()
	u.prowlarrStatus = status
}

// failEpisodes makes the episode files of the series ids answer status; 0
// answers the fixture again.
func (u *upstreamFakes) failEpisodes(status int, ids ...int) {
	u.mu.Lock()
	defer u.mu.Unlock()
	if u.episodeStatus == nil {
		u.episodeStatus = map[int]int{}
	}
	for _, id := range ids {
		if status == 0 {
			delete(u.episodeStatus, id)
			continue
		}
		u.episodeStatus[id] = status
	}
}

// setAniListTransient makes every AniList request naming one of ids answer
// 503: a batch is one request, so the whole batch fails.
func (u *upstreamFakes) setAniListTransient(ids ...int) {
	u.mu.Lock()
	defer u.mu.Unlock()
	u.aniListTransient = map[int]bool{}
	for _, id := range ids {
		u.aniListTransient[id] = true
	}
}

// setMappingBytes serves body, an encoded animap document, as the latest
// release.
func (u *upstreamFakes) setMappingBytes(body []byte) {
	u.mu.Lock()
	defer u.mu.Unlock()
	u.mappingDoc = slices.Clone(body)
}

// serveSonarrV5 makes the Sonarr fake Sonarr 5 (API v5).
func (u *upstreamFakes) serveSonarrV5() {
	u.mu.Lock()
	defer u.mu.Unlock()
	u.sonarrV5 = true
}

// setReads makes the named arr fake's queue list queue and its history hold
// history.
func (u *upstreamFakes) setReads(arr string, queue []fakeDownload, history ...fakeHistory) {
	u.mu.Lock()
	defer u.mu.Unlock()
	if u.reads == nil {
		u.reads = map[string]*arrReads{}
	}
	u.reads[arr] = &arrReads{queue: slices.Clone(queue), history: slices.Clone(history)}
}

// failItemHistory makes the named arr fake answer the history of one item with
// status; 0 answers it again.
func (u *upstreamFakes) failItemHistory(arr string, status int) {
	u.mu.Lock()
	defer u.mu.Unlock()
	u.reads[arr].itemStatus = status
}

func (u *upstreamFakes) historyFailure(arr string) int {
	u.mu.Lock()
	defer u.mu.Unlock()
	if u.reads[arr] == nil {
		return 0
	}
	return u.reads[arr].itemStatus
}

// addHistory appends history to the named arr fake's history.
func (u *upstreamFakes) addHistory(arr string, history ...fakeHistory) {
	u.mu.Lock()
	defer u.mu.Unlock()
	if u.reads == nil {
		u.reads = map[string]*arrReads{}
	}
	if u.reads[arr] == nil {
		u.reads[arr] = &arrReads{}
	}
	u.reads[arr].history = append(u.reads[arr].history, history...)
}

// listQueue makes the named arr fake's queue list queue.
func (u *upstreamFakes) listQueue(arr string, queue ...fakeDownload) {
	u.mu.Lock()
	defer u.mu.Unlock()
	if u.reads == nil {
		u.reads = map[string]*arrReads{}
	}
	if u.reads[arr] == nil {
		u.reads[arr] = &arrReads{}
	}
	u.reads[arr].queue = slices.Clone(queue)
}

// networkCalls counts the requests every fake has answered.
func (u *upstreamFakes) networkCalls() int {
	u.mu.Lock()
	defer u.mu.Unlock()
	return u.calls + u.anilistCalls
}

// fakeCalls counts the requests the fake named name has answered.
func (u *upstreamFakes) fakeCalls(name string) int {
	u.mu.Lock()
	defer u.mu.Unlock()
	return u.byFake[name]
}

// writeCalls counts the requests other than a GET every fake but AniList's
// has answered.
func (u *upstreamFakes) writeCalls() int {
	u.mu.Lock()
	defer u.mu.Unlock()
	return u.writes
}

func (u *upstreamFakes) aniListCalls() int {
	u.mu.Lock()
	defer u.mu.Unlock()
	return u.anilistCalls
}

// pbTime is PocketBase's timestamp text, which orders as the time does.
func pbTime(t time.Time) string { return t.UTC().Format("2006-01-02 15:04:05.000Z") }

// The PocketBase filter clauses internal/seadexapi sends: the keyset
// cursor's id, a window's updated bound and an id set's alID terms.
var (
	pbCursorID = regexp.MustCompile(`id>"([^"]*)"`)
	pbUpdated  = regexp.MustCompile(`updated>"([^"]*)"`)
	pbAlID     = regexp.MustCompile(`alID=(\d+)`)
)

// serveSeaDex answers the entries collection: every record shares one
// created time, so the created,id sort is the fixture's order, and a page
// holds the records after the cursor that the filter selects.
func (u *upstreamFakes) serveSeaDex(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path != "/api/collections/entries/records" {
		http.NotFound(w, r)
		return
	}
	u.mu.Lock()
	defer u.mu.Unlock()
	if u.seadexStatus != 0 {
		http.Error(w, "seadex fake failure", u.seadexStatus)
		return
	}
	q := r.URL.Query()
	filter := q.Get("filter")
	after := ""
	if m := pbCursorID.FindStringSubmatch(filter); m != nil {
		after = m[1]
	}
	since := ""
	if m := pbUpdated.FindStringSubmatch(filter); m != nil {
		since = m[1]
	}
	var ids map[int]bool
	for _, m := range pbAlID.FindAllStringSubmatch(filter, -1) {
		if ids == nil {
			ids = map[int]bool{}
		}
		id, _ := strconv.Atoi(m[1])
		ids[id] = true
	}
	perPage, err := strconv.Atoi(q.Get("perPage"))
	if err != nil || perPage < 1 {
		perPage = 30
	}
	type record struct {
		Expand struct {
			Trs []seadex.Torrent `json:"trs"`
		} `json:"expand"`
		ID              string `json:"id"`
		Created         string `json:"created"`
		Updated         string `json:"updated"`
		Notes           string `json:"notes"`
		TheoreticalBest string `json:"theoreticalBest"`
		AlID            int    `json:"alID"`
		Incomplete      bool   `json:"incomplete"`
	}
	var selected []record
	for i := range u.catalogue {
		rec := &u.catalogue[i]
		id := fmt.Sprintf("%015d", i+1)
		if id <= after || (since != "" && rec.updated <= since) || (ids != nil && !ids[rec.entry.AniListID]) {
			continue
		}
		out := record{
			ID: id, Created: fakeSeaDexCreated, Updated: rec.updated, Notes: rec.entry.Notes,
			TheoreticalBest: rec.entry.TheoreticalBest, AlID: rec.entry.AniListID, Incomplete: rec.entry.Incomplete,
		}
		out.Expand.Trs = rec.entry.Torrents
		selected = append(selected, out)
	}
	total := len(selected)
	pages := (total + perPage - 1) / perPage
	if len(selected) > perPage {
		selected = selected[:perPage]
	}
	if selected == nil {
		selected = []record{}
	}
	writeJSON(w, "", map[string]any{"page": 1, "perPage": perPage, "totalItems": total, "totalPages": pages, "items": selected})
}

// serveAniList answers the media query and the batched Page(media) query.
func (u *upstreamFakes) serveAniList(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Variables struct {
			ID  *int  `json:"id"`
			IDs []int `json:"ids"`
		} `json:"variables"`
	}
	if r.Method != http.MethodPost || json.NewDecoder(r.Body).Decode(&req) != nil {
		http.Error(w, "bad request", http.StatusBadRequest)
		return
	}
	u.mu.Lock()
	defer u.mu.Unlock()
	u.anilistCalls++
	requested := req.Variables.IDs
	if req.Variables.ID != nil {
		requested = []int{*req.Variables.ID}
	}
	for _, id := range requested {
		if u.aniListTransient[id] {
			http.Error(w, "anilist fake failure", http.StatusServiceUnavailable)
			return
		}
	}
	media := func(id int) (any, bool) {
		m, ok := u.media[id]
		if !ok {
			return nil, false
		}
		return map[string]any{
			"id": id, "format": m.Format, "seasonYear": m.Year, "startDate": map[string]int{"year": m.Year},
			"title": map[string]string{"romaji": m.Romaji, "english": "", "native": ""},
		}, true
	}
	if req.Variables.ID == nil {
		list := []any{}
		for _, id := range req.Variables.IDs {
			if m, ok := media(id); ok {
				list = append(list, m)
			}
		}
		writeJSON(w, "", map[string]any{"data": map[string]any{"Page": map[string]any{"media": list}}})
		return
	}
	m, ok := media(*req.Variables.ID)
	if !ok {
		writeJSON(w, "", map[string]any{
			"data":   map[string]any{"Media": nil},
			"errors": []map[string]any{{"message": "Not Found.", "status": 404}},
		})
		return
	}
	writeJSON(w, "", map[string]any{"data": map[string]any{"Media": m}})
}

// serveAnimap answers a GitHub-shaped release host: releases/latest
// redirects to the tag, whose download holds animap.json and its sidecar.
func (u *upstreamFakes) serveAnimap(w http.ResponseWriter, r *http.Request) {
	u.mu.Lock()
	body, tag, status := u.mappingDoc, cmp.Or(u.mappingTag, fakeAnimapTag), u.mappingStatus
	u.mu.Unlock()
	prefix := "/" + mapping.DefaultRepo + "/releases/"
	switch r.URL.Path {
	case prefix + "latest":
		if status != 0 {
			http.Error(w, "animap fake failure", status)
			return
		}
		w.Header().Set("Location", "https://"+r.Host+prefix+"tag/"+tag)
		w.WriteHeader(http.StatusFound)
	case "/api/v3/repos/" + mapping.DefaultRepo + "/releases/tags/" + tag:
		_, _ = w.Write(animapRecord(tag, body))
	case prefix + "download/" + tag + "/animap.json.sha256":
		sum := sha256.Sum256(body)
		_, _ = w.Write([]byte(hex.EncodeToString(sum[:]) + "  animap.json\n"))
	case prefix + "download/" + tag + "/animap.json":
		_, _ = w.Write(body)
	default:
		http.NotFound(w, r)
	}
}

// Sonarr v4 (API v3) and Radarr (API v3) wire shapes, as arrapi decodes
// them.
type (
	arrRevision struct {
		Version int `json:"version"`
	}
	arrQuality struct {
		Revision *arrRevision `json:"revision,omitempty"`
	}
	arrFile struct {
		Quality      arrQuality `json:"quality"`
		RelativePath string     `json:"relativePath"`
		Path         string     `json:"path"`
		ReleaseGroup string     `json:"releaseGroup"`
		ID           int        `json:"id"`
		SeasonNumber int        `json:"seasonNumber,omitempty"`
		Size         int64      `json:"size"`
	}
	arrSeason struct {
		SeasonNumber int  `json:"seasonNumber"`
		Monitored    bool `json:"monitored"`
	}
	arrSeasonType struct {
		Name string `json:"name"`
		Type string `json:"type"`
	}
	arrSeries struct {
		Title       string          `json:"title"`
		TitleSlug   string          `json:"titleSlug"`
		SeasonType  string          `json:"seasonType,omitempty"`
		SeasonTypes []arrSeasonType `json:"seasonTypes,omitempty"`
		AniListIDs  []int           `json:"aniListIds,omitempty"`
		Seasons     []arrSeason     `json:"seasons"`
		Tags        []int           `json:"tags"`
		Statistics  struct {
			EpisodeFileCount int `json:"episodeFileCount"`
		} `json:"statistics"`
		ID        int  `json:"id"`
		TVDBID    int  `json:"tvdbId"`
		Year      int  `json:"year,omitempty"`
		Monitored bool `json:"monitored"`
	}
	arrEpisode struct {
		ID            int  `json:"id"`
		SeriesID      int  `json:"seriesId"`
		TVDBID        int  `json:"tvdbId,omitempty"`
		EpisodeFileID int  `json:"episodeFileId"`
		SeasonNumber  int  `json:"seasonNumber"`
		EpisodeNumber int  `json:"episodeNumber"`
		HasFile       bool `json:"hasFile"`
		Monitored     bool `json:"monitored"`
	}
	arrMovie struct {
		MovieFile *arrFile `json:"movieFile,omitempty"`
		Title     string   `json:"title"`
		Tags      []int    `json:"tags"`
		ID        int      `json:"id"`
		TMDBID    int      `json:"tmdbId"`
		Year      int      `json:"year,omitempty"`
		HasFile   bool     `json:"hasFile"`
		Monitored bool     `json:"monitored"`
	}
)

// fileID numbers an arr's files: series or movie id, then file index.
func fileID(owner, i int) int { return owner*1000 + i + 1 }

// id is the file's arr id: its own, or fileID(owner, i).
func (f *fakeFile) id(owner, i int) int {
	if f.ID != 0 {
		return f.ID
	}
	return fileID(owner, i)
}

// wire is f as an arr answers it, a byte larger than its Size: tests give
// SeaDex's files the same sizes, and a copy is then told by its group and
// not by its size.
func (f *fakeFile) wire(id int) arrFile {
	out := arrFile{RelativePath: f.Path, Path: "/media/" + f.Path, ReleaseGroup: f.Group, ID: id, SeasonNumber: f.Season, Size: f.Size + 1}
	switch {
	case f.Revision == 0:
		out.Quality.Revision = &arrRevision{Version: 1}
	case f.Revision > 0:
		out.Quality.Revision = &arrRevision{Version: f.Revision}
	}
	return out
}

// seasons are the season numbers s's episodes name, in order.
func (s *fakeSeries) seasons() []arrSeason {
	if s.Episodes == nil {
		return []arrSeason{{SeasonNumber: 1, Monitored: !slices.Contains(s.OffSeasons, 1)}}
	}
	var nums []int
	for _, e := range s.Episodes {
		if !slices.Contains(nums, e.Season) {
			nums = append(nums, e.Season)
		}
	}
	slices.Sort(nums)
	out := make([]arrSeason, len(nums))
	for i, n := range nums {
		out[i] = arrSeason{SeasonNumber: n, Monitored: !slices.Contains(s.OffSeasons, n)}
	}
	return out
}

// episodeFileCount is how many of s's episodes have a file.
func (s *fakeSeries) episodeFileCount() int {
	n := 0
	if s.Episodes == nil {
		for _, f := range s.Files {
			n += len(f.Episodes)
		}
		return n
	}
	for _, e := range s.Episodes {
		if e.FileID != 0 {
			n++
		}
	}
	return n
}

// episodes are s's episodes in Sonarr's wire shape.
func (s *fakeSeries) episodes() []arrEpisode {
	out := []arrEpisode{}
	if s.Episodes != nil {
		for _, e := range s.Episodes {
			out = append(out, arrEpisode{
				ID: e.ID, SeriesID: s.ID, TVDBID: e.TVDBID, EpisodeFileID: e.FileID,
				SeasonNumber: e.Season, EpisodeNumber: e.Number, HasFile: e.FileID != 0,
				Monitored: !e.Off && !slices.Contains(s.OffSeasons, e.Season),
			})
		}
		return out
	}
	for i := range s.Files {
		f := &s.Files[i]
		for _, ep := range f.Episodes {
			out = append(out, arrEpisode{
				ID: s.ID*10000 + f.Season*1000 + ep, SeriesID: s.ID, EpisodeFileID: f.id(s.ID, i),
				SeasonNumber: f.Season, EpisodeNumber: ep, HasFile: true,
				Monitored: !slices.Contains(s.OffSeasons, f.Season),
			})
		}
	}
	return out
}

// serveArr answers the detection routes every arr shares for api ("v3" or
// "v5") and hands the rest to list; every answer carries the version header
// arrapi pins a pass to.
func serveArr(w http.ResponseWriter, r *http.Request, app, version, api string, list func(http.ResponseWriter, *http.Request) bool) {
	switch r.URL.Path {
	case "/api":
		writeJSON(w, version, map[string]any{"current": api, "deprecated": []string{}})
	case "/api/" + api + "/system/status":
		writeJSON(w, version, map[string]string{"appName": app, "version": version})
	case "/api/" + api + "/tag":
		writeJSON(w, version, []any{})
	default:
		if !list(w, r) {
			http.NotFound(w, r)
		}
	}
}

func (u *upstreamFakes) serveSonarr(w http.ResponseWriter, r *http.Request) {
	u.mu.Lock()
	version, api := fakeSonarrVersion, "v3"
	if u.sonarrV5 {
		version, api = fakeSonarr5Version, "v5"
	}
	key, retryAfter := u.sonarrKey, u.sonarrRetryAfter
	u.mu.Unlock()
	if retryAfter != 0 {
		w.Header().Set("X-Application-Version", version)
		w.Header().Set("Retry-After", strconv.Itoa(retryAfter))
		w.WriteHeader(http.StatusTooManyRequests)
		return
	}
	if key != "" && r.Header.Get("X-Api-Key") != key {
		w.Header().Set("X-Application-Version", version)
		w.WriteHeader(http.StatusUnauthorized)
		return
	}
	serveArr(w, r, "Sonarr", version, api, func(w http.ResponseWriter, r *http.Request) bool {
		if u.serveReads(w, r, fakeSonarr, version, "/api/"+api) {
			return true
		}
		u.mu.Lock()
		defer u.mu.Unlock()
		seriesID, _ := strconv.Atoi(r.URL.Query().Get("seriesId"))
		switch r.URL.Path {
		case "/api/" + api + "/series":
			if u.sonarrStatus != 0 {
				w.Header().Set("X-Application-Version", version)
				if u.sonarrError != "" {
					writeJSONStatus(w, u.sonarrStatus, map[string]string{"message": u.sonarrError})
					return true
				}
				http.Error(w, "sonarr fake failure", u.sonarrStatus)
				return true
			}
			out := []arrSeries{}
			for i := range u.series {
				out = append(out, u.seriesWire(&u.series[i]))
			}
			writeJSON(w, version, out)
		case "/api/" + api + "/episodefile":
			if status := u.episodeStatus[seriesID]; status != 0 {
				w.Header().Set("X-Application-Version", version)
				http.Error(w, "sonarr fake episode failure", status)
				return true
			}
			out := []arrFile{}
			if s := u.findSeries(seriesID); s != nil {
				for i := range s.Files {
					out = append(out, s.Files[i].wire(s.Files[i].id(s.ID, i)))
				}
			}
			writeJSON(w, version, out)
		case "/api/" + api + "/episode":
			out := []arrEpisode{}
			if s := u.findSeries(seriesID); s != nil {
				out = s.episodes()
			}
			writeJSON(w, version, out)
		default:
			id, ok := byIDPath(r.URL.Path, "/api/"+api+"/series/")
			if !ok {
				return false
			}
			if s := u.findSeries(id); s != nil {
				writeJSON(w, version, u.seriesWire(s))
			} else {
				notFound(w, version)
			}
		}
		return true
	})
}

func (u *upstreamFakes) seriesWire(s *fakeSeries) arrSeries {
	ws := arrSeries{Title: s.Title, TitleSlug: strconv.Itoa(s.ID), Seasons: s.seasons(), Tags: []int{}, ID: s.ID, TVDBID: s.TVDBID, Year: s.Year, Monitored: !s.Off}
	ws.Statistics.EpisodeFileCount = s.episodeFileCount()
	if u.sonarrV5 {
		ws.SeasonType, ws.SeasonTypes = "official", []arrSeasonType{{Name: "Aired Order", Type: "official"}}
		ws.AniListIDs = s.AniListIDs
	}
	return ws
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

// notFound is the arr's own 404: it carries the version header, which is how
// arrapi tells an absent item from a proxy's 404.
func notFound(w http.ResponseWriter, version string) {
	w.Header().Set("X-Application-Version", version)
	http.Error(w, "not found", http.StatusNotFound)
}

func (u *upstreamFakes) findSeries(id int) *fakeSeries {
	for i := range u.series {
		if u.series[i].ID == id {
			return &u.series[i]
		}
	}
	return nil
}

func (u *upstreamFakes) serveRadarr(w http.ResponseWriter, r *http.Request) {
	serveArr(w, r, "Radarr", fakeRadarrVersion, "v3", func(w http.ResponseWriter, r *http.Request) bool {
		if u.serveReads(w, r, fakeRadarr, fakeRadarrVersion, "/api/v3") {
			return true
		}
		id, byID := byIDPath(r.URL.Path, "/api/v3/movie/")
		if r.URL.Path != "/api/v3/movie" && !byID {
			return false
		}
		u.mu.Lock()
		defer u.mu.Unlock()
		if u.radarrStatus != 0 {
			w.Header().Set("X-Application-Version", fakeRadarrVersion)
			http.Error(w, "radarr fake failure", u.radarrStatus)
			return true
		}
		if byID {
			i := slices.IndexFunc(u.movies, func(m fakeMovie) bool { return m.ID == id })
			if i < 0 {
				notFound(w, fakeRadarrVersion)
			} else {
				writeJSON(w, fakeRadarrVersion, movieWire(&u.movies[i]))
			}
			return true
		}
		out := []arrMovie{}
		for i := range u.movies {
			out = append(out, movieWire(&u.movies[i]))
		}
		writeJSON(w, fakeRadarrVersion, out)
		return true
	})
}

// serveReads answers the arr watch's queue, history and command-list reads
// of the named arr under prefix; false leaves r to the caller.
func (u *upstreamFakes) serveReads(w http.ResponseWriter, r *http.Request, arr, version, prefix string) bool {
	var body any
	switch r.URL.Path {
	case prefix + "/queue/details":
		if u.isAway(arr) {
			http.Error(w, "{}", http.StatusServiceUnavailable)
			return true
		}
		body = u.queueBody(arr)
	case prefix + "/history/since":
		since, err := time.Parse(time.RFC3339, r.URL.Query().Get("date"))
		if err != nil {
			http.Error(w, "date is not a date", http.StatusBadRequest)
			return true
		}
		body = u.historyBody(arr, since, 0)
	case prefix + "/history/series", prefix + "/history/movie":
		item, err := strconv.Atoi(cmp.Or(r.URL.Query().Get("seriesId"), r.URL.Query().Get("movieId")))
		if err != nil {
			http.Error(w, "the item is not a number", http.StatusBadRequest)
			return true
		}
		if code := u.historyFailure(arr); code != 0 {
			w.Header().Set("X-Application-Version", version)
			http.Error(w, "{}", code)
			return true
		}
		body = u.historyBody(arr, time.Time{}, item)
	case prefix + "/command":
		if r.Method != http.MethodGet {
			return false
		}
		body = []any{}
	default:
		return false
	}
	u.mu.Lock()
	u.watchReads = append(u.watchReads, watchRead{Arr: arr, Path: strings.TrimPrefix(r.URL.Path, prefix), Date: r.URL.Query().Get("date")})
	u.mu.Unlock()
	writeJSON(w, version, body)
	return true
}

// watchRead is one arr watch read an arr fake answered: its path under the
// API prefix and, for a history read, its date parameter.
type watchRead struct {
	Arr, Path, Date string
}

// answeredWatchReads are the arr watch's reads the fakes have answered.
func (u *upstreamFakes) answeredWatchReads() []watchRead {
	u.mu.Lock()
	defer u.mu.Unlock()
	return slices.Clone(u.watchReads)
}

// queueBody is the named arr's queue details: Radarr names a movie, Sonarr 5
// a series and its episode ids, and Sonarr 4 lists a download once per
// episode.
func (u *upstreamFakes) queueBody(arr string) []map[string]any {
	u.mu.Lock()
	defer u.mu.Unlock()
	out := []map[string]any{}
	reads := u.reads[arr]
	if reads == nil {
		return out
	}
	for _, q := range reads.queue {
		statuses := []any{}
		if len(q.Messages) > 0 {
			statuses = append(statuses, map[string]any{"title": "release " + q.ID, "messages": q.Messages})
		}
		row := map[string]any{
			"title": "release " + q.ID, "downloadId": q.ID, "downloadClient": "qBittorrent", "trackedDownloadState": q.State,
			"size": q.Size, "statusMessages": statuses,
		}
		switch {
		case arr == fakeRadarr:
			row["movieId"], row["sizeleft"] = q.Item, q.Left
			out = append(out, row)
		case u.sonarrV5:
			row["seriesId"], row["episodeIds"], row["sizeLeft"] = q.Item, q.Episodes, q.Left
			out = append(out, row)
		default:
			row["seriesId"], row["sizeleft"] = q.Item, q.Left
			for _, ep := range q.Episodes {
				perEpisode := maps.Clone(row)
				perEpisode["episodeId"] = ep
				out = append(out, perEpisode)
			}
		}
	}
	return out
}

// historyBody is the named arr's records dated at or after since, in date
// order, keeping the fixture's order between records of one date, as the
// arrs' history/since answers, and with item those of it alone, as their
// history of a series or a movie does.
func (u *upstreamFakes) historyBody(arr string, since time.Time, item int) []map[string]any {
	u.mu.Lock()
	defer u.mu.Unlock()
	out := []map[string]any{}
	reads := u.reads[arr]
	if reads == nil {
		return out
	}
	kept := slices.DeleteFunc(slices.Clone(reads.history), func(h fakeHistory) bool { return h.Date.Before(since) || item != 0 && h.Item != item })
	slices.SortStableFunc(kept, func(a, b fakeHistory) int { return a.Date.Compare(b.Date) })
	for _, h := range kept {
		data := map[string]string{}
		for k, v := range map[string]string{"guid": h.GUID, "nzbInfoUrl": h.InfoURL, "releaseSource": h.Source, "message": h.Message} {
			if v != "" {
				data[k] = v
			}
		}
		row := map[string]any{
			"id": h.ID, "date": h.Date, "eventType": h.Event, "downloadId": h.DownloadID, "sourceTitle": h.Title, "data": data,
		}
		if arr == fakeRadarr {
			row["movieId"] = h.Item
		} else {
			row["seriesId"], row["episodeId"] = h.Item, h.Episode
		}
		out = append(out, row)
	}
	return out
}

func movieWire(m *fakeMovie) arrMovie {
	wm := arrMovie{Title: m.Title, Tags: []int{}, ID: m.ID, TMDBID: m.TMDBID, Year: m.Year, Monitored: !m.Off}
	if m.File != nil {
		f := m.File.wire(m.File.id(m.ID, 0))
		wm.MovieFile, wm.HasFile = &f, true
	}
	if m.NoDetails {
		wm.MovieFile = nil
	}
	return wm
}

// prowlarrRequest is one request the Prowlarr fake answered: its path, its
// Torznab function and the X-Api-Key it carried.
type prowlarrRequest struct {
	path, t, key string
}

// prowlarrRequests are the requests Prowlarr answered since the last call.
func (u *upstreamFakes) prowlarrRequests() []prowlarrRequest {
	u.mu.Lock()
	defer u.mu.Unlock()
	seen := u.prowlarrSeen
	u.prowlarrSeen = nil
	return seen
}

// setProwlarrItems makes Prowlarr's searches answer items (prowlarrItems).
func (u *upstreamFakes) setProwlarrItems(items string) {
	u.mu.Lock()
	defer u.mu.Unlock()
	u.prowlarrItems = items
}

// serveProwlarr answers t=caps with a capabilities document and every other
// Torznab request with prowlarrBody, else a feed of prowlarrItems, or each
// with its path's prowlarrPathStatus, else prowlarrStatus, when it is set,
// recording each request.
func (u *upstreamFakes) serveProwlarr(w http.ResponseWriter, r *http.Request) {
	u.mu.Lock()
	status, items, body := cmp.Or(u.prowlarrPathStatus[r.URL.Path], u.prowlarrStatus), u.prowlarrItems, u.prowlarrBody
	u.prowlarrSeen = append(u.prowlarrSeen, prowlarrRequest{path: r.URL.Path, t: r.URL.Query().Get("t"), key: r.Header.Get("X-Api-Key")})
	u.mu.Unlock()
	if status != 0 {
		http.Error(w, "prowlarr fake refusal", status)
		return
	}
	if r.URL.Query().Get("t") == "caps" {
		w.Header().Set("Content-Type", "application/xml")
		_, _ = w.Write([]byte(`<?xml version="1.0" encoding="UTF-8"?><caps><server title="Prowlarr"/>` +
			`<searching><search available="yes" supportedParams="q"/></searching></caps>`))
		return
	}
	if body != "" {
		w.Header().Set("Content-Type", "application/xml")
		_, _ = w.Write([]byte(body))
		return
	}
	items = strings.NewReplacer("@ORIGIN@", "http://"+r.Host, "@KEY@", r.Header.Get("X-Api-Key")).Replace(items)
	w.Header().Set("Content-Type", "application/rss+xml")
	_, _ = w.Write([]byte(`<?xml version="1.0" encoding="UTF-8"?>` +
		`<rss version="2.0" xmlns:torznab="http://torznab.com/schemas/2015/feed"><channel><title>fake</title>` +
		items + `</channel></rss>`))
}

// writeJSON answers v as JSON, with the arr version header when version is
// set.
func writeJSON(w http.ResponseWriter, version string, v any) {
	w.Header().Set("Content-Type", "application/json")
	if version != "" {
		w.Header().Set("X-Application-Version", version)
	}
	_ = json.NewEncoder(w).Encode(v)
}

// writeJSONStatus answers v as JSON with status.
func writeJSONStatus(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

// animapRecord is tag's release record as mapread reads it: created by
// github-actions[bot], which uploaded animap.json, of body's digest, and its
// sidecar.
func animapRecord(tag string, body []byte) []byte {
	const bot = `{"login":"github-actions[bot]"}`
	return fmt.Appendf(nil, `{"tag_name":%q,"author":%s,"assets":[{"name":"animap.json","uploader":%s,"digest":"sha256:%x"},`+
		`{"name":"animap.json.sha256","uploader":%s}]}`, tag, bot, bot, sha256.Sum256(body), bot)
}
