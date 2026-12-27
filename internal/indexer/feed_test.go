package indexer

import (
	"fmt"
	"maps"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/cplieger/seadex-scout/internal/payload"
	"github.com/cplieger/seadex-scout/internal/release"
	"github.com/cplieger/seadex-scout/internal/releasename/episode"
	"github.com/cplieger/seadex-scout/internal/seadex"
)

// kindOf types a fixture entry as a film or a series.
func kindOf(movie bool) MediaKind {
	if movie {
		return KindMovie
	}
	return KindSeries
}

// coveredEpisodes is the most episodes a raw file list's census can hold
// (payload.Episodes.Bound), the census rule spelled as one call for tests.
func coveredEpisodes(files []seadex.File) int {
	return payload.EpisodesOf(files).Bound()
}

// seasonVotes counts the census files whose path states season s.
func seasonVotes(files []seadex.File, s int) int {
	n := 0
	for _, f := range payload.EpisodesOf(files).Files() {
		if got, ok := f.Stated(); ok && got == s {
			n++
		}
	}
	return n
}

// TestSortFeedRetainsOverflow pins the journal feed's ordering + retention
// contract: items are sorted newest-first by first-seen time and NOTHING is
// evicted by count - the persisted journal is bounded by age alone
// (feedJournalMaxAge), so a burst of new curation larger than any old window
// persists in full and gets its RSS exposure (growJournal has already marked
// every identity seen, so a count-evicted item could never re-enter). Size
// caps apply only to the rendered view (applyPaging + maxItems, query.go).
func TestSortFeedRetainsOverflow(t *testing.T) {
	base := time.Date(2026, time.January, 1, 0, 0, 0, 0, time.UTC)
	const n = 302 // larger than the retired 300-item persisted cap
	items := make([]journalItem, n)
	for i := range items {
		items[i] = journalItem{GUID: strconv.Itoa(i), FirstSeen: base.Add(time.Duration(i) * time.Minute)}
	}
	got := sortFeed(items)
	if len(got) != n {
		t.Fatalf("sortFeed returned %d items, want all %d (overflow must persist, never be count-evicted)", len(got), n)
	}
	newest := base.Add(time.Duration(n-1) * time.Minute)
	if !got[0].FirstSeen.Equal(newest) {
		t.Errorf("got[0].FirstSeen = %v, want %v (newest first)", got[0].FirstSeen, newest)
	}
	if !got[len(got)-1].FirstSeen.Equal(base) {
		t.Errorf("got[last].FirstSeen = %v, want %v (the oldest item is retained, not dropped)", got[len(got)-1].FirstSeen, base)
	}
}

