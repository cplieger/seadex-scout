package indexer

import (
	"strings"
	"testing"

	"github.com/cplieger/seadex-scout/internal/seadex"
)

// offeredSpecial is an entry under resolved season 0 whose map puts its
// entryEpisodes episodes on the TVDB specials run, with no show title when
// titled is false.
func offeredSpecial(titled bool, entryEpisodes int, run ...int) EntryInfo {
	info := EntryInfo{
		SeriesTitle: "Show", Kind: KindSeries, TvdbID: routedTvdbID, SeasonKnown: true,
		TwinEpisodes: run, TwinEntryEpisodes: entryEpisodes,
	}
	if titled {
		info.Title = "Show"
	}
	return info
}

func filesTorrent(names ...string) seadex.Torrent {
	t := seadex.Torrent{ReleaseGroup: "G"}
	for _, n := range names {
		t.Files = append(t.Files, seadex.File{Name: n, Length: 1 << 30})
	}
	return t
}

// specialHolders is one curated ref per entry info, all holding t, keyed "k",
// with the info func that answers them by AniList id (1, 2, ...).
func specialHolders(t seadex.Torrent, infos ...EntryInfo) (map[string][]curatedRef, EntryInfoFunc) {
	refs := make([]curatedRef, len(infos))
	for i := range infos {
		e := &seadex.Entry{AniListID: i + 1, Torrents: []seadex.Torrent{t}}
		refs[i] = curatedRef{entry: e, torrent: &e.Torrents[0]}
	}
	return map[string][]curatedRef{"k": refs}, func(alID int) EntryInfo { return infos[alID-1] }
}

// TestSpecialPlacementWritesOnlyTheMappedRun: under a resolved season 0 the
// one placement a title gets is the mapped special run the whole torrent is,
// the twin's run, never the files' own numbers, which count the entry's
// episodes: "OVA - 01" of an entry the map puts on S00E05 is S00E05. With no
// run proved there is no token.
func TestSpecialPlacementWritesOnlyTheMappedRun(t *testing.T) {
	tests := map[string]struct {
		info  EntryInfo
		want  string
		files []string
	}{
		"an absolute number on a run from 5":      {files: []string{"Show OVA - 01 (1080p) [G].mkv"}, info: offeredSpecial(true, 1, 5), want: "S00E05"},
		"a cour-local SxxExx on a run from 5":     {files: []string{"Show OVA - S01E01 (1080p) [G].mkv"}, info: offeredSpecial(true, 1, 5), want: "S00E05"},
		"an S00 token of the file's own":          {files: []string{"Show - S00E01 (1080p) [G].mkv"}, info: offeredSpecial(true, 1, 5), want: "S00E05"},
		"a pack on its two-episode run":           {files: []string{"Show OVA - 01 [G].mkv", "Show OVA - 02 [G].mkv"}, info: offeredSpecial(true, 2, 7, 8), want: "S00E07-E08"},
		"a marker-less film on a one-episode run": {files: []string{"Show Movie (1080p) [G].mkv"}, info: offeredSpecial(true, 1, 3), want: "S00E03"},
		"no run":                                {files: []string{"Show OVA - 01 [G].mkv"}, info: offeredSpecial(true, 1)},
		"one file of a two-episode run":         {files: []string{"Show OVA - 02 [G].mkv"}, info: offeredSpecial(true, 2, 5, 6)},
		"a pack holding more than the entry":    {files: []string{"Show - 01 [G].mkv", "Show - 02 [G].mkv"}, info: offeredSpecial(true, 1, 8)},
		"a run that is not consecutive":         {files: []string{"Show OVA - 01 [G].mkv", "Show OVA - 02 [G].mkv"}, info: offeredSpecial(true, 2, 5, 9)},
		"an entry count the map does not state": {files: []string{"Show OVA - 01 [G].mkv"}, info: offeredSpecial(true, 0, 5)},
	}
	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			tor := filesTorrent(tc.files...)
			if got := tokenFor(&tor, &tc.info); got != tc.want {
				t.Errorf("token = %q, want %q", got, tc.want)
			}
			twin := ""
			if first, last, ok := twinRun(&tor, &tc.info); ok {
				twin = renderToken(wanted{kind: wantEpisodes, first: first, last: last})
			}
			if twin != tc.want {
				t.Errorf("twin run token = %q, want the title's %q", twin, tc.want)
			}
		})
	}
}

