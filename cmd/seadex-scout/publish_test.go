package main

import (
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"net/http"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/cplieger/animap/mapread"
	sqltest "github.com/cplieger/go/sqlitestore/storetest"
	"github.com/cplieger/seadex-scout/internal/finding"
	"github.com/cplieger/seadex-scout/internal/indexer"
	"github.com/cplieger/seadex-scout/internal/library"
	"github.com/cplieger/seadex-scout/internal/passes"
	"github.com/cplieger/seadex-scout/internal/scout"
	"github.com/cplieger/seadex-scout/internal/seadex"
	"github.com/cplieger/seadex-scout/internal/settings"
	"github.com/cplieger/seadex-scout/internal/store"
	"github.com/cplieger/seadex-scout/internal/store/storetest"
	"github.com/cplieger/seadex-scout/internal/view"
	"github.com/cplieger/seadex-scout/internal/wire"
)

// heldFetches are the fakes a full check with the feed configured calls. A
// request parked at one is a phase boundary whatever order the pass fetches
// in: every fetch before it is done, and none after it has started.
var heldFetches = []string{fakeSeaDex, fakeSonarr, fakeRadarr, fakeAnimap, fakeProwlarr}

// publishedTables are what a cancelled full check leaves as they were: the
// inputs it fetched are dropped, and the view, the feed, both ledgers, health
// and the grabs stand.
var publishedTables = append(slices.Clone(judgedTables), "anilist_memo", "feed_titles", "feed_offers", "health", "grab_attempts")

// publishFixture is skipFixture plus series 3, which SeaDex does not list
// yet.
func publishFixture() libraryFixture {
	f := skipFixture()
	f.copies = append(f.copies, fixtureCopy{ID: 3, Group: otherGroup, Size: gib})
	return f
}

// nextFixture is f after a day of changes: series 2 now holds the best,
// Radarr no longer lists movie 1002, and SeaDex lists series 3, whose new
// release the feed harvests a title for under the stored library's title.
func nextFixture(f *libraryFixture) libraryFixture {
	next := libraryFixture{entries: maps.Clone(f.entries)}
	for _, c := range f.copies {
		switch c.ID {
		case 2:
			c.Group = bestGroup
		case 1002:
			continue
		}
		next.copies = append(next.copies, c)
	}
	next.entries[3] = gib
	return next
}

// TestCancelledFullCheckChangesNothing cancels a full check while it is
// parked at each fetch, and once while its publish runs, and reads the
// store after each.
func TestCancelledFullCheckChangesNothing(t *testing.T) {
	t.Parallel()
	o := harnessOptions{feed: true}
	for _, at := range heldFetches {
		t.Run("parked at "+at, func(t *testing.T) {
			up := newUpstreamFakes(t)
			p := newPassHarness(t, up, o)
			f := publishFixture()
			firstFullCheck(t, p, &f)
			before := p.rows(t, publishedTables...)

			next := nextFixture(&f)
			p.clock.advance(time.Hour)
			next.serve(t, up, p.clock.now())
			ctx, cancel := context.WithCancel(t.Context())
			release, done := p.runHeld(t, ctx, at)
			cancel()
			release()
			<-done
			if after := p.rows(t, publishedTables...); after != before {
				t.Errorf("the cancelled full check changed the store:\n%s", lineDiff(before, after))
			}
		})
	}

	t.Run("a cancel during the publish lets it commit", func(t *testing.T) {
		up := newUpstreamFakes(t)
		p := newPassHarness(t, up, o)
		f := publishFixture()
		firstFullCheck(t, p, &f)

		next := nextFixture(&f)
		p.clock.advance(time.Hour)
		next.serve(t, up, p.clock.now())
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		undo := sqltest.AtCommit(t, p.armed.db, cancel, nil)
		rep := p.run(ctx, passes.KindFull)
		undo()

		if ctx.Err() == nil {
			t.Fatal("the publish's commit was never reached, so nothing cancelled the pass")
		}
		if rep.Failed || rep.Degraded != "" {
			t.Errorf("the full check cancelled in its publish = %+v, want the clean pass it was about to be", rep)
		}
		got := p.copies(t)
		if want := keySet(fixtureKeys(next.copies)); !maps.Equal(keySet(got), want) {
			t.Fatalf("copies = %v, want the cancelled pass's publish %v", slices.Collect(maps.Keys(got)), slices.Collect(maps.Keys(want)))
		}
		for _, c := range next.copies {
			offer, listed := next.entries[c.ID]
			if want := judge(c, offer, listed); got[c.key()].Judged.Verdict != want.verdict {
				t.Errorf("%v = %q, want %q from the publish the cancel did not stop", c.key(), got[c.key()].Judged.Verdict, want.verdict)
			}
		}
	})
}

