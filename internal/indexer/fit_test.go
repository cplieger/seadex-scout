package indexer

import (
	"cmp"
	"context"
	"maps"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/cplieger/seadex-scout/internal/payload"
	"github.com/cplieger/seadex-scout/internal/releasename/episode"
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

// testReads is a read budget no test reaches by accident.
var testReads = readBudget{reads: 1 << 30, within: 24 * time.Hour}

// testCheck is the title check of one test, under its context.
func testCheck(t testing.TB) *titleCheck { return newTitleCheck(t.Context(), testReads) }

// censusOver is the census a catalogue pass takes of each key in cur over its
// key occurrences (journalPass.census, with no hash holders).
func censusOver(cur map[string][]curatedRef, infoFor EntryInfoFunc) map[string]packCensus {
	items := make([]journalItem, 0, len(cur))
	for key, refs := range cur {
		it := journalItem{Key: key, NonFilm: true}
		if len(refs) > 0 {
			it.AniListID = refs[0].entry.AniListID
		}
		items = append(items, it)
	}
	p := &journalPass{ev: curEvidence(cur), infoFor: infoFor}
	return p.census(items)
}

// TestACensusKeyIsUnplaceableWhenEitherRowIs: the census of a key two journal
// rows carry, whose own entries differ, is unplaceable when either entry is
// not placeable, in either order; the routed row alone is the premise.
func TestACensusKeyIsUnplaceableWhenEitherRowIs(t *testing.T) {
	e := nyaaEntry(1, 500, true, "Show - S01E07 [G].mkv")
	info := func(id int) EntryInfo {
		if id == 1 {
			return EntryInfo{Kind: KindSeries, TvdbID: routedTvdbID}
		}
		return EntryInfo{Kind: KindSeries}
	}
	p := &journalPass{ev: curEvidence(map[string][]curatedRef{"nyaa:500": {{entry: &e, torrent: &e.Torrents[0]}}}), infoFor: info}
	routed := journalItem{Key: "nyaa:500", AniListID: 1, NonFilm: true}
	unrouted := journalItem{Key: "nyaa:500", AniListID: 2, NonFilm: true}
	if p.census([]journalItem{routed})["nyaa:500"].unplaceable {
		t.Fatal("the routed row alone is unplaceable, want it placeable (the premise)")
	}
	for name, feed := range map[string][]journalItem{"routed first": {routed, unrouted}, "unrouted first": {unrouted, routed}} {
		if !p.census(feed)["nyaa:500"].unplaceable {
			t.Errorf("%s: the key is placeable, want it unplaceable", name)
		}
	}
}

// factsCensus is a census of one holder whose files state f, or of one such
// holder per known resolved season in seasons. A holder of one episode's
// files refutes a whole season (holderWord.veto), as holderWordOf reads
// files of one owned episode.
func factsCensus(f fileFacts, seasons ...int) packCensus {
	veto := seasonVeto{count: f.Grade == packEvidenceSingle}
	if len(seasons) == 0 {
		return packCensus{holders: []holderWord{{files: f, veto: veto}}}
	}
	var c packCensus
	for _, s := range seasons {
		c.holders = append(c.holders, holderWord{files: f, season: s, seasonKnown: true, veto: veto})
	}
	return c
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

// TestPlacedAs: an edited title passes only when both Sonarr lines read
// exactly what the edit expects: the placement written, its numbers where the
// edit put them, after the series the original names.
func TestPlacedAs(t *testing.T) {
	season1 := wanted{kind: wantSeason, season: 1}
	episode5 := wanted{kind: wantEpisodes, season: 1, first: 5, last: 5}
	tests := []struct {
		name, orig, title string
		w                 wanted
		start, end        int
		want              bool
	}{
		{"a whole season", "Show S01 1080p BluRay [Grp]", "Show S01 1080p BluRay [Grp]", season1, 5, 8, true},
		{"a year season", "Show S2024 1080p [Grp]", "Show S2024 1080p [Grp]", wanted{kind: wantSeason, season: 2024}, 5, 10, true},
		{"a number in the show title", "Mob Psycho 100 S01 1080p [Grp]", "Mob Psycho 100 S01 1080p [Grp]", season1, 15, 18, true},
		{"one episode", "Show S01 1080p [Grp]", "Show S01E05 1080p [Grp]", episode5, 5, 11, true},
		{"an episode range", "Show S01 1080p [Grp]", "Show S01E05-E06 1080p [Grp]", wanted{kind: wantEpisodes, season: 1, first: 5, last: 6}, 5, 15, true},
		{"an absolute number", "Show - 05 1080p [Grp]", "Show - 05 1080p [Grp]", wanted{kind: wantAbsolute, first: 5, last: 5}, 7, 9, true},
		{"the revision token after the token", "Show S01E05 1080p [Grp]", "Show S01E05 [v2] 1080p [Grp]", episode5, 5, 11, true},
		{"a corrected season after a group prefix", "[Grp] Show S01 1080p", "[Grp] Show S01E05 1080p", episode5, 11, 17, true},
		{"another series", "Shaw S01 1080p BluRay [Grp]", "Show S01 1080p BluRay [Grp]", season1, 5, 8, false},
		{"another season", "Show S01 1080p BluRay [Grp]", "Show S01 1080p BluRay [Grp]", wanted{kind: wantSeason, season: 2}, 5, 8, false},
		{"the token elsewhere", "Show S01 1080p BluRay [Grp]", "Show S01 1080p BluRay [Grp]", season1, 6, 9, false},
		{"a season's extras", "Show S01 1080p", "Show S01 1080p EXTRAS", season1, 5, 8, false},
		{"a split episode", "Show S01 1080p [Grp]", "Show S01E05a 1080p [Grp]", episode5, 5, 11, false},
		{"a second token after the first", "Show S01 1080p", "Show S01 x] S02E05 [y 1080p", season1, 5, 8, false},
		{"a second token another rule reads", "Show S01 1080p", "Show S01E05 1080p [S02E05]", episode5, 5, 11, false},
		{"read by one line only", "Show S01 1080p [Grp]", "Show S01 1440p [Grp]", season1, 5, 8, false},
		{
			"an E-less range, which v4 reads as an episode and an absolute number", "[Grp] Show - S01 [1080p]", "[Grp] Show - S01E05-06 [1080p]",
			wanted{kind: wantEpisodes, season: 1, first: 5, last: 6},
			13, 22, false,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			orig := readTitle(t.Context(), tt.orig)
			e, ok := editOf(&orig, tt.w, tt.start, tt.end)
			if !ok {
				t.Fatalf("no expectation for %q", tt.orig)
			}
			r := readTitle(t.Context(), tt.title)
			if got := r.placedAs(&e); got != tt.want {
				t.Errorf("placedAs(%q, %+v) = %v, want %v: %+v", tt.title, e, got, tt.want, r)
			}
		})
	}
}

// TestEditOf: an edit's expectation keeps the series each line reads in the
// original, and there is none for an original a line does not read, or
// whose series runs past the edit.
func TestEditOf(t *testing.T) {
	episode5 := wanted{kind: wantEpisodes, season: 1, first: 5, last: 5}
	t.Run("the original's series on each line", func(t *testing.T) {
		r := readTitle(t.Context(), "[Grp] Show S01 1080p")
		e, ok := editOf(&r, episode5, 11, 17)
		want := expect{keys: [2]string{"show", "show"}, seriesStart: [2]int{6, 6}, seriesEnd: [2]int{10, 10}, w: episode5, tokenStart: 11, tokenEnd: 17}
		if !ok || e != want {
			t.Errorf("editOf = %+v, %v, want %+v, true", e, ok, want)
		}
	})
	tests := []struct {
		name, orig string
		start      int
	}{
		{"an original v4 does not read", "[Grp] Show [1080p]", 11},
		{"an edit inside the series", "[Grp] Show S01 1080p", 8},
		{"an original the reader refuses", "[Grp] Show \xff S01 1080p", 11},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			r := readTitle(t.Context(), tt.orig)
			if e, ok := editOf(&r, episode5, tt.start, tt.start+6); ok {
				t.Errorf("editOf(%q) = %+v, want none", tt.orig, e)
			}
		})
	}
}

