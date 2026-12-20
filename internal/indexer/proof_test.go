package indexer

import (
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/cplieger/go/slogx/capture"
	"github.com/cplieger/seadex-scout/internal/seadex"
)

// proofTorrent is a Nyaa single episode at view whose synthesized title
// deferralInfo approves, carrying hash (redacted when "<redacted>").
func proofTorrent(view int, hash string, tags ...string) seadex.Torrent {
	return seadex.Torrent{
		Tracker: "Nyaa", URL: "https://nyaa.si/view/" + strconv.Itoa(view), InfoHash: hash, IsBest: true,
		ReleaseGroup: "G", Tags: tags,
		Files: []seadex.File{{Length: 1 << 30, Name: "Show - S01E01 (1080p) [G].mkv"}},
	}
}

// proofPass runs one full pass of a fresh excluding writer on path at now (a
// restart between passes, as every call starts a new writer) under info.
func proofPass(t *testing.T, path string, now time.Time, info EntryInfoFunc, entries ...seadex.Entry) *capture.Recorder {
	t.Helper()
	log, rec := capture.New()
	w := newLoggedExcludingTestWriter(path, log)
	w.now = func() time.Time { return now }
	if err := w.Rebuild(t.Context(), entries, FeedInfo{Entry: info}, FullPass); err != nil {
		t.Fatalf("Rebuild: %v", err)
	}
	return rec
}

func entryOf(alID int, ts ...seadex.Torrent) seadex.Entry {
	return seadex.Entry{AniListID: alID, Torrents: ts}
}

// TestARedactedItemIsKnownByItsProofHash (STORE-DESIGN 6.2, 6.6; section 8
// test 7): an item keeps the hash its key named across passes and restarts
// where SeaDex redacts it, serves no hash it no longer lists, and is
// retracted from RSS and refused by search in the pass that warns that hash
// under another key.
func TestARedactedItemIsKnownByItsProofHash(t *testing.T) {
	h := strings.Repeat("a", 40)
	path := filepath.Join(t.TempDir(), "feed.json")
	seedEmptyFeed(t, path)
	t0 := time.Date(2026, time.December, 1, 12, 0, 0, 0, time.UTC)
	proofPass(t, path, t0, deferralInfo, entryOf(7, proofTorrent(42, h)))
	if it := journalItemForKey(t, readSnapshotFile(t, path).NyaaFeed, "nyaa:42"); it.Proof != h || it.InfoHash != h {
		t.Fatalf("published item (Proof, InfoHash) = (%q, %q), want both %q", it.Proof, it.InfoHash, h)
	}
	// Two redacted passes, each in a new writer.
	for i := 1; i <= 2; i++ {
		proofPass(t, path, t0.Add(time.Duration(i)*time.Hour), deferralInfo, entryOf(7, proofTorrent(42, "<redacted>")))
		snap := readSnapshotFile(t, path)
		it := journalItemForKey(t, snap.NyaaFeed, "nyaa:42")
		if it.Proof != h || it.InfoHash != "" {
			t.Errorf("redacted pass %d: (Proof, InfoHash) = (%q, %q), want (%q, \"\"): the proof is kept, the served hash follows the listing", i, it.Proof, it.InfoHash, h)
		}
		if byHashOf(&snap)[h] || !byKeyOf(&snap)["nyaa:42"] {
			t.Errorf("redacted pass %d: search rows by hash %v, by key %v; want the key alone (search accepts no hash SeaDex no longer lists)", i, byHashOf(&snap), byKeyOf(&snap))
		}
	}
	rec := proofPass(t, path, t0.Add(3*time.Hour), deferralInfo,
		entryOf(7, proofTorrent(42, "<redacted>")),
		entryOf(8, proofTorrent(41, h, "Broken")))
	snap := readSnapshotFile(t, path)
	if keys := feedKeys(snap.NyaaFeed); len(keys) != 0 {
		t.Errorf("nyaa feed = %v, want nyaa:42 retracted (its proof hash is warned under nyaa:41)", keys)
	}
	if byKeyOf(&snap)["nyaa:42"] {
		t.Errorf("search rows by key %v, want nyaa:42 refused in the same pass", byKeyOf(&snap))
	}
	if got, ok := rec.AttrValue("indexer feed snapshot written", "journal_warned_dropped"); !ok || got != "1" {
		t.Errorf("journal_warned_dropped = %q (found=%v), want 1", got, ok)
	}
	if got, ok := rec.AttrValue("indexer feed snapshot written", "warned_excluded"); !ok || got != "2" {
		t.Errorf("warned_excluded = %q (found=%v), want 2 (the two keys of the catalogue)", got, ok)
	}
}

