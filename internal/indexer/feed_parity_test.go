package indexer

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/cplieger/seadex-scout/internal/seadex"
)

const v2RSSDir = "testdata/v2-rss"

type recFile struct {
	Name   string `json:"name"`
	Length int64  `json:"length"`
}

type recTorrent struct {
	ReleaseGroup string    `json:"release_group"`
	Tracker      string    `json:"tracker"`
	InfoHash     string    `json:"info_hash"`
	URL          string    `json:"url"`
	Files        []recFile `json:"files"`
	Tags         []string  `json:"tags"`
	IsBest       bool      `json:"is_best"`
	DualAudio    bool      `json:"dual_audio"`
}

type recEntry struct {
	AniListID int          `json:"anilist_id"`
	Torrents  []recTorrent `json:"torrents"`
}

type recRange struct {
	Season int `json:"season"`
	First  int `json:"first"`
	Last   int `json:"last"`
}

type recInfo struct {
	Title             string     `json:"title"`
	SeriesTitle       string     `json:"series_title"`
	Kind              string     `json:"kind"`
	Seasons           []recRange `json:"seasons"`
	TwinEpisodes      []int      `json:"twin_episodes"`
	Year              int        `json:"year"`
	Season            int        `json:"season"`
	TvdbID            int        `json:"tvdb_id"`
	TwinEntryEpisodes int        `json:"twin_entry_episodes"`
	TwinSeason        int        `json:"twin_season"`
	SeasonKnown       bool       `json:"season_known"`
}

type recRequest struct {
	File  string `json:"file"`
	Path  string `json:"path"`
	Query string `json:"query"`
}

// recInputs is inputs.json, the recording's catalogue, entry facts, clock,
// upstream wiring and requests.
type recInputs struct {
	Now       time.Time          `json:"now"`
	Info      map[string]recInfo `json:"info"`
	NyaaURL   string             `json:"nyaa_torznab_url"`
	ABURL     string             `json:"ab_torznab_url"`
	ABPasskey string             `json:"ab_passkey"`
	Entries   []recEntry         `json:"entries"`
	Requests  []recRequest       `json:"requests"`
}

func loadRecording(tb testing.TB) recInputs {
	tb.Helper()
	data, err := os.ReadFile(filepath.Join(v2RSSDir, "inputs.json"))
	if err != nil {
		tb.Fatal(err)
	}
	var in recInputs
	if err := json.Unmarshal(data, &in); err != nil {
		tb.Fatal(err)
	}
	return in
}

func (in *recInputs) entries() []seadex.Entry {
	out := make([]seadex.Entry, 0, len(in.Entries))
	for _, e := range in.Entries {
		se := seadex.Entry{AniListID: e.AniListID}
		for _, tr := range e.Torrents {
			st := seadex.Torrent{ReleaseGroup: tr.ReleaseGroup, Tracker: tr.Tracker, InfoHash: tr.InfoHash, URL: tr.URL, Tags: tr.Tags, IsBest: tr.IsBest, DualAudio: tr.DualAudio}
			for _, f := range tr.Files {
				st.Files = append(st.Files, seadex.File{Name: f.Name, Length: f.Length})
			}
			se.Torrents = append(se.Torrents, st)
		}
		out = append(out, se)
	}
	return out
}

func (in *recInputs) info(id int) EntryInfo {
	ri, ok := in.Info[strconv.Itoa(id)]
	if !ok {
		return EntryInfo{}
	}
	ei := EntryInfo{
		Title: ri.Title, SeriesTitle: ri.SeriesTitle, Year: ri.Year, Season: ri.Season, SeasonKnown: ri.SeasonKnown,
		TvdbID: ri.TvdbID, TwinEpisodes: ri.TwinEpisodes, TwinEntryEpisodes: ri.TwinEntryEpisodes, TwinSeason: ri.TwinSeason,
	}
	switch ri.Kind {
	case "series":
		ei.Kind = KindSeries
	case "movie":
		ei.Kind = KindMovie
	}
	for _, r := range ri.Seasons {
		ei.Seasons = append(ei.Seasons, SeasonRange(r))
	}
	return ei
}