// TestReadsAsGuards: each fact readsAs checks refuses on its own.
func TestReadsAsGuards(t *testing.T) {
	episode := lineRead{key: "show", read: true, kind: placeEpisodes, season: 1, first: 5, last: 5, tokenStart: 5, tokenEnd: 11, seriesEnd: 4}
	absolute := lineRead{key: "show", read: true, kind: placeAbsolute, first: 5, last: 5, tokenStart: 7, tokenEnd: 9, seriesEnd: 4}
	season := lineRead{key: "show", read: true, kind: placeSeason, season: 1, tokenStart: 5, tokenEnd: 8, seriesEnd: 4}
	expected := func(w wanted, start, end int) expect {
		return expect{keys: [2]string{"show", "show"}, seriesEnd: [2]int{4, 4}, w: w, tokenStart: start, tokenEnd: end}
	}
	episodeE := expected(wanted{kind: wantEpisodes, season: 1, first: 5, last: 5}, 5, 11)
	absoluteE := expected(wanted{kind: wantAbsolute, first: 5, last: 5}, 7, 9)
	seasonE := expected(wanted{kind: wantSeason, season: 1}, 5, 8)
	with := func(l lineRead, edit func(*lineRead)) lineRead { edit(&l); return l }
	tests := []struct {
		e    *expect
		name string
		l    lineRead
		want bool
	}{
		{&episodeE, "an episode, as expected", episode, true},
		{&absoluteE, "an absolute number, as expected", absolute, true},
		{&seasonE, "a season, as expected", season, true},
		{&episodeE, "no reading", with(episode, func(l *lineRead) { l.read = false }), false},
		{&episodeE, "a marker", with(episode, func(l *lineRead) { l.marker = true }), false},
		{&episodeE, "a stray number", with(episode, func(l *lineRead) { l.strayNumber = true }), false},
		{&episodeE, "a rewritten span", with(episode, func(l *lineRead) { l.rewritten = true }), false},
		{&episodeE, "the token starting elsewhere", with(episode, func(l *lineRead) { l.tokenStart = 6 }), false},
		{&episodeE, "the token ending elsewhere", with(episode, func(l *lineRead) { l.tokenEnd = 12 }), false},
		{&episodeE, "the series starting elsewhere", with(episode, func(l *lineRead) { l.seriesStart = 1 }), false},
		{&episodeE, "the series running into the token", with(episode, func(l *lineRead) { l.seriesEnd = 6 }), false},
		{&episodeE, "another series key", with(episode, func(l *lineRead) { l.key = "other" }), false},
		{&episodeE, "another kind", with(episode, func(l *lineRead) { l.kind = placeAbsolute }), false},
		{&episodeE, "another season", with(episode, func(l *lineRead) { l.season = 2 }), false},
		{&episodeE, "another first episode", with(episode, func(l *lineRead) { l.first = 4 }), false},
		{&episodeE, "another last episode", with(episode, func(l *lineRead) { l.last = 6 }), false},
		{&absoluteE, "an absolute number under a stated season", with(absolute, func(l *lineRead) { l.season = 1 }), false},
		{&absoluteE, "another absolute kind", with(absolute, func(l *lineRead) { l.kind = placeEpisodes }), false},
		{&absoluteE, "another absolute number", with(absolute, func(l *lineRead) { l.first, l.last = 6, 6 }), false},
		{&seasonE, "another season kind", with(season, func(l *lineRead) { l.kind = placeEpisodes }), false},
		{&seasonE, "another season number", with(season, func(l *lineRead) { l.season = 2 }), false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := tt.l.readsAs(tt.e, 0); got != tt.want {
				t.Errorf("readsAs(%+v) = %v, want %v", tt.l, got, tt.want)
			}
		})
	}
	t.Run("each line against its own key and series start", func(t *testing.T) {
		e := episodeE
		e.keys, e.seriesStart = [2]string{"v4key", "v5key"}, [2]int{0, 1}
		v4 := with(episode, func(l *lineRead) { l.key = "v4key" })
		v5 := with(episode, func(l *lineRead) { l.key, l.seriesStart = "v5key", 1 })
		if r := (titleRead{lines: [2]lineRead{v4, v5}, outcome: titleOK}); !r.placedAs(&e) {
			t.Errorf("placedAs refused each line's own key and start")
		}
		if r := (titleRead{lines: [2]lineRead{v5, v4}, outcome: titleOK}); r.placedAs(&e) {
			t.Errorf("placedAs took one line's key and start for the other's")
		}
		if r := (titleRead{lines: [2]lineRead{v4, v5}}); r.placedAs(&e) {
			t.Errorf("placedAs approved a title the reader could not read")
		}
	})
}

