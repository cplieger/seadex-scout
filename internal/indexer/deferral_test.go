package indexer

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"maps"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/cplieger/go/slogx/capture"
	"github.com/cplieger/seadex-scout/internal/payload"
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
// bound, and none is keyed under a cancelled context. A title or a show
// title refused for what it is stays refused under a cancelled context.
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
	t.Run("the reserve", func(t *testing.T) {
		// The admission reserve is titleReadWorstCase: a call is made while at
		// least that much of the allowance is left, and its time, an
		// interrupted call's included, is charged.
		c := newTitleCheck(t.Context(), readBudget{reads: 10, within: titleReadWorstCase + time.Millisecond})
		if !c.spend(true) {
			t.Fatal("a call with the reserve and more left was refused")
		}
		c.took(time.Now().Add(-time.Millisecond), true)
		if c.spent < time.Millisecond || c.interrupted != 1 {
			t.Errorf("(spent, interrupted) = (%v, %d), want at least 1ms charged and one interruption", c.spent, c.interrupted)
		}
		if c.spend(false) || c.skipped != 1 {
			t.Errorf("a call with less than the reserve left was made (skipped %d)", c.skipped)
		}
		at := newTitleCheck(t.Context(), readBudget{reads: 10, within: titleReadWorstCase})
		if !at.spend(false) {
			t.Error("a call with exactly the reserve left was refused")
		}
	})
	t.Run("the time a call took", func(t *testing.T) {
		// One nanosecond past the reserve admits one call, and any real call
		// takes longer, whether the reader finished it or cut it: a title read
		// and a show title's keys each spend it.
		budget := readBudget{reads: 10, within: titleReadWorstCase + time.Nanosecond}
		c := newTitleCheck(t.Context(), budget)
		c.read(title)
		if r := c.read(title); r.outcome != titleDeferred {
			t.Errorf("read after the first spent the allowance = %v, want titleDeferred", r.outcome)
		}
		k := newTitleCheck(t.Context(), budget)
		k.showKeys("Show")
		if r := k.read(title); r.outcome != titleDeferred {
			t.Errorf("read after the show keys spent the allowance = %v, want titleDeferred", r.outcome)
		}
		if c.skipped != 1 || k.skipped != 1 || c.reads != 1 || k.reads != 0 {
			t.Errorf("(skipped, reads) = (%d, %d) and (%d, %d), want (1, 1) and (1, 0)", c.skipped, c.reads, k.skipped, k.reads)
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
		if _, o := c.showKeys("Show \u0130"); o != titleRefused {
			t.Errorf("the keys of a show title with a refused rune under a cancelled context = %v, want titleRefused", o)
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

// routedTvdbID is a fixture entry's Sonarr route, the TVDB series its
// mapping record names: an entry with none gets no app-made placement.
const routedTvdbID = 4242

// routedInfo gives every entry routedTvdbID and nothing else, and routedFeed
// is a pass's facts made of it.
func routedInfo(int) EntryInfo { return EntryInfo{TvdbID: routedTvdbID} }

var routedFeed = FeedInfo{Entry: routedInfo}

func deferralInfo(int) EntryInfo {
	return EntryInfo{TvdbID: routedTvdbID, Title: "Show", Kind: KindSeries, Season: 1, SeasonKnown: true}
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
	return EntryInfo{Title: "Some OVA", TvdbID: 79525, TwinEpisodes: []int{4}, TwinEntryEpisodes: 1, SeriesTitle: "Code Geass", SeasonKnown: true}
}

// twinFilmInfo is twinInfo for a film: its own RSS title takes no check.
func twinFilmInfo(id int) EntryInfo {
	info := twinInfo(id)
	info.Kind = KindMovie
	return info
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
// approved but whose twin check did not finish is not published: it is
// published whole, original and twin, on a later pass. A film's own title
// takes no check, so under no reads only the twin's check is left
// unfinished: the identity's season-0 decision makes it once a pass, the
// ownership first under its own budget, and the render reads that outcome.
func TestDeferredTwinDefersANewRelease(t *testing.T) {
	path := filepath.Join(t.TempDir(), "feed.json")
	seedEmptyFeed(t, path)
	w := newTestWriter(path, "", false)
	entries := []seadex.Entry{{AniListID: 21519, Torrents: []seadex.Torrent{twinTorrent()}}}
	start := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)

	rebuildWith(t, w, noReads, start, entries, twinFilmInfo, QuickPass)
	if snap := readSnapshotFile(t, path); len(snap.NyaaFeed) != 0 || snap.Published["nyaa:2133634"] {
		t.Fatalf("deferred twin: feed %v, published %v, want nothing", feedKeys(snap.NyaaFeed), snap.Published)
	}
	rebuildWith(t, w, testReads, start.Add(time.Hour), entries, twinFilmInfo, QuickPass)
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
// is approved but whose twin check did not finish is withheld for the pass,
// so no arr is offered the release without its twin. Pass N serves Sonarr
// the twin. Under no reads the running writer still serves it, from the
// check its memo kept; a restarted writer's memo holds none, so its pass
// N+1 serves nothing (a film's own title takes no check, so only the twin's
// is left unfinished), and its pass N+2, whose reads finish, the same twin
// under the same item.
func TestDeferredTwinWithholdsTheCarriedItem(t *testing.T) {
	path := filepath.Join(t.TempDir(), "feed.json")
	seedEmptyFeed(t, path)
	w := newTestWriter(path, "", false)
	entries := []seadex.Entry{{AniListID: 21519, Torrents: []seadex.Torrent{twinTorrent()}}}
	start := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)

	rebuildWith(t, w, testReads, start, entries, twinFilmInfo, QuickPass)
	stored := journalItemForKey(t, readSnapshotFile(t, path).NyaaFeed, "nyaa:2133634")
	first := titlesOf(served(t, path, requesterTV))
	if stored.TitlePolicy != titlePolicyVersion || stored.SonarrTitle == "" || len(first) != 1 || first[0] != stored.SonarrTitle {
		t.Fatalf("pass N: item %+v serves Sonarr %v, want its twin alone", stored, first)
	}

	rebuildWith(t, w, noReads, start.Add(time.Hour), entries, twinFilmInfo, QuickPass)
	if got := titlesOf(served(t, path, requesterTV)); len(got) != 1 || got[0] != stored.SonarrTitle {
		t.Errorf("the running writer under no reads serves Sonarr %v, want its kept twin %q", got, stored.SonarrTitle)
	}

	w = newTestWriter(path, "", false)
	rebuildWith(t, w, noReads, start.Add(time.Hour), entries, twinFilmInfo, QuickPass)
	if got := journalItemForKey(t, readSnapshotFile(t, path).NyaaFeed, "nyaa:2133634"); got.TitlePolicy != 0 || got.GUID != stored.GUID {
		t.Errorf("pass N+1 item = (policy %d, %q), want it withheld under %q", got.TitlePolicy, got.GUID, stored.GUID)
	}
	if items := served(t, path, requesterTV); len(items) != 0 {
		t.Errorf("pass N+1 serves Sonarr %v, want nothing", titlesOf(items))
	}

	rebuildWith(t, w, testReads, start.Add(2*time.Hour), entries, twinFilmInfo, QuickPass)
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

// TestUndecidedOwnerTwinOffersSonarrNothing: a rebuild whose ownership could
// not finish a special's twin check leaves its twin undecided, so a Sonarr
// search is offered neither the twin nor the original, whose own episode
// number is not the series' (S00E01 against the twin's S00E04), and the
// catalogue holds no twin for it. Radarr gets the original, and no twin; a
// request naming neither arr gets neither, since the original's S00E01 is a
// season-0 placement no decision authorizes (searchResultTitle). The next
// rebuild whose reads finish serves Sonarr the twin alone.
func TestUndecidedOwnerTwinOffersSonarrNothing(t *testing.T) {
	path := filepath.Join(t.TempDir(), "feed.json")
	seedEmptyFeed(t, path)
	w := newTestWriter(path, "", false)
	entries := []seadex.Entry{{AniListID: 21519, Torrents: []seadex.Torrent{twinTorrent()}}}
	const tracker = "[G] Code Geass - S00E01 (1080p)"
	srv := httptest.NewServer(http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
		rw.Header().Set("Content-Type", "application/rss+xml")
		body := torznabBody(torznabItem(tracker, "https://nyaa.si/view/2133634"))
		_, _ = io.WriteString(rw, strings.ReplaceAll(body, "http://prowlarr:9696", "http://"+r.Host))
	}))
	t.Cleanup(srv.Close)
	start := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)

	rebuildWith(t, w, noReads, start, entries, twinInfo, QuickPass)
	owner := readSnapshotFile(t, path).Owners[ownerKey(21519)]
	if len(owner) != 1 || !owner[0].TwinUndecided || owner[0].SonarrTitle == "" || owner[0].TwinFirst != 0 {
		t.Fatalf("deferred pass: owner records %+v, want one undecided twin with its candidate and no catalogue fields", owner)
	}
	ix := warmedIndexer(&Config{APIKey: "k", SnapshotPath: path, ProwlarrAPIKey: "pk", NyaaTorznabURL: srv.URL}, nil, srv.Client())
	const sonarr = "/nyaa?t=tvsearch&q=Code+Geass&season=0&ep=1&cat=5070&apikey=k"
	for target, want := range map[string][]string{
		sonarr: nil,
		"/nyaa?t=search&q=Code+Geass+00&cat=5070&apikey=k": nil,
		"/nyaa?t=search&q=Code+Geass&cat=2000&apikey=k":    {tracker},
		"/nyaa?t=search&q=Code+Geass&apikey=k":             nil,
	} {
		if got, body := serveTitles(t, ix, target); !slices.Equal(got, want) {
			t.Errorf("deferred pass: serve(%s) = %q, want %q:\n%s", target, got, want, body)
		}
	}

	rebuildWith(t, w, testReads, start.Add(time.Hour), entries, twinInfo, QuickPass)
	tick(ix)
	decided := readSnapshotFile(t, path).Owners[ownerKey(21519)]
	if len(decided) != 1 || decided[0].TwinUndecided || decided[0].SonarrTitle != owner[0].SonarrTitle {
		t.Fatalf("retry: owner records %+v, want the candidate %q approved", decided, owner[0].SonarrTitle)
	}
	if got, body := serveTitles(t, ix, sonarr); !slices.Equal(got, []string{owner[0].SonarrTitle}) {
		t.Errorf("retry: serve(Sonarr) = %q, want the twin %q alone:\n%s", got, owner[0].SonarrTitle, body)
	}
}

// TestDecodeOwnerOversizedTwinTitleIsUndecided: no pass writes a twin title
// too long to serve, so one at rest is no decision: it loads as an undecided
// twin, never as "no twin", and Sonarr is offered neither item.
func TestDecodeOwnerOversizedTwinTitleIsUndecided(t *testing.T) {
	doc := `{"version":2,"owners":{"1":[{"key":"nyaa:500","sonarr_title":"` + strings.Repeat("s", maxPersistedFieldBytes+1) +
		`","non_film":true,"title_policy":` + strconv.Itoa(titlePolicyVersion) + `}]},"published":{},"nyaa_feed":[],"ab_feed":[]}`
	snap, _, reason, err := decodeSnapshot([]byte(doc))
	if err != nil || reason != "" {
		t.Fatalf("decodeSnapshot: %v %q", err, reason)
	}
	if r := snap.Owners["1"][0]; r.SonarrTitle != "" || !r.TwinUndecided {
		t.Errorf("decoded owner = %+v, want no twin title and an undecided twin", r)
	}
	const page = "https://nyaa.si/view/500"
	set := projectCuration(snap.Owners)
	if v := set.lookup(upstreamNyaa, "", page, page); !v.matched || v.sonarrOriginal || v.sonarrTitle != "" {
		t.Errorf("lookup = %+v, want a match offering Sonarr neither item", v)
	}
}

// TestATwinIsWrittenOnlyWhereItsGUIDFits: a render takes an occurrence only
// where its approved twin's GUID (twinGUID, longer than its own) fits the cap
// too, else the next one; a new release none fits is unresolvable, a carried
// one is withheld. Where only the twin's GUID would exceed the cap, a refused
// vote serves the original and an unfinished one defers it; a twinless row
// whose GUID fills the cap survives the decode (pruneJournalFeed).
func TestATwinIsWrittenOnlyWhereItsGUIDFits(t *testing.T) {
	const page, key, twin = "https://nyaa.si/view/2133634?", "nyaa:2133634", "Code Geass S00E04 1080p [G]"
	room := maxPersistedFieldBytes - len("#"+twinFragment)
	sized := func(n int) string { return page + strings.Repeat("a", n-len(page)) }
	listing := func(alID, n int) seadex.Entry {
		tr := twinTorrent()
		tr.URL = sized(n)
		return seadex.Entry{AniListID: alID, Torrents: []seadex.Torrent{tr}}
	}
	start := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	for name, tc := range map[string]struct {
		entries []seadex.Entry
		guid    string
	}{
		"the one occurrence fits":     {[]seadex.Entry{listing(1, room)}, sized(room)},
		"the one occurrence does not": {[]seadex.Entry{listing(1, room+1)}, ""},
		"the next occurrence fits":    {[]seadex.Entry{listing(1, room+1), listing(2, room-1)}, sized(room - 1)},
	} {
		t.Run(name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "feed.json")
			seedEmptyFeed(t, path)
			log, rec := capture.New()
			rebuildWith(t, newLoggedTestWriter(path, log), testReads, start, tc.entries, twinInfo, QuickPass)
			feed := readSnapshotFile(t, path).NyaaFeed
			unresolvable := rec.AttrValuesExact("indexer feed snapshot written", "skipped_unresolvable")
			deferred := rec.AttrValuesExact("indexer feed snapshot written", "releases_deferred")
			if tc.guid == "" {
				if len(feed) != 0 || !slices.Equal(unresolvable, []string{"1"}) || !slices.Equal(deferred, []string{"0"}) {
					t.Fatalf("feed %d items, (unresolvable, deferred) = (%v, %v), want none published, counted unresolvable", len(feed), unresolvable, deferred)
				}
				if _, marked := readSnapshotFile(t, path).Published[key]; marked {
					t.Error("the rejected release is in the publication log, want it unseen so a later pass publishes it")
				}
				return
			}
			it := journalItemForKey(t, feed, key)
			if it.GUID != tc.guid || it.SonarrGUID != tc.guid+"#sonarr" || it.SonarrTitle != twin || it.TitlePolicy != titlePolicyVersion {
				t.Fatalf("journaled (GUID, twin GUID, twin title, policy) = (%q, %q, %q, %d), want (%q, %q, %q, %d)",
					it.GUID, it.SonarrGUID, it.SonarrTitle, it.TitlePolicy, tc.guid, tc.guid+"#sonarr", twin, titlePolicyVersion)
			}
			got := served(t, path, requesterTV)
			if len(got) != 1 || got[0].Title != twin || got[0].GUID != tc.guid+"#sonarr" {
				t.Errorf("reloaded feed serves Sonarr %+v, want the twin %q under GUID %q", got, twin, tc.guid+"#sonarr")
			}
		})
	}
	t.Run("a carried item keeps its GUID", func(t *testing.T) {
		entries := []seadex.Entry{listing(1, room-1)}
		seen := start.Add(-time.Hour)
		for stored, fits := range map[string]bool{sized(room): true, sized(room + 1): false} {
			pass := &journalPass{
				w: newTestWriter(filepath.Join(t.TempDir(), "feed.json"), "", false), check: testCheck(t),
				ev: newEvidence(entries, tagfilter.New(nil)), publish: map[string]bool{}, infoFor: twinInfo,
				nonAired: func(int) bool { return false }, js: &journalStats{}, now: start,
			}
			askTwins(pass.check, pass.ev, twinInfo)
			old := journalItem{Key: key, GUID: stored, Title: "Stored title", FirstSeen: seen, TitlePolicy: titlePolicyVersion}
			it, kept := pass.refreshCarriedItem(&old)
			served := it.TitlePolicy == titlePolicyVersion && it.SonarrGUID == stored+"#sonarr" && it.SonarrTitle == twin
			withheld := it.TitlePolicy == 0 && it.Title == old.Title && it.SonarrGUID == "" && pass.js.storedUnrenderable == 1
			if !kept || it.GUID != stored || !it.FirstSeen.Equal(seen) || (fits && !served) || (!fits && !withheld) {
				t.Errorf("a %d-byte stored GUID: (kept, GUID, first seen, title, policy, twin title, twin GUID, unrenderable) = (%v, %q, %v, %q, %d, %q, %q, %d), want GUID %q and first seen %v kept, served with twin %q under %q when it fits (%v), else withheld on title %q",
					len(stored), kept, it.GUID, it.FirstSeen, it.Title, it.TitlePolicy, it.SonarrTitle, it.SonarrGUID, pass.js.storedUnrenderable, stored, seen, twin, stored+"#sonarr", fits, old.Title)
			}
			if kept, dropped := pruneJournalFeed([]journalItem{it}); len(kept) != 1 || dropped != 0 {
				t.Errorf("the row a pass wrote for a %d-byte stored GUID fails the decode", len(stored))
			}
		}
	})
	// A twin GUID over the cap rules out only a twin the vote names: when the
	// vote refuses, the original serves under its own GUID; when it did not
	// finish, the release stays deferred.
	t.Run("the vote refuses", func(t *testing.T) {
		info := func(alID int) EntryInfo {
			in := twinInfo(alID)
			if alID == 2 {
				in.TwinEpisodes = nil
			}
			return in
		}
		path := filepath.Join(t.TempDir(), "feed.json")
		seedEmptyFeed(t, path)
		rebuildWith(t, newTestWriter(path, "", false), testReads, start, []seadex.Entry{listing(1, room+1), listing(2, room+1)}, info, QuickPass)
		it := journalItemForKey(t, readSnapshotFile(t, path).NyaaFeed, key)
		if it.GUID != sized(room+1) {
			t.Errorf("journaled GUID %q, want the original's %q", it.GUID, sized(room+1))
		}
		if it.SonarrTitle != "" || it.SonarrGUID != "" || it.TitlePolicy != titlePolicyVersion {
			t.Errorf("journaled (twin title, twin GUID, policy) = (%q, %q, %d), want the original alone, policy %d",
				it.SonarrTitle, it.SonarrGUID, it.TitlePolicy, titlePolicyVersion)
		}
	})
	t.Run("the vote did not finish", func(t *testing.T) {
		// A film's own title takes no check, so with no time only the twin's
		// check skips a call, once: the identity's season-0 decision makes it
		// once a pass, and the render reads its outcome. Without a twin the
		// film is published.
		for twinned, want := range map[bool]struct{ deferred, skipped, items int }{false: {0, 0, 1}, true: {1, 1, 0}} {
			info := func(alID int) EntryInfo {
				in := twinInfo(alID)
				in.Kind = KindMovie
				if !twinned {
					in.TwinEpisodes = nil
				}
				return in
			}
			path := filepath.Join(t.TempDir(), "feed.json")
			seedEmptyFeed(t, path)
			log, rec := capture.New()
			rebuildWith(t, newLoggedTestWriter(path, log), readBudget{reads: 1 << 30, within: 0}, start, []seadex.Entry{listing(1, room+1)}, info, QuickPass)
			var got []string
			for _, attr := range []capture.AttrName{"releases_deferred", "skipped_unresolvable", "title_reads_skipped", "title_reads_interrupted"} {
				got = append(got, strings.Join(rec.AttrValuesExact("indexer feed snapshot written", attr), ","))
			}
			if wantGot := []string{strconv.Itoa(want.deferred), "0", strconv.Itoa(want.skipped), "0"}; !slices.Equal(got, wantGot) {
				t.Errorf("twin %v: (deferred, unresolvable, skipped, cut) = %v, want %v", twinned, got, wantGot)
			}
			snap := readSnapshotFile(t, path)
			if mark, present := snap.Published[key]; len(snap.NyaaFeed) != want.items || present != (want.items == 1) || mark != present {
				t.Errorf("twin %v: snapshot holds %d items, publication mark (%v, present %v), want %d items and a true mark exactly with one",
					twinned, len(snap.NyaaFeed), mark, present, want.items)
			}
			if want.items == 1 {
				if it := journalItemForKey(t, snap.NyaaFeed, key); it.GUID != sized(room+1) || it.SonarrTitle != "" || it.SonarrGUID != "" {
					t.Errorf("published row (GUID %q, twin %q, twin GUID %q), want the original alone under GUID %q", it.GUID, it.SonarrTitle, it.SonarrGUID, sized(room+1))
				}
			}
		}
	})
	full := journalItem{Key: key, GUID: page + strings.Repeat("a", maxPersistedFieldBytes-len(page)), FirstSeen: start}
	if kept, dropped := pruneJournalFeed([]journalItem{full}); len(kept) != 1 || dropped != 0 {
		t.Errorf("the decode kept %d and dropped %d of one row whose GUID fills the cap and has no twin, want it kept", len(kept), dropped)
	}
}

