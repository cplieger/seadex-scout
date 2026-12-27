package settings

import (
	"testing"

	"github.com/cplieger/seadex-scout/internal/tagfilter"
)

func TestFiltersTagFilter(t *testing.T) {
	t.Run("no exclude tags excludes nothing", func(t *testing.T) {
		f := Filters{}
		if got := f.TagFilter(); got.Len() != 0 {
			t.Errorf("TagFilter() excludes %d tags, want none", got.Len())
		}
	})
	t.Run("a tag excludes on the surfaces it names only", func(t *testing.T) {
		f := Filters{ExcludeTags: map[string][]string{"broken": {"feed"}}}
		tags := f.TagFilter()
		if !tags.Excludes([]string{"Broken"}, tagfilter.SurfaceFeed) {
			t.Error("a Broken torrent is served on the feed, want it excluded there")
		}
		if tags.Excludes([]string{"Broken"}, tagfilter.SurfaceReport) {
			t.Error("a Broken torrent is excluded from the report, which the tag does not name")
		}
	})
}
