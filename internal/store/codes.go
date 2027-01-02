package store

import "github.com/cplieger/go/sqlitestore"

// codeUnavailable answers a store that takes nothing now.
const codeUnavailable = "store_unavailable"

// Failure is one of the store's sentinels: its name in a log line and the
// error code a route answers it with.
type Failure struct {
	Err  error
	Name string
	Code string
}

// readCodes are the failures of a route that only reads.
var readCodes = []Failure{
	{ErrStopping, "ErrStopping", codeUnavailable},
	{sqlitestore.ErrClosed, "ErrClosed", codeUnavailable},
	{sqlitestore.ErrDamaged, "ErrDamaged", "store_damaged"},
}

// Codes are the failures of a route that writes, in match order, then
// readCodes. A broken rule of a table is a bug, so it has no code and answers
// internal_error.
var Codes = append([]Failure{
	{sqlitestore.ErrUnknown, "ErrUnknown", "outcome_unknown"},
	{sqlitestore.ErrFull, "ErrFull", "store_full"},
	{sqlitestore.ErrDisk, "ErrDisk", "store_saves_failing"},
	{sqlitestore.ErrBusy, "ErrBusy", codeUnavailable},
}, readCodes...)
