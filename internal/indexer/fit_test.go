package indexer

import (
	"maps"
	"slices"
	"testing"

	"github.com/cplieger/seadex-scout/internal/seadex"
)

// curEvidence is a pass's evidence that holds cur's listings under their
// keys, each key's listings one release identity with the hashes they carry.
func curEvidence(cur map[string][]curatedRef) *passEvidence {
	ev := &passEvidence{cur: cur, ids: newIdentities(), groups: map[string][]curatedRef{}, hashes: map[string][]string{}, s0: map[string]*s0Decision{}}
	keys := slices.Sorted(maps.Keys(cur))
	for _, k := range keys {
		for _, ref := range cur[k] {
			ev.ids.add(k, validInfoHash(ref.torrent.InfoHash))
		}
	}
	for _, k := range keys {
		root := ev.ids.of(k, "")
		ev.groups[root] = append(ev.groups[root], cur[k]...)
	}
	return ev
}

// refsEvidence is curEvidence over refs alone, all under key.
func refsEvidence(key string, refs []curatedRef) *passEvidence {
	return curEvidence(map[string][]curatedRef{key: refs})
}

// tokenFor is the token a series title for t carries: renderToken of
// wantedPlacement, or "" when it pins none.
func tokenFor(t *seadex.Torrent, meta *EntryInfo) string {
	w, ok := wantedPlacement(t, meta)
	if !ok {
		return ""
	}
	return renderToken(w)
}

// TestRenderToken: the one token writer's forms, and no token for a
// placement Sonarr's rules do not read back as written.
func TestRenderToken(t *testing.T) {
	tests := []struct {
		name string
		want string
		w    wanted
	}{
		{"a season", "S01", wanted{kind: wantSeason, season: 1}},
		{"the specials", "S00", wanted{kind: wantSeason}},
		{"a year season", "S2024", wanted{kind: wantSeason, season: 2024}},
		{"one episode", "S01E05", wanted{kind: wantEpisodes, season: 1, first: 5, last: 5}},
		{"an episode range", "S01E05-E06", wanted{kind: wantEpisodes, season: 1, first: 5, last: 6}},
		{"a specials episode", "S00E07", wanted{kind: wantEpisodes, first: 7, last: 7}},
		{"an absolute number", "- 05", wanted{kind: wantAbsolute, first: 5, last: 5}},
		{"a three-digit absolute number", "- 123", wanted{kind: wantAbsolute, first: 123, last: 123}},
		{"an absolute number from 1000", "", wanted{kind: wantAbsolute, first: 1000, last: 1000}},
		{"an absolute range", "", wanted{kind: wantAbsolute, first: 5, last: 6}},
		{"a backwards range", "", wanted{kind: wantEpisodes, season: 1, first: 6, last: 5}},
		{"episode 0", "", wanted{kind: wantEpisodes, season: 1}},
		{"a negative season", "", wanted{kind: wantSeason, season: -1}},
		{"no kind", "", wanted{season: 1, first: 5, last: 5}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := renderToken(tt.w); got != tt.want {
				t.Errorf("renderToken(%+v) = %q, want %q", tt.w, got, tt.want)
			}
		})
	}
}

