package indexer

import (
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/cplieger/seadex-scout/internal/payload"
	"github.com/cplieger/seadex-scout/internal/release"
	"github.com/cplieger/seadex-scout/internal/seadex"
)

// These tests pin one rule: a journal decision is taken or undone only on the
// evidence that entitles it. The cache keeps the tracker's raw title; every
// pass holds each item's whole holder set and decides its title afresh.

// evidenceRaw is the harvested title, evidenceEdit its correction to the
// torrent's one episode, and evidenceRender the item's own title, which it
// keeps where the harvested one is withheld (the torrent names no group, and
// no resolution, so its own title does not stand).
const (
	evidenceHash   = "0123456789abcdef0123456789abcdef01234567"
	evidenceRaw    = "Show S02 1080p [Grp]"
	evidenceEdit   = "Show S02E05 1080p [Grp]"
	evidenceRender = "Show S02E05"
)

// evidenceTorrent is one Nyaa view id's single-episode torrent, the release
// the tests journal.
func evidenceTorrent(view, hash string) seadex.Torrent {
	return seadex.Torrent{
		Tracker: "Nyaa", URL: "https://nyaa.si/view/" + view, InfoHash: hash,
		Files: []seadex.File{{Length: 1 << 30, Name: "Show - S02E05.mkv"}},
	}
}

// evidenceInfo resolves AniList 1 and 4 to season 2 and every other entry to
// season 1, all under the show title "Show".
func evidenceInfo(alID int) EntryInfo {
	season := 1
	if alID == 1 || alID == 4 {
		season = 2
	}
	return EntryInfo{TvdbID: routedTvdbID, Title: "Show", Kind: KindSeries, Season: season, SeasonKnown: true}
}

// evidenceWriter seeds a snapshot whose cache holds the raw tracker title of
// nyaa:500 and returns a writer on it.
func evidenceWriter(t *testing.T) (*FeedWriter, string) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "feed.json")
	writeSnapshotFile(t, path, &snapshot{Titles: map[string]string{"nyaa:500": evidenceRaw}})
	return newTestWriter(path, "", false), path
}

func evidenceEntry(alID int, torrents ...seadex.Torrent) seadex.Entry {
	return seadex.Entry{AniListID: alID, Torrents: torrents}
}

// servedTitle runs one pass of kind and returns nyaa:500's persisted title.
func servedTitle(t *testing.T, w *FeedWriter, path string, kind Pass, entries ...seadex.Entry) journalItem {
	t.Helper()
	if err := w.Rebuild(t.Context(), entries, FeedInfo{Entry: evidenceInfo}, kind); err != nil {
		t.Fatalf("pass: %v", err)
	}
	snap := readSnapshotFile(t, path)
	if got := snap.Titles["nyaa:500"]; got != evidenceRaw {
		t.Errorf("cache = %q, want the raw tracker title %q", got, evidenceRaw)
	}
	return journalItemForKey(t, snap.NyaaFeed, "nyaa:500")
}

// TestHarvestedEditFollowsItsEvidence walks one edit through its life, a
// quick pass deciding it as the full pass does: made on one holder, taken back
// when a holder that disputes the season joins, made again once that holder is
// gone, kept beside an agreeing holder, and undone by a full pass that holds
// the disputing holder. Taken back, the whole-season title over one episode
// is withheld and the item keeps its own title.
func TestHarvestedEditFollowsItsEvidence(t *testing.T) {
	w, path := evidenceWriter(t)
	tor := evidenceTorrent("500", evidenceHash)
	steps := []struct {
		name    string
		kind    Pass
		entries []seadex.Entry
		want    string
	}{
		{"full, one holder", FullPass, []seadex.Entry{evidenceEntry(1, tor)}, evidenceEdit},
		{"quick, a disputing holder joins", QuickPass, []seadex.Entry{evidenceEntry(1, tor), evidenceEntry(2, tor)}, evidenceRender},
		{"quick, the disputing holder gone", QuickPass, []seadex.Entry{evidenceEntry(1, tor)}, evidenceEdit},
		{"quick, an agreeing holder joins", QuickPass, []seadex.Entry{evidenceEntry(1, tor), evidenceEntry(4, tor)}, evidenceEdit},
		{"full, both holders", FullPass, []seadex.Entry{evidenceEntry(1, tor), evidenceEntry(2, tor)}, evidenceRender},
	}
	for _, s := range steps {
		if got := servedTitle(t, w, path, s.kind, s.entries...).Title; got != s.want {
			t.Errorf("%s: title = %q, want %q", s.name, got, s.want)
		}
	}
}

