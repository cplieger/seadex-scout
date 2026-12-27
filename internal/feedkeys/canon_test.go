package feedkeys

import (
	"testing"

	"github.com/cplieger/seadex-scout/internal/store/storetest"
)

func TestCanonicalEncoding(t *testing.T) {
	t.Run("user.feed_keys", func(t *testing.T) { storetest.CanonicalProperty[keyRow](t, nil) })
}