// TestStripExt pins the extension handling the title synthesis relies on: a
// known video extension is dropped (case-insensitively), while any other
// trailing dotted token stays (a release name is not a path).
func TestStripExt(t *testing.T) {
	tests := []struct{ in, want string }{
		{"Show - S01E01 (1080p) [G].mkv", "Show - S01E01 (1080p) [G]"},
		{"Show.MKV", "Show"},
		{"Show.webm", "Show"},
		{"Show.txt", "Show.txt"},
		{"Show v2.0", "Show v2.0"},
		{"noext", "noext"},
	}
	for _, tc := range tests {
		if got := payload.StripExt(tc.in); got != tc.want {
			t.Errorf("payload.StripExt(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}

// TestEntryURL pins the info-link contract: a positive AniList id yields the
// SeaDex entry page (under the canonical site base) and a zero/negative id
// yields no link at all. The URL rule belongs to seadex.EntryURL and is
// covered by internal/seadex/urls_test.go.
func TestEntryURL(t *testing.T) {
	if got := entryURL(154587); got != "https://seadex.moe/154587/" {
		t.Errorf("entryURL(154587) = %q, want the SeaDex entry page", got)
	}
	if got := entryURL(0); got != "" {
		t.Errorf("entryURL(0) = %q, want empty", got)
	}
	if got := entryURL(-3); got != "" {
		t.Errorf("entryURL(-3) = %q, want empty", got)
	}
}

// TestRepresentativeFileSkipsCreditlessForAbsolute pins the absolute-numbered
// fallback of the title source pick: with no SxxExx file present, a leading
// creditless extra (NCED) is skipped in favour of a real absolute-numbered
// episode, so the pack's collapsed title derives from an episode, not an extra.
func TestRepresentativeFileSkipsCreditlessForAbsolute(t *testing.T) {
	files := []seadex.File{
		{Name: "[Grp] Show - NCED (1080p).mkv"},
		{Name: "[Grp] Show - 07 (1080p).mkv"},
		{Name: "[Grp] Show - 08 (1080p).mkv"},
	}
	if got := representativeFile(files); got != "[Grp] Show - 07 (1080p).mkv" {
		t.Errorf("representativeFile = %q, want the first absolute-numbered episode", got)
	}
	if got := derivedTitle(&seadex.Torrent{Files: files}, &EntryInfo{TvdbID: routedTvdbID}, true); got != "[Grp] Show (1080p)" {
		t.Errorf("derivedTitle = %q, want %q (collapsed from the episode, not the NCED)", got, "[Grp] Show (1080p)")
	}
}

// TestFilmFileTitleTrimsEverySeparator: a part number between tab-separated
// words is dropped with its separators, and the revision is then placed in
// the title that is returned, so no offset runs past it.
func TestFilmFileTitleTrimsEverySeparator(t *testing.T) {
	tor := &seadex.Torrent{Files: []seadex.File{{Name: "Film\tS01E01.mkv"}, {Name: "Film\tS01E02v2.mkv"}}}
	if got := filmFileTitle(tor); got != "Film" {
		t.Errorf("filmFileTitle = %q, want %q", got, "Film")
	}
}

// TestRepresentativeFileSkipsABatchDirectorysToken: a file whose only token
// is on a directory other files share is no episode file, so the first file
// naming its own number represents the release.
func TestRepresentativeFileSkipsABatchDirectorysToken(t *testing.T) {
	files := []seadex.File{
		{Name: "Show S01E01-E12/Extras/Part C (1080p).mkv", Length: 1 << 30},
		{Name: "Show S01E01-E12/Show - 01 (1080p).mkv", Length: 1 << 30},
		{Name: "Show S01E01-E12/Show - 02 (1080p).mkv", Length: 1 << 30},
	}
	if got := representativeFile(files); got != files[1].Name {
		t.Errorf("representativeFile = %q, want %q", got, files[1].Name)
	}
}

// TestFeedSynthesisIgnoresSubHalfSizeSample pins the census's sample guard: a
// first-listed, episode-shaped sample clip must neither headline the title nor
// count as an episode, so the feed cannot disagree with the same torrent's
// finding or report row. The guard is payload's type gate reading the "Sample"
// marker in the NAME, not the census size floor: a sample's size ratio to its
// payload overlaps the ratio between two real episodes of unequal length, so
// the floor deliberately admits it.
func TestFeedSynthesisIgnoresSubHalfSizeSample(t *testing.T) {
	const gib = 1 << 30
	files := []seadex.File{
		{Name: "Show S01E00 Sample [480p].mkv", Length: 200 << 20},
		{Name: "Show S01E01 [1080p].mkv", Length: gib},
	}
	if got := representativeFile(files); got != files[1].Name {
		t.Errorf("representativeFile = %q, want the real payload file %q", got, files[1].Name)
	}
	if got := coveredEpisodes(files); got != 1 {
		t.Errorf("coveredEpisodes = %d, want 1 (the sample is not payload evidence)", got)
	}
	if isPack(&seadex.Torrent{Files: files}) {
		t.Error("isPack = true, want false (one real episode plus a sample is not a pack)")
	}
	if got := derivedTitle(&seadex.Torrent{Files: files}, &EntryInfo{TvdbID: routedTvdbID}, true); got != "Show S01E01 [1080p]" {
		t.Errorf("derivedTitle = %q, want the title derived from the real episode", got)
	}
}

// TestFeedSynthesisCollapsesMixedLengthPack pins that a real season pack whose premiere
// runs double length (or that bundles the franchise movie) still counts every episode
// and collapses to the season label. A max-anchored payload floor drops the regular
// episodes below half the longest file, so coveredEpisodes returns 1, isPack goes false,
// and the whole pack is served as "Show S01E01" - which Sonarr grabs as a single
// episode, without the FullSeason ranking a pack earns. The inverse of the contract that
// only a single-episode torrent keeps its SxxExx.
func TestFeedSynthesisCollapsesMixedLengthPack(t *testing.T) {
	const gib = 1 << 30
	episodes := func(from, to int, size int64) []seadex.File {
		out := make([]seadex.File, 0, to-from+1)
		for e := from; e <= to; e++ {
			out = append(out, seadex.File{Name: fmt.Sprintf("Show S01E%02d [1080p].mkv", e), Length: size})
		}
		return out
	}
	tests := map[string]struct {
		files    []seadex.File
		wantEps  int
		wantSeen int
	}{
		"double-length premiere": {
			files:    append(episodes(1, 1, 5*gib/2), episodes(2, 12, 6*gib/5)...),
			wantEps:  12,
			wantSeen: 12,
		},
		"bundled franchise movie": {
			// The movie carries no episode token, so it is not counted as an
			// episode - but it must not evict the episodes that are.
			files:    append([]seadex.File{{Name: "Show Movie [1080p].mkv", Length: 4 * gib}}, episodes(1, 12, 6*gib/5)...),
			wantEps:  12,
			wantSeen: 12,
		},
		"two-episode pack with a 4x finale": {
			// The two-file shape no size floor could judge: the midpoint anchor
			// kept the shorter episode only while the longer stayed within ~3x
			// of it, so this pack read as
			// ONE episode and was served under that episode's own SxxExx
			// marker. The lower-middle anchor counts both.
			files:    append(episodes(1, 1, gib), episodes(2, 2, 4*gib)...),
			wantEps:  2,
			wantSeen: 2,
		},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			tor := &seadex.Torrent{Files: tt.files}
			if got := coveredEpisodes(tt.files); got != tt.wantEps {
				t.Errorf("coveredEpisodes = %d, want %d (a shorter episode is still an episode)", got, tt.wantEps)
			}
			if !isPack(tor) {
				t.Error("isPack = false, want true (a multi-episode season pack)")
			}
			if got := seasonVotes(tt.files, 1); got != tt.wantSeen {
				t.Errorf("season 1 votes = %d, want %d", got, tt.wantSeen)
			}
			if got, want := derivedTitle(tor, &EntryInfo{TvdbID: routedTvdbID, Title: "Show", Season: 1, SeasonKnown: true}, true), "Show S01 [1080p]"; got != want {
				t.Errorf("derivedTitle = %q, want %q (the pack must collapse to the season)", got, want)
			}
		})
	}
}

// TestCoveredEpisodesCountsExtensionAbuttingAbsoluteForm pins that the
// absolute-episode fallback fires when the episode number abuts the file
// extension ("Show - 07.mkv"): the tokens are matched against the
// extension-stripped name, so a two-episode torrent counts 2 episodes and its
// title collapses instead of reading as a single episode 7.
func TestCoveredEpisodesCountsExtensionAbuttingAbsoluteForm(t *testing.T) {
	files := []seadex.File{{Name: "Show - 07.mkv"}, {Name: "Show - 08.mkv"}}
	if got := coveredEpisodes(files); got != 2 {
		t.Errorf("coveredEpisodes = %d, want 2 (absolute form abutting the extension)", got)
	}
	if got := derivedTitle(&seadex.Torrent{Files: files}, &EntryInfo{TvdbID: routedTvdbID}, true); got != "Show" {
		t.Errorf("derivedTitle = %q, want %q (two-episode pack collapses)", got, "Show")
	}
}

func TestDerivedTitleKeepsABracketGluedToTheNumber(t *testing.T) {
	for _, tc := range []struct{ first, second, want string }{
		{
			first:  "[neko-raws]The Rolling Girls - 01[BD][1080p][Hi10p][FLAC].mkv",
			second: "[neko-raws]The Rolling Girls - 02[BD][1080p][Hi10p][FLAC].mkv",
			want:   "[neko-raws]The Rolling Girls S01 [BD][1080p][Hi10p][FLAC]",
		},
		{
			first:  "[Final8]Isekai no Seikishi Monogatari - 12(BD 10-bit 1920x1080 x264 FLAC)[E99DF87E].mkv",
			second: "[Final8]Isekai no Seikishi Monogatari - 13(BD 10-bit 1920x1080 x264 FLAC)[0F1E2D3C].mkv",
			want:   "[Final8]Isekai no Seikishi Monogatari S01 (BD 10-bit 1920x1080 x264 FLAC)[E99DF87E]",
		},
	} {
		files := []seadex.File{{Name: tc.first, Length: 1 << 30}, {Name: tc.second, Length: 1 << 30}}
		if got := coveredEpisodes(files); got != 2 {
			t.Errorf("coveredEpisodes(%q) = %d, want 2", tc.first, got)
		}
		if got := derivedTitle(&seadex.Torrent{Files: files}, &EntryInfo{TvdbID: routedTvdbID, Season: 1, SeasonKnown: true}, true); got != tc.want {
			t.Errorf("derivedTitle = %q, want %q", got, tc.want)
		}
	}
	files := []seadex.File{{Name: "[G]Show - 01[BD].mkv", Length: 1 << 30}, {Name: "[G]Show - 02[BD].mkv", Length: 1 << 30}}
	if got := derivedTitle(&seadex.Torrent{Files: files}, &EntryInfo{TvdbID: routedTvdbID}, true); got != "[G]Show [BD]" {
		t.Errorf("derivedTitle with no season = %q, want %q", got, "[G]Show [BD]")
	}
	const single = "[G] Show - 05v2[BD]"
	if got := derivedTitle(&seadex.Torrent{Files: []seadex.File{{Name: single + ".mkv", Length: 1 << 30}}}, &EntryInfo{TvdbID: routedTvdbID}, true); got != single {
		t.Errorf("derivedTitle(one episode) = %q, want the name with its number %q", got, single)
	}
}

// A glued pack reaches RSS under its season, its revision inserted after the
// label. The revision is spaced: release.ParseRevision reads none glued to a
// bracket.
func TestAGluedPackIsServedOnRSS(t *testing.T) {
	tor := seadex.Torrent{ReleaseGroup: "neko-raws", Files: []seadex.File{
		{Name: "[neko-raws]Show - 01[BD][1080p].mkv", Length: 1 << 30},
		{Name: "[neko-raws]Show - 02v2 [BD][1080p].mkv", Length: 1 << 30},
	}}
	for _, tc := range []struct {
		meta EntryInfo
		want string
	}{
		{EntryInfo{TvdbID: routedTvdbID, Season: 1, SeasonKnown: true}, "[neko-raws]Show S01 [v2] [BD][1080p]"},
		{EntryInfo{TvdbID: routedTvdbID, Title: "Show", Season: 1, SeasonKnown: true}, "Show S01 [v2] 1080p BluRay [neko-raws]"},
	} {
		if got := synthesizeTitle(&tor, &tc.meta, true); got != tc.want {
			t.Errorf("RSS title for show title %q = %q, want %q", tc.meta.Title, got, tc.want)
		}
	}
}

func TestFilmFileTitleKeepsABracketGluedToThePartNumber(t *testing.T) {
	tor := &seadex.Torrent{Files: []seadex.File{{Name: "Movie - 01[BD].mkv", Length: 1 << 30}, {Name: "Movie - 02[BD].mkv", Length: 1 << 30}}}
	if got := filmFileTitle(tor); got != "Movie [BD]" {
		t.Errorf("filmFileTitle = %q, want %q", got, "Movie [BD]")
	}
}

// TestCoveredEpisodesRecognizesUnderscoreAbsolutePacks pins the
// underscore-delimited absolute-order form ("_Show_-_01_"): such packs were
// previously unrecognized (the regex matched only the space-dash form), so a
// whole batch read as its first episode. The tokens must count per episode and
// the pack must collapse.
func TestCoveredEpisodesRecognizesUnderscoreAbsolutePacks(t *testing.T) {
	files := []seadex.File{
		{Name: "[Grp]_Show_-_01_(1080p).mkv"},
		{Name: "[Grp]_Show_-_02_(1080p).mkv"},
	}
	if got := coveredEpisodes(files); got != 2 {
		t.Errorf("coveredEpisodes = %d, want 2 (underscore-delimited absolute episodes)", got)
	}
	if !isPack(&seadex.Torrent{Files: files}) {
		t.Error("isPack = false, want true (an underscore-named absolute-order pack is a pack)")
	}
	// The synthesized-title path labels the pack from the show title; with a
	// known title the underscore pack gets a clean assembled title instead of
	// the first file's name.
	got := synthesizeTitle(&seadex.Torrent{Files: files, ReleaseGroup: "Grp"}, &EntryInfo{TvdbID: routedTvdbID, Title: "Show", Season: 1, SeasonKnown: true}, true)
	if want := "Show S01 1080p [Grp]"; got != want {
		t.Errorf("synthesizeTitle(underscore pack) = %q, want %q", got, want)
	}
}

// TestRepresentativeFileSkipsEpisodeNamedSidecar pins the media-file guard in
// representativeFile: an episode-named subtitle sidecar listed before the
// matching video must not become the title source, so the synthesized feed
// title derives from the media file, not a .ass name.
func TestRepresentativeFileSkipsEpisodeNamedSidecar(t *testing.T) {
	files := []seadex.File{
		{Name: "Show - S01E01 (1080p) [Grp].ass"},
		{Name: "Show - S01E01 (1080p) [Grp].mkv"},
	}
	if got := representativeFile(files); got != files[1].Name {
		t.Errorf("representativeFile = %q, want media file %q", got, files[1].Name)
	}
	if got := derivedTitle(&seadex.Torrent{Files: files}, &EntryInfo{TvdbID: routedTvdbID}, true); got != "Show - S01E01 (1080p) [Grp]" {
		t.Errorf("derivedTitle = %q, want title derived from the media file", got)
	}
}

// TestPackSeason pins the pack season resolution from the FULL file-list span:
// the one real season, over a leading special too; a specials-only pack is
// S00; files naming several real seasons name none (a multi-season pack has
// no token); and an absolute-numbered pack has no season evidence.
func TestPackSeason(t *testing.T) {
	tests := []struct {
		name      string
		files     []seadex.File
		want      int
		wantOK    bool
		wantNamed bool
	}{
		{
			name: "the real season wins over a leading special",
			files: []seadex.File{
				{Name: "Show - S00E01 (1080p).mkv"},
				{Name: "Show - S01E01 (1080p).mkv"},
				{Name: "Show - S01E02 (1080p).mkv"},
			},
			want: 1, wantOK: true, wantNamed: true,
		},
		{
			name: "two real seasons name no season",
			files: []seadex.File{
				{Name: "Show - S02E01.mkv"},
				{Name: "Show - S01E01.mkv"},
				{Name: "Show - S01E02.mkv"},
			},
			wantNamed: true,
		},
		{
			name: "three real seasons and a special name no season",
			files: []seadex.File{
				{Name: "Show - S00E01.mkv"},
				{Name: "Show - S03E01.mkv"},
				{Name: "Show - S01E01.mkv"},
				{Name: "Show - S02E01.mkv"},
			},
			wantNamed: true,
		},
		{
			name: "specials-only pack is S00",
			files: []seadex.File{
				{Name: "Show - S00E01.mkv"},
				{Name: "Show - S00E02.mkv"},
			},
			want: 0, wantOK: true, wantNamed: true,
		},
		{
			name: "absolute-numbered pack carries no season evidence",
			files: []seadex.File{
				{Name: "[Grp] Show - 07 (1080p).mkv"},
				{Name: "[Grp] Show - 08 (1080p).mkv"},
			},
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got, ok, named := packSeason(tc.files)
			if got != tc.want || ok != tc.wantOK || named != tc.wantNamed {
				t.Errorf("packSeason = (%d, %v, %v), want (%d, %v, %v)", got, ok, named, tc.want, tc.wantOK, tc.wantNamed)
			}
		})
	}
}

// absolutePack builds a tokenless absolute-numbered pack spanning episodes
// first..last in the fansub "- NNNN" form.
func absolutePack(first, last int) *seadex.Torrent {
	var files []seadex.File
	for n := first; n <= last; n++ {
		files = append(files, seadex.File{Name: fmt.Sprintf("[Grp] One Piece - %04d (1080p).mkv", n)})
	}
	return &seadex.Torrent{Files: files}
}

// rotatedAbsolutePack builds the same pack with its highest-numbered file
// listed FIRST, the order the live catalogue records for a fifth of its
// multi-file absolute-numbered releases.
func rotatedAbsolutePack(first, last int) *seadex.Torrent {
	t := absolutePack(first, last)
	t.Files = append(t.Files[len(t.Files)-1:], t.Files[:len(t.Files)-1]...)
	return t
}

// onePieceSeasons is the tail of One Piece's real season ranges: S21
// 892-1085, S22 1086-1155, S23 1156-1168.
var onePieceSeasons = []SeasonRange{
	{Season: 21, First: 892, Last: 1085},
	{Season: 22, First: 1086, Last: 1155},
	{Season: 23, First: 1156, Last: 1168},
}

// TestPackSeasonNumberRangeBranch pins, through packSeasonNumber, the third
// source of a pack's season token and both rules over it. Rule one: a file
// carrying BOTH a season token and an absolute number a range contains is
// placed by the token. Rule two: a file with only an absolute number is
// placed by the one range holding it, and a pack gains a season only when
// every census file is placed in that one season. The resolved season still
// outvotes both files and ranges. A numbered special supplies no season's
// count, so a specials pack, or one episode beside a special, gets none.
func TestPackSeasonNumberRangeBranch(t *testing.T) {
	tests := []struct {
		name   string
		t      *seadex.Torrent
		meta   EntryInfo
		want   string
		wantOK bool
	}{
		{name: "rule one: a file token outvotes the ranges", t: &seadex.Torrent{Files: []seadex.File{
			{Name: "Show - S08E01 - 130.mkv"}, {Name: "Show - S08E02 - 131.mkv"},
		}}, meta: EntryInfo{TvdbID: routedTvdbID, Seasons: []SeasonRange{{Season: 1, First: 1, Last: 200}}}, want: "S08", wantOK: true},
		{name: "rule two: inside one bounded range", t: absolutePack(1090, 1100), meta: EntryInfo{TvdbID: routedTvdbID, Seasons: onePieceSeasons}, want: "S22", wantOK: true},
		{name: "rule two: straddling two ranges", t: absolutePack(1150, 1160), meta: EntryInfo{TvdbID: routedTvdbID, Seasons: onePieceSeasons}},
		{name: "rule two: filling a bounded range end to end", t: absolutePack(1086, 1155), meta: EntryInfo{TvdbID: routedTvdbID, Seasons: onePieceSeasons}, want: "S22", wantOK: true},
		{name: "rule two: inside the last range", t: absolutePack(1160, 1168), meta: EntryInfo{TvdbID: routedTvdbID, Seasons: onePieceSeasons}, want: "S23", wantOK: true},
		{name: "rule two: running past the last range", t: absolutePack(1160, 1170), meta: EntryInfo{TvdbID: routedTvdbID, Seasons: onePieceSeasons}},
		{name: "rule two: starting before a range", t: absolutePack(1080, 1090), meta: EntryInfo{TvdbID: routedTvdbID, Seasons: onePieceSeasons}},
		// The span is the LOWEST and highest episode the files carry, not the first
		// and last listed: a floor taken in list order puts this pack inside S22.
		{name: "rule two: starting before a range, files out of order", t: rotatedAbsolutePack(1080, 1090), meta: EntryInfo{TvdbID: routedTvdbID, Seasons: onePieceSeasons}},
		{name: "rule two: spanning two bounded ranges", t: absolutePack(1080, 1090), meta: EntryInfo{TvdbID: routedTvdbID, Seasons: onePieceSeasons[:2]}},
		// An entry episode landing on two seasons sits in a range of each; the
		// label names one season or none.
		{name: "rule two: two ranges both claim the span", t: absolutePack(120, 130), meta: EntryInfo{TvdbID: routedTvdbID, Seasons: []SeasonRange{
			{Season: 1, First: 1, Last: 200}, {Season: 2, First: 100, Last: 300},
		}}},
		{name: "no ranges, no token", t: absolutePack(1090, 1100), meta: EntryInfo{}},
		// Every census file must be placed in the one season: the file token
		// places its own file only, and the ranges the absolute-numbered ones.
		{name: "an absolute pair in season 1 beside one season 2 file", t: &seadex.Torrent{Files: []seadex.File{
			{Name: "Show - 01 (1080p).mkv"}, {Name: "Show - 02 (1080p).mkv"}, {Name: "Show S02E01 (1080p).mkv"},
		}}, meta: EntryInfo{TvdbID: routedTvdbID, Seasons: []SeasonRange{{Season: 1, First: 1, Last: 12}, {Season: 2, First: 13, Last: 24}}}},
		{name: "an absolute pair the ranges place beside a season 1 file", t: &seadex.Torrent{Files: []seadex.File{
			{Name: "Show - 01 (1080p).mkv"}, {Name: "Show - 02 (1080p).mkv"}, {Name: "Show S01E03 (1080p).mkv"},
		}}, meta: EntryInfo{TvdbID: routedTvdbID, Seasons: []SeasonRange{{Season: 1, First: 1, Last: 12}, {Season: 2, First: 13, Last: 24}}}, want: "S01", wantOK: true},
		{name: "a season 1 file beside absolute files no range places", t: &seadex.Torrent{Files: []seadex.File{
			{Name: "Show - 01 (1080p).mkv"}, {Name: "Show S01E02 (1080p).mkv"},
		}}, meta: EntryInfo{TvdbID: routedTvdbID}},
		{name: "a season 0 file abstains beside season 1 files", t: &seadex.Torrent{Files: []seadex.File{
			{Name: "Show S01E01 (1080p).mkv"}, {Name: "Show S01E02 (1080p).mkv"}, {Name: "Show S00E01 (1080p).mkv"},
		}}, meta: EntryInfo{TvdbID: routedTvdbID}, want: "S01", wantOK: true},
		{name: "a specials pack", t: &seadex.Torrent{Files: []seadex.File{
			{Name: "Show S00E01 (1080p).mkv"}, {Name: "Show S00E02 (1080p).mkv"},
		}}, meta: EntryInfo{TvdbID: routedTvdbID}},
		{name: "one episode beside a numbered special", t: &seadex.Torrent{Files: []seadex.File{
			{Name: "Show S01E05 (1080p).mkv"}, {Name: "Show S00E02 (1080p).mkv"},
		}}, meta: EntryInfo{TvdbID: routedTvdbID}},
		{name: "one episode beside a numbered special, a resolved season", t: &seadex.Torrent{Files: []seadex.File{
			{Name: "Show S01E05 (1080p).mkv"}, {Name: "Show S00E02 (1080p).mkv"},
		}}, meta: EntryInfo{TvdbID: routedTvdbID, Season: 1, SeasonKnown: true}},
		{name: "a batch directory's season places an unnumbered file", t: &seadex.Torrent{Files: []seadex.File{
			{Name: "Show S01E01-E12/Show - 01 (1080p).mkv", Length: 1 << 30},
			{Name: "Show S01E01-E12/Show - 02 (1080p).mkv", Length: 1 << 30},
			{Name: "Show S01E01-E12/Part C (1080p).mkv", Length: 1 << 30},
		}}, meta: EntryInfo{TvdbID: routedTvdbID, Seasons: []SeasonRange{{Season: 1, First: 1, Last: 12}}}, want: "S01", wantOK: true},
		{name: "a batch directory's season places a file two levels down", t: &seadex.Torrent{Files: []seadex.File{
			{Name: "Show S01E01-E12/Disc 1/Show - 01 (1080p).mkv", Length: 1 << 30},
			{Name: "Show S01E01-E12/Disc 1/Show - 02 (1080p).mkv", Length: 1 << 30},
			{Name: "Show S01E01-E12/Disc 2/Encode/Part C (1080p).mkv", Length: 1 << 30},
		}}, meta: EntryInfo{TvdbID: routedTvdbID, Seasons: []SeasonRange{{Season: 1, First: 1, Last: 12}}}, want: "S01", wantOK: true},
		{name: "a split episode's folder under a resolved season", t: &seadex.Torrent{Files: []seadex.File{
			{Name: "Show - S01E05 (1080p) [G]/Part A.mkv", Length: 1 << 30},
			{Name: "Show - S01E05 (1080p) [G]/Part B.mkv", Length: 1 << 30},
		}}, meta: EntryInfo{TvdbID: routedTvdbID, Season: 1, SeasonKnown: true}},
		{name: "numbered folders under a batch folder, under a resolved season", t: &seadex.Torrent{Files: []seadex.File{
			{Name: "Show S01E01-E12/Show - 01 (1080p)/01.mkv", Length: 1 << 30},
			{Name: "Show S01E01-E12/Show - 02 (1080p)/02.mkv", Length: 1 << 30},
		}}, meta: EntryInfo{TvdbID: routedTvdbID, Season: 1, SeasonKnown: true}, want: "S01", wantOK: true},
		{name: "numbered folders under a batch folder, placed by the ranges", t: &seadex.Torrent{Files: []seadex.File{
			{Name: "Show S01E01-E12/Show - 01 (1080p)/01.mkv", Length: 1 << 30},
			{Name: "Show S01E01-E12/Show - 02 (1080p)/02.mkv", Length: 1 << 30},
		}}, meta: EntryInfo{TvdbID: routedTvdbID, Seasons: []SeasonRange{{Season: 1, First: 1, Last: 12}}}, want: "S01", wantOK: true},
		{name: "numbered folders under a batch folder naming another season", t: &seadex.Torrent{Files: []seadex.File{
			{Name: "Show S02E01-E12/Show - 01 (1080p)/video.mkv", Length: 1 << 30},
			{Name: "Show S02E01-E12/Show - 02 (1080p)/video.mkv", Length: 1 << 30},
		}}, meta: EntryInfo{TvdbID: routedTvdbID, Seasons: []SeasonRange{{Season: 1, First: 1, Last: 12}, {Season: 2, First: 13, Last: 24}}}},
		{name: "a resolved season outvotes a shared folder's season", t: &seadex.Torrent{Files: []seadex.File{
			{Name: "Show S02E01-E12/Show - 01 (1080p)/01.mkv", Length: 1 << 30},
			{Name: "Show S02E01-E12/Show - 02 (1080p)/02.mkv", Length: 1 << 30},
		}}, meta: EntryInfo{TvdbID: routedTvdbID, Season: 1, SeasonKnown: true}, want: "S01", wantOK: true},
		{name: "a specials batch folder over numbered folders", t: &seadex.Torrent{Files: []seadex.File{
			{Name: "Show S00E01-E02/Show - 01 (1080p)/video.mkv", Length: 1 << 30},
			{Name: "Show S00E01-E02/Show - 02 (1080p)/video.mkv", Length: 1 << 30},
		}}, meta: EntryInfo{TvdbID: routedTvdbID, Seasons: []SeasonRange{{Season: 1, First: 1, Last: 12}}}},
		{name: "a special's own name beside absolute files the ranges place", t: &seadex.Torrent{Files: []seadex.File{
			{Name: "Show - 13 (1080p).mkv", Length: 1 << 30},
			{Name: "Show - 14 (1080p).mkv", Length: 1 << 30},
			{Name: "Show S00E01 (1080p).mkv", Length: 1 << 30},
		}}, meta: EntryInfo{TvdbID: routedTvdbID, Seasons: []SeasonRange{{Season: 1, First: 1, Last: 12}, {Season: 2, First: 13, Last: 24}}}, want: "S02", wantOK: true},
		{name: "per-episode directories place their files", t: &seadex.Torrent{Files: []seadex.File{
			{Name: "Show - S01E01 (1080p)/video.mkv", Length: 1 << 30},
			{Name: "Show - S01E02 (1080p)/video.mkv", Length: 1 << 30},
		}}, meta: EntryInfo{TvdbID: routedTvdbID}, want: "S01", wantOK: true},
		{name: "a full-size file no number places, beside an absolute pack", t: &seadex.Torrent{Files: []seadex.File{
			{Name: "Show - 01 (1080p).mkv", Length: 1 << 30},
			{Name: "Show - 02 (1080p).mkv", Length: 1 << 30},
			{Name: "Show Special (1080p).mkv", Length: 1 << 30},
		}}, meta: EntryInfo{TvdbID: routedTvdbID, Seasons: []SeasonRange{{Season: 1, First: 1, Last: 12}}}},
		{name: "resolved season outvotes files and ranges", t: &seadex.Torrent{Files: []seadex.File{
			{Name: "Show - S08E01.mkv"}, {Name: "Show - S08E02.mkv"},
		}}, meta: EntryInfo{TvdbID: routedTvdbID, Season: 3, SeasonKnown: true, Seasons: onePieceSeasons}, want: "S03", wantOK: true},
		{name: "resolved season outvotes ranges on a tokenless pack", t: absolutePack(1090, 1100), meta: EntryInfo{TvdbID: routedTvdbID, Season: 3, SeasonKnown: true, Seasons: onePieceSeasons}, want: "S03", wantOK: true},
		// Files naming two real seasons are a multi-season pack: no range labels
		// it, even one that contains its absolute numbers.
		{name: "two file seasons outvote a containing range", t: &seadex.Torrent{Files: []seadex.File{
			{Name: "Show - S01E12 - 12.mkv"}, {Name: "Show - S02E01 - 13.mkv"},
		}}, meta: EntryInfo{TvdbID: routedTvdbID, Seasons: []SeasonRange{{Season: 1, First: 1, Last: 200}}}},
		// Nor does a resolved season: Sonarr would take the whole
		// batch as the season the token names.
		{name: "two file seasons outvote a resolved season", t: &seadex.Torrent{Files: []seadex.File{
			{Name: "Show - S01E12.mkv"}, {Name: "Show - S02E01.mkv"},
		}}, meta: EntryInfo{TvdbID: routedTvdbID, Season: 1, SeasonKnown: true}},
		// Numbering that restarts (two seasons numbered alike, or an extra
		// numbered like an episode) labels nothing, a resolved season included.
		{name: "two seasons numbered alike under a resolved season", t: &seadex.Torrent{Files: []seadex.File{
			{Name: "Show - S01E01 (BD).mkv", Length: 1 << 30},
			{Name: "Show Flat - S01E01 v2 (BD).mkv", Length: 1 << 30},
			{Name: "Show - S01E02 (BD).mkv", Length: 1 << 30},
			{Name: "Show Flat - S01E02 v2 (BD).mkv", Length: 1 << 30},
		}}, meta: EntryInfo{TvdbID: routedTvdbID, Season: 1, SeasonKnown: true}},
		{name: "an extra numbered like an episode, by the ranges", t: &seadex.Torrent{Files: []seadex.File{
			{Name: "Show - 01 (1080p).mkv", Length: 1 << 30}, {Name: "Show - 02 (1080p).mkv", Length: 1 << 30}, {Name: "OVA - 01 (1080p).mkv", Length: 1 << 30},
		}}, meta: EntryInfo{TvdbID: routedTvdbID, Seasons: []SeasonRange{{Season: 1, First: 1, Last: 12}}}},
		// A specials folder's numbers abstain beside the season files that own
		// their numbers.
		{name: "a specials subfolder beside a season", t: &seadex.Torrent{Files: []seadex.File{
			{Name: "Show S01E01 (1080p).mkv", Length: 1 << 30},
			{Name: "Show S01E02 (1080p).mkv", Length: 1 << 30},
			{Name: "Specials S00E01-E02/Show Special - 01 (1080p)/video.mkv", Length: 1 << 30},
			{Name: "Specials S00E01-E02/Show Special - 02 (1080p)/video.mkv", Length: 1 << 30},
		}}, meta: EntryInfo{TvdbID: routedTvdbID, Seasons: []SeasonRange{{Season: 1, First: 1, Last: 12}, {Season: 2, First: 13, Last: 24}}}, want: "S01", wantOK: true},
		// A cour-local number two ranges hold places nothing, its folder's
		// season included.
		{name: "a folder's season over a number two ranges hold", t: &seadex.Torrent{Files: []seadex.File{
			{Name: "Show S02E01-E12/Show - 01 (1080p).mkv", Length: 1 << 30}, {Name: "Show S02E01-E12/Show - 02 (1080p).mkv", Length: 1 << 30},
		}}, meta: EntryInfo{TvdbID: routedTvdbID, Seasons: []SeasonRange{{Season: 1, First: 1, Last: 12}, {Season: 3, First: 1, Last: 2}}}},
		// A known limit (fail-closed): an extras folder's season is a stated
		// season, so it refuses the label beside another season's files.
		{name: "an extras folder's season beside a season", t: &seadex.Torrent{Files: []seadex.File{
			{Name: "Show S01E01 (1080p).mkv", Length: 1 << 30},
			{Name: "Show S01E02 (1080p).mkv", Length: 1 << 30},
			{Name: "Extras S02E01-E02/Bonus - 01 (1080p).mkv", Length: 1 << 30},
			{Name: "Extras S02E01-E02/Bonus - 02 (1080p).mkv", Length: 1 << 30},
		}}, meta: EntryInfo{TvdbID: routedTvdbID, Season: 1, SeasonKnown: true}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			s, ok := packSeasonNumber(tc.t, &tc.meta)
			got := ""
			if ok {
				got = renderToken(wanted{kind: wantSeason, season: s})
			}
			if got != tc.want || ok != tc.wantOK {
				t.Errorf("packSeasonNumber labels %q (%v), want %q (%v)", got, ok, tc.want, tc.wantOK)
			}
		})
	}
}

