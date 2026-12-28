package scout

import (
	"context"
	"slices"
	"testing"

	"github.com/cplieger/seadex-scout/internal/indexer"
	"github.com/cplieger/seadex-scout/internal/passes"
	"github.com/cplieger/seadex-scout/internal/seadex"
	"github.com/cplieger/seadex-scout/internal/settings"
	"github.com/cplieger/seadex-scout/internal/store"
	"github.com/cplieger/seadex-scout/internal/store/storetest"
)

// betweenStore runs between once, after a pass has judged in front of its
// write and before that write.
type betweenStore struct {
	*StoreState
	between func()
	judged  int
}

func (b *betweenStore) Save(ctx context.Context, st *State) error {
	judge := st.Judge
	st.Judge = func(ctx context.Context, r *store.ReadTx, p *Policy, att *State) error {
		err := judge(ctx, r, p, att)
		if b.judged++; b.judged == 1 {
			b.between()
		}
		return err
	}
	return b.StoreState.Save(ctx, st)
}

func TestASettingsSaveAfterTheJudgingOvertakesThePass(t *testing.T) {
	f := newVerifyFixture(t)
	before, _ := f.copy(t)
	f.eraiBest()
	b := &betweenStore{StoreState: f.st, between: func() { saveFilters(t, f.st, &settings.Filters{ExcludeRemux: true}) }}
	f.scout.store = b
	tk, err := f.executor(t, f.scout).Submit(passes.Request{Kind: passes.KindFull, Source: passes.SourceUI})
	if err != nil {
		t.Fatal(err)
	}
	awaitResult(t, tk)
	if rec := f.run(t, tk.ID); rec.Result != passes.ResultSkipped || !slices.Equal(rec.Reasons, []string{passes.ReasonSettingsChanged}) {
		t.Errorf("run = %s %v, want skipped with %s", rec.Result, rec.Reasons, passes.ReasonSettingsChanged)
	}
	if b.judged != 1 {
		t.Errorf("judged %d times, want once: the write finds the pass overtaken", b.judged)
	}
	f.unchanged(t, frierenCopy, before)
}

// TestAnIndexerSaveAfterTheJudgingIsJudgedAgain: the Nyaa scope is turned off
// between a full check's judging and its write. The check publishes, and
// neither its feed nor its copies offer what the saved part serves nowhere.
func TestAnIndexerSaveAfterTheJudgingIsJudgedAgain(t *testing.T) {
	f := newFeedVerifyFixture(t)
	items := func() (n int) {
		c, _ := f.copy(t)
		for _, r := range c.Judged.Releases {
			if r.Item != "" {
				n++
			}
		}
		return n + storetest.Count(t, f.st.db, "feed_offers", "")
	}
	if items() == 0 {
		t.Fatal("nothing is offered before the save, so it has nothing to take away")
	}
	b := &betweenStore{StoreState: f.st, between: func() { saveIndexer(t, f.st, &settings.Indexer{}) }}
	f.scout.store = b
	if rep := f.scout.Run(t.Context(), passes.Request{Kind: passes.KindFull}); rep.Failed || rep.Reevaluate || b.judged != 2 {
		t.Fatalf("full check = %+v after %d judgings, want it published after 2", rep, b.judged)
	}
	if n := items(); n != 0 {
		t.Errorf("the check stored %d offerings and feed items of a scope that is off, want none", n)
	}
}

func TestAFeedThatMovedAfterTheJudgingIsJudgedAgain(t *testing.T) {
	f := newFeedVerifyFixture(t)
	fresh := seadex.Entry{AniListID: 998, Torrents: []seadex.Torrent{{
		ReleaseGroup: "G", Tracker: "Nyaa", InfoHash: "998", URL: "https://nyaa.si/view/998", IsBest: true,
		Files: []seadex.File{{Name: "Late Show S01E01 1080p.mkv", Length: 1}},
	}}}
	b := &betweenStore{StoreState: f.st, between: func() {
		p, err := f.scout.feed.Rebuild(t.Context(), append(slices.Clone(f.sd.entries), fresh), indexer.FeedInfo{Switches: feedOn().Switches()})
		if err != nil {
			t.Fatal(err)
		}
		storetest.Write(t, f.st.db, func(tx *store.Tx) error { return p.Write(tx, nil) })
	}}
	f.scout.store = b
	if rep := f.scout.Run(t.Context(), passes.Request{Kind: passes.KindFull}); rep.Failed || b.judged != 2 {
		t.Fatalf("full check = %+v after %d judgings, want it published after 2", rep, b.judged)
	}
	if n := storetest.Count(t, f.st.db, "feed_items", "item = ?", indexer.Identities(&fresh.Torrents[0])[0]); n != 1 {
		t.Errorf("the item the other write journaled is stored %d times, want it kept once", n)
	}
}
