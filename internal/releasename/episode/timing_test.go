// SPDX-License-Identifier: GPL-3.0-or-later
// SPDX-FileCopyrightText: 2026 cplieger

// The budgets are the production build's, which a race build is too slow
// for; CI runs this file through the module's .go-test-tags.

//go:build episode_timing && !race

package episode

import "testing"

// TestReadLongNames reads maxLenNames on both sets with the production match
// timeout and set budget: none may run out of time.
func TestReadLongNames(t *testing.T) {
	for i, tc := range maxLenNames {
		for _, set := range []Set{SetSonarrV4, SetSonarrV5} {
			checkMaxLen(t, i, set, Read(t.Context(), set, tc.name))
			if key, err := TitleKey(t.Context(), set, tc.name); err != nil || key == "" {
				t.Errorf("%v row %d: TitleKey %q, %v", set, i, key, err)
			}
		}
	}
}

// TestMarkedMatchesInBudget is TestMarkedMatches with the production match
// timeout, run serially so no other shard competes for the CPU: a rule the
// slot groups slow past the timeout fails.
func TestMarkedMatchesInBudget(t *testing.T) {
	markedMatches(t, matchTimeout, 1)
}