// TestARenderAdmitsAnOccurrenceOnlyOnceItsFieldsFit: a render reports one
// outcome by one precedence rule. A release whose one occurrence has a page
// URL over the cap spends no read and is unresolvable, not deferred, even
// with no reads to spend; an occurrence whose title is approved but over the
// cap makes the release unresolvable even beside a sibling whose title is
// refused, on the new path and the carry path.
func TestARenderAdmitsAnOccurrenceOnlyOnceItsFieldsFit(t *testing.T) {
	const key = "nyaa:9"
	page := "https://nyaa.si/view/9"
	refused := seadex.Entry{AniListID: 1, Torrents: []seadex.Torrent{{
		Tracker: "Nyaa", URL: page, Files: []seadex.File{{Length: 1 << 30, Name: "Show - S01E01v2.mkv"}},
	}}}
	film := seadex.Entry{AniListID: 2, Torrents: []seadex.Torrent{{
		Tracker: "Nyaa", URL: page, ReleaseGroup: "G", Files: []seadex.File{{Length: 1 << 30, Name: "Film (1080p) [G].mkv"}},
	}}}
	info := func(alID int) EntryInfo {
		if alID == film.AniListID {
			return EntryInfo{Title: strings.Repeat("F", maxPersistedFieldBytes), Kind: KindMovie}
		}
		return deferralInfo(alID)
	}
	start := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	const written = "indexer feed snapshot written"
	passLine := func(rec *capture.Recorder) []string {
		var out []string
		for _, attr := range []capture.AttrName{"skipped_unresolvable", "releases_held", "releases_deferred"} {
			out = append(out, strings.Join(rec.AttrValuesExact(written, attr), ","))
		}
		return out
	}
	t.Run("an over-cap page URL spends no read", func(t *testing.T) {
		tor := deferralTorrent()
		tor.URL = "https://nyaa.si/view/11?" + strings.Repeat("a", maxPersistedFieldBytes)
		entries := []seadex.Entry{{AniListID: 1, Torrents: []seadex.Torrent{tor}}}
		c := newTitleCheck(t.Context(), testReads)
		w := newTestWriter(filepath.Join(t.TempDir(), "feed.json"), "", false)
		refs := []curatedRef{{entry: &entries[0], torrent: &entries[0].Torrents[0]}}
		if rendered := w.renderJournalItem(c, "nyaa:11", refsEvidence("nyaa:11", refs), deferralInfo, nil); rendered.outcome != renderUnresolvable || c.reads+c.skipped != 0 {
			t.Errorf("render outcome %v after %d reads and %d skipped, want unresolvable after none", rendered.outcome, c.reads, c.skipped)
		}
		path := filepath.Join(t.TempDir(), "feed.json")
		seedEmptyFeed(t, path)
		log, rec := capture.New()
		rebuildWith(t, newLoggedTestWriter(path, log), noReads, start, entries, deferralInfo, QuickPass)
		if got, want := passLine(rec), []string{"1", "0", "0"}; !slices.Equal(got, want) {
			t.Errorf("with no reads, (unresolvable, held, deferred) = %v, want %v", got, want)
		}
	})
	t.Run("a new release", func(t *testing.T) {
		path := filepath.Join(t.TempDir(), "feed.json")
		seedEmptyFeed(t, path)
		log, rec := capture.New()
		rebuildWith(t, newLoggedTestWriter(path, log), testReads, start, []seadex.Entry{refused, film}, info, QuickPass)
		if got, want := passLine(rec), []string{"1", "0", "0"}; !slices.Equal(got, want) {
			t.Errorf("(unresolvable, held, deferred) = %v, want %v", got, want)
		}
		if snap := readSnapshotFile(t, path); len(snap.NyaaFeed) != 0 || snap.Published[key] {
			t.Errorf("feed %d items, published %v, want none and the release unseen", len(snap.NyaaFeed), snap.Published)
		}
	})
	t.Run("a carried release", func(t *testing.T) {
		log, rec := capture.New()
		entries := []seadex.Entry{refused, film}
		pass := &journalPass{
			w: newLoggedTestWriter(filepath.Join(t.TempDir(), "feed.json"), log), check: testCheck(t),
			ev: newEvidence(entries, tagfilter.New(nil)), publish: map[string]bool{}, infoFor: info,
			nonAired: func(int) bool { return false }, js: &journalStats{}, now: start,
		}
		old := journalItem{Key: key, GUID: page, Title: "Stored title", FirstSeen: start.Add(-time.Hour), TitlePolicy: titlePolicyVersion}
		it, kept := pass.refreshCarriedItem(&old)
		causes := rec.AttrValuesExact("indexer journal item withheld: still curated but no longer renderable", "cause")
		if !kept || it.TitlePolicy != 0 || it.Title != old.Title || pass.js.storedUnrenderable != 1 || !slices.Equal(causes, []string{"render-unresolvable"}) {
			t.Errorf("(kept, policy, title, unrenderable, causes) = (%v, %d, %q, %d, %v), want withheld on its stored render, counted unrenderable",
				kept, it.TitlePolicy, it.Title, pass.js.storedUnrenderable, causes)
		}
	})
}

