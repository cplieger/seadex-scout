package indexer

import (
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/cplieger/go/slogx/capture"
	"github.com/cplieger/seadex-scout/internal/release"
	"github.com/cplieger/seadex-scout/internal/seadex"
)

// These tests pin one rule: a journal decision is taken, kept or undone only
// on the evidence that entitles it. The cache keeps the tracker's raw title; a
// pass holding an item's whole holder set decides and records what an edit
// rests on; a window applies the vetoes of the holders it holds and nothing
// else; a render the current checks refuse is withheld, never served.

const (
	evidenceHash = "0123456789abcdef0123456789abcdef01234567"
	evidenceRaw  = "Show S02 1080p"
	evidenceEdit = "Show S02E05 1080p"
)

// evidenceTorrent is one Nyaa view id's single-episode torrent, the release
// the tests journal.
func evidenceTorrent(view, hash string) seadex.Torrent {
	return seadex.Torrent{
		Tracker: "Nyaa", URL: "https://nyaa.si/view/" + view, InfoHash: hash,
		Files: []seadex.File{{Length: 1 << 30, Name: "Show - S02E05 (1080p).mkv"}},
	}
}

// evidenceInfo resolves AniList 1 and 4 to season 2 and every other entry to
// season 1, all under the show title "Show".
func evidenceInfo(alID int) EntryInfo {
	season := 1
	if alID == 1 || alID == 4 {
		season = 2
	}
	return EntryInfo{Title: "Show", Kind: KindSeries, Season: season, SeasonKnown: true}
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

// servedTitle runs one pass at scope and returns nyaa:500's persisted title.
func servedTitle(t *testing.T, w *FeedWriter, path string, scope passScope, entries ...seadex.Entry) journalItem {
	t.Helper()
	info := FeedInfo{Entry: evidenceInfo}
	var err error
	if scope == scopeCatalogue {
		err = w.Rebuild(t.Context(), entries, info)
	} else {
		err = w.Advance(t.Context(), entries, info)
	}
	if err != nil {
		t.Fatalf("pass: %v", err)
	}
	snap := readSnapshotFile(t, path)
	if got := snap.Titles["nyaa:500"]; got != evidenceRaw {
		t.Errorf("cache = %q, want the raw tracker title %q", got, evidenceRaw)
	}
	return journalItemForKey(t, snap.NyaaFeed, "nyaa:500")
}

// TestWindowKeepsTheCatalogueDecisionOnPartOfTheHolders: the catalogue pass
// holds both holders, whose resolved seasons disagree, and serves the raw
// title; a window holding only the season-2 holder must not edit it.
func TestWindowKeepsTheCatalogueDecisionOnPartOfTheHolders(t *testing.T) {
	w, path := evidenceWriter(t)
	tor := evidenceTorrent("500", evidenceHash)
	if got := servedTitle(t, w, path, scopeCatalogue, evidenceEntry(1, tor), evidenceEntry(2, tor)).Title; got != evidenceRaw {
		t.Fatalf("catalogue title = %q, want %q (the holders dispute the season)", got, evidenceRaw)
	}
	if got := servedTitle(t, w, path, scopeWindow, evidenceEntry(1, tor)).Title; got != evidenceRaw {
		t.Errorf("window title = %q, want %q (a part of the holders cannot rule a dispute out)", got, evidenceRaw)
	}
}

// TestHarvestedEditFollowsItsEvidence walks one edit through its life: made
// by a catalogue pass on one holder, taken back by a window whose new holder
// disputes the season, kept back through a quiet window, made again by the
// catalogue pass once that holder is gone, and undone by a catalogue pass
// that holds the disputing holder.
func TestHarvestedEditFollowsItsEvidence(t *testing.T) {
	w, path := evidenceWriter(t)
	tor := evidenceTorrent("500", evidenceHash)
	steps := []struct {
		name    string
		scope   passScope
		entries []seadex.Entry
		want    string
	}{
		{"catalogue, one holder", scopeCatalogue, []seadex.Entry{evidenceEntry(1, tor)}, evidenceEdit},
		{"window, a disputing holder", scopeWindow, []seadex.Entry{evidenceEntry(2, tor)}, evidenceRaw},
		{"quiet window", scopeWindow, nil, evidenceRaw},
		{"catalogue, the disputing holder gone", scopeCatalogue, []seadex.Entry{evidenceEntry(1, tor)}, evidenceEdit},
		{"window, an agreeing holder", scopeWindow, []seadex.Entry{evidenceEntry(4, tor)}, evidenceEdit},
		{"catalogue, both holders", scopeCatalogue, []seadex.Entry{evidenceEntry(1, tor), evidenceEntry(2, tor)}, evidenceRaw},
	}
	for _, s := range steps {
		if got := servedTitle(t, w, path, s.scope, s.entries...).Title; got != s.want {
			t.Errorf("%s: title = %q, want %q", s.name, got, s.want)
		}
	}
}

// TestHashHoldersDisputeAnEdit: a holder that shares only the info hash
// (another key) disputes the season as a key holder does, also when the
// occurrence the item renders from carries no hash and a sibling under the
// same key names it.
func TestHashHoldersDisputeAnEdit(t *testing.T) {
	t.Run("the rendered occurrence carries the hash", func(t *testing.T) {
		w, path := evidenceWriter(t)
		item := servedTitle(t, w, path, scopeCatalogue,
			evidenceEntry(1, evidenceTorrent("500", evidenceHash)), evidenceEntry(3, evidenceTorrent("501", evidenceHash)))
		if item.Title != evidenceRaw {
			t.Errorf("title = %q, want %q (the hash holder resolves to season 1)", item.Title, evidenceRaw)
		}
	})
	t.Run("only a sibling occurrence carries it", func(t *testing.T) {
		w, path := evidenceWriter(t)
		item := servedTitle(t, w, path, scopeCatalogue,
			evidenceEntry(1, evidenceTorrent("500", "")), evidenceEntry(4, evidenceTorrent("500", evidenceHash)),
			evidenceEntry(3, evidenceTorrent("501", evidenceHash)))
		if item.Title != evidenceRaw {
			t.Errorf("title = %q, want %q (the sibling's hash names the disputing holder)", item.Title, evidenceRaw)
		}
	})
}

// TestTitleAuditDisputeServesTheRawTitle: a vetoed edit makes the whole
// decision Unknown, so neither the correction nor the payload's revision is
// written, no basis is kept, and the warning still fires, uncorrected.
func TestTitleAuditDisputeServesTheRawTitle(t *testing.T) {
	v2 := release.Revision{Version: 2, Marker: release.RevisionVersion}
	e5 := fileFacts{Grade: packEvidenceSingle, First: 5, Last: 5, Revision: v2}
	e6 := e5
	e6.First, e6.Last = 6, 6
	tests := []struct {
		name   string
		census packCensus
	}{
		{"a holder resolved to another season", factsCensus(e5, 1)},
		{"holders naming different episodes", packCensus{holders: []holderWord{{files: e5}, {files: e6}}}},
		{"an identity known by two hashes", packCensus{holders: []holderWord{{files: e5}}, hashes: 2}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var reports []bool
			audit := titleAudit{
				census: map[string]packCensus{"k": tt.census},
				check:  testCheck(t),
				report: func(_ string, titlePack, _, corrected bool) { reports = append(reports, titlePack && !corrected) },
			}
			got, basis, judged := audit.served("k", evidenceRaw)
			if got != evidenceRaw || basis != nil || !judged {
				t.Errorf("served = %q, %+v, %v, want %q unedited (no [v2] either), no basis, judged", got, basis, judged, evidenceRaw)
			}
			if len(reports) != 1 || !reports[0] {
				t.Errorf("reports = %v, want one uncorrected whole-season report", reports)
			}
		})
	}
}

