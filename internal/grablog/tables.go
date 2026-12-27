package grablog

import (
	"encoding/binary"
	"errors"
	"fmt"
	"reflect"
	"sync"
	"time"

	"github.com/cplieger/bolttable"
	"github.com/cplieger/go/httpwire"
	"github.com/cplieger/seadex-scout/internal/arrwalk"
	"github.com/cplieger/seadex-scout/internal/store"
	"github.com/cplieger/seadex-scout/internal/view"
)

// Tables are the grab log's tables, defined by Declare.
type Tables struct {
	log      *bolttable.Table[uint64, recordRow]
	progress *bolttable.Table[uint64, progressRow]
	open     *bolttable.Table[uint64, openRow]

	byTime *bolttable.Index[uint64, recordRow]
	byCopy *bolttable.Index[uint64, recordRow]
	byItem *bolttable.Index[uint64, recordRow]
	bySeq  *bolttable.Index[uint64, recordRow]

	byCopyOpen     *bolttable.Index[uint64, openRow]
	byItemOpen     *bolttable.Index[uint64, openRow]
	byGUIDLive     *bolttable.Index[uint64, openRow]
	byDownloadLive *bolttable.Index[uint64, openRow]

	// now is the daemon's clock, which stamps each record's times.
	now func() time.Time
	// redact is the arr text rule every record's arr text goes through.
	redact arrwalk.Redact

	// wake holds the one pending signal Answered receives.
	wake chan struct{}

	// warned holds the trackedDownloadState values already logged as
	// unknown, so each logs one WARN per process.
	warned sync.Map

	// corrupt holds the ids of records already logged as not decoding, so
	// each logs one ERROR per process.
	corrupt sync.Map
}

// Declare defines grabs.log, arr.grab_progress and arr.grab_open with their
// indexes on s; now is the clock that stamps each record's times, and
// redact the arr text rule every record's arr text goes through.
func Declare(s *store.Schema, now func() time.Time, redact arrwalk.Redact) (*Tables, error) {
	if redact == nil {
		return nil, errors.New("grablog: nil arr text rule")
	}
	t := &Tables{now: now, redact: redact, wake: make(chan struct{}, 1)}
	var err error
	if t.log, err = store.Define[uint64, recordRow](s, store.GrabsLog, bolttable.Uint64Key{}, 1); err != nil {
		return nil, err
	}
	if t.progress, err = store.Define[uint64, progressRow](s, store.GrabProgress, bolttable.Uint64Key{}, 1); err != nil {
		return nil, err
	}
	if t.open, err = store.Define[uint64, openRow](s, store.GrabOpen, bolttable.Uint64Key{}, 1); err != nil {
		return nil, err
	}
	logIndexes := []struct {
		dst     **bolttable.Index[uint64, recordRow]
		entries func(uint64, *recordRow) []bolttable.Entry
		name    string
		unique  bool
	}{
		{&t.byTime, timeEntries, "log.by_time", false},
		{&t.byCopy, copyEntries, "log.by_copy", false},
		{&t.byItem, itemEntries, "log.by_item", false},
		{&t.bySeq, seqEntries, "log.by_seq", true},
	}
	for _, ix := range logIndexes {
		if *ix.dst, err = bolttable.DefineIndex(t.log, ix.name, bolttable.IndexOptions{Unique: ix.unique, Version: 1}, ix.entries); err != nil {
			return nil, err
		}
	}
	openIndexes := []struct {
		dst     **bolttable.Index[uint64, openRow]
		entries func(uint64, *openRow) []bolttable.Entry
		name    string
	}{
		{&t.byCopyOpen, copyOpenEntries, "grab_open.by_copy_open"},
		{&t.byItemOpen, itemOpenEntries, "grab_open.by_item_open"},
		{&t.byGUIDLive, guidLiveEntries, "grab_open.by_guid_live"},
		{&t.byDownloadLive, downloadLiveEntries, "grab_open.by_download_live"},
	}
	for _, ix := range openIndexes {
		if *ix.dst, err = bolttable.DefineIndex(t.open, ix.name, bolttable.IndexOptions{Version: 1}, ix.entries); err != nil {
			return nil, err
		}
	}
	return t, nil
}

// Index keys: integers big-endian, strings length-prefixed, so a prefix scan
// of a leading part is exact.

func appendStr(b []byte, s string) []byte {
	b = binary.BigEndian.AppendUint16(b, uint16(len(s))) //nolint:gosec // arr names, guids, download ids and feed keys are far below 64 KiB
	return append(b, s...)
}

func be64(v uint64) []byte { return binary.BigEndian.AppendUint64(nil, v) }

