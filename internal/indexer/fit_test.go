package indexer

import (
	"maps"
	"slices"
	"testing"
	"time"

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

// askTwins asks every season-0 decision of ev's identities for its twin,
// as the ownership does before the journal reads it (s0Decision.settledTwin).
func askTwins(c *titleCheck, ev *passEvidence, infoFor EntryInfoFunc) {
	for root := range ev.groups {
		ev.seasonZero(root, infoFor).twinOf(c, nil)
	}
}

// refsEvidence is curEvidence over refs alone, all under key.
func refsEvidence(key string, refs []curatedRef) *passEvidence {
	return curEvidence(map[string][]curatedRef{key: refs})
}

// testReads is a read budget no test reaches by accident.
var testReads = readBudget{reads: 1 << 30, within: 24 * time.Hour}

// testCheck is the title check of one test, under its context.
func testCheck(t testing.TB) *titleCheck { return newTitleCheck(t.Context(), testReads) }

// approvedTitle is cand's title once its check approves it, "" otherwise.
func approvedTitle(c *titleCheck, cand *candidate) string {
	if cand.verdict(c) != titleOK {
		return ""
	}
	return cand.title
}

// twinTitle is t's twin title (twinCandidate) once its check approves it, ""
// otherwise.
func twinTitle(c *titleCheck, t *seadex.Torrent, info *EntryInfo) string {
	cand, _ := twinCandidate(t, info)
	return approvedTitle(c, &cand)
}

// swapTitle is t's swap title (swapCandidate) once its check approves it, ""
// otherwise.
func swapTitle(c *titleCheck, t *seadex.Torrent, meta *EntryInfo) string {
	cand := swapCandidate(t, meta)
	return approvedTitle(c, &cand)
}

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

// TestPlacedAs: a written title passes only when both Sonarr lines read
// exactly what its writer expects: the placement it was built for, its
// numbers where the writer put them, after the series it names. Each
// writer's shape is a case: a title headed by the show (the synthesized
// title and the twin), and an edit of a name whose series stays where the
// name has it (a derived title, a corrected or revised one).
func TestPlacedAs(t *testing.T) {
	headed := func(show string, w wanted, at int) func(*testing.T) (expect, bool) {
		return func(t *testing.T) (expect, bool) {
			keys, o, _ := showKeys(t.Context(), show)
			if o != titleOK {
				t.Fatalf("showKeys(%q) = %v, want titleOK", show, o)
			}
			return headedBy(keys, w, at), true
		}
	}
	edited := func(orig string, w wanted, start, end int) func(*testing.T) (expect, bool) {
		return func(t *testing.T) (expect, bool) {
			r := readTitle(t.Context(), orig)
			return editOf(&r, w, start, end)
		}
	}
	season1 := wanted{kind: wantSeason, season: 1}
	episode5 := wanted{kind: wantEpisodes, season: 1, first: 5, last: 5}
	tests := []struct {
		expect      func(*testing.T) (expect, bool)
		name, title string
		want        bool
	}{
		{headed("Show", season1, 5), "a whole season", "Show S01 1080p BluRay [Grp]", true},
		{headed("Show", wanted{kind: wantSeason, season: 2024}, 5), "a year season", "Show S2024 1080p [Grp]", true},
		{headed("Show", wanted{kind: wantEpisodes, season: 2024, first: 5, last: 5}, 5), "a year season's episode", "Show S2024E05 1080p [Grp]", true},
		{headed("Other Show", season1, 5), "another series", "Show S01 1080p BluRay [Grp]", false},
		{headed("Show", wanted{kind: wantSeason, season: 2}, 5), "another season", "Show S01 1080p BluRay [Grp]", false},
		{headed("Show", season1, 6), "the token elsewhere", "Show S01 1080p BluRay [Grp]", false},
		{headed("Mob Psycho 100", season1, 15), "a number in the show title", "Mob Psycho 100 S01 1080p [Grp]", true},
		{headed("Show", episode5, 5), "one episode", "Show S01E05 1080p [Grp]", true},
		{headed("Show", wanted{kind: wantEpisodes, season: 1, first: 5, last: 6}, 5), "an episode range", "Show S01E05-E06 1080p [Grp]", true},
		{headed("Show", wanted{kind: wantAbsolute, first: 5, last: 5}, 5), "an absolute number", "Show - 05 1080p [Grp]", true},
		{headed("Show", episode5, 5), "the revision token after the token", "Show S01E05 [v2] 1080p [Grp]", true},
		{headed("Show", wanted{kind: wantEpisodes, season: 2}, 5), "row 2041: a possible special", "Show S02E00 Cut - S01 (1080p)", false},
		{headed("Show", season1, 5), "a season's extras", "Show S01 1080p EXTRAS", false},
		{headed("Show", episode5, 5), "a split episode", "Show S01E05a 1080p [Grp]", false},
		{headed("Show", season1, 5), "a second token after the first", "Show S01 x] S02E05 [y 1080p", false},
		{headed("Show", episode5, 5), "a second token another rule reads", "Show S01E05 1080p [S02E05]", false},
		{headed("Show", season1, 5), "read by one line only", "Show S01 1440p [Grp]", false},
		{
			headed("The Disastrous Life of Saiki K.", wanted{kind: wantEpisodes, first: 2, last: 2}, 32),
			"a twin, rows 1917 and 2478: the series key drops the period", "The Disastrous Life of Saiki K. S00E02 1080p WEB-DL [G]", true,
		},
		{edited("[Grp] Show - S01E05 [1080p]", season1, 13, 16), "a derived pack's season after a group prefix", "[Grp] Show - S01 [1080p]", true},
		{edited("[Grp] Show - S01E05v2 [1080p]", episode5, 13, 19), "a derived episode with its version suffix", "[Grp] Show - S01E05v2 [1080p]", true},
		{
			edited("[Grp] Show - S01E05-06 [1080p]", wanted{kind: wantEpisodes, season: 1, first: 5, last: 6}, 13, 22),
			"a derived E-less range, which v4 reads as an episode and an absolute number", "[Grp] Show - S01E05-06 [1080p]", false,
		},
		{edited("[Grp] Show S01 1080p", episode5, 11, 17), "a corrected season after a group prefix", "[Grp] Show S01E05 1080p", true},
		{edited("[Grp] Show S01E05 1080p", episode5, 11, 17), "a revised title", "[Grp] Show S01E05 [v2] 1080p", true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			e, ok := tt.expect(t)
			if !ok {
				t.Fatalf("no expectation for %q", tt.title)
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
		want := expect{keys: [2]string{"show", "show"}, seriesStart: [2]int{6, 6}, seriesEnd: [2]int{10, 10}, edit: true, w: episode5, tokenStart: 11, tokenEnd: 17}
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
	keys := [2]string{"show", "show"}
	episode := lineRead{key: "show", read: true, kind: placeEpisodes, season: 1, first: 5, last: 5, tokenStart: 5, tokenEnd: 11, seriesEnd: 4}
	absolute := lineRead{key: "show", read: true, kind: placeAbsolute, first: 5, last: 5, tokenStart: 7, tokenEnd: 9, seriesEnd: 4}
	season := lineRead{key: "show", read: true, kind: placeSeason, season: 1, tokenStart: 5, tokenEnd: 8, seriesEnd: 4}
	episodeE := headedBy(keys, wanted{kind: wantEpisodes, season: 1, first: 5, last: 5}, 5)
	absoluteE := headedBy(keys, wanted{kind: wantAbsolute, first: 5, last: 5}, 5)
	seasonE := headedBy(keys, wanted{kind: wantSeason, season: 1}, 5)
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

// TestUnplaced: a bare title is approved only when neither Sonarr line
// places it and each line that reads it names the show.
func TestUnplaced(t *testing.T) {
	tests := []struct {
		name, title, show string
		want              bool
	}{
		{"read by neither line as a placement", "Show [Grp]", "Show", true},
		{"a tokenless tracker title", "[SubsPlease] Show (1080p) [ABCD1234]", "Show", true},
		{"row 2024: v5 reads another series", "Show 1080p [Grp]", "Show", false},
		{"row 3149: an absolute number", "Mob Psycho 100 1080p [Grp]", "Mob Psycho 100", false},
		{"row 2227: S20E16", "Kizumonogatari 2016 1080p [G]", "Kizumonogatari", false},
		{"row 3208: a special on v5", "[Grp] Show Ovation [1080p]", "Show", false},
		{"a date the rules read on a line with no reading", "Show 01.02.2024 1080p [Grp]", "Show", false},
		{"invalid UTF-8", "Show \xff [Grp]", "Show", false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			keys, o, _ := showKeys(t.Context(), tt.show)
			if o != titleOK {
				t.Fatalf("showKeys(%q) = %v, want titleOK", tt.show, o)
			}
			r := readTitle(t.Context(), tt.title)
			if got := r.unplaced(keys); got != tt.want {
				t.Errorf("unplaced(%q, %q) = %v, want %v: %+v", tt.title, tt.show, got, tt.want, r)
			}
		})
	}
}

// TestRSSTitle: a series' RSS item serves a title seadex-scout wrote only
// once it reads as built, and a release with no such title is held; a film's
// title is served unchecked (rssTitle).
func TestRSSTitle(t *testing.T) {
	file := func(names ...string) *seadex.Torrent {
		tor := &seadex.Torrent{ReleaseGroup: "G"}
		for _, n := range names {
			tor.Files = append(tor.Files, seadex.File{Name: n, Length: 1 << 30})
		}
		return tor
	}
	series := func(title string) EntryInfo {
		return EntryInfo{TvdbID: routedTvdbID, Title: title, Kind: KindSeries, Season: 1, SeasonKnown: true}
	}
	tests := []struct {
		t        *seadex.Torrent
		meta     EntryInfo
		name     string
		want     string
		approved bool
	}{
		{
			t: file("Show - S01E05 (1080p) [G].mkv"), meta: series("Show"), name: "the synthesized title",
			want: "Show S01E05 1080p [G]", approved: true,
		},
		{
			t: file("Show - S01E05 (1080p) [G].mkv"), meta: series("The Proper Show"),
			name: "a title reading revision 2 over a version-1 payload, its bare form v5 reads as another series",
		},
		{
			t: file("Mob Psycho 100 (1080p) [G].mkv"), meta: series("Mob Psycho 100"),
			name: "row 3149: a bare title Sonarr reads an absolute number in",
		},
		{
			t: &seadex.Torrent{Files: []seadex.File{{Name: "Show.mkv", Length: 1 << 30}}}, meta: series("Show"),
			name: "a bare title no line places", want: "Show", approved: true,
		},
		{t: file("Sh\x1bow - S01E05 (1080p) [G].mkv"), meta: series("Sh\x1bow"), name: "a title the wire would rewrite"},
		{
			t: file("Film (1080p) [G].mkv"), meta: EntryInfo{Title: "Film", Year: 2020, Kind: KindMovie},
			name: "a film, listed only under the film category", want: "Film (2020) 1080p [G]", approved: true,
		},
		{
			t: file("Film S01E01 (1080p) [G].mkv", "Film S01E02 (1080p) [G].mkv"), meta: EntryInfo{Kind: KindMovie},
			name: "a two-part film with no title drops its part number", want: "Film (1080p) [G]", approved: true,
		},
		{
			t: file("[Grp] Show - S01E05 [1080p].mkv"), meta: EntryInfo{TvdbID: routedTvdbID}, name: "a derived title",
			want: "[Grp] Show - S01E05 [1080p]", approved: true,
		},
		{t: file("[Grp] Show - S01E05 [1080p].mkv"), meta: EntryInfo{}, name: "a derived title with no Sonarr route"},
		{
			t: file("Show S02E00 Cut - S01E01 (1080p).mkv", "Show S02E00 Cut - S01E02 (1080p).mkv"), meta: EntryInfo{TvdbID: routedTvdbID},
			name: "row 2041: a derived pack title reading a possible special",
		},
		{
			t: file("[Grp] Show - 07 [1080p].mkv"), meta: EntryInfo{TvdbID: routedTvdbID, SeasonKnown: true},
			name: "a derived absolute number under resolved season 0, which Sonarr reads as the series' episode 7",
		},
		{
			t:    &seadex.Torrent{Files: []seadex.File{{Name: "Show - S01E01.mkv", Length: 1 << 30}, {Name: "Show - S02E01.mkv", Length: 1 << 30}}},
			meta: EntryInfo{TvdbID: routedTvdbID, Title: "Show", Kind: KindSeries}, name: "a pack of two seasons gets no season token",
			want: "Show", approved: true,
		},
		{
			t:    &seadex.Torrent{Files: []seadex.File{{Name: "Show - S01E12.mkv", Length: 1 << 30}, {Name: "Show - S02E01.mkv", Length: 1 << 30}}},
			meta: series("Show"), name: "a batch of two seasons gets no season token under a resolved season either",
			want: "Show", approved: true,
		},
		{
			t:    &seadex.Torrent{Files: []seadex.File{{Name: "Show - S01E12.mkv", Length: 1 << 30}, {Name: "Show - S02E01.mkv", Length: 1 << 30}}},
			meta: EntryInfo{TvdbID: routedTvdbID, Season: 1, SeasonKnown: true}, name: "a derived batch of two seasons is held under a resolved season",
		},
		{
			t:    file("[Grp]  Show - 05 (1080p).mkv", "[Grp]  Show - 06 (1080p).mkv"),
			meta: EntryInfo{TvdbID: routedTvdbID, Season: 1, SeasonKnown: true}, name: "a derived absolute pack keeps the file name's spacing",
			want: "[Grp]  Show S01 (1080p)", approved: true,
		},
		{
			t:    file("Show S01E01v2 (1080p).mkv", "Show S01E02 (1080p).mkv"),
			meta: EntryInfo{TvdbID: routedTvdbID, Season: 1, SeasonKnown: true}, name: "a derived pack keeps the payload's revision",
			want: "Show S01 [v2] (1080p)", approved: true,
		},
		{
			t: file("Show S01E01 (1080p) [G].mkv", "Show S01E02 (1080p) [G].mkv", "Making Of [v2] (1080p) [G].mkv"), meta: series("Show"),
			name: "a full-size bonus's revision is not the pack's", want: "Show S01 1080p [G]", approved: true,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, o := testCheck(t).rssTitle(tt.t, &tt.meta, true)
			if got != tt.want || (o == titleOK) != tt.approved {
				t.Errorf("rssTitle = %q, %v, want %q, approved %v", got, o, tt.want, tt.approved)
			}
		})
	}
}

// TestAMixedNumberingBatchIsOfferedUnderNoSeason: a whole-series batch whose
// absolute-numbered files sit in season 1's range and whose one SxxExx file
// names season 2 gets no season label, so a search has no swap title and RSS
// only the bare one; the same batch with the token file in season 1 is
// offered as season 1 on both, the fixture's premise.
func TestAMixedNumberingBatchIsOfferedUnderNoSeason(t *testing.T) {
	info := EntryInfo{Title: "Show", Kind: KindSeries, TvdbID: routedTvdbID, Seasons: []SeasonRange{{Season: 1, First: 1, Last: 12}, {Season: 2, First: 13, Last: 24}}}
	batch := func(token string) *seadex.Torrent {
		return &seadex.Torrent{ReleaseGroup: "G", Files: []seadex.File{
			{Length: 1 << 30, Name: "Show - 01 (1080p) [G].mkv"},
			{Length: 1 << 30, Name: "Show - 02 (1080p) [G].mkv"},
			{Length: 1 << 30, Name: "Show " + token + " (1080p) [G].mkv"},
		}}
	}
	for _, tc := range []struct{ token, want string }{{"S02E01", ""}, {"S01E03", "Show S01 1080p [G]"}} {
		tor := batch(tc.token)
		if got := swapCandidate(tor, &info).title; got != tc.want {
			t.Errorf("%s: swap candidate = %q, want %q", tc.token, got, tc.want)
		}
		titles := []string{}
		for _, cand := range rssCandidates(tor, &info, true) {
			titles = append(titles, cand.title)
		}
		want := []string{"Show 1080p [G]"}
		if tc.want != "" {
			want = append([]string{tc.want}, want...)
		}
		if !slices.Equal(titles, want) {
			t.Errorf("%s: RSS candidates = %q, want %q", tc.token, titles, want)
		}
	}
}

// TestSwapTitle: a search swaps in only a synthesized title that carries a
// placement and reads as built.
func TestSwapTitle(t *testing.T) {
	single := &seadex.Torrent{ReleaseGroup: "G", Files: []seadex.File{{Name: "Show - S01E05 (1080p) [G].mkv", Length: 1 << 30}}}
	bare := &seadex.Torrent{Files: []seadex.File{{Name: "Show.mkv", Length: 1 << 30}}}
	tests := []struct {
		t    *seadex.Torrent
		meta EntryInfo
		name string
		want string
	}{
		{single, EntryInfo{TvdbID: routedTvdbID, Title: "Show", Season: 1, SeasonKnown: true}, "a placed title", "Show S01E05 1080p [G]"},
		{single, EntryInfo{TvdbID: routedTvdbID, Title: "The Proper Show", Season: 1, SeasonKnown: true}, "a title reading another revision", ""},
		{bare, EntryInfo{TvdbID: routedTvdbID, Title: "Show"}, "a bare title, which adds nothing", ""},
		{single, EntryInfo{Title: "Film", Kind: KindMovie}, "a film", ""},
		{single, EntryInfo{}, "no show title", ""},
		{
			&seadex.Torrent{Files: []seadex.File{{Name: "Show - S01E01.mkv", Length: 1 << 30}, {Name: "Show - S02E01.mkv", Length: 1 << 30}}},
			EntryInfo{TvdbID: routedTvdbID, Title: "Show", Kind: KindSeries},
			"a pack of two seasons", "",
		},
		{
			&seadex.Torrent{Files: []seadex.File{{Name: "Show - S01E12.mkv", Length: 1 << 30}, {Name: "Show - S02E01.mkv", Length: 1 << 30}}},
			EntryInfo{TvdbID: routedTvdbID, Title: "Show", Kind: KindSeries, Season: 1, SeasonKnown: true},
			"a batch of two seasons under a resolved season", "",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := swapTitle(testCheck(t), tt.t, &tt.meta); got != tt.want {
				t.Errorf("swapTitle = %q, want %q", got, tt.want)
			}
		})
	}
}

// TestSearchResultTitle: a tracker title is swapped only when both lines
// read it and it places nothing; one placed on season 0 passes only as the
// identity's authorized run, and one or more whole seasons only over files
// that do not refute a season; else the swap stands in, else the original is
// left out of a TV or unattributed reply, as it is when the reader refuses
// it. Radarr keeps every tracker title.
func TestSearchResultTitle(t *testing.T) {
	const swap, special, season = "Show S01E05 1080p [G]", "Show S00E05 1080p [G]", "Show S01 1080p [G]"
	five := specialRun{series: "show", first: 5, last: 5}
	count, seasons := seasonVeto{count: true}, seasonVeto{seasons: true}
	tests := []struct {
		name, tracker, agreed string
		placed                specialRun
		class                 requester
		want                  string
		served                bool
		veto                  seasonVeto
	}{
		{"a tokenless tracker title", "[SubsPlease] Show (1080p) [ABCD1234]", swap, specialRun{}, requesterTV, swap, true, seasonVeto{}},
		{"R0: Radarr keeps its title", "[SubsPlease] Show (1080p) [ABCD1234]", swap, specialRun{}, requesterMovies, "[SubsPlease] Show (1080p) [ABCD1234]", true, seasonVeto{}},
		{"R0: no agreed swap", "[SubsPlease] Show (1080p) [ABCD1234]", "", specialRun{}, requesterTV, "[SubsPlease] Show (1080p) [ABCD1234]", true, seasonVeto{}},
		{"R2: a title the reader refuses", "[SubsPlease] Show \xff (1080p)", swap, specialRun{}, requesterTV, "", false, seasonVeto{}},
		{"R2: Radarr gets a title the reader refuses", "[SubsPlease] Show \xff (1080p)", swap, specialRun{}, requesterMovies, "[SubsPlease] Show \xff (1080p)", true, seasonVeto{}},
		{"R3: a placement token", "[Grp] Show - 05 (1080p)", swap, specialRun{}, requesterTV, "[Grp] Show - 05 (1080p)", true, seasonVeto{}},
		{"R3: an OVA marker", "[Grp] Show OVA [1080p]", swap, specialRun{}, requesterAny, "[Grp] Show OVA [1080p]", true, seasonVeto{}},
		{"R3: a date a line with no reading reads", "Show 01.02.2024 1080p [Grp]", swap, specialRun{}, requesterTV, "Show 01.02.2024 1080p [Grp]", true, seasonVeto{}},
		{"S0: the authorized run", special, "", five, requesterTV, special, true, seasonVeto{}},
		{"S0: another special run", "Show S00E01 1080p [G]", "", five, requesterTV, "", false, seasonVeto{}},
		{"S0: no authorized run", special, "", specialRun{}, requesterAny, "", false, seasonVeto{}},
		{"S0: the swap stands in", "Show S00E01 1080p [G]", swap, specialRun{}, requesterTV, swap, true, seasonVeto{}},
		{"S0: the whole specials season", "Show S00 1080p [G]", "", five, requesterTV, "", false, seasonVeto{}},
		{"S0: Radarr keeps its title", "Show S00E01 1080p [G]", "", specialRun{}, requesterMovies, "Show S00E01 1080p [G]", true, seasonVeto{}},
		{"S1: a whole season over files that may be one", season, swap, specialRun{}, requesterTV, season, true, seasonVeto{}},
		{"S1: a whole season over one episode, the swap stands in", season, swap, specialRun{}, requesterTV, swap, true, count},
		{"S1: a whole season over one episode, no swap", season, "", specialRun{}, requesterAny, "", false, count},
		{"S1: two whole seasons over one episode", "Show S01-S02 1080p [G]", "", specialRun{}, requesterTV, "", false, count},
		{"S1: a tokenless title over one episode", "[SubsPlease] Show (1080p) [ABCD1234]", "", specialRun{}, requesterTV, "[SubsPlease] Show (1080p) [ABCD1234]", true, count},
		{"S1: one episode over one episode", swap, "", specialRun{}, requesterTV, swap, true, count},
		{"S1: Radarr keeps a whole season", season, "", specialRun{}, requesterMovies, season, true, count},
		{"S2: one season over files naming two, the swap stands in", season, swap, specialRun{}, requesterTV, swap, true, seasons},
		{"S2: one season over files naming two, no swap", season, "", specialRun{}, requesterAny, "", false, seasons},
		{"S2: two whole seasons over files naming two", "Show S01-S02 1080p [G]", "", specialRun{}, requesterTV, "Show S01-S02 1080p [G]", true, seasons},
		{"S2: one episode over files naming two", swap, "", specialRun{}, requesterTV, swap, true, seasons},
		{"S2: Radarr keeps one season", season, "", specialRun{}, requesterMovies, season, true, seasons},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			res := &searchResult{agreed: tt.agreed, placed: tt.placed, veto: tt.veto}
			if got, served := testCheck(t).searchResultTitle(tt.tracker, res, tt.class); got != tt.want || served != tt.served {
				t.Errorf("searchResultTitle(%q) = (%q, %v), want (%q, %v)", tt.tracker, got, served, tt.want, tt.served)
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