// TestTitleAuditRefusesAOneSeasonClaimOverTwoSeasons: files naming two real
// seasons veto every edit of a title stating one, the revision too; a special
// beside one real season is no second season.
func TestTitleAuditRefusesAOneSeasonClaimOverTwoSeasons(t *testing.T) {
	const raw = "Show S01 [Blu-ray]"
	for _, tc := range []struct {
		name, want string
		files      []string
	}{
		{"two real seasons", raw, []string{"Show - S01E12v2.mkv", "Show - S02E01v2.mkv"}},
		{"a special and one real season", "Show S01 [v2] [Blu-ray]", []string{"Show - S00E01v2.mkv", "Show - S01E01v2.mkv"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			files := make([]seadex.File, 0, len(tc.files))
			for _, n := range tc.files {
				files = append(files, seadex.File{Name: n, Length: 1 << 30})
			}
			e := &seadex.Entry{AniListID: 1}
			census := censusOver(map[string][]curatedRef{"k": {{entry: e, torrent: &seadex.Torrent{Files: files}}}}, entryInfoFunc(nil))
			if got, _, _ := (titleAudit{census: census, check: testCheck(t)}).served("k", raw); got != tc.want {
				t.Errorf("served = %q, want %q", got, tc.want)
			}
		})
	}
}

