package main

import (
	"bytes"
	"context"
	"encoding/hex"
	"fmt"
	"maps"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/cplieger/seadex-scout/internal/indexer"
	"github.com/cplieger/seadex-scout/internal/passes"
	"github.com/cplieger/seadex-scout/internal/scout"
	"github.com/cplieger/seadex-scout/internal/seadex"
	"github.com/cplieger/seadex-scout/internal/store"
	"github.com/cplieger/seadex-scout/internal/wire"
)

var opBaselinePublish = store.Op{Name: "baseline.publish", Kind: store.KindPublish}

// publishFeed runs one catalogue pass of the feed over entries and writes it
// in its own publish transaction.
func publishFeed(t *testing.T, st *store.Store, ss storeSchema, entries []seadex.Entry, info indexer.FeedInfo) {
	t.Helper()
	if ss.feed == nil {
		t.Fatal("the daemon's schema declares no feed tables")
	}
	w := indexer.NewFeedWriter(&indexer.FeedWriterConfig{
		Store:  st,
		Tables: ss.feed,
		Feed:   &indexer.Feed{},
		Live: func() *indexer.UpstreamConfig {
			c := indexer.UpstreamConfig{NyaaTorznabURL: "http://prowlarr/1/api"}
			return &c
		},
	}, nil, nil)
	p, err := w.Catalogue(t.Context(), entries, info)
	if err != nil {
		t.Fatalf("build the feed pass: %v", err)
	}
	if err := st.Write(t.Context(), opBaselinePublish, func(tx *store.Tx) error { return p.Write(tx, nil) }); err != nil {
		t.Fatalf("publish the feed pass: %v", err)
	}
}

// bucketKeys are the hex keys dumpFile lists under one bucket.
func bucketKeys(dump []byte, bucket string) []string {
	var keys []string
	in := false
	for line := range strings.Lines(string(dump)) {
		if name, ok := strings.CutPrefix(line, "bucket "); ok {
			in = strings.TrimSpace(name) == bucket
			continue
		}
		if k, _, ok := strings.Cut(strings.TrimSpace(line), " = "); in && ok {
			keys = append(keys, k)
		}
	}
	return keys
}

func feedRelease(alID int, view string) seadex.Entry {
	return seadex.Entry{AniListID: alID, Torrents: []seadex.Torrent{{
		Tracker: "Nyaa", URL: "https://nyaa.si/view/" + view, IsBest: true, ReleaseGroup: "G",
		Files: []seadex.File{{Name: "Show - 01 (1080p) [G].mkv", Length: 1 << 30}},
	}}}
}

