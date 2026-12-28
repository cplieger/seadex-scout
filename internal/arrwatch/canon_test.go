package arrwatch

import (
	"testing"

	"github.com/cplieger/seadex-scout/internal/store/storetest"
)

func TestCanonicalEncoding(t *testing.T) {
	t.Run("arr.watch", func(t *testing.T) { storetest.CanonicalProperty[watchRow](t, nil) })
	t.Run("grabs.cursors", func(t *testing.T) { storetest.CanonicalProperty[cursorRow](t, nil) })
}
