package finding

import "testing"

func TestHolds(t *testing.T) {
	for _, tc := range []struct {
		action string
		want   bool
	}{
		{"better_release", true},
		{"newer_revision", true},
		{"mixed_group_manual", true},
		{"incomplete", true},
		{"theoretical_best", true},
		{"unverifiable", true},
		{"none_at_best", false},
		{"none_filtered", false},
		{"none_unobtainable", false},
		{"none_not_judged", false},
		{"", false},
	} {
		if got := Holds(tc.action); got != tc.want {
			t.Errorf("Holds(%q) = %v, want %v", tc.action, got, tc.want)
		}
	}
}
