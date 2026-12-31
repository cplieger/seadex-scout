package view_test

import (
	"slices"
	"testing"
	"time"

	"github.com/cplieger/seadex-scout/internal/store"
	"github.com/cplieger/seadex-scout/internal/store/storetest"
	"github.com/cplieger/seadex-scout/internal/view"
)

var opTest = store.Op{Name: "test.view"}

type fixture struct {
	st *store.Store
	v  *view.Tables
}

func openStore(t *testing.T) *fixture {
	t.Helper()
	return &fixture{st: storetest.Open(t), v: &view.Tables{}}
}

// put writes c as k's row in its own transaction and returns the change and
// the change sequence's head after it.
func (f *fixture) put(t *testing.T, k view.Key, c view.Copy, o view.PutOptions) (ch view.Change, seq uint64) {
	t.Helper()
	storetest.Write(t, f.st, func(tx *store.Tx) (err error) {
		if ch, err = f.v.Put(tx, k, &c, o); err != nil {
			return err
		}
		seq, err = tx.Head()
		return err
	})
	return ch, seq
}

func (f *fixture) get(t *testing.T, k view.Key) (c view.Copy) {
	t.Helper()
	storetest.Read(t, f.st, func(r *store.ReadTx) error {
		got, found, err := f.v.Get(r, k)
		if err == nil && !found {
			t.Fatalf("Get %v: not found", k)
		}
		c = got
		return err
	})
	return c
}

var (
	frieren = view.Key{AniListID: 154587, Arr: "sonarr"}
	t0      = time.Date(2026, 11, 7, 10, 0, 0, 0, time.UTC)
	t1      = t0.Add(15 * time.Minute)
	t2      = t1.Add(15 * time.Minute)
)

func judged(verdict, action, finding, key string) view.Copy {
	return view.Copy{
		Shape: view.ShapeJudged, Item: 42, Title: "Frieren", Year: 2023,
		Judged: view.Judged{
			Verdict: verdict, Action: action, Finding: finding, ReleaseKey: key,
			Holds: view.Holds{Groups: []string{"SubsPlease"}, Bytes: 1000, BytesKnown: true},
		},
	}
}