// TestTitleAuditWarnsOnAWholeSeasonReadingThatIsNotPlain: a title
// one rule reads as the whole season, and others as an episode, is served
// byte for byte, even where the payload's revision could be written, and
// reported once, uncorrected.
func TestTitleAuditWarnsOnAWholeSeasonReadingThatIsNotPlain(t *testing.T) {
	const raw = "[Grp] Show S01 - E02 [1080p]"
	var reports []bool
	audit := titleAudit{
		census: map[string]packCensus{"k": factsCensus(fileFacts{
			Grade: packEvidenceSingle, First: 2, Last: 2,
			Revision: release.Revision{Version: 2, Marker: release.RevisionVersion},
		})},
		check:  testCheck(t),
		report: func(_ string, titlePack, _, corrected bool) { reports = append(reports, titlePack && !corrected) },
	}
	if got, _, _ := audit.served("k", raw); got != raw {
		t.Errorf("served = %q, want %q byte for byte", got, raw)
	}
	if len(reports) != 1 || !reports[0] {
		t.Errorf("reports = %v, want one uncorrected whole-season report", reports)
	}
}

// filesTorrent is nyaa view id 500 holding files, under hash.
func filesTorrent(hash string, names ...string) seadex.Torrent {
	tor := evidenceTorrent("500", hash)
	tor.Files = tor.Files[:0:0]
	for _, n := range names {
		tor.Files = append(tor.Files, seadex.File{Length: 1 << 30, Name: n})
	}
	return tor
}

// TestWindowRetractsAnEditItsHolderContradicts: a window holding the one
// holder of an edited title, whose files changed, serves the exact raw title
// with no basis; a later window holding an agreeing holder does not restore
// the edit; the catalogue pass decides again from the new files.
func TestWindowRetractsAnEditItsHolderContradicts(t *testing.T) {
	for _, tc := range []struct {
		name, catalogue string
		files           []string
	}{
		{"another episode", "Show S02E06 1080p", []string{"Show - S02E06 (1080p).mkv"}},
		{"a pack", evidenceRaw, []string{"Show - S02E05 (1080p).mkv", "Show - S02E06 (1080p).mkv"}},
		{"a v2 file", "Show S02E05 [v2] 1080p", []string{"Show - S02E05v2 (1080p).mkv"}},
		{"one episode number of another season", evidenceEdit, []string{"Show - S01E05 (1080p).mkv"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			w, path := evidenceWriter(t)
			tor := evidenceTorrent("500", evidenceHash)
			if it := servedTitle(t, w, path, scopeCatalogue, evidenceEntry(1, tor)); it.Title != evidenceEdit || it.Edit == nil {
				t.Fatalf("catalogue: %q, basis %+v, want %q with its basis", it.Title, it.Edit, evidenceEdit)
			}
			changed := filesTorrent(evidenceHash, tc.files...)
			if it := servedTitle(t, w, path, scopeWindow, evidenceEntry(1, changed)); it.Title != evidenceRaw || it.Edit != nil {
				t.Errorf("window, the holder's files changed: %q, basis %+v, want %q and no basis", it.Title, it.Edit, evidenceRaw)
			}
			if it := servedTitle(t, w, path, scopeWindow, evidenceEntry(1, tor)); it.Title != evidenceRaw {
				t.Errorf("window, an agreeing holder after the retraction: %q, want %q (a window restores nothing)", it.Title, evidenceRaw)
			}
			if it := servedTitle(t, w, path, scopeCatalogue, evidenceEntry(1, changed)); it.Title != tc.catalogue {
				t.Errorf("catalogue on the new files: %q, want %q", it.Title, tc.catalogue)
			}
		})
	}
}

// TestWindowKeepsAnEditItsHoldersDoNotContradict: an agreeing holder and one
// whose files name no episode keep the edit; an abstainer resolved to another
// season vetoes it.
func TestWindowKeepsAnEditItsHoldersDoNotContradict(t *testing.T) {
	tor := evidenceTorrent("500", evidenceHash)
	bare := evidenceTorrent("500", evidenceHash)
	bare.Files = nil
	for _, tc := range []struct {
		name   string
		holder seadex.Entry
		want   string
	}{
		{"an agreeing holder", evidenceEntry(4, tor), evidenceEdit},
		{"a holder whose files name no episode", evidenceEntry(4, bare), evidenceEdit},
		{"an abstainer of another season", evidenceEntry(2, bare), evidenceRaw},
	} {
		t.Run(tc.name, func(t *testing.T) {
			w, path := evidenceWriter(t)
			servedTitle(t, w, path, scopeCatalogue, evidenceEntry(1, tor))
			if got := servedTitle(t, w, path, scopeWindow, tc.holder).Title; got != tc.want {
				t.Errorf("window title = %q, want %q", got, tc.want)
			}
		})
	}
}