// TestHashHoldersDisputeAnEdit: a holder that shares only the info hash
// (another key) disputes the season as a key holder does, also when the
// occurrence the item renders from carries no hash and a sibling under the
// same key names it: the edit is vetoed, so an uncorrected whole-season title over one episode is withheld (judge), and the item keeps its own title.
func TestHashHoldersDisputeAnEdit(t *testing.T) {
	t.Run("the rendered occurrence carries the hash", func(t *testing.T) {
		w, path := evidenceWriter(t)
		item := servedTitle(t, w, path, FullPass,
			evidenceEntry(1, evidenceTorrent("500", evidenceHash)), evidenceEntry(3, evidenceTorrent("501", evidenceHash)))
		if item.Title != evidenceRender {
			t.Errorf("title = %q, want the item's own %q (the hash holder resolves to season 1)", item.Title, evidenceRender)
		}
	})
	t.Run("only a sibling occurrence carries it", func(t *testing.T) {
		w, path := evidenceWriter(t)
		item := servedTitle(t, w, path, FullPass,
			evidenceEntry(1, evidenceTorrent("500", "")), evidenceEntry(4, evidenceTorrent("500", evidenceHash)),
			evidenceEntry(3, evidenceTorrent("501", evidenceHash)))
		if item.Title != evidenceRender {
			t.Errorf("title = %q, want the item's own %q (the sibling's hash names the disputing holder)", item.Title, evidenceRender)
		}
	})
}

// TestTitleAuditDisputeWithholdsTheSeasonTitle: a vetoed edit makes the
// whole decision Unknown, so neither the correction nor the payload's
// revision is written; the warning still fires, uncorrected, and the
// whole-season title over one episode is withheld.
func TestTitleAuditDisputeWithholdsTheSeasonTitle(t *testing.T) {
	v2 := release.Revision{Version: 2, Marker: release.RevisionVersion}
	e5 := fileFacts{Grade: packEvidenceSingle, Span: payload.EpisodeSpan{Season: 1, First: 5, Last: 5}, Revision: v2}
	e6 := e5
	e6.Span.First, e6.Span.Last = 6, 6
	tests := []struct {
		name   string
		census packCensus
	}{
		{"a holder resolved to another season", factsCensus(e5, 1)},
		{"holders naming different episodes", packCensus{holders: []holderWord{{files: e5, veto: seasonVeto{count: true}}, {files: e6, veto: seasonVeto{count: true}}}}},
		{"an identity known by two hashes", packCensus{holders: []holderWord{{files: e5, veto: seasonVeto{count: true}}}, hashes: 2}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var reports []bool
			audit := titleAudit{
				census: map[string]packCensus{"k": tt.census},
				check:  testCheck(t),
				report: func(_ string, titlePack, _, corrected bool) { reports = append(reports, titlePack && !corrected) },
			}
			if got, judged := audit.served("k", evidenceRaw); got != "" || judged {
				t.Errorf("served = %q, %v, want nothing served: neither the edit nor %q", got, judged, evidenceRaw)
			}
			if len(reports) != 1 || !reports[0] {
				t.Errorf("reports = %v, want one uncorrected whole-season report", reports)
			}
		})
	}
}

// TestTitleAuditRefusesAOneSeasonClaimOverTwoSeasons: files naming two real
// seasons withhold a title stating one, edited or not, and keep a title
// stating several or one episode; a special beside one real season's pack
// is no second season, so that pack's title gets its revision.
func TestTitleAuditRefusesAOneSeasonClaimOverTwoSeasons(t *testing.T) {
	const raw, several = "Show S01 [Blu-ray]", "Show S01-S02 [Blu-ray]"
	for _, tc := range []struct {
		name, raw, want string
		files           []string
	}{
		{"two real seasons", raw, "", []string{"Show - S01E12v2.mkv", "Show - S02E01v2.mkv"}},
		{"two real seasons, one of them with two episodes", raw, "", []string{"Show - S01E01.mkv", "Show - S01E02.mkv", "Show - S02E01.mkv"}},
		{"two real seasons under a title naming both", several, several, []string{"Show - S01E01.mkv", "Show - S01E02.mkv", "Show - S02E01.mkv"}},
		{"two real seasons under a title naming one episode", "Show S01E12 [Blu-ray]", "Show S01E12 [Blu-ray]", []string{"Show - S01E12v2.mkv", "Show - S02E01v2.mkv"}},
		{"a special and one real season", raw, "Show S01 [v2] [Blu-ray]", []string{"Show - S00E01v2.mkv", "Show - S01E01v2.mkv", "Show - S01E02v2.mkv"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			files := make([]seadex.File, 0, len(tc.files))
			for _, n := range tc.files {
				files = append(files, seadex.File{Name: n, Length: 1 << 30})
			}
			e := &seadex.Entry{AniListID: 1}
			census := censusOver(map[string][]curatedRef{"k": {{entry: e, torrent: &seadex.Torrent{Files: files}}}}, routedInfo)
			if got, _ := (titleAudit{census: census, check: testCheck(t)}).served("k", tc.raw); got != tc.want {
				t.Errorf("served = %q, want %q", got, tc.want)
			}
		})
	}
}