// replayRecording publishes the recorded catalogue through the store over a
// ledger holding one unrelated row (a ledger that is not a first boot, as the
// recording's empty publication log was not), then each later pass, and
// returns a server over the result whose clock reads the last pass's time.
func replayRecording(tb testing.TB, in *recInputs, info func(int) EntryInfo, later ...[]seadex.Entry) *Indexer {
	tb.Helper()
	fs := newFeedStore(tb)
	fs.seedLedger(tb, "nyaa:0")
	up := UpstreamConfig{NyaaTorznabURL: in.NyaaURL, ABTorznabURL: in.ABURL, ABPasskey: in.ABPasskey}
	fs.publish(tb, fs.writer(up, in.Now), in.entries(), FeedInfo{Entry: in.info}, nil)
	at := in.Now
	for i, entries := range later {
		at = in.Now.Add(time.Duration(i+1) * time.Hour)
		fs.publish(tb, fs.writer(up, at), entries, FeedInfo{Entry: info}, nil)
	}
	srv := emptyRSSUpstream(tb)
	ix := New(&Config{
		Keys:      envKey("k"),
		Feed:      fs.feed,
		Upstreams: on(UpstreamConfig{NyaaTorznabURL: srv.URL + "/1/api", ABTorznabURL: srv.URL + "/2/api", ProwlarrAPIKey: "pk", ABPasskey: in.ABPasskey}),
	}, slog.New(slog.DiscardHandler), srv.Client())
	ix.now = func() time.Time { return at }
	return ix
}

// TestServedRSSMatchesV2 is the parity rule: over aired-order inputs
// the store-backed feed serves v2's recorded bodies byte for byte.
func TestServedRSSMatchesV2(t *testing.T) {
	in := loadRecording(t)
	ix := replayRecording(t, &in, in.info)
	for _, rq := range in.Requests {
		t.Run(rq.File, func(t *testing.T) {
			raw, err := os.ReadFile(filepath.Join(v2RSSDir, rq.File))
			if err != nil {
				t.Fatal(err)
			}
			_, want, ok := bytes.Cut(raw, []byte("-->\n"))
			if !ok {
				t.Fatalf("%s has no recording header", rq.File)
			}
			body, code := serveRaw(ix, rq.Path, rq.Query)
			if code != 200 {
				t.Fatalf("GET %s?%s = %d", rq.Path, rq.Query, code)
			}
			if body != string(want) {
				t.Errorf("GET %s?%s differs from %s\n got: %s\nwant: %s", rq.Path, rq.Query, rq.File, body, want)
			}
		})
	}
}

// TestNonAiredOrderSeriesServedAsLabelled is order translation's feed rule:
// the feed takes no episode order, so a journaled item a later
// pass carries is served with the labels it was journaled with, where v2
// dropped a non-aired-order series' carried item.
func TestNonAiredOrderSeriesServedAsLabelled(t *testing.T) {
	in := loadRecording(t)
	const kaguya = 112641
	var rest []seadex.Entry
	for _, e := range in.entries() {
		if e.AniListID != kaguya {
			rest = append(rest, e)
		}
	}
	want, _ := serveRaw(replayRecording(t, &in, in.info), "/nyaa", "")
	if !strings.Contains(want, "Kaguya-sama: Love is War - 05 1080p [SubsPlease]") {
		t.Fatalf("the replay serves no Kaguya item:\n%s", want)
	}
	got, _ := serveRaw(replayRecording(t, &in, in.info, rest), "/nyaa", "")
	if got != want {
		t.Errorf("carrying the Kaguya item changed the served feed\n got: %s\nwant: %s", got, want)
	}
}

