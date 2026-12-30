package mapping

import (
	"bytes"
	"cmp"
	"encoding/json"
	"errors"

	"github.com/cplieger/go/core/errcode"
	"github.com/cplieger/go/core/jsonx"
)

// maxOverrideRecordBytes bounds one override record.
const maxOverrideRecordBytes = 64 << 10

// OverrideError is ParseOverride's refusal: the record key at fault, "" for
// the record as a whole, and what is wrong with it.
type OverrideError struct {
	Field string
	Code  errcode.Code
}

func (e *OverrideError) Error() string {
	return "mapping: override " + cmp.Or(e.Field, "record") + ": " + string(e.Code)
}

// ParseOverride decodes one override record, the JSON object an
// overrides.json array holds, refusing with *OverrideError. The record holds
// only Record's six keys, spelled as its JSON tags spell them, each once. It is
// canonical, with a positive anilist_id.
func ParseOverride(data []byte) (Record, error) {
	data = bytes.TrimSpace(data)
	switch {
	case len(data) > maxOverrideRecordBytes:
		return Record{}, &OverrideError{Code: errcode.FieldRange}
	case len(data) == 0 || data[0] != '{':
		return Record{}, &OverrideError{Code: errcode.FieldMalformed}
	}
	var rec Record
	lim := jsonx.Limits{MaxBytes: maxOverrideRecordBytes, MaxElements: maxOverrideRecordBytes, RefuseUnknownFields: true}
	if err := jsonx.Unmarshal(data, &rec, lim); err != nil {
		return Record{}, malformedOverride(data, err)
	}
	rec.canonicalize()
	if rec.AniListID <= 0 {
		return Record{}, &OverrideError{Field: "anilist_id", Code: errcode.FieldRequired}
	}
	return rec, nil
}

// malformedOverride is the refusal of data, a record that does not decode. A
// key the record does not have is not named, since it can hold anything a
// person pasted, but for those version 2's file had.
func malformedOverride(data []byte, err error) *OverrideError {
	oe := &OverrideError{Code: errcode.FieldMalformed}
	e, ok := errors.AsType[*jsonx.Error](err)
	if !ok {
		return oe
	}
	switch e.Kind {
	case jsonx.UnknownField:
		oe.Code = errcode.FieldUnknown
		for _, old := range []string{"imdb_ids", "type"} {
			if e.Offset >= 0 && bytes.HasPrefix(data[e.Offset:], []byte(`"`+old+`"`)) {
				oe.Field = old
			}
		}
	case jsonx.DuplicateName:
		oe.Field, oe.Code = e.Path(nil), errcode.FieldDuplicate
	case jsonx.WrongType:
		oe.Field = e.Path(nil)
	default:
	}
	return oe
}

// RenderOverride is r in the overrides.json record shape, which
// ParseOverride reads back as r.
func RenderOverride(r *Record) []byte {
	b, _ := json.Marshal(r) //nolint:errchkjson // a Record holds only strings and ints
	return b
}
