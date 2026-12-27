// Temporary: removed in the first release one to two months after stable
// v3.0.0 (seadex-scout decisions `v2-seed-removal`).

package seedv2

import (
	"bytes"
	"encoding/json"
	"errors"
	"strings"

	"github.com/cplieger/go/jsonx"
	"github.com/cplieger/seadex-scout/internal/mapping"
	"github.com/cplieger/seadex-scout/internal/overrides"
)

// The codes of the seed's own two refusals of a v2 override record, which
// the editor's strict decode never answers.
const (
	CodeRetiredKey     = "retired_key"
	CodeSeasonRequired = "season_required"
)

var v2OverrideMessages = map[string]string{
	CodeRetiredKey:     "imdb_ids is no longer read; name the film's tmdb_movies instead",
	CodeSeasonRequired: "type no longer sets a record's season; add season_kind to a record with a tvdb_id",
}

var errNotRecordArray = errors.New("overrides.json is not a JSON array of records")

// v2Refusal is one v2 override record the seed refused: its index in the
// file, the key at fault ("" for the record as a whole) and the code.
type v2Refusal struct {
	field string
	code  string
	index int
}

// splitV2Overrides reads overrides.json as v2 read it, record by record, and
// judges each record as the editor would save it: accepted records keep the
// last one per AniList id in first-seen order. An error refuses the file
// whole and quotes no value from it beyond the one character the JSON
// decoder refused.
func splitV2Overrides(raw []byte) ([]mapping.Record, []v2Refusal, error) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || trimmed[0] != '[' {
		return nil, nil, errNotRecordArray
	}
	dec := jsonx.NewDecoder(bytes.NewReader(trimmed), overrides.MaxFileRecords)
	bodies, err := dec.Array(nil, 0, OverridesFile, func(m *json.RawMessage) error { return dec.Decode(m) })
	if err == nil {
		err = dec.End()
	}
	if err != nil {
		return nil, nil, err
	}
	var recs []mapping.Record
	var refused []v2Refusal
	position := make(map[int]int)
	for i, body := range bodies {
		rec, err := judgeV2Override(body)
		if err != nil {
			refused = append(refused, v2Refusal{index: i, field: err.Field, code: err.Code})
			continue
		}
		if at, dup := position[rec.AniListID]; dup {
			recs[at] = rec
			continue
		}
		position[rec.AniListID] = len(recs)
		recs = append(recs, rec)
	}
	return recs, refused, nil
}

// judgeV2Override decodes one record leniently, then judges it in the shape
// the editor writes, so the seed stores only what a save accepts.
func judgeV2Override(body []byte) (mapping.Record, *mapping.OverrideError) {
	rec, oe := decodeV2Override(body)
	if oe != nil {
		return mapping.Record{}, oe
	}
	saved, err := overrides.ParseDraft(mapping.RenderOverride(&rec), rec.AniListID)
	if err != nil {
		if oe, ok := errors.AsType[*mapping.OverrideError](err); ok {
			return mapping.Record{}, oe
		}
		return mapping.Record{}, &mapping.OverrideError{Code: mapping.OverrideMalformed}
	}
	return saved, nil
}

// decodeV2Override is v2's reading of one record: keys matched
// case-insensitively, a repeated key's last value kept, an unknown key
// skipped; imdb_ids, and type naming a tvdb_id with no stated season, are
// refused with v2's hints.
func decodeV2Override(body []byte) (mapping.Record, *mapping.OverrideError) {
	body = bytes.TrimSpace(body)
	if len(body) == 0 || body[0] != '{' {
		return mapping.Record{}, &mapping.OverrideError{Code: mapping.OverrideMalformed, Message: "not a JSON object"}
	}
	var rec mapping.Record
	var failed string
	typeNamed := false
	dec := jsonx.NewDecoder(bytes.NewReader(body), 0)
	err := dec.Object(func(key string) error {
		failed = strings.ToLower(key)
		named, err := decodeV2Member(dec, failed, &rec)
		typeNamed = typeNamed || named
		if err == nil {
			failed = ""
		}
		return err
	})
	if err == nil {
		err = dec.End()
	}
	if err != nil {
		if oe, ok := errors.AsType[*mapping.OverrideError](err); ok {
			return mapping.Record{}, oe
		}
		return mapping.Record{}, &mapping.OverrideError{Field: failed, Code: mapping.OverrideMalformed, Message: "not a valid JSON record"}
	}
	kind := rec.SeasonPresence()
	if typeNamed && rec.SonarrRoute() && kind != mapping.SeasonPresent && kind != mapping.SeasonAbsent && !rec.HasMappedSeason() {
		return mapping.Record{}, &mapping.OverrideError{Field: "season_kind", Code: CodeSeasonRequired, Message: v2OverrideMessages[CodeSeasonRequired]}
	}
	return rec, nil
}

// decodeV2Member decodes the member key of a v2 override into rec and
// reports whether key is type.
func decodeV2Member(dec *jsonx.Decoder, key string, rec *mapping.Record) (bool, error) {
	switch key {
	case "anilist_id":
		return false, dec.Decode(&rec.AniListID)
	case "tvdb_id":
		return false, dec.Decode(&rec.TvdbID)
	case "anidb_id":
		return false, dec.Decode(&rec.AniDBID)
	case "season_tvdb":
		return false, dec.Decode(&rec.SeasonTvdb)
	case "season_kind":
		return false, dec.Decode(&rec.SeasonKind)
	case "tmdb_movies":
		return false, dec.Decode(&rec.TmdbMovies)
	case "imdb_ids":
		return false, &mapping.OverrideError{Field: "imdb_ids", Code: CodeRetiredKey, Message: v2OverrideMessages[CodeRetiredKey]}
	case "type":
		return true, dec.Skip()
	default:
		return false, dec.Skip()
	}
}