// TestPackSeasonLabelIsPerTorrentNotPerEntry pins why EntryInfo carries the
// RANGES and not a season: the three measured entries whose packs gain a token
// need 6, 8 and 2 DISTINCT seasons across their tokenless packs, so one season
// per entry would mislabel most of them. Each entry's packs, one per range,
// must render one distinct label per range - a per-entry scalar renders one.
func TestPackSeasonLabelIsPerTorrentNotPerEntry(t *testing.T) {
	// One bounded range per season, 100 episodes each, so a pack inside each is
	// unambiguous.
	ranges := func(n int) []SeasonRange {
		out := make([]SeasonRange, 0, n)
		for s := 1; s <= n; s++ {
			out = append(out, SeasonRange{Season: s, First: (s-1)*100 + 1, Last: s * 100})
		}
		return out
	}
	for _, seasons := range []int{6, 8, 2} {
		meta := EntryInfo{TvdbID: routedTvdbID, Title: "Show", Seasons: ranges(seasons)}
		labels := make(map[string]struct{})
		for _, r := range meta.Seasons {
			pack := absolutePack(r.First+10, r.First+20)
			assembled := synthesizeTitle(pack, &meta, true)
			derived := derivedTitle(pack, &meta, true)
			want := renderToken(wanted{kind: wantSeason, season: r.Season})
			if !strings.Contains(assembled, " "+want+" ") || !strings.Contains(derived, " "+want+" ") {
				t.Errorf("%d seasons, pack in S%02d: synthesizeTitle = %q, derivedTitle = %q, want both to carry %s", seasons, r.Season, assembled, derived, want)
			}
			labels[assembled] = struct{}{}
		}
		if len(labels) != seasons {
			t.Errorf("%d ranges rendered %d distinct labels %v, want %d (a per-entry scalar renders one)", seasons, len(labels), labels, seasons)
		}
	}
}

// TestDerivedTitleMixedSeasonPackLabelsRealSeason pins the S00+S01 fix on the
// file-name-derived path: a pack bundling an S00 special with S01 episodes
// must label S01 (the one REAL season its whole file list names), not the
// S00 its representative (first) file happens to carry.
func TestDerivedTitleMixedSeasonPackLabelsRealSeason(t *testing.T) {
	files := []seadex.File{
		{Name: "Show - S00E01 (1080p) [Grp].mkv"},
		{Name: "Show - S01E01 (1080p) [Grp].mkv"},
		{Name: "Show - S01E02 (1080p) [Grp].mkv"},
	}
	if got, want := derivedTitle(&seadex.Torrent{Files: files}, &EntryInfo{TvdbID: routedTvdbID}, true), "Show - S01 (1080p) [Grp]"; got != want {
		t.Errorf("derivedTitle(S00+S01 pack) = %q, want %q (labeled by its one real season)", got, want)
	}
}

// TestSynthesizeTitle pins the assembled-title shapes: show title + season/
// episode marker + the real flags (resolution from file names, Dual Audio from
// the structured flag, the release group bracketed), a movie as
// "{Title} ({Year})", and the file-name derivation as the no-title fallback.
func TestSynthesizeTitle(t *testing.T) {
	packFiles := []seadex.File{
		{Name: "Frieren Beyond Journey's End - S01E07 (BD Remux 1080p) [PMR].mkv"},
		{Name: "Frieren Beyond Journey's End - S01E08 (BD Remux 1080p) [PMR].mkv"},
	}
	tests := []struct {
		name string
		want string
		t    seadex.Torrent
		meta EntryInfo
	}{
		{
			name: "season pack labels the mapped season with flags",
			t:    seadex.Torrent{Files: packFiles, ReleaseGroup: "PMR", DualAudio: true},
			meta: EntryInfo{TvdbID: routedTvdbID, Title: "Frieren: Beyond Journey's End", Season: 1, SeasonKnown: true},
			want: "Frieren: Beyond Journey's End S01 1080p BluRay Remux Dual Audio [PMR]",
		},
		{
			name: "pack without a mapped season labels the file-derived season",
			t:    seadex.Torrent{Files: packFiles, ReleaseGroup: "PMR"},
			meta: EntryInfo{TvdbID: routedTvdbID, Title: "Frieren"},
			want: "Frieren S01 1080p BluRay Remux [PMR]",
		},
		{
			name: "mixed S00+S01 pack labels its one real season",
			t: seadex.Torrent{Files: []seadex.File{
				{Name: "Show - S00E01 (1080p).mkv"},
				{Name: "Show - S01E01 (1080p).mkv"},
				{Name: "Show - S01E02 (1080p).mkv"},
			}, ReleaseGroup: "Grp"},
			meta: EntryInfo{TvdbID: routedTvdbID, Title: "Show"},
			want: "Show S01 1080p [Grp]",
		},
		{
			name: "single episode keeps its SxxExx",
			t: seadex.Torrent{Files: []seadex.File{
				{Name: "Scum.of.the.Brave.S01E05.1080p.CR.WEB-DL-VARYG.mkv"},
			}, ReleaseGroup: "VARYG"},
			meta: EntryInfo{TvdbID: routedTvdbID, Title: "Scum of the Brave", Season: 1, SeasonKnown: true},
			want: "Scum of the Brave S01E05 1080p CR WEB-DL [VARYG]",
		},
		{
			name: "single absolute episode keeps its number",
			t: seadex.Torrent{Files: []seadex.File{
				{Name: "[Grp] Some Show - 07 (1080p).mkv"},
			}, ReleaseGroup: "Grp"},
			meta: EntryInfo{TvdbID: routedTvdbID, Title: "Some Show"},
			want: "Some Show - 07 1080p [Grp]",
		},
		{
			name: "movie carries its year",
			t: seadex.Torrent{Files: []seadex.File{
				{Name: "A Silent Voice (2016) (BD 1080p x264 FLAC) [Group].mkv"},
			}, ReleaseGroup: "Group"},
			meta: EntryInfo{Title: "A Silent Voice", Year: 2016, Kind: KindMovie},
			want: "A Silent Voice (2016) 1080p BluRay x264 FLAC [Group]",
		},
		{
			name: "movie without a year stays a bare title",
			t:    seadex.Torrent{Files: []seadex.File{{Name: "Movie [Grp].mkv"}}},
			meta: EntryInfo{Title: "Movie", Kind: KindMovie},
			want: "Movie",
		},
		{
			name: "specials pack with no mapped run gets no label",
			t: seadex.Torrent{Files: []seadex.File{
				{Name: "Show OVA - 01.mkv"},
				{Name: "Show OVA - 02.mkv"},
			}},
			meta: EntryInfo{TvdbID: routedTvdbID, Title: "Show OVA", SeasonKnown: true},
			want: "Show OVA",
		},
		{
			name: "absolute pack with no season evidence stays a bare title",
			t: seadex.Torrent{Files: []seadex.File{
				{Name: "[Grp] Show - 07 (1080p).mkv"},
				{Name: "[Grp] Show - 08 (1080p).mkv"},
			}, ReleaseGroup: "Grp"},
			meta: EntryInfo{TvdbID: routedTvdbID, Title: "Show"},
			want: "Show 1080p [Grp]",
		},
		{
			name: "flags omit what is not held",
			t: seadex.Torrent{Files: []seadex.File{
				{Name: "Show - S01E01.mkv"},
				{Name: "Show - S01E02.mkv"},
			}},
			meta: EntryInfo{TvdbID: routedTvdbID, Title: "Show", Season: 1, SeasonKnown: true},
			want: "Show S01",
		},
		{
			name: "no show title falls back to file-name derivation",
			t: seadex.Torrent{Files: []seadex.File{
				{Name: "Show - S01E01 (1080p) [G].mkv"},
				{Name: "Show - S01E02 (1080p) [G].mkv"},
			}},
			meta: EntryInfo{TvdbID: routedTvdbID},
			want: "Show - S01 (1080p) [G]",
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := synthesizeTitle(&tc.t, &tc.meta, true); got != tc.want {
				t.Errorf("synthesizeTitle = %q, want %q", got, tc.want)
			}
		})
	}
}

// TestSynthesizeTitleFilelessAndMarkerlessFallbacks pins the two degenerate
// single-release shapes of the assembled-title path: a file-less torrent (no
// marker source at all) assembles from the show title and the flags it still
// holds, and a marker-less single video file (a movie-shaped OVA under a
// series typing) gets no episode marker rather than an invented one.
func TestSynthesizeTitleFilelessAndMarkerlessFallbacks(t *testing.T) {
	got := synthesizeTitle(&seadex.Torrent{ReleaseGroup: "Grp"}, &EntryInfo{TvdbID: routedTvdbID, Title: "Show"}, true)
	if want := "Show [Grp]"; got != want {
		t.Errorf("synthesizeTitle(file-less) = %q, want %q", got, want)
	}
	got = synthesizeTitle(&seadex.Torrent{Files: []seadex.File{{Name: "Show Movie.mkv"}}}, &EntryInfo{TvdbID: routedTvdbID, Title: "Show OVA"}, true)
	if want := "Show OVA"; got != want {
		t.Errorf("synthesizeTitle(marker-less single file) = %q, want %q", got, want)
	}
}

