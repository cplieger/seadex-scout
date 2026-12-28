// Package inputs keeps what the last passes fetched from SeaDex, the arrs,
// animap and AniList, so a pass, a re-evaluate and the UI judge from it
// without fetching again.
package inputs

import "github.com/cplieger/seadex-scout/internal/store"

// Tables is the one writer of the inputs.
type Tables struct{}

// deleteAbsent runs query, a delete of the rows whose id is not in its last
// argument, a JSON list, over ids.
func deleteAbsent(tx *store.Tx, topics []string, query string, ids []int, args ...any) (bool, error) {
	n, err := tx.ExecFor(topics, query, append(args, store.JSON(ids))...)
	return n > 0, err
}
