package indexer

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/cplieger/seadex-scout/internal/align"
	"github.com/cplieger/seadex-scout/internal/seadex"
)

func twinFiles(lengths map[string]int64) []seadex.File {
	files := make([]seadex.File, 0, len(lengths))
	for name, length := range lengths {
		files = append(files, seadex.File{Name: name, Length: length})
	}
	return files
}

func numberedFiles(format string, first, last int, length int64) map[string]int64 {
	out := make(map[string]int64, last-first+1)
	for e := first; e <= last; e++ {
		out[fmt.Sprintf(format, e)] = length
	}
	return out
}

// twinTitle is t's Sonarr item title where info's entry alone holds it, with
// the entry's season resolved to its twin's, as the producer resolves it.
func twinTitle(t *seadex.Torrent, info *EntryInfo) string {
	in := *info
	in.Season, in.SeasonKnown = in.TwinSeason, true
	infoFor := func(int) EntryInfo { return in }
	holders := []curatedRef{{entry: &seadex.Entry{AniListID: 1}, torrent: t}}
	return sonarrTwin(decideSeasonZero(holders, false, infoFor), holders, infoFor)
}

func TestTwinTitle(t *testing.T) {
	film := twinFiles(map[string]int64{
		"[G] Lelouch of the Resurrection (BD 1080p).mkv":         8 << 30,
		"[G] Lelouch of the Resurrection (BD 1080p) - NCOP.mkv":  100 << 20,
		"Extras/[G] Lelouch of the Resurrection - Trailer.mkv":   50 << 20,
		"[G] Lelouch of the Resurrection (BD 1080p).ass":         1 << 20,
		"Extras/[G] Lelouch of the Resurrection - Menu (BD).mkv": 10 << 20,
	})
	// lone is the film alone, beside its subtitles: no other video.
	lone := twinFiles(map[string]int64{
		"[G] Lelouch of the Resurrection (BD 1080p).mkv": 8 << 30,
		"[G] Lelouch of the Resurrection (BD 1080p).ass": 1 << 20,
	})
	filmWithSeries := numberedFiles("[Arid] Steins;Gate - %02d (BD 1080p).mkv", 1, 24, 3<<29)
	filmWithSeries["[Arid] Steins;Gate - The Movie - Load Region of Deja Vu (BD 1080p).mkv"] = 8 << 30
	hyoukaPack := numberedFiles("[MTBB] Hyouka - %02d (BD 1080p).mkv", 1, 22, 1<<30)
	hyoukaPack["[MTBB] Hyouka - 11.5 (OVA) (BD 1080p).mkv"] = 1 << 30
	geass := EntryInfo{TvdbID: routedTvdbID, Kind: KindMovie, TwinEpisodes: []int{4}, TwinEntryEpisodes: 1, SeriesTitle: "Code Geass"}
	fallback := geass
	fallback.TwinEntryEpisodes = 0
	ovaFallback := fallback
	ovaFallback.Kind = KindSeries
	tests := []struct {
		name      string
		files     []seadex.File
		info      EntryInfo
		want      string
		dualAudio bool
	}{
		{name: "a film alone", files: lone, info: geass, dualAudio: true, want: "Code Geass S00E04 1080p BluRay Dual Audio [G]"},
		// The census counts every video: a creditless opening, a trailer and
		// a menu beside the film are more files than the one-episode run.
		{name: "a film with BD extras", files: film, info: geass, dualAudio: true},
		{
			name: "a whole-season pack holding the OVA", files: twinFiles(hyoukaPack),
			info: EntryInfo{TvdbID: routedTvdbID, TwinEpisodes: []int{1}, TwinEntryEpisodes: 1, SeriesTitle: "Hyouka"},
		},
		{
			name: "a film shipped with the series it follows", files: twinFiles(filmWithSeries),
			info: EntryInfo{TvdbID: routedTvdbID, Kind: KindMovie, TwinEpisodes: []int{2}, TwinEntryEpisodes: 1, SeriesTitle: "Steins;Gate"},
		},
		{
			name: "one episode of a four-episode ONA", files: twinFiles(map[string]int64{"[AtlasSubbed] Mini Yuri - 01 1080p.mkv": 1 << 28}),
			info: EntryInfo{TvdbID: routedTvdbID, TwinEpisodes: []int{5, 6, 7, 8}, TwinEntryEpisodes: 4, SeriesTitle: "Mini Yuri"},
		},
		{
			name: "two of five episodes of an OVA", files: twinFiles(numberedFiles("[G] Food Wars - S00E%02d (BD 1080p).mkv", 2, 3, 1<<30)),
			info: EntryInfo{TvdbID: routedTvdbID, TwinEpisodes: []int{2, 3, 4, 5, 6}, TwinEntryEpisodes: 5, SeriesTitle: "Food Wars!"},
		},
		{
			name: "two placed episodes beside three unrecognised videos",
			files: twinFiles(map[string]int64{
				"[sam] Kuroshitsuji - Book of Murder - 01 [BD 1080p].mkv":  3 << 30,
				"[sam] Kuroshitsuji - Book of Murder - 02 [BD 1080p].mkv":  3 << 30,
				"[sam] Kuroshitsuji - Book of the Atlantic [BD 1080p].mkv": 3 << 30,
				"[sam] Kuroshitsuji - Book of Circus [BD 1080p].mkv":       3 << 30,
				"[sam] Kuroshitsuji - Lucifer [BD 1080p].mkv":              3 << 30,
			}),
			info: EntryInfo{TvdbID: routedTvdbID, TwinEpisodes: []int{9, 10}, TwinEntryEpisodes: 2, SeriesTitle: "Black Butler"},
		},
		{
			name: "a two-part special in two files", files: twinFiles(numberedFiles("[sam] Kuroshitsuji - Book of Murder - %02d [BD 1080p FLAC].mkv", 1, 2, 3<<30)),
			info: EntryInfo{TvdbID: routedTvdbID, TwinEpisodes: []int{9, 10}, TwinEntryEpisodes: 2, SeriesTitle: "Black Butler"},
			want: "Black Butler S00E09-E10 1080p BluRay FLAC [G]",
		},
		{
			name: "one file answering one AniDB episode over three TVDB specials", files: twinFiles(map[string]int64{"[G] Film (BD 1080p).mkv": 6 << 30}),
			info: EntryInfo{TvdbID: routedTvdbID, Kind: KindMovie, TwinEpisodes: []int{4, 5, 6}, TwinEntryEpisodes: 1, SeriesTitle: "Series"},
			want: "Series S00E04-E06 1080p BluRay [G]",
		},
		{
			name: "one film of a three-film entry", files: twinFiles(map[string]int64{"Mononoke The Movie The Phantom in the Rain (2024) (1080p).mkv": 6 << 30}),
			info: EntryInfo{TvdbID: routedTvdbID, Kind: KindMovie, TwinEpisodes: []int{4, 5, 6}, TwinEntryEpisodes: 3, SeriesTitle: "Mononoke"},
		},
		{
			name: "two placed episodes padded to the run by unrecognised videos",
			files: twinFiles(map[string]int64{
				"[G] Food Wars - S00E02 (BD 1080p).mkv":  1 << 30,
				"[G] Food Wars - S00E03 (BD 1080p).mkv":  1 << 30,
				"[G] Food Wars - The Fifth Plate.mkv":    1 << 30,
				"[G] Food Wars - The Second Plate.mkv":   1 << 30,
				"[G] Food Wars - Totsuki Autumn Fes.mkv": 1 << 30,
			}),
			info: EntryInfo{TvdbID: routedTvdbID, TwinEpisodes: []int{2, 3, 4, 5, 6}, TwinEntryEpisodes: 5, SeriesTitle: "Food Wars!"},
		},
		{
			// A run of one stands for a known entry of several episodes only
			// where the files number the whole entry: two of three may be
			// two parts of it.
			name: "two files of a special answering three AniDB episodes", files: twinFiles(numberedFiles("[G] Saiki Kusuo no Psi Nan - Kanketsu-hen - %02d (WEB 1080p).mkv", 1, 2, 1<<30)),
			info: EntryInfo{TvdbID: routedTvdbID, TwinEpisodes: []int{2}, TwinEntryEpisodes: 3, SeriesTitle: "The Disastrous Life of Saiki K."},
		},
		{
			name: "three files of a special answering three AniDB episodes", files: twinFiles(numberedFiles("[G] Saiki Kusuo no Psi Nan - Kanketsu-hen - %02d (WEB 1080p).mkv", 1, 3, 1<<30)),
			info: EntryInfo{TvdbID: routedTvdbID, TwinEpisodes: []int{2}, TwinEntryEpisodes: 3, SeriesTitle: "The Disastrous Life of Saiki K."},
			want: "The Disastrous Life of Saiki K. S00E02 1080p WEB-DL [G]",
		},
		{
			name:  "a batch naming two real seasons over a two-episode special",
			files: twinFiles(map[string]int64{"[G] Show - S01E12 (BD 1080p).mkv": 1 << 30, "[G] Show - S02E01 (BD 1080p).mkv": 1 << 30}),
			info:  EntryInfo{TvdbID: routedTvdbID, TwinEpisodes: []int{9, 10}, TwinEntryEpisodes: 2, SeriesTitle: "Show"},
		},
		{
			name:  "a special beside one real season over a two-episode special",
			files: twinFiles(map[string]int64{"[G] Show - S00E09 (BD 1080p).mkv": 1 << 30, "[G] Show - S01E01 (BD 1080p).mkv": 1 << 30}),
			info:  EntryInfo{TvdbID: routedTvdbID, TwinEpisodes: []int{9, 10}, TwinEntryEpisodes: 2, SeriesTitle: "Show"},
			want:  "Show S00E09-E10 1080p BluRay [G]",
		},
		{
			name:  "a film and its making-of under the run's folder",
			files: twinFiles(map[string]int64{"Film S01E07-E08/Movie (1080p).mkv": 1 << 30, "Film S01E07-E08/Making Of (1080p).mkv": 300 << 20}),
			info:  EntryInfo{TvdbID: routedTvdbID, Kind: KindMovie, TwinSeason: 1, TwinEpisodes: []int{7, 8}, TwinEntryEpisodes: 1, SeriesTitle: "Initial D"},
		},
		{
			name:  "a film and its making-of under the run's folder, the entry's count unknown",
			files: twinFiles(map[string]int64{"Film S01E07-E09/Movie (1080p).mkv": 1 << 30, "Film S01E07-E09/Making Of (1080p).mkv": 300 << 20}),
			info:  EntryInfo{TvdbID: routedTvdbID, Kind: KindMovie, TwinSeason: 1, TwinEpisodes: []int{7, 8, 9}, SeriesTitle: "Initial D"},
		},
		{
			name: "a film in one folder per episode, the entry's count unknown",
			files: twinFiles(map[string]int64{
				"Film S01E07 (BD 1080p)/Film (BD 1080p).mkv": 1 << 30,
				"Film S01E08 (BD 1080p)/Film (BD 1080p).mkv": 1 << 30,
				"Film S01E09 (BD 1080p)/Film (BD 1080p).mkv": 1 << 30,
			}),
			info: EntryInfo{TvdbID: routedTvdbID, Kind: KindMovie, TwinSeason: 1, TwinEpisodes: []int{7, 8, 9}, SeriesTitle: "Initial D"},
			want: "Initial D S01E07-E09 1080p BluRay [G]",
		},
		{
			// Two folders carrying one number may be one split special or two
			// numbered alike: no count tells them apart, so no twin.
			name: "one number on two folders",
			files: twinFiles(map[string]int64{
				"[G] Show S00E05 Part A (BD 1080p)/[G] Show Part A (BD 1080p).mkv": 1 << 30,
				"[G] Show S00E05 Part B (BD 1080p)/[G] Show Part B (BD 1080p).mkv": 1 << 30,
			}),
			info: EntryInfo{TvdbID: routedTvdbID, TwinEpisodes: []int{5, 6}, TwinEntryEpisodes: 1, SeriesTitle: "Show"},
		},
		{
			name: "one number on two discs, a run of one",
			files: twinFiles(map[string]int64{
				"Disc 1/[G] Show - 01 (BD 1080p).mkv": 1 << 30,
				"Disc 2/[G] Show - 01 (BD 1080p).mkv": 1 << 30,
			}),
			info: EntryInfo{TvdbID: routedTvdbID, TwinEpisodes: []int{5}, TwinEntryEpisodes: 2, SeriesTitle: "Show"},
		},
		{
			name: "a disc's number in each folder, a run of two",
			files: twinFiles(map[string]int64{
				"[G] Show Disc 1 - 01 (BD 1080p)/Episode One.mkv": 1 << 30,
				"[G] Show Disc 2 - 01 (BD 1080p)/Episode Two.mkv": 1 << 30,
			}),
			info: EntryInfo{TvdbID: routedTvdbID, TwinEpisodes: []int{5, 6}, TwinEntryEpisodes: 2, SeriesTitle: "Show"},
		},
		{
			name: "two overlapping spans",
			files: twinFiles(map[string]int64{
				"[G] Show S00E01-E03 (BD 1080p).mkv": 1 << 30,
				"[G] Show S00E02 (BD 1080p).mkv":     1 << 30,
			}),
			info: EntryInfo{TvdbID: routedTvdbID, TwinEpisodes: []int{1, 2}, TwinEntryEpisodes: 2, SeriesTitle: "Show"},
		},
		{
			name: "an owned number beside a file under its folder",
			files: twinFiles(map[string]int64{
				"[G] Show S00E01/[G] Show S00E01/video.mkv": 1 << 30,
				"[G] Show S00E01/v2.mkv":                    1 << 30,
			}),
			info: EntryInfo{TvdbID: routedTvdbID, TwinEpisodes: []int{9, 10}, TwinEntryEpisodes: 1, SeriesTitle: "Show"},
		},
		{
			name: "a two-episode special over four TVDB episodes", files: twinFiles(numberedFiles("[G] Show - %02d (BD 1080p).mkv", 1, 2, 1<<30)),
			info: EntryInfo{TvdbID: routedTvdbID, TwinEpisodes: []int{1, 2, 3, 4}, TwinEntryEpisodes: 2, SeriesTitle: "Show"},
			want: "Show S00E01-E04 1080p BluRay [G]",
		},
		{
			name: "two numbered parts beside an unnumbered film under the run's folder",
			files: twinFiles(map[string]int64{
				"Show S00E01-E04/Show - 01 (BD 1080p).mkv":  1 << 30,
				"Show S00E01-E04/Show - 02 (BD 1080p).mkv":  1 << 30,
				"Show S00E01-E04/Other Film (BD 1080p).mkv": 1 << 30,
			}),
			info: EntryInfo{TvdbID: routedTvdbID, TwinEpisodes: []int{1, 2, 3, 4}, TwinEntryEpisodes: 2, SeriesTitle: "Show"},
		},
		{
			name: "a gapped placement", files: twinFiles(numberedFiles("[G] Overlord Movie - %02d (BD 1080p).mkv", 1, 3, 4<<30)),
			info: EntryInfo{TvdbID: routedTvdbID, Kind: KindMovie, TwinEpisodes: []int{9, 12, 13}, TwinEntryEpisodes: 3, SeriesTitle: "Overlord"},
		},
		{name: "episode 999", files: lone, info: EntryInfo{TvdbID: routedTvdbID, Kind: KindMovie, TwinEpisodes: []int{999}, TwinEntryEpisodes: 1, SeriesTitle: "S"}, dualAudio: true, want: "S S00E999 1080p BluRay Dual Audio [G]"},
		{name: "episode 1000", files: lone, info: EntryInfo{TvdbID: routedTvdbID, Kind: KindMovie, TwinEpisodes: []int{1000}, TwinEntryEpisodes: 1, SeriesTitle: "S"}},
		{name: "the single-special fallback on one file", files: lone, info: fallback, dualAudio: true, want: "Code Geass S00E04 1080p BluRay Dual Audio [G]"},
		{name: "the single-special fallback for an OVA on one file", files: lone, info: ovaFallback},
		{name: "the single-special fallback on two files", files: twinFiles(numberedFiles("[G] Code Geass Akito - %02d (BD 1080p).mkv", 1, 2, 3<<30)), info: fallback},
		{name: "no episode", files: film, info: EntryInfo{TvdbID: routedTvdbID, Kind: KindMovie, SeriesTitle: "Code Geass"}},
		{name: "blank series title", files: film, info: EntryInfo{TvdbID: routedTvdbID, Kind: KindMovie, TwinEpisodes: []int{4}, TwinEntryEpisodes: 1, SeriesTitle: "  "}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			tor := &seadex.Torrent{ReleaseGroup: "G", Files: tc.files, DualAudio: tc.dualAudio}
			if got := twinTitle(tor, &tc.info); got != tc.want {
				t.Errorf("twinTitle(%s, %+v) = %q, want %q", tc.name, tc.info, got, tc.want)
			}
		})
	}
}