// TestPlacesNothingGuards: a placement, a marker or a stray number on either
// line places the title, on a line with no reading too.
func TestPlacesNothingGuards(t *testing.T) {
	seasonTitle := lineRead{key: "show", read: true, seriesEnd: 4}
	tests := []struct {
		name  string
		lines [2]lineRead
		want  bool
	}{
		{"no reading on v4, a season title on v5", [2]lineRead{{}, seasonTitle}, true},
		{"a stray number on the line with no reading", [2]lineRead{{strayNumber: true}, seasonTitle}, false},
		{"a marker on the line with no reading", [2]lineRead{{marker: true}, seasonTitle}, false},
		{"a placement on the reading line", [2]lineRead{{}, {key: "show", read: true, kind: placeSeason, season: 1}}, false},
		{"a stray number on the reading line", [2]lineRead{{}, {key: "show", read: true, strayNumber: true}}, false},
		{"a marker on the reading line", [2]lineRead{{}, {key: "show", read: true, marker: true}}, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			r := titleRead{lines: tt.lines, outcome: titleOK}
			if got := r.placesNothing(); got != tt.want {
				t.Errorf("placesNothing(%+v) = %v, want %v", tt.lines, got, tt.want)
			}
		})
	}
	if r := (titleRead{lines: [2]lineRead{{}, seasonTitle}}); r.placesNothing() {
		t.Errorf("placesNothing approved a title the reader could not read")
	}
}