func TestPutStateFields(t *testing.T) {
	t.Run("added", func(t *testing.T) {
		f := openStore(t)
		ch, seq := f.put(t, frieren, judged("have_alt", "better", "f1", "k1"), view.PutOptions{Now: t0})
		got := f.get(t, frieren)
		if !ch.Wrote || !ch.StateChanged {
			t.Errorf("change = %+v, want a first write", ch)
		}
		if !got.StateSince.Equal(t0) || got.StateSeq != seq || got.LastChange != view.ChangeAdded || got.Version != 1 || got.Baseline {
			t.Errorf("state = since %v seq %d (want %d) last %q version %d baseline %v", got.StateSince, got.StateSeq, seq, got.LastChange, got.Version, got.Baseline)
		}
	})
	t.Run("caller state fields ignored", func(t *testing.T) {
		f := openStore(t)
		c := judged("have_alt", "better", "f1", "k1")
		c.StateSince, c.StateSeq, c.Version, c.LastChange, c.Baseline = t2, 99, 7, view.ChangeResolved, true
		f.put(t, frieren, c, view.PutOptions{Now: t0})
		got := f.get(t, frieren)
		if !got.StateSince.Equal(t0) || got.StateSeq == 99 || got.Version != 1 || got.LastChange != view.ChangeAdded || got.Baseline {
			t.Errorf("Put kept the caller's state fields: %+v", got)
		}
	})
	t.Run("an equal row writes nothing", func(t *testing.T) {
		f := openStore(t)
		f.put(t, frieren, judged("have_alt", "better", "f1", "k1"), view.PutOptions{Now: t0})
		before := storetest.Rev(t, f.st)
		ch, _ := f.put(t, frieren, judged("have_alt", "better", "f1", "k1"), view.PutOptions{Now: t1})
		if ch.Wrote || ch.StateChanged {
			t.Errorf("change = %+v, want nothing written", ch)
		}
		if after := storetest.Rev(t, f.st); after != before {
			t.Errorf("rev moved %d -> %d on an unchanged row", before, after)
		}
		if got := f.get(t, frieren); !got.StateSince.Equal(t0) || got.Version != 1 {
			t.Errorf("unchanged row rewritten: %+v", got)
		}
	})
	t.Run("its lists in another order are the same row", func(t *testing.T) {
		f := openStore(t)
		c := judged("have_alt", "better", "f1", "k1")
		c.Judged.Holds.Groups = []string{"ASW", "Judas"}
		c.Judged.Offers = []view.Offer{{Group: "A", Pos: 0}, {Group: "B", Pos: 1}}
		c.Judged.Releases = []view.FeedRelease{{Release: "r1"}, {Release: "r2"}}
		c.Judged.Aired = []view.Episode{{Season: 1, Episode: 9}, {Season: 2, Episode: 1}}
		c.Judged.Scope.Episodes = slices.Clone(c.Judged.Aired)
		f.put(t, frieren, c, view.PutOptions{Now: t0})
		slices.Reverse(c.Judged.Holds.Groups)
		slices.Reverse(c.Judged.Offers)
		slices.Reverse(c.Judged.Releases)
		slices.Reverse(c.Judged.Aired)
		slices.Reverse(c.Judged.Scope.Episodes)
		if ch, _ := f.put(t, frieren, c, view.PutOptions{Now: t1}); ch.Wrote {
			t.Errorf("change = %+v, want no write", ch)
		}
	})
	t.Run("an unknown size or count has one encoding", func(t *testing.T) {
		f := openStore(t)
		c := judged("have_alt", "better", "f1", "k1")
		c.Judged.Holds.Bytes, c.Judged.Holds.BytesKnown = 0, false
		f.put(t, frieren, c, view.PutOptions{Now: t0})
		c.Judged.Holds.Bytes, c.Judged.Holds.Episodes, c.Judged.Holds.Specials = 7, 3, 2
		if ch, _ := f.put(t, frieren, c, view.PutOptions{Now: t1}); ch.Wrote {
			t.Errorf("change = %+v, want no write: the values their flags mark unknown are not part of the row", ch)
		}
	})
	t.Run("held files and offer keep state_since", func(t *testing.T) {
		f := openStore(t)
		_, seq := f.put(t, frieren, judged("have_alt", "better", "f1", "k1"), view.PutOptions{Now: t0})
		c := judged("have_alt", "better", "f1", "k1")
		c.Judged.Holds.Bytes = 2000
		c.Judged.Offers = []view.Offer{{Group: "Zeta", Best: true}}
		c.Judged.Releases = []view.FeedRelease{{Release: "r1", Item: "nyaa:1"}}
		ch, _ := f.put(t, frieren, c, view.PutOptions{Now: t1})
		got := f.get(t, frieren)
		if !ch.Wrote || ch.StateChanged {
			t.Errorf("change = %+v, want a write that keeps the state", ch)
		}
		if !got.StateSince.Equal(t0) || got.StateSeq != seq || got.LastChange != view.ChangeAdded || got.Version != 2 {
			t.Errorf("state = since %v seq %d last %q version %d, want t0, %d, added, 2", got.StateSince, got.StateSeq, got.LastChange, got.Version, seq)
		}
	})
	t.Run("found", func(t *testing.T) {
		f := openStore(t)
		f.put(t, frieren, judged("have_best", "none_at_best", "", "k1"), view.PutOptions{Now: t0})
		_, seq := f.put(t, frieren, judged("have_alt", "better", "f1", "k2"), view.PutOptions{Now: t1})
		got := f.get(t, frieren)
		if got.LastChange != view.ChangeFound || !got.StateSince.Equal(t1) || got.StateSeq != seq || got.Version != 2 {
			t.Errorf("state = %q since %v seq %d version %d, want found at t1", got.LastChange, got.StateSince, got.StateSeq, got.Version)
		}
		f.put(t, frieren, judged("have_alt", "better", "f2", "k3"), view.PutOptions{Now: t2})
		if got := f.get(t, frieren); got.LastChange != view.ChangeFound || !got.StateSince.Equal(t2) {
			t.Errorf("a replaced finding is %q at %v, want found at t2", got.LastChange, got.StateSince)
		}
	})
	t.Run("resolved and cleared", func(t *testing.T) {
		f := openStore(t)
		f.put(t, frieren, judged("have_alt", "better", "f1", "k1"), view.PutOptions{Now: t0})
		f.put(t, frieren, judged("have_best", "none_at_best", "", "k1"), view.PutOptions{Now: t1})
		if got := f.get(t, frieren); got.LastChange != view.ChangeResolved || !got.StateSince.Equal(t1) {
			t.Errorf("at best: %q at %v, want resolved at t1", got.LastChange, got.StateSince)
		}
		g := view.Key{AniListID: 1, Arr: "radarr"}
		f.put(t, g, judged("have_alt", "better", "f1", "k1"), view.PutOptions{Now: t0})
		f.put(t, g, judged("have_alt", "none_filtered", "", "k1"), view.PutOptions{Now: t1})
		if got := f.get(t, g); got.LastChange != view.ChangeCleared {
			t.Errorf("filtered: %q, want cleared", got.LastChange)
		}
	})
	t.Run("verdict", func(t *testing.T) {
		f := openStore(t)
		f.put(t, frieren, judged("have_alt", "none_unobtainable", "", "k1"), view.PutOptions{Now: t0})
		f.put(t, frieren, judged("have_unlisted", "none_unobtainable", "", "k1"), view.PutOptions{Now: t1})
		if got := f.get(t, frieren); got.LastChange != view.ChangeVerdict || !got.StateSince.Equal(t1) {
			t.Errorf("%q at %v, want verdict at t1", got.LastChange, got.StateSince)
		}
	})
	t.Run("another recommendation for an unplaced copy is found", func(t *testing.T) {
		f := openStore(t)
		c := judged("unattributed", "none_not_judged", "", "k1")
		c.Judged.PlaceCause, c.Judged.Unplaced = "order_not_in_order", []view.Headline{{Release: "a"}}
		f.put(t, frieren, c, view.PutOptions{Now: t0})
		c.Judged.Unplaced = []view.Headline{{Release: "b"}}
		f.put(t, frieren, c, view.PutOptions{Now: t1})
		if got := f.get(t, frieren); got.LastChange != view.ChangeFound || !got.StateSince.Equal(t1) {
			t.Errorf("%q at %v, want found at t1", got.LastChange, got.StateSince)
		}
	})
	t.Run("release key alone keeps state elsewhere", func(t *testing.T) {
		f := openStore(t)
		f.put(t, frieren, judged("have_best", "none_at_best", "", "k1"), view.PutOptions{Now: t0})
		ch, _ := f.put(t, frieren, judged("have_best", "none_at_best", "", "k2"), view.PutOptions{Now: t1})
		if got := f.get(t, frieren); ch.StateChanged || !got.StateSince.Equal(t0) {
			t.Errorf("change %+v since %v, want the state kept", ch, got.StateSince)
		}
	})
	t.Run("hidden", func(t *testing.T) {
		f := openStore(t)
		f.put(t, frieren, judged("have_alt", "better", "f1", "k1"), view.PutOptions{Now: t0})
		ch, _ := f.put(t, frieren, view.Copy{Shape: view.ShapeHidden, HiddenReason: "specials_off", Title: "Frieren", Item: 42}, view.PutOptions{Now: t1})
		got := f.get(t, frieren)
		if got.LastChange != view.ChangeHidden || !got.StateSince.Equal(t1) || got.HiddenReason != "specials_off" {
			t.Errorf("hidden row %+v, change %+v", got, ch)
		}
	})
	t.Run("kept is written once", func(t *testing.T) {
		f := openStore(t)
		body := judged("have_alt", "better", "f1", "k1")
		f.put(t, frieren, body, view.PutOptions{Now: t0})
		kept := body
		kept.Shape, kept.KeptFrom, kept.KeptReason = view.ShapeKept, t0, "anilist_failed"
		ch, _ := f.put(t, frieren, kept, view.PutOptions{Now: t1})
		got := f.get(t, frieren)
		if got.LastChange != view.ChangeKept || !got.StateSince.Equal(t1) || got.KeptReason != "anilist_failed" || got.ReleaseKey() != "k1" {
			t.Errorf("kept row %+v, change %+v", got, ch)
		}
		again := kept
		again.KeptReason, again.KeptFrom = "walk_partial", t1
		again.Judged.Releases = []view.FeedRelease{{Release: "r2", Item: "nyaa:2"}}
		if ch, _ := f.put(t, frieren, again, view.PutOptions{Now: t2}); ch.Wrote {
			t.Errorf("a kept row was rewritten while it stayed kept: %+v", ch)
		}
		if got := f.get(t, frieren); got.KeptReason != "anilist_failed" || got.Version != 2 || len(got.Judged.Releases) != 0 {
			t.Errorf("kept row changed: %+v", got)
		}
	})
	t.Run("baseline", func(t *testing.T) {
		f := openStore(t)
		f.put(t, frieren, judged("have_alt", "better", "f1", "k1"), view.PutOptions{Now: t0, Baseline: true})
		if got := f.get(t, frieren); !got.Baseline {
			t.Errorf("baseline publish: baseline unset")
		}
		c := judged("have_alt", "better", "f1", "k1")
		c.Judged.Holds.Bytes = 5
		f.put(t, frieren, c, view.PutOptions{Now: t1})
		if got := f.get(t, frieren); !got.Baseline {
			t.Errorf("a write that kept the state cleared baseline")
		}
		f.put(t, frieren, judged("have_best", "none_at_best", "", "k1"), view.PutOptions{Now: t2})
		if got := f.get(t, frieren); got.Baseline {
			t.Errorf("a later state change kept baseline")
		}
	})
	t.Run("refuses a bad key", func(t *testing.T) {
		f := openStore(t)
		for _, k := range []view.Key{{AniListID: 0, Arr: "sonarr"}, {AniListID: 1}} {
			err := f.st.Write(t.Context(), opTest, func(tx *store.Tx) error {
				c := judged("have_alt", "better", "", "")
				_, err := f.v.Put(tx, k, &c, view.PutOptions{Now: t0})
				return err
			})
			if err == nil {
				t.Errorf("Put %+v: no error", k)
			}
		}
	})
}