// fixtureKeys indexes copies by their view key.
func fixtureKeys(copies []fixtureCopy) map[view.Key]fixtureCopy {
	out := make(map[view.Key]fixtureCopy, len(copies))
	for _, c := range copies {
		out[c.key()] = c
	}
	return out
}

// publishRead is one read transaction's view of what a publish writes.
type publishRead struct {
	copies    map[view.Key]view.Copy
	libraries map[string][]int
	catalogue []int
	// rev and head are the store's revision and change sequence.
	rev, head uint64
}

// readPublish reads the revision, the head, every copy, both arrs' library item ids and
// the catalogue's AniList ids in one read transaction.
func (p *passHarness) readPublish(t *testing.T) publishRead {
	t.Helper()
	out := publishRead{copies: map[view.Key]view.Copy{}, libraries: map[string][]int{}}
	err := p.c.db.db.View(t.Context(), func(r *store.ReadTx) error {
		var err error
		out.rev = p.rev(t)
		if out.head, err = r.SeqHead(); err != nil {
			return err
		}
		err = p.deps.schema.view.Each(r, func(k view.Key, c *view.Copy) bool {
			out.copies[k] = *c
			return true
		})
		if err != nil {
			return err
		}
		for _, arr := range []string{library.ArrSonarr, library.ArrRadarr} {
			items, err := p.deps.schema.inputs.Library(r, arr)
			if err != nil {
				return err
			}
			for i := range items {
				out.libraries[arr] = append(out.libraries[arr], items[i].ArrID)
			}
			slices.Sort(out.libraries[arr])
		}
		entries, err := p.deps.schema.inputs.Catalogue(r)
		for i := range entries {
			out.catalogue = append(out.catalogue, entries[i].AniListID)
		}
		slices.Sort(out.catalogue)
		return err
	})
	if err != nil {
		t.Fatalf("reading the publish: %v", err)
	}
	return out
}

// checkOneSeq fails unless every copy row read carries a state_seq at or
// below the head the same read saw, and the copies whose state began after
// floor carry one value.
func checkOneSeq(t *testing.T, label string, r *publishRead, floor uint64) uint64 {
	t.Helper()
	var seq uint64
	for k, c := range r.copies {
		if c.StateSeq > r.head {
			t.Errorf("%s: %v has state_seq %d above the head %d its read saw", label, k, c.StateSeq, r.head)
		}
		if c.StateSeq <= floor {
			continue
		}
		if seq == 0 {
			seq = c.StateSeq
		} else if c.StateSeq != seq {
			t.Errorf("%s: %v has state_seq %d, another copy of the same publish %d", label, k, c.StateSeq, seq)
		}
	}
	return seq
}

// TestOnePublishNeverAMix parks a full check at each fetch and reads the
// store there and after the publish: a parked pass has written nothing,
// and its publish writes its inputs and its judgement as one change.
func TestOnePublishNeverAMix(t *testing.T) {
	t.Parallel()
	for _, at := range heldFetches {
		t.Run("parked at "+at, func(t *testing.T) {
			up := newUpstreamFakes(t)
			p := newPassHarness(t, up, harnessOptions{feed: true})
			f := publishFixture()
			firstFullCheck(t, p, &f)
			prev := p.readPublish(t)
			seq := checkOneSeq(t, "the first publish", &prev, 0)

			next := nextFixture(&f)
			p.clock.advance(time.Hour)
			next.serve(t, up, p.clock.now())
			release, done := p.runHeld(t, t.Context(), at)

			mid := p.readPublish(t)
			if mid.rev != prev.rev {
				t.Errorf("parked at %s: the store moved from rev %d to %d before the publish", at, prev.rev, mid.rev)
			}
			if !reflect.DeepEqual(mid, prev) {
				t.Errorf("parked at %s: the store reads\n %+v\nwant the previous publish whole\n %+v", at, mid, prev)
			}
			checkOneSeq(t, "parked at "+at, &mid, 0)

			release()
			if rep := <-done; rep.Failed || rep.Degraded != "" {
				t.Fatalf("the released full check = %+v, want a clean pass", rep)
			}
			after := p.readPublish(t)
			checkOneSeq(t, "the second publish", &after, seq)
			if want := keySet(fixtureKeys(next.copies)); !maps.Equal(keySet(after.copies), want) {
				t.Fatalf("copies = %v, want the new publish's %v", slices.Collect(maps.Keys(after.copies)), slices.Collect(maps.Keys(want)))
			}
			for _, c := range next.copies {
				offer, listed := next.entries[c.ID]
				if want := judge(c, offer, listed); after.copies[c.key()].Judged.Verdict != want.verdict {
					t.Errorf("%v = %q, want %q judged on the inputs this pass fetched", c.key(), after.copies[c.key()].Judged.Verdict, want.verdict)
				}
			}
			if want := []int{1, 2, 3}; !slices.Equal(after.libraries[library.ArrSonarr], want) {
				t.Errorf("sonarr's library = %v, want %v", after.libraries[library.ArrSonarr], want)
			}
			if want := []int{1001}; !slices.Equal(after.libraries[library.ArrRadarr], want) {
				t.Errorf("radarr's library = %v, want %v", after.libraries[library.ArrRadarr], want)
			}
			if want := slices.Sorted(maps.Keys(next.entries)); !slices.Equal(after.catalogue, want) {
				t.Errorf("catalogue = %v, want %v", after.catalogue, want)
			}

			if after.rev != prev.rev+1 {
				t.Errorf("the publish moved the store from rev %d to %d, want one write of the inputs and what it judged from them", prev.rev, after.rev)
			}
		})
	}
}

