package degradation

import "testing"

func TestShrunk(t *testing.T) {
	tests := map[string]struct {
		count     int
		prevCount int
		want      bool
	}{
		"no prior population is not shrunk":               {count: 0, prevCount: 0, want: false},
		"empty candidate from populated source is shrunk": {count: 0, prevCount: 8, want: true},
		"below half of an even population is shrunk":      {count: 3, prevCount: 8, want: true},
		"exactly half of an even population is accepted":  {count: 4, prevCount: 8, want: false},
		"below half of an odd population is shrunk":       {count: 3, prevCount: 7, want: true},
		"ceiling half of an odd population is accepted":   {count: 4, prevCount: 7, want: false},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			if got := Shrunk(tt.count, tt.prevCount); got != tt.want {
				t.Errorf("Shrunk(%d, %d) = %v, want %v", tt.count, tt.prevCount, got, tt.want)
			}
		})
	}
}

// TestApproachingLimitIsTheOneWarningThresholdEveryByteCapShares pins the two
// properties a reader cannot infer: the comparison is INCLUSIVE, so a payload
// landing exactly on the fraction warns, and the limit is divided before it is
// multiplied, so the threshold truncates DOWN. The expected byte counts are
// hardcoded rather than recomputed - a threshold derived from the expression it
// checks cannot see the operation order change.
func TestApproachingLimitIsTheOneWarningThresholdEveryByteCapShares(t *testing.T) {
	t.Parallel()
	// 16 MiB truncates to 13421768 (16777216/10*8), NOT the 13421772 that
	// multiplying first would give; 32 MiB truncates to 26843544, not 26843545.
	const (
		feedLimit      = 16 << 20
		feedThreshold  = 13_421_768
		stateLimit     = 32 << 20
		stateThreshold = 26_843_544
	)
	tests := map[string]struct {
		size  int64
		limit int64
		want  bool
	}{
		"an empty payload is nowhere near its limit":       {size: 0, limit: feedLimit, want: false},
		"one byte below the fraction stays silent":         {size: feedThreshold - 1, limit: feedLimit, want: false},
		"exactly the fraction warns":                       {size: feedThreshold, limit: feedLimit, want: true},
		"one byte above the fraction warns":                {size: feedThreshold + 1, limit: feedLimit, want: true},
		"a payload standing on the limit itself warns":     {size: feedLimit, limit: feedLimit, want: true},
		"a payload past the limit warns":                   {size: feedLimit + 1, limit: feedLimit, want: true},
		"one byte below a larger cap's fraction is silent": {size: stateThreshold - 1, limit: stateLimit, want: false},
		"exactly a larger cap's fraction warns":            {size: stateThreshold, limit: stateLimit, want: true},
	}
	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			if got := ApproachingLimit(tc.size, tc.limit); got != tc.want {
				t.Errorf("ApproachingLimit(%d, %d) = %v, want %v", tc.size, tc.limit, got, tc.want)
			}
		})
	}
}
