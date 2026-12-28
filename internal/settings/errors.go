package settings

import (
	"errors"
	"reflect"
	"time"

	"github.com/cplieger/go/httpwire"
)

// ErrInvalid matches a save refused by validation; the error is an
// *InvalidError carrying the field errors.
var ErrInvalid = errors.New("settings: invalid part")

// ErrStaleVersion matches a save made against a version another save has
// replaced; the error is a *StaleError.
var ErrStaleVersion = errors.New("settings: the part was saved since it was loaded")

// FieldError is one refused field: its path inside the part ("sonarr.url"),
// a stable code and a message for the owner.
type FieldError struct {
	Path    string
	Code    string
	Message string
}

// The field error codes.
const (
	CodeRequired   = "required"
	CodeInvalidURL = "invalid_url"
	CodeOutOfRange = "out_of_range"
	CodeTooMany    = "too_many"
	CodeTooLong    = "too_long"
	CodeUnknown    = "unknown_value"
	CodeDuplicate  = "duplicate"
	CodeMalformed  = "malformed"
	CodeInvalid    = "invalid"
)

// InvalidError is a part's validation refusal.
type InvalidError struct {
	Part   PartName
	Fields []FieldError
}

func (e *InvalidError) Error() string { return "settings: invalid " + string(e.Part) + " part" }

// Is reports ErrInvalid.
func (*InvalidError) Is(target error) bool { return target == ErrInvalid }

// StaleError is a version check's refusal, with when the newer save was
// made.
type StaleError struct {
	SavedAt time.Time
	Part    PartName
}

func (e *StaleError) Error() string {
	return "settings: the " + string(e.Part) + " part was saved since it was loaded"
}

// Is reports ErrStaleVersion.
func (*StaleError) Is(target error) bool { return target == ErrStaleVersion }

// fieldErrors collects a part's field errors in the order found.
type fieldErrors struct {
	list []FieldError
}

func (e *fieldErrors) add(path, code, msg string) {
	e.list = append(e.list, FieldError{Path: path, Code: code, Message: msg})
}

// Owner maps the settings sentinels to the error codes a route answers.
var Owner = &httpwire.Owner{
	Name: "settings",
	Sentinels: map[string]error{
		"ErrInvalid": ErrInvalid, "ErrStaleVersion": ErrStaleVersion,
	},
	Types: map[string]reflect.Type{
		"InvalidError": reflect.TypeFor[*InvalidError](),
		"StaleError":   reflect.TypeFor[*StaleError](),
	},
	Through: map[string]string{
		"InvalidError": "it matches ErrInvalid, whose code it answers",
		"StaleError":   "it matches ErrStaleVersion, whose code it answers",
	},
	Codes: []httpwire.OwnerCode{
		{Err: ErrInvalid, Code: "settings_invalid"},
		{Err: ErrStaleVersion, Code: "stale_version"},
	},
}
