package finding

import (
	"crypto/sha256"
	"encoding/hex"
	"slices"

	"github.com/cplieger/go/keyenc"
)

// ReleaseKey digests the set of release identities SeaDex recommends for a
// copy (each from [ReleaseIdentity]): the first 16 bytes of SHA-256 over the
// keyenc join of the sorted, distinct identities, as 32 lower-case hex digits.
// The empty set digests SHA-256 of "". Order and duplicates do not change the
// key, and identities is not modified.
//
// Every stored dismissal holds this value, so changing the digest ends them all.
func ReleaseKey(identities []string) string {
	ids := slices.Clone(identities)
	slices.Sort(ids)
	ids = slices.Compact(ids)
	sum := sha256.Sum256([]byte(keyenc.Join(ids...)))
	return hex.EncodeToString(sum[:16])
}