// TestOfferings: a read renders what the feed offers the copy's app for each
// of its releases, never what Put was given.
func TestOfferings(t *testing.T) {
	f := openStore(t)
	c := judged("have_best", "none_at_best", "", "k1")
	c.Judged.Releases = []view.FeedRelease{{Release: "r1", Item: "nyaa:1", Best: true}, {Release: "r2"}, {Release: "r3", Item: "nyaa:3"}, {Release: "r4", Item: "nyaa:1"}}
	c.Judged.Feed = []view.FeedOffering{{Release: "r1", Item: "nyaa:1", Title: "not stored", Category: 5070}}
	f.put(t, frieren, c, view.PutOptions{Now: t0})
	got := f.get(t, frieren)
	if len(got.Judged.Feed) != 0 {
		t.Errorf("with no offer: Feed = %+v, want none", got.Judged.Feed)
	}
	if !slices.Equal(got.Judged.Releases, c.Judged.Releases) {
		t.Errorf("Releases = %+v, want %+v", got.Judged.Releases, c.Judged.Releases)
	}

	storetest.Write(t, f.st, func(tx *store.Tx) error {
		_, err := tx.Exec(`insert into feed_offers (item, arr, title, withheld, category) values
			('nyaa:1', 'sonarr', 'Frieren S01', '', 5070), ('nyaa:1', 'radarr', 'for Radarr', '', 2000),
			('nyaa:2', 'sonarr', 'of no release', '', 5070), ('nyaa:3', 'sonarr', '', 'no_title', 0)`)
		return err
	})
	want := []view.FeedOffering{
		{Release: "r1", Item: "nyaa:1", Title: "Frieren S01", Category: 5070},
		{Release: "r3", Item: "nyaa:3", Withheld: "no_title"},
		{Release: "r4", Item: "nyaa:1", Title: "Frieren S01", Category: 5070},
	}
	if got := f.get(t, frieren).Judged.Feed; !slices.Equal(got, want) {
		t.Errorf("Feed = %+v, want %+v", got, want)
	}

	c.Judged.Releases = []view.FeedRelease{{Release: "r3", Item: "nyaa:3"}}
	f.put(t, frieren, c, view.PutOptions{Now: t1})
	if got := f.get(t, frieren).Judged.Feed; !slices.Equal(got, want[1:2]) {
		t.Errorf("Feed once two releases left = %+v, want %+v", got, want[1:2])
	}
}