// TestAHashCorrectionReplacesTheProofHash (test 7): a key whose listing
// changes from H1 to H2 is known by H2, so a warning on another listing of
// H1 leaves it served, and a later warning on H2 retracts it.
func TestAHashCorrectionReplacesTheProofHash(t *testing.T) {
	h1, h2 := strings.Repeat("a", 40), strings.Repeat("b", 40)
	path := filepath.Join(t.TempDir(), "feed.json")
	seedEmptyFeed(t, path)
	t0 := time.Date(2026, time.December, 1, 12, 0, 0, 0, time.UTC)
	proofPass(t, path, t0, deferralInfo, entryOf(7, proofTorrent(42, h1)))
	proofPass(t, path, t0.Add(time.Hour), deferralInfo,
		entryOf(7, proofTorrent(42, h2)),
		entryOf(8, proofTorrent(41, h1, "Broken")))
	snap := readSnapshotFile(t, path)
	it := journalItemForKey(t, snap.NyaaFeed, "nyaa:42")
	if it.Proof != h2 || it.InfoHash != h2 || it.TitlePolicy != titlePolicyVersion {
		t.Errorf("corrected item (Proof, InfoHash, stamp) = (%q, %q, %d), want (%q, %q, %d)", it.Proof, it.InfoHash, it.TitlePolicy, h2, h2, titlePolicyVersion)
	}
	if !byKeyOf(&snap)["nyaa:42"] {
		t.Errorf("search rows by key %v, want nyaa:42 kept (H1 is no longer its hash)", byKeyOf(&snap))
	}
	proofPass(t, path, t0.Add(2*time.Hour), deferralInfo,
		entryOf(7, proofTorrent(42, "<redacted>")),
		entryOf(8, proofTorrent(43, h2, "Broken")))
	if keys := feedKeys(readSnapshotFile(t, path).NyaaFeed); len(keys) != 0 {
		t.Errorf("nyaa feed = %v, want nyaa:42 retracted by its corrected proof hash", keys)
	}
}

// TestACorrectionReplacesTheProofEvenWhenTheRenderFails (6.2): the proof is
// the key's current hash whatever this pass's render gives.
func TestACorrectionReplacesTheProofEvenWhenTheRenderFails(t *testing.T) {
	h1, h2 := strings.Repeat("a", 40), strings.Repeat("b", 40)
	path := filepath.Join(t.TempDir(), "feed.json")
	seedEmptyFeed(t, path)
	t0 := time.Date(2026, time.December, 1, 12, 0, 0, 0, time.UTC)
	proofPass(t, path, t0, deferralInfo, entryOf(7, proofTorrent(42, h1)))
	unrenderable := seadex.Torrent{Tracker: "Nyaa", URL: "https://nyaa.si/view/42", InfoHash: h2, IsBest: true}
	proofPass(t, path, t0.Add(time.Hour), deferralInfo, entryOf(7, unrenderable))
	it := journalItemForKey(t, readSnapshotFile(t, path).NyaaFeed, "nyaa:42")
	if it.Proof != h2 || it.TitlePolicy != 0 {
		t.Errorf("withheld item (Proof, stamp) = (%q, %d), want (%q, 0)", it.Proof, it.TitlePolicy, h2)
	}
}

// TestAmbiguousCurrentHashesClearTheProofHash (test 7): a key whose current
// listings name two hashes is known by neither once both are redacted.
func TestAmbiguousCurrentHashesClearTheProofHash(t *testing.T) {
	h1, h2 := strings.Repeat("a", 40), strings.Repeat("b", 40)
	path := filepath.Join(t.TempDir(), "feed.json")
	seedEmptyFeed(t, path)
	t0 := time.Date(2026, time.December, 1, 12, 0, 0, 0, time.UTC)
	proofPass(t, path, t0, deferralInfo, entryOf(7, proofTorrent(42, h1)), entryOf(9, proofTorrent(42, h2)))
	if it := journalItemForKey(t, readSnapshotFile(t, path).NyaaFeed, "nyaa:42"); it.Proof != "" {
		t.Errorf("Proof = %q, want none (two current hashes)", it.Proof)
	}
	proofPass(t, path, t0.Add(time.Hour), deferralInfo,
		entryOf(7, proofTorrent(42, "<redacted>")), entryOf(9, proofTorrent(42, "<redacted>")),
		entryOf(8, proofTorrent(41, h1, "Broken")))
	journalItemForKey(t, readSnapshotFile(t, path).NyaaFeed, "nyaa:42")
}

