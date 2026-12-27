package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"net/http"
	"os"
	"reflect"
	"slices"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/cplieger/bolttable"
	"github.com/cplieger/go/keyenc"
	"github.com/cplieger/go/slogx/capture"
	"github.com/cplieger/go/textsafe"
	"github.com/cplieger/seadex-scout/internal/arrwalk"
	"github.com/cplieger/seadex-scout/internal/degradation"
	"github.com/cplieger/seadex-scout/internal/finding"
	"github.com/cplieger/seadex-scout/internal/grablog"
	"github.com/cplieger/seadex-scout/internal/indexer"
	"github.com/cplieger/seadex-scout/internal/library"
	"github.com/cplieger/seadex-scout/internal/overrides"
	"github.com/cplieger/seadex-scout/internal/passes"
	"github.com/cplieger/seadex-scout/internal/release"
	"github.com/cplieger/seadex-scout/internal/scout"
	"github.com/cplieger/seadex-scout/internal/seadex"
	"github.com/cplieger/seadex-scout/internal/settings"
	"github.com/cplieger/seadex-scout/internal/store"
	"github.com/cplieger/seadex-scout/internal/triage"
	"github.com/cplieger/seadex-scout/internal/view"
	"github.com/cplieger/seadex-scout/internal/wire"
	"go.etcd.io/bbolt"
	"pgregory.net/rapid"
)

var (
	opTestCopies = store.Op{Name: "test.copies", Kind: store.KindPublish}
	opTestInputs = store.Op{Name: "test.inputs", Kind: store.KindPublish}
)

func judgedCopy(item int) view.Copy {
	return view.Copy{
		Shape: view.ShapeJudged, Item: item, Title: fmt.Sprintf("item %d", item),
		Judged: view.Judged{Verdict: "have_best", Action: "none"},
	}
}

const gib = int64(1) << 30

// inputSubjects are the table prefixes of every input, copy, feed and ledger
// row, which a pass that cannot establish its set writes none of.
var inputSubjects = []byte{
	store.Catalogue.Prefix, store.CatalogueMeta.Prefix, store.Library.Prefix, store.LibraryMeta.Prefix,
	store.Mapping.Prefix, store.MappingMeta.Prefix, store.SeadexTags.Prefix,
	store.Copies.Prefix, store.ViewMeta.Prefix,
	store.FeedItems.Prefix, store.FeedGenerations.Prefix, store.LedgerFeed.Prefix, store.LedgerAlerts.Prefix,
}

// skipFixture is two series and two movies, one of each at SeaDex's best.
func skipFixture() libraryFixture {
	return libraryFixture{
		copies: []fixtureCopy{
			{ID: 1, Group: bestGroup, Size: gib},
			{ID: 2, Group: otherGroup, Size: gib},
			{ID: 1001, Group: bestGroup, Size: gib},
			{ID: 1002, Group: otherGroup, Size: gib},
		},
		entries: map[int]int64{1: gib, 2: gib, 1001: gib, 1002: gib},
	}
}

func copiesOf(all map[view.Key]view.Copy, arr string) map[view.Key]view.Copy {
	out := map[view.Key]view.Copy{}
	for k, c := range all {
		if k.Arr == arr {
			out[k] = c
		}
	}
	return out
}

// firstFullCheck serves f and runs the first full check, which must judge
// every copy f lists.
func firstFullCheck(t harnessT, p *passHarness, f *libraryFixture) map[view.Key]view.Copy {
	t.Helper()
	f.serve(t, p.up, p.clock.now())
	if rep := p.run(t.Context(), passes.KindFull); rep.Failed || len(rep.Skipped) != 0 {
		t.Fatalf("the first full check = %+v, want a clean pass", rep)
	}
	got := p.copies(t)
	if len(got) != len(f.copies) {
		t.Fatalf("the first full check judged %d copies, want %d: %v", len(got), len(f.copies), got)
	}
	return got
}

// TestFullCheckSkipsArr runs full checks in which Sonarr's walk errors or
// lists nothing, and Radarr's list shrinks.
func TestFullCheckSkipsArr(t *testing.T) {
	skips := []struct {
		fail func(u *upstreamFakes)
		name string
		want scout.SkippedArr
	}{
		{
			name: "a 503 is walk-failed with arr_status transient",
			fail: func(u *upstreamFakes) { u.failLists(0, http.StatusServiceUnavailable, 0) },
			want: scout.SkippedArr{Arr: library.ArrSonarr, Reason: scout.SkipWalkFailed, Failure: arrwalk.ArrFailure{
				Code: arrwalk.FailureStatus, Status: http.StatusServiceUnavailable, Transient: true,
			}},
		},
		{
			name: "a refused port is walk-failed with arr_unreachable refused",
			fail: func(u *upstreamFakes) { u.sonarr.Close() },
			want: scout.SkippedArr{Arr: library.ArrSonarr, Reason: scout.SkipWalkFailed, Failure: arrwalk.ArrFailure{
				Code: arrwalk.FailureUnreachable, Cause: "refused",
			}},
		},
		{
			name: "an empty list is walk-empty",
			fail: func(u *upstreamFakes) { u.setSeries() },
			want: scout.SkippedArr{Arr: library.ArrSonarr, Reason: scout.SkipWalkEmpty},
		},
	}
	for _, tc := range skips {
		t.Run(tc.name, func(t *testing.T) {
			up := newUpstreamFakes(t)
			p := newPassHarness(t, up, harnessOptions{})
			f := skipFixture()
			before := firstFullCheck(t, p, &f)
			sonarrRows := p.libraryItems(t, library.ArrSonarr)

			up.setMovies(fakeMovie{File: new(fixtureCopy{ID: 1001, Group: bestGroup, Size: gib}.file()), Title: "Movie 1001", ID: 1001, TMDBID: 10010})
			tc.fail(up)
			p.clock.advance(time.Hour)
			rep := p.run(t.Context(), passes.KindFull)

			if len(rep.Skipped) != 1 {
				t.Fatalf("skipped = %+v, want only %+v", rep.Skipped, tc.want)
			}
			got := rep.Skipped[0]
			got.Failure = arrwalk.ArrFailure{Code: got.Failure.Code, Status: got.Failure.Status, Transient: got.Failure.Transient, Cause: got.Failure.Cause}
			if got != tc.want {
				t.Errorf("skipped = %+v, want %+v", got, tc.want)
			}
			if after := p.libraryItems(t, library.ArrSonarr); !reflect.DeepEqual(after, sonarrRows) {
				t.Errorf("sonarr's library rows = %v, want them kept as %v", after, sonarrRows)
			}
			after := p.copies(t)
			if s := copiesOf(after, library.ArrSonarr); !reflect.DeepEqual(s, copiesOf(before, library.ArrSonarr)) {
				t.Errorf("sonarr's copies = %v, want them kept as they were", s)
			}
			if radarr := slices.Collect(maps.Keys(p.libraryItems(t, library.ArrRadarr))); !slices.Equal(radarr, []int{1001}) {
				t.Errorf("radarr's library = %v, want its new list [1001]", radarr)
			}
			if r := slices.Collect(maps.Keys(copiesOf(after, library.ArrRadarr))); len(r) != 1 || r[0] != (view.Key{Arr: library.ArrRadarr, AniListID: 1001}) {
				t.Errorf("radarr's copies = %v, want only movie 1001's", r)
			}
		})
	}

	t.Run("a pass with every arr skipped writes no input, copy or feed row", func(t *testing.T) {
		up := newUpstreamFakes(t)
		p := newPassHarness(t, up, harnessOptions{})
		f := skipFixture()
		before := firstFullCheck(t, p, &f)
		rev := p.rev(t)
		up.failLists(0, http.StatusServiceUnavailable, http.StatusServiceUnavailable)
		p.clock.advance(time.Hour)
		rep := p.run(t.Context(), passes.KindFull)
		var arrs []string
		for _, s := range rep.Skipped {
			arrs = append(arrs, s.Arr)
		}
		if slices.Sort(arrs); !slices.Equal(arrs, []string{library.ArrRadarr, library.ArrSonarr}) {
			t.Errorf("skipped arrs = %v, want both", arrs)
		}
		for _, subs := range p.changesSince(t, rev) {
			for _, sub := range subs {
				if slices.Contains(inputSubjects, sub[0]) {
					t.Errorf("the pass wrote the row %x", sub)
				}
			}
		}
		if after := p.copies(t); !reflect.DeepEqual(after, before) {
			t.Errorf("copies = %v, want them as they were", after)
		}
	})

	t.Run("a non-empty list replaces the arr's library exactly as returned", func(t *testing.T) {
		base := t.TempDir()
		ids := []int{1, 2, 3, 4, 5, 6}
		rapid.Check(t, func(rt *rapid.T) {
			dir, err := os.MkdirTemp(base, "run")
			if err != nil {
				rt.Fatal(err)
			}
			up := newUpstreamFakes(rt)
			p := openPassHarness(rt, dir, up, harnessOptions{})
			movie := fixtureCopy{ID: 1001, Group: bestGroup, Size: gib}
			f := libraryFixture{entries: map[int]int64{movie.ID: gib}, copies: []fixtureCopy{movie}}
			for _, id := range ids {
				f.copies = append(f.copies, fixtureCopy{ID: id, Group: rapid.SampledFrom([]string{bestGroup, otherGroup}).Draw(rt, "group"), Size: gib})
				f.entries[id] = gib
			}
			firstFullCheck(rt, p, &f)

			kept := rapid.SliceOfNDistinct(rapid.SampledFrom(ids), 1, -1, rapid.ID).Draw(rt, "listed")
			slices.Sort(kept)
			listed := []fixtureCopy{movie}
			for _, c := range f.copies {
				if slices.Contains(kept, c.ID) {
					listed = append(listed, c)
				}
			}
			up.setLibrary(listed)
			p.clock.advance(time.Hour)
			if rep := p.run(rt.Context(), passes.KindFull); len(rep.Skipped) != 0 {
				rt.Fatalf("skipped = %+v, want none", rep.Skipped)
			}
			rows := slices.Sorted(maps.Keys(p.libraryItems(rt, library.ArrSonarr)))
			if !slices.Equal(rows, kept) {
				rt.Errorf("sonarr's library = %v, want the list %v", rows, kept)
			}
			var copies []int
			for k := range p.copies(rt) {
				if k.Arr == library.ArrSonarr {
					copies = append(copies, k.AniListID)
				}
			}
			if slices.Sort(copies); !slices.Equal(copies, kept) {
				rt.Errorf("copies = %v, want those of the list %v", copies, kept)
			}
		})
	})

	t.Run("a series that comes back is judged with a new state_since", func(t *testing.T) {
		up := newUpstreamFakes(t)
		p := newPassHarness(t, up, harnessOptions{})
		f := skipFixture()
		firstFullCheck(t, p, &f)
		back := view.Key{Arr: library.ArrSonarr, AniListID: 2}

		up.setLibrary([]fixtureCopy{f.copies[0], f.copies[2], f.copies[3]})
		p.clock.advance(time.Hour)
		p.run(t.Context(), passes.KindFull)
		if _, ok := p.copies(t)[back]; ok {
			t.Fatalf("series 2's copy survived a list without it")
		}

		up.setLibrary(f.copies)
		p.clock.advance(time.Hour)
		at := p.clock.now()
		p.run(t.Context(), passes.KindFull)
		c, ok := p.copies(t)[back]
		if !ok {
			t.Fatalf("series 2 came back with no copy")
		}
		if !c.StateSince.Equal(at) || c.LastChange != view.ChangeAdded || c.Baseline {
			t.Errorf("series 2's copy = state_since %v, last_change %q, baseline %v; want %v, added, not baseline",
				c.StateSince, c.LastChange, c.Baseline, at)
		}
	})
}

