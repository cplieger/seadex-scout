package scout

import (
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/cplieger/seadex-scout/internal/finding"
	"github.com/cplieger/seadex-scout/internal/library"
	"github.com/cplieger/seadex-scout/internal/passes"
	"github.com/cplieger/seadex-scout/internal/seadex"
	"github.com/cplieger/seadex-scout/internal/store"
	"github.com/cplieger/seadex-scout/internal/store/storetest"
	"github.com/cplieger/seadex-scout/internal/view"
)

// TestCopyOfferingsReadTheFeed: a copy's offering of a release is read from
// its feed_offers row, whichever feed write last touched the row, and a
// judged copy lists only the releases its entry lists.
func TestCopyOfferingsReadTheFeed(t *testing.T) {
	const stored = "Other S01E02 1080p [SubsPlease]"

	t.Run("a feed write that re-renders a release shows it on every holder and tells the open pages of the copies", func(t *testing.T) {
		saved := make(chan string, 64)
		f := newVerifyFixtureWith(t, verifyOptions{feed: true, shared: true, onSaved: func(topic string, _ []string) { saved <- topic }})
		// told are the topics of the writes since the last call.
		told := func() (topics []string) {
			storetest.Write(t, f.st.db, func(tx *store.Tx) error { tx.Changed("mark"); return nil })
			for topic := <-saved; topic != "mark"; topic = <-saved {
				topics = append(topics, topic)
			}
			return topics
		}
		frieren, _ := f.copyOf(t, frierenCopy)
		told()
		storetest.Write(t, f.st.db, func(tx *store.Tx) error {
			r := tx.Read()
			it, _, err := f.st.t.Inputs.LibraryItem(r, library.ArrSonarr, 8)
			if err != nil {
				return err
			}
			it.Title = "Another Name"
			if _, err := f.st.t.Inputs.PutLibraryItem(tx, &it); err != nil {
				return err
			}
			in, _, err := f.st.storedInputs(r)
			if err != nil {
				return err
			}
			pol, err := f.st.policy(r)
			if err != nil {
				return err
			}
			feed, err := f.scout.storedFeedIn(t.Context(), r, &pol, &in, in.cache.Index(pol.Overrides))
			if err != nil {
				return err
			}
			return feed.Write(tx, nil)
		})
		for _, k := range []view.Key{frierenCopy, sharedCopy} {
			if o := f.offering(t, k, &frierenAlt); o == nil || !strings.HasPrefix(o.Title, "Another Name ") {
				t.Errorf("copy %v's offering = %+v, want the re-rendered title", k, o)
			}
		}
		if c, _ := f.copyOf(t, frierenCopy); c.Version != frieren.Version {
			t.Errorf("Frieren's copy row is at version %d, want %d: the read renders the row, no write rewrites the copy", c.Version, frieren.Version)
		}
		if topics := told(); !slices.Contains(topics, store.TopicCopy) {
			t.Errorf("the write tells of %v, want %s among them", topics, store.TopicCopy)
		}
	})

	t.Run("a kept holder shows the release as its row now serves it", func(t *testing.T) {
		f := newVerifyFixtureWith(t, verifyOptions{feed: true, shared: true})
		f.arr.filesErrFor = map[int]error{7: errors.New("episode files unreadable")}
		if out := f.scout.Run(t.Context(), passes.Request{Kind: passes.KindFull}); out.Failed {
			t.Fatalf("the full check with Frieren's files unreadable = %+v, want it published", out)
		}
		if c, _ := f.copyOf(t, frierenCopy); c.Shape != view.ShapeKept {
			t.Fatalf("Frieren's copy is %s, want kept", c.Shape)
		}
		if o := f.offering(t, frierenCopy, &frierenAlt); o == nil || o.Title != stored {
			t.Fatalf("the kept copy's offering = %+v, want %q", o, stored)
		}
		f.arr.series[1].Title = "Another Name"
		f.openAndRecheck(t, sharedCopy)
		if out := f.scout.Run(t.Context(), passes.Request{Kind: passes.KindFull}); out.Failed {
			t.Fatalf("the second full check with Frieren's files unreadable = %+v, want it published", out)
		}
		for _, k := range []view.Key{frierenCopy, sharedCopy} {
			if o := f.offering(t, k, &frierenAlt); o == nil || !strings.HasPrefix(o.Title, "Another Name ") {
				t.Errorf("copy %v's offering = %+v, want the re-rendered title", k, o)
			}
		}
	})

	t.Run("a full check with SeaDex down after a kept holder's release was re-rendered", func(t *testing.T) {
		f := newVerifyFixtureWith(t, verifyOptions{feed: true, shared: true})
		f.arr.series[1].Title = "Another Name"
		if out := f.scout.Run(t.Context(), passes.Request{Kind: passes.KindFull}); out.Failed {
			t.Fatalf("the full check that stores the rename failed: %+v", out)
		}
		f.arr.filesErrFor = map[int]error{7: errors.New("episode files unreadable")}
		if out := f.scout.Run(t.Context(), passes.Request{Kind: passes.KindFull}); out.Failed {
			t.Fatalf("the full check with Frieren's files unreadable = %+v, want it published", out)
		}
		f.arr.filesErrFor = nil
		f.sd.err = errors.New("seadex down")
		if out := f.scout.Run(t.Context(), passes.Request{Kind: passes.KindFull}); out.Failed {
			t.Fatalf("the full check with SeaDex down = %+v, want it published", out)
		}
		if c, _ := f.copyOf(t, frierenCopy); c.Shape != view.ShapeJudged {
			t.Fatalf("Frieren's copy is %s, want judged", c.Shape)
		}
		f.sd.err = nil
		f.arr.series[1].Title = "Third Name"
		f.openAndRecheck(t, sharedCopy)
		for _, k := range []view.Key{frierenCopy, sharedCopy} {
			if o := f.offering(t, k, &frierenAlt); o == nil || !strings.HasPrefix(o.Title, "Third Name ") {
				t.Errorf("copy %v's offering = %+v, want the open check's render", k, o)
			}
		}
	})

	t.Run("a SeaDex-down full check judges a kept copy on the releases its entry still lists", func(t *testing.T) {
		f := newVerifyFixtureWith(t, verifyOptions{feed: true, shared: true})
		frierenEntry := slices.IndexFunc(f.sd.entries, func(e seadex.Entry) bool { return e.AniListID == frierenCopy.AniListID })
		alt := finding.ReleaseIdentity(frierenAlt.InfoHash, frierenAlt.URL)
		f.sd.entries[frierenEntry].Torrents = slices.DeleteFunc(slices.Clone(f.sd.entries[frierenEntry].Torrents), func(tr seadex.Torrent) bool {
			return finding.ReleaseIdentity(tr.InfoHash, tr.URL) == alt
		})
		f.arr.filesErrFor = map[int]error{7: errors.New("episode files unreadable")}
		if out := f.scout.Run(t.Context(), passes.Request{Kind: passes.KindFull}); out.Failed {
			t.Fatalf("the full check with Frieren's files unreadable = %+v, want it published", out)
		}
		f.arr.filesErrFor = nil
		f.sd.err = errors.New("seadex down")
		if out := f.scout.Run(t.Context(), passes.Request{Kind: passes.KindFull}); out.Failed {
			t.Fatalf("the full check with SeaDex down = %+v, want it published", out)
		}
		c, _ := f.copyOf(t, frierenCopy)
		if c.Shape != view.ShapeJudged {
			t.Fatalf("Frieren's copy is %s, want judged", c.Shape)
		}
		if o := f.offering(t, frierenCopy, &frierenAlt); o != nil {
			t.Errorf("Frieren's copy offers %+v, a release its entry no longer lists", o)
		}
		f.sd.err = nil
		f.arr.series[1].Title = "Another Name"
		f.openAndRecheck(t, sharedCopy)
		if o := f.offering(t, sharedCopy, &frierenAlt); o == nil || !strings.HasPrefix(o.Title, "Another Name ") {
			t.Errorf("the holder's offering = %+v, want the re-rendered title", o)
		}
		if out := f.scout.Run(t.Context(), passes.Request{Kind: passes.KindQuick}); out.Failed {
			t.Errorf("the quick check after = %+v, want it published", out)
		}
	})

	t.Run("a quick check past a release's journal age gives its holders the offering on search", func(t *testing.T) {
		f := newFeedVerifyFixture(t)
		if before := f.offering(t, frierenCopy, &frierenAlt); before == nil || before.Title == "" {
			t.Fatalf("Frieren's copy offers %+v before, want frierenAlt's journal title", before)
		}
		f.feedAge = feedJournalAge + time.Hour
		f.sd.windowEntries = []seadex.Entry{otherShow}
		if out := f.scout.Run(t.Context(), passes.Request{Kind: passes.KindQuick}); out.Failed {
			t.Fatalf("the quick check = %+v, want it published", out)
		}
		if o := f.offering(t, frierenCopy, &frierenAlt); o == nil || o.Title != frierenAltOnSearch || o.Withheld != "" || o.Item != frierenAltItem {
			t.Errorf("after the quick check Frieren's copy offers %+v, want the release on search as %q under %s", o, frierenAltOnSearch, frierenAltItem)
		}
	})

	t.Run("a full check that ages a release out gives a kept holder its offering on search", func(t *testing.T) {
		f := newVerifyFixtureWith(t, verifyOptions{feed: true, shared: true})
		f.arr.filesErrFor = map[int]error{7: errors.New("episode files unreadable")}
		if out := f.scout.Run(t.Context(), passes.Request{Kind: passes.KindFull}); out.Failed {
			t.Fatalf("the full check with Frieren's files unreadable = %+v, want it published", out)
		}
		f.feedAge = feedJournalAge + time.Hour
		if out := f.scout.Run(t.Context(), passes.Request{Kind: passes.KindFull}); out.Failed {
			t.Fatalf("the full check past the journal age = %+v, want it published", out)
		}
		if c, _ := f.copyOf(t, frierenCopy); c.Shape != view.ShapeKept {
			t.Fatalf("Frieren's copy is %s, want kept", c.Shape)
		}
		if o := f.offering(t, frierenCopy, &frierenAlt); o == nil || o.Title != stored || o.Withheld != "" || o.Item != frierenAltItem {
			t.Errorf("the kept copy offers %+v, want the release on search as its first holder's %q under %s", o, stored, frierenAltItem)
		}
	})

	t.Run("a holder the feed withheld whole offers the row a later quick check journals", func(t *testing.T) {
		f := newVerifyFixtureWith(t, verifyOptions{feed: true, shared: true, excludeBroken: true})
		fresh := seadex.Torrent{
			ReleaseGroup: "SubsPlease", Tracker: "Nyaa", InfoHash: "n10", URL: "https://nyaa.si/view/10", Tags: []string{"Broken"},
			Files: []seadex.File{{Name: "Frieren S01E03 1080p.mkv", Length: 1}},
		}
		for i := range f.sd.entries {
			if id := f.sd.entries[i].AniListID; id == frierenCopy.AniListID || id == sharedCopy.AniListID {
				f.sd.entries[i].Torrents = append(slices.Clone(f.sd.entries[i].Torrents), fresh)
			}
		}
		if out := f.scout.Run(t.Context(), passes.Request{Kind: passes.KindFull}); out.Failed {
			t.Fatalf("the full check listing the tagged release = %+v, want it published", out)
		}
		if o := f.offering(t, frierenCopy, &fresh); o == nil || o.Withheld != "filtered" {
			t.Fatalf("Frieren's copy offers %+v, want the tagged release withheld as filtered", o)
		}
		// Both listings must lift the tag: a full check withholds a release
		// any listing excludes, and the quick check gives its answer.
		var window []seadex.Entry
		for _, e := range f.sd.entries {
			if e.AniListID == frierenCopy.AniListID || e.AniListID == sharedCopy.AniListID {
				e.Torrents = slices.Clone(e.Torrents)
				e.Torrents[len(e.Torrents)-1].Tags = nil
				window = append(window, e)
			}
		}
		f.sd.windowEntries = window
		if out := f.scout.Run(t.Context(), passes.Request{Kind: passes.KindQuick}); out.Failed {
			t.Fatalf("the quick check that lifts the tag = %+v, want it published", out)
		}
		if o := f.offering(t, frierenCopy, &fresh); o == nil || o.Withheld != "" || o.Title == "" || o.Item != "nyaa:10" {
			t.Errorf("Frieren's copy offers %+v, want the row the quick check journaled", o)
		}
	})
}

// feedJournalAge is how long the feed journals a release, the indexer's
// feedJournalMaxAge; frierenAltItem is frierenAlt's feed key, and
// frierenAltOnSearch the title search offers it under to Frieren's copy:
// Frieren's episode, resolution and group.
const (
	feedJournalAge     = 14 * 24 * time.Hour
	frierenAltItem     = "nyaa:3"
	frierenAltOnSearch = "Frieren S01E02 1080p [SubsPlease]"
)