// TestAHashlessSelectedOccurrenceKeepsTheKeysProofHash (test 7): the item
// serves its selected occurrence's hash, none, while its key's other
// occurrence names the proof hash, by which a warning retracts it.
func TestAHashlessSelectedOccurrenceKeepsTheKeysProofHash(t *testing.T) {
	h := strings.Repeat("a", 40)
	path := filepath.Join(t.TempDir(), "feed.json")
	seedEmptyFeed(t, path)
	t0 := time.Date(2026, time.December, 1, 12, 0, 0, 0, time.UTC)
	// Occurrences sort by AniList id: entry 6's hashless one renders.
	proofPass(t, path, t0, deferralInfo, entryOf(6, proofTorrent(42, "")), entryOf(7, proofTorrent(42, h)))
	if it := journalItemForKey(t, readSnapshotFile(t, path).NyaaFeed, "nyaa:42"); it.InfoHash != "" || it.Proof != h {
		t.Errorf("(InfoHash, Proof) = (%q, %q), want (\"\", %q)", it.InfoHash, it.Proof, h)
	}
	proofPass(t, path, t0.Add(time.Hour), deferralInfo,
		entryOf(6, proofTorrent(42, "")), entryOf(7, proofTorrent(42, "<redacted>")),
		entryOf(8, proofTorrent(41, h, "Broken")))
	if keys := feedKeys(readSnapshotFile(t, path).NyaaFeed); len(keys) != 0 {
		t.Errorf("nyaa feed = %v, want nyaa:42 retracted by its proof hash", keys)
	}
}

// TestAProofHoldersVoteOnlyTakesAway (6.2): a live listing that carries a
// redacted item's proof hash under another key may remove the item's tvdb id
// and twin, and never gives one.
func TestAProofHoldersVoteOnlyTakesAway(t *testing.T) {
	h := strings.Repeat("a", 40)
	t0 := time.Date(2026, time.December, 1, 12, 0, 0, 0, time.UTC)
	twinOf := func(series string, ep, tvdb int) EntryInfo {
		return EntryInfo{Title: "Some OVA", TvdbID: tvdb, TwinEpisodes: []int{ep}, TwinEntryEpisodes: 1, SeriesTitle: series}
	}
	special := func(view int, hash string) seadex.Torrent {
		tor := twinTorrent()
		tor.URL, tor.InfoHash = "https://nyaa.si/view/"+strconv.Itoa(view), hash
		return tor
	}
	for _, tc := range []struct {
		name      string
		item      EntryInfo
		holder    EntryInfo
		wantTvdb  int
		wantTwin  bool
		wantStamp bool
	}{
		{name: "an agreeing holder keeps both", item: twinOf("Code Geass", 4, 79525), holder: twinOf("Code Geass", 4, 79525), wantTvdb: 79525, wantTwin: true, wantStamp: true},
		{name: "another positive id removes the id", item: twinOf("Code Geass", 4, 79525), holder: twinOf("Code Geass", 4, 102261), wantTwin: true, wantStamp: true},
		{name: "another twin removes the twin, withholding nothing", item: twinOf("Code Geass", 4, 79525), holder: twinOf("Code Geass", 5, 79525), wantTvdb: 79525, wantStamp: true},
		{name: "the holder's id is never given", item: EntryInfo{Title: "Some OVA"}, holder: twinOf("Code Geass", 4, 79525), wantStamp: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "feed.json")
			seedEmptyFeed(t, path)
			info := func(alID int) EntryInfo {
				if alID == 8 {
					return tc.holder
				}
				return tc.item
			}
			proofPass(t, path, t0, info, entryOf(7, special(42, h)))
			proofPass(t, path, t0.Add(time.Hour), info, entryOf(7, special(42, "<redacted>")), entryOf(8, special(41, h)))
			it := journalItemForKey(t, readSnapshotFile(t, path).NyaaFeed, "nyaa:42")
			if it.TvdbID != tc.wantTvdb || (it.SonarrTitle != "") != tc.wantTwin || (it.TitlePolicy == titlePolicyVersion) != tc.wantStamp {
				t.Errorf("(TvdbID, twin, stamp) = (%d, %q, %d), want (%d, twin %v, stamped %v)", it.TvdbID, it.SonarrTitle, it.TitlePolicy, tc.wantTvdb, tc.wantTwin, tc.wantStamp)
			}
		})
	}
}
