package alerting

import (
	"bytes"
	"encoding/json"
	"fmt"
	"log/slog"
	"maps"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/cplieger/seadex-scout/internal/inputs"
	"github.com/cplieger/seadex-scout/internal/seadex"
	"github.com/cplieger/seadex-scout/internal/store"
	"github.com/cplieger/seadex-scout/internal/store/storetest"
	"github.com/cplieger/seadex-scout/internal/wire"
)

var t0 = scrapeAt

func (f *ledgerFixture) write(t *testing.T, fn func(*store.Tx) error) {
	t.Helper()
	storetest.Write(t, f.st, fn)
}

func (f *ledgerFixture) gate(t *testing.T, s judgement) {
	t.Helper()
	f.write(t, func(tx *store.Tx) error { return f.t.apply(tx, s) })
}

// fullCheck runs a full check's publish: MarkGone over a fetch listing
// listed, then Gate over copies, in one transaction.
func (f *ledgerFixture) fullCheck(t *testing.T, now time.Time, listed []string, copies ...judged) {
	t.Helper()
	gone := goneListing(listed...)
	f.write(t, func(tx *store.Tx) error {
		if err := f.t.MarkGone(tx, gone, now); err != nil {
			return err
		}
		return f.t.apply(tx, judgement{Now: now, Copies: copies, FullCheck: true})
	})
}

func (f *ledgerFixture) rows(t *testing.T) map[string]row {
	t.Helper()
	out := map[string]row{}
	storetest.Read(t, f.st, func(r *store.ReadTx) error {
		return store.Each(r, func(scan store.Scan) error {
			var id string
			var w row
			err := scan(&id, store.JSON(&w.Facts), store.JSON(&w.Releases), &w.AnnouncedAt, &w.ResolvedAt, &w.GoneAt, &w.Forfeited)
			w.Labels = w.Facts.labels(id)
			out[id] = w
			return err
		}, "select finding, facts, releases, announced_at, resolved_at, gone_at, forfeited from alerts")
	})
	return out
}

func (f *ledgerFixture) dump(t *testing.T) string {
	t.Helper()
	return fmt.Sprintf("%+v", f.rows(t))
}

func (f *ledgerFixture) exported(t *testing.T, at time.Time) []float64 {
	t.Helper()
	samples := f.scrape(t, f.st, at)
	out := make([]float64, 0, len(samples))
	for i := range samples {
		out = append(out, samples[i].Value)
	}
	return out
}

func goneListing(listed ...string) inputs.Gone {
	torrents := make([]seadex.Torrent, 0, len(listed))
	for _, id := range listed {
		torrents = append(torrents, seadex.Torrent{InfoHash: id})
	}
	return inputs.GoneFrom([]seadex.Entry{{AniListID: 1, Torrents: torrents}},
		func(tr *seadex.Torrent) []string { return []string{tr.InfoHash} })
}

// firing is a copy of AniList id 21 in sonarr whose better_release finding
// names identity and the releases rels.
func firing(identity string, rels ...string) judged {
	r := release(21, "sonarr", identity)
	r.Releases = rels
	return judged{Release: r, details: func(*Release) error { return nil }}
}

func quiet(c judged) judged {
	c.Release.Action = string(wire.ActionNoneAtBest)
	return c
}

func deleted(c judged) judged {
	c.Release.Action = ""
	return c
}

func baseline(c judged) judged {
	c.Baseline = true
	return c
}

func ignored(c judged) judged {
	c.Ignored = true
	return c
}

func one(t *testing.T, f *ledgerFixture) (string, row) {
	t.Helper()
	rows := f.rows(t)
	if len(rows) != 1 {
		t.Fatalf("ledger holds %d rows, want 1", len(rows))
	}
	for k, r := range rows {
		return k, r
	}
	panic("unreachable")
}

