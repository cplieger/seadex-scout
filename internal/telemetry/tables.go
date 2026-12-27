package telemetry

import (
	"encoding/binary"
	"fmt"
	"slices"
	"time"

	"github.com/cplieger/bolttable"
	"github.com/cplieger/seadex-scout/internal/store"
)

// OpFlush is the op of the sink's flush: one small observe write grouped
// through Batch.
var OpFlush = store.Op{Name: "telemetry.flush", Kind: store.KindObserve, Batch: true}

// Kept is how long a request record and an hour's call bucket are kept.
const Kept = 14 * 24 * time.Hour

// maxRows is the most rows telemetry.requests keeps, about 30 MB, however
// fast unauthenticated requests arrive within Kept.
const maxRows = 100_000

// window is how far back the bad-key count and the truncation flag look.
const window = 24 * time.Hour

// pruneBatch is the most rows one retention call deletes.
const pruneBatch = 1000

const (
	kindRequest = "request"
	kindDropped = "dropped"
)

// requestRow is a Record as the store keeps it.
type requestRow struct {
	Kind              string       `json:"kind"`
	Scope             string       `json:"scope,omitempty"`
	Function          string       `json:"function,omitempty"`
	Class             string       `json:"class,omitempty"`
	Outcome           string       `json:"outcome,omitempty"`
	Reason            string       `json:"reason,omitempty"`
	Query             string       `json:"q,omitempty"`
	Season            string       `json:"season,omitempty"`
	Episode           string       `json:"ep,omitempty"`
	Client            string       `json:"client,omitempty"`
	At                store.Millis `json:"at"`
	DurationUS        int64        `json:"duration_us,omitempty"`
	KeyID             uint64       `json:"key_id,omitempty"`
	Dropped           int64        `json:"dropped,omitempty"`
	Returned          int          `json:"returned,omitempty"`
	Curated           int          `json:"curated,omitempty"`
	Catalogue         int          `json:"catalogue,omitempty"`
	IdentityConflicts int          `json:"identity_conflicts,omitempty"`
	EnvKey            bool         `json:"env_key,omitempty"`
	Placeholder       bool         `json:"placeholder,omitempty"`
	Truncated         bool         `json:"truncated,omitempty"`
}

func (*requestRow) Canonicalize() {}

func rowOf(r *Request) requestRow {
	return requestRow{
		Kind: kindRequest, Scope: r.Scope, Function: string(r.Function), Class: string(r.Class),
		Outcome: string(r.Outcome), Reason: r.Reason, Query: r.Query, Season: r.Season, Episode: r.Episode,
		Client: r.Client, At: store.MillisOf(r.At), DurationUS: r.Duration.Microseconds(),
		KeyID: r.Key.ID, EnvKey: r.Key.Env, Returned: r.Returned, Curated: r.Curated,
		Catalogue: r.Catalogue, IdentityConflicts: r.IdentityConflicts,
		Placeholder: r.Placeholder, Truncated: r.Truncated,
	}
}

func (r *requestRow) record() Record {
	return Record{
		At: r.At.Time(), Scope: r.Scope, Function: Function(r.Function), Class: Class(r.Class),
		Outcome: Outcome(r.Outcome), Reason: r.Reason, Query: r.Query, Season: r.Season, Episode: r.Episode,
		Client: r.Client, Key: Key{ID: r.KeyID, Env: r.EnvKey}, Duration: time.Duration(r.DurationUS) * time.Microsecond,
		Returned: r.Returned, Curated: r.Curated, Catalogue: r.Catalogue, IdentityConflicts: r.IdentityConflicts,
		Placeholder: r.Placeholder, Truncated: r.Truncated, Dropped: r.Dropped,
	}
}

// Tables are the telemetry namespace's tables, defined by Declare.
type Tables struct {
	requests *bolttable.Table[uint64, requestRow]
	byTime   *bolttable.Index[uint64, requestRow]
	count    *bolttable.Counter[uint64, requestRow]
	buckets  *bolttable.Table[bucketKey, bucketRow]
}

// Declare defines telemetry.requests, its by_time index and its count, and
// telemetry.call_buckets on s.
func Declare(s *store.Schema) (*Tables, error) {
	t := &Tables{}
	var err error
	if t.requests, err = store.Define[uint64, requestRow](s, store.Requests, bolttable.Uint64Key{}, 1); err != nil {
		return nil, err
	}
	if t.buckets, err = store.Define[bucketKey, bucketRow](s, store.CallBuckets, bucketKeyCodec{}, 1); err != nil {
		return nil, err
	}
	if t.byTime, err = bolttable.DefineIndex(t.requests, "requests.by_time", bolttable.IndexOptions{Version: 1}, timeEntries); err != nil {
		return nil, err
	}
	if t.count, err = bolttable.DefineCounter(t.requests, "requests.count", 1, func(uint64, *requestRow) int64 { return 1 }); err != nil {
		return nil, err
	}
	return t, nil
}

func timeEntries(_ uint64, v *requestRow) []bolttable.Entry {
	return []bolttable.Entry{{Key: be64(uint64(v.At))}} //nolint:gosec // a stored time is after the epoch
}

func be64(v uint64) []byte { return binary.BigEndian.AppendUint64(nil, v) }

// Append writes one row per request in recs and, when dropped is non-zero,
// one dropped row counting it at at. It writes exactly what it is given, so
// a Batch that re-runs it writes the same rows.
func (t *Tables) Append(tx *store.Tx, recs []Request, dropped int64, at time.Time) error {
	for i := range recs {
		row := rowOf(&recs[i])
		if err := t.put(tx, &row); err != nil {
			return err
		}
	}
	if dropped == 0 {
		return nil
	}
	row := requestRow{Kind: kindDropped, At: store.MillisOf(at), Dropped: dropped}
	return t.put(tx, &row)
}

