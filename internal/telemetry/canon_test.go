package telemetry

import (
	"testing"

	"github.com/cplieger/seadex-scout/internal/store/storetest"
)

func TestCanonicalEncoding(t *testing.T) {
	t.Run("telemetry.requests", func(t *testing.T) { storetest.CanonicalProperty[requestRow](t, nil) })
	t.Run("telemetry.call_buckets", func(t *testing.T) { storetest.CanonicalProperty[bucketRow](t, nil) })
}
