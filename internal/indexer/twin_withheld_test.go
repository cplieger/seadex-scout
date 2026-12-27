package indexer

import (
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/cplieger/bolttable"
	"github.com/cplieger/seadex-scout/internal/library"
	"github.com/cplieger/seadex-scout/internal/seadex"
)

// TestOfferTwinNamesTheGate: each case fails one gate of the twin rule and expects that gate's code.
func TestOfferTwinNamesTheGate(t *testing.T) {
	film := twinFiles(map[string]int64{"[G] Lelouch of the Resurrection (BD 1080p).mkv": 8 << 30})
	hyoukaPack := numberedFiles("[MTBB] Hyouka - %02d (BD 1080p).mkv", 1, 22, 1<<30)
	geass := EntryInfo{Kind: KindMovie, TwinEpisodes: []int{4}, TwinEntryEpisodes: 1, SeriesTitle: "Code Geass"}
	with := func(edit func(*EntryInfo)) EntryInfo {
		info := geass
		edit(&info)
		return info
	}
	tests := []struct {
		name  string
		files []seadex.File
		info  EntryInfo
		want  Withheld
	}{
		{name: "offered", files: film, info: geass},
		{name: "a series entry wants no twin", files: film, info: EntryInfo{Kind: KindSeries}},
		{name: "no mapping", files: film, info: EntryInfo{Kind: KindMovie, Withheld: WithheldNoMapping}, want: WithheldNoMapping},
		{name: "series not in sonarr", files: film, info: EntryInfo{Kind: KindMovie, Withheld: WithheldSeriesNotInSonarr}, want: WithheldSeriesNotInSonarr},
		{name: "no stated run", files: film, info: EntryInfo{Kind: KindMovie, Withheld: WithheldNoStatedRun}, want: WithheldNoStatedRun},
		{name: "run not consecutive", files: film, info: with(func(i *EntryInfo) { i.TwinEpisodes = []int{4, 6} }), want: WithheldRunNotConsecutive},
		{name: "run below one", files: film, info: with(func(i *EntryInfo) { i.TwinEpisodes = []int{0} }), want: WithheldRunOutOfRange},
		{name: "run above the parser's range", files: film, info: with(func(i *EntryInfo) { i.TwinEpisodes = []int{maxTwinEpisode + 1} }), want: WithheldRunOutOfRange},
		{
			name: "a season pack holding the OVA", files: twinFiles(hyoukaPack),
			info: EntryInfo{TwinEpisodes: []int{1}, TwinEntryEpisodes: 1, SeriesTitle: "Hyouka"}, want: WithheldNotEntryAlone,
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			tor := seadex.Torrent{ReleaseGroup: "G", Files: tc.files}
			title, _, _, why := offerTwin(&tor, &tc.info)
			if why != tc.want {
				t.Errorf("code = %q, want %q", why, tc.want)
			}
			if (title != "") != (tc.want == "" && tc.info.SeriesTitle != "") {
				t.Errorf("title = %q with code %q", title, why)
			}
		})
	}
}

func TestTwinVoteWithheldWhenContested(t *testing.T) {
	for _, tc := range []struct {
		name   string
		titles []string
		want   Withheld
	}{
		{name: "one holder", titles: []string{"Code Geass S00E04"}},
		{name: "two holders agree", titles: []string{"Code Geass S00E04", "Code Geass S00E04"}},
		{name: "two titles", titles: []string{"Code Geass S00E04", "Code Geass S00E05"}, want: WithheldContestedTitle},
		{name: "a holder with no title", titles: []string{"Code Geass S00E04", ""}, want: WithheldContestedTitle},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var v twinVote
			for _, title := range tc.titles {
				v.add(title)
			}
			if got := v.why(); got != tc.want {
				t.Errorf("why = %q, want %q", got, tc.want)
			}
		})
	}
}

