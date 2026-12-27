package grablog

import (
	"testing"

	"github.com/cplieger/seadex-scout/internal/store/storetest"
)

func TestCanonicalEncoding(t *testing.T) {
	t.Run("grabs.log", func(t *testing.T) { storetest.CanonicalProperty[recordRow](t, nil) })
	t.Run("arr.grab_open", func(t *testing.T) { storetest.CanonicalProperty[openRow](t, nil) })
	t.Run("arr.grab_progress", func(t *testing.T) { storetest.CanonicalProperty[progressRow](t, nil) })
}
