package server

import (
	"log/slog"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/cplieger/go/errcode"
	"github.com/cplieger/seadex-scout/internal/grablog"
	"github.com/cplieger/seadex-scout/internal/indexer"
	"github.com/cplieger/seadex-scout/internal/seadex"
	"github.com/cplieger/seadex-scout/internal/store"
	"github.com/cplieger/seadex-scout/internal/view"
	"github.com/cplieger/seadex-scout/internal/wire"
)

// feedPublisher publishes catalogue passes into the fixture's store, each
// at the clock the caller sets, so items are first seen at known times.
type feedPublisher struct {
	w   *indexer.FeedWriter
	f   *readsFixture
	now time.Time
}

func newFeedPublisher(f *readsFixture) *feedPublisher {
	p := &feedPublisher{f: f}
	p.w = indexer.NewFeedWriter(&indexer.FeedWriterConfig{
		Store: f.st, Tables: &indexer.Tables{}, Feed: &indexer.Feed{},
		Now: func() time.Time { return p.now },
		Live: func() *indexer.UpstreamConfig {
			return &indexer.UpstreamConfig{NyaaTorznabURL: "http://prowlarr/1/api", ABTorznabURL: "http://prowlarr/2/api", ABPasskey: "test-passkey"}
		},
	}, slog.New(slog.DiscardHandler), nil)
	return p
}

// entryInfos are what the fixture's producer says of each AniList id; an id
// it does not list is a series.
var entryInfos = map[int]indexer.EntryInfo{
	2:      {Kind: indexer.KindMovie},
	5:      {Kind: indexer.KindMovie, SeriesTitle: "Monogatari", TwinEpisodes: []int{1}, TwinEntryEpisodes: 1},
	200001: {Kind: indexer.KindSeries, Withheld: indexer.WithheldNoStatedRun},
	200003: {Kind: indexer.KindSeries, Withheld: indexer.WithheldNoStatedRun},
}

func (p *feedPublisher) publish(t *testing.T, at time.Time, entries []seadex.Entry) {
	t.Helper()
	p.now = at
	info := indexer.FeedInfo{Entry: func(id int) indexer.EntryInfo {
		if info, ok := entryInfos[id]; ok {
			return info
		}
		return indexer.EntryInfo{Kind: indexer.KindSeries}
	}}
	pub, err := p.w.Rebuild(t.Context(), entries, info)
	if err != nil {
		t.Fatal(err)
	}
	p.f.write(t, func(tx *store.Tx) error { return pub.Write(tx, nil) })
}

func release(alID int, tracker, url, file string, best bool) seadex.Entry {
	return seadex.Entry{AniListID: alID, Torrents: []seadex.Torrent{{
		Tracker: tracker, URL: url, IsBest: best, ReleaseGroup: "G",
		Files: []seadex.File{{Name: file, Length: 1 << 30}},
	}}}
}

var (
	seedRelease = release(9, "Nyaa", "https://nyaa.si/view/9", "[G] Seed - 01 (1080p).mkv", true)
	frierenRel  = release(1, "Nyaa", "https://nyaa.si/view/1", "[SubsPlease] Frieren\u202e - 01 (1080p).mkv", true)
	lookBackRel = release(2, "Nyaa", "https://nyaa.si/view/2", "[Arid] Look Back (BD 1080p).mkv", false)
	abRel       = release(3, "AnimeBytes", "https://animebytes.tv/torrents.php?id=10&torrentid=3", "[Vodes] Dandadan - 01 (1080p).mkv", true)
	monoRel     = release(4, "Nyaa", "https://nyaa.si/view/4", "[LYS1TH3A] Mononoke - 01 (1080p).mkv", false)
)