// drawFixture draws a library over series 1 to 4 and movies 1001 to 1003:
// which items the arrs list, each one's group and size, and which ids
// SeaDex lists with the size of its best.
func drawFixture(t *rapid.T, label string) libraryFixture {
	ids := []int{1, 2, 3, 4, 1001, 1002, 1003}
	sizes := rapid.SampledFrom([]int64{gib, 2 * gib})
	f := libraryFixture{entries: map[int]int64{}}
	for _, id := range rapid.SliceOfNDistinct(rapid.SampledFrom(ids), 1, -1, rapid.ID).Draw(t, label+" listed") {
		f.copies = append(f.copies, fixtureCopy{
			ID: id, Group: rapid.SampledFrom([]string{bestGroup, otherGroup}).Draw(t, label+" group"), Size: sizes.Draw(t, label+" size"),
		})
	}
	for _, id := range rapid.SliceOfDistinct(rapid.SampledFrom(ids), rapid.ID).Draw(t, label+" on seadex") {
		f.entries[id] = sizes.Draw(t, label+" best size")
	}
	return f
}

// TestRestateWritesNothing reaches a store state through one or two full
// checks, then runs a pass over the same fetched inputs at the same fake
// time: the publish changes no row the change feed records.
func TestRestateWritesNothing(t *testing.T) {
	base := t.TempDir()
	rapid.Check(t, func(rt *rapid.T) {
		dir, err := os.MkdirTemp(base, "run")
		if err != nil {
			rt.Fatal(err)
		}
		up := newUpstreamFakes(rt)
		p := openPassHarness(rt, dir, up, harnessOptions{})
		for i := range rapid.IntRange(1, 2).Draw(rt, "passes") {
			f := drawFixture(rt, fmt.Sprintf("pass %d", i))
			f.serve(rt, up, p.clock.now())
			p.run(rt.Context(), passes.KindFull)
			p.clock.advance(time.Hour)
		}
		// A health streak moves on each repeat until it escalates, so the
		// restate starts once every streak has.
		for range degradation.ReconcileEscalationThreshold {
			p.run(rt.Context(), passes.KindFull)
		}
		kind := rapid.SampledFrom([]passes.Kind{passes.KindFull, passes.KindQuick, passes.KindReevaluate}).Draw(rt, "restate")
		if kind == passes.KindFull {
			p.run(rt.Context(), passes.KindFull)
		}
		copies, sonarr, radarr, rev := p.copies(rt), p.libraryItems(rt, library.ArrSonarr), p.libraryItems(rt, library.ArrRadarr), p.rev(rt)

		p.run(rt.Context(), kind)
		for _, subs := range p.changesSince(rt, rev) {
			// The pass's end writes the calls it made, which is no publish.
			subs = slices.DeleteFunc(subs, func(s bolttable.Subject) bool { return s[0] == store.CallBuckets.Prefix })
			if len(subs) != 0 {
				rt.Errorf("the %s restate recorded %x", kind, subs)
			}
		}
		if got := p.copies(rt); !reflect.DeepEqual(got, copies) {
			rt.Errorf("the %s restate changed the copies:\n got %v\nwant %v", kind, got, copies)
		}
		if got := p.libraryItems(rt, library.ArrSonarr); !reflect.DeepEqual(got, sonarr) {
			rt.Errorf("the %s restate changed sonarr's library", kind)
		}
		if got := p.libraryItems(rt, library.ArrRadarr); !reflect.DeepEqual(got, radarr) {
			rt.Errorf("the %s restate changed radarr's library", kind)
		}
	})
}

// TestRestateYieldsOnlyRealChanges judges a library, changes it in k
// generated places, and reads the copy subjects of the next full check's
// change: exactly the copies whose held release, file size or SeaDex offer
// changed, or that left their arr's list.
func TestRestateYieldsOnlyRealChanges(t *testing.T) {
	base := t.TempDir()
	ids := []int{1, 2, 3, 4, 1001, 1002, 1003}
	rapid.Check(t, func(rt *rapid.T) {
		dir, err := os.MkdirTemp(base, "run")
		if err != nil {
			rt.Fatal(err)
		}
		up := newUpstreamFakes(rt)
		p := openPassHarness(rt, dir, up, harnessOptions{})
		f := libraryFixture{entries: map[int]int64{}}
		for _, id := range ids {
			f.copies = append(f.copies, fixtureCopy{ID: id, Group: rapid.SampledFrom([]string{bestGroup, otherGroup}).Draw(rt, "group"), Size: gib})
			f.entries[id] = rapid.SampledFrom([]int64{gib, 2 * gib}).Draw(rt, "best size")
		}
		firstFullCheck(rt, p, &f)

		next := libraryFixture{copies: slices.Clone(f.copies), entries: maps.Clone(f.entries)}
		dropped := map[int]bool{}
		for range rapid.IntRange(1, 6).Draw(rt, "k") {
			i := rapid.IntRange(0, len(next.copies)-1).Draw(rt, "copy")
			c := &next.copies[i]
			switch rapid.SampledFrom([]string{"group", "size", "offer", "drop"}).Draw(rt, "change") {
			case "group":
				c.Group = map[string]string{bestGroup: otherGroup, otherGroup: bestGroup}[c.Group]
			case "size":
				c.Size = map[int64]int64{gib: 3 * gib, 3 * gib: gib}[c.Size]
			case "offer":
				next.entries[c.ID] = map[int64]int64{gib: 2 * gib, 2 * gib: gib}[next.entries[c.ID]]
			case "drop":
				dropped[c.ID] = true
			}
		}
		var listed []fixtureCopy
		perArr := map[string]int{}
		for _, c := range next.copies {
			if !dropped[c.ID] {
				listed = append(listed, c)
				perArr[c.arr()]++
			}
		}
		if perArr[library.ArrSonarr] == 0 || perArr[library.ArrRadarr] == 0 {
			rt.Skip("an arr that lists nothing is skipped, TestFullCheckSkipsArr's case")
		}
		next.copies = listed

		want := map[view.Key]bool{}
		for i, c := range f.copies {
			if dropped[c.ID] || next.entries[c.ID] != f.entries[c.ID] {
				want[c.key()] = true
				continue
			}
			for _, n := range next.copies {
				if n.ID == c.ID && (n.Group != f.copies[i].Group || n.Size != f.copies[i].Size) {
					want[c.key()] = true
				}
			}
		}

		before := p.copies(rt)
		rev := p.rev(rt)
		next.serve(rt, up, p.clock.now())
		p.clock.advance(time.Hour)
		p.run(rt.Context(), passes.KindFull)
		after := p.copies(rt)
		got := map[view.Key]bool{}
		for k, c := range before {
			if a, ok := after[k]; !ok || a.Version != c.Version {
				got[k] = true
			}
		}
		if !maps.Equal(got, want) {
			rt.Errorf("changed copies = %v, want %v", slices.Collect(maps.Keys(got)), slices.Collect(maps.Keys(want)))
		}
		subjects := map[string]bool{}
		for _, subs := range p.changesSince(rt, rev) {
			for _, sub := range subs {
				if sub[0] == store.Copies.Prefix {
					subjects[string(sub)] = true
				}
			}
		}
		if len(subjects) != len(want) {
			rt.Errorf("the change feed holds %d copy subjects, want one per changed copy, %d", len(subjects), len(want))
		}
	})
}

// TestPublishStateFields runs full checks that change one copy at a time,
// and steps the fake clock back an hour, then forward a day and back 23
// hours.
func TestPublishStateFields(t *testing.T) {
	up := newUpstreamFakes(t)
	p := newPassHarness(t, up, harnessOptions{})
	f := libraryFixture{
		copies: []fixtureCopy{
			{ID: 1, Group: bestGroup, Size: gib},
			{ID: 2, Group: bestGroup, Size: gib},
			{ID: 1001, Group: otherGroup, Size: gib},
		},
		entries: map[int]int64{1: gib, 2: gib, 1001: gib},
	}
	series1, series2 := f.copies[0].key(), f.copies[1].key()
	movie := f.copies[2].key()
	t0 := p.clock.now()

	first := firstFullCheck(t, p, &f)
	var seq0 uint64
	for k, c := range first {
		if !c.Baseline || c.LastChange != view.ChangeAdded || !c.StateSince.Equal(t0) || c.StateSeq == 0 {
			t.Errorf("%v after the first pass = baseline %v, %q at %v seq %d; want baseline, added at %v, a seq",
				k, c.Baseline, c.LastChange, c.StateSince, c.StateSeq, t0)
		}
		if seq0 == 0 {
			seq0 = c.StateSeq
		} else if c.StateSeq != seq0 {
			t.Errorf("%v has state_seq %d, want the first publish's one value %d", k, c.StateSeq, seq0)
		}
	}
	if c := first[movie]; c.Judged.Action != string(wire.ActionBetterRelease) || c.Judged.Finding == "" {
		t.Fatalf("movie 1001, holding a release SeaDex does not list, = action %q finding %q; want better_release with a finding",
			c.Judged.Action, c.Judged.Finding)
	}

	step := func(name string, change func()) map[view.Key]view.Copy {
		t.Helper()
		change()
		f.serve(t, up, p.clock.now())
		if rep := p.run(t.Context(), passes.KindFull); rep.Failed || len(rep.Skipped) != 0 {
			t.Fatalf("%s: the full check = %+v, want a clean pass", name, rep)
		}
		return p.copies(t)
	}

	sized := step("a held file's size changes", func() {
		p.clock.advance(time.Hour)
		f.copies[0].Size = 2 * gib
	})
	if c := sized[series1]; !c.StateSince.Equal(t0) || c.StateSeq != seq0 || c.LastChange != view.ChangeAdded || !c.Baseline || c.Version <= first[series1].Version {
		t.Errorf("series 1 after a size change = %v seq %d %q baseline %v version %d; want its state kept (%v, %d, added, baseline) and a higher version than %d",
			c.StateSince, c.StateSeq, c.LastChange, c.Baseline, c.Version, t0, seq0, first[series1].Version)
	}
	if !reflect.DeepEqual(sized[series2], first[series2]) {
		t.Errorf("series 2, judged again with the same result, = %+v; want it unchanged from %+v", sized[series2], first[series2])
	}

	t2 := t0.Add(2 * time.Hour)
	found := step("series 2 now holds a release SeaDex does not list", func() {
		p.clock.advance(time.Hour)
		f.copies[1].Group = otherGroup
	})
	c := found[series2]
	if !c.StateSince.Equal(t2) || c.StateSeq <= seq0 || c.LastChange != view.ChangeFound || c.Baseline {
		t.Errorf("series 2 after its finding = %v seq %d %q baseline %v; want %v, a seq above %d, found, not baseline",
			c.StateSince, c.StateSeq, c.LastChange, c.Baseline, t2, seq0)
	}
	seq2 := c.StateSeq

	back := t0.Add(time.Hour)
	resolved := step("the clock steps back an hour and movie 1001 gets the best", func() {
		p.clock.advance(-time.Hour)
		f.copies[2].Group = bestGroup
	})
	c = resolved[movie]
	if !c.StateSince.Equal(back) || c.StateSeq <= seq2 || c.LastChange != view.ChangeResolved {
		t.Errorf("movie 1001 after the step back = %v seq %d %q; want the wall clock %v, a seq above %d, resolved",
			c.StateSince, c.StateSeq, c.LastChange, back, seq2)
	}
	seq3 := c.StateSeq

	ahead := back.Add(24 * time.Hour)
	forward := step("a day ahead, series 2 gets the best", func() {
		p.clock.advance(24 * time.Hour)
		f.copies[1].Group = bestGroup
	})
	c = forward[series2]
	if !c.StateSince.Equal(ahead) || c.StateSeq <= seq3 || c.LastChange != view.ChangeResolved {
		t.Errorf("series 2 a day ahead = %v seq %d %q; want %v, a seq above %d, resolved", c.StateSince, c.StateSeq, c.LastChange, ahead, seq3)
	}
	seq4 := c.StateSeq

	behind := ahead.Add(-23 * time.Hour)
	stepped := step("the clock steps back a day and series 1 loses the best", func() {
		p.clock.advance(-23 * time.Hour)
		f.copies[0].Group = otherGroup
	})
	c = stepped[series1]
	if !c.StateSince.Equal(behind) || c.StateSeq <= seq4 || c.LastChange != view.ChangeFound {
		t.Errorf("series 1 after the clock stepped back = %v seq %d %q; want the wall clock %v, a seq above %d, found",
			c.StateSince, c.StateSeq, c.LastChange, behind, seq4)
	}
}

