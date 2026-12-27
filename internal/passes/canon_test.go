package passes

import (
	"testing"

	"github.com/cplieger/seadex-scout/internal/store/storetest"
)

func TestCanonicalEncoding(t *testing.T) {
	t.Run("runs.runs", func(t *testing.T) { storetest.CanonicalProperty[runRow](t, nil) })
	t.Run("runs.runs_latest", func(t *testing.T) { storetest.CanonicalProperty[latestRow](t, nil) })
}