// TestPlainGuards: a title has a plain reading only when both lines read it
// the same way, as a season, episodes or an absolute number, with nothing
// else on either line, one fact at a time.
func TestPlainGuards(t *testing.T) {
	season := lineRead{key: "show", read: true, seriesEnd: 4, tokenStart: 5, tokenEnd: 8, kind: placeSeason, season: 1}
	with := func(f func(*lineRead)) lineRead {
		l := season
		f(&l)
		return l
	}
	tests := []struct {
		name  string
		other lineRead
		want  bool
	}{
		{"both lines read the season", season, true},
		{"a series read apart on one line", with(func(l *lineRead) { l.seriesStart, l.key = 1, "how" }), true},
		{"no reading on one line", lineRead{}, false},
		{"another kind on one line", with(func(l *lineRead) { l.kind, l.first, l.last = placeEpisodes, 1, 1 }), false},
		{"another season on one line", with(func(l *lineRead) { l.season = 2 }), false},
		{"another token on one line", with(func(l *lineRead) { l.tokenEnd = 9 }), false},
		{"a token starting elsewhere on one line", with(func(l *lineRead) { l.tokenStart = 6 }), false},
		{"a marker on one line", with(func(l *lineRead) { l.marker = true }), false},
		{"a stray number on one line", with(func(l *lineRead) { l.strayNumber = true }), false},
		{"a rewritten span on one line", with(func(l *lineRead) { l.rewritten = true }), false},
		{"another reading on both", with(func(l *lineRead) { l.kind = placeOther }), false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			r := titleRead{lines: [2]lineRead{season, tt.other}, outcome: titleOK}
			if _, got := r.plain(); got != tt.want {
				t.Errorf("plain(%+v) = %v, want %v", tt.other, got, tt.want)
			}
		})
	}
	other := with(func(l *lineRead) { l.kind = placeOther })
	if _, ok := (&titleRead{lines: [2]lineRead{other, other}, outcome: titleOK}).plain(); ok {
		t.Errorf("plain approved a reading other than a season, episodes or an absolute number on both lines")
	}
	if _, ok := (&titleRead{lines: [2]lineRead{season, season}}).plain(); ok {
		t.Errorf("plain approved a title the reader could not read")
	}
	episodes := with(func(l *lineRead) { l.kind, l.first, l.last = placeEpisodes, 3, 4 })
	if _, ok := (&titleRead{lines: [2]lineRead{episodes, with(func(l *lineRead) { l.kind, l.first, l.last = placeEpisodes, 3, 5 })}, outcome: titleOK}).plain(); ok {
		t.Errorf("plain approved two lines reading other episodes")
	}
	if _, ok := (&titleRead{lines: [2]lineRead{episodes, with(func(l *lineRead) { l.kind, l.first, l.last = placeEpisodes, 2, 4 })}, outcome: titleOK}).plain(); ok {
		t.Errorf("plain approved two lines reading another first episode")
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

// TestSearchResultTitle: a tracker's title gives way to the holders' agreed
// swap when that states a quality beside its place (stands), and otherwise only
// when it cannot be read, places nothing, places season 0 otherwise than as the
// agreed run, or claims a season the files refute. With no swap, and for
// Radarr, it is served as it is.
func TestSearchResultTitle(t *testing.T) {
	const (
		swap, standing        = "Show S01E05 [G]", "Show S01E05 1080p [G]"
		special, season       = "Show S00E05 1080p [G]", "Show S01 1080p [G]"
		tokenless, unreadable = "[SubsPlease] Show (1080p) [ABCD1234]", "[SubsPlease] Show \xff (1080p)"
	)
	five := specialRun{series: "show", first: 5, last: 5}
	count, seasons := seasonVeto{count: true}, seasonVeto{seasons: true}
	tests := []struct {
		name, tracker string
		swap          string // swap when empty
		placed        specialRun
		veto          seasonVeto
		swapped       bool
	}{
		{name: "a title that places nothing", tracker: tokenless, swapped: true},
		{name: "a title the reader refuses", tracker: unreadable, swapped: true},
		{name: "an absolute number", tracker: "[Grp] Show - 05 (1080p)"},
		{name: "an OVA marker", tracker: "[Grp] Show OVA [1080p]"},
		{name: "a date a line with no reading reads", tracker: "Show 01.02.2024 1080p [Grp]"},
		{name: "the agreed special run", tracker: special, placed: five},
		{name: "another special run", tracker: "Show S00E01 1080p [G]", placed: five, swapped: true},
		{name: "a special with no agreed run", tracker: special, swapped: true},
		{name: "the whole specials season", tracker: "Show S00 1080p [G]", placed: five, swapped: true},
		{name: "a season the files allow", tracker: season},
		{name: "a season over one episode", tracker: season, veto: count, swapped: true},
		{name: "two seasons over one episode", tracker: "Show S01-S02 1080p [G]", veto: count, swapped: true},
		{name: "one episode over one episode", tracker: "Show S01E06 1080p [G]", veto: count},
		{name: "one season over files naming two", tracker: season, veto: seasons, swapped: true},
		{name: "two seasons over files naming two", tracker: "Show S01-S02 1080p [G]", veto: seasons},
		{name: "one episode over files naming two seasons", tracker: "Show S01E06 1080p [G]", veto: seasons},
		{name: "a right episode over a swap that stands", tracker: "[Grp] Show S01E05 [1080p]", swap: standing, swapped: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			agreed := cmp.Or(tt.swap, swap)
			want := tt.tracker
			if tt.swapped {
				want = agreed
			}
			res := &searchResult{agreed: agreed, placed: tt.placed, veto: tt.veto}
			for _, class := range []requester{requesterTV, requesterAny} {
				if got := testCheck(t).searchResultTitle(tt.tracker, res, class); got != want {
					t.Errorf("requester %v is served %q, want %q", class, got, want)
				}
			}
			if got := testCheck(t).searchResultTitle(tt.tracker, res, requesterMovies); got != tt.tracker {
				t.Errorf("Radarr is served %q, want the tracker's %q", got, tt.tracker)
			}
			res.agreed = ""
			if got := testCheck(t).searchResultTitle(tt.tracker, res, requesterTV); got != tt.tracker {
				t.Errorf("with no swap served %q, want the tracker's %q", got, tt.tracker)
			}
		})
	}
}