func (t *Tables) put(tx *store.Tx, row *requestRow) error {
	id, err := t.requests.NextID(tx.Tx)
	if err != nil {
		return err
	}
	return t.requests.Put(tx.Tx, id, row)
}

// errMissingRequest is a by_time entry naming no telemetry.requests row.
// Its text carries bolttable's ": table <name>," shape, which store.View
// reads to mark telemetry.requests corrupt (store corruptTable).
var errMissingRequest = fmt.Errorf("%w: table %s.%s, an index entry names no row", bolttable.ErrCorrupt, store.Requests.Namespace.Name, store.Requests.Name)

// Since calls fn for each row at or after from, oldest first, until fn
// returns false. An index entry whose row is gone fails the scan with
// bolttable.ErrCorrupt naming telemetry.requests.
func (t *Tables) Since(r *bolttable.ReadTx, from time.Time, fn func(*Record) (bool, error)) error {
	var rg bolttable.Range
	if m := store.MillisOf(from); m > 0 {
		rg.From = be64(uint64(m))
	}
	return t.byTime.Scan(r, rg, func(_ []byte, id uint64, _ []byte) (bool, error) {
		row, err := t.request(r, id)
		if err != nil {
			return false, err
		}
		rec := row.record()
		return fn(&rec)
	})
}

// LastUses reads when each feed key in ids last presented itself on a
// request, newest first through the time index until every key is found.
// A key with no stored request is absent from the answer. An index entry
// whose row is gone fails the read as Since does.
func (t *Tables) LastUses(r *bolttable.ReadTx, ids []uint64) (map[uint64]time.Time, error) {
	out := make(map[uint64]time.Time, len(ids))
	if len(ids) == 0 {
		return out, nil
	}
	err := t.byTime.Scan(r, bolttable.Range{Reverse: true}, func(_ []byte, id uint64, _ []byte) (bool, error) {
		row, err := t.request(r, id)
		if err != nil {
			return false, err
		}
		if row.Kind != kindRequest || row.KeyID == 0 {
			return true, nil
		}
		if _, seen := out[row.KeyID]; !seen && slices.Contains(ids, row.KeyID) {
			out[row.KeyID] = row.At.Time()
		}
		return len(out) < len(ids), nil
	})
	return out, err
}

// request reads the row a by_time entry names; a missing one is
// errMissingRequest.
func (t *Tables) request(r *bolttable.ReadTx, id uint64) (requestRow, error) {
	row, found, err := t.requests.Get(r, id)
	if err == nil && !found {
		err = errMissingRequest
	}
	return row, err
}

// Count returns how many rows the table holds.
func (t *Tables) Count(r *bolttable.ReadTx) (int64, error) { return t.count.Value(r) }

// Prune is telemetry.requests' retention function: it deletes the rows
// older than Kept before now, then the oldest rows while more than maxRows
// remain, up to pruneBatch rows in all.
func (t *Tables) Prune(tx *store.Tx, now time.Time) (more bool, err error) {
	budget := pruneBatch
	if cutoff := store.MillisOf(now.Add(-Kept)); cutoff > 0 {
		var aged int
		aged, more, err = t.deleteOldest(tx, be64(uint64(cutoff)), budget)
		if err != nil || more {
			return more, err
		}
		budget -= aged
	}
	rows, err := t.count.Value(tx.Read())
	if err != nil {
		return false, err
	}
	over := rows - maxRows
	if over <= 0 {
		return false, nil
	}
	capped, _, err := t.deleteOldest(tx, nil, int(min(over, int64(budget))))
	return err == nil && over > int64(capped), err
}

// deleteOldest deletes up to limit rows from before to, oldest first, or
// from every row when to is nil; more reports rows left past them.
func (t *Tables) deleteOldest(tx *store.Tx, to []byte, limit int) (n int, more bool, err error) {
	ids := make([]uint64, 0, limit)
	err = t.byTime.Scan(tx.Read(), bolttable.Range{To: to}, func(_ []byte, id uint64, _ []byte) (bool, error) {
		if len(ids) == limit {
			more = true
			return false, nil
		}
		ids = append(ids, id)
		return true, nil
	})
	if err != nil {
		return 0, false, err
	}
	for _, id := range ids {
		if _, err := t.requests.Delete(tx.Tx, id); err != nil {
			return 0, false, err
		}
	}
	return len(ids), more, nil
}

// Pair is one (feed key, class) pair of qualifying reads.
type Pair struct {
	Class Class
	Key   Key
}

// Summary is what the indexer listener's rule reads from the records:
// each pair's qualifying reads oldest first, the bad keys presented in the
// last 24 hours, and whether a feed was cut by the render budget in them.
type Summary struct {
	Reads        map[Pair][]time.Time
	BadKey24h    int
	Truncated24h bool
}

// Summarize reads every stored record into a Summary at now.
func (t *Tables) Summarize(r *bolttable.ReadTx, now time.Time) (Summary, error) {
	s := Summary{Reads: map[Pair][]time.Time{}}
	recent := now.Add(-window)
	err := t.Since(r, time.Time{}, func(rec *Record) (bool, error) {
		if rec.Dropped > 0 {
			return true, nil
		}
		if rec.qualifies() {
			p := Pair{Key: rec.Key, Class: rec.Class}
			s.Reads[p] = append(s.Reads[p], rec.At)
		}
		if rec.At.After(recent) {
			if rec.Outcome == OutcomeRejected && rec.Reason == ReasonBadKey {
				s.BadKey24h++
			}
			s.Truncated24h = s.Truncated24h || rec.Truncated
		}
		return true, nil
	})
	return s, err
}