// TestPackSeasonIgnoresEpisodeNamedSidecars pins the media-file guard inside
// the season tally: episode-token-bearing sidecar files (.ass subtitles) do
// not vote for the pack's season label, so a pack whose subtitle set spans
// another season still labels by its video files' season.
func TestPackSeasonIgnoresEpisodeNamedSidecars(t *testing.T) {
	files := []seadex.File{
		{Name: "Show - S01E01 (1080p).mkv"},
		{Name: "Show - S01E02 (1080p).mkv"},
		{Name: "Show - S02E01 (1080p).ass"},
		{Name: "Show - S02E02 (1080p).ass"},
		{Name: "Show - S02E03 (1080p).ass"},
	}
	season, ok, _ := packSeason(files)
	if season != 1 || !ok {
		t.Errorf("packSeason = (%d, %v), want (1, true) (sidecar tokens must not name a second season)", season, ok)
	}
}

// TestDerivedTitlePackWithDirectoryOnlyEpisodeTokens pins derivedTitle's final
// fallback (the one branch its tables missed): coveredEpisodes reads a file whose
// OWN base name carries no episode evidence from a folder it has to itself
// (payload.EpisodesOf), while the title derives from path.Base of the representative
// file - so a pack whose SxxExx tokens live only in directory components is a
// pack with a token-less base, and the trimmed basename is served rather than an
// invented marker.
func TestDerivedTitlePackWithDirectoryOnlyEpisodeTokens(t *testing.T) {
	files := []seadex.File{
		{Name: "S01E01/Movie Cut A.mkv"},
		{Name: "S01E02/Movie Cut B.mkv"},
	}
	if got := coveredEpisodes(files); got != 2 {
		t.Errorf("coveredEpisodes = %d, want 2 (tokens counted from the full path)", got)
	}
	if got := derivedTitle(&seadex.Torrent{Files: files}, &EntryInfo{TvdbID: routedTvdbID}, true); got != "Movie Cut A" {
		t.Errorf("derivedTitle = %q, want %q (basename fallback when the base carries no episode token)", got, "Movie Cut A")
	}
}

// TestDerivedTitleAbsolutePackUnderSharedEpisodeTokenDirectory pins that
// per-file episode evidence outvotes a shared directory episode token: when a
// pack's files carry only absolute episode numbers in their own base names
// while a SHARED directory component carries an SxxExx token, each file must key on
// its own absolute number (payload.EpisodesOf), so the torrent reads as the multi-episode
// pack it is instead of collapsing onto the one directory token and being served as
// episode 1.
func TestDerivedTitleAbsolutePackUnderSharedEpisodeTokenDirectory(t *testing.T) {
	files := []seadex.File{
		{Name: "[Grp] Show S01E01-E12 [1080p]/[Grp] Show - 01 [1080p].mkv"},
		{Name: "[Grp] Show S01E01-E12 [1080p]/[Grp] Show - 02 [1080p].mkv"},
		{Name: "[Grp] Show S01E01-E12 [1080p]/[Grp] Show - 03 [1080p].mkv"},
	}
	if got := coveredEpisodes(files); got != 3 {
		t.Errorf("coveredEpisodes = %d, want 3 (each file keys on its own absolute number,"+
			" not the shared directory token)", got)
	}
	tor := &seadex.Torrent{Files: files}
	if !isPack(tor) {
		t.Fatalf("isPack = false, want true for a three-episode pack")
	}
	if got := derivedTitle(tor, &EntryInfo{TvdbID: routedTvdbID}, true); strings.Contains(got, " - 01") {
		t.Errorf("derivedTitle = %q, want the episode number collapsed out of the pack title", got)
	}
}

// TestDerivedTitleCollapsesOnlyLastEpisodeToken pins the LAST-token contract of
// the SxxExx collapse arm shared by derivedTitle and coveredEpisodes: a file name
// whose TITLE segment is itself SxxExx-shaped ("Show S02E00 Cut - S01E01")
// must key/collapse on the real trailing marker, preserving the title segment
// verbatim - a first-token regression reads the pack as one episode and
// mangles the served title.
func TestDerivedTitleCollapsesOnlyLastEpisodeToken(t *testing.T) {
	files := []seadex.File{
		{Name: "Show S02E00 Cut - S01E01 (1080p).mkv"},
		{Name: "Show S02E00 Cut - S01E02 (1080p).mkv"},
	}
	if got := coveredEpisodes(files); got != 2 {
		t.Errorf("coveredEpisodes = %d, want 2 (episodes keyed on the LAST token; the title's SxxExx-shaped substring must not shadow the real marker)", got)
	}
	if got, want := derivedTitle(&seadex.Torrent{Files: files}, &EntryInfo{TvdbID: routedTvdbID}, true), "Show S02E00 Cut - S01 (1080p)"; got != want {
		t.Errorf("derivedTitle = %q, want %q (only the LAST episode token collapses; the title's own SxxExx-shaped substring is preserved verbatim)", got, want)
	}
}

// TestDerivedTitleCollapsesOnlyLastAbsoluteEpisodeToken pins the LAST-token
// contract of the absolute-episode collapse arm: a title segment that is
// itself " - NN"-shaped ("Show - 07 (WEB) - 01") must be preserved and only
// the real trailing episode number collapsed/keyed - the exact case the arm's
// own comment names, previously untested.
func TestDerivedTitleCollapsesOnlyLastAbsoluteEpisodeToken(t *testing.T) {
	files := []seadex.File{
		{Name: "Show - 07 (WEB) - 01.mkv"},
		{Name: "Show - 07 (WEB) - 02.mkv"},
	}
	if got := coveredEpisodes(files); got != 2 {
		t.Errorf("coveredEpisodes = %d, want 2 (absolute episodes keyed on the LAST token)", got)
	}
	if got, want := derivedTitle(&seadex.Torrent{Files: files}, &EntryInfo{TvdbID: routedTvdbID, Season: 1, SeasonKnown: true}, true), "Show - 07 (WEB) S01"; got != want {
		t.Errorf("derivedTitle = %q, want %q (only the LAST absolute token collapses; the ' - NN'-shaped title segment is preserved)", got, want)
	}
}

// TestSingleEpisodeSpanUsesLastToken pins episodeSpan's LAST-token pick on
// the assembled-title path (payload.Episodes.Single): a single episode whose title segment is
// itself SxxExx-shaped must synthesize with the real trailing marker, not the
// title's substring - a first-token regression serves the wrong episode
// identity to the arr.
func TestSingleEpisodeSpanUsesLastToken(t *testing.T) {
	got := synthesizeTitle(&seadex.Torrent{Files: []seadex.File{
		{Name: "Show S02E00 Cut - S01E05 (1080p).mkv"},
	}}, &EntryInfo{TvdbID: routedTvdbID, Title: "Show", Season: 1, SeasonKnown: true}, true)
	if want := "Show S01E05 1080p"; got != want {
		t.Errorf("synthesizeTitle(single episode with a token-shaped title segment) = %q, want %q (the marker is the LAST SxxExx token)", got, want)
	}
}

// TestPackSeasonKeysOnLastToken pins the LAST-token rule inside the season
// tally (packSeason): each file votes with its trailing SxxExx token, so a
// pack whose title segment carries an S02-shaped substring still labels by
// the real S01 markers - a first-token regression mislabels the whole pack.
func TestPackSeasonKeysOnLastToken(t *testing.T) {
	files := []seadex.File{
		{Name: "Show S02E00 Cut - S01E01.mkv"},
		{Name: "Show S02E00 Cut - S01E02.mkv"},
	}
	season, ok, _ := packSeason(files)
	if season != 1 || !ok {
		t.Errorf("packSeason = (%d, %v), want (1, true) (the season tally keys each file on its LAST token, not the title's S02-shaped substring)", season, ok)
	}
}

// TestWantedPlacementRelabelsCourLocalSeason pins the single-release half of the season
// correction (the pack arm already labels by the resolved season): a single-episode
// torrent whose file uses cour-local numbering (S01E07) under an entry resolved to
// season 3 must synthesize S03E07 - the arr's own numbering - never the file's S01E07,
// which points at a DIFFERENT episode of the parent series. An absolute "- NN" marker
// of a later season the map gives no episode for gets no token, since Sonarr reads it as
// season 1's, and an entry with no resolved season passes through unchanged.
// A resolved season 0 takes only the mapped special run, never these numbers
// (TestSpecialPlacementWritesOnlyTheMappedRun).
func TestWantedPlacementRelabelsCourLocalSeason(t *testing.T) {
	tests := []struct {
		name string
		file string
		meta EntryInfo
		want string
	}{
		{"cour-local season relabeled", "Show - S01E07 (1080p) [G].mkv", EntryInfo{TvdbID: routedTvdbID, Season: 3, SeasonKnown: true}, "S03E07"},
		{"matching season is a no-op", "Show - S03E07 (1080p) [G].mkv", EntryInfo{TvdbID: routedTvdbID, Season: 3, SeasonKnown: true}, "S03E07"},
		{"an entry with no resolved season keeps the file marker", "Show - S01E07 (1080p) [G].mkv", EntryInfo{TvdbID: routedTvdbID}, "S01E07"},
		{"an entry with no Sonarr route gets no token", "Show - S01E07 (1080p) [G].mkv", EntryInfo{}, ""},
		{"episode range keeps its range half", "Show - S01E01-E03 [G].mkv", EntryInfo{TvdbID: routedTvdbID, Season: 2, SeasonKnown: true}, "S02E01-E03"},
		{"an absolute marker of a later season gets no token", "Show - 07 (1080p) [G].mkv", EntryInfo{TvdbID: routedTvdbID, Season: 3, SeasonKnown: true}, ""},
		{"an absolute marker of the first season passes through", "Show - 07 (1080p) [G].mkv", EntryInfo{TvdbID: routedTvdbID, Season: 1, SeasonKnown: true}, "- 07"},
		{"a special with no mapped run keeps no cour-local number", "Show - S01E01 (1080p) [G].mkv", EntryInfo{TvdbID: routedTvdbID, SeasonKnown: true}, ""},
		{"an absolute-marked special with no mapped run gets no token", "Show - 07 (1080p) [G].mkv", EntryInfo{TvdbID: routedTvdbID, SeasonKnown: true}, ""},
		{"marker-less special gains no invented token", "Show Movie [G].mkv", EntryInfo{TvdbID: routedTvdbID, SeasonKnown: true}, ""},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			tor := seadex.Torrent{Files: []seadex.File{{Name: tc.file}}}
			if got := tokenFor(&tor, &tc.meta); got != tc.want {
				t.Errorf("the token for %q, season %d known %v, = %q, want %q", tc.file, tc.meta.Season, tc.meta.SeasonKnown, got, tc.want)
			}
		})
	}
}

// TestEpisodeTokenIgnoresDashJoinedResolution pins the token boundary: a
// dash-joined resolution after the episode ("S01E07-1080p") must not be
// swallowed by the E-less range arm as the bogus range "S01E07-1080" - the
// single-episode marker keeps the real token, and a pack collapse leaves no
// stray "p" behind. Genuine ranges (dash-joined digits NOT followed by more
// alphanumerics) and underscore-delimited names keep matching.
func TestEpisodeTokenIgnoresDashJoinedResolution(t *testing.T) {
	single := seadex.Torrent{Files: []seadex.File{{Name: "Show - S01E07-1080p [G].mkv"}}}
	if got, want := tokenFor(&single, &EntryInfo{TvdbID: routedTvdbID}), "S01E07"; got != want {
		t.Errorf("single marker = %q, want %q (resolution not swallowed)", got, want)
	}
	pack := seadex.Torrent{Files: []seadex.File{
		{Name: "Show - S01E07-1080p [G].mkv"},
		{Name: "Show - S01E08-1080p [G].mkv"},
	}}
	if got, want := derivedTitle(&pack, &EntryInfo{TvdbID: routedTvdbID}, true), "Show - S01-1080p [G]"; got != want {
		t.Errorf("pack collapse = %q, want %q (no stray residue)", got, want)
	}
	trueRange := seadex.Torrent{Files: []seadex.File{{Name: "Show - S01E01-13 [G].mkv"}}}
	if got, want := tokenFor(&trueRange, &EntryInfo{TvdbID: routedTvdbID}), "S01E01-E13"; got != want {
		t.Errorf("range token = %q, want %q (genuine E-less range kept)", got, want)
	}
	underscore := seadex.Torrent{Files: []seadex.File{{Name: "_Show_S02E05_1080p_.mkv"}}}
	if got, want := tokenFor(&underscore, &EntryInfo{TvdbID: routedTvdbID}), "S02E05"; got != want {
		t.Errorf("underscore marker = %q, want %q (underscore-delimited names keep matching)", got, want)
	}
}

// TestWantedPlacementAbsoluteArmUsesLastToken pins the LAST-token pick of
// the file span's ABSOLUTE arm (the SxxExx arm has its own last-token test):
// a single file whose title segment is itself " - NN"-shaped ("Show - 07
// (WEB) - 01") must place episode 1, never the title's 7 - a limit
// regression in the FindAll call serves the wrong episode identity to the arr.
func TestWantedPlacementAbsoluteArmUsesLastToken(t *testing.T) {
	files := []seadex.File{{Name: "Show - 07 (WEB) - 01.mkv"}}
	if got, want := tokenFor(&seadex.Torrent{Files: files}, &EntryInfo{TvdbID: routedTvdbID}), "- 01"; got != want {
		t.Errorf("token = %q, want %q (the placement is the LAST absolute token, not the title's ' - NN'-shaped segment)", got, want)
	}
}

// TestDerivedTitleRelabelsCourLocalSeason pins the fallback half of the
// season correction (wantedPlacement's relabel already covers the assembled
// path): a title-less entry the mapping places in season 3 whose files use
// cour-local S01 numbering must serve S03 titles - single episodes and the
// pack collapse alike - while an unmapped entry keeps the file's own season.
func TestDerivedTitleRelabelsCourLocalSeason(t *testing.T) {
	single := &seadex.Torrent{Files: []seadex.File{{Name: "Show - S01E07 (1080p) [G].mkv"}}}
	if got, want := synthesizeTitle(single, &EntryInfo{TvdbID: routedTvdbID, Season: 3, SeasonKnown: true}, true), "Show - S03E07 (1080p) [G]"; got != want {
		t.Errorf("fallback single = %q, want %q", got, want)
	}
	pack := &seadex.Torrent{Files: []seadex.File{
		{Name: "Show - S01E01 (1080p) [G].mkv"},
		{Name: "Show - S01E02 (1080p) [G].mkv"},
	}}
	if got, want := synthesizeTitle(pack, &EntryInfo{TvdbID: routedTvdbID, Season: 3, SeasonKnown: true}, true), "Show - S03 (1080p) [G]"; got != want {
		t.Errorf("fallback pack = %q, want %q", got, want)
	}
	if got, want := synthesizeTitle(single, &EntryInfo{TvdbID: routedTvdbID}, true), "Show - S01E07 (1080p) [G]"; got != want {
		t.Errorf("unmapped fallback = %q, want %q (file's own season kept)", got, want)
	}
	if got, want := synthesizeTitle(pack, &EntryInfo{TvdbID: routedTvdbID, SeasonKnown: true}, true), "Show (1080p) [G]"; got != want {
		t.Errorf("fallback special pack with no mapped run = %q, want %q (its files state another season)", got, want)
	}
}