// TestAnEditKeepsBothSeriesEndpoints: an edited title reads as made only when
// each line's series starts and ends where it did in the original; a series
// that ends earlier, though still before the token, refuses the edit. The
// readings are supplied as explicit facts: no recorded title moves the
// series' end.
func TestAnEditKeepsBothSeriesEndpoints(t *testing.T) {
	w := wanted{kind: wantEpisodes, season: 1, first: 5, last: 5}
	line := lineRead{key: "show", seriesStart: 0, seriesEnd: 6, read: true, kind: placeSeason, season: 1, tokenStart: 7, tokenEnd: 10}
	orig := titleRead{outcome: titleOK}
	for i := range orig.lines {
		orig.lines[i] = line
	}
	e, ok := editOf(&orig, w, 7, 13)
	if !ok {
		t.Fatalf("editOf refused the original reading")
	}
	edited := lineRead{key: "show", seriesStart: 0, seriesEnd: 6, read: true, kind: placeEpisodes, season: 1, first: 5, last: 5, tokenStart: 7, tokenEnd: 13}
	if !edited.readsAs(&e, 0) {
		t.Fatalf("the edited reading with both endpoints kept does not read as made")
	}
	shorter := edited
	shorter.seriesEnd = 5
	if shorter.readsAs(&e, 0) {
		t.Errorf("an edited reading whose series ends at %d, not %d, reads as made", shorter.seriesEnd, edited.seriesEnd)
	}
}

