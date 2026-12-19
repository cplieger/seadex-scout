package indexer

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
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

// oneRead is a read budget that lets one title read through per unit.
var oneRead = readBudget{reads: 1, within: time.Hour}

// TestTitleOfDefersOnlyWhenNoLineRefuses: a line the reader cut short (its
// time budget, the context) defers the title, unless the other line refused
// it for what it is, which is final. A cut line is reported whatever the
// outcome, so the interruption is counted beside a refusal too.
func TestTitleOfDefersOnlyWhenNoLineRefuses(t *testing.T) {
	refused := func(r episode.ReadReason) episode.SetReading {
		return episode.SetReading{Outcome: episode.OutcomeRefused, Refusal: r}
	}
	none := episode.SetReading{Outcome: episode.OutcomeNoReading}
	tests := map[string]struct {
		rs   [2]episode.SetReading
		want titleOutcome
		cut  bool
	}{
		"both lines read nothing":       {[2]episode.SetReading{none, none}, titleOK, false},
		"one line out of time":          {[2]episode.SetReading{refused(episode.ReasonBudget), none}, titleDeferred, true},
		"one line cancelled":            {[2]episode.SetReading{none, refused(episode.ReasonCanceled)}, titleDeferred, true},
		"a refusal after a cut":         {[2]episode.SetReading{refused(episode.ReasonBudget), refused(episode.ReasonRune)}, titleRefused, true},
		"a refusal before a cut":        {[2]episode.SetReading{refused(episode.ReasonLength), refused(episode.ReasonCanceled)}, titleRefused, true},
		"a broken contract after a cut": {[2]episode.SetReading{refused(episode.ReasonBudget), {Outcome: episode.OutcomeRead}}, titleRefused, true},
		"a refusal with no cut":         {[2]episode.SetReading{refused(episode.ReasonUTF8), none}, titleRefused, false},
	}
	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			if got := titleOf(&tc.rs); got.outcome != tc.want || got.cut != tc.cut {
				t.Errorf("titleOf = (%v, cut %v), want (%v, cut %v)", got.outcome, got.cut, tc.want, tc.cut)
			}
		})
	}
}