// TestWantedPlacement: the placement comes from the census's numbers and the
// entry's resolved season, a year season included, never from a token read
// back.
func TestWantedPlacement(t *testing.T) {
	single := func(name string) *seadex.Torrent { return &seadex.Torrent{Files: []seadex.File{{Name: name}}} }
	pack := &seadex.Torrent{Files: []seadex.File{{Name: "Show - S01E01 [G].mkv"}, {Name: "Show - S01E02 [G].mkv"}}}
	routed := EntryInfo{TvdbID: routedTvdbID}
	tests := []struct {
		t    *seadex.Torrent
		meta EntryInfo
		name string
		want wanted
		ok   bool
	}{
		{
			name: "a pack under a resolved year season", t: pack, meta: EntryInfo{TvdbID: routedTvdbID, Season: 2024, SeasonKnown: true},
			want: wanted{kind: wantSeason, season: 2024}, ok: true,
		},
		{
			name: "an episode under a resolved year season", t: single("Show - S01E05 [G].mkv"), meta: EntryInfo{TvdbID: routedTvdbID, Season: 2024, SeasonKnown: true},
			want: wanted{kind: wantEpisodes, season: 2024, first: 5, last: 5}, ok: true,
		},
		{name: "a pack by its files' season", t: pack, meta: routed, want: wanted{kind: wantSeason, season: 1}, ok: true},
		{
			name: "an episode's version suffix", t: single("Show - S01E05v2 [G].mkv"), meta: routed,
			want: wanted{kind: wantEpisodes, season: 1, first: 5, last: 5}, ok: true,
		},
		{
			name: "an E-less range", t: single("Show - S01E05-06 [G].mkv"), meta: routed,
			want: wanted{kind: wantEpisodes, season: 1, first: 5, last: 6}, ok: true,
		},
		{name: "an absolute number", t: single("Show - 05 [G].mkv"), meta: routed, want: wanted{kind: wantAbsolute, first: 5, last: 5}, ok: true},
		{name: "an absolute number under resolved season 0 with no mapped run", t: single("Show - 05 [G].mkv"), meta: EntryInfo{TvdbID: routedTvdbID, SeasonKnown: true}},
		{
			name: "an absolute number under resolved season 0 takes the mapped run", t: single("Show - 05 [G].mkv"),
			meta: EntryInfo{TvdbID: routedTvdbID, SeasonKnown: true, TwinEpisodes: []int{9}, TwinEntryEpisodes: 1},
			want: wanted{kind: wantEpisodes, first: 9, last: 9}, ok: true,
		},
		{name: "an absolute number from 1000", t: single("Show - 1234 [G].mkv"), meta: routed},
		{name: "episode 0", t: single("Show - S01E00 [G].mkv"), meta: routed},
		{name: "a backwards range", t: single("Show - S01E06-05 [G].mkv"), meta: routed},
		{name: "no episode token", t: single("Show Movie [G].mkv"), meta: routed},
		{name: "no files", t: &seadex.Torrent{}, meta: routed},
		{name: "an episode directory over two folders", t: &seadex.Torrent{Files: []seadex.File{
			{Name: "Show S01E05/A/video.mkv"}, {Name: "Show S01E05/B/video.mkv"},
		}}, meta: routed},
		{name: "a split episode's folder under a resolved season", t: &seadex.Torrent{Files: []seadex.File{
			{Name: "Show - S01E05 (1080p) [G]/Part A.mkv"}, {Name: "Show - S01E05 (1080p) [G]/Part B.mkv"},
		}}, meta: EntryInfo{TvdbID: routedTvdbID, Season: 1, SeasonKnown: true}},
		{name: "one base name in numbered folders under a batch folder", t: &seadex.Torrent{Files: []seadex.File{
			{Name: "Show S01E01-E12/Show - 01 (1080p)/video.mkv"}, {Name: "Show S01E01-E12/Show - 02 (1080p)/video.mkv"},
		}}, meta: EntryInfo{TvdbID: routedTvdbID, Season: 1, SeasonKnown: true}, want: wanted{kind: wantSeason, season: 1}, ok: true},
		{name: "restarted numbering on two discs", t: &seadex.Torrent{Files: []seadex.File{
			{Name: "Disc 1/Show - 01 (1080p)/Episode One.mkv"}, {Name: "Disc 2/Show - 01 (1080p)/Episode Two.mkv"},
		}}, meta: EntryInfo{TvdbID: routedTvdbID, Season: 1, SeasonKnown: true}},
		{name: "one base name on two discs under a batch folder", t: &seadex.Torrent{Files: []seadex.File{
			{Name: "Show S01E01-E12/Disc 1/video.mkv"}, {Name: "Show S01E01-E12/Disc 2/video.mkv"},
		}}, meta: EntryInfo{TvdbID: routedTvdbID, Season: 1, SeasonKnown: true}},
		{name: "restarted numbering in base names", t: &seadex.Torrent{Files: []seadex.File{
			{Name: "Disc 1/Show - 01 (1080p).mkv"}, {Name: "Disc 2/Show - 01 (1080p).mkv"},
		}}, meta: EntryInfo{TvdbID: routedTvdbID, Season: 1, SeasonKnown: true}},
		{name: "restarted numbering with the disc in each folder", t: &seadex.Torrent{Files: []seadex.File{
			{Name: "Show Disc 1 - 01 (1080p)/Episode One.mkv"}, {Name: "Show Disc 2 - 01 (1080p)/Episode Two.mkv"},
		}}, meta: EntryInfo{TvdbID: routedTvdbID, Season: 1, SeasonKnown: true}},
		{name: "a lone cour-local number", t: single("Show S02E01-E12/Show - 01 (1080p).mkv"), meta: EntryInfo{
			TvdbID: routedTvdbID, Seasons: []SeasonRange{{Season: 1, First: 1, Last: 12}, {Season: 2, First: 13, Last: 24}},
		}},
		{name: "one number repeated by an extra", t: &seadex.Torrent{Files: []seadex.File{
			{Name: "[G] 01 - 900 Seconds of School - First Part.mkv"},
			{Name: "[G] 02 - 900 Seconds of School - Final Part.mkv"},
			{Name: "[G] 03 - The Poolside.mkv"},
		}}, meta: routed},
		{name: "a pack with no Sonarr route", t: pack, meta: EntryInfo{Season: 1, SeasonKnown: true}},
		{name: "an episode with no Sonarr route", t: single("Show - S01E05 [G].mkv")},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, ok := wantedPlacement(tt.t, &tt.meta)
			if got != tt.want || ok != tt.ok {
				t.Errorf("wantedPlacement = %+v, %v, want %+v, %v", got, ok, tt.want, tt.ok)
			}
		})
	}
}