// TestTwinGUIDKeysToTheSameTracker pins the identity rule the twin rests on: the
// fragment GUID passes trackerKeyFromURL to the SAME key as the original for both
// tracker URL shapes (a Nyaa view URL, an AnimeBytes torrentid URL), so the search
// path still recognizes the twin as the curated release while Prowlarr and
// Sonarr, which key on the GUID string, keep the two items apart.
func TestTwinGUIDKeysToTheSameTracker(t *testing.T) {
	for _, guid := range []string{
		"https://nyaa.si/view/1234567",
		"https://animebytes.tv/torrents.php?id=1&torrentid=1167293",
	} {
		twin := twinGUID(guid)
		if twin == guid || twin == "" {
			t.Fatalf("twinGUID(%q) = %q, want a distinct non-empty GUID", guid, twin)
		}
		if got, want := trackerKeyFromURL(twin), trackerKeyFromURL(guid); got != want || want == "" {
			t.Errorf("trackerKeyFromURL(twin %q) = %q, want the original's %q", twin, got, want)
		}
	}
	if twinGUID("") != "" {
		t.Error(`twinGUID("") != "", want empty`)
	}
}

// TestTwinVote pins the unanimous fold on the twin title: agreement resolves
// it, and a disagreement or an abstaining holder vetoes it, through merge too.
func TestTwinVote(t *testing.T) {
	tests := []struct {
		name   string
		titles []string
		want   string
	}{
		{name: "none", titles: nil, want: ""},
		{name: "one", titles: []string{"Series S00E04 [G]"}, want: "Series S00E04 [G]"},
		{name: "agree", titles: []string{"Series S00E04 [G]", "Series S00E04 [G]"}, want: "Series S00E04 [G]"},
		{name: "one abstains", titles: []string{"", "Series S00E04 [G]"}, want: ""},
		{name: "disagree", titles: []string{"Series S00E02 [G]", "Series S00E03 [G]"}, want: ""},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			var v titleVote
			for _, title := range tc.titles {
				v.add(title)
			}
			if got := v.resolve(); got != tc.want {
				t.Errorf("titleVote over %q resolve() = %q, want %q", tc.titles, got, tc.want)
			}
		})
	}
	var a, b titleVote
	a.add("Series S00E02 [G]")
	b.add("Series S00E03 [G]")
	a.merge(b)
	if a.resolve() != "" {
		t.Errorf("merge of two different titles resolve() = %q, want a veto", a.resolve())
	}
	var c, d, abstain titleVote
	c.add("Series S00E02 [G]")
	d.merge(c)
	if d.resolve() != "Series S00E02 [G]" {
		t.Errorf("merge into an empty vote resolve() = %q, want the merged title", d.resolve())
	}
	abstain.add("")
	d.merge(abstain)
	if d.resolve() != "" {
		t.Errorf("merge of an abstention resolve() = %q, want a veto", d.resolve())
	}
}

