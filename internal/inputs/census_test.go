package inputs_test

import (
	"fmt"
	"reflect"
	"slices"
	"testing"
	"time"

	"github.com/cplieger/bolttable"
	"github.com/cplieger/seadex-scout/internal/inputs"
	"github.com/cplieger/seadex-scout/internal/store"
)

func names(tags ...string) func(string) bool {
	return func(tag string) bool { return slices.Contains(tags, tag) }
}

func (f *fixture) tags(t *testing.T) []inputs.Tag {
	t.Helper()
	var got []inputs.Tag
	f.read(t, func(r *bolttable.ReadTx) (err error) { got, err = f.in.Tags(r); return err })
	return got
}

func (f *fixture) tagsDropped(t *testing.T) int {
	t.Helper()
	var meta inputs.CatalogueMeta
	f.read(t, func(r *bolttable.ReadTx) (err error) { meta, _, err = f.in.CatalogueMetaOf(r); return err })
	return meta.TagsDropped
}

func (f *fixture) census(t *testing.T, at time.Time, named func(string) bool, counts ...inputs.TagCount) {
	t.Helper()
	f.write(t, func(tx *store.Tx) error { return f.in.ApplyCensus(tx, counts, named, at) })
}

func TestApplyCensus(t *testing.T) {
	t1, t2, t3, t4 := ms("2026-11-01T00:00:00Z"), ms("2026-11-02T00:00:00Z"), ms("2026-11-03T00:00:00Z"), ms("2026-11-04T00:00:00Z")
	a, b, c := inputs.TagCount{Tag: "a", Label: "A", Torrents: 1}, inputs.TagCount{Tag: "b", Label: "B", Torrents: 2}, inputs.TagCount{Tag: "c", Label: "C", Torrents: 3}

	t.Run("a tag no filter names is deleted once no torrent carries it", func(t *testing.T) {
		f := openStore(t)
		f.census(t, t1, names(), b, a)
		f.census(t, t2, names(), c, b)
		want := []inputs.Tag{
			{Tag: "b", Label: "B", Torrents: 2, FirstSeen: t1},
			{Tag: "c", Label: "C", Torrents: 3, FirstSeen: t2},
		}
		if got := f.tags(t); !reflect.DeepEqual(got, want) {
			t.Errorf("Tags = %+v\nwant %+v", got, want)
		}
	})

	f := openStore(t)
	f.census(t, t1, names("a"), b, a)
	f.census(t, t2, names("a"), c, b)
	t.Run("a filter-named tag stays at count 0, gone since that census", func(t *testing.T) {
		want := []inputs.Tag{
			{Tag: "a", Label: "A", Torrents: 0, FirstSeen: t1, GoneSince: t2},
			{Tag: "b", Label: "B", Torrents: 2, FirstSeen: t1},
			{Tag: "c", Label: "C", Torrents: 3, FirstSeen: t2},
		}
		if got := f.tags(t); !reflect.DeepEqual(got, want) {
			t.Errorf("Tags = %+v\nwant %+v", got, want)
		}
	})
	f.census(t, t3, names("a"), inputs.TagCount{Tag: "a", Label: "A", Torrents: 4}, c, b)
	t.Run("a tag that returns takes its new count and keeps its first sighting", func(t *testing.T) {
		want := inputs.Tag{Tag: "a", Label: "A", Torrents: 4, FirstSeen: t1}
		if got := f.tags(t)[0]; !reflect.DeepEqual(got, want) {
			t.Errorf("Tags[a] = %+v, want %+v", got, want)
		}
	})
	f.census(t, t4, names("a"), c, b)
	t.Run("it leaves again later, gone since the later census", func(t *testing.T) {
		want := inputs.Tag{Tag: "a", Label: "A", Torrents: 0, FirstSeen: t1, GoneSince: t4}
		if got := f.tags(t)[0]; !reflect.DeepEqual(got, want) {
			t.Errorf("Tags[a] = %+v, want %+v", got, want)
		}
	})
	t.Run("an unchanged census writes nothing", func(t *testing.T) {
		before := f.changes(t)
		f.census(t, ms("2026-11-05T00:00:00Z"), names("a"), c, b)
		if after := f.changes(t); after != before {
			t.Errorf("an unchanged census recorded %d changes", after-before)
		}
	})
}

// manyTags is n census rows, most used first: tag i is carried by n-i torrents.
func manyTags(n int) []inputs.TagCount {
	out := make([]inputs.TagCount, n)
	for i := range out {
		key := fmt.Sprintf("tag %04d", i)
		out[i] = inputs.TagCount{Tag: key, Label: key, Torrents: n - i}
	}
	return out
}