func copyPrefix(k view.Key) []byte {
	return appendStr(be64(uint64(k.AniListID)), k.Arr) //nolint:gosec // an AniList id is positive
}

func itemPrefix(item, arr string) []byte { return appendStr(appendStr(nil, item), arr) }

func arrPrefix(arr string) []byte { return appendStr(nil, arr) }

func guidKey(arr, guid string) []byte { return appendStr(arrPrefix(arr), guid) }

func downloadKey(arr, id string) []byte { return appendStr(arrPrefix(arr), id) }

func appendTime(b []byte, m store.Millis) []byte {
	return binary.BigEndian.AppendUint64(b, uint64(m)) //nolint:gosec // a stored time is after the epoch
}

func timeEntries(_ uint64, v *recordRow) []bolttable.Entry {
	return []bolttable.Entry{{Key: appendTime(nil, v.CreatedAt)}}
}

func copyEntries(_ uint64, v *recordRow) []bolttable.Entry {
	if v.AniListID == 0 {
		return nil
	}
	return []bolttable.Entry{{Key: appendTime(copyPrefix(view.Key{Arr: v.Arr, AniListID: v.AniListID}), v.CreatedAt)}}
}

func itemEntries(_ uint64, v *recordRow) []bolttable.Entry {
	if v.FeedItem == "" {
		return nil
	}
	return []bolttable.Entry{{Key: appendTime(itemPrefix(v.FeedItem, v.Arr), v.CreatedAt)}}
}

func seqEntries(id uint64, v *recordRow) []bolttable.Entry {
	return []bolttable.Entry{{Key: store.SeqKey(store.SeqPos{Seq: v.Seq, ID: id})}}
}

func copyOpenEntries(_ uint64, v *openRow) []bolttable.Entry {
	if v.AniListID == 0 || !InProgress(State(v.State)) {
		return nil
	}
	return []bolttable.Entry{{Key: appendTime(copyPrefix(view.Key{Arr: v.Arr, AniListID: v.AniListID}), v.CreatedAt)}}
}

func itemOpenEntries(_ uint64, v *openRow) []bolttable.Entry {
	if v.FeedItem == "" || !InProgress(State(v.State)) {
		return nil
	}
	return []bolttable.Entry{{Key: appendTime(itemPrefix(v.FeedItem, v.Arr), v.CreatedAt)}}
}

func guidLiveEntries(_ uint64, v *openRow) []bolttable.Entry {
	if v.DownloadID != "" || v.GUID == "" {
		return nil
	}
	return []bolttable.Entry{{Key: guidKey(v.Arr, v.GUID)}}
}

func downloadLiveEntries(_ uint64, v *openRow) []bolttable.Entry {
	if v.DownloadID == "" {
		return nil
	}
	return []bolttable.Entry{{Key: downloadKey(v.Arr, v.DownloadID)}}
}

// syncOpen is the one encoder of an arr.grab_open row: it writes the row of
// a record with no end, its state from the record alone, and deletes the row
// of a record that ended or is gone (rec nil).
func (t *Tables) syncOpen(tx *store.Tx, id uint64, rec *recordRow) error {
	if rec == nil || rec.End != "" {
		_, err := t.open.Delete(tx.Tx, id)
		return err
	}
	row := openOf(rec)
	return t.open.Put(tx.Tx, id, &row)
}

// Record reads record id; found is false when the log does not hold it.
func (t *Tables) Record(r *bolttable.ReadTx, id uint64) (Record, bool, error) {
	row, found, err := t.log.Get(r, id)
	if err != nil || !found {
		return Record{}, false, err
	}
	return row.record(id), true, nil
}

// Progress reads record id's download percentage; found is false while the
// queue lists no percentage for it.
func (t *Tables) Progress(r *bolttable.ReadTx, id uint64) (percent int, found bool, err error) {
	row, found, err := t.progress.Get(r, id)
	return row.Percent, found, err
}

// ByTime calls fn for each record created at or before through, oldest
// first, until fn returns false, skipping a record that does not decode.
func (t *Tables) ByTime(r *bolttable.ReadTx, through time.Time, fn func(*Record) (bool, error)) error {
	return t.scanRecords(r, t.byTime, bolttable.Range{To: appendTime(nil, store.MillisOf(through)+1)}, fn)
}

// Answered receives after a commit that applied a G2, G3 or G4; the
// signals of several commits coalesce while one is pending. The arr watch
// is its one reader.
func (t *Tables) Answered() <-chan struct{} { return t.wake }

func (t *Tables) signalAnswered() {
	select {
	case t.wake <- struct{}{}:
	default:
	}
}

