package app

import (
	"context"
	"encoding/json"
	"encoding/xml"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/cplieger/bolttable/v2"
	"github.com/cplieger/bolttable/v2/settings"
	"github.com/cplieger/go/api"
	"github.com/cplieger/go/process/job"
	"github.com/cplieger/seadex-scout/internal/anilist"
	"github.com/cplieger/seadex-scout/internal/audit"
	"github.com/cplieger/seadex-scout/internal/mapping"
	"github.com/cplieger/seadex-scout/internal/release"
	"github.com/cplieger/seadex-scout/internal/seadex"
)

var sonarrKey = strings.Repeat("0123456789abcdef", 2) // invented

// sonarr4 is a Sonarr with as many series as asked for, each one season of
// two episodes by the group GroupA.
type sonarr4 struct {
	mu     sync.Mutex
	series int
	broken bool
	closed bool // it refuses every key
}

func (s *sonarr4) refuse(closed bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.closed = closed
}

func (s *sonarr4) set(series int, broken bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.series, s.broken = series, broken
}

func (s *sonarr4) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	n, broken, closed := s.series, s.broken, s.closed
	s.mu.Unlock()
	if closed || r.Header.Get("X-Api-Key") != sonarrKey {
		w.WriteHeader(http.StatusUnauthorized)
		return
	}
	if broken {
		w.WriteHeader(http.StatusBadGateway)
		return
	}
	var id int
	_, _ = fmt.Sscan(r.URL.Query().Get("seriesId"), &id)
	type obj = map[string]any
	var answer any
	switch path := r.URL.Path; {
	case strings.HasPrefix(path, "/api/v5/"):
		http.NotFound(w, r) // that is Sonarr 5
		return
	case strings.TrimSuffix(path, "/") == "/api":
		answer = obj{"current": "v3", "deprecated": []string{}}
	case strings.HasSuffix(path, "/system/status"):
		answer = obj{"appName": "Sonarr", "version": "4.0.15.2941"}
	case strings.HasSuffix(path, "/series"):
		list := []obj{}
		for i := 1; i <= n; i++ {
			list = append(list, obj{
				"id": i, "title": fmt.Sprintf("Show %02d", i), "tvdbId": 1000 + i, "seriesType": "anime", "titleSlug": "show",
				"seasons": []obj{{"seasonNumber": 1, "statistics": obj{"episodeFileCount": 2, "episodeCount": 2, "totalEpisodeCount": 2}}}, "statistics": obj{"episodeFileCount": 2},
			})
		}
		answer = list
	case strings.HasSuffix(path, "/episode"):
		answer = []obj{
			{"id": 1, "seriesId": id, "seasonNumber": 1, "episodeNumber": 1, "hasFile": true, "episodeFileId": 1},
			{"id": 2, "seriesId": id, "seasonNumber": 1, "episodeNumber": 2, "hasFile": true, "episodeFileId": 2},
		}
	case strings.HasSuffix(path, "/episodefile"):
		answer = []obj{
			{"id": 1, "seriesId": id, "seasonNumber": 1, "releaseGroup": "GroupA", "size": 10, "relativePath": "S01E01.mkv", "path": "/tv/S01E01.mkv"},
			{"id": 2, "seriesId": id, "seasonNumber": 1, "releaseGroup": "GroupA", "size": 10, "relativePath": "S01E02.mkv", "path": "/tv/S01E02.mkv"},
		}
	default:
		answer = []obj{}
	}
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("X-Application-Version", "4.0.15.2941")
	_ = json.NewEncoder(w).Encode(answer)
}

type noAniList struct{}

func (noAniList) Fetch(context.Context, int) (anilist.Media, error) {
	return anilist.Media{}, errors.New("not asked in tests")
}

func (noAniList) FetchMany(context.Context, []int) (anilist.BatchResult, error) {
	return anilist.BatchResult{}, errors.New("not asked in tests")
}

// house is an app beside a Sonarr, with SeaDex and the ID map in the test's
// hands.
type house struct {
	*App
	sonarr *sonarr4
	seadex error          // what SeaDex answers instead of its list
	newest []seadex.Entry // what SeaDex lists besides, or instead
}

