package indexer

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"testing/synctest"
	"time"

	"github.com/cplieger/go/slogx/capture"
	"github.com/cplieger/seadex-scout/internal/releasename/episode"
	"github.com/cplieger/seadex-scout/internal/seadex"
	"github.com/cplieger/seadex-scout/internal/tagfilter"
)

// noReads is a read budget that leaves every title read unmade and still
// lets a show title's keys be read.
var noReads = readBudget{reads: 0, within: time.Hour}

// TestTitleOfDefersOnlyWhenNoLineRefuses: a line the reader cut short (its
// time budget, the context) defers the title, unless the other line refused
// it for what it is, which is final.
func TestTitleOfDefersOnlyWhenNoLineRefuses(t *testing.T) {
	refused := func(r episode.ReadReason) episode.SetReading {
		return episode.SetReading{Outcome: episode.OutcomeRefused, Refusal: r}
	}
	none := episode.SetReading{Outcome: episode.OutcomeNoReading}
	tests := map[string]struct {
		rs   [2]episode.SetReading
		want titleOutcome
	}{
		"both lines read nothing":       {[2]episode.SetReading{none, none}, titleOK},
		"one line out of time":          {[2]episode.SetReading{refused(episode.ReasonBudget), none}, titleDeferred},
		"one line cancelled":            {[2]episode.SetReading{none, refused(episode.ReasonCanceled)}, titleDeferred},
		"a refusal after a cut":         {[2]episode.SetReading{refused(episode.ReasonBudget), refused(episode.ReasonRune)}, titleRefused},
		"a refusal before a cut":        {[2]episode.SetReading{refused(episode.ReasonLength), refused(episode.ReasonCanceled)}, titleRefused},
		"a broken contract after a cut": {[2]episode.SetReading{refused(episode.ReasonBudget), {Outcome: episode.OutcomeRead}}, titleRefused},
	}
	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			if got := titleOf(&tc.rs).outcome; got != tc.want {
				t.Errorf("titleOf outcome = %v, want %v", got, tc.want)
			}
		})
	}
}

