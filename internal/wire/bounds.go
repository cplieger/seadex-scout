package wire

import "github.com/cplieger/go/jsonx"

// RowID is a stored row's id: a grab record, a grab batch or a problem
// episode. Row ids start at 1.
type RowID int64

// Range bounds a RowID for the generated decoder and the server's binder.
func (RowID) Range() (lo, hi int64) { return 1, jsonx.MaxSafeInteger }

// FeedKeyRef names the feed key an indexer read uses: a stored key's id, or
// 0 for SEADEX_SCOUT_FEED_KEY's.
type FeedKeyRef int64

// Range bounds a FeedKeyRef for the generated decoder and the server's binder.
func (FeedKeyRef) Range() (lo, hi int64) { return 0, jsonx.MaxSafeInteger }

// RowVersion is a row's optimistic-concurrency version, the value an
// If-Match names.
type RowVersion int64

// Range bounds a RowVersion for the generated decoder and the server's binder.
func (RowVersion) Range() (lo, hi int64) { return 0, jsonx.MaxSafeInteger }

// ByteSize is a size in bytes.
type ByteSize int64

// Range bounds a ByteSize for the generated decoder and the server's binder.
func (ByteSize) Range() (lo, hi int64) { return 0, jsonx.MaxSafeInteger }

// Count is a number of things: calls, tries, failures, rows, copies.
type Count int64

// Range bounds a Count for the generated decoder and the server's binder.
func (Count) Range() (lo, hi int64) { return 0, jsonx.MaxSafeInteger }

// Millis is a span of time in milliseconds.
type Millis int64

// Range bounds a Millis for the generated decoder and the server's binder.
func (Millis) Range() (lo, hi int64) { return 0, jsonx.MaxSafeInteger }

// SafeInt is a signed integer with no narrower wire domain: a year, a season
// or episode number, a minute count, an arr's or an index's own id.
type SafeInt int64

// Range bounds a SafeInt for the generated decoder and the server's binder.
func (SafeInt) Range() (lo, hi int64) { return -jsonx.MaxSafeInteger, jsonx.MaxSafeInteger }

// FromStore is a store counter or id as its wire type. Each counts up by one
// per write from 0, so it stays below jsonx.MaxSafeInteger, every such
// type's Range ceiling, in any store that can exist.
func FromStore[T ~int64](v uint64) T {
	return T(v)
}

// ToStore is a bound wire counter or id as the store's: the binder refused
// any value below its Range's floor, 0 or 1, so it is never negative.
func ToStore[T ~int64](v T) uint64 {
	return uint64(v)
}