func newHouse(t *testing.T) *house {
	t.Helper()
	h := &house{sonarr: &sonarr4{series: 4}}
	server := httptest.NewServer(h.sonarr)
	t.Cleanup(server.Close)
	a, err := Open(t.Context(), Config{Data: t.TempDir(), Version: "test", Log: slog.New(slog.DiscardHandler)})
	if err != nil {
		t.Fatal(err)
	}
	h.App = a
	t.Cleanup(func() { _ = h.Close() })
	var records []mapping.Record
	var list []seadex.Entry
	for i := 1; i <= 4; i++ {
		records = append(records, mapping.Record{AniListID: i, TvdbID: 1000 + i, SeasonKind: mapping.SeasonPresent, SeasonTvdb: 1})
		group := "GroupA"
		if i%2 == 0 {
			group = "GroupB"
		}
		list = append(list, seadex.Entry{AniListID: i, Torrents: []seadex.Torrent{{
			ReleaseGroup: group, Tracker: "Nyaa", URL: fmt.Sprintf("https://nyaa.si/view/%d", i), InfoHash: strings.Repeat(fmt.Sprint(i), 40), IsBest: true,
			Files: []seadex.File{{Name: fmt.Sprintf("Show %02d - S01E01 [BD 1080p].mkv", i), Length: 10}, {Name: fmt.Sprintf("Show %02d - S01E02 [BD 1080p].mkv", i), Length: 10}},
		}}})
	}
	a.outside = &sources{
		log: a.log, anilist: noAniList{},
		changed: func(context.Context, time.Time) ([]seadex.Entry, error) { return nil, nil },
		seadex: func(context.Context) ([]seadex.Entry, error) {
			now, _ := overlay(slices.Clone(list), h.newest) // SeaDex lists an entry once
			return now, h.seadex
		},
		idMap: func(context.Context, *mapping.Cache) (mapping.Cache, error) {
			return mapping.Cache{FetchedAt: time.Now(), Records: records}, nil
		},
	}
	conf := Connections{
		Servers:  []LibraryServer{{Kind: Sonarr, URL: server.URL, Key: settings.NewSecret(sonarrKey), OnlyTags: []string{}, SkipTags: []string{}}},
		Prowlarr: ProwlarrAccess{NyaaURL: "http://127.0.0.1:1/api"},
	}
	if _, err := connections.Save(t.Context(), a.db, settings.Save{By: "test"}, conf); err != nil {
		t.Fatal(err)
	}
	if err := errors.Join(a.feed.makeSecrets(t.Context()), a.follow(t.Context())); err != nil {
		t.Fatal(err)
	}
	return h
}

func (h *house) check(t *testing.T, want string) {
	t.Helper()
	err := h.fullCheck(t.Context(), new(job.Run))
	if got := job.CodeOf(err); err != nil && got != want || err == nil && want != "" {
		t.Fatalf("full check: %v, want %q", err, want)
	}
}

func (h *house) list(t *testing.T, limit int, next string, only ...Verdict) api.List[Title] {
	t.Helper()
	in := titleQuery{Limit: limit, Position: next, Verdict: only}
	l, err := h.listTitles(t.Context(), in)
	if err != nil {
		t.Fatal(err)
	}
	return l
}

// reopen ends the app and starts it again over the same files.
func (h *house) reopen(t *testing.T) {
	t.Helper()
	if err := h.Close(); err != nil {
		t.Fatal(err)
	}
	b, err := Open(t.Context(), h.conf)
	if err != nil {
		t.Fatal(err)
	}
	b.outside = h.outside
	h.App = b
	if err := errors.Join(b.feed.makeSecrets(t.Context()), b.follow(t.Context())); err != nil {
		t.Fatal(err)
	}
}

func (h *house) secret(t *testing.T, name FeedName) string {
	t.Helper()
	var k feedKey
	if err := h.db.View(t.Context(), func(r *bolttable.ReadTx) (err error) {
		k, _, err = feedKeys.Get(r, string(name))
		return err
	}); err != nil {
		t.Fatal(err)
	}
	return k.Secret
}

func TestAFullCheckFillsTheList(t *testing.T) {
	h := newHouse(t)
	h.check(t, "")
	l := h.list(t, 50, "")
	var got []string
	for _, x := range l.Items {
		got = append(got, x.Name+" "+string(x.Verdict))
	}
	if want := []string{"Show 02 have_unlisted", "Show 04 have_unlisted", "Show 01 have_best", "Show 03 have_best"}; !slices.Equal(got, want) {
		t.Errorf("list = %q, want %q", got, want)
	}
	if l.AsOf == nil || l.Missing != nil || l.Counts["verdict"]["have_best"] != 2 || *l.Total != 4 {
		t.Errorf("as_of %v, missing %v, counts %v, total %d", l.AsOf, l.Missing, l.Counts, *l.Total)
	}
	var pages []string
	for next := ""; ; {
		p := h.list(t, 1, next)
		pages = append(pages, p.Items[0].Name)
		if p.Next == nil {
			break
		}
		next = *p.Next
	}
	if len(pages) != 4 || !slices.IsSorted(pages[:2]) || !slices.IsSorted(pages[2:]) {
		t.Errorf("one by one: %q", pages)
	}
	if best := h.list(t, 50, "", "have_best"); len(best.Items) != 2 || *best.Total != 2 || best.Counts["verdict"]["have_unlisted"] != 2 {
		t.Errorf("only the best: %d of %d, counts %v", len(best.Items), *best.Total, best.Counts)
	}
}