// TestTitleCheckCountsBudgetCutsApartFromInterruptions: a read past the read
// count or the time bound is skipped, not made; a read the context cut is
// interrupted; the two are counted apart. A title refused for what it is stays
// refused under a cancelled context.
func TestTitleCheckCountsBudgetCutsApartFromInterruptions(t *testing.T) {
	const title = "Show S01E01 1080p [G]"
	t.Run("the read count", func(t *testing.T) {
		c := newTitleCheck(t.Context(), oneRead)
		if r := c.read(title); r.outcome != titleOK {
			t.Fatalf("first read = %v, want titleOK", r.outcome)
		}
		if r := c.read(title); r.outcome != titleDeferred {
			t.Errorf("read past the count = %v, want titleDeferred", r.outcome)
		}
		if c.skipped != 1 || c.interrupted != 0 {
			t.Errorf("(skipped, interrupted) = (%d, %d), want (1, 0)", c.skipped, c.interrupted)
		}
	})
	t.Run("the time bound", func(t *testing.T) {
		c := newTitleCheck(t.Context(), readBudget{reads: 10, within: titleReadWorstCase - time.Millisecond})
		if r := c.read(title); r.outcome != titleDeferred {
			t.Errorf("read past the time bound = %v, want titleDeferred", r.outcome)
		}
		if c.skipped != 1 || c.interrupted != 0 {
			t.Errorf("(skipped, interrupted) = (%d, %d), want (1, 0)", c.skipped, c.interrupted)
		}
	})
	t.Run("the reserve", func(t *testing.T) {
		// A call is made while at least titleReadWorstCase of the allowance is
		// left, and its time, an interrupted call's included, is charged.
		c := newTitleCheck(t.Context(), readBudget{reads: 10, within: titleReadWorstCase + time.Millisecond})
		if !c.spend() {
			t.Fatal("a call with the reserve and more left was refused")
		}
		c.took(time.Now().Add(-time.Millisecond), true)
		if c.spent < time.Millisecond || c.interrupted != 1 {
			t.Errorf("(spent, interrupted) = (%v, %d), want at least 1ms charged and one interruption", c.spent, c.interrupted)
		}
		if c.spend() || c.skipped != 1 {
			t.Errorf("a call with less than the reserve left was made (skipped %d)", c.skipped)
		}
		at := newTitleCheck(t.Context(), readBudget{reads: 10, within: titleReadWorstCase})
		if !at.spend() {
			t.Error("a call with exactly the reserve left was refused")
		}
	})
	t.Run("the time a call took", func(t *testing.T) {
		// One nanosecond past the reserve admits one call, and any real call
		// takes longer.
		c := newTitleCheck(t.Context(), readBudget{reads: 10, within: titleReadWorstCase + time.Nanosecond})
		c.read(title)
		if r := c.read(title); r.outcome != titleDeferred {
			t.Errorf("read after the first spent the allowance = %v, want titleDeferred", r.outcome)
		}
		if c.skipped != 1 || c.reads != 1 {
			t.Errorf("(skipped, reads) = (%d, %d), want (1, 1)", c.skipped, c.reads)
		}
	})
	t.Run("a cancelled context", func(t *testing.T) {
		ctx, cancel := context.WithCancel(t.Context())
		cancel()
		c := newTitleCheck(ctx, testReads)
		if r := c.read(title); r.outcome != titleDeferred {
			t.Errorf("read under a cancelled context = %v, want titleDeferred", r.outcome)
		}
		if r := c.read("Show \xff S01 1080p"); r.outcome != titleRefused {
			t.Errorf("invalid UTF-8 under a cancelled context = %v, want titleRefused", r.outcome)
		}
		if c.skipped != 0 || c.interrupted != 1 {
			t.Errorf("(skipped, interrupted) = (%d, %d), want (0, 1)", c.skipped, c.interrupted)
		}
	})
}

