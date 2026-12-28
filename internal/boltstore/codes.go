package boltstore

import (
	"slices"

	"github.com/cplieger/bolttable"
)

// ReadCodes maps the store's read failures to the error codes a route that
// only reads answers: it runs no commit, so its outcome is never unknown.
var ReadCodes = []struct {
	Err  error
	Code string
}{
	{bolttable.ErrCorrupt, "store_corrupt"},
}

// Codes maps the store's failures to the error codes a route that writes
// answers, in match order, then ReadCodes. A write fault is ErrCommit only;
// a unique-index conflict is a bug, so it maps to no code and answers
// internal_error.
var Codes = slices.Concat([]struct {
	Err  error
	Code string
}{
	{bolttable.ErrCommit, "outcome_unknown"},
	{ErrStopping, "store_unavailable"},
}, ReadCodes)