// TestASourceThatIsAwayKeepsWhatItHad: nothing known is never nothing there.
func TestASourceThatIsAwayKeepsWhatItHad(t *testing.T) {
	h := newHouse(t)
	id := func() string {
		conf, err := connections.Read(t.Context(), h.db)
		if err != nil {
			t.Fatal(err)
		}
		return conf.Value.Servers[0].ID
	}()
	h.sonarr.set(4, true)
	h.check(t, failLibrary)
	if l := h.list(t, 50, ""); l.AsOf != nil || l.Total != nil || l.Counts != nil || !slices.Equal(l.Missing, []string{comparison}) {
		t.Errorf("before the first check: as_of %v, total %v, counts %v, missing %v", l.AsOf, l.Total, l.Counts, l.Missing)
	}
	// That check read SeaDex, and its reading counts though SeaDex is away now.
	h.seadex = errors.New("away")
	h.sonarr.set(4, false)
	h.check(t, missPart)
	if l := h.list(t, 50, ""); len(l.Items) != 4 {
		t.Errorf("SeaDex first, Sonarr later: %d titles, want 4", len(l.Items))
	}
	h.seadex = nil
	h.sonarr.set(4, false)
	h.check(t, "")
	first := h.list(t, 50, "")

	for name, tc := range map[string]struct {
		series  int
		broken  bool
		seadex  error
		missing string
	}{
		"Sonarr is away":          {4, true, nil, id},
		"Sonarr lists nothing":    {0, false, nil, id},
		"SeaDex stops in between": {4, false, errors.New("away"), sourceSeaDex},
	} {
		h.sonarr.set(tc.series, tc.broken)
		h.seadex = tc.seadex
		h.check(t, missPart)
		l := h.list(t, 50, "")
		if len(l.Items) != 4 || !slices.Equal(l.Missing, []string{tc.missing}) || l.AsOf == nil {
			t.Errorf("%s: %d titles, missing %v, as_of %v; want the four from before and %s missing", name, len(l.Items), l.Missing, l.AsOf, tc.missing)
		}
		h.sonarr.set(4, false)
		h.seadex = nil
		h.check(t, "")
	}
	if l := h.list(t, 50, ""); l.Missing != nil || !l.AsOf.After(*first.AsOf) {
		t.Errorf("after all is back: missing %v, as_of %v", l.Missing, l.AsOf)
	}
	// A library that stays small is believed in the end.
	h.sonarr.set(1, false)
	for range 5 {
		h.check(t, missPart)
	}
	h.check(t, "")
	if l := h.list(t, 50, ""); len(l.Items) != 1 {
		t.Errorf("a library that stays small: %d titles, want 1", len(l.Items))
	}
}

func TestConnectionsAreTriedBeforeTheyAreSaved(t *testing.T) {
	h := newHouse(t)
	stored, err := connections.Read(t.Context(), h.db)
	if err != nil {
		t.Fatal(err)
	}
	try := func(change func(*Connections)) string {
		c := stored.Value
		c.Servers = slices.Clone(c.Servers)
		change(&c)
		_, err := connections.Try(t.Context(), h.db, settings.Save{}, c)
		faults, _ := errors.AsType[settings.Faults](err)
		out := ""
		for _, f := range faults {
			out += f.Path + " " + f.Code + ";"
		}
		return out
	}
	for name, tc := range map[string]struct {
		change func(*Connections)
		want   string
	}{
		"as it is":    {func(*Connections) {}, ""},
		"a wrong key": {func(c *Connections) { c.Servers[0].Key = settings.NewSecret("no") }, "servers[0].key key_refused;"},
		"nothing answers": {func(c *Connections) {
			c.Servers[0].URL, c.Servers[0].Key = "http://127.0.0.1:1", settings.NewSecret(sonarrKey)
		}, "servers[0].url no_answer;"},
		"a key in the address": {func(c *Connections) {
			c.Servers[0].PublicURL, c.Prowlarr.NyaaURL = "https://ann:pw@sonarr.example", "http://prowlarr:9696/1/api?apikey=x"
		}, "prowlarr.nyaa_url no_address;servers[0].public_url no_address;"},
		"no address": {func(c *Connections) { c.Servers[0].URL = "sonarr:8989" }, "servers[0].url no_address;"},
		"two of a kind": {func(c *Connections) {
			c.Servers = append(c.Servers, LibraryServer{Kind: Sonarr, URL: "http://127.0.0.1:1", OnlyTags: []string{}, SkipTags: []string{}})
		}, "servers[1].kind repeated;"},
	} {
		if got := try(tc.change); got != tc.want {
			t.Errorf("%s: %q, want %q", name, got, tc.want)
		}
	}
}