// seedReleases publishes a baseline, then Frieren (a series, held and
// imported in Sonarr) and Look Back (a film, held unmonitored and grabbed
// in Radarr) two hours ago, then an AnimeBytes series and Mononoke, which
// the library does not hold, an hour ago.
func seedReleases(t *testing.T, f *readsFixture) {
	t.Helper()
	p := newFeedPublisher(f)
	p.publish(t, readsT0.Add(-3*time.Hour), []seadex.Entry{seedRelease})
	p.publish(t, readsT0.Add(-2*time.Hour), []seadex.Entry{seedRelease, frierenRel, lookBackRel})
	p.publish(t, readsT0.Add(-time.Hour), []seadex.Entry{seedRelease, frierenRel, lookBackRel, abRel, monoRel})
	f.write(t, func(tx *store.Tx) error {
		held := []struct {
			k         view.Key
			title     string
			monitored bool
		}{{view.Key{Arr: "sonarr", AniListID: 1}, "Frieren\u202e", true}, {view.Key{Arr: "radarr", AniListID: 2}, "Look Back", false}}
		for _, h := range held {
			c := &view.Copy{Shape: view.ShapeJudged, Title: h.title, Item: h.k.AniListID, Judged: view.Judged{Verdict: "have_best", Monitored: h.monitored}}
			if _, err := f.rd.View.Put(tx, h.k, c, view.PutOptions{Now: readsT0}); err != nil {
				return err
			}
		}
		return nil
	})
	frieren, lookBack := releaseGrab("nyaa:1", "sonarr", 1), releaseGrab("nyaa:2", "radarr", 2)
	frieren.State = grablog.Imported
	f.rd.Grabs.Heard("sonarr", []grablog.Download{frieren})
	f.rd.Grabs.Heard("radarr", []grablog.Download{lookBack})
}

// releaseGrab is arr's grab of the feed item for its copy of alID, 90
// minutes ago.
func releaseGrab(item, arr string, alID int) grablog.Download {
	at := readsT0.Add(-90 * time.Minute)
	return grablog.Download{
		RecordID: alID, At: at, GrabbedAt: at, State: grablog.Grabbed, FeedItem: item, GUID: "g-" + item, DownloadID: "dl-" + item,
		Copy: view.Key{Arr: arr, AniListID: alID}, Item: alID, Title: "grabbed " + item,
	}
}

func releaseKeys(items []wire.ReleaseItem) []string {
	out := []string{}
	for _, it := range items {
		out = append(out, it.Key)
	}
	return out
}

func (f *readsFixture) releasesPage(t *testing.T, query string) wire.Releases {
	t.Helper()
	var out wire.Releases
	if w := f.get(t, "/api/v1/releases?"+query, &out); w.Code != http.StatusOK {
		t.Fatalf("GET /api/v1/releases?%s = %d %s", query, w.Code, w.Body)
	}
	return out
}

func TestReleasesRead(t *testing.T) {
	f := newReadsFixture(t)
	seedReleases(t, f)
	got := f.releasesPage(t, "")

	if want := []string{"nyaa:4", "ab:3", "nyaa:2", "nyaa:1"}; !slices.Equal(releaseKeys(got.Items), want) {
		t.Fatalf("items = %v, want %v", releaseKeys(got.Items), want)
	}
	if got.Total != 4 || got.Offset != 0 {
		t.Errorf("total, offset = %d, %d, want 4, 0", got.Total, got.Offset)
	}
	byKey := map[string]wire.ReleaseItem{}
	for _, it := range got.Items {
		byKey[it.Key] = it
	}
	t.Run("item facts", func(t *testing.T) {
		for key, want := range map[string]struct {
			tracker, seadex string
			seen            time.Time
		}{
			"nyaa:4": {"nyaa", "alt", readsT0.Add(-time.Hour)},
			"ab:3":   {"ab", "best", readsT0.Add(-time.Hour)},
			"nyaa:2": {"nyaa", "alt", readsT0.Add(-2 * time.Hour)},
			"nyaa:1": {"nyaa", "best", readsT0.Add(-2 * time.Hour)},
		} {
			it := byKey[key]
			if it.Tracker != want.tracker || it.Seadex != want.seadex || !it.FirstSeen.Equal(want.seen) || it.Bytes != 1<<30 {
				t.Errorf("%s = %+v, want tracker %s, seadex %s, first seen %v", key, it, want.tracker, want.seadex, want.seen)
			}
		}
		if title := byKey["nyaa:1"].Title; !strings.Contains(title, "Frieren") || strings.ContainsRune(title, '\u202e') {
			t.Errorf("title = %q, want Frieren with the bidi override sanitized", title)
		}
	})
	t.Run("copy lines", func(t *testing.T) {
		if c := byKey["nyaa:1"].Copies; len(c) != 1 || c[0].Arr != wire.ArrSonarr || c[0].ID != "1:sonarr" || c[0].Title != "Frieren " ||
			!c[0].Monitored || c[0].Grab == nil || c[0].Grab.State != wire.GrabState(grablog.Imported) {
			t.Errorf("Frieren lines = %+v", c)
		}
		if c := byKey["nyaa:2"].Copies; len(c) != 1 || c[0].Arr != wire.ArrRadarr || c[0].ID != "2:radarr" || c[0].Monitored ||
			c[0].Grab == nil || c[0].Grab.State != wire.GrabState(grablog.Grabbed) {
			t.Errorf("Look Back lines = %+v", c)
		}
		for _, key := range []string{"nyaa:4", "ab:3"} {
			if c := byKey[key].Copies; len(c) != 1 || c[0].Arr != wire.ArrSonarr || c[0].ID != "" || c[0].Grab != nil {
				t.Errorf("%s lines = %+v, want one Sonarr line not in the library", key, c)
			}
		}
	})
}