// TestTitleAuditWarnsOnAWholeSeasonReadingThatIsNotPlain: a title
// one rule reads as the whole season, and others as an episode, is never
// edited, even where the payload's revision could be written; it is
// reported once, uncorrected, and over one episode withheld, since Sonarr
// may take the episode for the season.
func TestTitleAuditWarnsOnAWholeSeasonReadingThatIsNotPlain(t *testing.T) {
	const raw = "[Grp] Show S01 - E02 [1080p]"
	var reports []bool
	audit := titleAudit{
		census: map[string]packCensus{"k": factsCensus(fileFacts{
			Grade: packEvidenceSingle, Span: payload.EpisodeSpan{Season: 1, First: 2, Last: 2},
			Revision: release.Revision{Version: 2, Marker: release.RevisionVersion},
		})},
		check:  testCheck(t),
		report: func(_ string, titlePack, _, corrected bool) { reports = append(reports, titlePack && !corrected) },
	}
	if got, judged := audit.served("k", raw); got != "" || judged {
		t.Errorf("served = %q (judged %v), want nothing served", got, judged)
	}
	if len(reports) != 1 || !reports[0] {
		t.Errorf("reports = %v, want one uncorrected whole-season report", reports)
	}
}

// TestTitleAuditKeepsTheBuiltTitleOverSeveralSeasonsOfOneEpisode: a harvested
// title naming several whole seasons over files that prove they are no whole
// season is not served and is reported once, uncorrected, so the item keeps
// the title this app built.
func TestTitleAuditKeepsTheBuiltTitleOverSeveralSeasonsOfOneEpisode(t *testing.T) {
	const built, raw = "Show S01E02 1080p [Grp]", "Show S01-S02 1080p [Grp]"
	var reports []bool
	audit := titleAudit{
		census: map[string]packCensus{"k": factsCensus(fileFacts{Grade: packEvidenceSingle, Span: payload.EpisodeSpan{Season: 1, First: 2, Last: 2}})},
		check:  testCheck(t),
		report: func(_ string, titlePack, _, corrected bool) { reports = append(reports, titlePack && !corrected) },
	}
	items := []journalItem{{Key: "k", Title: built}}
	applyTitles(items, map[string]string{"k": raw}, audit)
	if items[0].Title != built {
		t.Errorf("served title = %q, want the built %q kept over %q", items[0].Title, built, raw)
	}
	if len(reports) != 1 || !reports[0] {
		t.Errorf("reports = %v, want one uncorrected whole-season report", reports)
	}
}

// TestVetoesFoldsCoverage: an edit whose basis states no readable coverage
// is vetoed by two held holders whose readable coverages differ, and kept by
// one alone.
func TestVetoesFoldsCoverage(t *testing.T) {
	b := titleBasis{Files: fileFacts{Grade: packEvidencePack}}
	pack := func(coverage string) holderWord {
		return holderWord{files: fileFacts{Grade: packEvidencePack, Coverage: coverage}}
	}
	if c := (packCensus{holders: []holderWord{pack("a")}}); c.vetoes(&b) {
		t.Error("one readable coverage against an unreadable basis vetoed, want it kept")
	}
	if c := (packCensus{holders: []holderWord{pack("a"), pack(""), pack("b")}}); !c.vetoes(&b) {
		t.Error("two different readable coverages kept the edit, want it vetoed")
	}
}

