// SPDX-License-Identifier: GPL-3.0-or-later
// SPDX-FileCopyrightText: 2026 cplieger

package episode

import (
	"strings"
	"testing"
)

// maxLenName is unit repeated after head, cut so that tail ends the name at
// exactly MaxNameLen bytes.
func maxLenName(head, unit, tail string) string {
	n := MaxNameLen - len(head) - len(tail)
	return head + strings.Repeat(unit, n/len(unit)+1)[:n] + tail
}

// maxLenNames are names of exactly MaxNameLen bytes: two that both sets read,
// as S01E05 and as absolute 5, and near misses, which v4 reads as nothing and
// v5 as a season title (ParseSeasonTitle keeps a bracket-free title).
var maxLenNames = []struct {
	reads func(Info) bool // nil: a near miss
	name  string
}{
	{func(i Info) bool {
		return len(i.Seasons) == 1 && i.Seasons[0] == Range{1, 1, true} && i.Episodes == Range{5, 5, true}
	}, maxLenName("", "Show.Name.", ".S01E05.720p")},
	{nil, maxLenName("", "Show.Name.", ".S01E")},
	{func(i Info) bool { return i.Absolute == Range{5, 5, true} }, maxLenName("[Grp] ", "Show Name ", " - 05 [1080p]")},
	{nil, maxLenName("[Grp] ", "Show Name ", " - 0")},
	{nil, strings.Repeat("a", MaxNameLen)},
}

// checkMaxLen holds got, set's reading of maxLenNames[i], to that row.
func checkMaxLen(t *testing.T, i int, set Set, got SetReading) {
	t.Helper()
	tc := maxLenNames[i]
	rd, ok := chosen(got)
	switch {
	case tc.reads != nil:
		if got.Outcome != OutcomeRead || !ok || rd.Rule < 0 || !tc.reads(rd.Info) {
			t.Errorf("%v row %d: outcome %v %v, reading %+v", set, i, got.Outcome, got.Refusal, rd.Info)
		}
	case set == SetSonarrV4:
		if got.Outcome != OutcomeNoReading {
			t.Errorf("%v row %d: outcome %v %v, want no reading", set, i, got.Outcome, got.Refusal)
		}
	case got.Outcome != OutcomeRead || !ok || rd.Rule != -1 || !rd.Info.SeasonTitle:
		t.Errorf("%v row %d: outcome %v %v, rule %d, want a season title", set, i, got.Outcome, got.Refusal, rd.Rule)
	}
}

// TestMaxLenNames reads maxLenNames on both sets with no match timeout and no
// set budget, so a slow or race runner cannot turn a reading into a budget
// refusal; timing_test.go holds the same names to the production limits.
func TestMaxLenNames(t *testing.T) {
	for i, tc := range maxLenNames {
		if len(tc.name) != MaxNameLen {
			t.Fatalf("row %d is %d bytes", i, len(tc.name))
		}
		for _, set := range []Set{SetSonarrV4, SetSonarrV5} {
			checkMaxLen(t, i, set, readSet(t.Context(), set, unbounded[set], tc.name, 0))
			if key, err := titleKeyOf(t.Context(), unbounded[set], tc.name, 0); err != nil || key == "" {
				t.Errorf("%v row %d: TitleKey %q, %v", set, i, key, err)
			}
		}
	}
}