// TestReleasesFilters pins S8's URL filters: each narrows the table, and
// total counts what it keeps.
func TestReleasesFilters(t *testing.T) {
	f := newReadsFixture(t)
	seedReleases(t, f)
	for query, want := range map[string][]string{
		"tracker=ab":                         {"ab:3"},
		"tracker=nyaa":                       {"nyaa:4", "nyaa:2", "nyaa:1"},
		"seadex=best":                        {"ab:3", "nyaa:1"},
		"seadex=alt":                         {"nyaa:4", "nyaa:2"},
		"library=in":                         {"nyaa:2", "nyaa:1"},
		"library=out":                        {"nyaa:4", "ab:3"},
		"library=unmonitored":                {"nyaa:2"},
		"arr=radarr":                         {"nyaa:2"},
		"arr=sonarr":                         {"nyaa:4", "ab:3", "nyaa:1"},
		"status=imported":                    {"nyaa:1"},
		"status=grabbed":                     {"nyaa:2"},
		"status=not_grabbed":                 {"nyaa:4", "ab:3"},
		"status=imported&status=not_grabbed": {"nyaa:4", "ab:3", "nyaa:1"},
		"status=not_grabbed&status=unknown":  {"nyaa:4", "ab:3"},
		"status=unknown":                     {},
		"status=failed":                      {},
		"q=FRIEREN":                          {"nyaa:1"},
		"q=dandadan&tracker=nyaa":            {},
		"arr=sonarr&library=in":              {"nyaa:1"},
		"arr=radarr&status=not_grabbed":      {},
	} {
		t.Run(query, func(t *testing.T) {
			got := f.releasesPage(t, query)
			if !slices.Equal(releaseKeys(got.Items), want) || got.Total != int64(len(want)) {
				t.Errorf("items = %v (total %d), want %v", releaseKeys(got.Items), got.Total, want)
			}
		})
	}
}

// TestReleasesUnheardArr: with no answer of an arr, its lines are unknown,
// never not_grabbed.
func TestReleasesUnheardArr(t *testing.T) {
	f := newReadsFixture(t)
	seedReleases(t, f)
	f.rd.Grabs.Heard("sonarr", nil)
	for query, want := range map[string][]string{
		"status=unknown":     {"nyaa:4", "ab:3", "nyaa:1"},
		"status=not_grabbed": {},
		"status=grabbed":     {"nyaa:2"},
	} {
		if got := releaseKeys(f.releasesPage(t, query).Items); !slices.Equal(got, want) {
			t.Errorf("%s = %v, want %v", query, got, want)
		}
	}
}

