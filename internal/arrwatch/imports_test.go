package arrwatch_test

import (
	"slices"
	"testing"
	"time"

	"github.com/cplieger/seadex-scout/internal/audit"
	"github.com/cplieger/seadex-scout/internal/view"
)

// importFixture is a library holding one series with two entries, item 100,
// read at t0, and a watch that has not ticked.
func importFixture(t *testing.T) (f *fixture, a *arrFake, asked func(minute int) int) {
	t.Helper()
	f, a = newFixture(t), newArrFake(t, sonarr4Wire)
	f.putCopy(sonarr1, 100, view.Judged{})
	f.putCopy(sonarr2, 100, view.Judged{})
	f.readAt = map[int]time.Time{100: t0}
	return f, a, func(minute int) int {
		t.Helper()
		f.asked = nil
		f.tick(a, minute)
		for _, ids := range f.asked {
			if !slices.Equal(ids, []int{sonarr1.AniListID, sonarr2.AniListID}) {
				t.Errorf("minute %d: asked for %v, want both entries of the series", minute, ids)
			}
		}
		return len(f.asked)
	}
}

func minute(n int) time.Time { return t0.Add(time.Duration(n) * time.Minute) }

func TestAnImportAsksUntilItsTitleIsRead(t *testing.T) {
	f, a, asked := importFixture(t)
	a.set(nil, imported(1, minute(-5), "OLD", 1), grabbed(2, minute(1), "H1", 1))
	if n := asked(1); n != 0 {
		t.Errorf("an import from before the read asked %d times, want never", n)
	}
	a.set(nil, imported(3, minute(1), "H1", 1))
	if n := asked(2); n != 1 {
		t.Fatalf("an import after the read asked %d times, want once", n)
	}
	if n := asked(3); n != 0 {
		t.Errorf("while its check is on its way it asked %d times more", n)
	}
	f.readAt[100] = minute(3)
	if n := asked(30); n != 0 {
		t.Errorf("once the title was read it asked %d times more", n)
	}
}

// TestAFileThatCameOrWentAnotherWayAsks: one imported from a folder or deleted
// belongs to no grab, and changes what the title holds all the same.
func TestAFileThatCameOrWentAnotherWayAsks(t *testing.T) {
	for _, tc := range []struct {
		w      arrWire
		item   int
		events []string
	}{
		{w: sonarr4Wire, item: seriesItem, events: []string{"seriesFolderImported", "episodeFileDeleted"}},
		{w: radarrWire, item: movieItem, events: []string{"movieFolderImported", "movieFileDeleted"}},
	} {
		for _, event := range tc.events {
			t.Run(event, func(t *testing.T) {
				f, a := newFixture(t), newArrFake(t, tc.w)
				key := view.Key{Arr: tc.w.arr, AniListID: 5001}
				f.putCopy(key, tc.item, view.Judged{})
				f.readAt = map[int]time.Time{tc.item: t0}
				a.set(nil, entry{id: 1, date: minute(1), event: event, episode: 1})
				f.tick(a, 2)
				if len(f.asked) != 1 || !slices.Equal(f.asked[0], []int{5001}) {
					t.Errorf("asked for %v, want the title's entry once", f.asked)
				}
			})
		}
	}
}

// TestACheckThatReadNothingIsAskedForAgain: it was skipped, or the arr did
// not answer it. The wait doubles, so a title nothing can read stays cheap.
func TestACheckThatReadNothingIsAskedForAgain(t *testing.T) {
	_, a, asked := importFixture(t)
	a.set(nil, imported(1, minute(1), "H1", 1))
	var at []int
	for m := 2; m < 120; m++ {
		for range asked(m) {
			at = append(at, m)
		}
	}
	if want := []int{2, 12, 32, 72}; !slices.Equal(at, want) {
		t.Errorf("asked in the minutes %v, want %v", at, want)
	}
}

func TestARefusedAskIsMadeAgainAtTheNextTick(t *testing.T) {
	f, a, asked := importFixture(t)
	a.set(nil, imported(1, minute(1), "H1", 1))
	f.refuse = true
	first, second := asked(2), asked(3)
	f.refuse = false
	if third, fourth := asked(4), asked(5); first != 1 || second != 1 || third != 1 || fourth != 0 {
		t.Errorf("asks per tick %d %d %d %d, want one a tick until it is taken", first, second, third, fourth)
	}
}