// TestNoReadIsSpentOnWhatCannotBeServed: the render checks a film's
// synthesized title against the cap before the twin vote reads, so an
// over-cap film spends no twin read and the next release gets the one read
// the pass allows; ownershipOf drops a record with no tracker key and no
// hash before its twin and swap checks read.
func TestNoReadIsSpentOnWhatCannotBeServed(t *testing.T) {
	film := func(int) EntryInfo {
		info := twinInfo(0)
		info.Title, info.Kind = strings.Repeat("F", maxPersistedFieldBytes), KindMovie
		return info
	}
	t.Run("an over-cap film title", func(t *testing.T) {
		tor := twinTorrent()
		entries := []seadex.Entry{{AniListID: 1, Torrents: []seadex.Torrent{tor}}}
		refs := []curatedRef{{entry: &entries[0], torrent: &entries[0].Torrents[0]}}
		c := testCheck(t)
		w := newTestWriter(filepath.Join(t.TempDir(), "feed.json"), "", false)
		if rendered := w.renderJournalItem(c, "nyaa:2133634", refsEvidence("nyaa:2133634", refs), film, nil); rendered.outcome != renderUnresolvable || c.reads != 0 {
			t.Errorf("render outcome %v after %d reads, want unresolvable after none", rendered.outcome, c.reads)
		}
		series := deferralTorrent()
		entries = append(entries, seadex.Entry{AniListID: 2, Torrents: []seadex.Torrent{series}})
		info := func(alID int) EntryInfo {
			if alID == 1 {
				return film(alID)
			}
			return deferralInfo(alID)
		}
		path := filepath.Join(t.TempDir(), "feed.json")
		seedEmptyFeed(t, path)
		log, rec := capture.New()
		rebuildWith(t, newLoggedTestWriter(path, log), oneRead, time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC), entries, info, QuickPass)
		const written = "indexer feed snapshot written"
		var got []string
		for _, attr := range []capture.AttrName{"journal_new", "skipped_unresolvable", "releases_deferred"} {
			got = append(got, strings.Join(rec.AttrValuesExact(written, attr), ","))
		}
		if want := []string{"1", "1", "0"}; !slices.Equal(got, want) {
			t.Errorf("under one read, (new, unresolvable, deferred) = %v, want %v: the series gets the read", got, want)
		}
	})
	t.Run("an owner with no identity", func(t *testing.T) {
		// An entry whose twin and swap checks both read.
		info := func(int) EntryInfo {
			in := deferralInfo(0)
			in.TwinEpisodes, in.TwinEntryEpisodes, in.SeriesTitle, in.Season, in.SeasonKnown = []int{4}, 1, "Code Geass", 0, true
			return in
		}
		tor := deferralTorrent()
		owners := ownershipOf(testCheck(t), []seadex.Entry{{AniListID: 1, Torrents: []seadex.Torrent{tor}}}, info)
		if rs := owners[ownerKey(1)]; len(rs) != 1 || rs[0].SonarrTitle == "" || rs[0].Title == "" {
			t.Fatalf("owners %+v, want one record with a twin and a swap title", owners)
		}
		tor.URL = "https://nyaa.si/user/someone"
		c := testCheck(t)
		owners = ownershipOf(c, []seadex.Entry{{AniListID: 1, Torrents: []seadex.Torrent{tor}}}, info)
		if len(owners) != 0 || c.reads+c.skipped != 0 {
			t.Errorf("owners %+v after %d reads asked, want none after none", owners, c.reads+c.skipped)
		}
	})
}