// TestTitleCheckCountsBudgetCutsApartFromInterruptions: a read past the read
// count or the time bound is skipped, not made; a read the context cut is
// interrupted; the two are counted apart. A show title's keys spend no read,
// so they are still read once the reads are spent, but not past the time
// bound, and none is keyed under a cancelled context. A title refused for
// what it is stays refused under a cancelled context.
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
		if _, o := c.showKeys("Show"); o != titleDeferred {
			t.Errorf("show keys under a cancelled context = %v, want titleDeferred", o)
		}
		if c.skipped != 0 || c.interrupted != 2 {
			t.Errorf("(skipped, interrupted) = (%d, %d), want (0, 2)", c.skipped, c.interrupted)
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

// twinTorrent is a special whose own title places nothing and whose twin
// is the series' S00E04, under twinInfo.
func twinTorrent() seadex.Torrent {
	return seadex.Torrent{
		Tracker: "Nyaa", URL: "https://nyaa.si/view/2133634", ReleaseGroup: "G",
		Files: []seadex.File{{Length: 7, Name: "Lelouch of the Resurrection (1080p) [G].mkv"}},
	}
}

func twinInfo(int) EntryInfo {
	return EntryInfo{Title: "Some OVA", TvdbID: 79525, TwinEpisodes: []int{4}, TwinEntryEpisodes: 1, SeriesTitle: "Code Geass"}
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

// served is what the feed at path serves class on its Nyaa feed.
func served(t *testing.T, path string, class requester) []item {
	t.Helper()
	return warmedIndexer(&Config{SnapshotPath: path, NyaaTorznabURL: "http://prowlarr/1/api"}, nil, nil).feedFor(upstreamNyaa, class)
}

// titlesOf is the titles of items, in order.
func titlesOf(items []item) []string {
	out := make([]string, 0, len(items))
	for i := range items {
		out = append(out, items[i].Title)
	}
	return out
}

// TestDeferredNewReleaseIsNeitherPublishedNorSeen: a new release whose title
// check did not finish is not journaled, and neither its key nor its hash is
// recorded as seen; it counts as deferred, not held, beside the skipped
// reads. The next pass with reads to spend publishes it under its own clock
// and records both signals.
func TestDeferredNewReleaseIsNeitherPublishedNorSeen(t *testing.T) {
	const hash = "0123456789abcdef0123456789abcdef01234567"
	path := filepath.Join(t.TempDir(), "feed.json")
	seedEmptyFeed(t, path)
	log, rec := capture.New()
	w := NewFeedWriter(&FeedWriterConfig{Path: path, NyaaTorznabURL: "http://prowlarr/1/api"}, log, nil)
	torrent := deferralTorrent()
	torrent.InfoHash = hash
	entries := []seadex.Entry{{AniListID: 1, Torrents: []seadex.Torrent{torrent}}}
	first := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)

	rebuildWith(t, w, noReads, first, entries, deferralInfo, FullPass)
	snap := readSnapshotFile(t, path)
	if len(snap.NyaaFeed) != 0 || snap.Published["nyaa:11"] || snap.Published["nyaa:h:"+hash] {
		t.Fatalf("deferred pass: feed %v, published %v, want no item and no signal", feedKeys(snap.NyaaFeed), snap.Published)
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
	if !snap.Published["nyaa:11"] || !snap.Published["nyaa:h:"+hash] || !it.FirstSeen.Equal(retry) || it.TitlePolicy != titlePolicyVersion || it.GUID != "https://nyaa.si/view/11" {
		t.Errorf("retry: published %v, item (%v, policy %d, GUID %q), want both signals, published at %v under policy %d",
			snap.Published, it.FirstSeen, it.TitlePolicy, it.GUID, retry, titlePolicyVersion)
	}
}

// TestDeferredTwinDefersANewRelease: a new release whose own title is
// approved but whose twin vote did not finish is not published: it is
// published whole, original and twin, on a later pass.
func TestDeferredTwinDefersANewRelease(t *testing.T) {
	path := filepath.Join(t.TempDir(), "feed.json")
	seedEmptyFeed(t, path)
	w := newTestWriter(path, "", false)
	entries := []seadex.Entry{{AniListID: 21519, Torrents: []seadex.Torrent{twinTorrent()}}}
	start := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)

	rebuildWith(t, w, oneRead, start, entries, twinInfo, QuickPass)
	if snap := readSnapshotFile(t, path); len(snap.NyaaFeed) != 0 || snap.Published["nyaa:2133634"] {
		t.Fatalf("deferred twin: feed %v, published %v, want nothing", feedKeys(snap.NyaaFeed), snap.Published)
	}
	rebuildWith(t, w, testReads, start.Add(time.Hour), entries, twinInfo, QuickPass)
	if it := journalItemForKey(t, readSnapshotFile(t, path).NyaaFeed, "nyaa:2133634"); it.SonarrTitle == "" || it.TitlePolicy != titlePolicyVersion {
		t.Errorf("retry item = %+v, want it published with its twin", it)
	}
}

// TestReadAllowanceCountsOnlyTheReadersTime: the read allowance is spent by
// the reader calls alone, so slow work around them (here every entry-info
// lookup, which the ownership, the renders and the census all make) leaves
// the journal its reads, and the pass takes no time of its own beyond that
// work. The bubble's clock moves only while the pass sleeps, and regexp2's
// clock is started outside it first (startRegexpClock in the scout tests).
func TestReadAllowanceCountsOnlyTheReadersTime(t *testing.T) {
	readTitle(context.Background(), "Show S01E01")
	synctest.Test(t, func(t *testing.T) {
		path := filepath.Join(t.TempDir(), "feed.json")
		seedEmptyFeed(t, path)
		w := newTestWriter(path, "", false)
		w.reads = readBudget{reads: 1 << 30, within: time.Minute}
		lookups := 0
		slow := func(id int) EntryInfo {
			lookups++
			time.Sleep(time.Minute)
			return deferralInfo(id)
		}
		entries := []seadex.Entry{{AniListID: 1, Torrents: []seadex.Torrent{deferralTorrent()}}}
		start := time.Now()
		if err := w.Rebuild(t.Context(), entries, FeedInfo{Entry: slow}, QuickPass); err != nil {
			t.Fatalf("Rebuild: %v", err)
		}
		if took := time.Since(start); took != time.Duration(lookups)*time.Minute {
			t.Errorf("pass took %v over %d one-minute lookups, want exactly their time", took, lookups)
		}
		if it := journalItemForKey(t, readSnapshotFile(t, path).NyaaFeed, "nyaa:11"); it.TitlePolicy != titlePolicyVersion {
			t.Errorf("item policy = %d after %d slow lookups, want %d: the journal read its titles", it.TitlePolicy, lookups, titlePolicyVersion)
		}
	})
}

// roundTrip is an http.RoundTripper made of a function.
type roundTrip func(*http.Request) (*http.Response, error)

func (f roundTrip) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

// TestHarvestDoesNotSpendTheJournalsReadAllowance: a full pass whose Prowlarr
// answer takes longer than the journal's whole read allowance still audits
// the title it harvested: the season claim over one episode is corrected.
func TestHarvestDoesNotSpendTheJournalsReadAllowance(t *testing.T) {
	readTitle(context.Background(), "Show S01E01")
	synctest.Test(t, func(t *testing.T) {
		body := strings.ReplaceAll(torznabBody(torznabItem("[G] Show S01 [1080p]", "https://nyaa.si/view/11")), "http://prowlarr:9696", "http://prowlarr")
		slow := roundTrip(func(r *http.Request) (*http.Response, error) {
			time.Sleep(45 * time.Second)
			return &http.Response{
				StatusCode: http.StatusOK, Header: http.Header{"Content-Type": {"application/rss+xml"}},
				Body: io.NopCloser(strings.NewReader(body)), Request: r,
			}, nil
		})
		path := filepath.Join(t.TempDir(), "feed.json")
		seedEmptyFeed(t, path)
		w := NewFeedWriter(&FeedWriterConfig{Path: path, NyaaTorznabURL: "http://prowlarr/1/api"}, nil, &http.Client{Transport: slow})
		w.reads = readBudget{reads: 1 << 30, within: 30 * time.Second}
		entries := []seadex.Entry{{AniListID: 1, Torrents: []seadex.Torrent{deferralTorrent()}}}
		if err := w.Rebuild(t.Context(), entries, FeedInfo{Entry: deferralInfo}, FullPass); err != nil {
			t.Fatalf("Rebuild: %v", err)
		}
		snap := readSnapshotFile(t, path)
		if got := journalItemForKey(t, snap.NyaaFeed, "nyaa:11").Title; got != "[G] Show S01E01 [1080p]" {
			t.Errorf("served title = %q (harvested %q), want the audited correction", got, snap.Titles["nyaa:11"])
		}
	})
}

// TestDeferredCarriedReleaseIsWithheldForThePass: a carried release whose
// title check did not finish is withheld for the pass: kept in the snapshot
// under its GUID, FirstSeen and stored title, served to nobody, with every
// read-free field this pass's own (a new holder's other TheTVDB id voids the
// id, and its best marker is folded in). The next pass whose reads finish
// serves the same item again: one row, no new publication.
func TestDeferredCarriedReleaseIsWithheldForThePass(t *testing.T) {
	path := filepath.Join(t.TempDir(), "feed.json")
	seedEmptyFeed(t, path)
	w := newTestWriter(path, "", false)
	owner := []seadex.Entry{{AniListID: 5, Torrents: []seadex.Torrent{deferralTorrent()}}}
	best := deferralTorrent()
	best.IsBest = true
	joined := append([]seadex.Entry{{AniListID: 9, Torrents: []seadex.Torrent{best}}}, owner...)
	ids := func(id int) EntryInfo {
		info := deferralInfo(id)
		info.TvdbID = 100 + id
		return info
	}
	start := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	rebuildWith(t, w, testReads, start, owner, ids, QuickPass)
	before := readSnapshotFile(t, path)
	stored := journalItemForKey(t, before.NyaaFeed, "nyaa:11")
	if stored.TitlePolicy != titlePolicyVersion || stored.TvdbID != 105 || stored.DownloadVolumeFactor != dvfAlt {
		t.Fatalf("first pass item = %+v, want an approved alt item with id 105", stored)
	}

	rebuildWith(t, w, noReads, start.Add(time.Hour), joined, ids, QuickPass)
	got := journalItemForKey(t, readSnapshotFile(t, path).NyaaFeed, "nyaa:11")
	if got.TitlePolicy != 0 || got.Title != stored.Title || got.GUID != stored.GUID || !got.FirstSeen.Equal(stored.FirstSeen) {
		t.Errorf("deferred pass item = (%q, policy %d, %q, %v), want it withheld as (%q, policy 0, %q, %v)",
			got.Title, got.TitlePolicy, got.GUID, got.FirstSeen, stored.Title, stored.GUID, stored.FirstSeen)
	}
	if got.TvdbID != 0 || got.DownloadVolumeFactor != dvfBest {
		t.Errorf("deferred pass read-free fields = (tvdb %d, marker %q), want this pass's (0, %q)", got.TvdbID, got.DownloadVolumeFactor, dvfBest)
	}
	if items := served(t, path, requesterAny); len(items) != 0 {
		t.Errorf("deferred pass serves %v, want nothing", titlesOf(items))
	}

	rebuildWith(t, w, testReads, start.Add(2*time.Hour), owner, ids, QuickPass)
	after := readSnapshotFile(t, path)
	again := journalItemForKey(t, after.NyaaFeed, "nyaa:11")
	if len(after.NyaaFeed) != 1 || len(after.Published) != len(before.Published) {
		t.Errorf("retry: %d rows, %d published, want 1 and %d", len(after.NyaaFeed), len(after.Published), len(before.Published))
	}
	if again.TitlePolicy != titlePolicyVersion || again.Title != stored.Title || again.GUID != stored.GUID || !again.FirstSeen.Equal(stored.FirstSeen) || again.TvdbID != 105 {
		t.Errorf("retry item = %+v, want the first pass's item %+v", again, stored)
	}
}

// TestDeferredTwinWithholdsTheCarriedItem: a carried release whose own title
// is approved but whose twin vote did not finish is withheld for the pass, so
// Sonarr is never offered the original in its twin's place; its own
// numbering is not the series'. Pass N serves the twin, pass N+1 nothing, and
// pass N+2, whose reads finish, the same twin under the same item.
func TestDeferredTwinWithholdsTheCarriedItem(t *testing.T) {
	path := filepath.Join(t.TempDir(), "feed.json")
	seedEmptyFeed(t, path)
	w := newTestWriter(path, "", false)
	entries := []seadex.Entry{{AniListID: 21519, Torrents: []seadex.Torrent{twinTorrent()}}}
	start := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)

	rebuildWith(t, w, testReads, start, entries, twinInfo, QuickPass)
	stored := journalItemForKey(t, readSnapshotFile(t, path).NyaaFeed, "nyaa:2133634")
	first := titlesOf(served(t, path, requesterTV))
	if stored.TitlePolicy != titlePolicyVersion || stored.SonarrTitle == "" || len(first) != 1 || first[0] != stored.SonarrTitle {
		t.Fatalf("pass N: item %+v serves Sonarr %v, want its twin alone", stored, first)
	}

	rebuildWith(t, w, oneRead, start.Add(time.Hour), entries, twinInfo, QuickPass)
	if got := journalItemForKey(t, readSnapshotFile(t, path).NyaaFeed, "nyaa:2133634"); got.TitlePolicy != 0 || got.GUID != stored.GUID {
		t.Errorf("pass N+1 item = (policy %d, %q), want it withheld under %q", got.TitlePolicy, got.GUID, stored.GUID)
	}
	if items := served(t, path, requesterTV); len(items) != 0 {
		t.Errorf("pass N+1 serves Sonarr %v, want nothing", titlesOf(items))
	}

	rebuildWith(t, w, testReads, start.Add(2*time.Hour), entries, twinInfo, QuickPass)
	snap := readSnapshotFile(t, path)
	again := journalItemForKey(t, snap.NyaaFeed, "nyaa:2133634")
	if len(snap.NyaaFeed) != 1 || again.Title != stored.Title || again.GUID != stored.GUID || again.SonarrTitle != stored.SonarrTitle ||
		again.SonarrGUID != stored.SonarrGUID || !again.FirstSeen.Equal(stored.FirstSeen) || again.TitlePolicy != titlePolicyVersion {
		t.Errorf("pass N+2: %d rows, item %+v, want the pass N item %+v", len(snap.NyaaFeed), again, stored)
	}
	if got := titlesOf(served(t, path, requesterTV)); len(got) != 1 || got[0] != stored.SonarrTitle {
		t.Errorf("pass N+2 serves Sonarr %v, want one twin %q", got, stored.SonarrTitle)
	}
}