// TestDerivedTitleAbsolutePackLabelsResolvedSeason pins the absolute-episode
// PACK arm of the derived path: collapsing the "- NN" token already claims the
// whole season, so a pack whose entry resolves a season must SAY which season -
// the same label the SxxExx arm and wantedPlacement's pack arm emit for the same
// entry. Without a resolved season (and with no SxxExx evidence in the file
// list), and under a resolved season 0 with no mapped run, the token just
// drops, leaving a bare title.
func TestDerivedTitleAbsolutePackLabelsResolvedSeason(t *testing.T) {
	pack := &seadex.Torrent{Files: []seadex.File{
		{Name: "[Grp] Frieren - 07 (1080p).mkv"},
		{Name: "[Grp] Frieren - 08 (1080p).mkv"},
	}}
	if got, want := derivedTitle(pack, &EntryInfo{TvdbID: routedTvdbID, Season: 1, SeasonKnown: true}, true), "[Grp] Frieren S01 (1080p)"; got != want {
		t.Errorf("derivedTitle(absolute pack, resolved season) = %q, want %q", got, want)
	}
	if got, want := derivedTitle(pack, &EntryInfo{TvdbID: routedTvdbID, SeasonKnown: true}, true), "[Grp] Frieren (1080p)"; got != want {
		t.Errorf("derivedTitle(absolute pack, specials bucket, no mapped run) = %q, want %q", got, want)
	}
	if got, want := derivedTitle(pack, &EntryInfo{TvdbID: routedTvdbID}, true), "[Grp] Frieren (1080p)"; got != want {
		t.Errorf("derivedTitle(absolute pack, no season) = %q, want %q (nothing to label)", got, want)
	}
}

// TestTitleBasePromotesReleaseNameDirectory pins the derived path's headline
// pick: when the file's own base name carries no episode evidence but an
// ancestor directory does AND that directory has text of its own (the top-level
// directory IS the release name, the files under it are bare "01.mkv"), the
// directory headlines the title - an unparseable "01"/"video" makes the curated
// release invisible on RSS. A token-ONLY directory is still not promoted (a
// bare "S01" with no show name is worse than the basename), which is what
// TestDerivedTitlePackWithDirectoryOnlyEpisodeTokens pins.
func TestTitleBasePromotesReleaseNameDirectory(t *testing.T) {
	pack := &seadex.Torrent{Files: []seadex.File{
		{Name: "[Grp] Show S01E01-E12 (1080p)/01.mkv"},
		{Name: "[Grp] Show S01E01-E12 (1080p)/02.mkv"},
	}}
	if got, want := derivedTitle(pack, &EntryInfo{TvdbID: routedTvdbID}, true), "[Grp] Show (1080p)"; got != want {
		t.Errorf("derivedTitle(directory-named pack) = %q, want %q (its files state no season of their own)", got, want)
	}
	single := &seadex.Torrent{Files: []seadex.File{{Name: "Show S02E05 [Grp]/video.mkv"}}}
	if got, want := derivedTitle(single, &EntryInfo{TvdbID: routedTvdbID}, true), "Show S02E05 [Grp]"; got != want {
		t.Errorf("derivedTitle(directory-named single) = %q, want %q", got, want)
	}
	if got, want := titleBase("Show S02E05 [Grp]/extras/video.mkv"), "Show S02E05 [Grp]"; got != want {
		t.Errorf("titleBase = %q, want %q (the NEAREST ancestor carrying episode evidence, skipping evidence-free components)", got, want)
	}
}

// TestDerivedTitleMappedSeasonNeverRelabelsAbsoluteOrMarkerlessNames pins the
// no-token guard of the derived title's single-release arm: a MAPPED season
// over a single release whose base name carries no SxxExx token - an absolute
// "- NN" name or a marker-less movie-shaped file - gains no
// invented season label; the number of a later season, which Sonarr would read
// as season 1's, goes.
func TestDerivedTitleMappedSeasonNeverRelabelsAbsoluteOrMarkerlessNames(t *testing.T) {
	single := &seadex.Torrent{Files: []seadex.File{{Name: "[Grp] Show - 07 (1080p).mkv"}}}
	if got, want := synthesizeTitle(single, &EntryInfo{TvdbID: routedTvdbID, Season: 3, SeasonKnown: true}, true), "[Grp] Show (1080p)"; got != want {
		t.Errorf("derived absolute single with a mapped season = %q, want %q", got, want)
	}
	markerless := &seadex.Torrent{Files: []seadex.File{{Name: "Show Movie.mkv"}}}
	if got, want := synthesizeTitle(markerless, &EntryInfo{TvdbID: routedTvdbID, Season: 3, SeasonKnown: true}, true), "Show Movie"; got != want {
		t.Errorf("derived marker-less single with a mapped season = %q, want %q (nothing to relabel)", got, want)
	}
	special := &seadex.Torrent{Files: []seadex.File{{Name: "[Grp] Show - 07 (1080p).mkv"}}}
	if got, want := synthesizeTitle(special, &EntryInfo{TvdbID: routedTvdbID, SeasonKnown: true}, true), "[Grp] Show (1080p)"; got != want {
		t.Errorf("derived absolute single special = %q, want %q (its number is no proven place)", got, want)
	}
}

// TestSortFeedIsStableForEqualFirstSeen pins sortFeed's documented stability
// contract: items journaled in the same rebuild share a FirstSeen and must
// keep catalogue order (a SortFunc regression reorders them while every
// distinct-timestamp assertion stays green). Equal-timestamp items are
// interleaved with distinct ones so an unstable sort has to move them.
func TestSortFeedIsStableForEqualFirstSeen(t *testing.T) {
	base := time.Date(2026, time.January, 1, 0, 0, 0, 0, time.UTC)
	const n = 400
	items := make([]journalItem, 0, n)
	for i := range n {
		ts := base
		if i%2 == 0 {
			ts = base.Add(time.Duration(n-i) * time.Minute)
		}
		items = append(items, journalItem{GUID: strconv.Itoa(i), FirstSeen: ts})
	}
	got := sortFeed(items)
	prev := -1
	for i := range got {
		if !got[i].FirstSeen.Equal(base) {
			continue
		}
		id, _ := strconv.Atoi(got[i].GUID)
		if id < prev {
			t.Fatalf("sortFeed reordered equal-FirstSeen items: GUID %d appears after %d (same-rebuild items must keep catalogue order)", id, prev)
		}
		prev = id
	}
}

// TestRepresentativeFileFallsBackToFirstFileWhenNoMediaFileSurvives pins the
// last-resort arm of the title-source pick: when a torrent's file list holds no
// content media file at all - a sidecar-only list, or a creditless-extras-only
// list - the first file still becomes the title source (classify's eligiblePool
// hands the whole list back once the type gate keeps nothing). Its census is
// empty, so no episode is placed: a sidecar's or an extra's number is no
// episode's.
func TestRepresentativeFileFallsBackToFirstFileWhenNoMediaFileSurvives(t *testing.T) {
	sidecars := []seadex.File{
		{Name: "Show - S01E01 (1080p) [Grp].ass"},
		{Name: "fonts/Some Font.ttf"},
	}
	if got := representativeFile(sidecars); got != sidecars[0].Name {
		t.Errorf("representativeFile(sidecar-only) = %q, want the first file %q", got, sidecars[0].Name)
	}
	got := synthesizeTitle(&seadex.Torrent{Files: sidecars, ReleaseGroup: "Grp"}, &EntryInfo{TvdbID: routedTvdbID, Title: "Show", Season: 1, SeasonKnown: true}, true)
	if want := "Show 1080p [Grp]"; got != want {
		t.Errorf("synthesizeTitle(sidecar-only) = %q, want %q (a list with no census file places no episode)", got, want)
	}
	creditless := []seadex.File{
		{Name: "[Grp] Show NCED 01 (1080p).mkv"},
		{Name: "[Grp] Show NCOP 01 (1080p).mkv"},
	}
	if got := representativeFile(creditless); got != creditless[0].Name {
		t.Errorf("representativeFile(creditless-only) = %q, want the first file %q", got, creditless[0].Name)
	}
	if got, want := derivedTitle(&seadex.Torrent{Files: creditless}, &EntryInfo{TvdbID: routedTvdbID}, true), "[Grp] Show NCED 01 (1080p)"; got != want {
		t.Errorf("derivedTitle(creditless-only) = %q, want %q", got, want)
	}
}

// TestRepresentativeFileFindsAbsoluteEpisodeAbuttingTheExtension pins the
// asymmetric input representativeFile's ABSOLUTE arm needs (the case its own
// "do not unify them onto one input" comment names): payload.AbsoluteEpisode ends in
// (?:[\s_]|$), so an episode number abutting the extension ("Show - 07.mkv")
// only matches against the extension-stripped name. Fed the raw name the arm
// finds nothing and the pick falls through to the first media file - here a
// token-less extras file, which then headlines the served RSS title with no
// episode marker the arr can parse.
func TestRepresentativeFileFindsAbsoluteEpisodeAbuttingTheExtension(t *testing.T) {
	files := []seadex.File{
		{Name: "Show Extras Menu.mkv"},
		{Name: "Show - 07.mkv"},
	}
	if got, want := representativeFile(files), files[1].Name; got != want {
		t.Errorf("representativeFile = %q, want the absolute-numbered episode %q (the absolute arm matches against the extension-stripped name)", got, want)
	}
	if got, want := derivedTitle(&seadex.Torrent{Files: files}, &EntryInfo{TvdbID: routedTvdbID}, true), "Show"; got != want {
		t.Errorf("derivedTitle = %q, want %q (the title must derive from the episode, not the extras file)", got, want)
	}
}

// TestCoveredEpisodesTreatsAbsoluteVersionRevisionAsOneEpisode pins the vN
// strip on the ABSOLUTE arm of the episode key (the SxxExx arm's v2 case is
// TestDerivedTitle's "a v2 revision of the same episode is one episode, not a
// pack" row, in indexer_test.go): a lone absolute-numbered episode shipped
// beside its v2 re-encode spans ONE episode, so the torrent keeps its "- NN"
// marker instead of reading as a two-episode pack that collapses to a bare
// season-level title - which Sonarr ranks as FullSeason and grabs as a season
// it does not actually have.
func TestCoveredEpisodesTreatsAbsoluteVersionRevisionAsOneEpisode(t *testing.T) {
	files := []seadex.File{
		{Name: "[Grp] Show - 07 (1080p).mkv"},
		{Name: "[Grp] Show - 07v2 (1080p).mkv"},
	}
	if got := coveredEpisodes(files); got != 1 {
		t.Errorf("coveredEpisodes = %d, want 1 (a v2 revision of the same absolute episode is not a second episode)", got)
	}
	if isPack(&seadex.Torrent{Files: files}) {
		t.Error("isPack = true, want false (one absolute episode plus its v2 revision is not a pack)")
	}
	if got, want := derivedTitle(&seadex.Torrent{Files: files}, &EntryInfo{TvdbID: routedTvdbID}, true), "[Grp] Show - 07 (1080p)"; got != want {
		t.Errorf("derivedTitle = %q, want %q (the single episode keeps its absolute marker)", got, want)
	}
}

// packEvidenceName renders a census grade for a failure message (the production
// type carries no String method - nothing in the app formats one).
func packEvidenceName(e packEvidence) string {
	switch e {
	case packEvidencePack:
		return "pack"
	case packEvidenceSingle:
		return "single"
	case packEvidenceUnknown:
		return "unknown"
	default:
		return fmt.Sprintf("packEvidence(%d)", int(e))
	}
}

// TestPackEvidenceOf pins the three-valued census: what a torrent's FILE LIST proves
// about its episode count. The distinction a boolean cannot make is the load-bearing
// one - zero recognized tokens (absent files, or naming outside the two recognized
// forms) proves NOTHING about the payload and must never read as positive
// single-episode evidence, because that is the evidence a served-title correction acts
// on. It also pins that isPack is EXACTLY the pack arm, for every row, so the boolean
// and the three-valued reading have one source of truth.
func TestPackEvidenceOf(t *testing.T) {
	const gib = 1 << 30
	pack := make([]seadex.File, 0, 12)
	for e := 1; e <= 12; e++ {
		pack = append(pack, seadex.File{Name: fmt.Sprintf("Show S01E%02d [1080p].mkv", e), Length: gib})
	}
	tests := map[string]struct {
		files []seadex.File
		want  packEvidence
	}{
		"twelve-episode pack":      {pack, packEvidencePack},
		"lone SxxExx episode":      {[]seadex.File{{Name: "Show S01E07 [1080p].mkv", Length: gib}}, packEvidenceSingle},
		"lone absolute episode":    {[]seadex.File{{Name: "[Grp] Show - 07 (1080p).mkv", Length: gib}}, packEvidenceSingle},
		"empty file list":          {[]seadex.File{}, packEvidenceUnknown},
		"nil file list":            {nil, packEvidenceUnknown},
		"unrecognized bare number": {[]seadex.File{{Name: "01.mkv", Length: gib}}, packEvidenceUnknown},
		"unrecognized 1x01 form":   {[]seadex.File{{Name: "1x01.mkv", Length: gib}}, packEvidenceUnknown},
		"episode beside a marked sample": {[]seadex.File{
			{Name: "Show S01E00 Sample [480p].mkv", Length: 200 << 20},
			{Name: "Show S01E07 [1080p].mkv", Length: gib},
		}, packEvidenceSingle},
		"one base name on two discs under a batch folder": {[]seadex.File{
			{Name: "Show S01E01-E12/Disc 1/video.mkv", Length: gib},
			{Name: "Show S01E01-E12/Disc 2/video.mkv", Length: gib},
		}, packEvidenceUnknown},
		"one number on two folders": {[]seadex.File{
			{Name: "Show S01E05 Part A/Part A.mkv", Length: gib},
			{Name: "Show S01E05 Part B/Part B.mkv", Length: gib},
		}, packEvidenceUnknown},
		"one number under two part folders": {[]seadex.File{
			{Name: "Part A/Show S01E05 (1080p)/video.mkv", Length: gib},
			{Name: "Part B/Show S01E05 (1080p)/video.mkv", Length: gib},
		}, packEvidenceUnknown},
		"one number on two discs": {[]seadex.File{
			{Name: "Disc 1/Show - 01 (1080p).mkv", Length: gib},
			{Name: "Disc 2/Show - 01 (1080p).mkv", Length: gib},
		}, packEvidenceUnknown},
		"a revised episode": {[]seadex.File{
			{Name: "Show - 01 (1080p).mkv", Length: gib},
			{Name: "Show - 01v2 (1080p).mkv", Length: gib},
		}, packEvidenceSingle},
		"a pack with an extra numbered like an episode": {[]seadex.File{
			{Name: "Show - 01 (1080p).mkv", Length: gib},
			{Name: "Show - 02 (1080p).mkv", Length: gib},
			{Name: "PV - 02 (1080p).mkv", Length: gib},
		}, packEvidencePack},
		"episode zero": {[]seadex.File{{Name: "Show - S01E00 (1080p).mkv", Length: gib}}, packEvidenceUnknown},
		"episode zero beside episode one": {[]seadex.File{
			{Name: "Show - S01E00 (1080p).mkv", Length: gib},
			{Name: "Show - S01E01 (1080p).mkv", Length: gib},
		}, packEvidenceUnknown},
		"a season with its prologue": {[]seadex.File{
			{Name: "Show - S01E00 (1080p).mkv", Length: gib},
			{Name: "Show - S01E01 (1080p).mkv", Length: gib},
			{Name: "Show - S01E02 (1080p).mkv", Length: gib},
		}, packEvidencePack},
		"episode beside a token-less extra": {[]seadex.File{
			{Name: "Show S01E07 [1080p].mkv", Length: gib},
			{Name: "Show Cast Interview [1080p].mkv", Length: gib},
		}, packEvidenceUnknown},
		"episode beside a numbered special": {[]seadex.File{
			{Name: "Show - S01E05 (1080p).mkv", Length: gib},
			{Name: "Show - S00E02 (1080p).mkv", Length: gib},
		}, packEvidenceUnknown},
	}
	// Lists that prove nothing yet may hold several episodes: isPack refuses
	// them as one.
	refusedAsPack := map[string]bool{
		"one base name on two discs under a batch folder": true, "one number on two folders": true,
		"one number under two part folders": true, "one number on two discs": true,
		"episode zero beside episode one": true, "episode beside a numbered special": true,
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			tor := &seadex.Torrent{Files: tt.files}
			got := packEvidenceOf(tor)
			if got != tt.want {
				t.Errorf("packEvidenceOf = %s, want %s", packEvidenceName(got), packEvidenceName(tt.want))
			}
			if want := tt.want == packEvidencePack || refusedAsPack[name]; isPack(tor) != want {
				t.Errorf("isPack = %v, want %v", isPack(tor), want)
			}
		})
	}
}