// TestAMixedNumberingBatchIsOfferedUnderNoSeason: a whole-series batch whose
// absolute-numbered files sit in season 1's range and whose one SxxExx file
// names season 2 gets no season label, so a search has no swap title and RSS
// serves the show alone; the same batch with the token file in season 1 is
// offered as season 1 on both.
func TestAMixedNumberingBatchIsOfferedUnderNoSeason(t *testing.T) {
	info := EntryInfo{Title: "Show", Kind: KindSeries, TvdbID: routedTvdbID, Seasons: []SeasonRange{{Season: 1, First: 1, Last: 12}, {Season: 2, First: 13, Last: 24}}}
	for token, want := range map[string]struct{ swap, rss string }{
		"S02E01": {"", "Show 1080p [G]"},
		"S01E03": {"Show S01 1080p [G]", "Show S01 1080p [G]"},
	} {
		tor := filesTorrent("Show - 01 (1080p) [G].mkv", "Show - 02 (1080p) [G].mkv", "Show "+token+" (1080p) [G].mkv")
		if got := swapTitle(&tor, &info); got != want.swap {
			t.Errorf("%s: swap title = %q, want %q", token, got, want.swap)
		}
		if got := synthesizeTitle(&tor, &info, true); got != want.rss {
			t.Errorf("%s: RSS title = %q, want %q", token, got, want.rss)
		}
	}
}

// TestSwapTitle: the title a search may serve in the tracker's place is a
// show with a proven placement, whatever a Sonarr line would read in it; a
// film, an entry with no show title and an unproven placement have none.
func TestSwapTitle(t *testing.T) {
	single := filesTorrent("Show - S01E05 (1080p) [G].mkv")
	season1 := func(title string) EntryInfo {
		return EntryInfo{TvdbID: routedTvdbID, Title: title, Kind: KindSeries, Season: 1, SeasonKnown: true}
	}
	tests := []struct {
		name string
		want string
		t    seadex.Torrent
		meta EntryInfo
	}{
		{"a placed title", "Show S01E05 1080p [G]", single, season1("Show")},
		{"a show title that reads as a revision", "The Proper Show S01E05 1080p [G]", single, season1("The Proper Show")},
		{"a show title with a rune the reader refuses", "Show \u0130 S01E05 1080p [G]", single, season1("Show \u0130")},
		{"no proven placement", "", filesTorrent("Show (1080p) [G].mkv"), season1("Show")},
		{"no Sonarr route", "", single, EntryInfo{Title: "Show", Kind: KindSeries, Season: 1, SeasonKnown: true}},
		{"a film", "", single, EntryInfo{TvdbID: routedTvdbID, Title: "Film", Kind: KindMovie}},
		{"no show title", "", single, season1("")},
		{"a pack of two seasons", "", filesTorrent("Show - S01E12.mkv", "Show - S02E01.mkv"), season1("Show")},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := swapTitle(&tt.t, &tt.meta); got != tt.want {
				t.Errorf("swapTitle = %q, want %q", got, tt.want)
			}
		})
	}
}