// modelCopy is what the pass model says one copy row holds.
type modelCopy struct {
	since    time.Time
	shape    view.Shape
	change   view.LastChange
	verdict  string
	action   string
	held     fixtureCopy
	offer    int64
	finding  bool
	baseline bool
	// stale marks a copy judged against a stored catalogue because the
	// pass's own fetch failed (stale_inputs).
	stale bool
}

// state is the part of the row whose change begins a new state.
func (c *modelCopy) state() [4]string {
	return [4]string{string(c.shape), c.verdict, c.action, fmt.Sprint(c.finding)}
}

// passModel is the store as the passes should leave it: each arr's stored
// list, the stored catalogue, the copies and the dismissed ones.
type passModel struct {
	library   map[string]map[int]fixtureCopy
	catalogue map[int]int64
	// partial is the series whose last walk failed their episode files.
	partial   map[int]bool
	copies    map[view.Key]modelCopy
	dismissed map[view.Key]bool
	// moved is the movie entries an override routes to a TMDB movie no arr
	// lists.
	moved map[int]bool
	// kept is the copies a publish kept unjudged, a partial series' ones, row
	// or no row; a full check clears it before its publish, and only its
	// sweep reads it.
	kept map[view.Key]bool
	// retries is how many full checks have run without publishing before one
	// did.
	retries int
	// stale says the last full check's SeaDex fetch failed.
	stale bool
	// ready says a full check has published in this process; the restart
	// after an unknown commit clears it.
	ready bool
	// whole says a full check stored a whole catalogue, the only stored
	// catalogue a failed fetch falls back on; an entry re-check adds records
	// without one.
	whole bool
	// dualAudio is the saved require_dual_audio filter.
	dualAudio bool
}

// standing is the dismissals a read returns: each stored row whose copy
// exists and holds a finding. A fixture entry's best never changes its
// release, so a finding that stays keeps its release_key.
func (m *passModel) standing() map[view.Key]bool {
	out := map[view.Key]bool{}
	for k := range m.dismissed {
		if c, ok := m.copies[k]; ok && c.finding {
			out[k] = true
		}
	}
	return out
}

// sweep deletes every stored row that no longer stands, as a full check's
// publish does, but for a row whose copy is absent while its arr stands or
// the check kept it: the publish had no evidence that copy ended.
func (m *passModel) sweep(stand map[string]bool) {
	kept := m.standing()
	for k := range m.dismissed {
		if _, ok := m.copies[k]; !ok && (stand[k.Arr] || m.kept[k]) {
			kept[k] = true
		}
	}
	m.dismissed = kept
}

// verify is the entry open check of id against what the arrs serve now:
// each copy's answer, gone when the arr no longer lists the item, same when
// it serves the stored row, and updated otherwise. It changes nothing.
func (m *passModel) verify(id int, served []fixtureCopy) map[view.Key]scout.CheckAnswer {
	answers := map[view.Key]scout.CheckAnswer{}
	for k := range m.copies {
		if k.AniListID != id {
			continue
		}
		item := itemOf(k)
		i := slices.IndexFunc(served, func(c fixtureCopy) bool { return c.arr() == k.Arr && c.ID == item })
		switch {
		case i < 0:
			answers[k] = scout.CheckGone
		case served[i] == m.library[k.Arr][item] && !m.partial[item]:
			answers[k] = scout.CheckSame
		default:
			answers[k] = scout.CheckUpdated
		}
	}
	return answers
}

// recheck applies the entry re-check of id, under a stored mapping, while
// SeaDex serves served and the arrs list listed. It always publishes, so its
// feed pass decides offerings, but without a record for id it judges
// nothing. With one, each stored item routing to id that the arr still
// lists replaces its stored row, read whole, and id's copy of it, and every
// listed entry's stored copy naming it, is judged again; an item the arr no
// longer lists loses its row and every copy naming it, with their
// dismissals.
func (m *passModel) recheck(now time.Time, id int, served map[int]int64, listed []fixtureCopy) (changed, began map[view.Key]bool) {
	changed, began = map[view.Key]bool{}, map[view.Key]bool{}
	offer, ok := served[id]
	if !ok {
		return changed, began
	}
	m.catalogue[id] = offer
	baseline := len(m.copies) == 0
	for arr, items := range m.library {
		for item := range items {
			ids := m.routedTo(arr, item)
			if !slices.Contains(ids, id) {
				continue
			}
			naming := m.naming(arr, item)
			i := slices.IndexFunc(listed, func(c fixtureCopy) bool { return c.arr() == arr && c.ID == item })
			delete(m.partial, item)
			if i < 0 {
				delete(items, item)
				for _, k := range naming {
					delete(m.copies, k)
					delete(m.dismissed, k)
				}
				continue
			}
			items[item] = listed[i]
			inCatalogue := slices.DeleteFunc(slices.Clone(ids), func(id int) bool { _, ok := m.catalogue[id]; return !ok })
			for _, other := range ids {
				k := view.Key{Arr: arr, AniListID: other}
				if _, had := m.copies[k]; other != id && (!had || !slices.Contains(inCatalogue, other)) {
					continue
				}
				if hasCopy(arr, item, other, inCatalogue) {
					m.publishCopy(now, false, baseline, k, item, listed[i], changed, began)
				}
			}
		}
	}
	return changed, began
}

// firstCheckRetries is how many full checks the quick checks run in their
// place until one publishes (scout's reconcileRetryLatch).
const firstCheckRetries = 4

// fullCheck applies a full check that ran to its end: SeaDex serves
// entries, the arrs list copies with each walk answering as outcomes says,
// and the series in partial fail their episode files. A check that cannot
// establish its set changes nothing; m.ready says whether one published.
func (m *passModel) fullCheck(now time.Time, entries map[int]int64, copies []fixtureCopy, outcomes map[string]arrOutcome, partial []int) (changed, began map[view.Key]bool) {
	lists := map[string]map[int]fixtureCopy{library.ArrSonarr: {}, library.ArrRadarr: {}}
	for _, c := range copies {
		lists[c.arr()][c.ID] = c
	}
	replaced := 0
	for arr, list := range lists {
		if outcomes[arr] == walkList && len(list) > 0 {
			replaced++
		}
	}
	// SeaDex is never empty, so seadexapi refuses an empty catalogue as a
	// failed fetch: with a whole stored catalogue the pass judges against it,
	// with none it cannot establish its set.
	failed := len(entries) == 0
	if replaced == 0 || failed && !m.whole {
		m.stale = m.stale || replaced > 0
		return nil, nil
	}
	m.stale, m.ready = failed, true
	baseline := len(m.copies) == 0
	if !failed {
		m.catalogue, m.whole = maps.Clone(entries), true
	}
	stand := map[string]bool{}
	for arr, list := range lists {
		if outcomes[arr] != walkList || len(list) == 0 {
			stand[arr] = true
			continue
		}
		m.library[arr] = list
		for k := range m.copies {
			if _, ok := list[itemOf(k)]; k.Arr == arr && !ok {
				delete(m.copies, k)
			}
		}
		if arr == library.ArrSonarr {
			m.partial = map[int]bool{}
			for _, id := range partial {
				m.partial[id] = true
			}
		}
	}
	m.kept = map[view.Key]bool{}
	changed, began = m.publish(now, failed, baseline, stand, func(view.Key) bool { return true })
	m.sweep(stand)
	return changed, began
}

// judge is the verdict the fixture's one-best entries give a copy (audit's
// verdicts and actions): no entry is not_on_seadex, holding the best
// group is have_best at none_at_best, any other group have_unlisted with a
// better_release finding. An unasserted action is "".
func judge(c fixtureCopy, offer int64, listed bool) modelCopy {
	switch {
	case !listed:
		return modelCopy{shape: view.ShapeJudged, verdict: "not_on_seadex", held: c}
	case c.Group == bestGroup:
		return modelCopy{shape: view.ShapeJudged, verdict: "have_best", action: string(wire.ActionNoneAtBest), held: c, offer: offer}
	default:
		return modelCopy{shape: view.ShapeJudged, verdict: "have_unlisted", action: string(wire.ActionBetterRelease), finding: true, held: c, offer: offer}
	}
}

// judge is judge under the model's saved filters: require_dual_audio
// filters every fixture best, none of which is dual audio, so a copy
// holding another group's release has no finding.
func (m *passModel) judge(c fixtureCopy, offer int64, listed bool) modelCopy {
	j := judge(c, offer, listed)
	if m.dualAudio && j.finding {
		j.action, j.finding = string(wire.ActionNoneFiltered), false
	}
	return j
}

// lastChange is the kind of a state change from old to next.
func lastChange(old, next *modelCopy) view.LastChange {
	switch {
	case old == nil:
		return view.ChangeAdded
	case next.shape == view.ShapeKept:
		return view.ChangeKept
	case next.finding && !old.finding:
		return view.ChangeFound
	case old.finding && !next.finding && next.action == string(wire.ActionNoneAtBest):
		return view.ChangeResolved
	case old.finding && !next.finding:
		return view.ChangeCleared
	}
	return view.ChangeVerdict
}

// publish judges the copies of keys in scope at now and returns the keys
// whose row the model says changes, and among them those whose state
// began. An item's copies are those hasCopy gives; a copy in scope the
// item no longer gives is deleted, but for the stand arrs'
// (a full check's skipped arrs). A partial series' copy turns kept with its
// prior body, or has no row when it had none. baseline says the view held
// no copy before the publish.
func (m *passModel) publish(now time.Time, stale, baseline bool, stand map[string]bool, scope func(view.Key) bool) (changed, began map[view.Key]bool) {
	changed, began = map[view.Key]bool{}, map[view.Key]bool{}
	for arr, items := range m.library {
		for item, c := range items {
			for _, id := range routedTo(arr, item) {
				if k := (view.Key{Arr: arr, AniListID: id}); m.moved[id] && scope(k) && !stand[arr] {
					delete(m.copies, k)
				}
			}
			ids := m.routedTo(arr, item)
			listed := slices.DeleteFunc(slices.Clone(ids), func(id int) bool { _, ok := m.catalogue[id]; return !ok })
			for _, id := range ids {
				k := view.Key{Arr: arr, AniListID: id}
				if !scope(k) {
					continue
				}
				if !hasCopy(arr, item, id, listed) {
					if !stand[arr] {
						delete(m.copies, k)
					}
					continue
				}
				m.publishCopy(now, stale, baseline, k, item, c, changed, began)
			}
		}
	}
	return changed, began
}

// publishCopy judges copy k of arr item item, held as c, into changed and
// began.
func (m *passModel) publishCopy(now time.Time, stale, baseline bool, k view.Key, item int, c fixtureCopy, changed, began map[view.Key]bool) {
	old, had := m.copies[k]
	var next modelCopy
	if m.partial[item] {
		m.kept[k] = true
	}
	switch {
	case m.partial[item] && !had:
		return
	case m.partial[item] && old.shape == view.ShapeKept:
		return
	case m.partial[item]:
		next = old
		next.shape = view.ShapeKept
	default:
		offer, listed := m.catalogue[k.AniListID]
		next = m.judge(c, offer, listed)
		next.stale = stale && listed
	}
	var prior *modelCopy
	if had {
		prior = &old
	}
	if had && next.state() == old.state() {
		next.since, next.change, next.baseline = old.since, old.change, old.baseline
		if next.held != old.held || next.offer != old.offer || next.stale != old.stale {
			changed[k] = true
		}
	} else {
		next.since, next.change, next.baseline = now, lastChange(prior, &next), baseline
		changed[k], began[k] = true, true
	}
	m.copies[k] = next
}

// routedTo is routedTo less the entries an override moved away.
func (m *passModel) routedTo(arr string, item int) []int {
	return slices.DeleteFunc(routedTo(arr, item), func(id int) bool { return m.moved[id] })
}