// TestEachFeedHasASecretOfItsOwn: a feed opens with its own secret alone, a
// wrong one never locks the right one out, and a new one ends the old.
func TestEachFeedHasASecretOfItsOwn(t *testing.T) {
	h := newHouse(t)
	h.check(t, "")
	ask := func(feed FeedName, secret string) string {
		w := httptest.NewRecorder()
		h.feed.handler(feed).ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/"+string(feed)+"/api?t=caps&apikey="+url.QueryEscape(secret), http.NoBody))
		switch body := w.Body.String(); {
		case strings.Contains(body, "<caps>"):
			return "caps"
		case strings.Contains(body, "Wrong API key"):
			return "wrong"
		case strings.Contains(body, "is off"):
			return "off"
		default:
			return body
		}
	}
	nyaa, ab := h.secret(t, FeedNyaa), h.secret(t, FeedAnimeBytes)
	if nyaa == ab || len(nyaa) < 26 {
		t.Fatalf("secrets of %d and %d signs, equal %v", len(nyaa), len(ab), nyaa == ab)
	}
	for range 100 {
		if got := ask(FeedNyaa, "guess"); got != "wrong" {
			t.Fatalf("a guess: %q", got)
		}
	}
	if a, b, c, d := ask(FeedNyaa, nyaa), ask(FeedNyaa, ab), ask(FeedAnimeBytes, ab), ask(FeedNyaa, ""); a != "caps" || b != "wrong" || c != "off" || d != "wrong" {
		t.Errorf("own %q, the other's %q, a feed that is off %q, none %q", a, b, c, d)
	}
	k := newFeedKey()
	if err := h.db.Update(t.Context(), func(tx *bolttable.Tx) error { return feedKeys.Put(tx, string(FeedNyaa), &k) }); err != nil {
		t.Fatal(err)
	}
	if a, b := ask(FeedNyaa, nyaa), ask(FeedNyaa, k.Secret); a != "wrong" || b != "caps" {
		t.Errorf("after a new secret: the old one %q, the new one %q", a, b)
	}
}

type servedItem struct {
	Title string `xml:"title"`
	GUID  string `xml:"guid"`
}

// nyaa is what the Nyaa feed gives whoever names no program.
func (h *house) nyaa(t *testing.T) []servedItem {
	t.Helper()
	w := httptest.NewRecorder()
	h.feed.handler(FeedNyaa).ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/nyaa/api?t=search&apikey="+h.secret(t, FeedNyaa), http.NoBody))
	var doc struct {
		Items []servedItem `xml:"channel>item"`
		Error string       `xml:"description,attr"`
	}
	if err := xml.Unmarshal(w.Body.Bytes(), &doc); err != nil {
		t.Fatal(err)
	}
	if doc.Error != "" {
		return []servedItem{{Title: doc.Error}}
	}
	return doc.Items
}