// TestFirstBootBaseline runs on the daemon's schema: the first
// boot's empty ledger takes every current release at 0, so no grab storm.
func TestFirstBootBaseline(t *testing.T) {
	t.Run("feed", func(t *testing.T) {
		path := filepath.Join(t.TempDir(), "seadex-scout.db")
		ss, err := newStoreSchema(time.Now)
		if err != nil {
			t.Fatal(err)
		}
		st, err := store.Open(path, ss.schema, store.Options{Build: "baseline"})
		if err != nil {
			t.Fatal(err)
		}
		current := []seadex.Entry{feedRelease(1, "1"), feedRelease(2, "2")}
		publishFeed(t, st, ss, current, indexer.FeedInfo{})
		publishFeed(t, st, ss, append(current, feedRelease(3, "3")), indexer.FeedInfo{})
		if err := st.Close(); err != nil {
			t.Fatal(err)
		}
		dump := dumpFile(t, path)

		ledger := bucketKeys(dump, "ledger/40")
		for i := range current {
			for _, id := range indexer.Identities(&current[i].Torrents[0]) {
				if !bytes.Contains([]byte(strings.Join(ledger, " ")), []byte(hex.EncodeToString([]byte(id)))) {
					t.Errorf("ledger.feed holds no row for %q", id)
				}
			}
		}
		items := bucketKeys(dump, "feed/28")
		want := hex.EncodeToString([]byte("nyaa:3"))
		if len(items) != 1 || items[0] != want {
			t.Errorf("feed.items keys = %v, want only the release curated after the baseline (%s)", items, want)
		}
	})

	t.Run("copies", func(t *testing.T) {
		up := newUpstreamFakes(t)
		p := newPassHarness(t, up, harnessOptions{})
		f := skipFixture()
		firing := map[string]bool{}
		for k, c := range firstFullCheck(t, p, &f) {
			if !c.Baseline {
				t.Errorf("%v from the first publish into an empty view has no baseline", k)
			}
			if alerted(c.Judged.Action) {
				firing[fmt.Sprintf("%s/%d", k.Arr, k.AniListID)] = true
			}
		}
		if len(firing) == 0 {
			t.Fatal("the fixture judged no standing finding, so the baseline forfeits none")
		}
		if got := p.scrape(t).releaseFindings(); len(got) != 0 {
			t.Errorf("release findings after the first full check = %v, want none", got)
		}
		p.clock.advance(time.Hour)
		f.serve(t, up, p.clock.now())
		if rep := p.run(t.Context(), passes.KindFull); rep.Failed || len(rep.Skipped) != 0 {
			t.Fatalf("the second full check = %+v, want a clean pass", rep)
		}
		if got := p.scrape(t).releaseFindings(); len(got) != 0 {
			t.Errorf("release findings after the next full check = %v, want none: the baseline forfeited them", got)
		}
		// SeaDex then curates a new best for series 1, held at the old one.
		p.clock.advance(time.Hour)
		curatedAt := p.clock.now()
		up.editEntry(1, curatedAt, func(e *seadex.Entry) {
			b := &e.Torrents[0]
			b.ReleaseGroup, b.URL, b.Files[0].Name = "Newer", "https://nyaa.si/view/9001", "Series 1 - 01 [Newer].mkv"
		})
		for i := range 2 {
			if i > 0 {
				p.clock.advance(time.Hour)
			}
			if rep := p.run(t.Context(), passes.KindQuick); rep.Failed || len(rep.Skipped) != 0 {
				t.Fatalf("quick check %d after the curation = %+v, want a clean pass", i+1, rep)
			}
			got := p.scrape(t).releaseFindings()
			if s, ok := got["sonarr/1"]; !ok || s.value != 1 || len(got) != 1 {
				t.Errorf("release findings after quick check %d = %v, want series 1's new finding alone at 1", i+1, got)
			}
		}
		p.close(t)
		forfeited := map[string]bool{}
		var announced []int64
		for _, r := range alertRows(t, dumpFile(t, p.deps.path)) {
			key := fmt.Sprintf("%s/%d", r.Arr, r.AniListID)
			switch {
			case r.Forfeited && r.AnnouncedAt == 0 && len(r.Labels) == 0:
				forfeited[key] = true
			case key == "sonarr/1" && !r.Forfeited:
				announced = append(announced, r.AnnouncedAt)
			default:
				t.Errorf("ledger.alerts row %+v, want a forfeit with no announcement or labels, or series 1's new finding", r)
			}
		}
		if !maps.Equal(forfeited, firing) {
			t.Errorf("forfeited keys = %v, want one per standing finding %v", forfeited, firing)
		}
		if want := []int64{curatedAt.UnixMilli()}; !slices.Equal(announced, want) {
			t.Errorf("series 1's announcements = %v, want one, by the first quick check at %v", announced, want)
		}
	})

	t.Run("arr watch", testFirstBootWatch)
}

// testFirstBootWatch runs the daemon's watch loop over a store with no full
// check: no round reads until the first one completes, then each arr's first
// read asks for 90 days and every record it makes is baseline.
func testFirstBootWatch(t *testing.T) {
	up := newUpstreamFakes(t)
	p := newPassHarness(t, up, harnessOptions{})
	f := skipFixture()
	f.serve(t, up, p.clock.now())
	read := p.clock.now()
	span := read.Add(-90 * 24 * time.Hour)
	up.setReads(fakeSonarr, nil,
		grabbedHistory(1, span.Add(-time.Minute), "OLD", firstReadSeries1, firstReadEpisode1),
		grabbedHistory(2, span.Add(time.Minute), "EDGE", firstReadSeries1, firstReadEpisode1),
		importedHistory(3, span.Add(time.Hour), "EDGE", firstReadSeries1, firstReadEpisode1),
		grabbedHistory(4, read.Add(-time.Hour), "RECENT", firstReadSeries2, firstReadEpisode2),
	)
	up.setReads(fakeRadarr, nil, grabbedHistory(1, read.Add(-30*24*time.Hour), "FILM", 1001, 0))

	ctx, cancel := context.WithCancel(t.Context())
	ticks := make(chan time.Time)
	watched, executed := make(chan struct{}), make(chan struct{})
	go func() {
		defer close(watched)
		p.c.watch.Run(ctx, watchLoop(&p.c, ticks))
	}()
	go func() {
		defer close(executed)
		p.c.ex.Run(ctx)
	}()
	stop := sync.OnceFunc(func() {
		cancel()
		<-watched
		p.c.ex.Close()
		<-executed
	})
	t.Cleanup(stop)

	// An unbuffered send returns once Run takes it, so the second send
	// returns only after the first round has ended.
	ticks <- read
	ticks <- read
	if got := up.answeredWatchReads(); len(got) != 0 {
		t.Fatalf("before any full check, the watch read %+v, want nothing", got)
	}

	ticket, err := p.c.ex.Submit(passes.Request{Kind: passes.KindFull, Source: passes.SourceUI})
	if err != nil {
		t.Fatalf("Submit(full) = %v", err)
	}
	select {
	case <-ticket.Result():
	case <-time.After(time.Minute):
		t.Fatal("the first full check did not finish within a minute")
	}
	ticks <- read
	ticks <- read
	stop()

	asked := map[string]string{}
	for _, rd := range up.answeredWatchReads() {
		if _, seen := asked[rd.Arr]; rd.Path == "/history/since" && !seen {
			asked[rd.Arr] = rd.Date
		}
	}
	for _, arr := range []string{fakeSonarr, fakeRadarr} {
		if at, err := time.Parse(time.RFC3339, asked[arr]); err != nil || !at.Equal(span) {
			t.Errorf("%s's first history read asked from %q, want 90 days before the read, %s", arr, asked[arr], span.Format(time.RFC3339))
		}
	}

	baseline := map[string]bool{}
	for _, rec := range p.grabRows(t) {
		baseline[rec.Arr+"/"+rec.Title] = rec.Baseline
	}
	want := map[string]bool{"sonarr/EDGE": true, "sonarr/RECENT": true, "radarr/FILM": true}
	if !maps.Equal(baseline, want) {
		t.Errorf("the first reads' records (baseline by arr/title) = %v, want %v: every record inside the 90 days, each baseline", baseline, want)
	}
}