// offeringFixture is one pass's catalogue with a release per Withheld code the
// publication decides, and the entry facts the producer would hand it.
func offeringFixture() (entries []seadex.Entry, info FeedInfo) {
	film := func(alID int, url string) seadex.Entry {
		return seadex.Entry{AniListID: alID, Torrents: []seadex.Torrent{{
			Tracker: "Nyaa", URL: url, IsBest: true, ReleaseGroup: "G",
			Files: []seadex.File{{Name: "[G] Lelouch of the Resurrection (BD 1080p).mkv", Length: 8 << 30}},
		}}}
	}
	broken := curatedNyaa(1, "https://nyaa.si/view/1", "")
	broken.Torrents[0].Tags = []string{"Broken"}
	ab := seadex.Entry{AniListID: 2, Torrents: []seadex.Torrent{{
		Tracker: "AB", URL: "/torrents.php?id=1&torrentid=2", IsBest: true, ReleaseGroup: "G",
		Files: []seadex.File{{Name: "Show - 01 (1080p) [G].mkv", Length: 1 << 30}},
	}}}
	shared := film(7, "https://nyaa.si/view/7")
	other := film(8, "https://nyaa.si/view/7")
	entries = []seadex.Entry{
		broken, ab, curatedNyaa(3, "https://nyaa.si/view/3", ""),
		film(4, "https://nyaa.si/view/4"), film(5, "https://nyaa.si/view/5"), film(6, "https://nyaa.si/view/6"),
		shared, other,
	}
	geass := EntryInfo{Kind: KindMovie, TwinEpisodes: []int{4}, TwinEntryEpisodes: 1, SeriesTitle: "Code Geass"}
	facts := map[int]EntryInfo{
		3: {Kind: KindSeries},
		4: {Kind: KindMovie, Withheld: WithheldNoStatedRun},
		5: {Kind: KindMovie, TwinEpisodes: []int{4, 6}, TwinEntryEpisodes: 1, SeriesTitle: "Code Geass"},
		6: geass,
		7: geass,
		8: {Kind: KindMovie},
	}
	info = FeedInfo{Entry: func(alID int) EntryInfo { return facts[alID] }}
	return entries, info
}

func offeringWriter(fs *feedStore, now time.Time) excludingWriter {
	w := NewFeedWriter(&FeedWriterConfig{
		Store:  fs.st,
		Tables: fs.tables,
		Feed:   fs.feed,
		Live:   live(UpstreamConfig{NyaaTorznabURL: "http://prowlarr/1/api", ABTorznabURL: "http://prowlarr/2/api"}),
	}, nil, nil)
	w.now = func() time.Time { return now }
	return excludingWriter{w}
}