// The copies of routedFixture.
var (
	ovaKey        = view.Key{Arr: library.ArrSonarr, AniListID: 5}
	filmKey       = view.Key{Arr: library.ArrRadarr, AniListID: 6}
	filmSeriesKey = view.Key{Arr: library.ArrSonarr, AniListID: 6}
)

// routedFixture serves a special placed on season 0, episode 3 of Sonarr
// series 5, held at revision 2, whose best is a two-file pack for a
// one-episode entry, and a
// film routed both to Radarr movie 6, which holds it, and to season 1 of
// Sonarr series 6, which holds a file of season 2 only.
func routedFixture(t harnessT, up *upstreamFakes, now time.Time) {
	t.Helper()
	ova := mapread.Anime{AniDBID: 5, TVDBID: 500, Last: mapread.Last{Regular: 1}, Episodes: []mapread.Run{
		{Kind: mapread.Regular, Start: 1, End: 1, TVDB: &[]mapread.Target{{Season: 0, Episode: 3}}},
	}}
	film := mapread.Anime{AniDBID: 6, TVDBID: 600, Last: mapread.Last{Regular: 1}, Episodes: []mapread.Run{
		{Kind: mapread.Regular, Start: 1, End: 1, TMDBMovies: []int{60}, TVDB: &[]mapread.Target{{Season: 1, Episode: 1}}},
	}}
	up.setMapping(t, &mapread.Document{Anime: []mapread.Anime{ova, film}, Entries: []mapread.Entry{
		{AniListID: 5, Parts: []mapread.Part{{AniDBID: 5, Kind: mapread.Regular}}},
		{AniListID: 6, Parts: []mapread.Part{{AniDBID: 6, Kind: mapread.Regular}}},
	}})
	pack := []seadex.File{{Name: "[Best] Show OVA - 01.mkv", Length: gib}, {Name: "[Best] Show OVA - 02.mkv", Length: gib}}
	up.setCatalogue(now,
		seadex.Entry{AniListID: 5, Torrents: []seadex.Torrent{{Tracker: "Nyaa", URL: "https://nyaa.si/view/5", IsBest: true, ReleaseGroup: bestGroup, Files: pack}}},
		fixtureEntry(6, gib))
	up.setSeries(
		fakeSeries{Title: "Show", ID: 5, TVDBID: 500, Files: []fakeFile{
			{Path: "Show - S00E03 [Best].mkv", Group: bestGroup, Season: 0, Episodes: []int{3}, Size: gib, Revision: 2},
			{Path: "Show - S01E01 [Best].mkv", Group: bestGroup, Season: 1, Episodes: []int{1}, Size: gib},
		}},
		fakeSeries{Title: "Film Series", ID: 6, TVDBID: 600, Files: []fakeFile{
			{Path: "Film Series - S02E01 [Best].mkv", Group: bestGroup, Season: 2, Episodes: []int{1}, Size: gib},
		}},
	)
	f := fixtureCopy{ID: 6, Group: bestGroup, Size: gib}.file()
	up.setMovies(fakeMovie{File: &f, Title: "Film", ID: 6, TMDBID: 60})
}

// skipsAnArr reports whether rep's pass left an arr as last read, which a SeaDex list
// that could not be fetched hides.
func skipsAnArr(rep *scout.Report) bool { return strings.HasPrefix(rep.Degraded, "walk-") }

// runFull runs a full check that must skip no arr, then steps the clock an
// hour.
func (p *passHarness) runFull(t harnessT, label string) {
	t.Helper()
	if rep := p.run(t.Context(), passes.KindFull); rep.Failed || skipsAnArr(&rep) {
		t.Fatalf("%s = %+v, want a clean pass", label, rep)
	}
	p.clock.advance(time.Hour)
}