// alerted reports whether a copy judged action holds a release finding
// under the firing rule.
func alerted(action string) bool {
	switch wire.Action(action) {
	case wire.ActionBetterRelease, wire.ActionNewerRevision, wire.ActionMixedGroupManual, wire.ActionUnverifiable:
		return true
	case wire.ActionIncomplete, wire.ActionTheoreticalBest, wire.ActionNoneAtBest, wire.ActionNoneFiltered, wire.ActionNoneUnobtainable, wire.ActionNoneNotJudged:
	}
	return false
}

// TestStateSavePrunesTheFeedLedgerByTheFullCheck pins the one prune rule at
// the save that publishes the feed: only a full check whose SeaDex fetch
// completed deletes the ledger.feed keys of a release that fetch no longer
// lists; a quick check's window and a pass with no completed fetch prune
// nothing.
func TestStateSavePrunesTheFeedLedgerByTheFullCheck(t *testing.T) {
	gone, listed := feedRelease(1, "1"), feedRelease(2, "2")
	for _, tc := range []struct {
		name     string
		window   bool
		fetched  bool
		wantGone bool
	}{
		{name: "a full check with a completed fetch prunes the gone release", fetched: true, wantGone: true},
		{name: "a quick check prunes nothing", window: true, fetched: true},
		{name: "a pass with no completed fetch prunes nothing"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "seadex-scout.db")
			d := storeDeps(t, path, nil)
			db, err := openStore(t.Context(), &d.schema, d.path, d.open)
			if err != nil {
				t.Fatal(err)
			}
			w := indexer.NewFeedWriter(&indexer.FeedWriterConfig{
				Store:  db.db,
				Tables: db.feed,
				Feed:   &indexer.Feed{},
				Live: func() *indexer.UpstreamConfig {
					c := indexer.UpstreamConfig{NyaaTorznabURL: "http://prowlarr/1/api"}
					return &c
				},
			}, nil, nil)
			stored := []seadex.Entry{gone, listed}
			save := func(entries []seadex.Entry, window, fetched bool) {
				t.Helper()
				build, folded := w.Catalogue, entries
				if window {
					// A quick check folds its window into the stored catalogue.
					build, folded = w.Rebuild, stored
				}
				p, err := build(t.Context(), folded, indexer.FeedInfo{})
				if err != nil {
					t.Fatal(err)
				}
				st := scout.State{Feed: p}
				if fetched {
					st.Catalogue = &scout.CatalogueFetch{Entries: entries, Window: window}
				}
				if err := db.state.Save(t.Context(), &st); err != nil {
					t.Fatal(err)
				}
			}
			if _, err := db.state.Load(t.Context()); err != nil {
				t.Fatal(err)
			}
			save(stored, false, true)
			save([]seadex.Entry{listed}, tc.window, tc.fetched)
			if err := db.db.Close(); err != nil {
				t.Fatal(err)
			}
			ledger := strings.Join(bucketKeys(dumpFile(t, path), "ledger/40"), " ")
			for _, id := range indexer.Identities(&gone.Torrents[0]) {
				if held := strings.Contains(ledger, hex.EncodeToString([]byte(id))); held == tc.wantGone {
					t.Errorf("ledger.feed holds %q = %v, want %v", id, held, !tc.wantGone)
				}
			}
			for _, id := range indexer.Identities(&listed.Torrents[0]) {
				if !strings.Contains(ledger, hex.EncodeToString([]byte(id))) {
					t.Errorf("ledger.feed lost %q, a listed release's key", id)
				}
			}
		})
	}
}
