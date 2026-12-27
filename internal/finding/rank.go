package finding

import (
	"cmp"
	"strings"

	"github.com/cplieger/seadex-scout/internal/compare"
)

// CompareActionable orders findings for "Most actionable": newer revisions
// first, then every other status, each by size change descending with an
// unknown change last, then by [Identity]. It returns 0 only for two findings
// with one identity, so a sort by it is total.
func CompareActionable(a, b *compare.Finding) int {
	if c := cmp.Compare(statusOrder(a.Status), statusOrder(b.Status)); c != 0 {
		return c
	}
	if c := compareChange(a, b); c != 0 {
		return c
	}
	return strings.Compare(Identity(a), Identity(b))
}

func statusOrder(s compare.Status) int {
	if s == compare.StatusNewerRevision {
		return 0
	}
	return 1
}

// compareChange orders by size change descending, an unknown change last.
func compareChange(a, b *compare.Finding) int {
	da, ka := SizeChange(a)
	db, kb := SizeChange(b)
	switch {
	case ka && kb:
		return cmp.Compare(db, da)
	case ka:
		return -1
	case kb:
		return 1
	default:
		return 0
	}
}

// SizeChange is f's recommended size minus its current size, known only when
// both sizes are.
func SizeChange(f *compare.Finding) (delta int64, known bool) {
	if f.ReleaseBytes > 0 && f.CurrentBytes > 0 {
		return f.ReleaseBytes - f.CurrentBytes, true
	}
	return 0, false
}
