package inputs_test

import (
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/cplieger/seadex-scout/internal/inputs"
	"github.com/cplieger/seadex-scout/internal/store"
	"github.com/cplieger/seadex-scout/internal/tagfilter"
	"pgregory.net/rapid"
)

// censusPool is the tags a drawn catalogue may carry: enough to pass
// MaxTags, and one a byte over tagfilter.MaxTagLen.
var censusPool = func() []string {
	out := make([]string, 0, inputs.MaxTags+101)
	for i := range inputs.MaxTags + 100 {
		out = append(out, fmt.Sprintf("Tag %03d", i))
	}
	return append(out, strings.Repeat("L", tagfilter.MaxTagLen+1))
}()

// drawCensus draws a catalogue's torrents over censusPool, each tag in a
// random case, and answers its census as the publish stores it.
func drawCensus(t *rapid.T) []inputs.TagCount {
	n := rapid.SampledFrom([]int{0, 3, 40, inputs.MaxTags - 1, inputs.MaxTags, inputs.MaxTags + 1, len(censusPool)}).Draw(t, "distinct")
	var torrents [][]string
	for _, tag := range rapid.Permutation(censusPool).Draw(t, "pool")[:n] {
		for range rapid.IntRange(1, 3).Draw(t, "carriers") {
			spelled := tag
			if rapid.Bool().Draw(t, "lower") {
				spelled = strings.ToLower(tag)
			}
			torrents = append(torrents, []string{spelled})
		}
	}
	var out []inputs.TagCount
	for _, c := range tagfilter.Census(slices.Values(torrents)) {
		out = append(out, inputs.TagCount{Tag: c.Key, Label: c.Label, Torrents: c.Torrents})
	}
	return out
}

func drawNamed(t *rapid.T) []string {
	n := rapid.IntRange(0, 32).Draw(t, "named")
	out := make([]string, n)
	for i := range out {
		out[i] = tagfilter.Canonical(rapid.SampledFrom(censusPool).Draw(t, "name"))
	}
	return out
}

// TestCensusRowsFollowTheCatalogueAndTheFilters runs censuses and Filters
// prunes in turn and checks each stored census against the census it was
// given, the filter names and the rows before it.
func TestCensusRowsFollowTheCatalogueAndTheFilters(t *testing.T) {
	rapid.Check(t, func(rt *rapid.T) {
		f := openStore(t)
		at := ms("2026-11-01T00:00:00Z")
		f.write(t, func(tx *store.Tx) error { return f.in.ReplaceCatalogue(tx, nil, 0, at) })
		for step := range rapid.IntRange(1, 4).Draw(rt, "steps") {
			now := at.Add(time.Duration(step+1) * time.Hour)
			before := byTag(f.tags(t))
			named := drawNamed(rt)
			if rapid.Bool().Draw(rt, "prune") {
				f.write(t, func(tx *store.Tx) error { return f.in.PruneTags(tx, names(named...)) })
				checkPrune(rt, before, byTag(f.tags(t)), names(named...))
				continue
			}
			census := drawCensus(rt)
			f.census(t, now, names(named...), census...)
			checkCensus(rt, &censusStep{
				before: before, after: byTag(f.tags(t)), census: census,
				named: names(named...), dropped: f.tagsDropped(t), now: now,
			})
		}
	})
}

func byTag(tags []inputs.Tag) map[string]inputs.Tag {
	out := make(map[string]inputs.Tag, len(tags))
	for _, tag := range tags {
		out[tag.Tag] = tag
	}
	return out
}

type censusStep struct {
	now           time.Time
	before, after map[string]inputs.Tag
	named         func(string) bool
	census        []inputs.TagCount
	dropped       int
}

func checkCensus(t *rapid.T, s *censusStep) {
	counted := map[string]inputs.TagCount{}
	for _, c := range s.census {
		counted[c.Tag] = c
	}
	if len(s.after) > inputs.MaxTags {
		t.Fatalf("%d rows stored, want at most %d", len(s.after), inputs.MaxTags)
	}
	for tag, row := range s.after {
		if len(tag) > tagfilter.MaxTagLen {
			t.Errorf("row %q is over %d bytes", tag, tagfilter.MaxTagLen)
		}
		checkRow(t, s, &row, counted)
	}
	var droppedMax, keptMin int
	keptMin = 1 << 30
	missing := 0
	for _, c := range s.census {
		_, kept := s.after[c.Tag]
		switch {
		case !kept && s.named(c.Tag):
			t.Errorf("tag %q a filter names was dropped", c.Tag)
		case !kept:
			missing++
			droppedMax = max(droppedMax, c.Torrents)
		case !s.named(c.Tag):
			keptMin = min(keptMin, c.Torrents)
		}
	}
	for tag := range s.before {
		if _, kept := s.after[tag]; !kept && s.named(tag) {
			t.Errorf("stored tag %q a filter names was deleted", tag)
		}
	}
	if s.dropped != missing {
		t.Errorf("TagsDropped = %d, want the %d counted tags left out", s.dropped, missing)
	}
	if missing > 0 && (len(s.after) != inputs.MaxTags || droppedMax > keptMin) {
		t.Errorf("%d tags dropped with %d rows stored, the most used dropped at %d torrents, the least used kept at %d",
			missing, len(s.after), droppedMax, keptMin)
	}
}

func checkRow(t *rapid.T, s *censusStep, row *inputs.Tag, counted map[string]inputs.TagCount) {
	prev, existed := s.before[row.Tag]
	switch {
	case existed && !row.FirstSeen.Equal(prev.FirstSeen):
		t.Errorf("row %q first seen %v, want the stored %v", row.Tag, row.FirstSeen, prev.FirstSeen)
	case !existed && !row.FirstSeen.Equal(s.now):
		t.Errorf("new row %q first seen %v, want %v", row.Tag, row.FirstSeen, s.now)
	}
	c, ok := counted[row.Tag]
	if ok {
		if row.Torrents != c.Torrents || row.Label != c.Label || !row.GoneSince.IsZero() {
			t.Errorf("row %+v, want the census row %+v, not gone", row, c)
		}
		return
	}
	if row.Torrents != 0 || !s.named(row.Tag) || !existed {
		t.Errorf("row %+v outside the census, want only a stored tag a filter names, at 0", row)
	}
	if want := prev.GoneSince; want.IsZero() && !row.GoneSince.Equal(s.now) || !want.IsZero() && !row.GoneSince.Equal(want) {
		t.Errorf("row %q gone since %v, want the first census without it", row.Tag, row.GoneSince)
	}
}

func checkPrune(t *rapid.T, before, after map[string]inputs.Tag, named func(string) bool) {
	for tag, row := range before {
		_, kept := after[tag]
		if want := row.Torrents > 0 || named(tag); kept != want {
			t.Errorf("after the prune, %+v stored = %t, want %t", row, kept, want)
		}
	}
	if len(after) > len(before) {
		t.Errorf("the prune added rows: %d before, %d after", len(before), len(after))
	}
}