// TestASnapshotIsServedWhateverItsStamps: a snapshot is served as it was
// written, whichever stamps its rows and records carry: every row, and every
// record's swap title and twin. Titles under the "titles" key, which older
// builds edited, are not read as harvested ones.
func TestASnapshotIsServedWhateverItsStamps(t *testing.T) {
	seen := time.Now().UTC().Add(-time.Hour).Format(time.RFC3339)
	doc := `{"version":2,` +
		`"owners":{"1":[{"key":"nyaa:500","title":"Show S02E05 1080p","non_film":true}],` +
		`"2":[{"key":"nyaa:501","title":"Other S01E01 1080p","title_policy":` + stampJSON + `,"non_film":true}],` +
		`"3":[{"key":"nyaa:502","sonarr_title":"Initial D S03E01-E02 1080p [GrpA]","title_policy":9}]},` +
		`"published":{"nyaa:500":true},` +
		`"titles":{"nyaa:500":"Show S02E05 1080p","nyaa:501":"old"},"harvested_titles":{"nyaa:501":"Other S01 1080p"},` +
		`"nyaa_feed":[{"FirstSeen":"` + seen + `","Key":"nyaa:500","Title":"Show S02E05 1080p","GUID":"https://nyaa.si/view/500"},` +
		`{"FirstSeen":"` + seen + `","TitlePolicy":` + stampJSON + `,"Key":"nyaa:501","Title":"Other","GUID":"https://nyaa.si/view/501"},` +
		`{"FirstSeen":"` + seen + `","TitlePolicy":9,"Key":"nyaa:502","Title":"Initial D Third Stage (2001) 1080p [GrpA]","GUID":"https://nyaa.si/view/502"}],` +
		`"ab_feed":[]}`
	path := filepath.Join(t.TempDir(), "feed.json")
	if err := os.WriteFile(path, []byte(doc), 0o600); err != nil {
		t.Fatalf("write snapshot: %v", err)
	}
	snap := decodedSnapshot(t, path)
	if got := snap.Titles; len(got) != 1 || got["nyaa:501"] != "Other S01 1080p" {
		t.Errorf("harvested titles = %v, want only harvested_titles read", got)
	}
	set := projectCuration(snap.Owners)
	for page, want := range map[string][2]string{
		"https://nyaa.si/view/500": {"Show S02E05 1080p", ""},
		"https://nyaa.si/view/501": {"Other S01E01 1080p", ""},
		"https://nyaa.si/view/502": {"", "Initial D S03E01-E02 1080p [GrpA]"},
	} {
		if v := set.lookup(upstreamNyaa, "", page, page); !v.matched || v.title != want[0] || v.sonarrTitle != want[1] {
			t.Errorf("lookup(%s) = %+v, want a match with swap title %q and twin %q", page, v, want[0], want[1])
		}
	}
	got := titlesOf(served(t, path, requesterMovies))
	if want := []string{"Show S02E05 1080p", "Other", "Initial D Third Stage (2001) 1080p [GrpA]"}; !slices.Equal(got, want) {
		t.Errorf("RSS serves %q, want every row %q", got, want)
	}
}

// TestSeasonCountsReadsEachFileOwnKey: a batch directory named for
// an SxxExx range does not speak for absolute-numbered files inside it, so
// the map's range labels the pack.
func TestSeasonCountsReadsEachFileOwnKey(t *testing.T) {
	tor := &seadex.Torrent{Files: []seadex.File{
		{Name: "Show S01E01-E12 [Grp]/Show - 13 (1080p).mkv"},
		{Name: "Show S01E01-E12 [Grp]/Show - 14 (1080p).mkv"},
	}}
	s, ok := packSeasonNumber(tor, &EntryInfo{TvdbID: routedTvdbID, Seasons: []SeasonRange{{Season: 2, First: 13, Last: 24}}})
	if !ok || s != 2 {
		t.Errorf("packSeasonNumber = %d, %v, want 2, true (the range, not the directory's S01)", s, ok)
	}
}

// TestRepresentativeFileReadsEachFileOwnKey: a batch directory named for an
// SxxExx range does not make a file numbered on its own an SxxExx file.
func TestRepresentativeFileReadsEachFileOwnKey(t *testing.T) {
	files := []seadex.File{
		{Name: "Show S01E01-E12 [Grp]/Show - 13 (1080p).mkv", Length: 1 << 30},
		{Name: "Show - S01E05 (1080p).mkv", Length: 1 << 30},
	}
	if got, want := representativeFile(files), "Show - S01E05 (1080p).mkv"; got != want {
		t.Errorf("representativeFile = %q, want %q (the file with its own SxxExx token)", got, want)
	}
}

// TestDirectoryOnlyEpisodesAgreeOnlyOnTheirSeason: two holders whose only
// episode token is their one file's directory agree only when they name the
// same season too, so a whole-season title over two seasons' files is never
// corrected (and, over one episode each, withheld), and over one season's it
// is corrected.
func TestDirectoryOnlyEpisodesAgreeOnlyOnTheirSeason(t *testing.T) {
	const raw = "Show - S01 (1080p) [G]"
	listing := func(alID int, dir string) curatedRef {
		e := &seadex.Entry{AniListID: alID, Torrents: []seadex.Torrent{{
			Tracker: "Nyaa", URL: "https://nyaa.si/view/7", ReleaseGroup: "G",
			Files: []seadex.File{{Length: 1 << 30, Name: dir + "/video.mkv"}},
		}}}
		return curatedRef{entry: e, torrent: &e.Torrents[0]}
	}
	s1, s2 := listing(1, "Show - S01E07 (1080p) [G]"), listing(2, "Show - S02E07 (1080p) [G]")
	for _, ref := range []curatedRef{s1, s2} {
		if g, cov := packEvidenceOf(ref.torrent), coverageOf(ref.torrent.Files); g != packEvidenceSingle || cov == "" {
			t.Fatalf("fixture %q: grade %v, coverage %q; want one episode its directory states", ref.torrent.Files[0].Name, packEvidenceName(g), cov)
		}
	}
	w1, w2 := holderWordOf(s1, entryInfoFunc(nil)), holderWordOf(s2, entryInfoFunc(nil))
	if w1.files.agrees(&w2.files) {
		t.Errorf("files %+v and %+v agree, want the seasons to disagree", w1.files, w2.files)
	}
	for _, tc := range []struct {
		name string
		refs []curatedRef
		want string
	}{
		{"two seasons withhold the raw title", []curatedRef{s1, s2}, ""},
		{"one season is corrected", []curatedRef{s1, listing(3, "Show - S01E07 (1080p) [G]")}, "Show - S01E07 (1080p) [G]"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			census := censusOver(map[string][]curatedRef{"nyaa:7": tc.refs}, routedInfo)
			if got, judged := (titleAudit{census: census, check: testCheck(t)}).served("nyaa:7", raw); judged != (tc.want != "") || got != tc.want {
				t.Errorf("served = %q (judged %v), want %q", got, judged, tc.want)
			}
		})
	}
}