// TestRestartDuringADeferralDecidesAsACleanStart: no state outside the
// snapshot decides what a pass serves, so a fresh writer over the snapshot a
// deferred pass starts from writes what the running writer writes.
func TestRestartDuringADeferralDecidesAsACleanStart(t *testing.T) {
	dir := t.TempDir()
	running, restarted := filepath.Join(dir, "running.json"), filepath.Join(dir, "restarted.json")
	seedEmptyFeed(t, running)
	w := newTestWriter(running, "", false)
	entries := []seadex.Entry{{AniListID: 5, Torrents: []seadex.Torrent{deferralTorrent(), twinTorrent()}}}
	info := func(id int) EntryInfo {
		info := twinInfo(id)
		info.Title, info.Kind, info.Season, info.SeasonKnown = "Show", KindSeries, 1, true
		return info
	}
	start := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	rebuildWith(t, w, testReads, start, entries, info, QuickPass)
	data, err := os.ReadFile(running)
	if err != nil {
		t.Fatalf("read: %v", err)
	}
	if err := os.WriteFile(restarted, data, 0o600); err != nil {
		t.Fatalf("write: %v", err)
	}
	rebuildWith(t, w, oneRead, start.Add(time.Hour), entries, info, QuickPass)
	rebuildWith(t, newTestWriter(restarted, "", false), oneRead, start.Add(time.Hour), entries, info, QuickPass)
	a, b := readSnapshotFile(t, running), readSnapshotFile(t, restarted)
	ja, _ := json.Marshal(&a)
	jb, _ := json.Marshal(&b)
	if !bytes.Equal(ja, jb) {
		t.Errorf("restarted writer wrote\n%s\nwant the running writer's\n%s", jb, ja)
	}
}