func TestReadCopies(t *testing.T) {
	f := openStore(t)
	film := view.Key{AniListID: frieren.AniListID, Arr: "radarr"}
	first := view.Key{AniListID: 999, Arr: "sonarr"}
	for _, k := range []view.Key{frieren, film, first} {
		f.put(t, k, judged("have_alt", "better", "f1", "k1"), view.PutOptions{Now: t0})
	}
	storetest.Read(t, f.st, func(r *store.ReadTx) error {
		for n, want := range map[int][]view.Key{1: {first}, 2: {first, film}, 4: {first, film, frieren}} {
			var keys []view.Key
			err := f.v.Each(r, func(k view.Key, _ *view.Copy) bool {
				keys = append(keys, k)
				return len(keys) < n
			})
			if err != nil || !slices.Equal(keys, want) {
				t.Errorf("Each stopped at %d = %v, %v; want %v", n, keys, err, want)
			}
		}
		entry, err := f.v.Entry(r, frieren.AniListID)
		if _, tv := entry[frieren]; err != nil || len(entry) != 2 || !tv {
			t.Errorf("Entry(%d) = %v, %v; want its two copies", frieren.AniListID, entry, err)
		}
		return nil
	})
}

// feedItemNamed reports whether a stored copy has a release naming the feed item key.
func feedItemNamed(r *store.ReadTx, key string) (bool, error) {
	return store.Value[bool](r, "select exists (select 1 from copy_items where item = ?)", key)
}