// TestAnEditNeverKeepsASeasonTheFilesContradict: over one episode whose
// files state season 2, with no resolved mapping season, a season 1 title is
// never corrected to S01E07, and is withheld: Sonarr would take the episode
// for season 1's, or for season 1; files stating season 1, or an absolute
// number (which states no season), are corrected.
func TestAnEditNeverKeepsASeasonTheFilesContradict(t *testing.T) {
	const raw = "Show - S01 (1080p) [G]"
	for _, tc := range []struct {
		name, file, want string
	}{
		{"the file's own token names season 2", "Show - S02E07 (1080p) [G].mkv", ""},
		{"the directory names season 2", "Show - S02E07 (1080p) [G]/video.mkv", ""},
		{"the file names season 1", "Show - S01E07 (1080p) [G].mkv", "Show - S01E07 (1080p) [G]"},
		{"an absolute number names no season", "Show - 07 (1080p) [G].mkv", "Show - S01E07 (1080p) [G]"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e := &seadex.Entry{AniListID: 1, Torrents: []seadex.Torrent{{
				Tracker: "Nyaa", URL: "https://nyaa.si/view/7", ReleaseGroup: "G",
				Files: []seadex.File{{Length: 1 << 30, Name: tc.file}},
			}}}
			census := censusOver(map[string][]curatedRef{"nyaa:7": {{entry: e, torrent: &e.Torrents[0]}}}, routedInfo)
			if got, judged := (titleAudit{census: census, check: testCheck(t)}).served("nyaa:7", raw); judged != (tc.want != "") || got != tc.want {
				t.Errorf("served = %q (judged %v), want %q", got, judged, tc.want)
			}
		})
	}
}

// TestAPackEditNeverKeepsASeasonTheFilesContradict: over a pack whose files
// name season 2 at revision 2, with no resolved mapping season, a season 1
// title is served as written, never given the payload's revision token;
// files naming season 1, an absolute-numbered pack (which names no season)
// and a resolved season 1 (cour-local numbering wins) take the token. Two
// specials beside a batch folder are no pack (specials supply no season's
// count), so they give no token either.
func TestAPackEditNeverKeepsASeasonTheFilesContradict(t *testing.T) {
	const raw = "Show - S01 (1080p) [G]"
	const revised = "Show - S01 [v2] (1080p) [G]"
	pack := func(first, second string) []seadex.File {
		return []seadex.File{{Length: 1 << 30, Name: first}, {Length: 1 << 30, Name: second}}
	}
	seasonTwo := pack("Show - S02E01v2 (1080p) [G].mkv", "Show - S02E02 (1080p) [G].mkv")
	for _, tc := range []struct {
		name  string
		files []seadex.File
		info  EntryInfo
		want  string
		grade packEvidence
	}{
		{"the files name season 2", seasonTwo, EntryInfo{}, raw, packEvidencePack},
		{"the files name season 1", pack("Show - S01E01v2 (1080p) [G].mkv", "Show - S01E02 (1080p) [G].mkv"), EntryInfo{}, revised, packEvidencePack},
		{"an absolute-numbered pack names no season", pack("Show - 01v2 (1080p) [G].mkv", "Show - 02 (1080p) [G].mkv"), EntryInfo{}, revised, packEvidencePack},
		{"a resolved season 1 wins over the files", seasonTwo, EntryInfo{TvdbID: routedTvdbID, Season: 1, SeasonKnown: true}, revised, packEvidencePack},
		{"a batch folder's season beside files naming season 0", []seadex.File{
			{Length: 1 << 30, Name: "Show S01E01-E12/Show S00E01v2 (1080p) [G].mkv"},
			{Length: 1 << 30, Name: "Show S01E01-E12/Show S00E02 (1080p) [G].mkv"},
			{Length: 1 << 30, Name: "Show S01E01-E12/Part C (1080p) [G].mkv"},
		}, EntryInfo{}, raw, packEvidenceUnknown},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e := &seadex.Entry{AniListID: 1, Torrents: []seadex.Torrent{{
				Tracker: "Nyaa", URL: "https://nyaa.si/view/7", ReleaseGroup: "G", Files: tc.files,
			}}}
			if g := packEvidenceOf(&e.Torrents[0]); g != tc.grade {
				t.Fatalf("fixture grade %v, want %v", packEvidenceName(g), packEvidenceName(tc.grade))
			}
			info := func(int) EntryInfo { return tc.info }
			census := censusOver(map[string][]curatedRef{"nyaa:7": {{entry: e, torrent: &e.Torrents[0]}}}, info)
			if got, judged := (titleAudit{census: census, check: testCheck(t)}).served("nyaa:7", raw); !judged || got != tc.want {
				t.Errorf("served = %q (judged %v), want %q", got, judged, tc.want)
			}
		})
	}
}