// TestAuditThatDidNotFinishJudgesNothing: a harvested title is judged only
// when every read its decision needs finished; one that did not is not
// judged and reports nothing, so the item keeps its render's title. Two
// payloads veto every edit, so the raw title is served whatever its read
// gives.
func TestAuditThatDidNotFinishJudgesNothing(t *testing.T) {
	const raw, edit = "Show - S01 [1080p][x265]-GRP", "Show - S01E07 [1080p][x265]-GRP"
	e := &seadex.Entry{AniListID: 1, Torrents: []seadex.Torrent{{Files: []seadex.File{{Name: "Show - S01E07.mkv", Length: 1 << 30}}}}}
	census := censusOver(map[string][]curatedRef{"k": {{entry: e, torrent: &e.Torrents[0]}}}, entryInfoFunc(nil))
	twoPayloads := map[string]packCensus{"k": census["k"]}
	c2 := twoPayloads["k"]
	c2.hashes = 2
	twoPayloads["k"] = c2
	tests := map[string]struct {
		census map[string]packCensus
		want   string
		reads  int
		judged bool
	}{
		"every read made":                  {reads: 1 << 30, census: census, want: edit, judged: true},
		"the edit's approval did not run":  {reads: 1, census: census},
		"the raw title's read did not run": {reads: 0, census: census},
		"two payloads":                     {reads: 0, census: twoPayloads, want: raw, judged: true},
	}
	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			reports := 0
			audit := titleAudit{
				census: tc.census, check: newTitleCheck(t.Context(), readBudget{reads: tc.reads, within: time.Hour}),
				report: func(string, bool, bool, bool) { reports++ },
			}
			got, judged := audit.served("k", raw)
			if judged != tc.judged || judged && got != tc.want {
				t.Errorf("served = (%q, judged %v), want (%q, judged %v)", got, judged, tc.want, tc.judged)
			}
			if !judged && reports != 0 {
				t.Errorf("an unjudged title reported %d disagreements, want none", reports)
			}
		})
	}
}