// TestTheFeedIsSavedWithTheCheck: before the first check the feed says that it
// is not ready. A release new on SeaDex is told by the next check that counts,
// is there after a restart, and is not told by a check that did not count.
func TestTheFeedIsSavedWithTheCheck(t *testing.T) {
	h := newHouse(t)
	const ready = "https://nyaa.si/view/9"
	shows := func(when string, want bool) {
		t.Helper()
		got := h.nyaa(t)
		if there := slices.ContainsFunc(got, func(i servedItem) bool { return i.GUID == ready }); there != want {
			t.Errorf("%s: %+v, want the new release there: %v", when, got, want)
		}
	}
	if got := h.nyaa(t); len(got) != 1 || !strings.Contains(got[0].Title, "not ready yet") {
		t.Errorf("before the first check: %+v", got)
	}
	h.check(t, "")
	h.newest = []seadex.Entry{{AniListID: 1, Torrents: []seadex.Torrent{{
		ReleaseGroup: "GroupC", Tracker: "Nyaa", URL: ready, InfoHash: strings.Repeat("9", 40), IsBest: true,
		Files: []seadex.File{{Name: "Show 01 - S01E01 [GroupC] [BD 1080p].mkv", Length: 1 << 30}, {Name: "Show 01 - S01E02 [GroupC] [BD 1080p].mkv", Length: 1 << 30}},
	}}}}

	shown := h.outside.seadex
	h.outside.seadex = func(ctx context.Context) ([]seadex.Entry, error) {
		if _, err := filters.Save(ctx, h.db, settings.Save{By: "test"}, LibraryFilters{NoSpecials: true, SkippedTags: []SkippedTag{}}); err != nil {
			t.Error(err)
		}
		return shown(ctx)
	}
	h.check(t, missSettings)
	shows("after a check that did not count", false)
	h.outside.seadex = shown
	h.check(t, missSettings) // the feed still goes by the settings before
	shows("after a check ahead of the feed", false)
	if err := h.follow(t.Context()); err != nil {
		t.Fatal(err)
	}
	h.check(t, "")
	shows("after a check", true)
	h.reopen(t)
	shows("after a restart", true)
}

// TestTheDataOutlivesARestart: what was set up and found is there again.
func TestTheDataOutlivesARestart(t *testing.T) {
	h := newHouse(t)
	h.check(t, "")
	secret := h.secret(t, FeedNyaa)
	h.reopen(t)
	if l := h.list(t, 50, ""); len(l.Items) != 4 || h.secret(t, FeedNyaa) != secret {
		t.Errorf("%d titles, the same secret %v", len(l.Items), h.secret(t, FeedNyaa) == secret)
	}
}

// TestACheckOfOldSettingsDoesNotCount: whoever changes the settings while a
// check runs never sees a list about the old ones.
func TestACheckOfOldSettingsDoesNotCount(t *testing.T) {
	h := newHouse(t)
	h.check(t, "")
	real := h.outside.seadex
	h.outside.seadex = func(ctx context.Context) ([]seadex.Entry, error) {
		if _, err := connections.Save(ctx, h.db, settings.Save{By: "test"}, Connections{Servers: []LibraryServer{}}); err != nil {
			t.Error(err)
		}
		return real(ctx)
	}
	h.check(t, missSettings)
	if err := h.follow(t.Context()); err != nil {
		t.Fatal(err)
	}
	if l := h.list(t, 50, ""); len(l.Items) != 0 {
		t.Errorf("%d titles of a server that is gone", len(l.Items))
	}
}

