package mapping

import (
	"bytes"
	"encoding/json"
	"errors"

	"github.com/cplieger/go/jsonx"
	"github.com/cplieger/go/textsafe"
)

const (
	// maxOverrideRecordBytes bounds one override record.
	maxOverrideRecordBytes = 64 << 10
	// maxOverrideKeyBytes bounds a refused key as its OverrideError names it.
	maxOverrideKeyBytes = 64
)

// OverrideError is ParseOverride's refusal, naming the record key at fault
// ("" for the record as a whole).
type OverrideError struct {
	Field   string
	Code    string
	Message string
}

func (e *OverrideError) Error() string { return "mapping: override " + e.Field + ": " + e.Message }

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
// only Record's six keys, spelled as its JSON tags spell them, each once: any
// other key, or a repeated one, is refused as malformed naming that key. The
// record is canonical, with a positive anilist_id.
func ParseOverride(data []byte) (Record, error) {
	data = bytes.TrimSpace(data)
	switch {
	case len(data) > maxOverrideRecordBytes:
		return Record{}, &OverrideError{Code: OverrideMalformed, Message: "the record is over 64 KiB"}
	case len(data) == 0 || data[0] != '{':
		return Record{}, &OverrideError{Code: OverrideMalformed, Message: "not a JSON object"}
	}
	var rec Record
	var failed string
	seen := make(map[string]bool, 6)
	dec := jsonx.NewDecoder(bytes.NewReader(data), 0)
	err := dec.Object(func(key string) error {
		failed = textsafe.SanitizeSingleLineBounded(key, maxOverrideKeyBytes)
		if seen[key] {
			return &OverrideError{Field: failed, Code: OverrideMalformed, Message: "the record repeats this key"}
		}
		seen[key] = true
		if err := decodeOverrideKey(dec, key, &rec); err != nil {
			return err
		}
		failed = ""
		return nil
	})
	if err == nil {
		err = dec.End()
	}
	if err != nil {
		if oe, ok := errors.AsType[*OverrideError](err); ok {
			return Record{}, oe
		}
		return Record{}, &OverrideError{Field: failed, Code: OverrideMalformed, Message: "not a valid JSON record"}
	}
	rec.canonicalize()
	if rec.AniListID <= 0 {
		return Record{}, &OverrideError{Field: "anilist_id", Code: OverrideInvalid, Message: "a record needs a positive anilist_id"}
	}
	return rec, nil
}

func decodeOverrideKey(dec *jsonx.Decoder, key string, rec *Record) error {
	switch key {
	case "anilist_id":
		return dec.Decode(&rec.AniListID)
	case "tvdb_id":
		return dec.Decode(&rec.TvdbID)
	case "anidb_id":
		return dec.Decode(&rec.AniDBID)
	case "season_tvdb":
		return dec.Decode(&rec.SeasonTvdb)
	case "season_kind":
		// A value that is neither named spelling reads unknown through
		// canonicalize: a recognized key with an unusable value.
		return dec.Decode(&rec.SeasonKind)
	case "tmdb_movies":
		return dec.Decode(&rec.TmdbMovies)
	default:
		return &OverrideError{
			Field: textsafe.SanitizeSingleLineBounded(key, maxOverrideKeyBytes), Code: OverrideMalformed,
			Message: "the override editor does not read this key",
		}
	}
}

// RenderOverride is r in the overrides.json record shape, which
// ParseOverride reads back as r.
func RenderOverride(r *Record) []byte {
	b, _ := json.Marshal(r) //nolint:errchkjson // a Record holds only strings and ints
	return b
}