// TestTitleCheckCountsBudgetCutsApartFromInterruptions: a read past the read
// count or the time bound is skipped, not made; a read the context cut is
// interrupted; the two are counted apart. A show title's keys spend no read,
// so they are still read once the reads are spent, but not past the time
// bound. A title refused for what it is stays refused under a cancelled
// context.
func TestTitleCheckCountsBudgetCutsApartFromInterruptions(t *testing.T) {
	const title = "Show S01E01 1080p [G]"
	t.Run("the read count", func(t *testing.T) {
		c := newTitleCheck(t.Context(), readBudget{reads: 1, within: time.Hour})
		if r := c.read(title); r.outcome != titleOK {
			t.Fatalf("first read = %v, want titleOK", r.outcome)
		}
		if r := c.read(title); r.outcome != titleDeferred {
			t.Errorf("read past the count = %v, want titleDeferred", r.outcome)
		}
		if _, o := c.showKeys("Show"); o != titleOK {
			t.Errorf("show keys past the read count = %v, want titleOK", o)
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
		if _, o := c.showKeys("Show"); o != titleDeferred {
			t.Errorf("show keys past the time bound = %v, want titleDeferred", o)
		}
		if c.skipped != 2 || c.interrupted != 0 {
			t.Errorf("(skipped, interrupted) = (%d, %d), want (2, 0)", c.skipped, c.interrupted)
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

// deferralTorrent is a single-episode release whose synthesized title the
// policy approves, under deferralInfo.
func deferralTorrent() seadex.Torrent {
	return seadex.Torrent{
		Tracker: "Nyaa", URL: "https://nyaa.si/view/11", ReleaseGroup: "G",
		Files: []seadex.File{{Length: 1 << 30, Name: "Show - S01E01 (1080p) [G].mkv"}},
	}
}

func deferralInfo(int) EntryInfo {
	return EntryInfo{Title: "Show", Kind: KindSeries, Season: 1, SeasonKnown: true}
}

// rebuildWith runs one pass of w over entries under info at now, with the
// read budget reads.
func rebuildWith(t *testing.T, w *FeedWriter, reads readBudget, now time.Time, entries []seadex.Entry, info EntryInfoFunc, kind Pass) {
	t.Helper()
	w.reads, w.now = reads, func() time.Time { return now }
	if err := w.Rebuild(t.Context(), entries, FeedInfo{Entry: info}, kind); err != nil {
		t.Fatalf("Rebuild: %v", err)
	}
}

// TestDeferredNewReleaseIsNeitherPublishedNorSeen: a new release whose title
// check did not finish is not journaled, not published and not recorded as
// seen, and counts as deferred, not held, beside the skipped reads; the next
// pass with reads to spend publishes it under its own clock.
func TestDeferredNewReleaseIsNeitherPublishedNorSeen(t *testing.T) {
	path := filepath.Join(t.TempDir(), "feed.json")
	seedEmptyFeed(t, path)
	log, rec := capture.New()
	w := NewFeedWriter(&FeedWriterConfig{Path: path, NyaaTorznabURL: "http://prowlarr/1/api"}, log, nil)
	entries := []seadex.Entry{{AniListID: 1, Torrents: []seadex.Torrent{deferralTorrent()}}}
	first := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)

	rebuildWith(t, w, noReads, first, entries, deferralInfo, FullPass)
	snap := readSnapshotFile(t, path)
	if len(snap.NyaaFeed) != 0 || snap.Published["nyaa:11"] {
		t.Fatalf("deferred pass: feed %v, published nyaa:11 %v, want neither", feedKeys(snap.NyaaFeed), snap.Published["nyaa:11"])
	}
	for attr, want := range map[capture.AttrName]string{
		"releases_deferred": "1", "releases_held": "0", "title_reads_skipped": "2", "title_reads_interrupted": "0",
	} {
		if got, ok := rec.AttrValue("indexer feed snapshot written", attr); !ok || got != want {
			t.Errorf("%s = %q (found=%v), want %s", attr, got, ok, want)
		}
	}

	retry := first.Add(time.Hour)
	rebuildWith(t, w, testReads, retry, entries, deferralInfo, FullPass)
	snap = readSnapshotFile(t, path)
	it := journalItemForKey(t, snap.NyaaFeed, "nyaa:11")
	if !snap.Published["nyaa:11"] || !it.FirstSeen.Equal(retry) || it.TitlePolicy != titlePolicyVersion {
		t.Errorf("retry: published %v, FirstSeen %v, TitlePolicy %d, want published at %v under policy %d",
			snap.Published["nyaa:11"], it.FirstSeen, it.TitlePolicy, retry, titlePolicyVersion)
	}
}

// TestJournalReadBudgetStartsAfterTheOwnership: the journal's time bound
// starts once the ownership is done, so slow ownership work does not spend
// the journal's time. The bubble's clock moves only while the pass sleeps,
// and regexp2's clock is started outside it first (startRegexpClock in the
// scout tests).
func TestJournalReadBudgetStartsAfterTheOwnership(t *testing.T) {
	readTitle(context.Background(), "Show S01E01")
	synctest.Test(t, func(t *testing.T) {
		path := filepath.Join(t.TempDir(), "feed.json")
		seedEmptyFeed(t, path)
		w := newTestWriter(path, "", false)
		w.reads = readBudget{reads: 1 << 30, within: time.Minute}
		calls := 0
		// The first call is the ownership's.
		slowOwnership := func(id int) EntryInfo {
			if calls++; calls == 1 {
				time.Sleep(time.Minute)
			}
			return deferralInfo(id)
		}
		entries := []seadex.Entry{{AniListID: 1, Torrents: []seadex.Torrent{deferralTorrent()}}}
		if err := w.Rebuild(t.Context(), entries, FeedInfo{Entry: slowOwnership}, QuickPass); err != nil {
			t.Fatalf("Rebuild: %v", err)
		}
		if it := journalItemForKey(t, readSnapshotFile(t, path).NyaaFeed, "nyaa:11"); it.TitlePolicy != titlePolicyVersion {
			t.Errorf("item policy = %d, want %d: the journal read its titles", it.TitlePolicy, titlePolicyVersion)
		}
	})
}

// TestDeferredCarriedReleaseKeepsOnlyACompatibleApproval: a carried release
// whose fresh render's title check did not finish keeps its stored render
// while that approval holds: the same source entry, routing and categories,
// and a title still bound to the release, one of its candidate titles or a
// harvested title the audit decides. Anything else is withheld for the pass,
// kept in the snapshot, and served again once a render approves it.
func TestDeferredCarriedReleaseKeepsOnlyACompatibleApproval(t *testing.T) {
	torrent := deferralTorrent()
	owner := []seadex.Entry{{AniListID: 5, Torrents: []seadex.Torrent{torrent}}}
	start := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	journaled := func(t *testing.T) (*FeedWriter, string, journalItem) {
		t.Helper()
		path := filepath.Join(t.TempDir(), "feed.json")
		seedEmptyFeed(t, path)
		w := newTestWriter(path, "", false)
		rebuildWith(t, w, testReads, start, owner, deferralInfo, FullPass)
		it := journalItemForKey(t, readSnapshotFile(t, path).NyaaFeed, "nyaa:11")
		if it.TitlePolicy != titlePolicyVersion || it.Title == "" {
			t.Fatalf("first pass item = %+v, want an approved title", it)
		}
		return w, path, it
	}
	renamed := func(id int) EntryInfo {
		info := deferralInfo(id)
		info.Title = "Another Show"
		return info
	}
	// A film holder adds Movies to the release's categories.
	filmHolder := func(id int) EntryInfo {
		if id == 9 {
			return EntryInfo{Title: "Film", Kind: KindMovie}
		}
		return deferralInfo(id)
	}
	tests := map[string]struct {
		entries  []seadex.Entry
		info     EntryInfoFunc
		withheld bool
	}{
		"the same release":     {entries: owner, info: deferralInfo},
		"a renamed show":       {entries: owner, info: renamed, withheld: true},
		"another source entry": {entries: append([]seadex.Entry{{AniListID: 2, Torrents: []seadex.Torrent{torrent}}}, owner...), info: deferralInfo, withheld: true},
		"other categories":     {entries: append(slices.Clone(owner), seadex.Entry{AniListID: 9, Torrents: []seadex.Torrent{torrent}}), info: filmHolder, withheld: true},
	}
	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			w, path, stored := journaled(t)
			rebuildWith(t, w, noReads, start.Add(time.Hour), tc.entries, tc.info, QuickPass)
			got := journalItemForKey(t, readSnapshotFile(t, path).NyaaFeed, "nyaa:11")
			wantPolicy := titlePolicyVersion
			if tc.withheld {
				wantPolicy = 0
			}
			if got.TitlePolicy != wantPolicy || got.Title != stored.Title || !got.FirstSeen.Equal(stored.FirstSeen) {
				t.Errorf("deferred pass item = (%q, policy %d, FirstSeen %v), want (%q, policy %d, FirstSeen %v)",
					got.Title, got.TitlePolicy, got.FirstSeen, stored.Title, wantPolicy, stored.FirstSeen)
			}
			if !tc.withheld {
				return
			}
			rebuildWith(t, w, testReads, start.Add(2*time.Hour), tc.entries, tc.info, QuickPass)
			if again := journalItemForKey(t, readSnapshotFile(t, path).NyaaFeed, "nyaa:11"); again.TitlePolicy != titlePolicyVersion {
				t.Errorf("retry item policy = %d, want %d: a render that approves serves it again", again.TitlePolicy, titlePolicyVersion)
			}
		})
	}
	t.Run("a harvested title", func(t *testing.T) {
		w, path, _ := journaled(t)
		const raw = "[G] Show - S01E01 (1080p)"
		snap := readSnapshotFile(t, path)
		snap.Titles = map[string]string{"nyaa:11": raw}
		snap.NyaaFeed[0].Title = raw
		data, err := json.Marshal(&snap)
		if err != nil {
			t.Fatalf("marshal: %v", err)
		}
		if err := os.WriteFile(path, data, 0o600); err != nil {
			t.Fatalf("write: %v", err)
		}
		rebuildWith(t, w, noReads, start.Add(time.Hour), owner, deferralInfo, QuickPass)
		got := journalItemForKey(t, readSnapshotFile(t, path).NyaaFeed, "nyaa:11")
		if got.TitlePolicy != titlePolicyVersion || got.Title != raw {
			t.Errorf("deferred pass item = (%q, policy %d), want the harvested title %q kept under policy %d", got.Title, got.TitlePolicy, raw, titlePolicyVersion)
		}
	})
}

// TestDeferredHarvestedTitleServesThePriorDecision: when the read of a
// harvested title or of its edit does not finish, the audit serves what the
// previous pass served from the same raw title, and otherwise the raw title
// as written; a census naming two payloads vetoes every edit with no read,
// and a deferred read reports no disagreement.
func TestDeferredHarvestedTitleServesThePriorDecision(t *testing.T) {
	const raw, edit = "Show - S01 [1080p][x265]-GRP", "Show - S01E07 [1080p][x265]-GRP"
	e := &seadex.Entry{AniListID: 1, Torrents: []seadex.Torrent{{Files: []seadex.File{{Name: "Show - S01E07.mkv", Length: 1 << 30}}}}}
	census := censusOver(map[string][]curatedRef{"k": {{entry: e, torrent: &e.Torrents[0]}}}, entryInfoFunc(nil))
	twoPayloads := map[string]packCensus{"k": census["k"]}
	c2 := twoPayloads["k"]
	c2.hashes = 2
	twoPayloads["k"] = c2
	same := map[string]priorTitle{"k": {raw: raw, served: edit}}
	tests := map[string]struct {
		reads  int
		census map[string]packCensus
		prior  map[string]priorTitle
		want   string
	}{
		"every read made":                 {reads: 1 << 30, census: census, want: edit},
		"the edit's read deferred":        {reads: 1, census: census, prior: same, want: edit},
		"the raw title's read deferred":   {reads: 0, census: census, prior: same, want: edit},
		"a prior from another raw title":  {reads: 0, census: census, prior: map[string]priorTitle{"k": {raw: "Show - S02 [1080p]", served: edit}}, want: raw},
		"no prior decision":               {reads: 1, census: census, want: raw},
		"two payloads under a prior edit": {reads: 0, census: twoPayloads, prior: same, want: raw},
	}
	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			reports := 0
			audit := titleAudit{
				census: tc.census, check: newTitleCheck(t.Context(), readBudget{reads: tc.reads, within: time.Hour}), prior: tc.prior,
				report: func(string, bool, bool, bool) { reports++ },
			}
			if got, judged := audit.served("k", raw); !judged || got != tc.want {
				t.Errorf("served = %q (judged %v), want %q", got, judged, tc.want)
			}
			if tc.reads == 0 && reports != 0 {
				t.Errorf("a deferred read reported %d disagreements, want none", reports)
			}
		})
	}
}