// TestPublicationOffers: the publish stores every release the pass evaluated
// as withheld from an arr by the gate that kept it out of the feed, or kept
// only its Sonarr item, and otherwise as offered with the title and category
// it is served as, on a journaling pass and on the first-boot baseline alike
// (search serves a baselined release).
func TestPublicationOffers(t *testing.T) {
	now := time.Date(2026, 11, 1, 12, 0, 0, 0, time.UTC)
	for _, pass := range []struct {
		name     string
		baseline bool
	}{{name: "journaling pass"}, {name: "baseline pass", baseline: true}} {
		t.Run(pass.name, func(t *testing.T) {
			entries, info := offeringFixture()
			fs := newFeedStore(t)
			if !pass.baseline {
				fs.seedLedger(t, "nyaa:seed")
			}
			fs.publish(t, offeringWriter(fs, now), entries, info, nil)
			for _, tc := range []struct {
				name           string
				sonarr, radarr Withheld
				title          string
				category       int
				sonarrCategory int
				alID           int
			}{
				{name: "filtered", alID: 1, sonarr: WithheldFiltered, radarr: WithheldFiltered},
				{name: "unobtainable", alID: 2, sonarr: WithheldUnobtainable, radarr: WithheldUnobtainable},
				{name: "a series release is offered", alID: 3, category: catAnime, sonarrCategory: catAnime},
				{name: "the producer states no run", alID: 4, sonarr: WithheldNoStatedRun, category: catMovies},
				{name: "the twin rule refuses the run", alID: 5, sonarr: WithheldRunNotConsecutive, category: catMovies},
				{name: "a film offered with its twin", alID: 6, title: "Code Geass S00E04", category: catMovies, sonarrCategory: catAnime},
				{name: "another holder names no title", alID: 7, sonarr: WithheldContestedTitle, category: catMovies},
			} {
				t.Run(tc.name, func(t *testing.T) {
					key := ItemKey(&entries[tc.alID-1].Torrents[0])
					for _, arr := range []struct {
						want   Withheld
						name   string
						sonarr bool
					}{{name: library.ArrSonarr, sonarr: true, want: tc.sonarr}, {name: library.ArrRadarr, want: tc.radarr}} {
						got, found := fs.offering(t, key, arr.name)
						if !found {
							t.Fatalf("%s: no offering of %s stored", arr.name, key)
						}
						if got.Withheld != arr.want {
							t.Errorf("%s: offering withheld %q, want %q", arr.name, got.Withheld, arr.want)
						}
						if arr.want != "" {
							if got.Title != "" || got.Category != 0 {
								t.Errorf("%s: a withheld release offers %+v, want no title or category", arr.name, got)
							}
							continue
						}
						if got.Title == "" {
							t.Errorf("%s: an offered release has no title", arr.name)
						}
						if arr.sonarr && tc.title != "" && !strings.HasPrefix(got.Title, tc.title) {
							t.Errorf("sonarr: offering title %q, want the twin %q", got.Title, tc.title)
						}
						if !arr.sonarr && got.Category != tc.category {
							t.Errorf("radarr: offering category %d, want %d", got.Category, tc.category)
						}
						if arr.sonarr && got.Category != tc.sonarrCategory {
							t.Errorf("sonarr: offering category %d, want %d", got.Category, tc.sonarrCategory)
						}
					}
				})
			}
		})
	}
}

// TestOfferingFollowsTheReRenderedRow: a curator edit that fails the twin
// gate makes the next pass re-render the item, store the gate's code on the
// row and offer that to Sonarr.
func TestOfferingFollowsTheReRenderedRow(t *testing.T) {
	now := time.Date(2026, 11, 1, 12, 0, 0, 0, time.UTC)
	entries, info := offeringFixture()
	fs := newFeedStore(t)
	fs.seedLedger(t, "nyaa:seed")
	w := offeringWriter(fs, now)
	tor := &entries[5].Torrents[0]
	fs.publish(t, w, entries, info, nil)
	if before, _ := fs.offering(t, ItemKey(tor), library.ArrSonarr); before.Withheld != "" || !strings.HasPrefix(before.Title, "Code Geass S00E04") {
		t.Fatalf("the catalogue pass offers Sonarr %+v, want the twin", before)
	}
	edited := slices.Clone(entries)
	edited[5].Torrents = []seadex.Torrent{*tor}
	edited[5].Torrents[0].Files = []seadex.File{
		{Name: "[G] Code Geass - 01 (BD 1080p).mkv", Length: 1 << 30}, {Name: "[G] Code Geass - 02 (BD 1080p).mkv", Length: 1 << 30},
	}
	fs.publish(t, w, edited, info, nil)
	err := fs.st.View(t.Context(), func(r *bolttable.ReadTx) error {
		row, found, err := fs.tables.items.Get(r, []byte(ItemKey(tor)))
		if err == nil && (!found || row.SonarrWithheld != WithheldNotEntryAlone) {
			t.Errorf("feed.items row %+v found %v, want it re-rendered withheld %q", row, found, WithheldNotEntryAlone)
		}
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	if got, _ := fs.offering(t, ItemKey(tor), library.ArrSonarr); got != (ReleaseOffer{Withheld: WithheldNotEntryAlone}) {
		t.Errorf("offering = %+v, want withheld %q", got, WithheldNotEntryAlone)
	}
}