// naming is every stored copy's key whose row names arr's item.
func (m *passModel) naming(arr string, item int) []view.Key {
	var out []view.Key
	for _, id := range m.routedTo(arr, item) {
		k := view.Key{Arr: arr, AniListID: id}
		if _, ok := m.copies[k]; ok {
			out = append(out, k)
		}
	}
	return out
}

func keySet[V any](m map[view.Key]V) map[view.Key]bool {
	out := make(map[view.Key]bool, len(m))
	for k := range m {
		out[k] = true
	}
	return out
}

// feedMovedOnly reports whether c is prev with at most the offerings a read
// renders from feed.offers moved: no pass rewrites a copy row for its
// offerings.
func feedMovedOnly(c, prev *view.Copy) bool {
	a, b := *c, *prev
	a.Judged.Feed, b.Judged.Feed = nil, nil
	return reflect.DeepEqual(a, b)
}

// wantOfferingsOffered checks every judged and kept copy's offering of each
// release its stored entry lists against the release's feed.offers row for
// the copy's arr, which must be stored for a key in decided, the keys the
// last committed feed pass decided. It also checks that a judged copy lists
// exactly its entry's one release, unless SeaDex does not list it.
func (p *passHarness) wantOfferingsOffered(t *rapid.T, what string, copies map[view.Key]view.Copy, m *passModel, decided map[string]bool) {
	feed := p.deps.schema.feed
	err := p.c.db.db.View(t.Context(), func(r *bolttable.ReadTx) error {
		catalogue, err := p.deps.schema.inputs.Catalogue(r)
		if err != nil {
			return err
		}
		entries := map[int]*seadex.Entry{}
		for i := range catalogue {
			entries[catalogue[i].AniListID] = &catalogue[i]
		}
		for _, k := range slices.SortedFunc(maps.Keys(copies), compareCopyKeys) {
			c := copies[k]
			if e := entries[k.AniListID]; e != nil && c.Shape != view.ShapeHidden {
				if err := wantEntryOffered(t, what, r, feed, decided, k, &c, e); err != nil {
					return err
				}
			}
			if c.Shape != view.ShapeJudged {
				continue
			}
			var releases []string
			if m.copies[k].verdict != "not_on_seadex" {
				releases = []string{finding.ReleaseIdentity("", fmt.Sprintf("https://nyaa.si/view/%d", k.AniListID))}
			}
			var got []string
			for _, rel := range c.Judged.Releases {
				got = append(got, rel.Release)
			}
			if !slices.Equal(got, releases) {
				t.Errorf("%s: %v lists releases %q, want its entry's %q", what, k, got, releases)
			}
		}
		return nil
	})
	if err != nil {
		t.Fatalf("%s: reading the feed rows: %v", what, err)
	}
}

// wantEntryOffered is wantOfferingsOffered for each release of e that c
// lists.
func wantEntryOffered(t *rapid.T, what string, r *bolttable.ReadTx, feed *indexer.Tables, decided map[string]bool, k view.Key, c *view.Copy, e *seadex.Entry) error {
	for i := range e.Torrents {
		tr := &e.Torrents[i]
		id, key := finding.ReleaseIdentity(tr.InfoHash, tr.URL), indexer.ItemKey(tr)
		j := slices.IndexFunc(c.Judged.Releases, func(rel view.FeedRelease) bool { return rel.Release == id })
		if j < 0 {
			continue
		}
		if got := c.Judged.Releases[j].Item; got != key {
			t.Errorf("%s: %v names row %q for %s, want %q", what, k, got, id, key)
		}
		var want []view.FeedOffering
		row, found, err := feed.Offering(r, key, k.Arr)
		switch {
		case err != nil:
			return err
		case found:
			want = append(want, view.FeedOffering{Release: id, Title: row.Title, Withheld: string(row.Withheld), Item: key, Category: row.Category})
		case decided[key]:
			t.Errorf("%s: %v names %s, which the last feed pass decided, and no feed.offers row is stored", what, k, key)
		}
		var got []view.FeedOffering
		for _, o := range c.Judged.Feed {
			if o.Release == id {
				got = append(got, o)
			}
		}
		if !slices.Equal(got, want) {
			t.Errorf("%s: %v (%s) offers %s as %+v, want the feed's %+v", what, k, c.Shape, id, got, want)
		}
	}
	return nil
}

// wantChangesRecorded checks that every copy whose read moved since the
// step began, deleted ones included, is named by the step's changes: its
// own row, or the feed.offers row of a release it names in its arr, the two
// tables whose frames name copy.
func (p *passHarness) wantChangesRecorded(t *rapid.T, what string, rev uint64, before, after map[view.Key]view.Copy) {
	recorded := map[string]bool{}
	err := p.c.db.db.View(t.Context(), func(r *bolttable.ReadTx) error {
		page, err := r.Since(rev, 1<<20)
		for _, c := range page.Changes {
			for _, sub := range c.Subjects {
				recorded[string(sub)] = true
			}
		}
		return err
	})
	if err != nil {
		t.Fatalf("%s: reading the changes: %v", what, err)
	}
	for _, k := range slices.SortedFunc(maps.Keys(keySetOf(before, after)), compareCopyKeys) {
		b, had := before[k]
		a, has := after[k]
		if had == has && reflect.DeepEqual(a, b) {
			continue
		}
		own := append([]byte{store.Copies.Prefix}, view.KeyCodec{}.AppendKey(nil, k)...)
		if !recorded[string(own)] && !offerRecorded(recorded, k.Arr, &a, &b) {
			t.Errorf("%s: %v moved, but no change since revision %d records it", what, k, rev)
		}
	}
}

// offerRecorded reports whether recorded holds the feed.offers row, in arr,
// of a release either copy names.
func offerRecorded(recorded map[string]bool, arr string, copies ...*view.Copy) bool {
	for _, c := range copies {
		for _, r := range c.Judged.Releases {
			key := append(append(append([]byte{store.FeedOffers.Prefix}, r.Item...), 0), arr...)
			if r.Item != "" && recorded[string(key)] {
				return true
			}
		}
	}
	return false
}

func keySetOf(a, b map[view.Key]view.Copy) map[view.Key]bool {
	out := keySet(a)
	for k := range b {
		out[k] = true
	}
	return out
}

// feedJournalAge is how long the RSS feed serves a journaled release, the
// indexer's feedJournalMaxAge.
const feedJournalAge = 14 * 24 * time.Hour

// arrOutcome is what one arr's walk answers in a model full check. An error
// is a 500, which the arr's gate never counts toward a cooldown, so a run's
// failed walks never make a later walk refused.
type arrOutcome string

const (
	walkList  arrOutcome = "list"
	walkError arrOutcome = "error"
)

// upstreamFault is what a model full check fails: SeaDex's list, animap's
// release lookup, or the feed rebuild. SeaDex and animap answer a 403, which
// no client retries, so a fault costs no backoff.
type upstreamFault string

const (
	faultNone    upstreamFault = ""
	faultSeaDex  upstreamFault = "seadex"
	faultMap     upstreamFault = "map"
	faultRebuild upstreamFault = "rebuild"
)

