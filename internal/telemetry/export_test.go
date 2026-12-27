package telemetry

import (
	"github.com/cplieger/bolttable"
)

// CallBuckets reads every stored call bucket in key order.
func (t *Tables) CallBuckets(r *bolttable.ReadTx) ([]CallBucket, error) {
	var out []CallBucket
	err := t.buckets.Scan(r, bolttable.Range{}, func(k bucketKey, v *bucketRow) (bool, error) {
		out = append(out, v.bucket(k))
		return true, nil
	})
	return out, err
}