// harvested writes raw into the feed at path as key's harvested title.
func harvested(t *testing.T, path, key, raw string) {
	t.Helper()
	snap := readSnapshotFile(t, path)
	snap.Titles = map[string]string{key: raw}
	writeSnapshotFile(t, path, &snap)
}

// TestDeferredAuditKeepsTheRendersTitle: when SeaDex corrects a release's
// files (H1, episode 7, to H2, episode 8, under the same key and harvested
// title) and the audit's read or its edit's approval does not finish, the
// item serves the title its render approved this pass: never the old edit,
// nor the season claim the files now disprove. The retry edits from H2.
func TestDeferredAuditKeepsTheRendersTitle(t *testing.T) {
	const raw = "[G] Show - S01 [1080p]"
	h1 := deferralTorrent()
	h1.InfoHash, h1.Files = "1111111111111111111111111111111111111111", []seadex.File{{Length: 1 << 30, Name: "Show - S01E07 (1080p) [G].mkv"}}
	h2 := h1
	h2.InfoHash, h2.Files = "2222222222222222222222222222222222222222", []seadex.File{{Length: 1 << 30, Name: "Show - S01E08 (1080p) [G].mkv"}}
	one := func(t seadex.Torrent) []seadex.Entry {
		return []seadex.Entry{{AniListID: 5, Torrents: []seadex.Torrent{t}}}
	}
	start := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)

	// The title the render approves for H2, from a pass with no harvested title.
	refPath := filepath.Join(t.TempDir(), "ref.json")
	seedEmptyFeed(t, refPath)
	rebuildWith(t, newTestWriter(refPath, "", false), testReads, start, one(h2), deferralInfo, QuickPass)
	rendered := journalItemForKey(t, readSnapshotFile(t, refPath).NyaaFeed, "nyaa:11").Title

	for name, reads := range map[string]readBudget{"the raw title's read": oneRead, "the edit's approval": {reads: 2, within: time.Hour}} {
		t.Run(name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "feed.json")
			seedEmptyFeed(t, path)
			w := newTestWriter(path, "", false)
			rebuildWith(t, w, testReads, start, one(h1), deferralInfo, QuickPass)
			harvested(t, path, "nyaa:11", raw)
			rebuildWith(t, w, testReads, start.Add(time.Hour), one(h1), deferralInfo, QuickPass)
			if got := journalItemForKey(t, readSnapshotFile(t, path).NyaaFeed, "nyaa:11").Title; got != "[G] Show - S01E07 [1080p]" {
				t.Fatalf("H1 pass title = %q, want the audit's correction to episode 7", got)
			}

			rebuildWith(t, w, reads, start.Add(2*time.Hour), one(h2), deferralInfo, QuickPass)
			got := journalItemForKey(t, readSnapshotFile(t, path).NyaaFeed, "nyaa:11")
			if got.Title != rendered || got.TitlePolicy != titlePolicyVersion {
				t.Errorf("H2 pass, audit unfinished: (%q, policy %d), want the render's approved %q", got.Title, got.TitlePolicy, rendered)
			}

			rebuildWith(t, w, testReads, start.Add(3*time.Hour), one(h2), deferralInfo, QuickPass)
			if got := journalItemForKey(t, readSnapshotFile(t, path).NyaaFeed, "nyaa:11").Title; got != "[G] Show - S01E08 [1080p]" {
				t.Errorf("retry title = %q, want the audit's correction to episode 8", got)
			}
		})
	}
}