// TestAPackEditVetoReadsEveryHolder: two holders of one release agree on a
// v2 pack, one absolute-numbered and one whose files name season 2 beside a
// full-size unnumbered file (its coverage unreadable). With no resolved
// season the season 2 holder vetoes an S01 title's edit in either order.
func TestAPackEditVetoReadsEveryHolder(t *testing.T) {
	const raw = "Show - S01 (1080p) [G]"
	holder := func(alID int, names ...string) curatedRef {
		files := make([]seadex.File, 0, len(names))
		for _, n := range names {
			files = append(files, seadex.File{Length: 1 << 30, Name: n})
		}
		e := &seadex.Entry{AniListID: alID, Torrents: []seadex.Torrent{{Tracker: "Nyaa", URL: "https://nyaa.si/view/7", ReleaseGroup: "G", Files: files}}}
		return curatedRef{entry: e, torrent: &e.Torrents[0]}
	}
	absolute := holder(1, "Show - 01v2 (1080p) [G].mkv", "Show - 02 (1080p) [G].mkv")
	seasonTwo := holder(2, "Show - S02E01v2 (1080p) [G].mkv", "Show - S02E02 (1080p) [G].mkv", "Show Extras (1080p) [G].mkv")
	info := func(int) EntryInfo { return EntryInfo{TvdbID: routedTvdbID} }
	for name, refs := range map[string][]curatedRef{"absolute first": {absolute, seasonTwo}, "season 2 first": {seasonTwo, absolute}} {
		t.Run(name, func(t *testing.T) {
			census := censusOver(map[string][]curatedRef{"nyaa:7": refs}, info)
			if got, judged := (titleAudit{census: census, check: testCheck(t)}).served("nyaa:7", raw); !judged || got != raw {
				t.Errorf("served = %q (judged %v), want %q", got, judged, raw)
			}
		})
	}
}

// TestPerEpisodeDirectoriesStateTheirCoverage: two holders of one release
// agree on a season 1 pack at revision 2 whose episodes sit in per-episode
// directories, but cover different episodes, so an S01 title keeps no edit.
func TestPerEpisodeDirectoriesStateTheirCoverage(t *testing.T) {
	const raw = "Show - S01 (1080p) [G]"
	holder := func(alID int, names ...string) curatedRef {
		files := make([]seadex.File, 0, len(names))
		for _, n := range names {
			files = append(files, seadex.File{Length: 1 << 30, Name: n})
		}
		e := &seadex.Entry{AniListID: alID, Torrents: []seadex.Torrent{{Tracker: "Nyaa", URL: "https://nyaa.si/view/7", ReleaseGroup: "G", Files: files}}}
		return curatedRef{entry: e, torrent: &e.Torrents[0]}
	}
	a := holder(1, "Show S01E01/video [v2].mkv", "Show S01E02/video.mkv")
	b := holder(2, "Show S01E01/video [v2].mkv", "Show S01E03/video.mkv")
	census := censusOver(map[string][]curatedRef{"nyaa:7": {a, b}}, func(int) EntryInfo { return EntryInfo{TvdbID: routedTvdbID} })
	if got, judged := (titleAudit{census: census, check: testCheck(t)}).served("nyaa:7", raw); !judged || got != raw {
		t.Errorf("served = %q (judged %v), want %q", got, judged, raw)
	}
}

