package arrcmd

import (
	"testing"

	"github.com/cplieger/seadex-scout/internal/store/storetest"
)

func TestCanonicalEncoding(t *testing.T) {
	t.Run("arr.grab_batches", func(t *testing.T) { storetest.CanonicalProperty[batchRow](t, nil) })
}
