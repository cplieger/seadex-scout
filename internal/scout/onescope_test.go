package scout

import (
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/cplieger/seadex-scout/internal/mapping"
	"github.com/cplieger/seadex-scout/internal/passes"
	"github.com/cplieger/seadex-scout/internal/seadex"
	"github.com/cplieger/seadex-scout/internal/view"
)

func TestTickBeforeTheFirstStoredCatalogueLeavesTheFeed(t *testing.T) {
	sea := &fakeSeaDex{entries: seadexFrierenEntry(), windowEntries: []seadex.Entry{windowEntry(1001, 501)}}
	feed := &fakeFeed{}
	s, _ := newTickScout(scoutTestLogger(), sea, feed, 96)
	// A full check that stored no catalogue still opens the tick's gate.
	s.ready = true
	s.Run(t.Context(), passes.Request{Kind: passes.KindQuick})
	if _, window := countWindowModes(sea); window != 1 {
		t.Fatalf("window fetches = %d, want the quick check to fetch its window", window)
	}
	if feed.calls+feed.rebuildCalls+feed.advanceCalls != 0 {
		t.Errorf("feed passes = catalogue %d, rebuild %d, window %d; want none before a catalogue is stored",
			feed.calls, feed.rebuildCalls, feed.advanceCalls)
	}
}

// TestEntryPassesGiveTheFullCheckFeedAnswer: an entry pass over sharedCopy's
// entry re-renders frierenAlt, which Frieren's entry, outside the pass's ids,
// lists too; the next full check, fetching nothing new, then writes no feed
// row and changes neither copy's offering.
func TestEntryPassesGiveTheFullCheckFeedAnswer(t *testing.T) {
	entryPasses := map[string]func(f *verifyFixture, t *testing.T){
		"the entry re-check": func(f *verifyFixture, t *testing.T) {
			if out := f.recheck(t, sharedCopy.AniListID); out.Failed {
				t.Fatalf("the entry re-check = %+v, want it published", out)
			}
		},
	}
	for name, run := range entryPasses {
		t.Run(name, func(t *testing.T) {
			f := newVerifyFixtureWith(t, verifyOptions{feed: true, shared: true})
			f.arr.series[1].Title = "Another Name"
			run(f, t)
			before := map[view.Key]*view.FeedOffering{}
			for _, k := range []view.Key{frierenCopy, sharedCopy} {
				before[k] = f.offering(t, k, &frierenAlt)
			}
			rev := revHead(t, f.st)
			if !timerPass(t.Context(), f.scout) {
				t.Fatal("the full check failed")
			}
			if items, owners := feedSubjects(t, f.st, rev); len(items)+len(owners) != 0 {
				t.Errorf("the full check after %s wrote feed.items %q and feed.owners %v, want none", name, items, owners)
			}
			for k, want := range before {
				if got := f.offering(t, k, &frierenAlt); !reflect.DeepEqual(got, want) {
					t.Errorf("copy %v's offering of frierenAlt = %+v after the full check, want %s's %+v", k, got, name, want)
				}
			}
		})
	}

	t.Run("the override preview", func(t *testing.T) {
		// Frieren's entry, outside the preview's id, tags the shared release
		// with an excluded tag, so only a feed pass that reads every stored
		// entry withholds it from sharedCopy's offering as the full check does.
		f := newVerifyFixtureWith(t, verifyOptions{feed: true, shared: true, excludeBroken: true})
		for i := range f.sd.entries {
			if f.sd.entries[i].AniListID != frierenCopy.AniListID {
				continue
			}
			f.sd.entries[i].Torrents = slices.Clone(f.sd.entries[i].Torrents)
			for j := range f.sd.entries[i].Torrents {
				if tr := &f.sd.entries[i].Torrents[j]; tr.URL == frierenAlt.URL {
					tr.Tags = []string{"Broken"}
				}
			}
		}
		if out := f.scout.Run(t.Context(), passes.Request{Kind: passes.KindFull}); out.Failed {
			t.Fatalf("the full check = %+v, want it published", out)
		}
		stored, _ := f.copyOf(t, sharedCopy)
		draft := &mapping.Record{AniListID: sharedCopy.AniListID, TvdbID: 456, SeasonKind: mapping.SeasonPresent, SeasonTvdb: 1}
		before := f.preview(t, draft).Before[sharedCopy]
		byRelease := func(rels []view.FeedRelease) []view.FeedRelease {
			return slices.SortedFunc(slices.Values(rels), func(a, b view.FeedRelease) int { return strings.Compare(a.Release, b.Release) })
		}
		if got, want := byRelease(before.Judged.Releases), byRelease(stored.Judged.Releases); !reflect.DeepEqual(got, want) {
			t.Errorf("the preview's releases = %+v, want the full check's %+v", got, want)
		}
	})
}