// TestRebuildNeverLabelsEpisodeZeroAndOneAsASeason: a season label needs two
// numbered episodes outside season 0. Every release is served, and one whose
// files prove no season is served without a place: an episode 0 beside episode
// 1, a range that states none, an episode beside a special or a finale. Entry
// 2 has a resolved season and lists its numbered file first, so a label could
// rest on that file.
func TestRebuildNeverLabelsEpisodeZeroAndOneAsASeason(t *testing.T) {
	sxx := func(episode int) seadex.File {
		return seadex.File{Length: 1 << 30, Name: fmt.Sprintf("Show - S01E%02d (WEB 1080p) [G].mkv", episode)}
	}
	absolute := func(episode int) seadex.File {
		return seadex.File{Length: 1 << 30, Name: fmt.Sprintf("[G] Show - %02d (WEB 1080p).mkv", episode)}
	}
	named := func(name string) seadex.File { return seadex.File{Length: 1 << 30, Name: name} }
	entry := func(id int, files ...seadex.File) seadex.Entry {
		url := "https://nyaa.si/view/" + strconv.Itoa(id)
		return seadex.Entry{AniListID: id, Torrents: []seadex.Torrent{{Tracker: "Nyaa", URL: url, IsBest: true, ReleaseGroup: "G", Files: files}}}
	}
	entries := []seadex.Entry{
		entry(1, sxx(0), sxx(1)),
		entry(2, absolute(1), absolute(0)),
		entry(3, sxx(0), sxx(1), sxx(2)),
		entry(4, named("Show - S01E09-E03 (WEB 1080p) [G].mkv"), sxx(5)),
		entry(5, named("Show - S01E0001-E2001 (WEB 1080p) [G].mkv"), sxx(5)),
		entry(6, sxx(1), sxx(2)),
		entry(7, sxx(5), named("Show - S00E02 (WEB 1080p) [G].mkv")),
		entry(8, sxx(1), sxx(2), named("Show - S00E01 (WEB 1080p) [G].mkv")),
		entry(9, sxx(5), named("Show Finale (WEB 1080p) [G].mkv")),
	}
	for name, tc := range map[string]struct {
		info                   EntryInfo
		season, bare, absolute string
	}{
		"derived title": {EntryInfo{TvdbID: routedTvdbID}, "Show - S01 (WEB 1080p) [G]", "Show (WEB 1080p) [G]", "[G] Show (WEB 1080p)"},
		"headed title": {
			EntryInfo{TvdbID: routedTvdbID, Title: "Show", Kind: KindSeries, Season: 1, SeasonKnown: true},
			"Show S01 1080p WEB-DL [G]", "Show 1080p WEB-DL [G]", "Show 1080p WEB-DL [G]",
		},
	} {
		t.Run(name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "feed.json")
			seedEmptyFeed(t, path)
			feed := FeedInfo{Entry: func(alID int) EntryInfo {
				info := tc.info
				if alID == 2 {
					info.Season, info.SeasonKnown = 1, true
				}
				return info
			}}
			if err := newTestWriter(path, "", false).Rebuild(t.Context(), entries, feed, FullPass); err != nil {
				t.Fatalf("Rebuild: %v", err)
			}
			got := map[string]string{}
			for _, it := range served(t, path, requesterTV) {
				got[strings.TrimPrefix(it.GUID, "https://nyaa.si/view/")] = it.Title
			}
			want := map[string]string{
				"1": tc.bare, "2": tc.absolute, "3": tc.season, "4": tc.bare, "5": tc.bare, "6": tc.season, "7": tc.bare, "8": tc.season, "9": tc.bare,
			}
			if !maps.Equal(got, want) {
				t.Errorf("served %v, want %v", got, want)
			}
		})
	}
}

// TestPackFilesSeasonTakesNoSeasonFromEpisodeZeroAlone: a real season that
// only tokens stating no episode name, on the files or on a folder they
// share, places nothing and refuses another, while one the numbered files
// also state is the pack's.
func TestPackFilesSeasonTakesNoSeasonFromEpisodeZeroAlone(t *testing.T) {
	for name, tc := range map[string]struct {
		files  []string
		season int
		ok     bool
	}{
		"specials beside a season's episode 0": {[]string{"Show - S02E00.mkv", "Show - S00E01.mkv", "Show - S00E02.mkv"}, 0, false},
		"a season with its episode 0":          {[]string{"Show - S01E00.mkv", "Show - S01E01.mkv", "Show - S01E02.mkv"}, 1, true},
		"another season's episode 0":           {[]string{"Show - S02E00.mkv", "Show - S01E01.mkv", "Show - S01E02.mkv"}, 0, false},
		"specials beside an episode 0 folder": {
			[]string{"Show S02E00/Part A.mkv", "Show S02E00/Part B.mkv", "Show - S00E01.mkv", "Show - S00E02.mkv"}, 0, false,
		},
		"a season beside its episode 0 folder": {
			[]string{"Show S01E00/Part A.mkv", "Show S01E00/Part B.mkv", "Show - S01E01.mkv", "Show - S01E02.mkv"}, 1, true,
		},
		"a season beside another's episode 0 folder": {
			[]string{"Show S02E00/Part A.mkv", "Show S02E00/Part B.mkv", "Show - S01E01.mkv", "Show - S01E02.mkv"}, 0, false,
		},
	} {
		t.Run(name, func(t *testing.T) {
			files := make([]seadex.File, 0, len(tc.files))
			for _, n := range tc.files {
				files = append(files, seadex.File{Name: n, Length: 1 << 30})
			}
			if s, ok := packFilesSeason(files, nil); s != tc.season || ok != tc.ok {
				t.Errorf("packFilesSeason = %d, %v, want %d, %v", s, ok, tc.season, tc.ok)
			}
		})
	}
}

// TestRepresentativeFilePrefersANumberedEpisode: an episode 0 listed first
// never headlines a list that numbers an episode, in either token form, and
// a list holding only an episode 0 still headlines with it.
func TestRepresentativeFilePrefersANumberedEpisode(t *testing.T) {
	for name, tc := range map[string]struct {
		files []string
		want  string
	}{
		"a prologue before its episodes": {
			[]string{"Show Prologue - S01E00 (1080p).mkv", "Show - S01E01 (1080p).mkv", "Show - S01E02 (1080p).mkv"}, "Show - S01E01 (1080p).mkv",
		},
		"a prologue before an absolute episode": {[]string{"Show Prologue - S01E00 (1080p).mkv", "[G] Show - 01 (1080p).mkv"}, "[G] Show - 01 (1080p).mkv"},
		"an episode 0 alone":                    {[]string{"Show - S01E00 (1080p).mkv"}, "Show - S01E00 (1080p).mkv"},
	} {
		t.Run(name, func(t *testing.T) {
			files := make([]seadex.File, 0, len(tc.files))
			for _, n := range tc.files {
				files = append(files, seadex.File{Name: n, Length: 1 << 30})
			}
			if got := representativeFile(files); got != tc.want {
				t.Errorf("representativeFile = %q, want %q", got, tc.want)
			}
		})
	}
}

// TestTitleAuditCorrectsAWholeSeasonOverOneEpisode pins the surgical
// rewrite: a harvested whole season both lines read, over a file list naming
// one episode, gets that episode of the title's own season, every other byte
// kept for Sonarr's quality and custom-format reads. A reading that is not
// plain, a resolved season that disagrees, or an episode the census cannot
// name corrects nothing, and the whole season over the one episode is
// withheld (""). A title that reads no season, or files that prove no
// episode, keep the title as harvested.
func TestTitleAuditCorrectsAWholeSeasonOverOneEpisode(t *testing.T) {
	tests := map[string]struct {
		title, file, want string
		resolved          int // the holder's resolved season; 0 for none
	}{
		"season token gains the census episode": {title: "Show - S01 [1080p][x265]-GRP", file: "Show - S01E07.mkv", want: "Show - S01E07 [1080p][x265]-GRP"},
		"season word form":                      {title: "Show Season 2", file: "Show - 07.mkv", want: "Show S02E07"},
		"bracketed anime season":                {title: "[Grp] Show [S01][1080p]", file: "Show - S01E07.mkv", want: "[Grp] Show [S01E07][1080p]"},
		"versioned absolute file":               {title: "Show Season 2", file: "Show - 07v2.mkv", want: "Show S02E07"},
		"range file keeps its range":            {title: "Show - S01 [1080p]", file: "Show - S01E01-E13.mkv", want: "Show - S01E01-E13 [1080p]"},
		"multibyte title, noise before the season": {
			title: "\u3010Grp\u3011 \u9032\u6483\u306e\u5de8\u4eba 1080p x265 S01 [FLAC]", file: "Show - S01E07.mkv",
			want: "\u3010Grp\u3011 \u9032\u6483\u306e\u5de8\u4eba 1080p x265 S01E07 [FLAC]",
		},
		"special word no rule reads":             {title: "Show - S01 [OVA]", file: "Show - S01E07.mkv", want: "Show - S01E07 [OVA]"},
		"a number another rule reads refuses":    {title: "Show S01 1080p 05", file: "Show - S01E05.mkv"},
		"a resolved season that agrees":          {title: "Show - S02 [1080p]", file: "Show - S01E07.mkv", resolved: 2, want: "Show - S02E07 [1080p]"},
		"a resolved season that differs refuses": {title: "Show - S01 [1080p]", file: "Show - S01E07.mkv", resolved: 2},
		"a file with no episode refuses":         {title: "Show - S01 [1080p]", file: "Show.mkv", want: "Show - S01 [1080p]"},
		"an episode the census cannot name":      {title: "[Grp] Show [S1] [1080p]", file: "Show S01E0000.mkv"},
		"a bare number file refuses":             {title: "Show - S01 [1080p]", file: "07.mkv", want: "Show - S01 [1080p]"},
		"title without a season token refuses":   {title: "Show [1080p]", file: "Show - S01E07.mkv", want: "Show [1080p]"},
		"partial season refuses":                 {title: "Show S01 Part 2 [1080p]", file: "Show - S01E07.mkv", want: "Show S01 Part 2 [1080p]"},
		"season extras refuse":                   {title: "Show - S01 EXTRAS", file: "Show - S01E07.mkv"},
		"a title one line does not read":         {title: "Show S01 1440p", file: "Show - S01E07.mkv"},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			e := &seadex.Entry{AniListID: 1, Torrents: []seadex.Torrent{{Files: []seadex.File{{Name: tt.file, Length: 1 << 30}}}}}
			info := func(int) EntryInfo {
				return EntryInfo{TvdbID: routedTvdbID, Season: tt.resolved, SeasonKnown: tt.resolved > 0}
			}
			census := censusOver(map[string][]curatedRef{"k": {{entry: e, torrent: &e.Torrents[0]}}}, info)
			audit := titleAudit{census: census, check: testCheck(t)}
			if got, judged := audit.served("k", tt.title); got != tt.want || judged != (tt.want != "") {
				t.Errorf("served(%q) over %q = %q (judged %v), want %q", tt.title, tt.file, got, judged, tt.want)
			}
		})
	}
}

// TestTitleAuditKeepsATitleOverOneNumberTwice: two files carrying one number
// under different names may be one split episode or restarted numbering, so
// the files prove nothing: a whole-season title over them is served as
// harvested, never corrected to the one episode, and nothing is reported.
func TestTitleAuditKeepsATitleOverOneNumberTwice(t *testing.T) {
	for name, files := range map[string][2]string{
		"one file name in part folders":    {"Show S01E05 Part A/video.mkv", "Show S01E05 Part B/video.mkv"},
		"two file names in part folders":   {"Show S01E05 Part A/Part A.mkv", "Show S01E05 Part B/Part B.mkv"},
		"under part folders":               {"Part A/Show S01E05 (1080p)/video.mkv", "Part B/Show S01E05 (1080p)/video [v2].mkv"},
		"one part in its file name":        {"Show S01E05 (1080p) Part A.mkv", "Show S01E05 Part B/video [v2].mkv"},
		"restarted numbering on two discs": {"Disc 1/Show - 05 (1080p).mkv", "Disc 2/Show - 05 (1080p).mkv"},
		"a disc's number in each folder":   {"Show Disc 1 - 05 (1080p)/Episode One.mkv", "Show Disc 2 - 05 (1080p)/Episode Two.mkv"},
	} {
		t.Run(name, func(t *testing.T) {
			e := &seadex.Entry{AniListID: 1, Torrents: []seadex.Torrent{{Files: []seadex.File{
				{Name: files[0], Length: 1 << 30}, {Name: files[1], Length: 1 << 30},
			}}}}
			info := func(int) EntryInfo { return EntryInfo{TvdbID: routedTvdbID} }
			census := censusOver(map[string][]curatedRef{"k": {{entry: e, torrent: &e.Torrents[0]}}}, info)
			reports := 0
			audit := titleAudit{census: census, check: testCheck(t), report: func(string, bool, bool, bool) { reports++ }}
			if got, _ := audit.served("k", "Show - S01 (1080p) [G]"); got != "Show - S01 (1080p) [G]" || reports != 0 {
				t.Errorf("served over %q = %q with %d reports, want the title as harvested and none", files, got, reports)
			}
		})
	}
}