// TestPassesAgainstModel runs random pass sequences against passModel with
// the feed: kept copies, series 2's special offered to Sonarr as a twin, bests
// split or tagged Broken (which the feed withholds whole) inside and outside
// the quick check's window, steps past the feed's journal age, full checks
// whose SeaDex fetch, map or feed rebuild fails, and full checks a filters
// save overtakes, which store nothing they fetched. Every step must leave the
// store as the model says, with every judged and kept copy offering what the
// feed offers, every moved copy recorded, and only standing dismissals read.
func TestPassesAgainstModel(t *testing.T) {
	base := t.TempDir()
	ids := []int{1, 2, 3, 4, 1001, 1002, 1003}
	entryIDs := append(slices.Clone(ids), siblingID, specialID)
	rapid.Check(t, func(rt *rapid.T) {
		dir, err := os.MkdirTemp(base, "run")
		if err != nil {
			rt.Fatal(err)
		}
		up := newUpstreamFakes(rt)
		up.setMapping(rt, specialDocument(siblingDocument(fixtureDocument(ids))))
		up.failProwlarr(http.StatusUnauthorized)
		opts := harnessOptions{feed: true, feedExcludeTags: []string{"broken"}}
		p := openPassHarness(rt, dir, up, opts)
		m := &passModel{
			library:   map[string]map[int]fixtureCopy{library.ArrSonarr: {}, library.ArrRadarr: {}},
			catalogue: map[int]int64{}, partial: map[int]bool{}, copies: map[view.Key]modelCopy{},
			dismissed: map[view.Key]bool{}, moved: map[int]bool{}, kept: map[view.Key]bool{},
		}
		served := map[int]int64{}
		updated := map[int]time.Time{}
		split, broken := map[int]bool{}, map[int]bool{}
		// decided is the feed item keys the last committed feed pass decided.
		decided := map[string]bool{}
		var listed []fixtureCopy
		var maxSeq uint64
		observed := map[view.Key]view.Copy{}
		var owner *credential
		p.runComposedExecutor(rt)

		for i := range rapid.IntRange(1, 16).Draw(rt, "steps") {
			p.clock.advance(time.Hour)
			if rapid.IntRange(0, 3).Draw(rt, fmt.Sprintf("step %d past the journal age", i)) == 0 {
				p.clock.advance(feedJournalAge)
			}
			now := p.clock.now()
			label := fmt.Sprintf("step %d", i)
			step := rapid.SampledFrom([]string{"full", "full", "quick", "quick", "reevaluate", "cancel", "fault", "dismiss", "verify", "filters", "overtaken", "override", "entry"}).Draw(rt, label)
			var changed, began map[view.Key]bool
			rev := p.rev(rt)

			switch step {
			case "full", "cancel", "fault":
				f := drawFixture(rt, label)
				if rapid.Bool().Draw(rt, label+" sibling on seadex") {
					f.entries[siblingID] = rapid.SampledFrom([]int64{gib, 2 * gib}).Draw(rt, label+" sibling best size")
				}
				if rapid.Bool().Draw(rt, label+" special on seadex") {
					f.entries[specialID] = rapid.SampledFrom([]int64{gib, 2 * gib}).Draw(rt, label+" special best size")
				}
				served = f.entries
				updated = map[int]time.Time{}
				split, broken = map[int]bool{}, map[int]bool{}
				for _, id := range slices.Sorted(maps.Keys(served)) {
					updated[id] = now.Add(-72 * time.Hour)
					split[id] = rapid.Bool().Draw(rt, label+" split")
					broken[id] = rapid.IntRange(0, 3).Draw(rt, label+" broken") == 0
				}
				up.setTaggedEntries(served, updated, split, broken)
				up.setLibraryWith(f.copies, true)
				listed = f.copies
				outcomes := map[string]arrOutcome{}
				for _, arr := range []string{library.ArrSonarr, library.ArrRadarr} {
					outcomes[arr] = rapid.SampledFrom([]arrOutcome{walkList, walkList, walkError}).Draw(rt, label+" "+arr)
				}
				fault := rapid.SampledFrom([]upstreamFault{faultNone, faultNone, faultNone, faultSeaDex, faultMap, faultRebuild}).Draw(rt, label+" upstream fault")
				mapStored := p.mappingStored(rt)
				up.failLists(map[upstreamFault]int{faultSeaDex: http.StatusForbidden}[fault],
					map[arrOutcome]int{walkError: http.StatusInternalServerError}[outcomes[library.ArrSonarr]],
					map[arrOutcome]int{walkError: http.StatusInternalServerError}[outcomes[library.ArrRadarr]])
				up.failMapping(map[upstreamFault]int{faultMap: http.StatusForbidden}[fault])
				p.feedFault.Store(fault == faultRebuild)
				var partial []int
				for _, c := range f.copies {
					if c.arr() == library.ArrSonarr && rapid.IntRange(0, 2).Draw(rt, label+" episodes fail") == 0 {
						partial = append(partial, c.ID)
					}
				}
				up.failEpisodes(http.StatusInternalServerError, partial...)
				// A walk in which every listed series' episode files fail is a
				// failed walk, not a partial one (arrwalk's failure policy).
				if listed := countArr(f.copies, library.ArrSonarr); listed > 0 && len(partial) == listed {
					outcomes[library.ArrSonarr] = walkError
				}

				ctx := rt.Context()
				if step == "cancel" {
					cctx, cancel := context.WithCancel(ctx)
					cancel()
					ctx = cctx
				}
				if step == "fault" {
					p.armed.armOp(scout.OpPublish.Name, syscall.ENOSPC)
				}
				rep := p.run(ctx, passes.KindFull)
				if step == "fault" {
					p.armed.disarm()
					// The file holds the seeded parts and any later save, which a
					// second seed would overwrite.
					restart := opts
					restart.noSeed = true
					p.reopen(rt, restart)
					p.runComposedExecutor(rt)
					owner = nil
				}
				up.failLists(0, 0, 0)
				up.failMapping(0)
				p.feedFault.Store(false)
				up.failEpisodes(0, partial...)
				fetched := f.entries
				if fault == faultSeaDex {
					fetched = nil
				}
				// With no stored map to fall back on, a failed map is unusable
				// and the check compares nothing.
				if step == "full" && (fault != faultMap || mapStored) {
					changed, began = m.fullCheck(now, fetched, f.copies, outcomes, partial)
					if fault == faultSeaDex && changed != nil && rep.Failed {
						rt.Fatalf("%s: a full check with SeaDex down failed (%+v), want it published on the stored catalogue", label, rep)
					}
				}
				if !m.ready {
					m.retries++
				}
				if step == "fault" {
					m.ready, m.retries = false, 0
				}
			case "quick":
				window := rapid.SliceOfDistinct(rapid.SampledFrom(entryIDs), rapid.ID).Draw(rt, label+" window")
				for _, id := range window {
					served[id] = rapid.SampledFrom([]int64{gib, 2 * gib}).Draw(rt, label+" best size")
					updated[id] = now
					split[id] = rapid.Bool().Draw(rt, label+" split")
					broken[id] = rapid.IntRange(0, 3).Draw(rt, label+" broken") == 0
				}
				up.setTaggedEntries(served, updated, split, broken)
				p.run(rt.Context(), passes.KindQuick)
				switch {
				case !m.ready && m.retries < firstCheckRetries:
					// Until a full check has published, a quick check runs one in its
					// place, over the lists the arrs now answer whole.
					all := map[string]arrOutcome{library.ArrSonarr: walkList, library.ArrRadarr: walkList}
					changed, began = m.fullCheck(now, served, listed, all, nil)
					if !m.ready {
						m.retries++
					}
				case m.ready:
					inWindow := map[int]bool{}
					for id, at := range updated {
						if now.Sub(at) < 48*time.Hour {
							inWindow[id] = true
							m.catalogue[id] = served[id]
						}
					}
					if len(inWindow) > 0 {
						changed, began = m.publish(now, false, len(m.copies) == 0, nil, func(k view.Key) bool { return inWindow[k.AniListID] })
					}
				}
			case "reevaluate":
				p.run(rt.Context(), passes.KindReevaluate)
				if len(m.catalogue) > 0 {
					changed, began = m.publish(now, m.stale, len(m.copies) == 0, nil, func(view.Key) bool { return true })
				}
			case "filters":
				dual := rapid.Bool().Draw(rt, label+" require dual audio")
				saved := p.saveSettings(rt, &settings.Filters{RequireDualAudio: dual, ExcludeTags: map[string][]string{"broken": {"feed"}}})
				if dual != m.dualAudio {
					m.dualAudio = dual
					changed, began = m.publish(now, m.stale, len(m.copies) == 0, nil, func(view.Key) bool { return true })
				}
				if saved.Rejudged.Changed != len(began) {
					rt.Errorf("%s: the filter save changed %d copies, want %d", label, saved.Rejudged.Changed, len(began))
				}
			case "overtaken":
				if !m.ready {
					break
				}
				// SeaDex and the arrs move, but the check a filters save overtakes
				// stores none of it: the save re-judges the stored inputs, and the
				// re-evaluate its finish queues judges them again under the same
				// filters, applying what earlier steps left unpublished (a
				// dismissal).
				f := drawFixture(rt, label)
				served = f.entries
				updated = map[int]time.Time{}
				split, broken = map[int]bool{}, map[int]bool{}
				for _, id := range slices.Sorted(maps.Keys(served)) {
					updated[id] = now.Add(-72 * time.Hour)
					split[id] = rapid.Bool().Draw(rt, label+" split")
					broken[id] = rapid.IntRange(0, 3).Draw(rt, label+" broken") == 0
				}
				up.setTaggedEntries(served, updated, split, broken)
				up.setLibraryWith(f.copies, true)
				listed = f.copies
				dual := rapid.Bool().Draw(rt, label+" require dual audio")
				full, saved, calls := p.saveDuringModelCheck(rt, &settings.Filters{RequireDualAudio: dual, ExcludeTags: map[string][]string{"broken": {"feed"}}})
				if full.Result != passes.ResultSkipped || !slices.Equal(full.Reasons, []string{passes.ReasonSettingsChanged}) {
					rt.Fatalf("%s: the overtaken full check finished %s %v, want skipped [%s]", label, full.Result, full.Reasons, passes.ReasonSettingsChanged)
				}
				re := p.awaitFinished(rt, full.ID+1)
				p.awaitReleased(rt)
				if re.Kind != passes.KindReevaluate || re.Result != passes.ResultOK {
					rt.Fatalf("%s: the pass after the overtaken check = %s %s %v, want an ok re-evaluate", label, re.Kind, re.Result, re.Reasons)
				}
				if n := up.networkCalls() - calls; n != 0 {
					rt.Errorf("%s: the re-evaluate made %d upstream calls, want none", label, n)
				}
				if dual != m.dualAudio {
					m.dualAudio = dual
					changed, began = m.publish(now, m.stale, len(m.copies) == 0, nil, func(view.Key) bool { return true })
				} else {
					changed, began = map[view.Key]bool{}, map[view.Key]bool{}
				}
				if saved.Rejudged.Changed != len(began) {
					rt.Errorf("%s: the filter save changed %d copies, want %d", label, saved.Rejudged.Changed, len(began))
				}
				reChanged, reBegan := m.publish(now, m.stale, len(m.copies) == 0, nil, func(view.Key) bool { return true })
				maps.Copy(changed, reChanged)
				maps.Copy(began, reBegan)
			case "override":
				id := rapid.SampledFrom([]int{1001, 1002, 1003}).Draw(rt, label+" movie")
				move := rapid.Bool().Draw(rt, label+" move")
				var rj overrides.Rejudged
				if _, found := p.storedOverride(rt, id); found && !move {
					rj = p.removeOverride(rt, id)
				} else {
					rj = p.saveOverride(rt, id, movieOverride(id, map[bool]int{true: movedTMDB(id), false: id * 10}[move])).Rejudged
				}
				m.moved[id] = move
				if len(m.catalogue) > 0 {
					changed, began = m.publish(now, m.stale, len(m.copies) == 0, nil, func(view.Key) bool { return true })
				}
				if rj.Changed != len(began) {
					rt.Errorf("%s: the override save of %d changed %d copies, want %d", label, id, rj.Changed, len(began))
				}
			case "dismiss":
				err := p.c.db.db.Write(rt.Context(), opTestDismiss, func(tx *store.Tx) error {
					for _, k := range slices.SortedFunc(maps.Keys(observed), compareCopyKeys) {
						c := observed[k]
						if c.Judged.Finding == "" || c.Shape == view.ShapeHidden || !rapid.Bool().Draw(rt, label+" dismiss") {
							continue
						}
						if err := p.deps.schema.triage.Dismiss(tx, k, c.ReleaseKey(), now); err != nil {
							return fmt.Errorf("%v: %w", k, err)
						}
						m.dismissed[k] = true
					}
					return nil
				})
				if err != nil {
					rt.Fatalf("%s: dismissing: %v", label, err)
				}
			case "entry":
				// Mostly an entry with a copy, so the re-check has one to judge.
				var withCopy []int
				for k := range m.copies {
					withCopy = append(withCopy, k.AniListID)
				}
				pool := entryIDs
				if len(withCopy) > 0 && rapid.IntRange(0, 3).Draw(rt, label+" entry with a copy") > 0 {
					pool = slices.Compact(slices.Sorted(slices.Values(withCopy)))
				}
				id := rapid.SampledFrom(pool).Draw(rt, label+" entry")
				if rapid.IntRange(0, 3).Draw(rt, label+" seadex moves") > 0 {
					served[id] = rapid.SampledFrom([]int64{gib, 2 * gib}).Draw(rt, label+" best size")
					updated[id] = now
					up.setTaggedEntries(served, updated, split, broken)
				}
				if rapid.IntRange(0, 3).Draw(rt, label+" arrs move") == 0 {
					listed = drawFixture(rt, label).copies
					up.setLibraryWith(listed, true)
				}
				_, overridden := p.storedOverride(rt, id)
				_, catalogued := m.catalogue[id]
				mapStored := p.mappingStored(rt)
				held := mapStored || catalogued || overridden || slices.ContainsFunc(slices.Collect(maps.Keys(m.copies)), func(k view.Key) bool { return k.AniListID == id })
				if owner == nil {
					c := p.ownerSession(rt, time.Now())
					owner = &c
				}
				w := p.call(rt, *owner, http.MethodPost, fmt.Sprintf("/api/v1/entries/%d/recheck", id), nil)
				if !held {
					if w.Code != http.StatusNotFound {
						rt.Fatalf("%s: a re-check of %d, which the store holds nothing for, = %d %s; want 404", label, id, w.Code, w.Body)
					}
					break
				}
				started := decodeStarted(rt, label+" re-check", w, http.StatusAccepted)
				rec := p.awaitFinished(rt, uint64(started.PassID))
				p.awaitReleased(rt)
				anyOverride := slices.ContainsFunc([]int{1001, 1002, 1003}, func(id int) bool { _, found := p.storedOverride(rt, id); return found })
				if !mapStored && !anyOverride {
					// With no stored mapping or override the re-check has no
					// index to match against and writes only its run row.
					if rec.Kind != passes.KindEntry || rec.Result != passes.ResultDegraded || !slices.Equal(rec.Reasons, []string{"mapping-unusable"}) {
						rt.Fatalf("%s: the re-check of %d with no stored mapping finished %s %s %v, want a degraded entry pass, mapping-unusable", label, id, rec.Kind, rec.Result, rec.Reasons)
					}
					break
				}
				if rec.Kind != passes.KindEntry || rec.Result != passes.ResultOK {
					rt.Fatalf("%s: the re-check of %d finished %s %s %v, want an ok entry pass", label, id, rec.Kind, rec.Result, rec.Reasons)
				}
				p.awaitReleased(rt)
				changed, began = m.recheck(now, id, served, listed)
			case "verify":
				if rapid.Bool().Draw(rt, label+" arrs move") {
					listed = drawFixture(rt, label).copies
					up.setLibraryWith(listed, true)
				}
				id := rapid.SampledFrom(append(slices.Clone(entryIDs), 1, siblingID, specialID)).Draw(rt, label+" entry")
				head := p.seqHead(rt)
				answers, err := p.c.scout.VerifyEntry(rt.Context(), p.c.db.state, id)
				if err != nil {
					rt.Fatalf("%s: VerifyEntry(%d): %v", label, id, err)
				}
				if after := p.seqHead(rt); after != head {
					rt.Fatalf("%s: VerifyEntry(%d) moved the change sequence from %d to %d, want no commit", label, id, head, after)
				}
				want := m.verify(id, listed)
				changed, began = map[view.Key]bool{}, map[view.Key]bool{}
				got := map[view.Key]scout.CopyCheck{}
				for _, a := range answers {
					got[a.Key] = a
				}
				if !maps.Equal(keySet(got), keySet(want)) {
					rt.Fatalf("%s: VerifyEntry(%d) answered %v, want answers for %v", label, id, answers, slices.Collect(maps.Keys(want)))
				}
				for k, w := range want {
					if a := got[k]; a.Answer != w {
						rt.Errorf("%s: VerifyEntry(%d) answered %v %q failure %+v; want %q", label, id, k, a.Answer, a.Failure, w)
					}
				}
			}
			ds := p.dismissals(rt)
			if want := m.standing(); !maps.Equal(keySet(ds), want) {
				rt.Errorf("%s (%s): dismissals %v, want the model's %v", label, step, slices.Collect(maps.Keys(ds)), slices.Collect(maps.Keys(want)))
			}

			got := p.copies(rt)
			if !maps.Equal(keySet(got), keySet(m.copies)) {
				rt.Fatalf("%s (%s): copies %v, want the model's %v", label, step, slices.Collect(maps.Keys(got)), slices.Collect(maps.Keys(m.copies)))
			}
			var stepSeq uint64
			for k, want := range m.copies {
				c := got[k]
				prev, seen := observed[k]
				if c.Shape != want.shape || c.LastChange != want.change || !c.StateSince.Equal(want.since) || c.Baseline != want.baseline {
					rt.Errorf("%s (%s): %v = %s, %q since %v, baseline %v; want %s, %q since %v, baseline %v",
						label, step, k, c.Shape, c.LastChange, c.StateSince, c.Baseline, want.shape, want.change, want.since, want.baseline)
				}
				if c.Judged.Verdict != want.verdict || (want.action != "" && c.Judged.Action != want.action) || (c.Judged.Finding != "") != want.finding {
					rt.Errorf("%s (%s): %v judged %q %q finding %q; want %q %q finding %v",
						label, step, k, c.Judged.Verdict, c.Judged.Action, c.Judged.Finding, want.verdict, want.action, want.finding)
				}
				if want.shape == view.ShapeKept {
					if c.KeptReason != "walk_partial" {
						rt.Errorf("%s (%s): %v kept for %q, want walk_partial", label, step, k, c.KeptReason)
					}
					body, prior := c.Judged, prev.Judged
					body.Feed, prior.Feed = nil, nil
					if seen && prev.Shape != view.ShapeKept && !reflect.DeepEqual(body, prior) {
						rt.Errorf("%s (%s): %v kept a body unlike its prior one:\n got %+v\nwant %+v", label, step, k, c.Judged, prev.Judged)
					}
				}
				switch {
				case !seen:
				case changed[k] && c.Version <= prev.Version:
					rt.Errorf("%s (%s): %v changed with version %d, not above %d", label, step, k, c.Version, prev.Version)
				case !changed[k] && !feedMovedOnly(&c, &prev):
					rt.Errorf("%s (%s): %v unchanged in the model, but its row moved:\n got %+v\nwant %+v", label, step, k, c, prev)
				}
				if began[k] {
					if stepSeq == 0 {
						stepSeq = c.StateSeq
					}
					if c.StateSeq != stepSeq || c.StateSeq <= maxSeq {
						rt.Errorf("%s (%s): %v state_seq %d; want the publish's one value %d, above %d", label, step, k, c.StateSeq, stepSeq, maxSeq)
					}
				}
			}
			if stepSeq > maxSeq {
				maxSeq = stepSeq
			}
			for _, arr := range []string{library.ArrSonarr, library.ArrRadarr} {
				rows := slices.Sorted(maps.Keys(p.libraryItems(rt, arr)))
				if want := slices.Sorted(maps.Keys(m.library[arr])); !slices.Equal(rows, want) {
					rt.Errorf("%s (%s): %s's library = %v, want %v", label, step, arr, rows, want)
				}
			}
			wantDismissalsHold(rt, label+" ("+step+")", got, ds)
			raw := p.feed.take()
			built := slices.DeleteFunc(slices.Clone(raw), func(pub *indexer.Publication) bool { return pub == nil })
			switch {
			case step == "cancel" || step == "fault" || changed == nil:
			case len(built) == 0:
			default:
				decided = p.catalogueKeys(rt)
			}
			p.wantOfferingsOffered(rt, label+" ("+step+")", got, m, decided)
			p.wantChangesRecorded(rt, label+" ("+step+")", rev, observed, got)
			observed = got
		}
	})
}