// TestAnEmptyListIsFilledAtOnce: after a restore, or when the app ended right
// after its settings changed, the job history says that a check ran today, and
// still there must be one now.
func TestAnEmptyListIsFilledAtOnce(t *testing.T) {
	h := newHouse(t)
	conf, err := h.policy(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	turn := func(address string) {
		conf.conn.Prowlarr.NyaaURL = address
		if _, err := connections.Save(t.Context(), h.db, settings.Save{By: "test"}, conf.conn); err != nil {
			t.Fatal(err)
		}
	}
	nyaa := conf.conn.Prowlarr.NyaaURL
	turn("")
	if err := h.follow(t.Context()); err != nil {
		t.Fatal(err)
	}
	h.check(t, "")
	started := func() (n int) {
		for _, j := range h.runner.List() {
			if len(j.By) > 0 && j.By[0] == "settings" {
				n++
			}
		}
		return n
	}
	// As the store of a restarted app knows it: a check ended a moment ago.
	ended := time.Now()
	past := job.Job{ID: "X", Kind: jobFullCheck, State: job.Done, Asked: ended, Started: ended, Ended: ended}
	if err := h.db.Update(t.Context(), func(tx *bolttable.Tx) error { return jobRecords.Put(tx, past) }); err != nil {
		t.Fatal(err)
	}
	before := started()
	h.reopen(t)
	if n := started() - before; n != 0 {
		t.Fatalf("with a list: %d checks started", n)
	}
	turn(nyaa)
	before = started()
	h.reopen(t)
	if n := started() - before; n != 1 {
		t.Errorf("with a list of other settings: %d checks started, want 1", n)
	}
	turn("")
	if err := h.db.Update(t.Context(), func(tx *bolttable.Tx) error { return replace(tx, readings, nil) }); err != nil {
		t.Fatal(err)
	}
	before = started()
	h.reopen(t)
	if n := started() - before; n != 1 {
		t.Errorf("without a list: %d checks started, want 1", n)
	}
}

// TestTheFirstSetupChecksOnce: the timetable and the new settings both ask
// for the first check, and it runs once.
func TestTheFirstSetupChecksOnce(t *testing.T) {
	h := newHouse(t)
	conf, err := connections.Read(t.Context(), h.db)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := connections.Save(t.Context(), h.db, settings.Save{By: "test"}, Connections{Servers: []LibraryServer{}}); err != nil {
		t.Fatal(err)
	}
	if err := h.Close(); err != nil {
		t.Fatal(err)
	}
	h.conf.Data = t.TempDir()
	a, err := Open(t.Context(), h.conf)
	if err != nil {
		t.Fatal(err)
	}
	a.outside, h.App = h.outside, a
	ctx, stop := context.WithCancel(t.Context())
	ended := make(chan error, 1)
	go func() { ended <- a.Work(ctx) }()
	servers := conf.Value.Servers
	servers[0].ID = ""
	if _, err := connections.Save(ctx, a.db, settings.Save{By: "test"}, Connections{Servers: servers}); err != nil {
		t.Fatal(err)
	}
	var checks []job.Job
	for range 100 {
		time.Sleep(50 * time.Millisecond)
		checks = slices.DeleteFunc(a.runner.List(), func(j job.Job) bool { return j.Kind != jobFullCheck })
		if len(checks) > 0 && !slices.ContainsFunc(checks, func(j job.Job) bool { return j.Ended.IsZero() }) {
			break
		}
	}
	stop()
	if err := <-ended; err != nil {
		t.Error(err)
	}
	if len(checks) != 1 || checks[0].State != job.Done {
		t.Errorf("checks = %+v, want one that is done", checks)
	}
}

// TestAFolderOfSomebodyElseIsNamed: the first start in a folder Docker made
// as root says what to do.
func TestAFolderOfSomebodyElseIsNamed(t *testing.T) {
	if os.Getuid() == 0 {
		t.Skip("root may write everywhere")
	}
	dir := t.TempDir()
	if err := os.Chmod(dir, 0o500); err != nil { //nolint:gosec // a folder that cannot be written is the point
		t.Fatal(err)
	}
	_, err := Open(t.Context(), Config{Data: dir, Log: slog.New(slog.DiscardHandler)})
	if err == nil || !strings.Contains(err.Error(), fmt.Sprintf("chown -R %d:%d", os.Getuid(), os.Getgid())) {
		t.Errorf("err = %v, want the command that repairs it", err)
	}
}

// TestTagsThatLeaveNothingAreNamed: a mistyped tag is no empty library.
func TestTagsThatLeaveNothingAreNamed(t *testing.T) {
	h := newHouse(t)
	conf, err := connections.Read(t.Context(), h.db)
	if err != nil {
		t.Fatal(err)
	}
	conf.Value.Servers[0].OnlyTags = []string{"animee"}
	if _, err := connections.Save(t.Context(), h.db, settings.Save{By: "test"}, conf.Value); err != nil {
		t.Fatal(err)
	}
	if err := h.follow(t.Context()); err != nil {
		t.Fatal(err)
	}
	h.check(t, missPart)
	if l := h.list(t, 50, ""); len(l.Items) != 0 || !slices.Equal(l.Missing, []string{conf.Value.Servers[0].ID}) {
		t.Errorf("%d titles, missing %v", len(l.Items), l.Missing)
	}
}

// TestAnOlderVersionSaysWhich: "older" alone does not tell what to look for.
func TestAnOlderVersionSaysWhich(t *testing.T) {
	v2 := release.ParseRevision("Show - 01v2.mkv")
	got := titleOf("c", &audit.Row{Verdict: audit.VerdictOlderRevision, CurrentRevision: release.ParseRevision("Show - 01.mkv"), BestRevision: v2})
	if got.HaveVersion != "v1" || got.BestVersion != "v2" {
		t.Errorf("versions %q and %q, want v1 and v2", got.HaveVersion, got.BestVersion)
	}
	if other := titleOf("c", &audit.Row{Verdict: audit.VerdictBest, BestRevision: v2}); other.BestVersion != "" {
		t.Errorf("a best release names a newer version %q", other.BestVersion)
	}
}