// TestDerivedSpecialTitleWritesTheMappedRun: under a resolved season 0 an
// entry with no show title is served under its file's name, whose last token
// becomes the mapped run, single or pack, absolute or SxxExx, keeping the
// payload's revision; with no run, or where the holders' decision lets it place
// nothing, an SxxExx number stays as the file's own and an absolute one is
// taken out.
func TestDerivedSpecialTitleWritesTheMappedRun(t *testing.T) {
	tests := map[string]struct {
		info     EntryInfo
		want     string
		files    []string
		disputed bool
	}{
		"an absolute single":           {files: []string{"[G] Show OVA - 01 (1080p).mkv"}, info: offeredSpecial(false, 1, 5), want: "[G] Show OVA S00E05 (1080p)"},
		"an absolute single, revised":  {files: []string{"[G] Show OVA - 01v2 (1080p).mkv"}, info: offeredSpecial(false, 1, 5), want: "[G] Show OVA S00E05 [v2] (1080p)"},
		"an SxxExx single":             {files: []string{"Show OVA - S01E01 (1080p) [G].mkv"}, info: offeredSpecial(false, 1, 5), want: "Show OVA - S00E05 (1080p) [G]"},
		"an absolute pack":             {files: []string{"[G] Show OVA - 01 (1080p).mkv", "[G] Show OVA - 02 (1080p).mkv"}, info: offeredSpecial(false, 2, 7, 8), want: "[G] Show OVA S00E07-E08 (1080p)"},
		"a single with no run":         {files: []string{"[G] Show OVA - 01 (1080p).mkv"}, info: offeredSpecial(false, 1), want: "[G] Show OVA (1080p)"},
		"an SxxExx single with no run": {files: []string{"Show OVA - S01E01 (1080p) [G].mkv"}, info: offeredSpecial(false, 1), want: "Show OVA (1080p) [G]"},
		"a pack with no run":           {files: []string{"[G] Show OVA - 01 (1080p).mkv", "[G] Show OVA - 02 (1080p).mkv"}, info: offeredSpecial(false, 2), want: "[G] Show OVA (1080p)"},
		"a run the holders dispute":    {files: []string{"[G] Show OVA - 01 (1080p).mkv"}, info: offeredSpecial(false, 1, 5), disputed: true, want: "[G] Show OVA (1080p)"},
	}
	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			tor := filesTorrent(tc.files...)
			if got := derivedTitle(&tor, &tc.info, !tc.disputed); got != tc.want {
				t.Errorf("derivedTitle = %q, want %q", got, tc.want)
			}
		})
	}
}

// TestSpecialRSSTitleNeedsTheHoldersAgreement: a release a special holds is
// placed only when every holder agrees on its run (s0Decision); one two
// specials hold on different runs, or a special and a season hold, gets on
// every holder's title the SxxExx its file states, else the show alone, never
// one holder's placement.
func TestSpecialRSSTitleNeedsTheHoldersAgreement(t *testing.T) {
	tor := filesTorrent("Show OVA - 01 (1080p) [G].mkv")
	five, six := offeredSpecial(true, 1, 5), offeredSpecial(true, 1, 6)
	season1 := EntryInfo{Title: "Show", Kind: KindSeries, TvdbID: routedTvdbID, Season: 1, SeasonKnown: true}
	tests := map[string]struct {
		tor     seadex.Torrent
		want    string
		holders []EntryInfo
		agreed  bool
	}{
		"one holder":                 {holders: []EntryInfo{five}, agreed: true, want: "Show S00E05 1080p [G]"},
		"two holders on one run":     {holders: []EntryInfo{five, five}, agreed: true, want: "Show S00E05 1080p [G]"},
		"two holders on two runs":    {holders: []EntryInfo{five, six}, want: "Show 1080p [G]"},
		"a holder with no run":       {holders: []EntryInfo{five, offeredSpecial(true, 1)}, want: "Show 1080p [G]"},
		"a holder on a season":       {holders: []EntryInfo{five, season1}, want: "Show 1080p [G]"},
		"a holder on a season first": {holders: []EntryInfo{season1, five}, want: "Show 1080p [G]"},
		"disputed, over a file that states an episode": {
			tor: filesTorrent("Show - S00E05 (1080p) [G].mkv"), holders: []EntryInfo{{Title: "Show", Kind: KindSeries, TvdbID: routedTvdbID}, five}, want: "Show S00E05 1080p [G]",
		},
	}
	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			if tc.tor.Files == nil {
				tc.tor = tor
			}
			cur, info := specialHolders(tc.tor, tc.holders...)
			d := decideSeasonZero(cur["k"], false, info)
			if !d.specials || d.agreed != tc.agreed {
				t.Fatalf("decideSeasonZero = (specials %v, agreed %v), want (true, %v)", d.specials, d.agreed, tc.agreed)
			}
			for i := range tc.holders {
				if got := synthesizeTitle(&tc.tor, &tc.holders[i], d.mayPlace()); got != tc.want {
					t.Errorf("holder %d: RSS title = %q, want %q", i+1, got, tc.want)
				}
			}
		})
	}
}

// twoPayloads is t held by two specials under two info hashes, keyed "k".
func twoPayloads(t seadex.Torrent) map[string][]curatedRef {
	a, b := t, t
	a.InfoHash, b.InfoHash = strings.Repeat("a", 40), strings.Repeat("b", 40)
	return map[string][]curatedRef{"k": {
		{entry: &seadex.Entry{AniListID: 1, Torrents: []seadex.Torrent{a}}, torrent: &a},
		{entry: &seadex.Entry{AniListID: 2, Torrents: []seadex.Torrent{b}}, torrent: &b},
	}}
}