// TestTheReadersUpFrontRefusalsCostNoCall: text over episode.MaxNameLen bytes,
// text that is not UTF-8 and text with a rune the reader refuses are refused
// with no reader call, for a tracker's title a search checks and for a
// harvested one alike. The reader's own guard draws the same line; the limit
// rows run under a done context or with no time, so no clock decides a row.
func TestTheReadersUpFrontRefusalsCostNoCall(t *testing.T) {
	noTime := readBudget{reads: 1 << 30, within: 0}
	long := strings.Repeat("x", episode.MaxNameLen)
	t.Run("a tracker title", func(t *testing.T) {
		for name, tracker := range map[string]string{"too long": "Show " + long, "not UTF-8": "Show \xff"} {
			c := newTitleCheck(t.Context(), noTime)
			const swap = "Show S01E01 [G]"
			if got := c.searchResultTitle(tracker, &searchResult{agreed: swap}, requesterTV); got != swap || c.reads+c.skipped != 0 {
				t.Errorf("%s: searchResultTitle = %.40q after %d reads asked, want the swap %q after none", name, got, c.reads+c.skipped, swap)
			}
		}
	})
	t.Run("a harvested title", func(t *testing.T) {
		raw := "Show " + long
		a := titleAudit{census: map[string]packCensus{"nyaa:11": {}}, check: newTitleCheck(t.Context(), noTime)}
		if got, judged := a.served("nyaa:11", raw); judged || got != "" || a.check.reads+a.check.skipped != 0 {
			t.Errorf("served = (%d bytes, judged %v) after %d reads asked, want it unjudged after none: no read proves what it places",
				len(got), judged, a.check.reads+a.check.skipped)
		}
	})
	t.Run("the length limit is exact", func(t *testing.T) {
		sized := func(fill string, n int) string {
			s := "[G] Show - S01E01 "
			for len(s)+len(fill) <= n {
				s += fill
			}
			return s + strings.Repeat("x", n-len(s))
		}
		// The reader runs its guard before it looks at its context, so a done
		// context shows where both draw the line with no call a clock can cut.
		done, cancel := context.WithCancel(t.Context())
		cancel()
		for _, fill := range []string{"x", "é"} {
			for _, n := range []int{episode.MaxNameLen, episode.MaxNameLen + 1} {
				title, fits := sized(fill, n), n <= episode.MaxNameLen
				reason, want, calls, skipped := episode.ReasonLength, titleRefused, 0, 0
				if fits {
					reason, want, calls, skipped = episode.ReasonCanceled, titleDeferred, 1, 1
				}
				for _, set := range sonarrLines {
					if r := episode.Read(done, set, title); r.Outcome != episode.OutcomeRefused || r.Refusal != reason {
						t.Errorf("%v on %d bytes of %q under a done context: (%v, %v), want refused for %v", set, n, fill, r.Outcome, r.Refusal, reason)
					}
				}
				c := newTitleCheck(done, testReads)
				if r := c.read(title); r.outcome != want || c.reads != calls || c.skipped != 0 || c.interrupted != calls || !fits && c.spent != 0 {
					t.Errorf("%d bytes of %q under a done context: %v after %d reads, %d skipped, %d cut, %v spent, want %v after %d reads, none skipped, %d cut, nothing spent when refused",
						n, fill, r.outcome, c.reads, c.skipped, c.interrupted, c.spent, want, calls, calls)
				}
				c = newTitleCheck(t.Context(), noTime)
				if r := c.read(title); r.outcome != want || c.reads != 0 || c.skipped != skipped {
					t.Errorf("%d bytes of %q with no time: %v after %d reads, %d skipped, want %v after no reads, %d skipped", n, fill, r.outcome, c.reads, c.skipped, want, skipped)
				}
			}
		}
		for _, short := range []string{"Show \xff", "Show \u0130 S01E02 720p"} {
			c := testCheck(t)
			if r := c.read(short); r.outcome != titleRefused || c.reads+c.skipped+c.interrupted != 0 || c.spent != 0 {
				t.Errorf("%q with time to read: %v after %d reads, %d skipped, %d cut, %v spent, want titleRefused after none, nothing spent", short, r.outcome, c.reads, c.skipped, c.interrupted, c.spent)
			}
		}
		for _, set := range sonarrLines {
			if r := episode.Read(done, set, "Show \u0130 S01E02 720p"); r.Outcome != episode.OutcomeRefused || r.Refusal != episode.ReasonRune {
				t.Errorf("%v on a refused rune under a done context: (%v, %v), want refused for %v", set, r.Outcome, r.Refusal, episode.ReasonRune)
			}
		}
	})
	t.Run("a harvest edit at the limit", func(t *testing.T) {
		// raw's reading is supplied: season 1 on both lines, its "S01" token
		// last. The files name episode 5, so the edit writes S01E05, 3 bytes
		// longer. Within the limit the edit reaches its read, which a done
		// context cuts, and nothing is judged; past it the edit is refused
		// with no call, and raw is reported uncorrected and withheld, a whole
		// season over one episode, so neither is served.
		const key, tail = "nyaa:42", " - S01"
		done, cancel := context.WithCancel(t.Context())
		cancel()
		census := factsCensus(fileFacts{Grade: packEvidenceSingle, Span: payload.EpisodeSpan{Season: 1, First: 5, Last: 5}})
		type report struct {
			key                             string
			titlePack, filesPack, corrected bool
		}
		for n, fits := range map[int]bool{episode.MaxNameLen - 3: true, episode.MaxNameLen - 2: false} {
			raw := strings.Repeat("The Long Show ", 40)[:n-len(tail)] + tail
			p := lineRead{read: true, key: "thelongshow", seriesEnd: n - len(tail), tokenStart: n - len("S01"), tokenEnd: n, season: 1, kind: placeSeason}
			r := titleRead{lines: [len(sonarrLines)]lineRead{p, p}, outcome: titleOK}
			var reports []report
			a := titleAudit{check: newTitleCheck(done, testReads), report: func(k string, tp, fp, corr bool) { reports = append(reports, report{k, tp, fp, corr}) }}
			wantReports, calls := []report{{key, true, false, false}}, 0
			if fits {
				wantReports, calls = nil, 1
			}
			title, judged := a.judge(key, raw, &r, &census)
			if c := a.check; title != "" || judged || !slices.Equal(reports, wantReports) || c.reads != calls || c.skipped != 0 || c.interrupted != calls {
				t.Errorf("a %d-byte claim under a done context: (%q, judged %v), reports %+v after %d reads, %d skipped, %d cut; want nothing served, reports %+v after %d reads, none skipped, %d cut",
					n, title, judged, reports, c.reads, c.skipped, c.interrupted, wantReports, calls, calls)
			}
		}
	})
}