func TestDelete(t *testing.T) {
	f := openStore(t)
	c := judged("have_alt", "better", "f1", "k1")
	c.Judged.Releases = []view.FeedRelease{{Release: "r1", Item: "nyaa:1"}}
	f.put(t, frieren, c, view.PutOptions{Now: t0})
	for _, want := range []bool{true, false} {
		storetest.Write(t, f.st, func(tx *store.Tx) error {
			ch, err := f.v.Delete(tx, frieren)
			if ch.Wrote != want {
				t.Errorf("Delete = %+v, want Wrote %t", ch, want)
			}
			return err
		})
	}
	storetest.Read(t, f.st, func(r *store.ReadTx) error {
		if named, err := feedItemNamed(r, "nyaa:1"); err != nil || named {
			t.Errorf("feed item named after the delete = %t, %v; want false", named, err)
		}
		return nil
	})
}

func TestItemKeysAndFeedItemNames(t *testing.T) {
	f := openStore(t)
	c := judged("have_alt", "better", "f1", "k1")
	c.Judged.Releases = []view.FeedRelease{{Release: "r1", Item: "nyaa:1"}}
	f.put(t, frieren, c, view.PutOptions{Now: t0})
	other := view.Key{AniListID: 999, Arr: "sonarr"}
	f.put(t, other, judged("have_alt", "better", "f1", "k1"), view.PutOptions{Now: t0})
	storetest.Read(t, f.st, func(r *store.ReadTx) error {
		keys, err := f.v.ItemKeys(r, "sonarr", 42)
		if err != nil {
			return err
		}
		if !slices.Equal(keys, []view.Key{other, frieren}) {
			t.Errorf("ItemKeys(sonarr, 42) = %v, want %v then %v", keys, other, frieren)
		}
		if keys, _ := f.v.ItemKeys(r, "radarr", 42); len(keys) != 0 {
			t.Errorf("ItemKeys(radarr, 42) = %v, want none", keys)
		}
		for key, want := range map[string]bool{"nyaa:1": true, "nyaa:2": false, "": false} {
			if got, err := feedItemNamed(r, key); err != nil || got != want {
				t.Errorf("feedItemNamed(%q) = %t, %v; want %t", key, got, err, want)
			}
		}
		return nil
	})
}

func TestMeta(t *testing.T) {
	f := openStore(t)
	m := view.Meta{Build: "b1", Filters: "tag-3", Overrides: 2}
	write := func() {
		t.Helper()
		storetest.Write(t, f.st, func(tx *store.Tx) error { return f.v.PutMeta(tx, &m) })
	}
	write()
	before := storetest.Rev(t, f.st)
	write()
	if after := storetest.Rev(t, f.st); after != before {
		t.Errorf("an unchanged meta row moved rev %d -> %d", before, after)
	}
	storetest.Read(t, f.st, func(r *store.ReadTx) error {
		got, err := f.v.Meta(r)
		if err != nil {
			return err
		}
		if got.Build != "b1" || got.Filters != "tag-3" || got.Overrides != 2 {
			t.Errorf("Meta = %+v", got)
		}
		empty, err := f.v.Empty(r)
		if err != nil || !empty {
			t.Errorf("Empty = %v, %v on a view with no copy", empty, err)
		}
		return nil
	})
}