// TestStartSnapshotServesTheStoredFeed pins the start snapshot: read
// from the store alone, it serves what the publish that wrote it served, on
// every recorded request.
func TestStartSnapshotServesTheStoredFeed(t *testing.T) {
	in := loadRecording(t)
	fs := newFeedStore(t)
	fs.seedLedger(t, "nyaa:0")
	up := UpstreamConfig{NyaaTorznabURL: in.NyaaURL, ABTorznabURL: in.ABURL, ABPasskey: in.ABPasskey}
	fs.publish(t, fs.writer(up, in.Now), in.entries(), FeedInfo{Entry: in.info}, nil)
	snap, err := fs.tables.LoadSnapshot(t.Context(), fs.st, nil)
	if err != nil {
		t.Fatal(err)
	}
	if snap.Generation() != fs.feed.Current().Generation() {
		t.Errorf("start snapshot generation = %d, want the publish's %d", snap.Generation(), fs.feed.Current().Generation())
	}
	started := &Feed{}
	started.Swap(snap)
	srv := emptyRSSUpstream(t)
	server := func(f *Feed) *Indexer {
		return New(&Config{
			Keys:      envKey("k"),
			Feed:      f,
			Upstreams: on(UpstreamConfig{NyaaTorznabURL: srv.URL + "/1/api", ABTorznabURL: srv.URL + "/2/api", ProwlarrAPIKey: "pk", ABPasskey: in.ABPasskey}),
		}, slog.New(slog.DiscardHandler), srv.Client())
	}
	published, restarted := server(fs.feed), server(started)
	for _, rq := range in.Requests {
		t.Run(rq.File, func(t *testing.T) {
			want, _ := serveRaw(published, rq.Path, rq.Query)
			if got, _ := serveRaw(restarted, rq.Path, rq.Query); got != want {
				t.Errorf("GET %s?%s from the start snapshot\n got: %s\nwant: %s", rq.Path, rq.Query, got, want)
			}
		})
	}
}

// benchFeedItems is the journal size the RSS budget is stated at.
const benchFeedItems = 50_000

// benchCatalogue is benchFeedItems curated Nyaa releases over 2,000 entries.
func benchCatalogue() []seadex.Entry {
	const entries = 2_000
	out := make([]seadex.Entry, entries)
	for i := range out {
		out[i].AniListID = i + 1
	}
	for n := range benchFeedItems {
		e := &out[n%entries]
		e.Torrents = append(e.Torrents, seadex.Torrent{
			Tracker: "Nyaa", URL: fmt.Sprintf("https://nyaa.si/view/%d", n+1),
			InfoHash: fmt.Sprintf("%040x", n+1), IsBest: true, ReleaseGroup: "G",
			Files: []seadex.File{{Name: fmt.Sprintf("Show %d - 01 (1080p) [G].mkv", n+1), Length: 1 << 30}},
		})
	}
	return out
}

func BenchmarkTorznabRSS(b *testing.B) {
	fs := newFeedStore(b)
	fs.seedLedger(b, "nyaa:0")
	fs.publish(b, fs.writer(nyaaOnly, time.Date(2026, 11, 1, 12, 0, 0, 0, time.UTC)), benchCatalogue(), FeedInfo{}, nil)
	if n := len(fs.feed.Current().snap.NyaaFeed); n != benchFeedItems {
		b.Fatalf("the feed serves %d items, want %d", n, benchFeedItems)
	}
	srv := emptyRSSUpstream(b)
	ix := New(&Config{Keys: envKey("k"), Feed: fs.feed, Upstreams: on(UpstreamConfig{NyaaTorznabURL: srv.URL + "/1/api", ProwlarrAPIKey: "pk"})},
		slog.New(slog.DiscardHandler), srv.Client())
	b.ReportAllocs()
	for b.Loop() {
		body, code := serveRaw(ix, "/nyaa", "")
		if code != 200 {
			b.Fatal(code)
		}
		_, _ = io.Discard.Write([]byte(body))
	}
}