// ByCopy calls fn for each record of copy k, newest first, until fn returns
// false, skipping a record that does not decode.
func (t *Tables) ByCopy(r *bolttable.ReadTx, k view.Key, fn func(*Record) (bool, error)) error {
	return t.scanRecords(r, t.byCopy, bolttable.Range{Prefix: copyPrefix(k), Reverse: true}, fn)
}

// ByItem calls fn for each record of feed item item in arr, newest first,
// until fn returns false, skipping a record that does not decode.
func (t *Tables) ByItem(r *bolttable.ReadTx, item, arr string, fn func(*Record) (bool, error)) error {
	return t.scanRecords(r, t.byItem, bolttable.Range{Prefix: itemPrefix(item, arr), Reverse: true}, fn)
}

// BySeq calls fn for each record in rg, a store.SeqRange, in its order,
// until fn returns false, skipping a record that does not decode.
func (t *Tables) BySeq(r *bolttable.ReadTx, rg *bolttable.Range, fn func(*Record) (bool, error)) error {
	return t.scanRecords(r, t.bySeq, *rg, fn)
}

func (t *Tables) scanRecords(r *bolttable.ReadTx, ix *bolttable.Index[uint64, recordRow], rg bolttable.Range, fn func(*Record) (bool, error)) error { //nolint:gocritic // hugeParam: callers build a Range inline
	return ix.Scan(r, rg, func(_ []byte, id uint64, _ []byte) (bool, error) {
		row, _, err := t.read(r, id)
		if err != nil {
			return false, err
		}
		if row == nil {
			return true, nil
		}
		rec := row.record(id)
		return fn(&rec)
	})
}

// Current returns the record that speaks for copy k: its newest record in
// progress, else its newest record; found is false when it has none.
func (t *Tables) Current(r *bolttable.ReadTx, k view.Key) (Record, bool, error) {
	return t.current(r, t.byCopyOpen, t.byCopy, copyPrefix(k))
}

// CurrentForItem returns the record that speaks for feed item item in arr,
// by Current's rule over that item's records.
func (t *Tables) CurrentForItem(r *bolttable.ReadTx, item, arr string) (Record, bool, error) {
	return t.current(r, t.byItemOpen, t.byItem, itemPrefix(item, arr))
}

func (t *Tables) current(r *bolttable.ReadTx, open *bolttable.Index[uint64, openRow], all *bolttable.Index[uint64, recordRow], prefix []byte) (Record, bool, error) {
	id, found, err := newestEntry(r, open, prefix)
	if err == nil && !found {
		id, found, err = newestEntry(r, all, prefix)
	}
	if err != nil || !found {
		return Record{}, false, err
	}
	return t.Record(r, id)
}

// newestEntry returns the row id of the last entry under prefix: the newest
// record, because each key ends with the record's created_at and a
// non-unique entry with its id.
func newestEntry[V any](r *bolttable.ReadTx, ix *bolttable.Index[uint64, V], prefix []byte) (id uint64, found bool, err error) {
	err = ix.Scan(r, bolttable.Range{Prefix: prefix, Reverse: true}, func(_ []byte, k uint64, _ []byte) (bool, error) {
		id, found = k, true
		return false, nil
	})
	return id, found, err
}

// ErrInProgress matches Guard's refusal.
var ErrInProgress = errors.New("grablog: a grab of this copy is in progress")

// InProgressError is Guard's refusal: the copy's current record, in
// progress, with its state and its created_at.
type InProgressError struct {
	CreatedAt time.Time
	State     State
	ID        uint64
}

func (e *InProgressError) Error() string {
	return fmt.Sprintf("%v: record %d is %s since %s", ErrInProgress, e.ID, e.State, e.CreatedAt.Format(time.RFC3339))
}

// Is makes errors.Is(err, ErrInProgress) match.
func (*InProgressError) Is(target error) bool { return target == ErrInProgress }

// Owner maps Guard's refusal to the error code a route answers.
var Owner = &httpwire.Owner{
	Name:      "grablog",
	Sentinels: map[string]error{"ErrInProgress": ErrInProgress},
	Types:     map[string]reflect.Type{"InProgressError": reflect.TypeFor[*InProgressError]()},
	Through:   map[string]string{"InProgressError": "it matches ErrInProgress, whose code it answers"},
	Codes:     []httpwire.OwnerCode{{Err: ErrInProgress, Code: "grab_in_progress"}},
}

// Guard refuses a grab of copy k while its current record is in progress,
// with an *InProgressError; it reads inside the caller's transaction.
func (t *Tables) Guard(r *bolttable.ReadTx, k view.Key) error {
	rec, found, err := t.Current(r, k)
	if err != nil || !found {
		return err
	}
	if s := StateOf(&rec); InProgress(s) {
		return &InProgressError{ID: rec.ID, State: s, CreatedAt: rec.CreatedAt}
	}
	return nil
}
