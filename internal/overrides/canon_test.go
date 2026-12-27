package overrides

import (
	"testing"

	"github.com/cplieger/seadex-scout/internal/store/storetest"
)

func TestCanonicalEncoding(t *testing.T) {
	t.Run("user.overrides", func(t *testing.T) { storetest.CanonicalProperty[overrideRow](t, nil) })
}