// TestWhatIsNewAboutAnUnplacedCopy: a copy its series' order leaves unplaced is
// headed by a release SeaDex did not recommend before, and is Known without one.
func TestWhatIsNewAboutAnUnplacedCopy(t *testing.T) {
	releases := func(bests ...string) []view.FeedRelease {
		out := []view.FeedRelease{{Release: "alt"}}
		for _, id := range bests {
			out = append(out, view.FeedRelease{Release: id, Best: true})
		}
		return out
	}
	// kept is what the filters keep of bests, the highest resolution first.
	unplaced := func(bests []string, kept ...string) *view.Copy {
		c := judged("unattributed", "none_not_judged", "", "k")
		c.Judged.PlaceCause, c.Judged.Releases = "order_not_in_order", releases(bests...)
		for _, id := range kept {
			c.Judged.Unplaced = append(c.Judged.Unplaced, view.Headline{Release: id})
		}
		return &c
	}
	compared := judged("have_best", "none_at_best", "", "k")
	compared.Judged.Releases = releases("a", "b")
	hidden := view.Copy{Shape: view.ShapeHidden, Item: 42, Title: "Frieren", HiddenReason: "specials_off"}
	ab := []string{"a", "b"}
	for name, tc := range map[string]struct {
		before, after *view.Copy
		headline      string
		known         bool
	}{
		"a new entry":                                 {nil, unplaced(ab, "a", "b"), "a", false},
		"the series got another order":                {&compared, unplaced(ab, "a", "b"), "a", true},
		"SeaDex dropped one of two":                   {unplaced(ab, "a", "b"), unplaced([]string{"a"}, "a"), "a", true},
		"SeaDex added one at a lower resolution":      {unplaced(ab, "a", "b"), unplaced([]string{"a", "b", "c"}, "a", "b", "c"), "c", false},
		"SeaDex put one the filters hide for another": {unplaced(ab, "a", "b"), unplaced([]string{"a", "remux"}, "a"), "a", true},
		"a filter keeps one it hid":                   {unplaced(ab, "a"), unplaced(ab, "a", "b"), "a", true},
		"an alt became the best":                      {unplaced(ab, "a", "b"), unplaced([]string{"alt"}, "alt"), "alt", false},
		"the copy was hidden":                         {&hidden, unplaced(ab, "a", "b"), "a", true},
	} {
		t.Run(name, func(t *testing.T) {
			f := openStore(t)
			if tc.before != nil {
				f.put(t, frieren, *tc.before, view.PutOptions{Now: t0})
			}
			for _, at := range []time.Time{t1, t2} { // the second pass finds the same
				f.put(t, frieren, *tc.after, view.PutOptions{Now: at})
				got := f.get(t, frieren)
				if got.Known != tc.known || got.Judged.Headline.Release != tc.headline || !got.StateSince.Equal(t1) || got.Baseline {
					t.Errorf("known %v headed by %q since %v, want %v by %q since the first pass", got.Known, got.Judged.Headline.Release, got.StateSince, tc.known, tc.headline)
				}
			}
		})
	}
}

// TestAnUnplacedCopyKeepsItsHeadline: neither a check that could not read the copy
// nor another cause makes the release it is headed by another one.
func TestAnUnplacedCopyKeepsItsHeadline(t *testing.T) {
	unplaced := func(cause string, bests ...string) view.Copy {
		c := judged("unattributed", "none_not_judged", "", "k")
		c.Judged.PlaceCause = cause
		for _, id := range bests {
			c.Judged.Releases = append(c.Judged.Releases, view.FeedRelease{Release: id, Best: true})
			c.Judged.Unplaced = append(c.Judged.Unplaced, view.Headline{Release: id})
		}
		return c
	}
	f := openStore(t)
	f.put(t, frieren, unplaced("order_no_sonarr_id", "high"), view.PutOptions{Now: t0})
	f.put(t, frieren, unplaced("order_no_sonarr_id", "high", "new"), view.PutOptions{Now: t1})
	kept := f.get(t, frieren)
	kept.Shape, kept.KeptReason = view.ShapeKept, "walk_partial"
	for name, next := range map[string]view.Copy{"kept": kept, "another cause": unplaced("order_not_in_order", "high", "new")} {
		f.put(t, frieren, next, view.PutOptions{Now: t2})
		if got := f.get(t, frieren); got.Known || got.Judged.Headline.Release != "new" {
			t.Errorf("%s: known %v headed by %q, want it new and headed by new", name, got.Known, got.Judged.Headline.Release)
		}
	}
}