// TestWindowRetractsThroughTheItemsHashes: a window that holds only another
// key carrying the item's hash, resolved to another season, vetoes the edit,
// also when the item rendered from an occurrence without the hash and only a
// sibling carried it; so does the item's key under a second hash.
func TestWindowRetractsThroughTheItemsHashes(t *testing.T) {
	const otherHash = "fedcba9876543210fedcba9876543210fedcba98"
	tests := []struct {
		name      string
		catalogue []seadex.Entry
		window    seadex.Entry
	}{
		{
			"another key with the hash",
			[]seadex.Entry{evidenceEntry(1, evidenceTorrent("500", evidenceHash))},
			evidenceEntry(3, evidenceTorrent("501", evidenceHash)),
		},
		{"only a sibling carried the hash", []seadex.Entry{
			evidenceEntry(1, evidenceTorrent("500", "")), evidenceEntry(4, evidenceTorrent("500", evidenceHash)),
		}, evidenceEntry(3, evidenceTorrent("501", evidenceHash))},
		{
			"the key under a second hash",
			[]seadex.Entry{evidenceEntry(1, evidenceTorrent("500", evidenceHash))},
			evidenceEntry(4, evidenceTorrent("500", otherHash)),
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			w, path := evidenceWriter(t)
			if got := servedTitle(t, w, path, scopeCatalogue, tt.catalogue...).Title; got != evidenceEdit {
				t.Fatalf("catalogue title = %q, want %q", got, evidenceEdit)
			}
			if got := servedTitle(t, w, path, scopeWindow, tt.window).Title; got != evidenceRaw {
				t.Errorf("window title = %q, want %q", got, evidenceRaw)
			}
		})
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

// TestWindowReportsARetractedEdit: the raw title a window serves again in
// place of a retracted correction is reported against the held holder's
// files, uncorrected.
func TestWindowReportsARetractedEdit(t *testing.T) {
	path := filepath.Join(t.TempDir(), "feed.json")
	writeSnapshotFile(t, path, &snapshot{Titles: map[string]string{"nyaa:500": evidenceRaw}})
	log, rec := capture.New()
	w := newLoggedTestWriter(path, log)
	info := FeedInfo{Entry: evidenceInfo}
	if err := w.Rebuild(t.Context(), []seadex.Entry{evidenceEntry(1, evidenceTorrent("500", evidenceHash))}, info); err != nil {
		t.Fatalf("Rebuild: %v", err)
	}
	changed := filesTorrent(evidenceHash, "Show - S02E06 (1080p).mkv")
	if err := w.Advance(t.Context(), []seadex.Entry{evidenceEntry(1, changed)}, info); err != nil {
		t.Fatalf("Advance: %v", err)
	}
	const msg = "indexer feed title and file list disagree about a season pack"
	if got := rec.CountLevel(slog.LevelWarn, msg); got != 1 {
		t.Errorf("WARN lines = %d, want 1 (the window's retraction); log output:\n%s", got, strings.Join(rec.Messages(), "\n"))
	}
	if got := rec.AttrValuesExact(msg, "corrected"); !slices.Equal(got, []string{"true", "false"}) {
		t.Errorf("corrected attrs = %q, want the catalogue's correction then the window's uncorrected report", got)
	}
}

// TestWindowRetractsAWarnedHashOfTheItem: a window holding a warned
// occurrence under another key, carrying a hash only the item's sibling
// occurrence carried, retracts the item.
func TestWindowRetractsAWarnedHashOfTheItem(t *testing.T) {
	path := filepath.Join(t.TempDir(), "feed.json")
	seedEmptyFeed(t, path)
	w := newExcludingTestWriter(path)
	info := FeedInfo{Entry: evidenceInfo}
	err := w.Rebuild(t.Context(), []seadex.Entry{
		evidenceEntry(1, evidenceTorrent("500", "")), evidenceEntry(4, evidenceTorrent("500", evidenceHash)),
	}, info)
	if err != nil {
		t.Fatalf("Rebuild: %v", err)
	}
	if it := journalItemForKey(t, readSnapshotFile(t, path).NyaaFeed, "nyaa:500"); it.InfoHash != "" {
		t.Fatalf("fixture: InfoHash %q, want the item rendered from the hashless occurrence", it.InfoHash)
	}
	warned := evidenceTorrent("501", evidenceHash)
	warned.Tags = []string{"broken"}
	if err := w.Advance(t.Context(), []seadex.Entry{evidenceEntry(3, warned)}, info); err != nil {
		t.Fatalf("Advance: %v", err)
	}
	if keys := feedKeys(readSnapshotFile(t, path).NyaaFeed); slices.Contains(keys, "nyaa:500") {
		t.Errorf("nyaa feed = %v, want nyaa:500 retracted (it shares the warned hash)", keys)
	}
}

// TestWindowLeavesTitlesItDoesNotJudge: an item whose title is no edit (its
// synthesized one beside a cached raw title) and an item withheld under no
// stamp keep every stored field through a window holding a disputing holder.
func TestWindowLeavesTitlesItDoesNotJudge(t *testing.T) {
	const doc = `{"version":2,"owners":{},"published":{"nyaa:500":true,"nyaa:600":true},` +
		`"harvested_titles":{"nyaa:500":"Show S02 1080p","nyaa:600":"Show S02 1080p"},"nyaa_feed":[` +
		`{"FirstSeen":"2026-12-18T00:00:00Z","TitlePolicy":1,"Key":"nyaa:500","Title":"Show S02E05","GUID":"https://nyaa.si/view/500"},` +
		`{"FirstSeen":"2026-12-18T00:00:00Z","Key":"nyaa:600","Title":"Show S02E05 1080p","GUID":"https://nyaa.si/view/600",` +
		`"SonarrTitle":"Show S00E01 1080p","SonarrGUID":"https://nyaa.si/view/600#sonarr",` +
		`"Edit":{"Files":{"First":5,"Last":5,"Grade":1},"Season":2,"Seasoned":true}}],"ab_feed":[]}`
	path := filepath.Join(t.TempDir(), "feed.json")
	if err := os.WriteFile(path, []byte(doc), 0o600); err != nil {
		t.Fatalf("write snapshot: %v", err)
	}
	w := advanceTestWriter(path, time.Date(2026, 12, 18, 12, 0, 0, 0, time.UTC))
	err := w.Advance(t.Context(), []seadex.Entry{
		evidenceEntry(2, evidenceTorrent("500", ""), evidenceTorrent("600", "")),
	}, FeedInfo{Entry: evidenceInfo})
	if err != nil {
		t.Fatalf("Advance: %v", err)
	}
	feed := readSnapshotFile(t, path).NyaaFeed
	if got := journalItemForKey(t, feed, "nyaa:500").Title; got != "Show S02E05" {
		t.Errorf("synthesized title = %q, want it kept (no edit to retract)", got)
	}
	withheld := journalItemForKey(t, feed, "nyaa:600")
	if withheld.Title != "Show S02E05 1080p" || withheld.Edit == nil || withheld.SonarrTitle == "" || withheld.TitlePolicy != 0 {
		t.Errorf("withheld item = %+v, want its title, basis, twin and stamp 0 kept", withheld)
	}
}

// twinWriter seeds an empty journal and returns a window-clocked writer on
// it with the entry info of the film twin tests: AniList 1 a film with a
// twin, 2 the same film with no twin run, 3 the film under another TVDB id.
func twinWriter(t *testing.T) (*FeedWriter, string, FeedInfo) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "feed.json")
	seedEmptyFeed(t, path)
	info := FeedInfo{Entry: func(alID int) EntryInfo {
		e := EntryInfo{Title: "Minami-ke Special", Kind: KindMovie, TvdbID: 80000, TwinEpisodes: []int{2}, SeriesTitle: "Minami-ke"}
		switch alID {
		case 2:
			e.TwinEpisodes = nil
		case 3:
			e.TvdbID = 81000
		}
		return e
	}}
	return advanceTestWriter(path, time.Date(2026, time.July, 1, 12, 0, 0, 0, time.UTC)), path, info
}

