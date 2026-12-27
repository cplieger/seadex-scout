package wire_test

import (
	"slices"
	"testing"

	"github.com/cplieger/seadex-scout/internal/wire"
)

// A release line's status is its grab record's state cast to ReleaseStatus,
// so the filter's values must hold every GrabState, in GrabState's order.
func TestReleaseStatusValuesFollowGrabStates(t *testing.T) {
	want := append([]string{string(wire.ReleaseNotGrabbed)}, wire.GrabState("").Values()...)
	want = append(want, string(wire.ReleaseUnknown))
	if got := wire.ReleaseStatus("").Values(); !slices.Equal(got, want) {
		t.Fatalf("ReleaseStatus.Values() = %q, want %q", got, want)
	}
}