// TestOwnershipSkipsChecksTheVetoesDecide: ownershipOf makes no twin or swap
// check whose result no lookup can use, because its release identity's vote
// already vetoes it before any read; the record keeps no title and no
// undecided twin, and the read it saves goes to the next owner. A key and a
// hash one listing carries are one identity, so a holder of either vetoes
// for a result that carries the other alone.
func TestOwnershipSkipsChecksTheVetoesDecide(t *testing.T) {
	const twin, swap = "Code Geass S00E04 1080p [G]", "Show S01E01 1080p [G]"
	at := func(tor seadex.Torrent, page, hash string) seadex.Torrent {
		tor.URL, tor.InfoHash = page, hash
		return tor
	}
	record := func(t *testing.T, owners map[string][]ownedRelease, alID int) ownedRelease {
		t.Helper()
		rs := owners[ownerKey(alID)]
		if len(rs) != 1 {
			t.Fatalf("entry %d owns %+v, want one record", alID, rs)
		}
		return rs[0]
	}
	t.Run("a twin every signal vetoes", func(t *testing.T) {
		shared, other := at(twinTorrent(), "https://nyaa.si/view/2133634", ""), at(twinTorrent(), "https://nyaa.si/view/2133635", "")
		entries := []seadex.Entry{{AniListID: 1, Torrents: []seadex.Torrent{shared}}, {AniListID: 2, Torrents: []seadex.Torrent{shared}}, {AniListID: 3, Torrents: []seadex.Torrent{other}}}
		info := func(alID int) EntryInfo {
			in := twinInfo(alID)
			if alID == 2 {
				in.TwinEpisodes = nil
			}
			return in
		}
		c := newTitleCheck(t.Context(), oneRead)
		owners := ownershipOf(c, entries, info)
		if r := record(t, owners, 1); r.SonarrTitle != "" || r.TwinUndecided || r.TwinFirst != 0 || r.URL != "" {
			t.Errorf("the vetoed owner's record %+v, want no twin, decided, no catalogue fields", r)
		}
		// The next owner's twin takes the one read; its swap check finds
		// the budget spent.
		if r := record(t, owners, 3); r.SonarrTitle != twin || r.TwinUndecided || c.reads != 1 || c.skipped != 1 {
			t.Errorf("the next owner's twin (%q, undecided %v) after %d reads, %d skipped, want (%q, false) after one read and its swap's check skipped",
				r.SonarrTitle, r.TwinUndecided, c.reads, c.skipped, twin)
		}
		set := projectCuration(owners)
		if v := set.lookup(upstreamNyaa, "", shared.URL, ""); !v.matched || v.sonarrTitle != "" || !v.sonarrOriginal {
			t.Errorf("the vetoed release's verdict (matched %v, twin %q, original %v), want matched, no twin, its original offered", v.matched, v.sonarrTitle, v.sonarrOriginal)
		}
	})
	t.Run("a swap every signal vetoes", func(t *testing.T) {
		shared, other := deferralTorrent(), at(deferralTorrent(), "https://nyaa.si/view/12", "")
		entries := []seadex.Entry{{AniListID: 1, Torrents: []seadex.Torrent{shared}}, {AniListID: 2, Torrents: []seadex.Torrent{shared}}, {AniListID: 3, Torrents: []seadex.Torrent{other}}}
		info := func(alID int) EntryInfo {
			in := deferralInfo(alID)
			if alID == 2 {
				in.Kind = KindMovie
			}
			return in
		}
		c := newTitleCheck(t.Context(), oneRead)
		owners := ownershipOf(c, entries, info)
		if r := record(t, owners, 1); r.Title != "" {
			t.Errorf("the vetoed owner's swap title %q, want none", r.Title)
		}
		if r := record(t, owners, 3); r.Title != swap || c.reads != 1 || c.skipped != 0 {
			t.Errorf("the next owner's swap title %q after %d reads, %d skipped, want %q after one read, none skipped", r.Title, c.reads, c.skipped, swap)
		}
	})
	t.Run("one release's signals", func(t *testing.T) {
		// keyed and hashMate are one release by their hash, and hashMate's
		// entry maps no run, so no check of either record is made, and a
		// key-only result is vetoed as a hash-only one is.
		hash := strings.Repeat("c", 40)
		keyed, hashMate := at(twinTorrent(), "https://nyaa.si/view/2133634", hash), at(twinTorrent(), "https://nyaa.si/view/2133699", hash)
		entries := []seadex.Entry{{AniListID: 1, Torrents: []seadex.Torrent{keyed}}, {AniListID: 2, Torrents: []seadex.Torrent{hashMate}}}
		info := func(alID int) EntryInfo {
			in := twinInfo(alID)
			if alID == 2 {
				in.TwinEpisodes = nil
			}
			return in
		}
		c := testCheck(t)
		owners := ownershipOf(c, entries, info)
		if r := record(t, owners, 1); r.SonarrTitle != "" || r.TwinUndecided || c.reads+c.skipped != 0 {
			t.Errorf("the keyed owner: twin (%q, undecided %v) after %d reads asked, want no twin, decided, after none", r.SonarrTitle, r.TwinUndecided, c.reads+c.skipped)
		}
		set := projectCuration(owners)
		for name, v := range map[string]curationVerdict{
			"a key-only result": set.lookup(upstreamNyaa, "", keyed.URL, ""), "a hash-only result": set.lookup(upstreamNyaa, hash, "", ""),
		} {
			if !v.matched || v.sonarrTitle != "" {
				t.Errorf("%s (matched %v, twin %q), want matched, no twin: the release's other holder vetoes", name, v.matched, v.sonarrTitle)
			}
		}
	})
}