func TestAlertLedger(t *testing.T) {
	t.Run("a baseline copy's finding is forfeited and never exported", func(t *testing.T) {
		f := newLedger(t)
		c := baseline(firing("f1", "r1"))
		f.gate(t, judgement{Now: t0, Copies: []judged{c}})
		k, r := one(t, f)
		if k != c.Release.Finding() || !r.Forfeited || r.AnnouncedAt != 0 {
			t.Errorf("row %+v under %v, want forfeited under the finding's key", r, k)
		}
		if got := f.exported(t, t0); len(got) != 0 {
			t.Errorf("exported %v, want nothing", got)
		}
	})

	t.Run("a newly firing finding writes its facts and exports 1", func(t *testing.T) {
		f := newLedger(t)
		c := firing("f1", "r1")
		f.gate(t, judgement{Now: t0, Copies: []judged{c}})
		_, r := one(t, f)
		want := c.Release
		if r.Labels != want.labels(want.Finding()) || r.AnnouncedAt != store.MillisOf(t0) || r.Forfeited || r.ResolvedAt != 0 {
			t.Errorf("row %+v, want announced at %v with %+v", r, t0, want.labels(want.Finding()))
		}
		if got := f.exported(t, t0); !slices.Equal(got, []float64{1}) {
			t.Errorf("exported %v, want [1]", got)
		}
	})

	t.Run("each alerted action maps to its class", func(t *testing.T) {
		for action, class := range map[wire.Action]Class{
			wire.ActionBetterRelease:    betterRelease,
			wire.ActionNewerRevision:    betterRelease,
			wire.ActionMixedGroupManual: mixedGroup,
		} {
			f := newLedger(t)
			c := firing("f1", "r1")
			c.Release.Action = string(action)
			c.Release.ReleaseKey = "rk"
			f.gate(t, judgement{Now: t0, Copies: []judged{c}})
			if _, r := one(t, f); r.Labels.Class != string(class) {
				t.Errorf("action %s: class %q, want %q", action, r.Labels.Class, class)
			}
		}
		for _, action := range []wire.Action{wire.ActionNoneAtBest, wire.ActionIncomplete, wire.ActionTheoreticalBest, wire.ActionNoneFiltered, wire.ActionUnverifiable, wire.ActionNoneNotJudged} {
			f := newLedger(t)
			c := firing("f1", "r1")
			c.Release.Action = string(action)
			f.gate(t, judgement{Now: t0, Copies: []judged{c}})
			if rows := f.rows(t); len(rows) != 0 {
				t.Errorf("action %s wrote %d rows, want none", action, len(rows))
			}
		}
	})

	t.Run("a still firing finding writes nothing", func(t *testing.T) {
		f := newLedger(t)
		c := firing("f1", "r1")
		f.gate(t, judgement{Now: t0, Copies: []judged{c}})
		before := f.dump(t)
		f.gate(t, judgement{Now: t0.Add(time.Hour), Copies: []judged{c}})
		if after := f.dump(t); after != before {
			t.Errorf("ledger changed:\n%s\nwant\n%s", after, before)
		}
	})

	t.Run("a dismissal or Show again writes nothing", func(t *testing.T) {
		f := newLedger(t)
		c := firing("f1", "r1")
		f.gate(t, judgement{Now: t0, Copies: []judged{c}})
		before := f.dump(t)
		f.gate(t, judgement{Now: t0.Add(time.Minute), Copies: []judged{c}})
		f.gate(t, judgement{Now: t0.Add(2 * time.Minute), Copies: []judged{c}})
		if after := f.dump(t); after != before {
			t.Errorf("ledger changed:\n%s\nwant\n%s", after, before)
		}
		if got := f.exported(t, t0.Add(2*time.Minute)); !slices.Equal(got, []float64{1}) {
			t.Errorf("exported %v, want [1]", got)
		}
	})

	t.Run("a quiet call writes nothing", func(t *testing.T) {
		f := newLedger(t)
		f.gate(t, judgement{Now: t0, Copies: []judged{quiet(firing("f1", "r1")), deleted(firing("f2", "r2"))}})
		if rows := f.rows(t); len(rows) != 0 {
			t.Errorf("ledger holds %d rows, want none", len(rows))
		}
	})

	for name, leave := range map[string]func(judged) judged{
		"a state change": quiet, "a deletion": deleted, "an ignore": ignored,
	} {
		t.Run("a finding that leaves the firing set by "+name+" resolves and exports 0 for 12 hours", func(t *testing.T) {
			f := newLedger(t)
			c := firing("f1", "r1")
			f.gate(t, judgement{Now: t0, Copies: []judged{c}})
			at := t0.Add(time.Hour)
			f.gate(t, judgement{Now: at, Copies: []judged{leave(c)}})
			if _, r := one(t, f); r.ResolvedAt != store.MillisOf(at) {
				t.Errorf("resolved_at %v, want %v", r.ResolvedAt.Time(), at)
			}
			if got := f.exported(t, at.Add(12*time.Hour-time.Millisecond)); !slices.Equal(got, []float64{0}) {
				t.Errorf("exported %v inside the hold, want [0]", got)
			}
			if got := f.exported(t, at.Add(12*time.Hour)); len(got) != 0 {
				t.Errorf("exported %v after the hold, want nothing", got)
			}
		})
	}

	t.Run("a title, arr URL or public URL change keeps the frozen labels", func(t *testing.T) {
		f := newLedger(t)
		c := firing("f1", "r1")
		f.gate(t, judgement{Now: t0, Copies: []judged{c}})
		_, before := one(t, f)
		c.Release.Title, c.Release.ArrURL, c.Release.PublicURL, c.Release.EntryURL = "Renamed", "http://new-arr/x", "http://new-public", "http://new-public/entry/21"
		f.gate(t, judgement{Now: t0.Add(time.Hour), Copies: []judged{c}})
		if _, after := one(t, f); after.Labels != before.Labels {
			t.Errorf("labels %+v, want %+v", after.Labels, before.Labels)
		}
	})

	t.Run("a new recommendation is a new key, exported once", func(t *testing.T) {
		f := newLedger(t)
		f.gate(t, judgement{Now: t0, Copies: []judged{firing("f1", "r1")}})
		f.gate(t, judgement{Now: t0.Add(time.Hour), Copies: []judged{firing("f2", "r2")}})
		rows := f.rows(t)
		old, now := rows[keyOf(21, "sonarr", "f1")], rows[keyOf(21, "sonarr", "f2")]
		if len(rows) != 2 || old.ResolvedAt != store.MillisOf(t0.Add(time.Hour)) || now.AnnouncedAt != store.MillisOf(t0.Add(time.Hour)) {
			t.Errorf("rows %+v, want f1 resolved and f2 announced at the second call", rows)
		}
	})

	t.Run("two copies with one recommendation have a finding each", func(t *testing.T) {
		f := newLedger(t)
		a, b := firing("", "r1"), firing("", "r1")
		for _, c := range []*judged{&a, &b} {
			c.Release.Action, c.Release.ReleaseKey = string(wire.ActionNoneNotJudged), "rk"
			c.Release.Cause, c.Release.Order, c.Release.RecommendedGroup = "order_not_in_order", "DVD Order", "Group"
		}
		b.Release.AniListID = 22
		f.gate(t, judgement{Now: t0, Copies: []judged{a, b}})
		if rows := f.rows(t); len(rows) != 2 {
			t.Errorf("ledger holds %+v, want one row per copy", rows)
		}
		if got := f.exported(t, t0); !slices.Equal(got, []float64{1, 1}) {
			t.Errorf("exported %v, want both at 1", got)
		}
	})

	t.Run("a copy's call leaves another copy's keys alone", func(t *testing.T) {
		f := newLedger(t)
		other := firing("f9", "r9")
		other.Release.Arr = "radarr"
		f.gate(t, judgement{Now: t0, Copies: []judged{firing("f1", "r1"), other}})
		f.gate(t, judgement{Now: t0.Add(time.Hour), Copies: []judged{quiet(firing("f1", "r1"))}})
		if r := f.rows(t)[other.Release.Finding()]; r.ResolvedAt != 0 {
			t.Errorf("radarr copy's key resolved by a sonarr call: %+v", r)
		}
	})

	t.Run("prune", testAlertPrune)
}