// TestOneEpisodeAgreesOnlyOnItsSpan: two single-episode holders agree only
// on an equal span; a file list of episode 0 alone states no single episode
// (packEvidenceOf), so no holder agrees on an unreadable span.
func TestOneEpisodeAgreesOnlyOnItsSpan(t *testing.T) {
	five := fileFacts{Grade: packEvidenceSingle, Span: payload.EpisodeSpan{Season: 1, First: 5, Last: 5}}
	six := fileFacts{Grade: packEvidenceSingle, Span: payload.EpisodeSpan{Season: 1, First: 6, Last: 6}}
	if five.agrees(&six) || six.agrees(&five) {
		t.Errorf("two single episodes of different spans agree, want them to disagree")
	}
	if !five.agrees(&five) {
		t.Errorf("two equal spans disagree, want them to agree")
	}
	if g := packEvidenceOf(&seadex.Torrent{Files: []seadex.File{{Name: "Show - S01E00.mkv", Length: 1 << 30}}}); g != packEvidenceUnknown {
		t.Errorf("packEvidenceOf(episode 0 alone) = %s, want unknown", packEvidenceName(g))
	}
}

// TestAnEditUnderANonAiredOrderPlacesNothing: over one episode, a
// whole-season title of a series in a non-aired order is never corrected,
// since a correction writes a placement, and is withheld; one in aired order
// is corrected.
func TestAnEditUnderANonAiredOrderPlacesNothing(t *testing.T) {
	const raw = "Show - S01 (1080p) [G]"
	e := &seadex.Entry{AniListID: 1, Torrents: []seadex.Torrent{{
		Tracker: "Nyaa", URL: "https://nyaa.si/view/7", ReleaseGroup: "G",
		Files: []seadex.File{{Length: 1 << 30, Name: "Show - S01E05 (1080p) [G].mkv"}},
	}}}
	for _, nonAired := range []bool{false, true} {
		info := func(int) EntryInfo { return EntryInfo{TvdbID: routedTvdbID, NonAiredOrder: nonAired} }
		census := censusOver(map[string][]curatedRef{"nyaa:7": {{entry: e, torrent: &e.Torrents[0]}}}, info)
		want := "Show - S01E05 (1080p) [G]"
		if nonAired {
			want = ""
		}
		if got, judged := (titleAudit{census: census, check: testCheck(t)}).served("nyaa:7", raw); judged != (want != "") || got != want {
			t.Errorf("non-aired %v: served = %q (judged %v), want %q", nonAired, got, judged, want)
		}
	}
}

// TestAuditThatDidNotFinishJudgesNothing: a harvested title is judged only
// when every read its decision needs finished; one that did not is not
// judged and reports nothing, so the item keeps its render's title. Two
// payloads veto every edit, but over one episode the read can still
// withhold a whole-S00 title, so it is needed there too.
func TestAuditThatDidNotFinishJudgesNothing(t *testing.T) {
	const raw, edit = "Show - S01 [1080p][x265]-GRP", "Show - S01E07 [1080p][x265]-GRP"
	e := &seadex.Entry{AniListID: 1, Torrents: []seadex.Torrent{{Files: []seadex.File{{Name: "Show - S01E07.mkv", Length: 1 << 30}}}}}
	census := censusOver(map[string][]curatedRef{"k": {{entry: e, torrent: &e.Torrents[0]}}}, routedInfo)
	twoPayloads := map[string]packCensus{"k": census["k"]}
	c2 := twoPayloads["k"]
	c2.hashes = 2
	twoPayloads["k"] = c2
	// The edit's approval row is judged on a supplied, finished reading of
	// the raw title, so the one read it skips is the approval's: reads made
	// and skipped alone cannot tell which of the two reads stopped.
	tests := map[string]struct {
		census        map[string]packCensus
		want          string
		reads         int
		made, skipped int
		judged        bool
		supplied      bool
	}{
		"every read made":                  {reads: 1 << 30, census: census, want: edit, judged: true, made: 2},
		"the edit's approval did not run":  {reads: 0, census: census, skipped: 1, supplied: true},
		"the raw title's read did not run": {reads: 0, census: census, skipped: 1},
		"two payloads":                     {reads: 0, census: twoPayloads, skipped: 1},
	}
	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			reports := 0
			audit := titleAudit{
				census: tc.census, check: newTitleCheck(t.Context(), readBudget{reads: tc.reads, within: time.Hour}),
				report: func(string, bool, bool, bool) { reports++ },
			}
			var (
				got    string
				judged bool
			)
			if tc.supplied {
				r := testCheck(t).read(raw)
				if r.outcome != titleOK {
					t.Fatalf("the supplied reading of %q is %v, want a finished one", raw, r.outcome)
				}
				c := tc.census["k"]
				got, judged = audit.judge("k", raw, &r, &c)
			} else {
				got, judged = audit.served("k", raw)
			}
			if judged != tc.judged || judged && got != tc.want {
				t.Errorf("served = (%q, judged %v), want (%q, judged %v)", got, judged, tc.want, tc.judged)
			}
			if c := audit.check; c.reads != tc.made || c.skipped != tc.skipped || c.interrupted != 0 {
				t.Errorf("(made, skipped, cut) = (%d, %d, %d), want (%d, %d, 0)", c.reads, c.skipped, c.interrupted, tc.made, tc.skipped)
			}
			if !judged && reports != 0 {
				t.Errorf("an unjudged title reported %d disagreements, want none", reports)
			}
		})
	}
}