func twinEntry(alID int) seadex.Entry {
	e := nyaaEntry(alID, 777, true, "Minami-ke Special (1080p) [G].mkv")
	e.Torrents[0].ReleaseGroup = "G"
	return e
}

// TestWindowClearsVetoedTwinsAndIDs: a window holder with no twin clears both
// twin fields, and one with another TVDB id clears the id; a quiet and an
// agreeing window keep them cleared; the catalogue pass restores them.
func TestWindowClearsVetoedTwinsAndIDs(t *testing.T) {
	const twin = "Minami-ke S00E02 1080p [G]"
	w, path, info := twinWriter(t)
	pass := func(name string, scope passScope, entries ...seadex.Entry) journalItem {
		t.Helper()
		var err error
		if scope == scopeCatalogue {
			err = w.Rebuild(t.Context(), entries, info)
		} else {
			err = w.Advance(t.Context(), entries, info)
		}
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		return journalItemForKey(t, readSnapshotFile(t, path).NyaaFeed, "nyaa:777")
	}
	first := pass("catalogue", scopeCatalogue, twinEntry(1))
	if first.SonarrTitle != twin || first.TvdbID != 80000 {
		t.Fatalf("catalogue: twin %q, tvdb %d, want %q and 80000", first.SonarrTitle, first.TvdbID, twin)
	}
	for _, step := range []struct {
		name     string
		entries  []seadex.Entry
		twin     string
		tvdb     int
		catalogs bool
	}{
		{"a holder with no twin", []seadex.Entry{twinEntry(2)}, "", 80000, false},
		{"a quiet window", nil, "", 80000, false},
		{"an agreeing window", []seadex.Entry{twinEntry(1)}, "", 80000, false},
		{"the catalogue restores the twin", []seadex.Entry{twinEntry(1)}, twin, 80000, true},
		{"a holder under another tvdb id", []seadex.Entry{twinEntry(3)}, twin, 0, false},
		{"an agreeing window after the id", []seadex.Entry{twinEntry(1)}, twin, 0, false},
		{"the catalogue restores the id", []seadex.Entry{twinEntry(1)}, twin, 80000, true},
	} {
		scope := scopeWindow
		if step.catalogs {
			scope = scopeCatalogue
		}
		it := pass(step.name, scope, step.entries...)
		wantGUID := ""
		if step.twin != "" {
			wantGUID = twinGUID(first.GUID)
		}
		if it.SonarrTitle != step.twin || it.SonarrGUID != wantGUID || it.TvdbID != step.tvdb {
			t.Errorf("%s: twin %q %q, tvdb %d; want %q %q, %d", step.name, it.SonarrTitle, it.SonarrGUID, it.TvdbID, step.twin, wantGUID, step.tvdb)
		}
		if it.GUID != first.GUID || !it.FirstSeen.Equal(first.FirstSeen) {
			t.Errorf("%s: GUID %q FirstSeen %v, want the item's own", step.name, it.GUID, it.FirstSeen)
		}
	}
}

