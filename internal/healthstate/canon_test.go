package healthstate

import (
	"testing"

	"github.com/cplieger/seadex-scout/internal/store/storetest"
)

func TestCanonicalEncoding(t *testing.T) {
	t.Run("health.conditions", func(t *testing.T) { storetest.CanonicalProperty[conditionRow](t, nil) })
	t.Run("health.observations", func(t *testing.T) { storetest.CanonicalProperty[observationRow](t, nil) })
	t.Run("health.problems", func(t *testing.T) { storetest.CanonicalProperty[problemRow](t, nil) })
}
