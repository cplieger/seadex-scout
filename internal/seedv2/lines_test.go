package seedv2

import (
	"slices"
	"testing"

	"github.com/cplieger/go/slogx/capture"
)

func TestSeedLinesNameTheSeed(t *testing.T) {
	f := newSeedFixture(t, ConfigFile, OverridesFile)
	rec := capture.Default(t)
	f.mustSeed(t)

	t.Run("v2 seed applied names the seed as its actor", func(t *testing.T) {
		if got, _ := rec.AttrValueExact("v2 seed applied", "actor"); got != "seed" {
			t.Errorf("actor = %q, want seed", got)
		}
	})
	t.Run("every settings saved line of the seed's write names the seed", func(t *testing.T) {
		got := rec.AttrValuesExact("settings saved", "actor")
		if len(got) == 0 || slices.ContainsFunc(got, func(a string) bool { return a != "seed" }) {
			t.Errorf("settings saved actors = %q, want seed on each", got)
		}
	})
}