// TestTwinVoteOnAnUnresolvedHolder: a holder whose twin check did not finish
// cannot make the vote unanimous, and a later holder's veto still clears the
// twin; once a holder vetoed, no other holder's twin is read. Settled on an
// item, an unresolved vote keeps the twin a compatible stored approval holds,
// and gives a new release no twin.
func TestTwinVoteOnAnUnresolvedHolder(t *testing.T) {
	torrent := seadex.Torrent{
		Tracker: "Nyaa", URL: "https://nyaa.si/view/1234567", ReleaseGroup: "G",
		Files: []seadex.File{{Length: 7, Name: "Minami-ke Special (1080p) [G].mkv"}},
	}
	entries := []seadex.Entry{{AniListID: 1, Torrents: []seadex.Torrent{torrent}}, {AniListID: 2, Torrents: []seadex.Torrent{torrent}}}
	holders := []curatedRef{{entry: &entries[0], torrent: &entries[0].Torrents[0]}, {entry: &entries[1], torrent: &entries[1].Torrents[0]}}
	infoOf := func(episodes map[int]int) EntryInfoFunc {
		return func(id int) EntryInfo {
			return EntryInfo{Title: "Minami-ke Special", Kind: KindMovie, TwinEpisodes: []int{episodes[id]}, SeriesTitle: "Minami-ke"}
		}
	}
	agree, laterVeto, firstVeto := infoOf(map[int]int{1: 2, 2: 2}), infoOf(map[int]int{1: 2, 2: 0}), infoOf(map[int]int{1: 0, 2: 2})
	tests := map[string]struct {
		reads int
		info  EntryInfoFunc
		want  titleOutcome
		// asked is the reads made plus those the budget skipped.
		asked int
	}{
		"every holder read":            {reads: 1 << 30, info: agree, want: titleOK, asked: 2},
		"the second holder unresolved": {reads: 1, info: agree, want: titleDeferred, asked: 2},
		"a veto after an unresolved":   {reads: 0, info: laterVeto, want: titleRefused, asked: 1},
		"a veto first":                 {reads: 1 << 30, info: firstVeto, want: titleRefused, asked: 0},
	}
	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			c := newTitleCheck(t.Context(), readBudget{reads: tc.reads, within: time.Hour})
			vote := twinVote(c, holders, tc.info)
			if _, got := vote.settle(); got != tc.want || c.reads+c.skipped != tc.asked {
				t.Errorf("settle = %v after %d reads asked, want %v after %d", got, c.reads+c.skipped, tc.want, tc.asked)
			}
		})
	}

	unresolved := titleVote{unresolved: true}
	fresh := journalItem{GUID: "https://nyaa.si/view/1234567", AniListID: 1, NonFilm: false, Categories: []int{catMovies}}
	stored := fresh
	stored.TitlePolicy, stored.SonarrTitle = titlePolicyVersion, "Minami-ke S00E02 1080p [G]"
	other, series := stored, stored
	other.AniListID, series.NonFilm = 2, true
	for name, tc := range map[string]struct {
		stored *journalItem
		want   string
	}{
		"a compatible stored twin": {stored: &stored, want: stored.SonarrTitle},
		"another source entry":     {stored: &other},
		"another routing":          {stored: &series},
		"a new release":            {},
	} {
		it := fresh
		stampTwin(&it, unresolved, tc.stored)
		wantGUID := ""
		if tc.want != "" {
			wantGUID = twinGUID(it.GUID)
		}
		if it.SonarrTitle != tc.want || it.SonarrGUID != wantGUID {
			t.Errorf("%s: twin = (%q, %q), want (%q, %q)", name, it.SonarrTitle, it.SonarrGUID, tc.want, wantGUID)
		}
	}
}