// TestTwinTokenSpellsTheRunAsTheReportDoes pins one spelling for a run across
// the feed token and the report's Scope cell (align.EpisodeLabel).
func TestTwinTokenSpellsTheRunAsTheReportDoes(t *testing.T) {
	for _, season := range []int{0, 3, 12} {
		for _, run := range [][]int{{1}, {4}, {9, 10}, {4, 5, 6}, {21, 22, 23, 24, 25, 26, 27, 28, 29, 30, 31, 32}, {999}} {
			w := wanted{kind: wantEpisodes, season: season, first: run[0], last: run[len(run)-1]}
			if got, want := renderToken(w), align.EpisodeLabel(season, run); got != want {
				t.Errorf("renderToken(%+v) = %q, want align.EpisodeLabel(%d, %v) = %q", w, got, season, run, want)
			}
		}
	}
}

// TestAStoredTwinGUIDMustDerive: the twin's GUID is never a fact of its
// own. A snapshot whose stored twin GUID does not derive from the item's
// GUID, or that stores a twin GUID with no twin title, loads with no twin,
// and the feed serves the original alone; a derived pair loads unchanged.
func TestAStoredTwinGUIDMustDerive(t *testing.T) {
	path := filepath.Join(t.TempDir(), "feed.json")
	seedEmptyFeed(t, path)
	start := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	rebuildWith(t, newTestWriter(path, "", false), testReads, start, []seadex.Entry{{AniListID: 1, Torrents: []seadex.Torrent{twinTorrent()}}}, twinInfo, QuickPass)
	written, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read snapshot: %v", err)
	}
	it := journalItemForKey(t, decodedSnapshot(t, path).NyaaFeed, "nyaa:2133634")
	if it.SonarrTitle == "" || it.SonarrGUID != twinGUID(it.GUID) {
		t.Fatalf("decoded twin (%q, %q), want a twin with its derived GUID", it.SonarrTitle, it.SonarrGUID)
	}
	if got := len(served(t, path, requesterAny)); got != 2 {
		t.Fatalf("a derived pair serves %d items, want the original and its twin", got)
	}
	for name, edit := range map[string]func(item map[string]any){
		"another release's GUID": func(item map[string]any) { item["SonarrGUID"] = "https://nyaa.si/view/1#sonarr" },
		"no twin title":          func(item map[string]any) { delete(item, "SonarrTitle") },
	} {
		t.Run(name, func(t *testing.T) {
			if err := os.WriteFile(path, written, 0o600); err != nil {
				t.Fatalf("restore snapshot: %v", err)
			}
			editFeedItems(t, path, edit)
			loaded := journalItemForKey(t, decodedSnapshot(t, path).NyaaFeed, "nyaa:2133634")
			if loaded.SonarrTitle != "" || loaded.SonarrGUID != "" {
				t.Errorf("loaded twin (%q, %q), want none", loaded.SonarrTitle, loaded.SonarrGUID)
			}
			got := served(t, path, requesterAny)
			if len(got) != 1 || got[0].GUID != it.GUID {
				t.Errorf("serves %+v, want the original alone", got)
			}
		})
	}
}

