package mapping

import (
	"bytes"
	"cmp"
	"encoding/json"
	"errors"

	"github.com/cplieger/go/core/jsonx"
)

// maxOverrideRecordBytes bounds one override record.
const maxOverrideRecordBytes = 64 << 10

// OverrideError is ParseOverride's refusal, naming the record key at fault
// ("" for the record as a whole).
type OverrideError struct {
	Field   string
	Code    string
	Message string
}

func (e *OverrideError) Error() string {
	return "mapping: override " + cmp.Or(e.Field, "record") + ": " + e.Message
}

// The OverrideError codes.
const (
	OverrideMalformed = "malformed"
	OverrideInvalid   = "invalid"
)

// overrideCodeMessages are the OverrideError codes' messages for a reader
// who sees the code but not the refusal that carried it.
var overrideCodeMessages = map[string]string{
	OverrideMalformed: "the record is not a valid JSON object of the override's keys",
	OverrideInvalid:   "the record holds a value the override editor refuses",
}

// OverrideCodeMessage is code's message, "" for a code ParseOverride never
// answers.
func OverrideCodeMessage(code string) string { return overrideCodeMessages[code] }

// ParseOverride decodes one override record, the JSON object an
// overrides.json array holds, refusing with *OverrideError. The record holds
// only Record's six keys, spelled as its JSON tags spell them, each once. It is
// canonical, with a positive anilist_id.
func ParseOverride(data []byte) (Record, error) {
	data = bytes.TrimSpace(data)
	switch {
	case len(data) > maxOverrideRecordBytes:
		return Record{}, &OverrideError{Code: OverrideMalformed, Message: "the record is over 64 KiB"}
	case len(data) == 0 || data[0] != '{':
		return Record{}, &OverrideError{Code: OverrideMalformed, Message: "not a JSON object"}
	}
	var rec Record
	lim := jsonx.Limits{MaxBytes: maxOverrideRecordBytes, MaxElements: maxOverrideRecordBytes, RefuseUnknownFields: true}
	if err := jsonx.Unmarshal(data, &rec, lim); err != nil {
		return Record{}, malformedOverride(err)
	}
	rec.canonicalize()
	if rec.AniListID <= 0 {
		return Record{}, &OverrideError{Field: "anilist_id", Code: OverrideInvalid, Message: "a record needs a positive anilist_id"}
	}
	return rec, nil
}

// malformedOverride is the refusal of a record that does not decode. A key the
// record does not have is not named, since it can hold anything a person
// pasted: the message lists the keys there are.
func malformedOverride(err error) *OverrideError {
	oe := &OverrideError{Code: OverrideMalformed, Message: "not a valid JSON record"}
	e, ok := errors.AsType[*jsonx.Error](err)
	if !ok {
		return oe
	}
	switch e.Kind {
	case jsonx.UnknownField:
		oe.Message = "a record has only the keys anilist_id, tvdb_id, season_kind, season_tvdb, tmdb_movies and anidb_id"
	case jsonx.DuplicateName:
		oe.Field, oe.Message = e.Path(nil), "the record repeats this key"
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