// TestASecondImportDoesNotWaitForTheFirst: an episode a minute, each read by
// the check the one before asked for, or not.
func TestASecondImportDoesNotWaitForTheFirst(t *testing.T) {
	_, a, asked := importFixture(t)
	a.set(nil, imported(1, minute(1), "H1", 1))
	first := asked(2)
	a.set(nil, imported(1, minute(1), "H1", 1), imported(2, minute(3), "H2", 1))
	if second := asked(3); first != 1 || second != 1 {
		t.Errorf("the imports asked %d and %d times, want once each", first, second)
	}
}

// TestARestartForgetsNoImport: the check was asked for and read nothing.
func TestARestartForgetsNoImport(t *testing.T) {
	f, a, asked := importFixture(t)
	a.set(nil, imported(1, minute(1), "H1", 1))
	asked(2)
	f.restart()
	if n := asked(3); n != 1 {
		t.Errorf("after a restart the import asked %d times, want once", n)
	}
}

// TestAnArrWhoseClockRunsAheadAsksOnce: it dates the import after every read
// for hours, and the read that followed the ask settles it all the same.
func TestAnArrWhoseClockRunsAheadAsksOnce(t *testing.T) {
	f, a, asked := importFixture(t)
	a.set(nil, imported(1, minute(180), "H1", 1))
	n := asked(1)
	f.readAt[100] = minute(1).Add(time.Second)
	for m := 2; m < 60; m++ {
		n += asked(m)
	}
	if n != 1 {
		t.Errorf("one import asked %d times, want once", n)
	}
}

// TestATitleTheLibraryLacksAsksForNothing: the next full check reads it.
func TestATitleTheLibraryLacksAsksForNothing(t *testing.T) {
	f, a, asked := importFixture(t)
	f.readAt = nil
	a.set(nil, imported(1, minute(1), "H1", 1))
	if n := asked(2); n != 0 {
		t.Errorf("asked %d times, want never", n)
	}
}

// TestATitleSeaDexDoesNotListAsksForNothing: a check asks SeaDex for the entry
// and reads the items of its answer, so it would never read this one.
func TestATitleSeaDexDoesNotListAsksForNothing(t *testing.T) {
	f, a := newFixture(t), newArrFake(t, sonarr4Wire)
	f.putCopy(sonarr1, 100, view.Judged{Verdict: string(audit.VerdictNotOnSeaDex)})
	f.readAt = map[int]time.Time{100: t0}
	a.set(nil, imported(1, minute(1), "H1", 1))
	if f.tick(a, 2); len(f.asked) != 0 {
		t.Errorf("asked for %v, want nothing", f.asked)
	}
}

// TestABacklogIsAskedForInParts: SeaDex answers one check for 100 entries.
func TestABacklogIsAskedForInParts(t *testing.T) {
	f, a := newFixture(t), newArrFake(t, radarrWire)
	f.readAt = map[int]time.Time{}
	var films []entry
	for i := 1; i <= 230; i++ {
		f.putCopy(view.Key{Arr: a.w.arr, AniListID: 5000 + i}, i, view.Judged{})
		f.readAt[i] = t0
		film := imported(i, minute(1), "H", 0)
		film.item = i
		films = append(films, film)
	}
	a.set(nil, films...)
	seen := map[int]int{}
	for n := 2; n <= 5; n++ {
		f.asked = nil
		f.tick(a, n)
		for _, ids := range f.asked {
			if len(ids) > 100 {
				t.Errorf("minute %d: one check for %d entries, want 100 at most", n, len(ids))
			}
			for _, id := range ids {
				seen[id]++
			}
		}
	}
	if len(seen) != 230 {
		t.Errorf("%d entries were asked for, want all 230", len(seen))
	}
	for id, n := range seen {
		if n != 1 {
			t.Errorf("entry %d was asked for %d times, want once", id, n)
		}
	}
}