// TestWindowNewReleaseVotesWithItsHashOwners: a release a window journals
// new, whose rendered occurrence carries no hash while a sibling does, takes
// the stored vote of an owner known only by that hash: its empty twin vetoes.
func TestWindowNewReleaseVotesWithItsHashOwners(t *testing.T) {
	w, path, info := twinWriter(t)
	writeSnapshotFile(t, path, &snapshot{
		Owners:   ownsBy(9, ownedRelease{Key: "nyaa:888", Hash: evidenceHash, IsBest: true}),
		NyaaFeed: []journalItem{}, ABFeed: []journalItem{},
	})
	hashed := twinEntry(4)
	hashed.Torrents[0].InfoHash = evidenceHash
	if err := w.Advance(t.Context(), []seadex.Entry{twinEntry(1), hashed}, info); err != nil {
		t.Fatalf("Advance: %v", err)
	}
	if it := journalItemForKey(t, readSnapshotFile(t, path).NyaaFeed, "nyaa:777"); it.SonarrTitle != "" || it.InfoHash != "" {
		t.Errorf("new release: twin %q, InfoHash %q; want no twin (the hash owner vetoes) from the hashless occurrence", it.SonarrTitle, it.InfoHash)
	}
}

// TestSnapshotDecodeKeepsAnEditWithItsBasis: an edited title whose basis
// this build does not write serves its raw harvested title again, or is
// withheld when none is cached; stored hashes keep only valid distinct ones.
func TestSnapshotDecodeKeepsAnEditWithItsBasis(t *testing.T) {
	const doc = `{"version":2,"owners":{},"published":{},"harvested_titles":{"nyaa:1":"Show S02 1080p","nyaa:3":"Show S02 1080p"},"nyaa_feed":[` +
		`{"FirstSeen":"2026-12-18T00:00:00Z","TitlePolicy":1,"Key":"nyaa:1","Title":"Show S02E05 1080p","GUID":"https://nyaa.si/view/1",` +
		`"Edit":{"Files":{"Grade":7},"Season":2,"Seasoned":true}},` +
		`{"FirstSeen":"2026-12-18T00:00:00Z","TitlePolicy":1,"Key":"nyaa:2","Title":"Show S02E05 1080p","GUID":"https://nyaa.si/view/2",` +
		`"Edit":{"Files":{"First":5,"Last":5,"Grade":1},"Season":2,"Seasoned":true}},` +
		`{"FirstSeen":"2026-12-18T00:00:00Z","TitlePolicy":1,"Key":"nyaa:3","Title":"Show S02E05 1080p","GUID":"https://nyaa.si/view/3",` +
		`"Hashes":["` + evidenceHash + `","nothex","` + evidenceHash + `"],` +
		`"Edit":{"Files":{"First":5,"Last":5,"Grade":1},"Season":2,"Seasoned":true}}],"ab_feed":[]}`
	snap, _, reason, err := decodeSnapshot([]byte(doc))
	if err != nil || reason != "" {
		t.Fatalf("decodeSnapshot: %v %q", err, reason)
	}
	malformed := journalItemForKey(t, snap.NyaaFeed, "nyaa:1")
	if malformed.Title != evidenceRaw || malformed.Edit != nil || malformed.TitlePolicy != titlePolicyVersion {
		t.Errorf("malformed basis: %q, %+v, stamp %d; want the raw title, no basis, served", malformed.Title, malformed.Edit, malformed.TitlePolicy)
	}
	if rawless := journalItemForKey(t, snap.NyaaFeed, "nyaa:2"); rawless.Edit != nil || rawless.TitlePolicy != 0 {
		t.Errorf("basis with no raw title: %+v, stamp %d; want no basis and withheld", rawless.Edit, rawless.TitlePolicy)
	}
	kept := journalItemForKey(t, snap.NyaaFeed, "nyaa:3")
	if kept.Title != evidenceEdit || kept.Edit == nil || !slices.Equal(kept.Hashes, []string{evidenceHash}) {
		t.Errorf("valid basis: %q, %+v, hashes %v; want the edit kept with its basis and one valid hash", kept.Title, kept.Edit, kept.Hashes)
	}
}