// TestAnUnfinishedAuditKeepsTheRendersTitle: when SeaDex corrects a release's
// files (H1, episode 7, to H2, episode 8, under the same key and harvested
// title) and the audit's read or its edit's approval does not finish, the
// item serves the title its render built this pass: never the old edit,
// nor the season claim the files now disprove. The retry edits from H2.
func TestAnUnfinishedAuditKeepsTheRendersTitle(t *testing.T) {
	const raw = "[G] Show - S01 [1080p]"
	h1 := showTorrent()
	h1.InfoHash, h1.Files = "1111111111111111111111111111111111111111", []seadex.File{{Length: 1 << 30, Name: "Show - S01E07 [G].mkv"}}
	h2 := h1
	h2.InfoHash, h2.Files = "2222222222222222222222222222222222222222", []seadex.File{{Length: 1 << 30, Name: "Show - S01E08 [G].mkv"}}
	one := func(t seadex.Torrent) []seadex.Entry {
		return []seadex.Entry{{AniListID: 5, Torrents: []seadex.Torrent{t}}}
	}
	start := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)

	// The title the render builds for H2, from a pass with no harvested title.
	refPath := filepath.Join(t.TempDir(), "ref.json")
	seedEmptyFeed(t, refPath)
	rebuildWith(t, newTestWriter(refPath, "", false), testReads, start, one(h2), showInfo, QuickPass)
	rendered := journalItemForKey(t, readSnapshotFile(t, refPath).NyaaFeed, "nyaa:11").Title

	for name, reads := range map[string]readBudget{"the raw title's read": noReads, "the edit's approval": oneRead} {
		t.Run(name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "feed.json")
			seedEmptyFeed(t, path)
			w := newTestWriter(path, "", false)
			rebuildWith(t, w, testReads, start, one(h1), showInfo, QuickPass)
			harvested(t, path, "nyaa:11", raw)
			rebuildWith(t, w, testReads, start.Add(time.Hour), one(h1), showInfo, QuickPass)
			if got := journalItemForKey(t, readSnapshotFile(t, path).NyaaFeed, "nyaa:11").Title; got != "[G] Show - S01E07 [1080p]" {
				t.Fatalf("H1 pass title = %q, want the audit's correction to episode 7", got)
			}

			rebuildWith(t, w, reads, start.Add(2*time.Hour), one(h2), showInfo, QuickPass)
			got := journalItemForKey(t, readSnapshotFile(t, path).NyaaFeed, "nyaa:11")
			if got.Title != rendered || got.TitlePolicy != titlePolicyVersion {
				t.Errorf("H2 pass, audit unfinished: (%q, policy %d), want the render's %q", got.Title, got.TitlePolicy, rendered)
			}

			rebuildWith(t, w, testReads, start.Add(3*time.Hour), one(h2), showInfo, QuickPass)
			if got := journalItemForKey(t, readSnapshotFile(t, path).NyaaFeed, "nyaa:11").Title; got != "[G] Show - S01E08 [1080p]" {
				t.Errorf("retry title = %q, want the audit's correction to episode 8", got)
			}
		})
	}
}

// TestHarvestAuditJudgesOnlyAFinishedRead: with two payloads a harvested
// title is never edited, but whether it places season 0 is its reading's
// alone, so every census asks the read, and one the budget leaves unmade
// judges nothing: the item keeps its own title. With the read made, the
// title is served as written.
func TestHarvestAuditJudgesOnlyAFinishedRead(t *testing.T) {
	const raw = "Show - S01E05 [1080p][x265]-GRP"
	for _, grade := range []packEvidence{packEvidenceUnknown, packEvidenceSingle, packEvidencePack} {
		census := packCensus{holders: []holderWord{{files: fileFacts{Grade: grade}}}, hashes: 2}
		for budget, judged := range map[readBudget]bool{noReads: false, testReads: true} {
			c := newTitleCheck(t.Context(), budget)
			a := titleAudit{census: map[string]packCensus{"k": census}, check: c, report: func(string, bool, bool, bool) {}}
			want := ""
			if judged {
				want = raw
			}
			if got, ok := a.served("k", raw); ok != judged || got != want || c.reads+c.skipped != 1 {
				t.Errorf("grade %d, judged %v: served (%q, %v) after %d reads asked, want (%q, %v) after one", grade, judged, got, ok, c.reads+c.skipped, want, judged)
			}
		}
	}
}
