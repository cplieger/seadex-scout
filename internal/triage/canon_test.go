package triage

import (
	"testing"

	"github.com/cplieger/seadex-scout/internal/store"
	"github.com/cplieger/seadex-scout/internal/store/storetest"
	"pgregory.net/rapid"
)

func TestCanonicalEncoding(t *testing.T) {
	t.Run("user.dismissals", func(t *testing.T) { storetest.CanonicalProperty[dismissalRow](t, genDismissal) })
	t.Run("user.seen", func(t *testing.T) { storetest.CanonicalProperty[seenRow](t, nil) })
}

var genDismissal = rapid.Custom(func(t *rapid.T) dismissalRow {
	return dismissalRow{
		ReleaseKey: rapid.String().Draw(t, "key"),
		Action:     rapid.String().Draw(t, "action"),
		Groups:     rapid.SliceOfN(rapid.String(), 0, 4).Draw(t, "groups"),
		At:         store.Millis(rapid.Int64().Draw(t, "at")),
	}
})
