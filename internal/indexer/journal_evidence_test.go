package indexer

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/cplieger/seadex-scout/internal/release"
	"github.com/cplieger/seadex-scout/internal/seadex"
)

// These tests pin one rule: a journal decision about a harvested title is
// taken, kept or undone only on the evidence that entitles it. The cache
// keeps the tracker's raw title; a pass holding an item's whole holder set
// decides; a pass holding part of it can only take back an edit its holders
// dispute; a render the current checks refuse is withheld, never served.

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

// TestTitleAuditDisputeServesTheRawTitle: a disputed season makes the whole
// decision Unknown (POLICY 1 rule 4), so neither the correction nor the
// payload's revision is written, and the warning still fires, uncorrected.
func TestTitleAuditDisputeServesTheRawTitle(t *testing.T) {
	v2 := release.Revision{Version: 2, Marker: release.RevisionVersion}
	tests := []struct {
		name   string
		census packCensus
	}{
		{"a holder resolved to another season", packCensus{resolved: []int{1}}},
		{"holders naming different episodes", packCensus{disputed: true}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			c := tt.census
			c.evidence, c.first, c.last, c.revision, c.complete = packEvidenceSingle, 5, 5, v2, true
			var reports []bool
			audit := titleAudit{
				census: map[string]packCensus{"k": c},
				check:  testCheck(t),
				report: func(_ string, titlePack, _, corrected bool) { reports = append(reports, titlePack && !corrected) },
			}
			got, judged := audit.served("k", evidenceRaw)
			if got != evidenceRaw || !judged {
				t.Errorf("served = %q, %v, want %q unedited (no [v2] either)", got, judged, evidenceRaw)
			}
			if len(reports) != 1 || !reports[0] {
				t.Errorf("reports = %v, want one uncorrected whole-season report", reports)
			}
		})
	}
}

// TestTitleAuditWarnsOnAWholeSeasonReadingThatIsNotPlain (lead 7337): a title
// one rule reads as the whole season, and others as an episode, is served
// byte for byte, even where the payload's revision could be written, and
// reported once, uncorrected.
func TestTitleAuditWarnsOnAWholeSeasonReadingThatIsNotPlain(t *testing.T) {
	const raw = "[Grp] Show S01 - E02 [1080p]"
	var reports []bool
	audit := titleAudit{
		census: map[string]packCensus{"k": {
			evidence: packEvidenceSingle, first: 2, last: 2, complete: true,
			revision: release.Revision{Version: 2, Marker: release.RevisionVersion},
		}},
		check:  testCheck(t),
		report: func(_ string, titlePack, _, corrected bool) { reports = append(reports, titlePack && !corrected) },
	}
	if got, _ := audit.served("k", raw); got != raw {
		t.Errorf("served = %q, want %q byte for byte", got, raw)
	}
	if len(reports) != 1 || !reports[0] {
		t.Errorf("reports = %v, want one uncorrected whole-season report", reports)
	}
}

// TestPartialCensusJudgesOnlyADispute: a window's census can take an edit
// back but never make one or keep one by itself.
func TestPartialCensusJudgesOnlyADispute(t *testing.T) {
	agreed := packCensus{evidence: packEvidenceSingle, first: 5, last: 5, resolved: []int{2}}
	disputed := agreed
	disputed.resolved = []int{1}
	audit := titleAudit{census: map[string]packCensus{"agreed": agreed, "disputed": disputed}, check: testCheck(t)}
	if _, judged := audit.served("agreed", evidenceRaw); judged {
		t.Error("a partial census with no dispute judged the title, want it left alone")
	}
	if got, judged := audit.served("disputed", evidenceRaw); !judged || got != evidenceRaw {
		t.Errorf("a partial census with a dispute = %q, %v, want the raw title, judged", got, judged)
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

// TestSeasonCountsReadsEachFileOwnKey (Codex 4): a batch directory named for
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

// TestDerivedTitleKeepsATwoSeasonPackWhole (lead 7337): a pack whose files
// name two real seasons is not collapsed to one season's label, whatever the
// entry resolves to.
func TestDerivedTitleKeepsATwoSeasonPackWhole(t *testing.T) {
	tor := &seadex.Torrent{Files: []seadex.File{{Name: "Show - S01E12.mkv"}, {Name: "Show - S02E01.mkv"}}}
	if got, want := derivedTitle(tor, &EntryInfo{Season: 1, SeasonKnown: true}), "Show - S01E12"; got != want {
		t.Errorf("derivedTitle = %q, want %q (no one season speaks for the pack)", got, want)
	}
}