// saveDuringModelCheck submits a full check to the composed executor,
// saves part while the check's request to Sonarr is parked, and returns the
// check's run row once it answered, with the save and the upstream calls
// counted then.
func (p *passHarness) saveDuringModelCheck(t *rapid.T, part settings.Part) (full passes.Record, saved settings.Saved, calls int) {
	reached, release := p.up.hold(fakeSonarr)
	defer release()
	ticket, err := p.c.ex.Submit(passes.Request{Kind: passes.KindFull, Source: passes.SourceUI})
	if err != nil {
		t.Fatalf("Submit(full) = %v", err)
	}
	select {
	case <-reached:
	case <-time.After(time.Minute):
		t.Fatal("the full check did not call sonarr within a minute")
	}
	saved = p.saveSettings(t, part)
	release()
	select {
	case <-ticket.Result():
	case <-time.After(time.Minute):
		t.Fatal("the overtaken full check did not answer within a minute")
	}
	calls = p.up.networkCalls()
	return p.awaitFinished(t, ticket.ID), saved, calls
}

// bucketOf is the bucket dumpFile names for spec's table.
func bucketOf(spec store.TableSpec) string {
	return fmt.Sprintf("%s/%02x", spec.Namespace.Name, spec.Prefix)
}

// bucketLines are the lines dumpFile writes for bucket and its nested
// buckets.
func bucketLines(dump []byte, bucket string) string {
	var b strings.Builder
	in := false
	for line := range strings.Lines(string(dump)) {
		if name, ok := strings.CutPrefix(line, "bucket "); ok {
			name = strings.TrimSpace(name)
			in = name == bucket || strings.HasPrefix(name, bucket+"/")
		}
		if in {
			b.WriteString(line)
		}
	}
	return b.String()
}