// TestAFindingThatReturns has one line for each thing that can be so in between: whether the
// finding is news then, with the file of before and with one of another group.
func TestAFindingThatReturns(t *testing.T) {
	type told struct{ same, other bool }
	never, always, replaced := told{}, told{same: true, other: true}, told{other: true}
	as := func(a wire.Action) func(judged) judged {
		return func(c judged) judged { c.Release.Action = string(a); return c }
	}
	another := func(a wire.Action) func(judged) judged {
		return func(c judged) judged { c.Release.ReleaseKey = "another"; return as(a)(c) }
	}
	cases := map[string]struct {
		between func(judged) judged
		told    told
	}{
		string(wire.ActionBetterRelease):    {another(wire.ActionBetterRelease), always},
		string(wire.ActionNewerRevision):    {another(wire.ActionNewerRevision), always},
		string(wire.ActionMixedGroupManual): {another(wire.ActionMixedGroupManual), always},
		string(wire.ActionUnverifiable):     {as(wire.ActionUnverifiable), never},
		string(wire.ActionIncomplete):       {as(wire.ActionIncomplete), never},
		string(wire.ActionTheoreticalBest):  {as(wire.ActionTheoreticalBest), never},
		string(wire.ActionNoneAtBest):       {as(wire.ActionNoneAtBest), always},
		string(wire.ActionNoneFiltered):     {as(wire.ActionNoneFiltered), never},
		string(wire.ActionNoneUnobtainable): {as(wire.ActionNoneUnobtainable), never},
		string(wire.ActionNoneNotJudged):    {as(wire.ActionNoneNotJudged), never},
		"in an order nobody can map": {func(c judged) judged {
			c = another(wire.ActionNoneNotJudged)(c)
			c.Release.Cause = "order_not_in_order"
			return c
		}, always},
		"in such an order, with what was known": {func(c judged) judged {
			c = another(wire.ActionNoneNotJudged)(c)
			c.Release.Cause, c.Baseline = "order_not_in_order", true
			return c
		}, never},
		"its file deleted": {func(c judged) judged {
			c.NoFile, c.Release.HeldGroups = true, nil
			return as(wire.ActionNoneNotJudged)(c)
		}, replaced},
		"its show gone from the app": {deleted, replaced},
		"on the ignore list":         {ignored, always},
	}
	for _, a := range wire.Action("").Values() {
		if _, ok := cases[a]; !ok {
			t.Errorf("nobody has decided whether a finding that comes back after %s is news", a)
		}
	}
	for name, tc := range cases {
		for first, begin := range map[string]func(judged) judged{"told": nil, "there at the first check": baseline} {
			for group, want := range map[string]bool{"first": tc.told.same, "another": tc.told.other} {
				t.Run(first+", then "+name+", then there with the files of the "+group+" group", func(t *testing.T) {
					f := newLedger(t)
					c := firing("f1", "r1")
					c.Release.HeldGroups = []string{"first"}
					was := c
					if begin != nil {
						was = begin(c)
					}
					f.gate(t, judgement{Now: t0, Copies: []judged{was}})
					f.gate(t, judgement{Now: t0.Add(time.Hour), Copies: []judged{tc.between(c)}})
					back := t0.Add(2 * time.Hour)
					c.Release.Title, c.Release.HeldGroups = "Renamed", []string{group}
					f.gate(t, judgement{Now: back, Copies: []judged{c}})
					r := f.rows(t)[c.Release.Finding()]
					if got := r.AnnouncedAt == store.MillisOf(back); got != want {
						t.Fatalf("told when it is back: %t, want %t: %+v", got, want, r)
					}
					if want && (r.ResolvedAt != 0 || r.Forfeited || r.Facts.Title != "Renamed") {
						t.Errorf("row %+v, want it open with the facts of then", r)
					}
					f.gate(t, judgement{Now: back.Add(time.Hour), Copies: []judged{c}})
					if again := f.rows(t)[c.Release.Finding()]; again.AnnouncedAt != r.AnnouncedAt {
						t.Errorf("told once more at %v, want it once", again.AnnouncedAt.Time())
					}
				})
			}
		}
	}
}