// TestAScopeSaveMovesTheOfferings: a save that turns the Nyaa scope off
// beside a live AnimeBytes scope queues a re-evaluate, which takes its
// offerings from every stored copy, and one that turns it on again queues
// one that brings them back. A save that only moves the scope's URL queues
// none.
func TestAScopeSaveMovesTheOfferings(t *testing.T) {
	t.Parallel()
	up := newUpstreamFakes(t)
	p := newPassHarness(t, up, harnessOptions{feed: true, abFeed: true})
	routedFixture(t, up, p.clock.now())
	p.runFull(t, "the first full check")
	p.runFull(t, "the second full check")
	offered := func() (n int) {
		for _, c := range p.copies(t) {
			n += len(c.Judged.Feed)
		}
		return n
	}
	before := offered()
	if before == 0 {
		t.Fatal("no copy shows an offering with the scope on, so the save has nothing to take away")
	}
	p.c.ex = p.liveExecutor(t)
	save := func(url string) {
		p.saveSettings(t, &settings.Indexer{NyaaTorznabURL: settings.TorznabAddress(url), ABTorznabURL: settings.TorznabAddress(up.prowlarr.URL + "/2/api")})
	}
	reevaluates := 0
	wait := func() {
		reevaluates++
		p.waitRuns(t, func(runs []passes.Record) bool {
			n := 0
			for _, r := range runs {
				if r.Kind == passes.KindReevaluate && !r.At.IsZero() {
					n++
				}
			}
			return n == reevaluates
		})
	}

	save(up.prowlarr.URL + "/3/api")
	if w := p.c.ex.Work(); w.Running != nil || len(w.Queued) != 0 {
		t.Errorf("the executor's work after a moved URL = %+v, want none", w)
	}
	save("")
	wait()
	if got := offered(); got != 0 {
		t.Errorf("the copies show %d offerings with the scope off, want none", got)
	}
	save(up.prowlarr.URL + "/1/api")
	wait()
	if got := offered(); got != before {
		t.Errorf("the copies show %d offerings with the scope on again, want the %d of before", got, before)
	}
}