// TestReadFreeVetoComesBeforeADeferredTitle: an occurrence whose page URL
// cannot be published is refused with no read, so a title check that would
// not have finished does not make the release deferred.
func TestReadFreeVetoComesBeforeADeferredTitle(t *testing.T) {
	torrent := deferralTorrent()
	torrent.URL = "https://nyaa.si:65536/view/11"
	entries := []seadex.Entry{{AniListID: 1, Torrents: []seadex.Torrent{torrent}}}
	w := newTestWriter(filepath.Join(t.TempDir(), "feed.json"), "", false)
	js := &journalStats{}
	pass := &journalPass{
		w: w, check: newTitleCheck(t.Context(), noReads), ev: newEvidence(entries, tagfilter.New(nil)),
		publish: map[string]bool{}, infoFor: deferralInfo, js: js, now: time.Now(),
	}
	if _, ok := pass.newJournalItem("nyaa:11"); ok {
		t.Fatal("newJournalItem rendered an unpublishable occurrence")
	}
	if js.deferred != 0 || js.unresolvable != 1 || pass.check.skipped != 0 {
		t.Errorf("(deferred, unresolvable, skipped reads) = (%d, %d, %d), want (0, 1, 0)",
			js.deferred, js.unresolvable, pass.check.skipped)
	}
}