// TestRefusedRefreshWithholdsTheItem: an item whose fresh render the checks
// refuse keeps its GUID and FirstSeen but is withheld (stamp 0), through a
// window too, and the first render that approves it serves it again with the
// same FirstSeen. A refused occurrence beside an approved one withholds
// nothing.
func TestRefusedRefreshWithholdsTheItem(t *testing.T) {
	path := filepath.Join(t.TempDir(), "feed.json")
	seedEmptyFeed(t, path)
	now := time.Date(2026, 12, 18, 12, 0, 0, 0, time.UTC)
	w := advanceTestWriter(path, now)
	tor := evidenceTorrent("500", evidenceHash)
	// "The Proper Show" reads a PROPER revision over a version-1 payload, so
	// no title for it reads as built (TestRSSTitle).
	titleOf := map[int]string{1: "Show", 2: "The Proper Show"}
	info := func(show int) FeedInfo {
		return FeedInfo{Entry: func(alID int) EntryInfo {
			title := titleOf[show]
			if alID == 7 {
				title = "Show"
			}
			return EntryInfo{Title: title, Kind: KindSeries, Season: 2, SeasonKnown: true}
		}}
	}
	pass := func(name string, scope passScope, show int, entries ...seadex.Entry) journalItem {
		t.Helper()
		var err error
		if scope == scopeCatalogue {
			err = w.Rebuild(t.Context(), entries, info(show))
		} else {
			err = w.Advance(t.Context(), entries, info(show))
		}
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		return journalItemForKey(t, readSnapshotFile(t, path).NyaaFeed, "nyaa:500")
	}
	first := pass("approved", scopeCatalogue, 1, evidenceEntry(1, tor))
	if first.TitlePolicy != titlePolicyVersion || len(approvedItems([]journalItem{first})) != 1 {
		t.Fatalf("approved render stamp = %d, want %d and served", first.TitlePolicy, titlePolicyVersion)
	}
	w.now = func() time.Time { return now.Add(time.Hour) }
	for _, step := range []struct {
		name  string
		scope passScope
	}{{"refused", scopeCatalogue}, {"window after the refusal", scopeWindow}} {
		it := pass(step.name, step.scope, 2, evidenceEntry(1, tor))
		if it.TitlePolicy != 0 || len(approvedItems([]journalItem{it})) != 0 {
			t.Errorf("%s: stamp = %d, want 0 and withheld from the reader", step.name, it.TitlePolicy)
		}
		if it.GUID != first.GUID || !it.FirstSeen.Equal(first.FirstSeen) {
			t.Errorf("%s: GUID %q FirstSeen %v, want the item's own %q %v", step.name, it.GUID, it.FirstSeen, first.GUID, first.FirstSeen)
		}
	}
	back := pass("approved again", scopeCatalogue, 1, evidenceEntry(1, tor))
	if back.TitlePolicy != titlePolicyVersion || !back.FirstSeen.Equal(first.FirstSeen) {
		t.Errorf("approved again: stamp %d FirstSeen %v, want %d and the first FirstSeen %v", back.TitlePolicy, back.FirstSeen, titlePolicyVersion, first.FirstSeen)
	}
	sibling := pass("a refused occurrence beside an approved one", scopeCatalogue, 2, evidenceEntry(1, tor), evidenceEntry(7, tor))
	if sibling.TitlePolicy != titlePolicyVersion {
		t.Errorf("a refused occurrence beside an approved one: stamp = %d, want %d", sibling.TitlePolicy, titlePolicyVersion)
	}
}

