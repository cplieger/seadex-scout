package settings

import (
	"errors"
	"reflect"
	"strings"
	"time"

	"github.com/cplieger/go/core/errcode"
	"github.com/cplieger/go/httpwire"
)

// ErrInvalid matches a save refused by validation; the error is an
// *InvalidError carrying the field errors.
var ErrInvalid = errors.New("settings: invalid part")

// ErrStaleVersion matches a save made against a version another save has
// replaced; the error is a *StaleError.
var ErrStaleVersion = errors.New("settings: the part was saved since it was loaded")

// InvalidError is a part's validation refusal, each field by its path inside
// the part ("sonarr.url").
type InvalidError struct {
	Part   PartName
	Fields errcode.FieldErrors
	// Advice says of each refused address, by its path, what to change, and never
	// holds the address; "" where none is refused.
	Advice string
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
	list   errcode.FieldErrors
	advice []string
}

func (e *fieldErrors) add(path string, code errcode.Code) {
	e.list = append(e.list, errcode.Field{Path: path, Code: code})
}

// addAddress refuses the address at path, saying what to change.
func (e *fieldErrors) addAddress(path, advice string) {
	e.add(path, errcode.FieldMalformed)
	e.advice = append(e.advice, path+": "+advice)
}

// refusal is the refusal of part for the errors found, nil for none.
func (e *fieldErrors) refusal(part PartName) error {
	if len(e.list) == 0 {
		return nil
	}
	return &InvalidError{Part: part, Fields: e.list, Advice: strings.Join(e.advice, "; ")}
}

// addRange refuses a count outside least to most.
func (e *fieldErrors) addRange(path string, of errcode.RangeUnit, least, most int64) {
	e.list = append(e.list, errcode.Field{Path: path, Code: errcode.FieldRange, Range: &errcode.Range{Min: &least, Max: &most, Of: of}})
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
		{Err: ErrInvalid, Code: "invalid_body"},
		{Err: ErrStaleVersion, Code: "stale_version"},
	},
}