func TestApplyCensusKeepsAtMostMaxTagsRows(t *testing.T) {
	at := ms("2026-11-01T00:00:00Z")
	census := manyTags(inputs.MaxTags + 88)
	leastUsed := census[len(census)-1].Tag
	f := openStore(t)
	f.write(t, func(tx *store.Tx) error { return f.in.ReplaceCatalogue(tx, nil, 0, at) })
	f.census(t, at, names("gone", leastUsed), inputs.TagCount{Tag: "gone", Label: "Gone", Torrents: 1})
	f.census(t, at.Add(time.Hour), names("gone", leastUsed), census...)
	got := f.tags(t)
	have := map[string]int{}
	for _, tag := range got {
		have[tag.Tag] = tag.Torrents
	}

	t.Run("the census holds MaxTags rows", func(t *testing.T) {
		if len(got) != inputs.MaxTags {
			t.Errorf("len(Tags) = %d, want %d", len(got), inputs.MaxTags)
		}
	})
	t.Run("a filter-named tag is never dropped, used or gone", func(t *testing.T) {
		if n, ok := have[leastUsed]; !ok || n != 1 {
			t.Errorf("the least-used tag a filter names: count %d, stored %t; want 1, stored", n, ok)
		}
		if n, ok := have["gone"]; !ok || n != 0 {
			t.Errorf("the gone tag a filter names: count %d, stored %t; want 0, stored", n, ok)
		}
	})
	t.Run("the least-used tags no filter names are dropped", func(t *testing.T) {
		for i, c := range census[:inputs.MaxTags-2] {
			if have[c.Tag] != c.Torrents {
				t.Errorf("census[%d] %q: stored count %d, want %d", i, c.Tag, have[c.Tag], c.Torrents)
			}
		}
		for _, c := range census[inputs.MaxTags-2 : len(census)-1] {
			if _, ok := have[c.Tag]; ok {
				t.Errorf("tag %q (%d torrents) is stored, want it dropped", c.Tag, c.Torrents)
			}
		}
	})
	t.Run("the catalogue meta row counts the dropped tags", func(t *testing.T) {
		if n := f.tagsDropped(t); n != 89 {
			t.Errorf("TagsDropped = %d, want 89", n)
		}
	})
	t.Run("a census that fits drops nothing", func(t *testing.T) {
		f.census(t, at.Add(2*time.Hour), names("gone", leastUsed), census[:10]...)
		if n := f.tagsDropped(t); n != 0 {
			t.Errorf("TagsDropped = %d, want 0", n)
		}
		if n := len(f.tags(t)); n != 12 {
			t.Errorf("len(Tags) = %d, want the 10 counted and the two gone tags a filter names", n)
		}
	})
}

func TestPruneTags(t *testing.T) {
	at := ms("2026-11-01T00:00:00Z")
	f := openStore(t)
	used := inputs.TagCount{Tag: "used", Label: "Used", Torrents: 5}
	f.census(t, at, names("gone", "kept"), used,
		inputs.TagCount{Tag: "gone", Label: "Gone", Torrents: 1}, inputs.TagCount{Tag: "kept", Label: "Kept", Torrents: 1})
	f.census(t, at.Add(time.Hour), names("gone", "kept"), used)

	f.write(t, func(tx *store.Tx) error { return f.in.PruneTags(tx, names("kept")) })
	var got []string
	for _, tag := range f.tags(t) {
		got = append(got, tag.Tag)
	}
	if want := []string{"kept", "used"}; !slices.Equal(got, want) {
		t.Errorf("after the prune, Tags = %v, want %v: the gone tag no filter names deleted", got, want)
	}
}

func TestApplyCensusKeepsEveryNamedTagPastMaxTags(t *testing.T) {
	at := ms("2026-11-01T00:00:00Z")
	census := manyTags(inputs.MaxTags + 8)
	named := make([]string, 0, inputs.MaxTags+1)
	for _, c := range census[len(census)-inputs.MaxTags-1:] {
		named = append(named, c.Tag)
	}
	f := openStore(t)
	f.write(t, func(tx *store.Tx) error { return f.in.ReplaceCatalogue(tx, nil, 0, at) })
	f.census(t, at, names(named...), census...)
	got := f.tags(t)
	have := map[string]bool{}
	for _, tag := range got {
		have[tag.Tag] = true
	}
	t.Run("every filter-named tag is stored", func(t *testing.T) {
		if len(got) != inputs.MaxTags+1 {
			t.Errorf("len(Tags) = %d, want the %d tags the filters name", len(got), inputs.MaxTags+1)
		}
		for _, tag := range named {
			if !have[tag] {
				t.Errorf("tag %q a filter names was dropped", tag)
			}
		}
	})
	t.Run("only the tags no filter names are dropped", func(t *testing.T) {
		if n := f.tagsDropped(t); n != 7 {
			t.Errorf("TagsDropped = %d, want the 7 tags no filter names", n)
		}
	})
}