// TestTheFileOfBefore: what a finding is held against when its file is gone is the last one it
// had, whether that was told or not.
func TestTheFileOfBefore(t *testing.T) {
	f := newLedger(t)
	c := firing("f1", "r1")
	for i, step := range []struct {
		held string
		told bool
	}{
		{"first", true}, {"", false}, {"first", false}, {"second", false}, {"", false}, {"second", false}, {"", false}, {"first", true}, {"", false}, {"first", false},
	} {
		at := t0.Add(time.Duration(i) * time.Hour)
		c.Release.HeldGroups, c.NoFile, c.Release.Action = []string{step.held}, step.held == "", string(wire.ActionBetterRelease)
		if c.NoFile {
			c.Release.Action = string(wire.ActionNoneNotJudged)
		}
		f.gate(t, judgement{Now: at, Copies: []judged{c}})
		if _, r := one(t, f); (r.AnnouncedAt == store.MillisOf(at)) != step.told {
			t.Errorf("step %d with the files of %q: told at %v, want it told then: %t", i, step.held, r.AnnouncedAt.Time(), step.told)
		}
	}
}

func testAlertPrune(t *testing.T) {
	t.Run("a full check that drops an open key's release marks it gone and resolves it, deleting nothing", func(t *testing.T) {
		f := newLedger(t)
		c := firing("f1", "r1")
		f.gate(t, judgement{Now: t0, Copies: []judged{c}})
		at := t0.Add(time.Hour)
		f.fullCheck(t, at, []string{"other"}, quiet(c))
		_, r := one(t, f)
		if r.GoneAt != store.MillisOf(at) || r.ResolvedAt != store.MillisOf(at) {
			t.Errorf("row %+v, want gone_at and resolved_at at %v", r, at)
		}
	})

	t.Run("an open key marked gone whose copy is out of scope stays open until its copy is read", func(t *testing.T) {
		f := newLedger(t)
		c := firing("f1", "r1")
		f.gate(t, judgement{Now: t0, Copies: []judged{c}})
		at := t0.Add(time.Hour)
		f.fullCheck(t, at, []string{"other"})
		if _, r := one(t, f); r.ResolvedAt != 0 || r.GoneAt != store.MillisOf(at) {
			t.Errorf("row %+v, want open and marked gone at %v: the view still holds its copy alerted", r, at)
		}
		if got := f.exported(t, at); !slices.Equal(got, []float64{1}) {
			t.Errorf("exported %v, want [1] while its copy is unread", got)
		}
		read := at.Add(time.Hour)
		f.fullCheck(t, read, []string{"other"}, deleted(c))
		if _, r := one(t, f); r.ResolvedAt != store.MillisOf(read) {
			t.Errorf("row %+v, want resolved at %v by the check that read its deleted copy", r, read)
		}
	})

	t.Run("a later full check prunes a gone key only once its 0 window ended", func(t *testing.T) {
		f := newLedger(t)
		c := firing("f1", "r1")
		f.gate(t, judgement{Now: t0, Copies: []judged{c}})
		resolved := t0.Add(time.Hour)
		f.fullCheck(t, resolved, nil, quiet(c))
		f.fullCheck(t, resolved.Add(12*time.Hour-time.Millisecond), nil, quiet(c))
		if rows := f.rows(t); len(rows) != 1 {
			t.Fatalf("pruned inside the 0 window: %d rows", len(rows))
		}
		f.fullCheck(t, resolved.Add(12*time.Hour), nil, quiet(c))
		if rows := f.rows(t); len(rows) != 0 {
			t.Errorf("ledger holds %+v, want the key pruned", rows)
		}
	})

	t.Run("a forfeited key marked gone is pruned by that full check", func(t *testing.T) {
		f := newLedger(t)
		c := baseline(firing("f1", "r1"))
		f.gate(t, judgement{Now: t0, Copies: []judged{c}})
		f.fullCheck(t, t0.Add(time.Hour), nil, quiet(c))
		if rows := f.rows(t); len(rows) != 0 {
			t.Errorf("ledger holds %+v, want the key pruned", rows)
		}
	})

	t.Run("the prune reads the gone_at MarkGone wrote in the same transaction", func(t *testing.T) {
		f := newLedger(t)
		c := firing("f1", "r1")
		f.gate(t, judgement{Now: t0, Copies: []judged{c}})
		f.gate(t, judgement{Now: t0.Add(time.Hour), Copies: []judged{quiet(c)}})
		f.fullCheck(t, t0.Add(14*time.Hour), nil, quiet(c))
		if rows := f.rows(t); len(rows) != 0 {
			t.Errorf("ledger holds %+v, want the key pruned in the call that marked it", rows)
		}
	})

	t.Run("a key with a release still listed is never marked gone", func(t *testing.T) {
		f := newLedger(t)
		c := firing("f1", "r1", "r2")
		f.gate(t, judgement{Now: t0, Copies: []judged{c}})
		f.gate(t, judgement{Now: t0.Add(time.Hour), Copies: []judged{quiet(c)}})
		f.fullCheck(t, t0.Add(14*time.Hour), []string{"r2"}, quiet(c))
		if _, r := one(t, f); r.GoneAt != 0 {
			t.Errorf("gone_at %v, want unset while r2 is listed", r.GoneAt.Time())
		}
	})

	t.Run("a quick check marks and prunes nothing", func(t *testing.T) {
		f := newLedger(t)
		c := firing("f1", "r1")
		f.gate(t, judgement{Now: t0, Copies: []judged{c}})
		f.fullCheck(t, t0.Add(time.Hour), nil, quiet(c))
		before := f.dump(t)
		f.gate(t, judgement{Now: t0.Add(20 * time.Hour), Copies: []judged{quiet(c)}})
		if after := f.dump(t); after != before {
			t.Errorf("a quick check changed the ledger:\n%s\nwant\n%s", after, before)
		}
	})

	t.Run("a release restored at the next full check clears gone_at and keeps the key", func(t *testing.T) {
		f := newLedger(t)
		c := firing("f1", "r1")
		f.gate(t, judgement{Now: t0, Copies: []judged{c}})
		f.fullCheck(t, t0.Add(time.Hour), nil, deleted(c))
		f.fullCheck(t, t0.Add(14*time.Hour), []string{"r1"}, c)
		_, r := one(t, f)
		if r.GoneAt != 0 || r.ResolvedAt != store.MillisOf(t0.Add(time.Hour)) {
			t.Errorf("row %+v, want gone_at cleared and the key still resolved", r)
		}
		if got := f.exported(t, t0.Add(14*time.Hour)); len(got) != 0 {
			t.Errorf("exported %v, want nothing for the restored release", got)
		}
	})
}