// TestCopyReadsTakeTheFeedOffering runs full checks over routedFixture with
// the feed configured: every read of a copy renders each release its entry
// lists from the release's feed_offers row for the copy's arr, so a copy
// keeps its offering across a reopen and a pass that does not rebuild the
// feed, and a feed pass that moves an offering moves it for every copy
// naming the release without rewriting the copy's row.
func TestCopyReadsTakeTheFeedOffering(t *testing.T) {
	t.Parallel()
	up := newUpstreamFakes(t)
	o := harnessOptions{feed: true}
	p := newPassHarness(t, up, o)
	routedFixture(t, up, p.clock.now())
	p.runFull(t, "the full check")
	got := p.copies(t)

	// A two-file pack is not the one-episode entry alone, so Sonarr is offered
	// it under the show's name with no episode.
	wantOVA := []view.FeedOffering{{
		Release: finding.ReleaseIdentity("", "https://nyaa.si/view/5"), Title: "Show [Best]", Item: "nyaa:5", Category: 5070,
	}}
	if c := got[ovaKey]; !reflect.DeepEqual(c.Judged.Feed, wantOVA) {
		t.Errorf("%v feed = %+v, want %+v", ovaKey, c.Judged.Feed, wantOVA)
	}
	// A film reaches Radarr in the Movies category.
	film := got[filmKey].Judged.Feed
	if len(film) != 1 || film[0].Release != finding.ReleaseIdentity("", "https://nyaa.si/view/6") ||
		film[0].Withheld != "" || film[0].Title == "" || film[0].Category != 2000 {
		t.Errorf("%v feed = %+v, want its one release offered with a title in category 2000", filmKey, film)
	}

	p.reopen(t, o)
	reopened := p.copies(t)
	for _, k := range []view.Key{ovaKey, filmKey} {
		if !reflect.DeepEqual(reopened[k].Judged.Feed, got[k].Judged.Feed) {
			t.Errorf("%v feed after a reopen = %+v, want %+v", k, reopened[k].Judged.Feed, got[k].Judged.Feed)
		}
	}

	// A failed SeaDex fetch re-judges against the stored catalogue and leaves
	// the feed as served.
	up.failLists(http.StatusServiceUnavailable, 0, 0)
	p.runFull(t, "the full check with SeaDex down")
	up.failLists(0, 0, 0)
	stale := p.copies(t)
	for _, k := range []view.Key{ovaKey, filmKey} {
		if stale[k].Judged.StaleInputs == 0 {
			t.Fatalf("%v was not re-judged by the stale full check", k)
		}
		if !reflect.DeepEqual(stale[k].Judged.Feed, got[k].Judged.Feed) {
			t.Errorf("%v feed after a pass that kept the feed = %+v, want %+v", k, stale[k].Judged.Feed, got[k].Judged.Feed)
		}
	}

	t.Run("a search-only release's new Sonarr title reaches the copy of a skipped Sonarr", func(t *testing.T) {
		p, owner := searchOnlyOVA(t)
		before := entryCopy(t, p, owner, ovaKey)
		up := p.up
		up.editEntry(5, p.clock.now(), toOneFilePack)
		up.failLists(0, http.StatusServiceUnavailable, 0)
		if rep := p.run(t.Context(), passes.KindFull); rep.Failed || rep.Degraded != "walk-failed" {
			t.Fatalf("the full check with Sonarr down = %+v, want a pass that skips Sonarr", rep)
		}
		after := entryCopy(t, p, owner, ovaKey)
		wantOfferedToSonarr(t, after, before)
		if after.Version != before.Version {
			t.Errorf("%v version = %d after the feed pass, want its unchanged %d: no copy row is rewritten for an offering", ovaKey, after.Version, before.Version)
		}
	})

	t.Run("a kept copy shows the latest offering", func(t *testing.T) {
		p, owner := searchOnlyOVA(t)
		up := p.up
		up.failEpisodes(http.StatusServiceUnavailable, 5)
		if rep := p.run(t.Context(), passes.KindFull); rep.Failed {
			t.Fatalf("the full check with series 5's files failing = %+v, want a pass", rep)
		}
		before := entryCopy(t, p, owner, ovaKey)
		if before.Shape != wire.ShapeKept {
			t.Fatalf("%v after its files failed = %s, want kept", ovaKey, before.Shape)
		}
		up.editEntry(5, p.clock.now(), toOneFilePack)
		if rep := p.run(t.Context(), passes.KindFull); rep.Failed {
			t.Fatalf("the full check that moves the Sonarr title = %+v, want a pass", rep)
		}
		after := entryCopy(t, p, owner, ovaKey)
		if after.Shape != wire.ShapeKept {
			t.Fatalf("%v = %s, want still kept", ovaKey, after.Shape)
		}
		wantOfferedToSonarr(t, after, before)
		if after.Version != before.Version {
			t.Errorf("kept %v version = %d after the feed pass, want its unchanged %d", ovaKey, after.Version, before.Version)
		}
	})

	t.Run("a full check without SeaDex offers the stored catalogue's releases", func(t *testing.T) {
		up := newUpstreamFakes(t)
		p := newPassHarness(t, up, harnessOptions{})
		routedFixture(t, up, p.clock.now())
		p.runFull(t, "the first full check with no feed")
		p.reopen(t, o)
		up.failLists(http.StatusServiceUnavailable, 0, 0)
		p.runFull(t, "the full check with SeaDex down")
		c := entryCopy(t, p, p.ownerSession(t, time.Now()), filmKey)
		if c.StaleInputs == nil || len(c.Releases) != 1 {
			t.Errorf("%v releases = %+v (stale at %v), want a stale re-judge offering one", filmKey, c.Releases, c.StaleInputs)
		}
	})

	t.Run("a release no feed pass decided shows no offering", func(t *testing.T) {
		up := newUpstreamFakes(t)
		p := newPassHarness(t, up, harnessOptions{})
		routedFixture(t, up, p.clock.now())
		p.runFull(t, "the first full check with no feed")
		// The check ran with every scope off, which offers nothing, and no pass
		// has run since the feed was configured.
		p.reopen(t, o)
		owner := p.ownerSession(t, time.Now())
		for _, k := range []view.Key{ovaKey, filmKey} {
			c := entryCopy(t, p, owner, k)
			if len(c.Releases) != 0 {
				t.Errorf("%v releases = %+v, want none", k, c.Releases)
			}
		}
	})

	t.Run("a quick check", func(t *testing.T) {
		up := newUpstreamFakes(t)
		o := harnessOptions{feed: true, feedExcludeTags: []string{"broken"}}
		p := newPassHarness(t, up, o)
		routedFixture(t, up, p.clock.now())
		p.runFull(t, "the first full check")
		p.runFull(t, "the second full check")
		before := p.copies(t)
		// Three days on, only the special's entry is in the quick check's
		// window, which reaches the last full check, and its release now carries a
		// tag the feed excludes.
		p.clock.advance(36 * time.Hour)
		if rep := p.run(t.Context(), passes.KindQuick); rep.Failed { // it keeps the stored list whole for the next one
			t.Fatalf("the first quick check = %+v, want a clean pass", rep)
		}
		p.clock.advance(36 * time.Hour)
		up.editEntry(5, p.clock.now(), func(e *seadex.Entry) { e.Torrents[0].Tags = []string{"Broken"} })
		if rep := p.run(t.Context(), passes.KindQuick); rep.Failed {
			t.Fatalf("the quick check = %+v, want a clean pass", rep)
		}
		after := p.copies(t)
		want := []view.FeedOffering{{Release: finding.ReleaseIdentity("", "https://nyaa.si/view/5"), Withheld: string(indexer.WithheldFiltered), Item: "nyaa:5"}}
		if !reflect.DeepEqual(after[ovaKey].Judged.Feed, want) {
			t.Errorf("%v feed after the quick check = %+v, want %+v", ovaKey, after[ovaKey].Judged.Feed, want)
		}
		if len(before[filmKey].Judged.Feed) == 0 || !reflect.DeepEqual(after[filmKey].Judged.Feed, before[filmKey].Judged.Feed) {
			t.Errorf("%v feed outside the window = %+v, want its own %+v", filmKey, after[filmKey].Judged.Feed, before[filmKey].Judged.Feed)
		}
	})

	t.Run("no feed configured", func(t *testing.T) {
		up := newUpstreamFakes(t)
		p := newPassHarness(t, up, harnessOptions{})
		routedFixture(t, up, p.clock.now())
		p.runFull(t, "the first full check")
		p.runFull(t, "the second full check")
		for k, c := range p.copies(t) {
			if c.Judged.Feed != nil {
				t.Errorf("%v feed = %+v with no feed configured, want none", k, c.Judged.Feed)
			}
		}
	})
}