// TestOlderBuildSnapshotServesNothingUnapproved: a snapshot an older build
// wrote holds no stamps and its edited titles under "titles". This build
// serves none of its journal items, clears its owners' app-written titles
// and reads none of the old cache as raw; "harvested_titles" is read.
func TestOlderBuildSnapshotServesNothingUnapproved(t *testing.T) {
	const doc = `{"version":2,` +
		`"owners":{"1":[{"key":"nyaa:500","title":"Show S02E05 1080p","sonarr_title":"Show S00E01 1080p",` +
		`"twin_series":"Show","url":"https://nyaa.si/view/500","size":1,"twin_first":1,"twin_last":1}],` +
		`"2":[{"key":"nyaa:501","title":"Other S01E01 1080p","title_policy":1}]},` +
		`"published":{"nyaa:500":true},` +
		`"titles":{"nyaa:500":"Show S02E05 1080p","nyaa:501":"old"},"harvested_titles":{"nyaa:501":"Other S01 1080p"},` +
		`"nyaa_feed":[{"FirstSeen":"2026-12-18T00:00:00Z","Key":"nyaa:500","Title":"Show S02E05 1080p","GUID":"https://nyaa.si/view/500"},` +
		`{"FirstSeen":"2026-12-18T00:00:00Z","TitlePolicy":1,"Key":"nyaa:501","Title":"Other","GUID":"https://nyaa.si/view/501"}],` +
		`"ab_feed":[]}`
	snap, _, reason, err := decodeSnapshot([]byte(doc))
	if err != nil || reason != "" {
		t.Fatalf("decodeSnapshot: %v %q", err, reason)
	}
	if got := snap.Titles; len(got) != 1 || got["nyaa:501"] != "Other S01 1080p" {
		t.Errorf("cache = %v, want only harvested_titles read", got)
	}
	old := snap.Owners["1"][0]
	if old.Title != "" || old.SonarrTitle != "" || old.TwinSeries != "" || old.TwinFirst != 0 {
		t.Errorf("unstamped owner record = %+v, want its titles and twin set cleared", old)
	}
	if got := snap.Owners["2"][0].Title; got != "Other S01E01 1080p" {
		t.Errorf("stamped owner title = %q, want it kept", got)
	}
	served := approvedItems(snap.NyaaFeed)
	if len(served) != 1 || served[0].Key != "nyaa:501" {
		t.Errorf("served items = %v, want only the stamped nyaa:501", feedKeys(served))
	}
	if withheldItems(snap.NyaaFeed) != 1 {
		t.Errorf("withheld = %d, want 1", withheldItems(snap.NyaaFeed))
	}
}

// TestReaderWithholdsUnstampedItems: both reader installs (the file load and
// the in-process publish) serve only stamped items.
func TestReaderWithholdsUnstampedItems(t *testing.T) {
	path := filepath.Join(t.TempDir(), "feed.json")
	doc := `{"version":2,"owners":{},"published":{},"nyaa_feed":[` +
		`{"FirstSeen":"2026-12-18T00:00:00Z","TitlePolicy":1,"Key":"nyaa:1","Title":"kept","GUID":"https://nyaa.si/view/1"},` +
		`{"FirstSeen":"2026-12-18T00:00:00Z","Key":"nyaa:2","Title":"withheld","GUID":"https://nyaa.si/view/2"}],"ab_feed":[]}`
	if err := os.WriteFile(path, []byte(doc), 0o600); err != nil {
		t.Fatalf("write snapshot: %v", err)
	}
	ix := loadingIndexer(&Config{SnapshotPath: path, NyaaTorznabURL: "http://prowlarr/1/api", ProwlarrAPIKey: "k"}, nil, nil)
	ix.cache.loader.refresh(t.Context())
	if got := feedTitles(ix.cache.feed(upstreamNyaa)); got != "kept" {
		t.Errorf("loaded feed = %q, want only the stamped item", got)
	}
	pub := nyaaFixtureSnapshot("published", "3")
	pub.NyaaFeed = append(pub.NyaaFeed, journalItem{Title: "unstamped", GUID: "https://nyaa.si/view/4", Key: "nyaa:4", FirstSeen: time.Now().UTC()})
	ix.cache.publish(pub, nil)
	if got := feedTitles(ix.cache.feed(upstreamNyaa)); got != "published" {
		t.Errorf("published feed = %q, want only the stamped item", got)
	}
}

func feedTitles(feed []journalItem) string {
	titles := make([]string, 0, len(feed))
	for i := range feed {
		titles = append(titles, feed[i].Title)
	}
	return strings.Join(titles, ",")
}

// TestSeasonCountsReadsEachFileOwnKey: a batch directory named for
// an SxxExx range does not speak for absolute-numbered files inside it, so
// the map's range labels the pack.
func TestSeasonCountsReadsEachFileOwnKey(t *testing.T) {
	tor := &seadex.Torrent{Files: []seadex.File{
		{Name: "Show S01E01-E12 [Grp]/Show - 13 (1080p).mkv"},
		{Name: "Show S01E01-E12 [Grp]/Show - 14 (1080p).mkv"},
	}}
	s, ok := packSeasonNumber(tor, &EntryInfo{Seasons: []SeasonRange{{Season: 2, First: 13, Last: 24}}})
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

// TestDerivedTitleKeepsATwoSeasonPackWhole: a pack whose files
// name two real seasons is not collapsed to one season's label, whatever the
// entry resolves to.
func TestDerivedTitleKeepsATwoSeasonPackWhole(t *testing.T) {
	tor := &seadex.Torrent{Files: []seadex.File{{Name: "Show - S01E12.mkv"}, {Name: "Show - S02E01.mkv"}}}
	if got, want := derivedTitle(tor, &EntryInfo{Season: 1, SeasonKnown: true}), "Show - S01E12"; got != want {
		t.Errorf("derivedTitle = %q, want %q (no one season speaks for the pack)", got, want)
	}
}
