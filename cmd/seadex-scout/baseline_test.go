package main

import (
	"maps"
	"slices"
	"testing"
	"time"

	"github.com/cplieger/seadex-scout/internal/indexer"
	"github.com/cplieger/seadex-scout/internal/passes"
	"github.com/cplieger/seadex-scout/internal/scout"
	"github.com/cplieger/seadex-scout/internal/seadex"
	"github.com/cplieger/seadex-scout/internal/store"
	"github.com/cplieger/seadex-scout/internal/store/storetest"
	"github.com/cplieger/seadex-scout/internal/wire"
)

// nyaaOn is a live Indexer configuration with only the Nyaa scope on.
func nyaaOn() *indexer.UpstreamConfig {
	return &indexer.UpstreamConfig{NyaaTorznabURL: "http://prowlarr/1/api"}
}

// publishFeed runs one catalogue pass of the feed over entries and writes it
// in its own publish transaction.
func publishFeed(t *testing.T, st *store.Store, ss storeSchema, entries []seadex.Entry, info indexer.FeedInfo) {
	t.Helper()
	w := indexer.NewFeedWriter(&indexer.FeedWriterConfig{
		Store:  st,
		Tables: ss.feed,
		Feed:   &indexer.Feed{},
		Live:   nyaaOn,
	}, nil, nil)
	info.Switches = nyaaOn().Switches()
	p, err := w.Catalogue(t.Context(), entries, info)
	if err != nil {
		t.Fatalf("build the feed pass: %v", err)
	}
	storetest.Write(t, st, func(tx *store.Tx) error { return p.Write(tx, nil) })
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
		ss, st := newStoreSchema(time.Now), storetest.Open(t)
		current := []seadex.Entry{feedRelease(1, "1"), feedRelease(2, "2")}
		publishFeed(t, st, ss, current, indexer.FeedInfo{})
		publishFeed(t, st, ss, append(current, feedRelease(3, "3")), indexer.FeedInfo{})
		for i := range current {
			for _, id := range indexer.Identities(&current[i].Torrents[0]) {
				if storetest.Count(t, st, "feed_ledger", "identity = ? and forfeited", id) != 1 {
					t.Errorf("the ledger holds no forfeit of %q", id)
				}
			}
		}
		if all, third := storetest.Count(t, st, "feed_items", ""), storetest.Count(t, st, "feed_items", "item = 'nyaa:3'"); all != 1 || third != 1 {
			t.Errorf("the feed holds %d items, %d of them nyaa:3; want only the release curated after the baseline", all, third)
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
				firing[findingKey(k)] = true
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
		forfeited := map[string]bool{}
		var announced []int64
		for k, rows := range p.alertRows(t) {
			for _, r := range rows {
				switch {
				case r.Forfeited && r.AnnouncedAt == 0:
					forfeited[findingKey(k)] = true
				case findingKey(k) == "sonarr/1" && !r.Forfeited:
					announced = append(announced, r.AnnouncedAt)
				default:
					t.Errorf("alert ledger row %+v, want a forfeit with no announcement, or series 1's new finding", r)
				}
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

// testFirstBootWatch makes the arr watch's first round over a store with no
// full check: each arr is asked for its last week, every grab in it is known,
// and nothing of it is stored as a grab of the app's own.
func testFirstBootWatch(t *testing.T) {
	up := newUpstreamFakes(t)
	p := newPassHarness(t, up, harnessOptions{})
	f := skipFixture()
	f.serve(t, up, p.clock.now())
	read := p.clock.now()
	week := read.Add(-7 * 24 * time.Hour)
	grab := func(id int, at time.Time, name string, item int) fakeHistory {
		return fakeHistory{Date: at, Event: "grabbed", DownloadID: name, Title: name, GUID: "https://tracker.example/" + name, Source: "Rss", ID: id, Item: item}
	}
	up.setReads(fakeSonarr, nil, grab(1, week.Add(-time.Minute), "OLD", 1), grab(2, week.Add(time.Minute), "EDGE", 1), grab(3, read.Add(-time.Hour), "RECENT", 2))
	up.setReads(fakeRadarr, nil, grab(1, read.Add(-3*24*time.Hour), "FILM", 1001))
	p.watchRound(t)

	asked := map[string]string{}
	for _, rd := range up.answeredWatchReads() {
		if rd.Path == "/history/since" {
			asked[rd.Arr] = rd.Date
		}
	}
	for _, arr := range []string{fakeSonarr, fakeRadarr} {
		if at, err := time.Parse(time.RFC3339, asked[arr]); err != nil || !at.Equal(week.Add(-time.Second)) { // arrapi asks a second early and leaves out what is before
			t.Errorf("%s's first history read asked from %q, want a second before the week that ends with the read, %s", arr, asked[arr], week.Format(time.RFC3339))
		}
	}
	var got []string
	for _, g := range p.grabs(t) {
		got = append(got, g.Copy.Arr+"/"+g.Title)
	}
	slices.Sort(got)
	if want := []string{"radarr/FILM", "sonarr/EDGE", "sonarr/RECENT"}; !slices.Equal(got, want) {
		t.Errorf("the grabs after the first round = %v, want every one of the week, %v", got, want)
	}
	if n := len(p.attempts(t)); n != 0 {
		t.Errorf("%d grab attempts are stored, want none: the app sent no grab", n)
	}
}

// alerted reports whether a copy judged action holds a release finding
// under the firing rule.
func alerted(action string) bool {
	switch wire.Action(action) {
	case wire.ActionBetterRelease, wire.ActionNewerRevision, wire.ActionMixedGroupManual:
		return true
	case wire.ActionUnverifiable, wire.ActionIncomplete, wire.ActionTheoreticalBest, wire.ActionNoneAtBest, wire.ActionNoneFiltered, wire.ActionNoneUnobtainable, wire.ActionNoneNotJudged:
	}
	return false
}

// TestStateSavePrunesTheFeedLedgerByTheFullCheck pins the one prune rule at
// the save that publishes the feed: only a full check whose SeaDex fetch
// completed deletes the ledger keys of a release that fetch no longer
// lists; a quick check's window and a pass with no completed fetch prune
// nothing.
func TestStateSavePrunesTheFeedLedgerByTheFullCheck(t *testing.T) {
	t.Parallel()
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
			d := storeDeps(t, t.TempDir(), nil)
			db, err := openStore(t.Context(), &d.schema, d.dir, d.open)
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = db.Close() })
			w := indexer.NewFeedWriter(&indexer.FeedWriterConfig{
				Store: db.db, Tables: d.schema.feed, Feed: &indexer.Feed{}, Live: nyaaOn,
			}, nil, nil)
			stored := []seadex.Entry{gone, listed}
			save := func(entries []seadex.Entry, window, fetched bool) {
				t.Helper()
				build, folded := w.Catalogue, entries
				if window {
					// A quick check folds its window into the stored catalogue.
					build, folded = w.Rebuild, stored
				}
				p, err := build(t.Context(), folded, indexer.FeedInfo{Switches: nyaaOn().Switches()})
				if err != nil {
					t.Fatal(err)
				}
				loaded, err := db.state.Load(t.Context())
				if err != nil {
					t.Fatal(err)
				}
				st := scout.State{Feed: p, Policy: loaded.Policy}
				if fetched {
					st.Catalogue = &scout.CatalogueFetch{Entries: entries, Window: window}
				}
				if err := db.state.Save(t.Context(), &st); err != nil {
					t.Fatal(err)
				}
			}
			save(stored, false, true)
			save([]seadex.Entry{listed}, tc.window, tc.fetched)
			held := func(id string) bool { return storetest.Count(t, db.db, "feed_ledger", "identity = ?", id) == 1 }
			for _, id := range indexer.Identities(&gone.Torrents[0]) {
				if held(id) == tc.wantGone {
					t.Errorf("the ledger holds %q = %v, want %v", id, held(id), !tc.wantGone)
				}
			}
			for _, id := range indexer.Identities(&listed.Torrents[0]) {
				if !held(id) {
					t.Errorf("the ledger lost %q, a listed release's key", id)
				}
			}
		})
	}
}