// searchOnlyOVA is routedFixture with the feed configured past the journal
// age, so the special's release has no feed_items row and is offered on
// search only, with no episode in its title; it returns the harness
// and the owner's session.
func searchOnlyOVA(t *testing.T) (*passHarness, credential) {
	t.Helper()
	up := newUpstreamFakes(t)
	p := newPassHarness(t, up, harnessOptions{feed: true})
	routedFixture(t, up, p.clock.now())
	p.runFull(t, "the first full check")
	p.runFull(t, "the second full check")
	p.clock.advance(15 * 24 * time.Hour)
	p.runFull(t, "the full check past the journal age")
	owner := p.ownerSession(t, time.Now())
	var served wire.Releases
	p.readAPI(t, owner, "/api/releases", &served)
	if len(served.Items) != 0 {
		t.Fatalf("the feed past the journal age serves %+v, want no item", served.Items)
	}
	c := entryCopy(t, p, owner, ovaKey)
	want := []wire.CopyRelease{{ReleaseKey: finding.ReleaseIdentity("", "https://nyaa.si/view/5"), Title: "Show [Best]", Category: 5070}}
	if !reflect.DeepEqual(c.Releases, want) {
		t.Fatalf("%v releases on search only = %+v, want %+v", ovaKey, c.Releases, want)
	}
	return p, owner
}

// entryCopy is k's copy in GET /api/entries/{al_id} as owner.
func entryCopy(t *testing.T, p *passHarness, owner credential, k view.Key) wire.Copy {
	t.Helper()
	target := fmt.Sprintf("/api/entries/%d", k.AniListID)
	e := decodeAnswer[wire.Entry](t, "GET "+target, p.call(t, owner, http.MethodGet, target, nil), http.StatusOK)
	for _, c := range e.Copies {
		if string(c.Arr) == k.Arr {
			return c
		}
	}
	t.Fatalf("GET %s holds no %s copy: %+v", target, k.Arr, e.Copies)
	return wire.Copy{}
}

// toOneFilePack makes the special's best a one-file pack of the same size,
// so the pass moves its title in Sonarr and no field of the judged copy.
func toOneFilePack(e *seadex.Entry) {
	e.Torrents[0].Files = []seadex.File{{Name: "[Best] Show OVA - 01.mkv", Length: 2 * gib}}
}

// wantOfferedToSonarr checks that the one-file pack, now the entry alone,
// reaches Sonarr under the title that names its special.
func wantOfferedToSonarr(t *testing.T, after, before wire.Copy) {
	t.Helper()
	if len(after.Releases) != 1 || after.Releases[0].Withheld != "" || after.Releases[0].Title == before.Releases[0].Title || after.Releases[0].Category != 5070 {
		t.Errorf("%v releases = %+v after the feed pass, want its special named in category 5070 (was %+v)", ovaKey, after.Releases, before.Releases)
	}
}

// TestPublishRecordsWhatACopyHolds runs a full check over routedFixture:
// the special's copy holds its one placed episode, a 1 GiB file at revision
// 2, beside the series' one special, and the film's holds one 1 GiB file
// and no episode.
func TestPublishRecordsWhatACopyHolds(t *testing.T) {
	t.Parallel()
	up := newUpstreamFakes(t)
	p := newPassHarness(t, up, harnessOptions{})
	routedFixture(t, up, p.clock.now())
	p.runFull(t, "the full check")
	got := p.copies(t)
	for _, tc := range []struct {
		want view.Holds
		key  view.Key
	}{
		{key: ovaKey, want: view.Holds{
			Revision: "v2", Groups: []string{"best"}, Bytes: gib + 1, BytesKnown: true, Episodes: 1, EpisodesKnown: true, Specials: 1, SpecialsKnown: true,
		}},
		{key: filmKey, want: view.Holds{Revision: "v1", Groups: []string{"best"}, Bytes: gib + 1, BytesKnown: true}},
	} {
		h := got[tc.key].Judged.Holds
		if !reflect.DeepEqual(h, tc.want) {
			gotJSON, _ := json.Marshal(h)
			wantJSON, _ := json.Marshal(tc.want)
			t.Errorf("%v holds %s, want %s", tc.key, gotJSON, wantJSON)
		}
	}
}

