package indexer

import (
	"testing"
	"time"
)

// TestSnapshotServed pins the served count GET /api/v1/feed reports: an item
// first seen inside the 14-day window, per scope.
func TestSnapshotServed(t *testing.T) {
	now := time.Date(2026, 11, 9, 12, 0, 0, 0, time.UTC)
	s := &Snapshot{snap: snapshot{
		NyaaFeed: []journalItem{
			{Key: "fresh", FirstSeen: now.Add(-time.Hour)},
			{Key: "at the edge", FirstSeen: now.Add(-14 * 24 * time.Hour)},
			{Key: "aged out", FirstSeen: now.Add(-14*24*time.Hour - time.Millisecond)},
		},
		ABFeed: []journalItem{{Key: "ab", FirstSeen: now}},
	}}
	for scope, want := range map[string]int{"nyaa": 2, "ab": 1, "torznab": 0} {
		if got := s.Served(scope, now); got != want {
			t.Errorf("Served(%q) = %d, want %d", scope, got, want)
		}
	}
}