// TestTheReadersUpFrontRefusalsCostNoCall: text over episode.MaxNameLen bytes
// is refused with no reader call on every checked path (the titles
// seadex-scout writes, a tracker title search keeps, a harvested title), as
// is text that is not UTF-8 (a direct read, a tracker title) or that holds a
// rune the reader refuses (a direct read, a show title). At the limit the
// reader's own guard draws the same line, and the limit rows admit a title
// of exactly that length to its next call, shown under a done context or
// with no time, so no clock decides a row.
func TestTheReadersUpFrontRefusalsCostNoCall(t *testing.T) {
	noTime := readBudget{reads: 1 << 30, within: 0}
	long := strings.Repeat("x", episode.MaxNameLen)
	refusedFree := func(t *testing.T, what string, o titleOutcome, c *titleCheck) {
		t.Helper()
		if o != titleRefused || c.reads+c.skipped != 0 || c.spent != 0 {
			t.Errorf("%s: %v after %d reads asked, %v spent, want titleRefused after none, nothing spent", what, o, c.reads+c.skipped, c.spent)
		}
	}
	tor := deferralTorrent()
	series := EntryInfo{TvdbID: routedTvdbID, Title: "Show " + long, Kind: KindSeries, Season: 1, SeasonKnown: true}
	t.Run("titles seadex-scout writes", func(t *testing.T) {
		c := newTitleCheck(t.Context(), noTime)
		_, o := c.rssTitle(&tor, &series, true)
		refusedFree(t, "the headed and bare titles", o, c)
		derived := seadex.Torrent{Files: []seadex.File{{Name: "[Grp] " + long + " - S01E05 [1080p].mkv", Length: 1 << 30}}}
		c = newTitleCheck(t.Context(), noTime)
		_, o = c.rssTitle(&derived, &EntryInfo{}, true)
		refusedFree(t, "a derived title", o, c)
		special, twin := twinTorrent(), twinInfo(0)
		twin.SeriesTitle = "Code Geass " + long
		c = newTitleCheck(t.Context(), noTime)
		cand, _ := twinCandidate(&special, &twin)
		refusedFree(t, "a twin", cand.verdict(c), c)
		c = newTitleCheck(t.Context(), noTime)
		if got := swapTitle(c, &tor, &series); got != "" || c.reads+c.skipped != 0 {
			t.Errorf("swapTitle = %d bytes after %d reads asked, want none after none", len(got), c.reads+c.skipped)
		}
		// A refused rune costs no call either, the show title's keys included.
		c = newTitleCheck(t.Context(), testReads)
		_, o = c.rssTitle(&tor, &EntryInfo{TvdbID: routedTvdbID, Title: "Show \u0130", Kind: KindSeries, Season: 1, SeasonKnown: true}, true)
		refusedFree(t, "a show title with a refused rune", o, c)
	})
	t.Run("a tracker title", func(t *testing.T) {
		for name, tracker := range map[string]string{"too long": "Show " + long, "not UTF-8": "Show \xff"} {
			c := newTitleCheck(t.Context(), noTime)
			if got, ok := c.searchResultTitle(tracker, &searchResult{agreed: "Show S01E01 1080p [G]"}, requesterTV); ok || c.reads+c.skipped != 0 {
				t.Errorf("%s: searchResultTitle = (%.40q, %v) after %d reads asked, want the original left out after none", name, got, ok, c.reads+c.skipped)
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
	t.Run("a twin at the limit", func(t *testing.T) {
		const key, series, token = "nyaa:2133634", "Code Geass", " S00E04 1080p [G]"
		special := twinTorrent()
		entries := []seadex.Entry{{AniListID: 1, Torrents: []seadex.Torrent{special}}}
		holders := []curatedRef{{entry: &entries[0], torrent: &entries[0].Torrents[0]}}
		start := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
		for n, fits := range map[int]bool{episode.MaxNameLen: true, episode.MaxNameLen + 1: false} {
			info := twinInfo(0)
			info.SeriesTitle = series + strings.Repeat("x", n-len(series+token))
			twin := info.SeriesTitle + token
			want, skipped := titleRefused, 0
			if fits {
				want, skipped = titleDeferred, 1
			}
			c := newTitleCheck(t.Context(), noTime)
			if _, o := decideSeasonZero(holders, false, func(int) EntryInfo { return info }).twinOf(c, nil); o != want || c.reads != 0 || c.skipped != skipped {
				t.Errorf("a %d-byte twin with no time: %v after %d reads, %d skipped, want %v after %d skipped", n, o, c.reads, c.skipped, want, skipped)
			}
			if cand, ok := twinCandidate(&special, &info); !ok || cand.title != twin || cand.ready != fits {
				t.Errorf("a %d-byte twin candidate: (%q, ready %v, ok %v), want %q, ready %v", n, cand.title, cand.ready, ok, twin, fits)
			}
			// A film's own title takes no check, so with no time the
			// release is published with its original alone exactly when
			// the twin's check refuses.
			info.Kind = KindMovie
			path := filepath.Join(t.TempDir(), "feed.json")
			seedEmptyFeed(t, path)
			log, rec := capture.New()
			rebuildWith(t, newLoggedTestWriter(path, log), noTime, start, entries, func(int) EntryInfo { return info }, QuickPass)
			snap := readSnapshotFile(t, path)
			deferred := rec.AttrValuesExact("indexer feed snapshot written", "releases_deferred")
			if fits {
				if _, marked := snap.Published[key]; len(snap.NyaaFeed) != 0 || marked || !slices.Equal(deferred, []string{"1"}) {
					t.Errorf("a %d-byte twin: feed %d items, publication mark %v, deferred %v, want the release deferred and unseen", n, len(snap.NyaaFeed), marked, deferred)
				}
				continue
			}
			if !snap.Published[key] {
				t.Errorf("a %d-byte twin: publication log %v, want %q published", n, snap.Published, key)
			}
			if !slices.Equal(deferred, []string{"0"}) {
				t.Errorf("a %d-byte twin: deferred %v, want [0]", n, deferred)
			}
			if len(snap.NyaaFeed) != 1 {
				t.Fatalf("a %d-byte twin: feed %d items, want one row", n, len(snap.NyaaFeed))
			}
			if it := snap.NyaaFeed[0]; it.Key != key || it.GUID != special.URL || it.SonarrTitle != "" || it.SonarrGUID != "" {
				t.Errorf("a %d-byte twin: row (key %q, GUID %q, twin title %q, twin GUID %q), want the original alone under key %q, GUID %q",
					n, it.Key, it.GUID, it.SonarrTitle, it.SonarrGUID, key, special.URL)
			}
		}
		// Once the show's keys are read, a twin within the limit reaches its
		// own read: a short series and a padded group put it at the limit, and
		// a budget of no title reads skips that read.
		for n, fits := range map[int]bool{episode.MaxNameLen: true, episode.MaxNameLen + 1: false} {
			padded := twinTorrent()
			padded.ReleaseGroup = "G" + strings.Repeat("x", n-len(series+token))
			own := []seadex.Entry{{AniListID: 1, Torrents: []seadex.Torrent{padded}}}
			want, skipped := titleRefused, 0
			if fits {
				want, skipped = titleDeferred, 1
			}
			c := newTitleCheck(t.Context(), readBudget{reads: 0, within: time.Hour})
			info := twinInfo(0)
			if cand, ok := twinCandidate(&padded, &info); !ok || len(cand.title) != n || cand.ready != fits {
				t.Fatalf("a padded %d-byte twin candidate: (%q, ready %v, ok %v), want %d bytes, ready %v", n, cand.title, cand.ready, ok, n, fits)
			}
			d := decideSeasonZero([]curatedRef{{entry: &own[0], torrent: &own[0].Torrents[0]}}, false, twinInfo)
			if _, o := d.twinOf(c, nil); o != want || c.reads != 0 || c.skipped != skipped || c.interrupted != 0 {
				t.Errorf("a padded %d-byte twin with no title reads: %v after %d reads, %d skipped, %d cut, want %v after no reads, %d skipped, none cut",
					n, o, c.reads, c.skipped, c.interrupted, want, skipped)
			}
		}
	})
	t.Run("a film with no title of its own", func(t *testing.T) {
		tor := twinTorrent()
		film := EntryInfo{Kind: KindMovie}
		const want = "Lelouch of the Resurrection (1080p) [G]"
		path := filepath.Join(t.TempDir(), "feed.json")
		seedEmptyFeed(t, path)
		rebuildWith(t, newTestWriter(path, "", false), noTime, time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC),
			[]seadex.Entry{{AniListID: 1, Torrents: []seadex.Torrent{tor}}}, func(int) EntryInfo { return film }, QuickPass)
		if got := journalItemForKey(t, readSnapshotFile(t, path).NyaaFeed, "nyaa:2133634").Title; got != want {
			t.Errorf("served %q with no time, want the file-derived title %q", got, want)
		}
	})
	t.Run("a derived title at the limit", func(t *testing.T) {
		const head = "[Grp] Show"
		fill := func(n int, token string) string { return strings.Repeat("x", n-len(head+" - "+token+" [1080p]")) }
		file := func(n int, token string) seadex.File {
			return seadex.File{Name: head + fill(n, token) + " - " + token + " [1080p].mkv", Length: 1 << 30}
		}
		pack := func(n int) seadex.Torrent {
			return seadex.Torrent{Files: []seadex.File{file(n, "S01E01"), file(n, "S01E02")}}
		}
		episode5, season1 := wanted{kind: wantEpisodes, season: 1, first: 5, last: 5}, wanted{kind: wantSeason, season: 1}
		meta := EntryInfo{TvdbID: routedTvdbID, Season: 1, SeasonKnown: true}
		done, cancel := context.WithCancel(t.Context())
		cancel()
		// Each fixture is placed. With no time a wire-ready title whose base
		// is within the limit reaches its base's read, the check's first
		// call, and skips it. After a supplied base reading, a title within
		// the limit reaches its own read, which a done context cuts.
		for name, tc := range map[string]struct {
			tor     seadex.Torrent
			title   string
			base    int
			place   wanted
			reaches bool
		}{
			"a relabel grows it past the limit": {
				seadex.Torrent{Files: []seadex.File{file(episode.MaxNameLen, "S1E05")}},
				head + fill(episode.MaxNameLen, "S1E05") + " - S01E05 [1080p]", episode.MaxNameLen, episode5, false,
			},
			"a relabel reaches the limit": {
				seadex.Torrent{Files: []seadex.File{file(episode.MaxNameLen-1, "S1E05")}},
				head + fill(episode.MaxNameLen-1, "S1E05") + " - S01E05 [1080p]", episode.MaxNameLen - 1, episode5, true,
			},
			"a collapse under a base at the limit": {
				pack(episode.MaxNameLen),
				head + fill(episode.MaxNameLen, "S01E01") + " - S01 [1080p]", episode.MaxNameLen, season1, true,
			},
			"a collapse under a base past the limit": {
				pack(episode.MaxNameLen + 1),
				head + fill(episode.MaxNameLen+1, "S01E01") + " - S01 [1080p]", episode.MaxNameLen + 1, season1, false,
			},
		} {
			d := derive(&tc.tor, &meta)
			w, placed := wantedPlacement(&tc.tor, &meta)
			if !d.placed || !placed || w != tc.place || len(d.base) != tc.base || d.title != tc.title {
				t.Fatalf("%s: derived %q from %d bytes (placed %v, census %v placed %+v), want %q from %d placed %+v", name, d.title, len(d.base), d.placed, placed, w, tc.title, tc.base, tc.place)
			}
			c := newTitleCheck(t.Context(), noTime)
			if _, o := c.rssTitle(&tc.tor, &meta, true); tc.reaches && (o != titleDeferred || c.reads != 0 || c.skipped != 1) {
				t.Errorf("%s: %v with no time after %d reads, %d skipped, want titleDeferred after one skip", name, o, c.reads, c.skipped)
			} else if !tc.reaches && (o != titleRefused || c.reads+c.skipped != 0) {
				t.Errorf("%s: %v after %d reads asked, want titleRefused after none", name, o, c.reads+c.skipped)
			}
			base := lineRead{read: true, key: "grpshow", seriesEnd: d.start}
			orig := titleRead{lines: [len(sonarrLines)]lineRead{base, base}, outcome: titleOK}
			want, calls := titleRefused, 0
			if len(d.title) <= episode.MaxNameLen {
				want, calls = titleDeferred, 1
			}
			c = newTitleCheck(done, testReads)
			if o := c.derivedAfter(&orig, &d, w); o != want || c.reads != calls || c.skipped != 0 || c.interrupted != calls {
				t.Errorf("%s: the %d-byte title after its base's reading, under a done context: %v after %d reads, %d skipped, %d cut, want %v after %d reads, none skipped, %d cut",
					name, len(d.title), o, c.reads, c.skipped, c.interrupted, want, calls, calls)
			}
		}
		// A finished approval reads the base, then the title.
		tor := seadex.Torrent{Files: []seadex.File{{Name: head + " - S1E05 [1080p].mkv", Length: 1 << 30}}}
		c := testCheck(t)
		if got, o := c.rssTitle(&tor, &meta, true); o != titleOK || got != head+" - S01E05 [1080p]" || c.reads != 2 || c.skipped+c.interrupted != 0 {
			t.Errorf("a short relabel: (%q, %v) after %d reads, %d skipped, %d cut, want %q approved after two reads",
				got, o, c.reads, c.skipped, c.interrupted, head+" - S01E05 [1080p]")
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
		census := factsCensus(fileFacts{Grade: packEvidenceSingle, Span: payload.EpisodeSpan{Season: 1, First: 5, Last: 5}, Spanned: true})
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

// TestAStoredTwinGUIDMustDerive: the twin's GUID is never a fact of its
// own. A snapshot whose stored twin GUID does not derive from the item's
// GUID, or that stores a twin GUID with no twin title, loads with no twin,
// and the feed serves the original alone; a derived pair loads unchanged.
func TestAStoredTwinGUIDMustDerive(t *testing.T) {
	path := filepath.Join(t.TempDir(), "feed.json")
	seedEmptyFeed(t, path)
	start := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	rebuildWith(t, newTestWriter(path, "", false), testReads, start, []seadex.Entry{{AniListID: 1, Torrents: []seadex.Torrent{twinTorrent()}}}, twinInfo, QuickPass)
	written, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read snapshot: %v", err)
	}
	it := journalItemForKey(t, decodedSnapshot(t, path).NyaaFeed, "nyaa:2133634")
	if it.SonarrTitle == "" || it.SonarrGUID != twinGUID(it.GUID) {
		t.Fatalf("decoded twin (%q, %q), want a twin with its derived GUID", it.SonarrTitle, it.SonarrGUID)
	}
	if got := len(served(t, path, requesterAny)); got != 2 {
		t.Fatalf("a derived pair serves %d items, want the original and its twin", got)
	}
	for name, edit := range map[string]func(item map[string]any){
		"another release's GUID": func(item map[string]any) { item["SonarrGUID"] = "https://nyaa.si/view/1#sonarr" },
		"no twin title":          func(item map[string]any) { delete(item, "SonarrTitle") },
	} {
		t.Run(name, func(t *testing.T) {
			if err := os.WriteFile(path, written, 0o600); err != nil {
				t.Fatalf("restore snapshot: %v", err)
			}
			editFeedItems(t, path, edit)
			loaded := journalItemForKey(t, decodedSnapshot(t, path).NyaaFeed, "nyaa:2133634")
			if loaded.SonarrTitle != "" || loaded.SonarrGUID != "" {
				t.Errorf("loaded twin (%q, %q), want none", loaded.SonarrTitle, loaded.SonarrGUID)
			}
			got := served(t, path, requesterAny)
			if len(got) != 1 || got[0].GUID != it.GUID {
				t.Errorf("serves %+v, want the original alone", got)
			}
		})
	}
}

// decodedSnapshot is the snapshot at path as the decode both the writer and
// the reader run reads it (decodeSnapshot).
func decodedSnapshot(t *testing.T, path string) snapshot {
	t.Helper()
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read snapshot: %v", err)
	}
	snap, _, reason, err := decodeSnapshot(raw)
	if err != nil {
		t.Fatalf("decodeSnapshot: %v (%s)", err, reason)
	}
	return snap
}

// editFeedItems rewrites every journal item of the snapshot at path with
// edit, as a hand edit would.
func editFeedItems(t *testing.T, path string, edit func(item map[string]any)) {
	t.Helper()
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read snapshot: %v", err)
	}
	var snap map[string]any
	if err := json.Unmarshal(raw, &snap); err != nil {
		t.Fatalf("decode snapshot: %v", err)
	}
	for _, feed := range []string{"nyaa_feed", "ab_feed"} {
		items, _ := snap[feed].([]any)
		for _, it := range items {
			edit(it.(map[string]any))
		}
	}
	out, err := json.Marshal(snap)
	if err != nil {
		t.Fatalf("encode snapshot: %v", err)
	}
	if err := os.WriteFile(path, out, 0o600); err != nil {
		t.Fatalf("write snapshot: %v", err)
	}
}

// TestApplyTitlesLeavesAWithheldItemUnjudged: an item this pass withholds
// is not judged: no read is spent on it, nothing is reported for it, and it
// keeps its title.
func TestApplyTitlesLeavesAWithheldItemUnjudged(t *testing.T) {
	c := testCheck(t)
	reports := 0
	audit := titleAudit{
		census: map[string]packCensus{"k": factsCensus(fileFacts{Grade: packEvidenceSingle, Span: payload.EpisodeSpan{Season: 1, First: 8, Last: 8}, Spanned: true})},
		check:  c,
		report: func(string, bool, bool, bool) { reports++ },
	}
	items := []journalItem{{Key: "k", Title: "kept"}}
	applyTitles(items, map[string]string{"k": "Show S01 1080p [G]"}, audit)
	if items[0].Title != "kept" || c.reads != 0 || reports != 0 {
		t.Errorf("withheld item: title %q after %d reads and %d reports, want %q after none", items[0].Title, c.reads, reports, "kept")
	}
}

// TestBareTitleReadsThePayloadsRevision: a release with no flags carries no
// revision token in its titles (joinWithRevision), so for a revised payload
// neither its placed nor its bare title reads the revision the files carry,
// and both are refused with no read: the release is held, never served as
// an older revision.
func TestBareTitleReadsThePayloadsRevision(t *testing.T) {
	tor := seadex.Torrent{Tracker: "Nyaa", URL: "https://nyaa.si/view/9", Files: []seadex.File{{Length: 1 << 30, Name: "Show - S01E01v2.mkv"}}}
	meta := EntryInfo{TvdbID: routedTvdbID, Title: "Show", Kind: KindSeries, Season: 1, SeasonKnown: true}
	c := testCheck(t)
	if title, o := c.rssTitle(&tor, &meta, true); o != titleRefused || c.reads != 0 {
		t.Errorf("rssTitle = (%q, %v) after %d reads, want refused with none", title, o, c.reads)
	}
}

// TestRestartDuringADeferralDecidesAsACleanStart: no state outside the
// snapshot decides what RSS serves, and the in-process ownership memo only
// spares the running writer checks a restart makes again. A fresh writer over
// the snapshot a pass starts from writes the running writer's journal and
// serves its feed, on a deferred pass and on one whose reads finish; its
// owner records equal the running writer's once its reads finish, and on the
// deferred pass each is the running record or that record's checks left
// undecided (sameOrUndecided), never another value.
func TestRestartDuringADeferralDecidesAsACleanStart(t *testing.T) {
	dir := t.TempDir()
	running := filepath.Join(dir, "running.json")
	seedEmptyFeed(t, running)
	w := newTestWriter(running, "", false)
	entries := []seadex.Entry{{AniListID: 5, Torrents: []seadex.Torrent{deferralTorrent()}}, {AniListID: 6, Torrents: []seadex.Torrent{twinTorrent()}}}
	info := func(id int) EntryInfo {
		info := twinInfo(id)
		if id == 5 {
			info.Title, info.Kind, info.Season, info.SeasonKnown, info.TwinEpisodes = "Show", KindSeries, 1, true, nil
		}
		return info
	}
	start := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	rebuildWith(t, w, testReads, start, entries, info, QuickPass)
	decided := readSnapshotFile(t, running).Owners
	for i, reads := range []readBudget{oneRead, testReads} {
		restarted := filepath.Join(dir, "restarted-"+strconv.Itoa(i)+".json")
		data, err := os.ReadFile(running)
		if err != nil {
			t.Fatalf("read: %v", err)
		}
		if err := os.WriteFile(restarted, data, 0o600); err != nil {
			t.Fatalf("write: %v", err)
		}
		at := start.Add(time.Duration(i+1) * time.Hour)
		rebuildWith(t, w, reads, at, entries, info, QuickPass)
		rebuildWith(t, newTestWriter(restarted, "", false), reads, at, entries, info, QuickPass)
		a, b := readSnapshotFile(t, running), readSnapshotFile(t, restarted)
		if !maps.EqualFunc(a.Owners, decided, slices.Equal) {
			t.Errorf("pass %d: the running writer's owners %+v, want its memo's decided %+v", i+1, a.Owners, decided)
		}
		same := slices.Equal[[]ownedRelease]
		if reads == oneRead {
			same = func(r, q []ownedRelease) bool { return slices.EqualFunc(r, q, sameOrUndecided) }
		}
		if !maps.EqualFunc(b.Owners, a.Owners, same) {
			t.Errorf("pass %d: the restarted writer's owners %+v, want the running writer's %+v (or, deferred, their undecided form)", i+1, b.Owners, a.Owners)
		}
		a.Owners, b.Owners = nil, nil
		ja, _ := json.Marshal(&a)
		jb, _ := json.Marshal(&b)
		if !bytes.Equal(ja, jb) {
			t.Errorf("pass %d: restarted writer wrote\n%s\nwant the running writer's\n%s", i+1, jb, ja)
		}
		if got, want := titlesOf(served(t, restarted, requesterAny)), titlesOf(served(t, running, requesterAny)); !slices.Equal(got, want) {
			t.Errorf("pass %d: restarted writer serves %q, want the running writer's %q", i+1, got, want)
		}
		if withheld := withheldItems(a.NyaaFeed); (reads == oneRead) != (withheld > 0) {
			t.Errorf("pass %d withheld %d rows, want some only on the deferred pass", i+1, withheld)
		}
	}
}

// sameOrUndecided reports whether r is q, or q with a check left undecided:
// its twin undecided on the same candidate with no special fields, or no
// swap title.
func sameOrUndecided(r, q ownedRelease) bool {
	if r.Title == "" {
		r.Title = q.Title
	}
	if r == q {
		return true
	}
	q.TwinUndecided = q.SonarrTitle != ""
	q.clearTwinSet()
	return r == q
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

// TestTwinVoteVetoesBeforeAnyRead: the vote on a positive season's twin (a
// film placed on a regular season; a special's twin is its identity's
// season-0 decision's, TestSeasonZeroTwinVetoesBeforeAnyRead) looks for a
// read-free veto before any reader call, so a holder with no run, a
// candidate not ready for the wire, or two holders with different candidates
// veto with none asked, even with no time for one. A check that did not
// finish leaves the vote unresolved, and a later holder's refusal still
// vetoes.
func TestTwinVoteVetoesBeforeAnyRead(t *testing.T) {
	torrent := seadex.Torrent{
		Tracker: "Nyaa", URL: "https://nyaa.si/view/1234567", ReleaseGroup: "G",
		Files: []seadex.File{{Length: 7, Name: "Minami-ke Special (1080p) [G].mkv"}},
	}
	entries := []seadex.Entry{{AniListID: 1, Torrents: []seadex.Torrent{torrent}}, {AniListID: 2, Torrents: []seadex.Torrent{torrent}}}
	holders := []curatedRef{{entry: &entries[0], torrent: &entries[0].Torrents[0]}, {entry: &entries[1], torrent: &entries[1].Torrents[0]}}
	infoOf := func(episodes map[int]int) EntryInfoFunc {
		return func(id int) EntryInfo {
			return EntryInfo{Title: "Minami-ke Special", Kind: KindMovie, TvdbID: 4242, TwinEpisodes: []int{episodes[id]}, TwinSeason: 1, SeriesTitle: "Minami-ke", Season: 1, SeasonKnown: true}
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
			if tc.asked != 0 {
				return
			}
			c = newTitleCheck(t.Context(), readBudget{reads: tc.reads, within: 0})
			if _, got := twinVote(c, holders, tc.info).settle(); got != tc.want || c.reads+c.skipped != 0 {
				t.Errorf("with no time for a reader call: settle = %v after %d asked, want %v after none", got, c.reads+c.skipped, tc.want)
			}
		})
	}
	// A candidate not ready for the wire vetoes before an earlier holder's
	// read is asked: two holders of one candidate title with no flags, the
	// second's payload a revision the title does not read.
	plain := seadex.Torrent{Tracker: "Nyaa", URL: "https://nyaa.si/view/1234567", Files: []seadex.File{{Length: 7, Name: "Minami-ke Special.mkv"}}}
	revised := plain
	revised.Files = []seadex.File{{Length: 7, Name: "Minami-ke Special S01E01v2.mkv"}}
	pair := []seadex.Entry{{AniListID: 1, Torrents: []seadex.Torrent{plain}}, {AniListID: 2, Torrents: []seadex.Torrent{revised}}}
	refs := []curatedRef{{entry: &pair[0], torrent: &pair[0].Torrents[0]}, {entry: &pair[1], torrent: &pair[1].Torrents[0]}}
	for name, budget := range map[string]readBudget{"no reads to spend": noReads, "reads to spend": testReads, "no time for a reader call": {reads: 1 << 30}} {
		c := newTitleCheck(t.Context(), budget)
		if _, got := twinVote(c, refs, infoOf(map[int]int{1: 2, 2: 2})).settle(); got != titleRefused || c.skipped != 0 || c.reads != 0 {
			t.Errorf("a later holder not ready for the wire, %s: settle = %v after %d skipped, %d made, want titleRefused after none asked", name, got, c.skipped, c.reads)
		}
	}
	// A refusal after a check that did not finish still vetoes: two holders
	// build one twin title from different series and groups; the budget
	// leaves the first one's title unread, and the reader refuses the
	// second's series only once asked (spelling out its percent signs grows
	// it past the reader's working cap).
	percents := strings.Repeat("1%", 130)
	early := seadex.Torrent{Tracker: "Nyaa", URL: "https://nyaa.si/view/1234567", ReleaseGroup: percents + " S01E03 [G", Files: []seadex.File{{Length: 7, Name: "Minami-ke Special.mkv"}}}
	late := early
	late.ReleaseGroup = "G"
	split := []seadex.Entry{{AniListID: 1, Torrents: []seadex.Torrent{early}}, {AniListID: 2, Torrents: []seadex.Torrent{late}}}
	splitRefs := []curatedRef{{entry: &split[0], torrent: &split[0].Torrents[0]}, {entry: &split[1], torrent: &split[1].Torrents[0]}}
	splitInfo := func(id int) EntryInfo {
		info := EntryInfo{Title: "Minami-ke Special", Kind: KindMovie, TvdbID: 4242, TwinEpisodes: []int{2}, TwinSeason: 1, SeriesTitle: "Show", Season: 1, SeasonKnown: true}
		if id == 2 {
			info.TwinEpisodes, info.SeriesTitle = []int{3}, "Show S01E02 ["+percents
		}
		return info
	}
	for _, set := range sonarrLines {
		_, err := episode.TitleKey(t.Context(), set, splitInfo(2).SeriesTitle)
		if refusal, ok := errors.AsType[*episode.RefusalError](err); !ok || refusal.Reason != episode.ReasonLength {
			t.Fatalf("%v keys the second holder's series with %v, want a refusal for its length once asked", set, err)
		}
	}
	for _, ref := range splitRefs {
		info := splitInfo(ref.entry.AniListID)
		if cand, _ := twinCandidate(ref.torrent, &info); cand.title != "Show S01E02 ["+percents+" S01E03 [G]" || !cand.ready {
			t.Fatalf("holder %d's candidate = %q (ready %v), want the shared title ready for the wire", ref.entry.AniListID, cand.title, cand.ready)
		}
	}
	c := newTitleCheck(t.Context(), noReads)
	if _, got := twinVote(c, splitRefs, splitInfo).settle(); got != titleRefused || c.skipped != 1 {
		t.Errorf("a refusal after an unfinished check: settle = %v after %d skipped, want titleRefused after the first holder's one", got, c.skipped)
	}
}

// TestSeasonZeroTwinVetoesBeforeAnyRead: a special's twin is its identity's
// season-0 decision's one title, checked once whatever the number of
// holders, and a decision its holders do not agree on (a holder with no run,
// two runs, two payloads), or whose title is not ready for the wire (a
// series the feed cannot serve byte for byte, a holder's files of another
// revision) refuses with no read asked, even with no time for one. A check
// that did not finish is deferred.
func TestSeasonZeroTwinVetoesBeforeAnyRead(t *testing.T) {
	torrent := seadex.Torrent{
		Tracker: "Nyaa", URL: "https://nyaa.si/view/1234567", ReleaseGroup: "G",
		Files: []seadex.File{{Length: 7, Name: "Minami-ke Special (1080p) [G].mkv"}},
	}
	revised := torrent
	revised.Files = []seadex.File{{Length: 7, Name: "Minami-ke Special S00E01v2 (1080p) [G].mkv"}}
	holdersOf := func(torrents ...seadex.Torrent) []curatedRef {
		refs := make([]curatedRef, len(torrents))
		for i := range torrents {
			e := &seadex.Entry{AniListID: i + 1, Torrents: []seadex.Torrent{torrents[i]}}
			refs[i] = curatedRef{entry: e, torrent: &e.Torrents[0]}
		}
		return refs
	}
	infoOf := func(episodes map[int]int, series string) EntryInfoFunc {
		return func(id int) EntryInfo {
			return EntryInfo{Title: "Minami-ke Special", Kind: KindMovie, TvdbID: 4242, TwinEpisodes: []int{episodes[id]}, SeriesTitle: series, SeasonKnown: true}
		}
	}
	both := map[int]int{1: 2, 2: 2}
	tests := map[string]struct {
		info      EntryInfoFunc
		holders   []curatedRef
		reads     int
		ambiguous bool
		want      titleOutcome
		// asked is the reads made plus those the budget skipped.
		asked int
	}{
		"every holder agrees":                {info: infoOf(both, "Minami-ke"), holders: holdersOf(torrent, torrent), reads: 1 << 30, want: titleOK, asked: 1},
		"the check did not finish":           {info: infoOf(both, "Minami-ke"), holders: holdersOf(torrent, torrent), want: titleDeferred, asked: 1},
		"a later holder with no run":         {info: infoOf(map[int]int{1: 2, 2: 0}, "Minami-ke"), holders: holdersOf(torrent, torrent), reads: 1 << 30, want: titleRefused},
		"two runs":                           {info: infoOf(map[int]int{1: 2, 2: 3}, "Minami-ke"), holders: holdersOf(torrent, torrent), reads: 1 << 30, want: titleRefused},
		"two payloads":                       {info: infoOf(both, "Minami-ke"), holders: holdersOf(torrent, torrent), reads: 1 << 30, ambiguous: true, want: titleRefused},
		"a series the feed cannot serve":     {info: infoOf(both, "Minami\x01ke"), holders: holdersOf(torrent, torrent), reads: 1 << 30, want: titleRefused},
		"a later holder of another revision": {info: infoOf(both, "Minami-ke"), holders: holdersOf(torrent, revised), reads: 1 << 30, want: titleRefused},
		"a holder with no Sonarr route": {info: func(id int) EntryInfo {
			info := infoOf(both, "Minami-ke")(id)
			if id == 2 {
				info.TvdbID = 0
			}
			return info
		}, holders: holdersOf(torrent, torrent), reads: 1 << 30, want: titleRefused},
		"no holder with a Sonarr route": {info: func(id int) EntryInfo {
			info := infoOf(both, "Minami-ke")(id)
			info.TvdbID = 0
			return info
		}, holders: holdersOf(torrent, torrent), reads: 1 << 30, want: titleRefused},
	}
	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			c := newTitleCheck(t.Context(), readBudget{reads: tc.reads, within: time.Hour})
			d := decideSeasonZero(tc.holders, tc.ambiguous, tc.info)
			if _, got := d.twinOf(c, nil); got != tc.want || c.reads+c.skipped != tc.asked {
				t.Errorf("twinOf = %v after %d reads asked, want %v after %d", got, c.reads+c.skipped, tc.want, tc.asked)
			}
			if _, again := d.twinOf(c, nil); again != tc.want || c.reads+c.skipped != tc.asked {
				t.Errorf("a second reader in the pass: %v after %d reads asked, want the same %v after %d", again, c.reads+c.skipped, tc.want, tc.asked)
			}
			if tc.asked != 0 {
				return
			}
			c = newTitleCheck(t.Context(), readBudget{reads: tc.reads, within: 0})
			if _, got := decideSeasonZero(tc.holders, tc.ambiguous, tc.info).twinOf(c, nil); got != tc.want || c.reads+c.skipped != 0 {
				t.Errorf("with no time for a reader call: twinOf = %v after %d asked, want %v after none", got, c.reads+c.skipped, tc.want)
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

// TestACheckThatLeavesATitleEmptySettlesTheLaterHolders: ownershipOf folds a
// twin check the reader refuses, or a swap check that did not finish, into
// the votes of the signals its record holds, so a later holder of a signal
// that vote now vetoes makes no check, and the lookup gives what it gives
// in either order. A twin left undecided casts no veto: a later holder is
// still checked, and the lookup offers Sonarr neither item.
func TestACheckThatLeavesATitleEmptySettlesTheLaterHolders(t *testing.T) {
	// Two entries build one twin title from different series and groups;
	// the reader refuses the second's series once asked (its percent signs,
	// spelled out, pass the reader's working cap), with no title read.
	percents := strings.Repeat("1%", 130)
	readable := seadex.Torrent{Tracker: "Nyaa", URL: "https://nyaa.si/view/1234567", ReleaseGroup: percents + " S00E03 [G", Files: []seadex.File{{Length: 7, Name: "Minami-ke Special.mkv"}}}
	refused := readable
	refused.ReleaseGroup = "G"
	info := func(id int) EntryInfo {
		in := EntryInfo{Title: "Minami-ke Special", Kind: KindMovie, TvdbID: 4242, TwinEpisodes: []int{2}, SeriesTitle: "Show", SeasonKnown: true}
		if id == 2 {
			in.TwinEpisodes, in.SeriesTitle = []int{3}, "Show S00E02 ["+percents
		}
		return in
	}
	for _, set := range sonarrLines {
		_, err := episode.TitleKey(t.Context(), set, info(2).SeriesTitle)
		if refusal, ok := errors.AsType[*episode.RefusalError](err); !ok || refusal.Reason != episode.ReasonLength {
			t.Fatalf("%v keys the refused holder's series with %v, want a refusal for its length once asked", set, err)
		}
	}
	twinOf := func(t *testing.T, owners map[string][]ownedRelease, alID int) ownedRelease {
		t.Helper()
		rs := owners[ownerKey(alID)]
		if len(rs) != 1 {
			t.Fatalf("entry %d owns %+v, want one record", alID, rs)
		}
		return rs[0]
	}
	for name, signal := range map[string]func(seadex.Torrent) seadex.Torrent{
		"on the tracker key": func(tor seadex.Torrent) seadex.Torrent { return tor },
		"on the info hash": func(tor seadex.Torrent) seadex.Torrent {
			tor.Tracker, tor.URL, tor.InfoHash = "", "", strings.Repeat("d", 40)
			return tor
		},
	} {
		t.Run("a refused twin, "+name, func(t *testing.T) {
			early, late := signal(refused), signal(readable)
			c := testCheck(t)
			owners := ownershipOf(c, []seadex.Entry{{AniListID: 2, Torrents: []seadex.Torrent{early}}, {AniListID: 1, Torrents: []seadex.Torrent{late}}}, info)
			if r := twinOf(t, owners, 1); r.SonarrTitle != "" || r.TwinUndecided || c.reads != 0 {
				t.Errorf("the later holder's twin (%q, undecided %v) after %d reads, want none, decided, after none", r.SonarrTitle, r.TwinUndecided, c.reads)
			}
			for order, entries := range map[string][]seadex.Entry{
				"refused first": {{AniListID: 2, Torrents: []seadex.Torrent{early}}, {AniListID: 1, Torrents: []seadex.Torrent{late}}},
				"refused last":  {{AniListID: 1, Torrents: []seadex.Torrent{late}}, {AniListID: 2, Torrents: []seadex.Torrent{early}}},
			} {
				set := projectCuration(ownershipOf(testCheck(t), entries, info))
				if v := set.lookup(upstreamNyaa, early.InfoHash, early.URL, ""); !v.matched || v.sonarrTitle != "" {
					t.Errorf("%s: verdict (matched %v, twin %q), want matched with no twin", order, v.matched, v.sonarrTitle)
				}
			}
		})
	}
	// Two torrents on one page give one swap title; no read is made, so the
	// first holder's swap is left empty and settles the second's.
	first := deferralTorrent()
	second := first
	second.Files = []seadex.File{{Length: 1 << 29, Name: first.Files[0].Name}}
	t.Run("a swap that did not finish", func(t *testing.T) {
		c := newTitleCheck(t.Context(), noReads)
		owners := ownershipOf(c, []seadex.Entry{{AniListID: 1, Torrents: []seadex.Torrent{first}}, {AniListID: 2, Torrents: []seadex.Torrent{second}}}, deferralInfo)
		if a, b := twinOf(t, owners, 1), twinOf(t, owners, 2); a.Title != "" || b.Title != "" || c.skipped != 1 {
			t.Errorf("swap titles (%q, %q) after %d reads skipped, want none after the first holder's one", a.Title, b.Title, c.skipped)
		}
	})
	t.Run("a twin that did not finish", func(t *testing.T) {
		special := twinTorrent()
		other := special
		other.Files = []seadex.File{{Length: 8, Name: special.Files[0].Name}}
		c := newTitleCheck(t.Context(), noReads)
		owners := ownershipOf(c, []seadex.Entry{{AniListID: 1, Torrents: []seadex.Torrent{special}}, {AniListID: 2, Torrents: []seadex.Torrent{other}}}, twinInfo)
		if a, b := twinOf(t, owners, 1), twinOf(t, owners, 2); !a.TwinUndecided || !b.TwinUndecided || c.skipped != 2 {
			t.Errorf("twins undecided (%v, %v) after %d reads skipped, want both undecided, each holder's read asked", a.TwinUndecided, b.TwinUndecided, c.skipped)
		}
		set := projectCuration(owners)
		if v := set.lookup(upstreamNyaa, "", special.URL, ""); !v.matched || v.sonarrTitle != "" || v.sonarrOriginal {
			t.Errorf("verdict (matched %v, twin %q, original %v), want matched, and neither the twin nor the original for Sonarr", v.matched, v.sonarrTitle, v.sonarrOriginal)
		}
	})
}

// TestAUnitKeysAShowTitleOnce: a unit asks the reader for a show title's
// keys once it has decided them, so a budget that admits one call serves
// them twice; keys a call did not finish are asked again.
func TestAUnitKeysAShowTitleOnce(t *testing.T) {
	c := newTitleCheck(t.Context(), readBudget{reads: 10, within: titleReadWorstCase + time.Nanosecond})
	first, o1 := c.showKeys("Show")
	again, o2 := c.showKeys("Show")
	if o1 != titleOK || o2 != titleOK || again != first || c.skipped != 0 {
		t.Errorf("the same show twice under one call: (%v, %v), keys equal %v, %d skipped, want titleOK twice from one call", o1, o2, again == first, c.skipped)
	}
	if _, o := c.showKeys("Other Show"); o != titleDeferred || c.skipped != 1 {
		t.Errorf("another show after the one call: %v, %d skipped, want titleDeferred after one skip", o, c.skipped)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	k := newTitleCheck(ctx, testReads)
	_, o1 = k.showKeys("Show")
	_, o2 = k.showKeys("Show")
	if o1 != titleDeferred || o2 != titleDeferred || k.interrupted != 2 {
		t.Errorf("the same show twice under a done context: (%v, %v), %d cut, want titleDeferred from two calls", o1, o2, k.interrupted)
	}
}

// TestADerivedTitleEqualToItsBaseIsReadOnce: a derived title that is its file
// name's base, as written, is approved on that one reading.
func TestADerivedTitleEqualToItsBaseIsReadOnce(t *testing.T) {
	const want = "[Grp] Show - S01E05 [1080p]"
	tor := seadex.Torrent{Files: []seadex.File{{Name: want + ".mkv", Length: 1 << 30}}}
	meta := EntryInfo{TvdbID: routedTvdbID}
	if d := derive(&tor, &meta); !d.placed || d.title != want || d.base != want {
		t.Fatalf("derived (%q from %q, placed %v), want %q as its own base, placed", d.title, d.base, d.placed, want)
	}
	c := newTitleCheck(t.Context(), oneRead)
	if got, o := c.rssTitle(&tor, &meta, true); o != titleOK || got != want || c.reads != 1 || c.skipped != 0 {
		t.Errorf("rssTitle = (%q, %v) after %d reads, %d skipped, want %q approved after one read", got, o, c.reads, c.skipped, want)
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
		for budget, judged := range map[readBudget]bool{noCalls: false, testReads: true} {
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