// TestPublishWritesHiddenCopies runs full checks over routedFixture: the
// film's Sonarr copy, which holds no file the film is placed on, is hidden
// as other_copy_judged, and the special turns hidden as specials_off once
// specials are excluded, each with no judged body.
func TestPublishWritesHiddenCopies(t *testing.T) {
	t.Parallel()
	up := newUpstreamFakes(t)
	p := newPassHarness(t, up, harnessOptions{})
	routedFixture(t, up, p.clock.now())
	p.runFull(t, "the first full check")
	first := p.copies(t)
	if c := first[filmSeriesKey]; c.Shape != view.ShapeHidden || c.HiddenReason != "other_copy_judged" ||
		c.LastChange != view.ChangeAdded || !reflect.DeepEqual(c.Judged, view.Judged{}) {
		t.Errorf("%v = %s %q, %q, judged %+v; want hidden other_copy_judged, added, with no judged body", filmSeriesKey, c.Shape, c.HiddenReason, c.LastChange, c.Judged)
	}
	if c := first[ovaKey]; c.Shape != view.ShapeJudged {
		t.Fatalf("%v = %s, want judged while specials are included", ovaKey, c.Shape)
	}

	at := p.clock.now()
	p.reopen(t, harnessOptions{excludeSpecials: true})
	p.runFull(t, "the full check with specials excluded")
	got := p.copies(t)
	if c := got[ovaKey]; c.Shape != view.ShapeHidden || c.HiddenReason != "specials_off" ||
		c.LastChange != view.ChangeHidden || !c.StateSince.Equal(at) || !reflect.DeepEqual(c.Judged, view.Judged{}) {
		t.Errorf("%v = %s %q, %q since %v, judged %+v; want hidden specials_off, hidden since %v, with no judged body",
			ovaKey, c.Shape, c.HiddenReason, c.LastChange, c.StateSince, c.Judged, at)
	}
	if !reflect.DeepEqual(got[filmSeriesKey], first[filmSeriesKey]) {
		t.Errorf("%v moved across a pass that judged it the same:\n got %+v\nwant %+v", filmSeriesKey, got[filmSeriesKey], first[filmSeriesKey])
	}
}

// TestPublishWritesViewMeta: the first publish records the build that
// judged the view, and a restate leaves the row as it was.
func TestPublishWritesViewMeta(t *testing.T) {
	t.Parallel()
	up := newUpstreamFakes(t)
	p := newPassHarness(t, up, harnessOptions{})
	f := skipFixture()
	firstFullCheck(t, p, &f)
	meta := func() view.Meta {
		var m view.Meta
		p.read(t, func(r *store.ReadTx) (err error) { m, err = p.deps.schema.view.Meta(r); return err })
		return m
	}
	first := meta()
	if first.Build != p.deps.open.Build || first.Build == "" {
		t.Fatalf("view_meta build = %q, want the store's build %q", first.Build, p.deps.open.Build)
	}
	before := p.rows(t, "view_inputs")
	p.runFull(t, "the restate")
	if got := meta(); !reflect.DeepEqual(got, first) {
		t.Errorf("view_meta after a restate = %+v, want %+v", got, first)
	}
	if after := p.rows(t, "view_inputs"); after != before {
		t.Errorf("the restate wrote the row:\n%s", lineDiff(before, after))
	}
}

