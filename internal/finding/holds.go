package finding

import "github.com/cplieger/seadex-scout/internal/compare"

// Holds reports whether a copy's judged action holds a finding a dismissal can
// hide: true for compare's six finding statuses, false for every none_* action.
func Holds(action string) bool {
	switch compare.Status(action) {
	case compare.StatusBetter, compare.StatusNewerRevision, compare.StatusMixedGroup,
		compare.StatusIncomplete, compare.StatusTheoretical, compare.StatusUnverifiable:
		return true
	}
	return false
}