// TestTitleAuditEditsNothingOnInexactFiles: a holder whose files are
// inexact (payload.Episodes.Inexact) vetoes every edit beside another holder,
// and so does a lone one whose files prove no pack. Over a holder's files
// that refute a season, in any order, the whole-season title is withheld and
// reported once, uncorrected, also beside a pack; else it is served as
// harvested and not reported.
func TestTitleAuditEditsNothingOnInexactFiles(t *testing.T) {
	const title = "Show - S01 (1080p) [G]"
	for name, tc := range map[string]struct {
		holders [][]string
		want    string
	}{
		"a restart beside one episode": {holders: [][]string{{"Disc 1/Show - 05 (1080p).mkv", "Disc 2/Show - 05 (1080p).mkv"}, {"Show - 07 (1080p).mkv"}}},
		"an extra numbered like an episode beside a pack": {holders: [][]string{
			{"Show - 01v2 (1080p).mkv", "Show - 02 (1080p).mkv", "OVA - 01 (1080p).mkv"}, {"Show - 03v2 (1080p).mkv", "Show - 04 (1080p).mkv"},
		}, want: title},
		"a lone cour-local number": {holders: [][]string{{"Show S02E01-E12/Show - 01 (1080p).mkv"}}},
		"episode 0 and one episode beside a pack": {holders: [][]string{
			{"Show - S01E00 (1080p).mkv", "Show - S01E01 (1080p).mkv"}, {"Show - 03v2 (1080p).mkv", "Show - 04 (1080p).mkv"},
		}},
		"episode 0 and one episode": {holders: [][]string{{"Show - S01E00 (1080p).mkv", "Show - S01E01 (1080p).mkv"}}},
		"absolute 0 and 1":          {holders: [][]string{{"Show - 01 (1080p).mkv", "Show - 00 (1080p).mkv"}}},
		"one episode beside an unnumbered video, beside a pack": {holders: [][]string{
			{"Show - S01E05 (1080p).mkv", "Show Finale (1080p).mkv"}, {"Show - 03v2 (1080p).mkv", "Show - 04 (1080p).mkv"},
		}},
		"one episode beside an unnumbered video": {holders: [][]string{{"Show - S01E05 (1080p).mkv", "Show Finale (1080p).mkv"}}},
		"one episode beside a numbered special":  {holders: [][]string{{"Show - S01E05 (1080p).mkv", "Show - S00E02 (1080p).mkv"}}},
		"one episode beside a numbered special, beside a pack": {holders: [][]string{
			{"Show - S01E05 (1080p).mkv", "Show - S00E02 (1080p).mkv"}, {"Show - 03v2 (1080p).mkv", "Show - 04 (1080p).mkv"},
		}},
		"one episode beside a holder of episode 0 alone": {holders: [][]string{{"Show - S01E05 (1080p).mkv"}, {"Show - S01E00 (1080p).mkv"}}},
		"a holder of episode 0 alone beside one episode": {holders: [][]string{{"Show - S01E00 (1080p).mkv"}, {"Show - S01E05 (1080p).mkv"}}},
		"one episode beside a lone cour-local number":    {holders: [][]string{{"Show - S01E05 (1080p).mkv"}, {"Show S01E01-E12/Show - 05 (1080p).mkv"}}},
		"a pack beside an unnumbered video": {holders: [][]string{
			{"Show - S01E01 (1080p).mkv", "Show - S01E02 (1080p).mkv", "Show Recap (1080p).mkv"},
		}, want: title},
		"two files under one shared episode folder beside one episode": {holders: [][]string{
			{"Show S01E05/A/video.mkv", "Show S01E05/B/video.mkv"}, {"Show - 07 (1080p).mkv"},
		}},
		"a bare number beside its S00 copies": {holders: [][]string{
			{"Show - 05 (1080p).mkv", "Show S00E01-E12/Show - 05 (1080p).mkv", "Show S00E01-E12/Show S00E05 (1080p).mkv"},
		}},
		"S00 copies before a bare number": {holders: [][]string{
			{"Show S00E01-E12/Show - 05 (1080p).mkv", "Show S00E01-E12/Show S00E05 (1080p).mkv", "Show - 05 (1080p).mkv"},
		}},
		"a cour-local number beside its SxxExx copy and an S00 twin": {holders: [][]string{
			{"Show S01E01-E12/Show - 05 (1080p).mkv", "Show S00E01-E12/Show - 05 (1080p).mkv", "Show - S01E05 (1080p).mkv"},
		}},
		"a bare number beside its SxxExx copy": {holders: [][]string{{"Show - 05 (1080p).mkv", "Show - S01E05 (1080p).mkv"}}},
		"one episode beside a two-part episode 0": {holders: [][]string{
			{"Show - S01E05 (1080p).mkv", "Show S01E00 Part A (1080p).mkv", "Show S01E00 Part B (1080p).mkv"},
		}},
		"one episode beside a shared episode 0 folder": {holders: [][]string{
			{"Show - S01E05 (1080p).mkv", "Show S01E00/A.mkv", "Show S01E00/B.mkv"},
		}},
	} {
		holders := tc.holders
		t.Run(name, func(t *testing.T) {
			refs := make([]curatedRef, 0, len(holders))
			for i, files := range holders {
				e := &seadex.Entry{AniListID: i + 1, Torrents: []seadex.Torrent{{}}}
				for _, f := range files {
					e.Torrents[0].Files = append(e.Torrents[0].Files, seadex.File{Name: f, Length: 1 << 30})
				}
				refs = append(refs, curatedRef{entry: e, torrent: &e.Torrents[0]})
			}
			info := func(int) EntryInfo {
				return EntryInfo{TvdbID: routedTvdbID, Seasons: []SeasonRange{{Season: 1, First: 1, Last: 12}, {Season: 2, First: 13, Last: 24}}}
			}
			type report struct{ titlePack, filesPack, corrected bool }
			var reports []report
			audit := titleAudit{
				census: censusOver(map[string][]curatedRef{"k": refs}, info), check: testCheck(t),
				report: func(_ string, titlePack, filesPack, corrected bool) {
					reports = append(reports, report{titlePack, filesPack, corrected})
				},
			}
			if got, judged := audit.served("k", title); got != tc.want || judged != (tc.want != "") {
				t.Errorf("served = %q (judged %v), want %q", got, judged, tc.want)
			}
			var want []report
			if tc.want == "" {
				want = []report{{titlePack: true}}
			}
			if !slices.Equal(reports, want) {
				t.Errorf("reports = %+v, want %+v", reports, want)
			}
		})
	}
}

// TestTitleAuditRevisesALonePack: one holder's files that prove a pack, even
// one that restarts its numbering (an extra numbered like an episode, or a
// bare number beside its S00 copies in either order), support
// the one edit a pack gets, the revision of its numbered files, never an
// unnumbered bonus's, and only on a title that names the whole season.
func TestTitleAuditRevisesALonePack(t *testing.T) {
	restarted := []string{"Show S01E01 (1080p).mkv", "Show S01E02v2 (1080p).mkv", "OVA S01E01 (1080p).mkv"}
	for name, tc := range map[string]struct {
		files       []string
		title, want string
	}{
		"an episode's revision":  {[]string{"Show S01E01v2 (1080p).mkv", "Show S01E02 (1080p).mkv", "OVA S01E01 (1080p).mkv"}, "Show - S01 (1080p) [G]", "Show - S01 [v2] (1080p) [G]"},
		"a bonus's revision":     {[]string{"Show S01E01-E02 (1080p).mkv", "Show S01E02 (1080p).mkv", "Making Of [v2].mkv"}, "Show - S01 (1080p) [G]", "Show - S01 (1080p) [G]"},
		"a season title":         {restarted, "Show - S01 [1080p]", "Show - S01 [v2] [1080p]"},
		"a single-episode title": {restarted, "Show - S01E01 [1080p]", "Show - S01E01 [1080p]"},
		"an exact pack beside a versioned bonus": {
			[]string{"Show S01E01 (1080p).mkv", "Show S01E02 (1080p).mkv", "Making Of [v2].mkv"}, "Show - S01 (1080p) [G]", "Show - S01 (1080p) [G]",
		},
		"a bare number beside its S00 copies and a revised episode": {
			[]string{"Show - 05 (1080p).mkv", "Show S00E01-E12/Show - 05 (1080p).mkv", "Show S00E01-E12/Show S00E05 (1080p).mkv", "Show S01E06v2 (1080p).mkv"},
			"Show - S01 (1080p) [G]", "Show - S01 [v2] (1080p) [G]",
		},
		"S00 copies before a bare number and a revised episode": {
			[]string{"Show S00E01-E12/Show - 05 (1080p).mkv", "Show S00E01-E12/Show S00E05 (1080p).mkv", "Show - 05 (1080p).mkv", "Show S01E06v2 (1080p).mkv"},
			"Show - S01 (1080p) [G]", "Show - S01 [v2] (1080p) [G]",
		},
	} {
		t.Run(name, func(t *testing.T) {
			e := &seadex.Entry{AniListID: 1, Torrents: []seadex.Torrent{{}}}
			for _, f := range tc.files {
				e.Torrents[0].Files = append(e.Torrents[0].Files, seadex.File{Name: f, Length: 1 << 30})
			}
			info := func(int) EntryInfo { return EntryInfo{TvdbID: routedTvdbID} }
			audit := titleAudit{census: censusOver(map[string][]curatedRef{"k": {{entry: e, torrent: &e.Torrents[0]}}}, info), check: testCheck(t)}
			if got, _ := audit.served("k", tc.title); got != tc.want {
				t.Errorf("served(%q) = %q, want %q", tc.title, got, tc.want)
			}
		})
	}
}

// TestTitleAuditReportsAnEpisodeTitleOverAPackInEitherOrder: over a bare
// number, its two S00 copies and a revised episode, in either order, a
// harvested one-episode title is served as written and reported once, as an
// episode title over files that prove a pack.
func TestTitleAuditReportsAnEpisodeTitleOverAPackInEitherOrder(t *testing.T) {
	const title = "Show - S01E06 (1080p) [G]"
	for name, files := range map[string][]string{
		"the bare number first": {"Show - 05 (1080p).mkv", "Show S00E01-E12/Show - 05 (1080p).mkv", "Show S00E01-E12/Show S00E05 (1080p).mkv", "Show S01E06v2 (1080p).mkv"},
		"the S00 copies first":  {"Show S00E01-E12/Show - 05 (1080p).mkv", "Show S00E01-E12/Show S00E05 (1080p).mkv", "Show - 05 (1080p).mkv", "Show S01E06v2 (1080p).mkv"},
	} {
		t.Run(name, func(t *testing.T) {
			e := &seadex.Entry{AniListID: 1, Torrents: []seadex.Torrent{{}}}
			for _, f := range files {
				e.Torrents[0].Files = append(e.Torrents[0].Files, seadex.File{Name: f, Length: 1 << 30})
			}
			info := func(int) EntryInfo { return EntryInfo{TvdbID: routedTvdbID} }
			type report struct{ titlePack, filesPack, corrected bool }
			var reports []report
			audit := titleAudit{
				census: censusOver(map[string][]curatedRef{"k": {{entry: e, torrent: &e.Torrents[0]}}}, info), check: testCheck(t),
				report: func(_ string, titlePack, filesPack, corrected bool) {
					reports = append(reports, report{titlePack, filesPack, corrected})
				},
			}
			if got, judged := audit.served("k", title); got != title || !judged {
				t.Errorf("served = %q (judged %v), want %q as harvested", got, judged, title)
			}
			if want := []report{{filesPack: true}}; !slices.Equal(reports, want) {
				t.Errorf("reports = %+v, want %+v", reports, want)
			}
		})
	}
}

// TestEpisodeTokenBoundary pins where the season/episode tokenizer decides a token
// ENDS, with the boundary being the shared release-name word alphabet
// (nametoken.NonWordEdge) rather than a case-folded [^0-9a-z] class. Dot and hyphen are
// the rows that matter: both are ordinary token boundaries here (a dot-delimited scene
// name and a dash-joined resolution must both yield the bare SxxExx), while the ABSOLUTE
// form's own delimiters deliberately stay narrower than the shared edge - "Show.-.07" is
// not an absolute episode, which is why representativeFile strips the extension before
// running that pattern. A table so the two rules are read side by side.
func TestEpisodeTokenBoundary(t *testing.T) {
	for _, tc := range []struct {
		name string
		file string
		want string
	}{
		// SxxExx: every non-word rune ends the token, underscore included.
		{"dot ends the token", "Show.S01E01.1080p.mkv", "S01E01"},
		{"hyphen ends the token", "Show - S01E07-1080p [G].mkv", "S01E07"},
		{"underscore ends the token", "_Show_S02E05_1080p_.mkv", "S02E05"},
		{"end of name ends the token", "Show S01E01.mkv", "S01E01"},
		{"bracket ends the token", "Show [S01E01][1080p].mkv", "S01E01"},
		{"a letter does not end the token", "Show S01E01p.mkv", ""},
		{"a digit does not end the token", "Show - S01E01-13 [G].mkv", "S01E01-E13"},
		// The absolute "- NN" form: a space or an underscore on both sides of
		// the dash, by policy; an opening bracket may follow the number.
		{"space-delimited absolute episode", "Show - 07.mkv", "- 07"},
		{"a bracket glued to the absolute episode", "Show - 07[BD].mkv", "- 07"},
		{"a parenthesis glued to the absolute episode", "Show - 07(BD).mkv", "- 07"},
		{"underscore-delimited absolute episode", "[Grp]_Show_-_07_(1080p).mkv", "- 07"},
		{"dot-delimited absolute episode is not one", "Show.-.07.mkv", ""},
		{"hyphen-delimited absolute episode is not one", "Show---07.mkv", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := tokenFor(&seadex.Torrent{Files: []seadex.File{{Name: tc.file}}}, &EntryInfo{TvdbID: routedTvdbID}); got != tc.want {
				t.Errorf("token of %q = %q, want %q", tc.file, got, tc.want)
			}
		})
	}
}

// TestHomographVocabularyAgreesWithTheReleaseClassifier is the convergence pin: the
// season/episode tokenizer here and the marker engine in internal/release read ONE name
// vocabulary (internal/nametoken), so a name carrying U+017F (ſ) or U+0130 (İ) means the
// same thing to both. Folding case with a global (?i) on one side and strings.ToLower on
// the other made "ſ01E01" a season-1 token here (ToUpper even served a confident
// "S01E01") and no marker at all there. Each row states the shared rule and both
// readings of the SAME name; row 4 records the half only the classifier can observe (its
// markers contain i and k, the episode tokens do not), so silence is not disagreement.
func TestHomographVocabularyAgreesWithTheReleaseClassifier(t *testing.T) {
	for _, tc := range []struct {
		rule       string
		file       string
		wantMarker string
		wantKind   release.Kind
	}{
		{
			rule:       "U+017F is not the letter s: no season token here, no kbps marker there",
			file:       "Show - \u017f01E01 4500 kbp\u017f [G].mkv",
			wantMarker: "",
			wantKind:   release.KindUnknown,
		},
		{
			rule:       "U+017F ends a token on both sides: the SxxExx stands, the remux marker stands",
			file:       "Show - S01E01\u017f Remux\u017f [G].mkv",
			wantMarker: "S01E01",
			wantKind:   release.KindRemux,
		},
		{
			rule:       "U+0130 continues a word on both sides: neither token can end there",
			file:       "Show - S01E01\u0130 Remux\u0130 [G].mkv",
			wantMarker: "",
			wantKind:   release.KindUnknown,
		},
		{
			rule:       "U+0130 folds onto i for the classifier; the episode tokens carry no i to fold",
			file:       "Show - S01E01 BDR\u0130P [G].mkv",
			wantMarker: "S01E01",
			wantKind:   release.KindEncode,
		},
	} {
		t.Run(tc.rule, func(t *testing.T) {
			if got := tokenFor(&seadex.Torrent{Files: []seadex.File{{Name: tc.file}}}, &EntryInfo{TvdbID: routedTvdbID}); got != tc.wantMarker {
				t.Errorf("token of %+q = %q, want %q", tc.file, got, tc.wantMarker)
			}
			if got := release.Classify(&release.Input{Names: []string{tc.file}}); got.Kind != tc.wantKind {
				t.Errorf("release.Classify(%+q).Kind = %q (%s), want %q", tc.file, got.Kind, got.Reason, tc.wantKind)
			}
		})
	}
}