// TestReleasesPaging pins the route's pager: one item a page walks every
// item once with its offset, a newer cursor pages back, and a commit
// between two reads shifts no page.
func TestReleasesPaging(t *testing.T) {
	f := newReadsFixture(t)
	seedReleases(t, f)
	var seen []string
	query := "limit=1"
	var second wire.Releases
	for i := range 5 {
		p := f.releasesPage(t, query)
		if p.Offset != int64(i) || p.Total != 4 {
			t.Errorf("page %d: offset %d, total %d", i, p.Offset, p.Total)
		}
		seen = append(seen, releaseKeys(p.Items)...)
		if i == 1 {
			second = p
		}
		if p.NextCursor == "" {
			break
		}
		query = "limit=1&cursor=" + url.QueryEscape(p.NextCursor)
	}
	if want := []string{"nyaa:4", "ab:3", "nyaa:2", "nyaa:1"}; !slices.Equal(seen, want) {
		t.Errorf("paged %v, want %v", seen, want)
	}
	back := f.releasesPage(t, "limit=1&cursor="+url.QueryEscape(second.PrevCursor))
	if !slices.Equal(releaseKeys(back.Items), []string{"nyaa:4"}) || back.Offset != 0 {
		t.Errorf("newer than page 2 = %v, offset %d", releaseKeys(back.Items), back.Offset)
	}
	f.rd.Grabs.Heard("sonarr", []grablog.Download{releaseGrab("nyaa:4", "sonarr", 4), releaseGrab("nyaa:1", "sonarr", 1)})
	again := f.releasesPage(t, "limit=1&cursor="+url.QueryEscape(second.NextCursor))
	if !slices.Equal(releaseKeys(again.Items), []string{"nyaa:2"}) || again.Offset != 2 {
		t.Errorf("after a new grab = %v, offset %d", releaseKeys(again.Items), again.Offset)
	}
}

// TestReleasesManyItems pins the default page and the 120-item pager at
// the route: 120 items first seen in one pass share an instant, so the
// cursor's item key alone keeps the pages apart.
func TestReleasesManyItems(t *testing.T) {
	f := newReadsFixture(t)
	p := newFeedPublisher(f)
	p.publish(t, readsT0.Add(-3*time.Hour), []seadex.Entry{seedRelease})
	entries := []seadex.Entry{seedRelease}
	for i := 100; i < 220; i++ {
		n := strconv.Itoa(i)
		entries = append(entries, release(i, "Nyaa", "https://nyaa.si/view/"+n, "[G] Show "+n+" - 01 (1080p).mkv", true))
	}
	p.publish(t, readsT0.Add(-time.Hour), entries)

	first := f.releasesPage(t, "")
	if len(first.Items) != 50 || first.Total != 120 || first.Offset != 0 {
		t.Fatalf("no limit: %d items, total %d, offset %d", len(first.Items), first.Total, first.Offset)
	}
	second := f.releasesPage(t, "cursor="+url.QueryEscape(first.NextCursor))
	if len(second.Items) != 50 || second.Offset != 50 || second.Total != 120 {
		t.Errorf("older page: %d items, offset %d", len(second.Items), second.Offset)
	}
	if slices.ContainsFunc(second.Items, func(it wire.ReleaseItem) bool { return slices.Contains(releaseKeys(first.Items), it.Key) }) {
		t.Error("the older page repeats a row of the newest")
	}
	back := f.releasesPage(t, "cursor="+url.QueryEscape(second.PrevCursor))
	if !slices.Equal(releaseKeys(back.Items), releaseKeys(first.Items)) || back.Offset != 0 {
		t.Errorf("newer than the older page: offset %d, same rows %v", back.Offset, slices.Equal(releaseKeys(back.Items), releaseKeys(first.Items)))
	}
	last := f.releasesPage(t, "cursor="+url.QueryEscape(second.NextCursor))
	if len(last.Items) != 20 || last.Offset != 100 || last.NextCursor != "" {
		t.Errorf("last page: %d items, offset %d, next %q", len(last.Items), last.Offset, last.NextCursor)
	}
}