// TestTwinVoteVetoesBeforeAnyRead: every holder's twin candidate is built
// before any check runs, so a holder with no run, or two holders with
// different candidates, veto with no read. A holder whose check did not
// finish leaves the vote unresolved.
func TestTwinVoteVetoesBeforeAnyRead(t *testing.T) {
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
	// A series title the feed cannot serve byte for byte: each holder's check
	// refuses its candidate with no read.
	unservable := func(id int) EntryInfo {
		info := infoOf(map[int]int{1: 2, 2: 2})(id)
		info.SeriesTitle = "Minami\x01ke"
		return info
	}
	tests := map[string]struct {
		info  EntryInfoFunc
		reads int
		want  titleOutcome
		// asked is the reads made plus those the budget skipped.
		asked int
	}{
		"every holder read":            {reads: 1 << 30, info: infoOf(map[int]int{1: 2, 2: 2}), want: titleOK, asked: 2},
		"the second holder unresolved": {reads: 1, info: infoOf(map[int]int{1: 2, 2: 2}), want: titleDeferred, asked: 2},
		"a later holder with no run":   {reads: 1 << 30, info: infoOf(map[int]int{1: 2, 2: 0}), want: titleRefused, asked: 0},
		"two different candidates":     {reads: 1 << 30, info: infoOf(map[int]int{1: 2, 2: 3}), want: titleRefused, asked: 0},
		"a refused candidate":          {reads: 1 << 30, info: unservable, want: titleRefused, asked: 0},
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
}

// TestUnrenderableCarriedItemIsWithheld: a still-curated release no current
// occurrence renders is kept for its GUID and FirstSeen, withheld from the
// wire with its stored twin and id, and counted; once it renders again it
// is served as the same item.
func TestUnrenderableCarriedItemIsWithheld(t *testing.T) {
	path := filepath.Join(t.TempDir(), "feed.json")
	seedEmptyFeed(t, path)
	log, rec := capture.New()
	w := newLoggedTestWriter(path, log)
	entries := []seadex.Entry{{AniListID: 21519, Torrents: []seadex.Torrent{twinTorrent()}}}
	// A page URL the item cannot be published under, on the same key.
	unpublishable := twinTorrent()
	unpublishable.URL = "https://nyaa.si:65536/view/2133634"
	start := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	rebuildWith(t, w, testReads, start, entries, twinInfo, QuickPass)
	stored := journalItemForKey(t, readSnapshotFile(t, path).NyaaFeed, "nyaa:2133634")

	rebuildWith(t, w, testReads, start.Add(time.Hour), []seadex.Entry{{AniListID: 21519, Torrents: []seadex.Torrent{unpublishable}}}, twinInfo, QuickPass)
	if got := journalItemForKey(t, readSnapshotFile(t, path).NyaaFeed, "nyaa:2133634"); got.TitlePolicy != 0 || got.GUID != stored.GUID {
		t.Errorf("unrenderable pass item = (policy %d, %q), want it withheld under %q", got.TitlePolicy, got.GUID, stored.GUID)
	}
	if items := served(t, path, requesterAny); len(items) != 0 {
		t.Errorf("unrenderable pass serves %v, want nothing", titlesOf(items))
	}
	if got := rec.AttrValuesExact("indexer feed snapshot written", "journal_stored_unrenderable"); len(got) != 2 || got[1] != "1" {
		t.Errorf("journal_stored_unrenderable per pass = %v, want [0 1]", got)
	}

	rebuildWith(t, w, testReads, start.Add(2*time.Hour), entries, twinInfo, QuickPass)
	if again := journalItemForKey(t, readSnapshotFile(t, path).NyaaFeed, "nyaa:2133634"); again.TitlePolicy != titlePolicyVersion || again.SonarrTitle != stored.SonarrTitle || again.GUID != stored.GUID {
		t.Errorf("rendered again: %+v, want the first item %+v", again, stored)
	}
}

// TestWarnedReleaseIsRetractedUnderADeferral: a curation warning retracts a
// carried release with no read, so a title check that would not have
// finished does not keep it.
func TestWarnedReleaseIsRetractedUnderADeferral(t *testing.T) {
	path := filepath.Join(t.TempDir(), "feed.json")
	seedEmptyFeed(t, path)
	w := NewFeedWriter(&FeedWriterConfig{Path: path, TagFilter: feedExcludesWarnings(), NyaaTorznabURL: "http://prowlarr/1/api"}, nil, nil)
	start := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	rebuildWith(t, w, testReads, start, []seadex.Entry{{AniListID: 5, Torrents: []seadex.Torrent{deferralTorrent()}}}, deferralInfo, QuickPass)
	broken := deferralTorrent()
	broken.Tags = []string{"broken"}
	rebuildWith(t, w, noReads, start.Add(time.Hour), []seadex.Entry{{AniListID: 5, Torrents: []seadex.Torrent{broken}}}, deferralInfo, QuickPass)
	if snap := readSnapshotFile(t, path); len(snap.NyaaFeed) != 0 {
		t.Errorf("feed = %v, want the warned release retracted", feedKeys(snap.NyaaFeed))
	}
}

// TestOversizedFilmTitleIsNotJournaled: a film's title takes no check, so
// the persisted-field limit is applied once the title is known: a film whose
// title would exceed it is not journaled.
func TestOversizedFilmTitleIsNotJournaled(t *testing.T) {
	path := filepath.Join(t.TempDir(), "feed.json")
	seedEmptyFeed(t, path)
	log, rec := capture.New()
	w := newLoggedTestWriter(path, log)
	film := func(int) EntryInfo {
		return EntryInfo{Title: strings.Repeat("a", maxPersistedFieldBytes), Kind: KindMovie}
	}
	rebuildWith(t, w, testReads, time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC), []seadex.Entry{{AniListID: 1, Torrents: []seadex.Torrent{deferralTorrent()}}}, film, QuickPass)
	if snap := readSnapshotFile(t, path); len(snap.NyaaFeed) != 0 {
		t.Errorf("feed = %v, want the oversized film left out", feedKeys(snap.NyaaFeed))
	}
	if got, ok := rec.AttrValue("indexer feed snapshot written", "skipped_unresolvable"); !ok || got != "1" {
		t.Errorf("skipped_unresolvable = %q (found=%v), want 1", got, ok)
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