// TestSynthesizeTitleKeepsOwnSeasonWithoutSeasonFacts pins the feed's
// rendering half: for a series in a non-aired order the feed's EntryInfo
// carries the arr's title and no season facts, so a Monogatari-shaped release
// keeps its own S02 token (pack and single episode alike) and gets no twin.
func TestSynthesizeTitleKeepsOwnSeasonWithoutSeasonFacts(t *testing.T) {
	meta := EntryInfo{Title: "Monogatari", Year: 2009, TvdbID: 102261}
	for _, tc := range []struct {
		name  string
		files []seadex.File
		want  string
	}{
		{name: "pack", files: []seadex.File{
			{Name: "Monogatari - S02E01 (1080p) [Grp].mkv"},
			{Name: "Monogatari - S02E02 (1080p) [Grp].mkv"},
		}, want: "Monogatari S02 1080p [Grp]"},
		{name: "single episode", files: []seadex.File{
			{Name: "Monogatari - S02E05 (1080p) [Grp].mkv"},
		}, want: "Monogatari S02E05 1080p [Grp]"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			torrent := &seadex.Torrent{Files: tc.files, ReleaseGroup: "Grp"}
			if got := synthesizeTitle(torrent, &meta, true); got != tc.want {
				t.Errorf("synthesizeTitle = %q, want %q", got, tc.want)
			}
			if twin := twinTitle(torrent, &meta); twin != "" {
				t.Errorf("twinTitle = %q, want none", twin)
			}
		})
	}
}

// TestAShowTitleIsServedWhateverSonarrReadsInIt: an entry with a show title
// is served under it with the season or episodes its files and mapping prove,
// else those every file states, else alone, though a Sonarr line reads a
// revision, an episode, another series or nothing in that title.
func TestAShowTitleIsServedWhateverSonarrReadsInIt(t *testing.T) {
	season1 := func(title string) EntryInfo {
		return EntryInfo{TvdbID: routedTvdbID, Title: title, Kind: KindSeries, Season: 1, SeasonKnown: true}
	}
	noRoute, nonAired := season1("Show"), season1("Show")
	noRoute.TvdbID = 0
	nonAired.NonAiredOrder = true
	long := strings.Repeat("x", episode.MaxNameLen)
	revised := filesTorrent("Show - S01E01v2.mkv")
	revised.ReleaseGroup = ""
	for name, tc := range map[string]struct {
		meta EntryInfo
		want string
		tor  seadex.Torrent
	}{
		"a word that reads as a revision":            {season1("The Proper Show"), "The Proper Show S01E05 1080p [G]", filesTorrent("Show - S01E05 (1080p) [G].mkv")},
		"a rune the reader refuses":                  {season1("Show \u0130"), "Show \u0130 S01E05 1080p [G]", filesTorrent("Show - S01E05 (1080p) [G].mkv")},
		"a title too long to read":                   {season1(long), long + " S01E05 1080p [G]", filesTorrent("Show - S01E05 (1080p) [G].mkv")},
		"a revision no flag lets the title carry":    {season1("Show"), "Show S01E01", revised},
		"no place, and a number Sonarr reads as one": {season1("Mob Psycho 100"), "Mob Psycho 100 1080p [G]", filesTorrent("Mob Psycho 100 (1080p) [G].mkv")},
		"no place, and a name v5 reads as another":   {season1("Three Little Ghosts"), "Three Little Ghosts 1080p [G]", filesTorrent("Three Little Ghosts (1080p) [G].mkv")},
		"a special only its file states": {
			EntryInfo{TvdbID: routedTvdbID, Title: "Kill la Kill", Kind: KindSeries, SeasonKnown: true},
			"Kill la Kill S00E01 1080p BluRay [G]", filesTorrent("[G] Kill la Kill - S00E01 (BD 1080p).mkv"),
		},
		"two seasons are no place":       {season1("Show"), "Show 1080p [G]", filesTorrent("Show - S01E12 (1080p).mkv", "Show - S02E01 (1080p).mkv")},
		"episodes 0 and 1 are no season": {season1("Show"), "Show 1080p [G]", filesTorrent("Show - S01E00 (1080p).mkv", "Show - S01E01 (1080p).mkv")},
		"no Sonarr route is no place":    {noRoute, "Show 1080p [G]", filesTorrent("Show - S01E05 (1080p) [G].mkv")},
		"a non-aired order is no place":  {nonAired, "Show 1080p [G]", filesTorrent("Show - S01E05 (1080p) [G].mkv")},
	} {
		t.Run(name, func(t *testing.T) {
			if got := synthesizeTitle(&tc.tor, &tc.meta, true); got != tc.want {
				t.Errorf("RSS title = %q, want %q", got, tc.want)
			}
		})
	}
}

// TestAFileNameKeepsOnlyAPlaceItCanStand: an entry with no show title is
// served under its file's name: with the place files and mapping prove, else
// the one every file states, else with every number and the separators around
// it taken out and the rest kept. A name that is only its number gives the
// release group, then the name itself.
func TestAFileNameKeepsOnlyAPlaceItCanStand(t *testing.T) {
	routed := EntryInfo{TvdbID: routedTvdbID}
	season1 := EntryInfo{TvdbID: routedTvdbID, Season: 1, SeasonKnown: true}
	special := EntryInfo{TvdbID: routedTvdbID, SeasonKnown: true}
	nonAired := EntryInfo{TvdbID: routedTvdbID, NonAiredOrder: true}
	noGroup := filesTorrent("S01E05.mkv")
	noGroup.ReleaseGroup = ""
	for name, tc := range map[string]struct {
		want     string
		tor      seadex.Torrent
		meta     EntryInfo
		disputed bool
	}{
		"one episode":                    {tor: filesTorrent("[Grp] Show - S01E05 [1080p].mkv"), meta: routed, want: "[Grp] Show - S01E05 [1080p]"},
		"one absolute number":            {tor: filesTorrent("[Grp] Show - 05 [1080p].mkv"), meta: routed, want: "[Grp] Show - 05 [1080p]"},
		"one episode of another season":  {tor: filesTorrent("Show - S01E05 (1080p).mkv"), meta: EntryInfo{TvdbID: routedTvdbID, Season: 3, SeasonKnown: true}, want: "Show - S03E05 (1080p)"},
		"a season":                       {tor: filesTorrent("Show - S01E01 (1080p).mkv", "Show - S01E02 (1080p).mkv"), meta: routed, want: "Show - S01 (1080p)"},
		"a season with its double space": {tor: filesTorrent("[Grp]  Show - 05 (1080p).mkv", "[Grp]  Show - 06 (1080p).mkv"), meta: season1, want: "[Grp]  Show S01 (1080p)"},
		"a revised season":               {tor: filesTorrent("Show S01E01v2 (1080p).mkv", "Show S01E02 (1080p).mkv"), meta: season1, want: "Show S01 [v2] (1080p)"},

		"a special only its file states": {tor: filesTorrent("Triage.X.S00E01.1080p.BluRay.x265-Headpatter.mkv"), meta: special, want: "Triage.X.S00E01.1080p.BluRay.x265-Headpatter"},
		"a run of specials only its files state": {
			tor: filesTorrent(
				"Mobile.Suit.Gundam.Wing.S00E02.1080p.BluRay-G.mkv", "Mobile.Suit.Gundam.Wing.S00E01.1080p.BluRay-G.mkv",
				"Mobile.Suit.Gundam.Wing.S00E03.1080p.BluRay-G.mkv", "Mobile.Suit.Gundam.Wing.S00E04.1080p.BluRay-G.mkv",
			), meta: special, want: "Mobile.Suit.Gundam.Wing.S00E01-E04.1080p.BluRay-G",
		},
		"a disputed special its file states": {tor: filesTorrent("Show S00E03 (1080p).mkv"), meta: offeredSpecial(false, 1, 5), disputed: true, want: "Show S00E03 (1080p)"},

		"specials with a gap":               {tor: filesTorrent("Show S00E01 (1080p).mkv", "Show S00E03 (1080p).mkv"), meta: special, want: "Show (1080p)"},
		"a special beside a file with none": {tor: filesTorrent("Show S00E01 (1080p).mkv", "Show Making Of (1080p).mkv"), meta: special, want: "Show (1080p)"},
		"episodes 0 and 1":                  {tor: filesTorrent("Show S01E00 (1080p).mkv", "Show S01E01 (1080p).mkv"), meta: season1, want: "Show (1080p)"},
		"files whose episodes overlap":      {tor: filesTorrent("Show S01E01-E02 (1080p).mkv", "Show S01E02-E03 (1080p).mkv"), meta: routed, want: "Show (1080p)"},
		"a season in words, no route":       {tor: filesTorrent("[G] Show Season 2 - 05 [1080p].mkv"), meta: EntryInfo{}, want: "[G] Show [1080p]"},
		"a range of seasons, no route":      {tor: filesTorrent("Show S01-S02 - 05 (1080p).mkv"), meta: EntryInfo{}, want: "Show (1080p)"},
		"seasons named twice, no route":     {tor: filesTorrent("Show Season 1-Season 2 (1080p).mkv"), meta: EntryInfo{}, want: "Show (1080p)"},
		"seasons side by side, no route":    {tor: filesTorrent("Show S01 S02 (1080p).mkv"), meta: EntryInfo{}, want: "Show (1080p)"},
		"another season and no episode":     {tor: filesTorrent("Show S02 Extras (1080p).mkv"), meta: EntryInfo{TvdbID: routedTvdbID, Season: 1, SeasonKnown: true}, want: "Show Extras (1080p)"},
		"a season in brackets, no route":    {tor: filesTorrent("Show [Season 2] - 05 (1080p).mkv"), meta: EntryInfo{}, want: "Show (1080p)"},
		"nothing but numbers, no route":     {tor: filesTorrent("S01E01 Season 2.mkv"), meta: EntryInfo{}, want: "G"},
		"a season and no episode, no route": {tor: filesTorrent("Show S02 Extras (1080p).mkv"), meta: EntryInfo{}, want: "Show Extras (1080p)"},
		"one episode twice":                 {tor: filesTorrent("Show S01E05 (1080p).mkv", "Show S01E05 (720p).mkv"), meta: routed, want: "Show S01E05 (1080p)"},
		"a season the entry is not on":      {tor: filesTorrent("Show OVA - S01E01 (1080p).mkv"), meta: special, want: "Show OVA (1080p)"},
		"two seasons": {
			tor:  filesTorrent("D.Gray-man (2006) - S01E01 - (DVD Remux 480p).mkv", "D.Gray-man (2006) - S02E52 - (DVD Remux 480p).mkv"),
			meta: season1, want: "D.Gray-man (2006) (DVD Remux 480p)",
		},
		"no Sonarr route":                    {tor: filesTorrent("Show S01E05 (1080p).mkv"), meta: EntryInfo{}, want: "Show (1080p)"},
		"a non-aired order":                  {tor: filesTorrent("Show S01E05 (1080p).mkv"), meta: nonAired, want: "Show (1080p)"},
		"holders that dispute a special":     {tor: filesTorrent("Show OVA - 01 (1080p).mkv"), meta: offeredSpecial(false, 1, 5), disputed: true, want: "Show OVA (1080p)"},
		"two numbers apart":                  {tor: filesTorrent("Show S02E00 Cut - S01E05 (1080p).mkv"), meta: EntryInfo{}, want: "Show Cut (1080p)"},
		"two absolute numbers in a row":      {tor: filesTorrent("Show - 01 - 02 (1080p).mkv"), meta: EntryInfo{}, want: "Show (1080p)"},
		"a bracket glued to an absolute one": {tor: filesTorrent("[G]Show - 01[BD].mkv"), meta: EntryInfo{}, want: "[G]Show [BD]"},
		"a bracket glued to an episode":      {tor: filesTorrent("Show S01E05[1080p].mkv"), meta: EntryInfo{}, want: "Show [1080p]"},
		"a number that starts the subtitle":  {tor: filesTorrent("Show - S01E05 100 Ways (1080p).mkv"), meta: EntryInfo{}, want: "Show 100 Ways (1080p)"},
		"a season beside an absolute number": {tor: filesTorrent("[Grp] Show S2 - 05 (1080p).mkv"), meta: EntryInfo{}, want: "[Grp] Show (1080p)"},
		"files with no number": {
			tor: filesTorrent("Show Part A (1080p).mkv", "Show Part B (1080p).mkv"), meta: special, want: "Show Part A (1080p)",
		},
		"only a number, with a release group": {tor: filesTorrent("S01E05.mkv"), meta: EntryInfo{}, want: "G"},
		"only a number, with none":            {tor: noGroup, meta: EntryInfo{}, want: "S01E05"},
	} {
		t.Run(name, func(t *testing.T) {
			if got := synthesizeTitle(&tc.tor, &tc.meta, !tc.disputed); got != tc.want {
				t.Errorf("RSS title = %q, want %q", got, tc.want)
			}
		})
	}
}

// TestTitlesCarryTheMapsEpisodes: a single's or a half season's placement is
// the map's TVDB episodes, whatever the file counts by.
func TestTitlesCarryTheMapsEpisodes(t *testing.T) {
	pack := func(format string, first, last int) seadex.Torrent {
		var names []string
		for n := first; n <= last; n++ {
			names = append(names, fmt.Sprintf(format, n))
		}
		return filesTorrent(names...)
	}
	entry := func(season int, ranges ...SeasonRange) EntryInfo {
		return EntryInfo{Title: "Show", Kind: KindSeries, TvdbID: routedTvdbID, Season: season, SeasonKnown: season > 0, Seasons: ranges}
	}
	second := entry(2, SeasonRange{Season: 2, First: 1, Last: 12, Episode: 1})
	half := entry(1, SeasonRange{Season: 1, First: 1, Last: 12, Episode: 13, Part: true})
	long := entry(0, SeasonRange{Season: 1, First: 1, Last: 26, Episode: 1}, SeasonRange{Season: 2, First: 27, Last: 50, Episode: 1})
	for name, tc := range map[string]struct {
		want string
		tor  seadex.Torrent
		info EntryInfo
	}{
		"a bare number of season 2":             {tor: pack("Show - %02d.mkv", 10, 10), info: second, want: "Show S02E10 [G]"},
		"a bare number of a second half":        {tor: pack("Show - %02d.mkv", 3, 3), info: half, want: "Show S01E15 [G]"},
		"a bare number over two seasons":        {tor: pack("Show - %02d.mkv", 30, 30), info: long, want: "Show S02E04 [G]"},
		"a number the entry does not reach":     {tor: pack("Show - %02d.mkv", 22, 22), info: second, want: "Show - 22 [G]"},
		"an episode the map gives no number":    {tor: pack("Show - %02d.mkv", 3, 3), info: entry(2, SeasonRange{Season: 2, First: 1, Last: 12}), want: "Show [G]"},
		"a file that counts its own season":     {tor: pack("Show S01E%02d.mkv", 3, 3), info: half, want: "Show S01E15 [G]"},
		"a file with the TVDB number":           {tor: pack("Show S01E%02d.mkv", 15, 15), info: half, want: "Show S01E15 [G]"},
		"a file under another season's number":  {tor: pack("Show S01E%02d.mkv", 4, 4), info: second, want: "Show S02E04 [G]"},
		"a second half as a pack":               {tor: pack("Show - %02d.mkv", 1, 12), info: half, want: "Show S01E13-E24 [G]"},
		"a pack of the season and of the entry": {tor: pack("Show S01E%02d.mkv", 1, 24), info: half, want: "Show S01 [G]"},
		"a whole season as a pack":              {tor: pack("Show - %02d.mkv", 1, 12), info: second, want: "Show S02 [G]"},
	} {
		t.Run(name, func(t *testing.T) {
			if got := synthesizeTitle(&tc.tor, &tc.info, true); got != tc.want {
				t.Errorf("RSS title = %q, want %q", got, tc.want)
			}
		})
	}
}
