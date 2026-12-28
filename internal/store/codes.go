package store

import "github.com/cplieger/go/sqlitestore"

// ReadCodes maps the store's read failures to the error codes a route that
// only reads answers.
var ReadCodes = []struct {
	Err  error
	Code string
}{
	{ErrStopping, "store_unavailable"},
	{sqlitestore.ErrClosed, "store_unavailable"},
	{sqlitestore.ErrDamaged, "store_corrupt"},
}

// Codes maps the store's failures to the error codes a route that writes
// answers, in match order, then ReadCodes. A broken rule of a table is a
// bug, so it maps to no code and answers internal_error.
var Codes = append([]struct {
	Err  error
	Code string
}{
	{sqlitestore.ErrUnknown, "outcome_unknown"},
	{sqlitestore.ErrFull, "store_unavailable"},
	{sqlitestore.ErrBusy, "store_unavailable"},
}, ReadCodes...)
