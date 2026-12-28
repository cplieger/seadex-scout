package accounts_test

import (
	"fmt"
	"path/filepath"
	"testing"

	"github.com/cplieger/access"
	"github.com/cplieger/access/account"
	"github.com/cplieger/seadex-scout/internal/accounts"
	store "github.com/cplieger/seadex-scout/internal/boltstore"
)

// BenchmarkPruneAuthFailuresKeep times the prune's scan over rule 15's bound
// of failure records, none of them named in keep, for keep lists of 1 and 100
// names. The scan deletes nothing, so ns/record moves only with the per-record
// keep lookup and stays flat across the two lists.
func BenchmarkPruneAuthFailuresKeep(b *testing.B) {
	const records = 2 * account.MaxUntrustedCounts
	o := openAt(b, filepath.Join(b.TempDir(), "accounts.db"), store.Options{})
	err := o.s.Update(b.Context(), func(tx account.Tx) error {
		for i := range records {
			f := account.FailureCount{Name: fmt.Sprintf("%064x", i), Method: access.MethodPassword, Count: 1}
			if err := tx.PutAuthFailure(b.Context(), f); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		b.Fatal(err)
	}
	for _, kept := range []int{1, 100} {
		keep := make([]string, kept)
		for i := range keep {
			keep[i] = fmt.Sprintf("%064x", records+i)
		}
		b.Run(fmt.Sprintf("keep_%d", kept), func(b *testing.B) {
			b.ReportAllocs()
			for b.Loop() {
				n, err := accounts.FailuresOutside(b.Context(), o.s, keep)
				if err != nil || n != records {
					b.Fatalf("FailuresOutside = (%d, %v), want (%d, nil)", n, err, records)
				}
			}
			b.ReportMetric(float64(b.Elapsed().Nanoseconds())/float64(b.N*records), "ns/record")
		})
	}
}