// corruptCopyRow overwrites one view.copies row with bytes no codec
// decodes, through raw bbolt on the closed file.
func corruptCopyRow(t *testing.T, path string) {
	t.Helper()
	db, err := bbolt.Open(path, 0o600, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	err = db.Update(func(tx *bbolt.Tx) error {
		ns := tx.Bucket([]byte(store.Copies.Namespace.Name))
		if ns == nil {
			return errors.New("no view bucket")
		}
		b := ns.Bucket([]byte{store.Copies.Prefix})
		if b == nil {
			return errors.New("no view.copies bucket")
		}
		k, _ := b.Cursor().First()
		if k == nil {
			return errors.New("view.copies is empty")
		}
		return b.Put(slices.Clone(k), []byte{0xff, 0x00, 0xff})
	})
	if err != nil {
		t.Fatal(err)
	}
}

// TestViewResetBaselines judges a library with standing findings, one of
// them exported, serves a release the feed curated after its baseline,
// records a grab of a series behind a newer refused attempt and an imported
// grab of a movie, resets the view through a corrupt row, and runs the next
// full check: every copy is a baseline state begun by that publish, the
// exported finding is served as it was, and the durable announcement state
// and grab log are untouched, each copy's grab still read as it was.
func TestViewResetBaselines(t *testing.T) {
	up := newUpstreamFakes(t)
	o := harnessOptions{feed: true}
	p := newPassHarness(t, up, o)
	f := skipFixture()
	firstFullCheck(t, p, &f)
	f.entries[3] = gib
	// Series 1 leaves SeaDex's best after the baseline, so its finding is
	// exported rather than forfeited.
	f.copies[0].Group = otherGroup
	p.clock.advance(time.Hour)
	f.serve(t, up, p.clock.now())
	if rep := p.run(t.Context(), passes.KindFull); rep.Failed || len(rep.Skipped) != 0 {
		t.Fatalf("the second full check = %+v, want a clean pass", rep)
	}
	findings := 0
	for _, c := range p.copies(t) {
		if c.Judged.Finding != "" {
			findings++
		}
	}
	if findings == 0 {
		t.Fatal("the fixture judged no standing finding")
	}
	exported := p.scrape(t).releaseFindings()
	if s, ok := exported[fmt.Sprintf("%s/%d", f.copies[0].arr(), f.copies[0].ID)]; !ok || s.value != 1 || len(exported) != 1 {
		t.Fatalf("release findings before the reset = %v, want series 1's alone at 1", exported)
	}
	series, movie := f.copies[0].key(), f.copies[2].key()
	grabs := p.deps.schema.grabs
	ids := applyGrabs(t, p.c.db.db, grabs,
		grablog.Request{Copy: series, GUID: "series-guid"}, grablog.Request{Copy: movie, GUID: "movie-guid"})
	grabbedAt := p.clock.now()
	applyGrabs(t, p.c.db.db, grabs,
		grablog.Answered{ID: ids[0], Answer: grablog.Answer{Code: grablog.AnswerGrabbed}},
		grablog.Answered{ID: ids[1], Answer: grablog.Answer{Code: grablog.AnswerGrabbed}},
		grablog.HistoryGrab{Date: grabbedAt, TickStart: grabbedAt, Copy: series, Arr: series.Arr, GUID: "series-guid", DownloadID: "D1", Episode: 1},
		grablog.HistoryGrab{Date: grabbedAt, TickStart: grabbedAt, Copy: movie, Arr: movie.Arr, GUID: "movie-guid", DownloadID: "D2"},
		grablog.HistoryEnd{Date: grabbedAt, Arr: movie.Arr, DownloadID: "D2", End: grablog.EndImported})
	// A newer attempt the arr refused, so only the open set says the
	// series' grab is the one in progress.
	refused := applyGrabs(t, p.c.db.db, grabs, grablog.Request{Copy: series, GUID: "series-other"})[0]
	applyGrabs(t, p.c.db.db, grabs, grablog.Answered{ID: refused, Answer: grablog.Answer{Code: "release_unavailable"}})
	p.close(t)
	durable := []store.TableSpec{store.LedgerFeed, store.LedgerAlerts, store.GrabsLog}
	before := dumpFile(t, p.deps.path)
	if bucketLines(before, bucketOf(store.LedgerFeed)) == "" || len(bucketKeys(before, bucketOf(store.FeedItems))) == 0 {
		t.Fatal("the fixture served no feed item, so the reset has nothing to keep")
	}
	if len(bucketKeys(before, bucketOf(store.GrabsLog))) != 3 {
		t.Fatal("the fixture holds no grab record, so the reset has none to keep")
	}

	corruptCopyRow(t, p.deps.path)
	p.clock.advance(time.Hour)
	at := p.clock.now()
	rec := capture.Default(t)
	p.reopen(t, o)
	if got := resetNamespaces(rec); !slices.Contains(got, store.Copies.Namespace.Name) {
		t.Fatalf("the reopen reset %v, want the view reset", got)
	}
	if rep := p.run(t.Context(), passes.KindFull); rep.Failed || len(rep.Skipped) != 0 {
		t.Fatalf("the full check after the reset = %+v, want a clean pass", rep)
	}
	got := p.copies(t)
	if len(got) != len(f.copies) {
		t.Fatalf("the full check after the reset judged %d copies, want %d", len(got), len(f.copies))
	}
	var seq uint64
	for k, c := range got {
		if !c.Baseline || c.LastChange != view.ChangeAdded || !c.StateSince.Equal(at) {
			t.Errorf("%v after the reset = baseline %v, %q since %v; want a baseline added at %v", k, c.Baseline, c.LastChange, c.StateSince, at)
		}
		if seq == 0 {
			seq = c.StateSeq
		} else if c.StateSeq != seq {
			t.Errorf("%v has state_seq %d, want the publish's one value %d", k, c.StateSeq, seq)
		}
	}
	served := p.scrape(t).releaseFindings()
	if !maps.EqualFunc(served, exported, func(a, b metricSample) bool { return a.value == b.value && maps.Equal(a.labels, b.labels) }) {
		t.Errorf("release findings after the reset = %v, want the ones before it %v: the reset's baseline exports nothing new and resolves nothing", served, exported)
	}
	grabs = p.deps.schema.grabs
	err := p.c.db.db.View(t.Context(), func(r *bolttable.ReadTx) error {
		cur, found, err := grabs.Current(r, series)
		if err != nil {
			return err
		}
		if !found || cur.ID != ids[0] || grablog.StateOf(&cur) != grablog.Grabbed {
			t.Errorf("the series' grab after the reset = %+v (found %t), want record %d still grabbed", cur, found, ids[0])
		}
		if err := grabs.Guard(r, series); !errors.Is(err, grablog.ErrInProgress) {
			t.Errorf("Guard(%v) after the reset = %v, want its grab in progress", series, err)
		}
		cur, found, err = grabs.Current(r, movie)
		if err == nil && (!found || cur.ID != ids[1] || grablog.StateOf(&cur) != grablog.Imported) {
			t.Errorf("the movie's grab after the reset = %+v (found %t), want record %d imported", cur, found, ids[1])
		}
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	p.close(t)
	after := dumpFile(t, p.deps.path)
	for _, spec := range durable {
		if b, a := bucketLines(before, bucketOf(spec)), bucketLines(after, bucketOf(spec)); a != b {
			t.Errorf("%s changed across the reset:\n%s", bucketOf(spec), lineDiff([]byte(b), []byte(a)))
		}
	}
	if b, a := bucketKeys(before, bucketOf(store.FeedItems)), bucketKeys(after, bucketOf(store.FeedItems)); !slices.Equal(a, b) {
		t.Errorf("the feed serves %v after the reset, want the items it served before, %v", a, b)
	}
}

// unsafeRunes are what the raw-text property inserts into upstream text: C0
// and C1 controls, DEL, bidi controls, the line separators and zero-width
// runes.
var unsafeRunes = []rune{
	'\x01', '\x1b', '\x7f', '\u0085', '\u009b', '\u061c', '\u200e', '\u202e', '\u2066',
	'\u2028', '\u2029', '\u200b', '\u200d', '\ufeff',
}

// dirty draws s with one to three unsafeRunes inserted between its first
// and last rune, where no trim of its edges reaches them.
func dirty(t *rapid.T, s, label string) string {
	r := []rune(s)
	for range rapid.IntRange(1, 3).Draw(t, label+" runes") {
		at := rapid.IntRange(1, len(r)-1).Draw(t, label+" at")
		r = slices.Insert(r, at, rapid.SampledFrom(unsafeRunes).Draw(t, label+" rune"))
	}
	return string(r)
}

// lockedBuffer is a log sink the daemon's goroutines share.
type lockedBuffer struct {
	b  bytes.Buffer
	mu sync.Mutex
}

func (l *lockedBuffer) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.Write(p)
}

// take returns what was written and empties the buffer.
func (l *lockedBuffer) take() []byte {
	l.mu.Lock()
	defer l.mu.Unlock()
	out := bytes.Clone(l.b.Bytes())
	l.b.Reset()
	return out
}

// eachString calls f with every string in a decoded JSON value, keys
// included.
func eachString(v any, f func(string)) {
	switch v := v.(type) {
	case string:
		f(v)
	case []any:
		for _, e := range v {
			eachString(e, f)
		}
	case map[string]any:
		for k, e := range v {
			f(k)
			eachString(e, f)
		}
	}
}

// keyParts are a keyenc key's components and theirs, one level down.
func keyParts(key string) []string {
	parts, err := keyenc.Split(key)
	if err != nil {
		return nil
	}
	out := slices.Clone(parts)
	for _, p := range parts {
		if sub, err := keyenc.Split(p); err == nil && len(sub) > 1 {
			out = append(out, sub...)
		}
	}
	return out
}

// TestPublishKeepsUpstreamTextRaw serves titles, release groups and torrent
// file names holding unsafeRunes and runs a full check: the stored rows
// hold the bytes the fakes sent, the judgement is the one those bytes give,
// and no log record carries a rune textsafe refuses.
func TestPublishKeepsUpstreamTextRaw(t *testing.T) {
	var logs lockedBuffer
	capture.SwapDefault(t, slog.New(slog.NewJSONHandler(&logs, &slog.HandlerOptions{Level: slog.LevelDebug})))
	base := t.TempDir()
	ids := []int{1, 2, 1001, 1002}
	rapid.Check(t, func(rt *rapid.T) {
		logs.take()
		dir, err := os.MkdirTemp(base, "run")
		if err != nil {
			rt.Fatal(err)
		}
		up := newUpstreamFakes(rt)
		p := openPassHarness(rt, dir, up, harnessOptions{})
		best, other := dirty(rt, bestGroup, "best group"), dirty(rt, otherGroup, "other group")

		type served struct{ title, group, bestFile string }
		sent := map[view.Key]served{}
		var series []fakeSeries
		var movies []fakeMovie
		var entries []seadex.Entry
		for _, id := range ids {
			c := fixtureCopy{ID: id}
			s := served{title: dirty(rt, c.title(), "title"), group: rapid.SampledFrom([]string{best, other}).Draw(rt, "held group")}
			s.bestFile = fmt.Sprintf("%s - 01 [%s].mkv", s.title, best)
			sent[c.key()] = s
			f := fakeFile{Path: fmt.Sprintf("%s - 01 [%s].mkv", s.title, s.group), Group: s.group, Episodes: []int{1}, Season: 1, Size: gib}
			if c.arr() == library.ArrRadarr {
				movies = append(movies, fakeMovie{File: &f, Title: s.title, ID: id, TMDBID: id * 10})
			} else {
				series = append(series, fakeSeries{Title: s.title, Files: []fakeFile{f}, ID: id, TVDBID: id * 100})
			}
			entries = append(entries, seadex.Entry{AniListID: id, Torrents: []seadex.Torrent{{
				Tracker: "Nyaa", URL: fmt.Sprintf("https://nyaa.si/view/%d", id), IsBest: true,
				ReleaseGroup: best, Files: []seadex.File{{Name: s.bestFile, Length: gib}},
			}}})
		}
		up.setCatalogue(p.clock.now(), entries...)
		up.setMapping(rt, fixtureDocument(ids))
		up.setSeries(series...)
		up.setMovies(movies...)
		p.run(rt.Context(), passes.KindFull)

		got := p.copies(rt)
		if len(got) != len(ids) {
			rt.Fatalf("the full check judged %d copies, want %d", len(got), len(ids))
		}
		for k, s := range sent {
			c := got[k]
			if c.Title != s.title {
				rt.Errorf("%v's title = %q, want the arr's bytes %q", k, c.Title, s.title)
			}
			want := judge(fixtureCopy{ID: k.AniListID, Group: map[bool]string{true: bestGroup, false: otherGroup}[s.group == best]}, gib, true)
			if c.Judged.Verdict != want.verdict || c.Judged.Action != want.action || (c.Judged.Finding != "") != want.finding {
				rt.Errorf("%v holding %q against the best %q = %q %q finding %q; want %q %q finding %v",
					k, s.group, best, c.Judged.Verdict, c.Judged.Action, c.Judged.Finding, want.verdict, want.action, want.finding)
			}
			if want.finding {
				parts := keyParts(c.Judged.Finding)
				for _, g := range []string{release.NormalizeGroup(best), release.NormalizeGroup(s.group)} {
					if !slices.Contains(parts, g) {
						rt.Errorf("%v's finding identity %q does not key the group %q as served", k, c.Judged.Finding, g)
					}
				}
			}
		}
		for _, arr := range []string{library.ArrSonarr, library.ArrRadarr} {
			for id, item := range p.libraryItems(rt, arr) {
				if s := sent[view.Key{Arr: arr, AniListID: id}]; item.Title != s.title {
					rt.Errorf("%s item %d's stored title = %q, want %q", arr, id, item.Title, s.title)
				}
			}
		}
		var stored []seadex.Entry
		err = p.c.db.db.View(rt.Context(), func(r *bolttable.ReadTx) (err error) {
			stored, err = p.deps.schema.inputs.Catalogue(r)
			return err
		})
		if err != nil || len(stored) != len(ids) {
			rt.Fatalf("the stored catalogue = %d entries, %v; want %d", len(stored), err, len(ids))
		}
		for i := range stored {
			e := &stored[i]
			s := sent[view.Key{Arr: fixtureCopy{ID: e.AniListID}.arr(), AniListID: e.AniListID}]
			if len(e.Torrents) != 1 || e.Torrents[0].ReleaseGroup != best || len(e.Torrents[0].Files) != 1 || e.Torrents[0].Files[0].Name != s.bestFile {
				rt.Errorf("entry %d's stored torrents = %+v, want group %q and file %q as served", e.AniListID, e.Torrents, best, s.bestFile)
			}
		}

		for line := range bytes.Lines(logs.take()) {
			var rec any
			if err := json.Unmarshal(line, &rec); err != nil {
				rt.Fatalf("log line %q: %v", line, err)
			}
			eachString(rec, func(s string) {
				if i := strings.IndexFunc(s, textsafe.IsUnsafeNonASCII); i >= 0 {
					rt.Errorf("a log record carries %q in %q: %s", []rune(s[i:])[0], s, line)
				}
			})
		}
	})
}

func countArr(copies []fixtureCopy, arr string) int {
	n := 0
	for _, c := range copies {
		if c.arr() == arr {
			n++
		}
	}
	return n
}

var opTestDismiss = store.Op{Name: "test.dismiss", Kind: store.KindAction}

// mappingStored reports whether the store holds a mapping cache with
// records, the stale map a failed animap lookup falls back on.
func (p *passHarness) mappingStored(t harnessT) bool {
	t.Helper()
	var n int
	err := p.c.db.db.View(t.Context(), func(r *bolttable.ReadTx) error {
		c, err := p.deps.schema.inputs.MappingCache(r)
		n = len(c.Records)
		return err
	})
	if err != nil {
		t.Fatalf("reading the mapping cache: %v", err)
	}
	return n > 0
}

// dismissals reads every dismissal row.
func (p *passHarness) dismissals(t harnessT) map[view.Key]triage.Dismissal {
	t.Helper()
	var out map[view.Key]triage.Dismissal
	err := p.c.db.db.View(t.Context(), func(r *bolttable.ReadTx) (err error) {
		out, err = p.deps.schema.triage.Dismissals(r)
		return err
	})
	if err != nil {
		t.Fatalf("reading the dismissals: %v", err)
	}
	return out
}

// wantDismissalsHold checks the invariant that every dismissal names an
// existing copy holding a finding with the dismissal's release_key.
func wantDismissalsHold(t harnessT, what string, copies map[view.Key]view.Copy, ds map[view.Key]triage.Dismissal) {
	t.Helper()
	for k, d := range ds {
		c, ok := copies[k]
		switch {
		case !ok:
			t.Errorf("%s: %v's dismissal names no copy", what, k)
		case c.Shape == view.ShapeHidden || c.Judged.Finding == "":
			t.Errorf("%s: %v's dismissal names a copy holding no finding (%s, %q)", what, k, c.Shape, c.Judged.Action)
		case c.ReleaseKey() != d.ReleaseKey:
			t.Errorf("%s: %v's dismissal hides %q, but the copy's release_key is %q", what, k, d.ReleaseKey, c.ReleaseKey())
		}
	}
}

// TestDismissalInvariant dismisses every copy's finding, then runs a full
// check in which one entry's best changes, one copy gets the best, two
// entries that listed no best gain one, one series' episode files fail and
// one movie leaves Radarr; then a test-only writer changes a dismissed
// copy's release_key with no triage call, and Show again, a filter save and
// an override save end dismissals.
func TestDismissalInvariant(t *testing.T) {
	up := newUpstreamFakes(t)
	p := newPassHarness(t, up, harnessOptions{})
	f := libraryFixture{
		copies: []fixtureCopy{
			{ID: 1, Group: otherGroup, Size: gib},
			{ID: 2, Group: otherGroup, Size: gib},
			{ID: 3, Group: otherGroup, Size: gib},
			{ID: 1001, Group: otherGroup, Size: gib},
			{ID: 1002, Group: otherGroup, Size: gib},
			{ID: 4, Group: otherGroup, Size: gib},
			{ID: 6, Group: otherGroup, Size: gib},
		},
		entries: map[int]int64{1: gib, 2: gib, 3: gib, 1001: gib, 1002: gib, 4: gib, 6: gib},
	}
	newBest, gotBest, kept, left, untouched := f.copies[0].key(), f.copies[1].key(), f.copies[2].key(), f.copies[3].key(), f.copies[4].key()
	noBest := map[view.Key]wire.Action{f.copies[5].key(): wire.ActionTheoreticalBest, f.copies[6].key(): wire.ActionIncomplete}
	f.serve(t, up, p.clock.now())
	var listed []seadex.Entry
	for _, id := range []int{1, 2, 3, 1001, 1002} {
		listed = append(listed, fixtureEntry(id, gib))
	}
	listed = append(listed,
		seadex.Entry{AniListID: 4, TheoreticalBest: "a stated remux"},
		seadex.Entry{AniListID: 6, Incomplete: true})
	up.setCatalogue(p.clock.now(), listed...)
	if rep := p.run(t.Context(), passes.KindFull); rep.Failed || len(rep.Skipped) != 0 {
		t.Fatalf("the first full check = %+v, want a clean pass", rep)
	}
	first := p.copies(t)
	firstKeys := map[view.Key]string{}
	for k, c := range first {
		firstKeys[k] = c.ReleaseKey()
	}
	for k, action := range noBest {
		if c := first[k]; c.Judged.Action != string(action) {
			t.Fatalf("%v under an entry listing no best = %q, want %q", k, c.Judged.Action, action)
		}
	}
	err := p.c.db.db.Write(t.Context(), opTestDismiss, func(tx *store.Tx) error {
		for k, c := range first {
			if err := p.deps.schema.triage.Dismiss(tx, k, c.ReleaseKey(), p.clock.now()); err != nil {
				return fmt.Errorf("%v: %w", k, err)
			}
		}
		return nil
	})
	if err != nil {
		t.Fatalf("dismissing every copy: %v", err)
	}
	if got := p.dismissals(t); len(got) != len(first) {
		t.Fatalf("after dismissing every copy, %d dismissals, want %d", len(got), len(first))
	}

	p.clock.advance(time.Hour)
	var entries []seadex.Entry
	for _, id := range []int{1, 2, 3, 1001, 1002, 4, 6} {
		e := fixtureEntry(id, gib)
		if id == newBest.AniListID {
			e.Torrents[0].URL = "https://nyaa.si/view/9001"
		}
		entries = append(entries, e)
	}
	up.setCatalogue(p.clock.now(), entries...)
	f.copies[1].Group = bestGroup
	up.setLibrary(slices.Delete(slices.Clone(f.copies), 3, 4))
	up.failEpisodes(http.StatusInternalServerError, kept.AniListID)
	if rep := p.run(t.Context(), passes.KindFull); rep.Failed || len(rep.Skipped) != 0 {
		t.Fatalf("the second full check = %+v, want a clean pass", rep)
	}
	up.failEpisodes(0, kept.AniListID)

	copies, ds := p.copies(t), p.dismissals(t)
	was := first[newBest]
	if c := copies[newBest]; c.Judged.Finding == "" || c.ReleaseKey() == was.ReleaseKey() {
		t.Fatalf("series %d after its best changed = finding %q release_key %q; want a finding under a new release_key",
			newBest.AniListID, c.Judged.Finding, c.ReleaseKey())
	}
	for k := range noBest {
		if c := copies[k]; c.Judged.Finding == "" || c.ReleaseKey() == firstKeys[k] {
			t.Fatalf("%v after its entry gained a best = finding %q release_key %q; want a finding under a new release_key", k, c.Judged.Finding, c.ReleaseKey())
		}
	}
	if c := copies[kept]; c.Shape != view.ShapeKept {
		t.Fatalf("series %d after its episode files failed = %s, want kept", kept.AniListID, c.Shape)
	}
	if want := []view.Key{kept, untouched}; !maps.Equal(keySet(ds), map[view.Key]bool{kept: true, untouched: true}) {
		t.Errorf("dismissals after the pass = %v; want only the kept copy's and the unchanged copy's %v (ended: %v, %v, %v)",
			slices.Collect(maps.Keys(ds)), want, newBest, gotBest, left)
	}
	wantDismissalsHold(t, "after the pass", copies, ds)

	t.Run("a dismissal ended by the publish is swept with it", func(t *testing.T) {
		c := copies[newBest]
		c.Judged.ReleaseKey = was.ReleaseKey()
		if err := p.c.db.db.Write(t.Context(), opTestCopies, func(tx *store.Tx) error {
			_, err := p.deps.schema.view.Put(tx, newBest, &c, view.PutOptions{Now: p.clock.now()})
			return err
		}); err != nil {
			t.Fatal(err)
		}
		if _, ok := p.dismissals(t)[newBest]; ok {
			t.Errorf("%v's dismissal stands again under its old release_key, so the full check kept its row", newBest)
		}
	})

	t.Run("a writer that skips triage commits, and its ended dismissal is never read", func(t *testing.T) {
		c := copies[untouched]
		rk := c.ReleaseKey()
		put := func(key string) error {
			c.Judged.ReleaseKey = key
			return p.c.db.db.Write(t.Context(), opTestCopies, func(tx *store.Tx) error {
				_, err := p.deps.schema.view.Put(tx, untouched, &c, view.PutOptions{Now: p.clock.now()})
				return err
			})
		}
		if err := put("other"); err != nil {
			t.Fatalf("the write with no triage call = %v, want it committed", err)
		}
		if _, ok := p.dismissals(t)[untouched]; ok {
			t.Errorf("%v's dismissal is read after its copy's release_key changed", untouched)
		}
		owner := p.ownerSession(t, time.Now())
		id := fmt.Sprintf("%d:%s", untouched.AniListID, untouched.Arr)
		var dismissed []string
		for _, c := range p.libraryCopies(t, owner) {
			if c.Dismissal != nil {
				dismissed = append(dismissed, c.ID)
			}
		}
		if slices.Contains(dismissed, id) || len(dismissed) != len(ds)-1 {
			t.Errorf("the dismissed copies = %v, want %d and not %s", dismissed, len(ds)-1, id)
		}
		if rep := p.run(t.Context(), passes.KindQuick); rep.Failed {
			t.Fatalf("the quick check = %+v, want a clean pass", rep)
		}
		if err := put(rk); err != nil {
			t.Fatal(err)
		}
		if _, ok := p.dismissals(t)[untouched]; !ok {
			t.Errorf("%v's dismissal row is gone after a quick check; only a full check's publish sweeps", untouched)
		}
	})

	t.Run("Show again from the route ends a dismissal and keeps the rest", func(t *testing.T) {
		owner := p.ownerSession(t, time.Now())
		for _, try := range []string{"Show again", "its repeat"} {
			if w := p.call(t, owner, http.MethodDelete, dismissalPath(kept), nil); w.Code != http.StatusNoContent {
				t.Fatalf("%s of %v = %d %s, want 204", try, kept, w.Code, w.Body)
			}
		}
		after := p.dismissals(t)
		if _, ok := after[kept]; ok {
			t.Errorf("%v is still dismissed after Show again", kept)
		}
		if _, ok := after[untouched]; !ok || len(after) != 1 {
			t.Errorf("dismissals after Show again of %v = %v, want only %v's", kept, slices.Collect(maps.Keys(after)), untouched)
		}
		wantDismissalsHold(t, "after Show again", p.copies(t), after)
	})

	t.Run("a filter save ends the dismissals its re-judge clears", func(t *testing.T) {
		p.saveSettings(t, &settings.Filters{RequireDualAudio: true})
		copies, ds := p.copies(t), p.dismissals(t)
		if c := copies[untouched]; c.Judged.Finding != "" {
			t.Fatalf("%v under require_dual_audio = finding %q, want none", untouched, c.Judged.Finding)
		}
		if _, ok := ds[untouched]; ok {
			t.Errorf("%v's dismissal outlived the save that cleared its finding", untouched)
		}
		wantDismissalsHold(t, "after the filter save", copies, ds)
	})

	t.Run("an override save that takes a copy away ends its dismissal", func(t *testing.T) {
		p.saveSettings(t, &settings.Filters{})
		c, ok := p.copies(t)[untouched]
		if !ok || c.Judged.Finding == "" {
			t.Fatalf("%v with the filter off = %+v, want its finding back", untouched, c)
		}
		err := p.c.db.db.Write(t.Context(), opTestDismiss, func(tx *store.Tx) error {
			return p.deps.schema.triage.Dismiss(tx, untouched, c.ReleaseKey(), p.clock.now())
		})
		if err != nil {
			t.Fatal(err)
		}
		p.saveOverride(t, untouched.AniListID, movieOverride(untouched.AniListID, movedTMDB(untouched.AniListID)))
		copies, ds := p.copies(t), p.dismissals(t)
		if _, ok := copies[untouched]; ok {
			t.Errorf("%v stands after an override routed its entry away", untouched)
		}
		if _, ok := ds[untouched]; ok {
			t.Errorf("%v's dismissal outlived its copy", untouched)
		}
		wantDismissalsHold(t, "after the override save", copies, ds)
	})
}

// TestSkippedArrKeepsDismissals dismisses a Sonarr copy, restarts over a
// format reset of inputs and view, runs a full check with Sonarr's list
// failing and then one with Sonarr back: the dismissal stands under its
// release_key, since the skipped arr's absent copy is no evidence it ended.
func TestSkippedArrKeepsDismissals(t *testing.T) {
	up := newUpstreamFakes(t)
	p := newPassHarness(t, up, harnessOptions{})
	f := libraryFixture{
		copies:  []fixtureCopy{{ID: 1, Group: otherGroup, Size: gib}, {ID: 1001, Group: otherGroup, Size: gib}},
		entries: map[int]int64{1: gib, 1001: gib},
	}
	k := f.copies[0].key()
	c := firstFullCheck(t, p, &f)[k]
	if err := p.c.db.db.Write(t.Context(), opTestDismiss, func(tx *store.Tx) error {
		return p.deps.schema.triage.Dismiss(tx, k, c.ReleaseKey(), p.clock.now())
	}); err != nil {
		t.Fatal(err)
	}
	p.close(t)
	resetFormats(t, p.deps.path, store.NSInputs, store.NSView)
	p.compose(t, harnessOptions{})
	if n := len(p.copies(t)); n != 0 {
		t.Fatalf("copies after the reset = %d, want 0", n)
	}

	up.failLists(0, http.StatusServiceUnavailable, 0)
	p.clock.advance(time.Hour)
	if rep := p.run(t.Context(), passes.KindFull); len(rep.Skipped) != 1 || rep.Skipped[0].Arr != library.ArrSonarr {
		t.Fatalf("the full check with Sonarr down skipped %+v, want Sonarr", rep.Skipped)
	}
	up.failLists(0, 0, 0)
	p.clock.advance(time.Hour)
	if rep := p.run(t.Context(), passes.KindFull); rep.Failed || len(rep.Skipped) != 0 {
		t.Fatalf("the full check with Sonarr back = %+v, want a clean pass", rep)
	}
	if back := p.copies(t)[k]; back.ReleaseKey() != c.ReleaseKey() {
		t.Fatalf("%v's release_key = %q, want %q", k, back.ReleaseKey(), c.ReleaseKey())
	}
	if d, ok := p.dismissals(t)[k]; !ok || d.ReleaseKey != c.ReleaseKey() {
		t.Errorf("%v's dismissal = %+v (found %v), want it standing under %q", k, d, ok, c.ReleaseKey())
	}
}

// resetFormats zeroes each namespace's stored format digest on the closed
// file at path, so the next open resets them as a release changing their
// format does.
func resetFormats(t *testing.T, path string, nss ...store.NamespaceSpec) {
	t.Helper()
	db, err := bbolt.Open(path, 0o600, nil)
	if err != nil {
		t.Fatal(err)
	}
	err = db.Update(func(tx *bbolt.Tx) error {
		for _, ns := range nss {
			if err := tx.Bucket([]byte(ns.Name)).Put([]byte("digest"), make([]byte, 32)); err != nil {
				return err
			}
		}
		return nil
	})
	if cerr := db.Close(); err != nil || cerr != nil {
		t.Fatal(err, cerr)
	}
}