// TestSonarrTwinIsTheHoldersOwn: a release's Sonarr item title is the one
// every holder names, on a special and on a film's regular season alike. A
// holder with no run, two runs, two payloads or a holder with no Sonarr route
// leaves none; what a Sonarr line reads in the title leaves nothing out.
func TestSonarrTwinIsTheHoldersOwn(t *testing.T) {
	film := filesTorrent("Minami-ke Special (1080p) [G].mkv")
	revised := filesTorrent("Minami-ke Special S00E01v2 (1080p) [G].mkv")
	infos := func(season int, series string, first, second int) EntryInfoFunc {
		return func(id int) EntryInfo {
			run := map[int]int{1: first, 2: second}[id]
			return EntryInfo{
				Title: "Minami-ke Special", Kind: KindMovie, TvdbID: routedTvdbID, SeriesTitle: series,
				TwinEpisodes: []int{run}, TwinSeason: season, Season: season, SeasonKnown: true,
			}
		}
	}
	unrouted := func(id int) EntryInfo {
		info := infos(0, "Minami-ke", 2, 2)(id)
		if id == 2 {
			info.TvdbID = 0
		}
		return info
	}
	for name, tc := range map[string]struct {
		info      EntryInfoFunc
		want      string
		second    seadex.Torrent
		ambiguous bool
	}{
		"a special":                              {info: infos(0, "Minami-ke", 2, 2), second: film, want: "Minami-ke S00E02 1080p [G]"},
		"a special of another revision":          {info: infos(0, "Minami-ke", 2, 2), second: revised, want: "Minami-ke S00E02 1080p [G]"},
		"a special whose series reads as PROPER": {info: infos(0, "The Proper Show", 2, 2), second: film, want: "The Proper Show S00E02 1080p [G]"},
		"a special with a holder on no run":      {info: infos(0, "Minami-ke", 2, 0), second: film},
		"a special on two runs":                  {info: infos(0, "Minami-ke", 2, 3), second: film},
		"a special of two payloads":              {info: infos(0, "Minami-ke", 2, 2), second: film, ambiguous: true},
		"a special with an unrouted holder":      {info: unrouted, second: film},
		"a regular season":                       {info: infos(1, "Minami-ke", 2, 2), second: film, want: "Minami-ke S01E02 1080p [G]"},
		"a regular season read as PROPER":        {info: infos(1, "The Proper Show", 2, 2), second: film, want: "The Proper Show S01E02 1080p [G]"},
		"a regular season, a holder on no run":   {info: infos(1, "Minami-ke", 2, 0), second: film},
		"a regular season on two runs":           {info: infos(1, "Minami-ke", 2, 3), second: film},
	} {
		t.Run(name, func(t *testing.T) {
			entries := s0Entries(film, tc.second)
			holders := []curatedRef{{entry: &entries[0], torrent: &entries[0].Torrents[0]}, {entry: &entries[1], torrent: &entries[1].Torrents[0]}}
			if got := sonarrTwin(decideSeasonZero(holders, tc.ambiguous, tc.info), holders, tc.info); got != tc.want {
				t.Errorf("twin = %q, want %q", got, tc.want)
			}
		})
	}
}