func TestReleasesRefusals(t *testing.T) {
	f := newReadsFixture(t)
	seedReleases(t, f)
	for query, code := range map[string]errcode.Code{
		"cursor=!!!":                  wire.CodeCursorInvalid,
		"limit=0":                     wire.CodeBadQuery,
		"page=2":                      wire.CodeBadQuery,
		"status=grabbed,bogus":        wire.CodeBadQuery,
		"status=grabbed&status=bogus": wire.CodeBadQuery,
		"status=not_grabbed,unknown":  wire.CodeBadQuery,
		"tracker=tosho":               wire.CodeBadQuery,
	} {
		t.Run(query, func(t *testing.T) {
			w := f.get(t, "/api/v1/releases?"+query, nil)
			if w.Code != http.StatusBadRequest {
				t.Fatalf("= %d %s, want 400", w.Code, w.Body)
			}
			if env := decodeEnvelope(t, w.Body); env.Code != code {
				t.Errorf("code = %s, want %s", env.Code, code)
			}
		})
	}
}

// TestReleasesTwinLines pins a film served to Sonarr through its twin: one
// line per arr, each with its own copy and grab, and a filter that
// matches when either line does.
func TestReleasesTwinLines(t *testing.T) {
	f := newReadsFixture(t)
	p := newFeedPublisher(f)
	twin := release(5, "Nyaa", "https://nyaa.si/view/5", "[G] Kizumonogatari (BD 1080p).mkv", true)
	p.publish(t, readsT0.Add(-3*time.Hour), []seadex.Entry{seedRelease})
	p.publish(t, readsT0.Add(-time.Hour), []seadex.Entry{seedRelease, twin})
	k := view.Key{Arr: "radarr", AniListID: 5}
	f.write(t, func(tx *store.Tx) error {
		c := &view.Copy{Shape: view.ShapeJudged, Title: "Kizumonogatari", Item: 5, Judged: view.Judged{Verdict: "have_best", Monitored: true}}
		_, err := f.rd.View.Put(tx, k, c, view.PutOptions{Now: readsT0})
		return err
	})
	grab := releaseGrab("nyaa:5", "radarr", 5)
	grab.State = grablog.Imported
	f.rd.Grabs.Heard("sonarr", []grablog.Download{})
	f.rd.Grabs.Heard("radarr", []grablog.Download{grab})

	got := f.releasesPage(t, "")
	if len(got.Items) != 1 {
		t.Fatalf("items = %v", releaseKeys(got.Items))
	}
	if c := got.Items[0].Copies; len(c) != 2 ||
		c[0].Arr != wire.ArrSonarr || c[0].ID != "" || c[0].Grab != nil ||
		c[1].Arr != wire.ArrRadarr || c[1].ID != "5:radarr" || c[1].Grab == nil || c[1].Grab.State != wire.GrabState(grablog.Imported) {
		t.Errorf("lines = %+v, want Sonarr not in the library, then Radarr imported", c)
	}
	for query, want := range map[string][]string{
		"status=not_grabbed":    {"nyaa:5"},
		"status=imported":       {"nyaa:5"},
		"library=out":           {"nyaa:5"},
		"library=in":            {"nyaa:5"},
		"arr=sonarr&library=in": {},
		"arr=sonarr":            {"nyaa:5"},
	} {
		t.Run(query, func(t *testing.T) {
			if p := f.releasesPage(t, query); !slices.Equal(releaseKeys(p.Items), want) {
				t.Errorf("items = %v, want %v", releaseKeys(p.Items), want)
			}
		})
	}
}

func TestLineStatus(t *testing.T) {
	grab := &wire.GrabRecord{State: wire.GrabState(grablog.Downloading)}
	for name, tc := range map[string]struct {
		line       wire.ReleaseCopy
		unreadable bool
		want       wire.ReleaseStatus
	}{
		"a record":                      {wire.ReleaseCopy{Grab: grab}, false, "downloading"},
		"a record on an unreadable arr": {wire.ReleaseCopy{Grab: grab}, true, "downloading"},
		"no record":                     {wire.ReleaseCopy{}, false, "not_grabbed"},
		"no record, arr unreadable":     {wire.ReleaseCopy{}, true, "unknown"},
	} {
		t.Run(name, func(t *testing.T) {
			if got := lineStatus(&tc.line, tc.unreadable); got != tc.want {
				t.Errorf("lineStatus = %q, want %q", got, tc.want)
			}
		})
	}
}