func TestReleaseFindingLines(t *testing.T) {
	var buf bytes.Buffer
	prev := slog.Default()
	slog.SetDefault(slog.New(slog.NewJSONHandler(&buf, &slog.HandlerOptions{Level: slog.LevelDebug})))
	t.Cleanup(func() { slog.SetDefault(prev) })

	f := newLedger(t)
	c := firing("f1", "r1")
	c.Release.Season, c.Release.Title, c.Release.RecommendedGroup = 2, "A *show*\nforged", "[Group]"
	c.Release.HeldGroups, c.Release.SeadexURL = []string{"Other", "Third"}, "https://releases.moe/21"
	c.Release.ArrURL, c.Release.NyaaURL = "http://sonarr:8989/series/a-show", "https://nyaa.si/view/(1)"
	c.Release.ABURL, c.Release.ABTracker = "https://animebytes.tv/torrents.php?id=1&torrentid=2", "AnimeBytes"
	mixed := firing("f2", "r2")
	mixed.Release.AniListID, mixed.Release.Action = 40, string(wire.ActionMixedGroupManual)
	c.details = func(r *Release) error {
		r.Tags, r.InfoHash = []string{"1080p", "dual-audio"}, "0123456789abcdef0123456789abcdef01234567"
		return nil
	}
	b1, b2 := baseline(firing("b1", "x")), baseline(firing("b2", "y"))
	b1.Release.AniListID, b2.Release.AniListID = 30, 31
	f.gate(t, judgement{Now: t0, Copies: []judged{b1, b2}})
	f.gate(t, judgement{Now: t0, Copies: []judged{b1, b2}})
	f.gate(t, judgement{Now: t0, Copies: []judged{c}})
	repeat := func() {
		storetest.Read(t, f.st, func(r *store.ReadTx) error { return f.t.Repeat(r, t0.Add(time.Hour)) })
	}
	repeat()
	f.gate(t, judgement{Now: t0.Add(time.Hour), Copies: []judged{quiet(c)}})
	f.gate(t, judgement{Now: t0.Add(time.Hour), Copies: []judged{mixed}})
	repeat()

	var lines []map[string]any
	for l := range strings.SplitSeq(strings.TrimSpace(buf.String()), "\n") {
		var m map[string]any
		if err := json.Unmarshal([]byte(l), &m); err != nil {
			t.Fatalf("line %q: %v", l, err)
		}
		lines = append(lines, m)
	}
	want := []struct {
		msg, level string
		attrs      map[string]any
	}{
		{"finding.release.baselined", "INFO", map[string]any{"forfeited": float64(2)}},
		{"finding.release.exported", "WARN", map[string]any{
			"standing": float64(1), "class": "better_release", "al_id": "21", "arr": "sonarr", "season": "2", "finding_id": keyOf(21, "sonarr", "f1"),
			"title": "A *show* forged", "recommended_group": "[Group]", "held_groups": "Other, Third",
			"seadex_tags": "best · 1080p · dual-audio", "info_hash": "0123456789abcdef0123456789abcdef01234567",
			"public_tracker": "AnimeTosho", "ab_tracker": "AnimeBytes", "seadex_url": "https://releases.moe/21",
			"arr_url": "http://sonarr:8989/series/a-show", "nyaa_url": "https://nyaa.si/view/%281%29", "public_url": "https://animetosho.org/view/1",
			"ab_url": "https://animebytes.tv/torrents.php?id=1&torrentid=2", "entry_url": "https://scout.example/entries/21",
		}},
		{"finding.release.stands", "WARN", map[string]any{"standing": float64(1), "stood_seconds": float64(3600)}},
		{"finding.release.resolved", "INFO", map[string]any{"standing": float64(0)}},
		{"finding.release.exported", "INFO", map[string]any{"class": "mixed_group", "al_id": "40"}},
		{"finding.release.stands", "INFO", map[string]any{"class": "mixed_group", "al_id": "40", "standing": float64(1)}},
	}
	if len(lines) != len(want) {
		t.Fatalf("logged %d lines %v, want %d", len(lines), lines, len(want))
	}
	for i, w := range want {
		if lines[i]["msg"] != w.msg || lines[i]["level"] != w.level {
			t.Errorf("line %d: %v %v, want %s %q", i, lines[i]["level"], lines[i]["msg"], w.level, w.msg)
		}
		for k, v := range w.attrs {
			if lines[i][k] != v {
				t.Errorf("line %d %s = %v, want %v", i, k, lines[i][k], v)
			}
		}
	}
	if _, ok := lines[0]["class"]; ok {
		t.Errorf("baseline line carries finding attributes: %v", lines[0])
	}
	// What the line has had since before there was a store, for whoever filters by it.
	for _, name := range []string{
		"title", "al_id", "arr", "arr_url", "season", "episodes", "scope", "approx", "matched_by", "current_tier", "recommended_group",
		"recommended_groups", "alt_groups", "tracker", "resolution", "codec", "kind", "classification_reason", "release_url", "release_urls",
		"nyaa_url", "public_url", "public_tracker", "ab_url", "ab_tracker", "info_hash", "current_revision", "recommended_revision", "seadex_tags", "status",
	} {
		if _, ok := lines[1][name]; !ok {
			t.Errorf("the line of a finding lacks %s", name)
		}
	}
	// A rule over the log takes another set of labels for another finding, which would never end.
	same := func(line map[string]any) map[string]any {
		out := maps.Clone(line)
		for _, k := range []string{"time", "level", "msg", "standing", "stood_seconds"} {
			delete(out, k)
		}
		return out
	}
	for _, i := range []int{2, 3} {
		if got, want := same(lines[i]), same(lines[1]); !maps.Equal(got, want) {
			t.Errorf("%s carries %v, want the fields of its first line %v", lines[i]["msg"], got, want)
		}
	}
}