// TestATwinOverTheFieldCapIsLeftOffAndTheRowStays: where the twin's title or
// its GUID (twinGUID, longer than the row's own) is over the persisted cap,
// the release is served without it, to a new row and a carried one alike.
func TestATwinOverTheFieldCapIsLeftOffAndTheRowStays(t *testing.T) {
	const page, key = "https://nyaa.si/view/2133634?", "nyaa:2133634"
	room := maxPersistedFieldBytes - len("#"+twinFragment)
	sized := func(n int) string { return page + strings.Repeat("a", n-len(page)) }
	token := " S00E04 1080p [G]"
	for name, tc := range map[string]struct {
		guid   string
		series string
		twin   bool
	}{
		"both fit":             {guid: sized(room), series: "Code Geass", twin: true},
		"a GUID over the cap":  {guid: sized(room + 1), series: "Code Geass"},
		"a title at the cap":   {guid: sized(100), series: strings.Repeat("s", maxPersistedFieldBytes-len(token)), twin: true},
		"a title over the cap": {guid: sized(100), series: strings.Repeat("s", maxPersistedFieldBytes-len(token)+1)},
	} {
		t.Run(name, func(t *testing.T) {
			tor := twinTorrent()
			tor.URL = tc.guid
			info := func(id int) EntryInfo {
				in := twinInfo(id)
				in.Title, in.SeriesTitle = "Code Geass OVA", tc.series
				return in
			}
			path := filepath.Join(t.TempDir(), "feed.json")
			seedEmptyFeed(t, path)
			w := newTestWriter(path, "", false)
			start := time.Now().UTC().Add(-2 * time.Hour).Truncate(time.Second)
			for i, row := range []string{"new", "carried"} {
				rebuildWith(t, w, testReads, start.Add(time.Duration(i)*time.Hour), []seadex.Entry{{AniListID: 1, Torrents: []seadex.Torrent{tor}}}, info, QuickPass)
				it := journalItemForKey(t, decodedSnapshot(t, path).NyaaFeed, key)
				wantTitle, wantGUID := "", ""
				if tc.twin {
					wantTitle, wantGUID = tc.series+token, tc.guid+"#sonarr"
				}
				if it.GUID != tc.guid || it.SonarrTitle != wantTitle || it.SonarrGUID != wantGUID {
					t.Errorf("the %s row: GUID of %d bytes, twin (%d bytes, %d bytes), want %d and (%d, %d)",
						row, len(it.GUID), len(it.SonarrTitle), len(it.SonarrGUID), len(tc.guid), len(wantTitle), len(wantGUID))
				}
				if got := served(t, path, requesterTV); len(got) != 1 || (got[0].GUID == tc.guid+"#sonarr") != tc.twin {
					t.Errorf("the %s row: Sonarr is served %d items, want one, the twin %v", row, len(got), tc.twin)
				}
			}
		})
	}
}