// TestQuickCheckRetriesTheFirstFullCheck: a first full check that cannot
// fetch SeaDex establishes nothing, so the next quick check runs a full
// check, which publishes; and after the bounded retries spend themselves,
// quick checks stop running full checks.
func TestQuickCheckRetriesTheFirstFullCheck(t *testing.T) {
	t.Parallel()
	t.Run("the retry publishes", func(t *testing.T) {
		up := newUpstreamFakes(t)
		p := newPassHarness(t, up, harnessOptions{})
		f := skipFixture()
		f.serve(t, up, p.clock.now())
		up.failLists(http.StatusServiceUnavailable, 0, 0)
		p.run(t.Context(), passes.KindFull)
		if got := p.copies(t); len(got) != 0 {
			t.Fatalf("the full check with SeaDex down and no stored catalogue judged %v, want nothing", got)
		}
		up.failLists(0, 0, 0)
		p.clock.advance(time.Hour)
		p.run(t.Context(), passes.KindQuick)
		if got := p.copies(t); len(got) != len(f.copies) {
			t.Errorf("the quick check after it judged %d copies, want the full check's %d", len(got), len(f.copies))
		}
	})
	t.Run("the retries are bounded", func(t *testing.T) {
		up := newUpstreamFakes(t)
		p := newPassHarness(t, up, harnessOptions{})
		f := skipFixture()
		f.serve(t, up, p.clock.now())
		up.failLists(http.StatusServiceUnavailable, 0, 0)
		p.run(t.Context(), passes.KindFull)
		for range firstCheckRetries - 1 {
			p.clock.advance(time.Hour)
			p.run(t.Context(), passes.KindQuick)
		}
		up.failLists(0, 0, 0)
		p.clock.advance(time.Hour)
		p.run(t.Context(), passes.KindQuick)
		if got := p.copies(t); len(got) != 0 {
			t.Errorf("a quick check after %d failed full checks judged %v, want it to run no full check", firstCheckRetries, got)
		}
	})
}

// TestReevaluateRebuildsTheFeedFromStoredInputs runs a re-evaluate after
// the stored catalogue stopped listing an entry the feed curates and tagged
// another's release with a tag the feed excludes: it asks Prowlarr nothing,
// both entries leave the feed's curation set (an RSS item stays on its
// stored render, as after any full check), and the tagged copy's row is
// offered as the rebuilt feed decides.
func TestReevaluateRebuildsTheFeedFromStoredInputs(t *testing.T) {
	t.Parallel()
	up := newUpstreamFakes(t)
	o := harnessOptions{feed: true, feedExcludeTags: []string{"broken"}}
	p := newPassHarness(t, up, o)
	// Series 3 is listed a pass before SeaDex lists it, so the feed has its
	// title to harvest under.
	f := publishFixture()
	firstFullCheck(t, p, &f)
	p.clock.advance(time.Hour)
	f.entries[3] = gib
	f.serve(t, up, p.clock.now())
	p.runFull(t, "the second full check")
	if n := storetest.Count(t, p.c.db.db, "feed_owners", ""); n != 5 {
		t.Fatalf("the feed curates the releases of %d entries, want the catalogue's 5", n)
	}

	p.reopen(t, o)
	before := p.copies(t)
	var entries []seadex.Entry
	for _, id := range []int{1, 2, 1001, 1002} {
		entries = append(entries, fixtureEntry(id, gib))
	}
	entries[0].Torrents[0].Tags = []string{"Broken"}
	p.write(t, func(tx *store.Tx) error { return p.deps.schema.inputs.ReplaceCatalogue(tx, entries, p.clock.now()) })
	reached, release := up.hold(fakeProwlarr)
	defer release()
	done := make(chan scout.Report, 1)
	go func() { done <- p.run(t.Context(), passes.KindReevaluate) }()
	select {
	case <-reached:
		release()
		<-done
		t.Fatal("the re-evaluate asked Prowlarr")
	case rep := <-done:
		if rep.Failed {
			t.Fatalf("the re-evaluate = %+v, want a clean pass", rep)
		}
	case <-time.After(time.Minute):
		t.Fatal("the re-evaluate did not finish within a minute")
	}
	after := p.copies(t)
	// The stored catalogue lists 4 entries, and the feed excludes series 1's
	// one release.
	if n := storetest.Count(t, p.c.db.db, "feed_owners", ""); n != 3 {
		t.Errorf("the feed curates the releases of %d entries after the re-evaluate, want 3", n)
	}
	// Series 1's release turned Broken in the stored catalogue, so the copy
	// row takes the offering the rebuilt feed decides; series 2's stands.
	tagged, untouched := view.Key{Arr: library.ArrSonarr, AniListID: 1}, view.Key{Arr: library.ArrSonarr, AniListID: 2}
	want := []view.FeedOffering{{Release: finding.ReleaseIdentity("", "https://nyaa.si/view/1"), Withheld: string(indexer.WithheldFiltered), Item: "nyaa:1"}}
	if f := before[tagged].Judged.Feed; len(f) != 1 || f[0].Withheld != "" {
		t.Fatalf("%v feed before the re-evaluate = %+v, want its release offered", tagged, f)
	}
	if !reflect.DeepEqual(after[tagged].Judged.Feed, want) {
		t.Errorf("%v feed after the re-evaluate = %+v, want %+v", tagged, after[tagged].Judged.Feed, want)
	}
	if len(before[untouched].Judged.Feed) == 0 || !reflect.DeepEqual(after[untouched].Judged.Feed, before[untouched].Judged.Feed) {
		t.Errorf("%v feed after the re-evaluate = %+v, want its own %+v", untouched, after[untouched].Judged.Feed, before[untouched].Judged.Feed)
	}
}
