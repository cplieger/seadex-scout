package overrides

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"slices"
	"time"

	"github.com/cplieger/bolttable"
	"github.com/cplieger/go/jsonx"
	"github.com/cplieger/seadex-scout/internal/mapping"
	"github.com/cplieger/seadex-scout/internal/store"
)

// The overrides.json bounds, the import route's and the v2 seed's.
const (
	// MaxFileBytes bounds an overrides.json body.
	MaxFileBytes = 4 << 20
	// MaxFileRecords is the element budget of an overrides.json array:
	// every element counts, a refused or repeated one too.
	MaxFileRecords = 50_000
)

// OpImport is an overrides.json import, one transaction as a save is.
var OpImport = store.Op{Name: "overrides.import", Kind: store.KindAction}

// ErrTooLarge is an overrides.json over MaxFileBytes.
var ErrTooLarge = errors.New("overrides: overrides.json is over 4 MiB")

// RecordError is one overrides.json record the override rules refused: its
// index in the array, the AniList id it names (0 when it names no positive
// one), the record key at fault ("" for the record as a whole) and the
// refusal's code and message.
type RecordError struct {
	Field     string
	Code      string
	Message   string
	Index     int
	AniListID int
}

// FileError is an overrides.json refusal and matches ErrInvalid. Records
// lists every record refused; a file refused whole has no Records, and
// Reason says why in fixed words.
type FileError struct {
	cause   error
	Reason  string
	Records []RecordError
}

func (e *FileError) Error() string {
	msg := "overrides: overrides.json "
	if len(e.Records) > 0 {
		msg += fmt.Sprintf("holds %d refused records", len(e.Records))
	} else {
		msg += e.Reason
	}
	if e.cause != nil {
		msg += ": " + e.cause.Error()
	}
	return msg
}

// Is reports ErrInvalid.
func (*FileError) Is(target error) bool { return target == ErrInvalid }

// Unwrap is the decoder's error behind a file refused whole, such as
// jsonx.ErrElementBudget.
func (e *FileError) Unwrap() error { return e.cause }

// Parsed is an overrides.json split record by record: the accepted records,
// the last one per AniList id, in first-seen order, and the refused ones.
type Parsed struct {
	Records []mapping.Record
	Refused []RecordError
}

// Parse splits data, a JSON array of override records with no trailing
// data, judging each record by the rules a save applies. A refused record
// is listed in Refused. A file over MaxFileBytes answers ErrTooLarge; one
// that is not such an array, or holds more than MaxFileRecords elements, a
// *FileError with no Records.
func Parse(data []byte) (Parsed, error) {
	if len(data) > MaxFileBytes {
		return Parsed{}, ErrTooLarge
	}
	trimmed := bytes.TrimSpace(data)
	if len(trimmed) == 0 || trimmed[0] != '[' {
		return Parsed{}, &FileError{Reason: "is not a JSON array of records"}
	}
	dec := jsonx.NewDecoder(bytes.NewReader(trimmed), MaxFileRecords)
	raw, err := dec.Array(nil, 0, "overrides.json", func(m *json.RawMessage) error { return dec.Decode(m) })
	if err == nil {
		err = dec.End()
	}
	switch {
	case errors.Is(err, jsonx.ErrElementBudget):
		return Parsed{}, &FileError{Reason: fmt.Sprintf("holds more than %d records", MaxFileRecords), cause: err}
	case err != nil:
		return Parsed{}, &FileError{Reason: "is not a JSON array of records", cause: err}
	}
	var p Parsed
	position := make(map[int]int)
	for i, body := range raw {
		rec, err := parseRecord(body)
		if err != nil {
			p.Refused = append(p.Refused, recordError(i, body, err))
			continue
		}
		if at, dup := position[rec.AniListID]; dup {
			p.Records[at] = rec
			continue
		}
		position[rec.AniListID] = len(p.Records)
		p.Records = append(p.Records, rec)
	}
	return p, nil
}

// parseRecord is the one judgement of an override body.
func parseRecord(body []byte) (mapping.Record, error) {
	rec, err := mapping.ParseOverride(body)
	if err != nil {
		return mapping.Record{}, err
	}
	// The record in the form its row stores, so an accepted record equals
	// the stored one.
	row := rowOf(&rec)
	row.Canonicalize()
	rec.TmdbMovies = row.TmdbMovies
	return rec, nil
}

func recordError(i int, body []byte, err error) RecordError {
	re := RecordError{Index: i, Code: mapping.OverrideMalformed, Message: mapping.OverrideCodeMessage(mapping.OverrideMalformed)}
	if oe, ok := errors.AsType[*mapping.OverrideError](err); ok {
		re.Field, re.Code, re.Message = oe.Field, oe.Code, oe.Message
	}
	// A refused record may still name its id; a value that is not a
	// positive integer names none.
	var named struct {
		ID int `json:"anilist_id"`
	}
	if json.Unmarshal(body, &named) == nil && named.ID > 0 {
		re.AniListID = named.ID
	}
	return re
}

// Import is one overrides.json import: the file as Parse split it, and
// whether it replaces the whole override set rather than merging into it by
// AniList id.
type Import struct {
	Now     time.Time
	File    Parsed
	Replace bool
}

// Imported is an import's counts. A record equal to the stored one counts
// as Unchanged and keeps its version and saved-at time.
type Imported struct {
	Rejudged  Rejudged
	Added     int
	Changed   int
	Unchanged int
	Removed   int
}

// importPlan is what an import writes, with its counts.
type importPlan struct {
	change change
	out    Imported
}

// plan is im against the overrides r holds. A file with a refused record
// answers a *FileError listing every refusal.
func (t *Tables) plan(r *bolttable.ReadTx, im *Import) (importPlan, error) {
	if len(im.File.Refused) > 0 {
		return importPlan{}, &FileError{Records: im.File.Refused}
	}
	stored := make(map[uint64]overrideRow)
	if err := t.rows.Scan(r, bolttable.Range{}, func(id uint64, row *overrideRow) (bool, error) {
		if id != setKey {
			stored[id] = *row
		}
		return true, nil
	}); err != nil {
		return importPlan{}, err
	}
	p := importPlan{change: change{now: im.Now, puts: make(map[uint64]put)}}
	for i := range im.File.Records {
		key := uint64(im.File.Records[i].AniListID) //nolint:gosec // Parse keeps positive ids only
		row := rowOf(&im.File.Records[i])
		old, found := stored[key]
		delete(stored, key)
		switch {
		case found && sameRecord(&old, &row):
			p.out.Unchanged++
			continue
		case found:
			p.out.Changed++
		default:
			p.out.Added++
		}
		p.change.puts[key] = put{row: row, prior: old.Version}
	}
	if im.Replace {
		p.change.deletes = slices.Sorted(maps.Keys(stored))
		p.out.Removed = len(p.change.deletes)
	}
	return p, nil
}

// PlanImport is the counts Import would answer for im over the overrides r
// holds, refused as Import refuses it, writing nothing.
func (t *Tables) PlanImport(r *bolttable.ReadTx, im *Import) (Imported, error) {
	p, err := t.plan(r, im)
	return p.out, err
}

// Import writes every record of im.File or none: a file with any refused
// record answers a *FileError and writes nothing. Each changed or added
// record's version is raised and its saved-at time set; with im.Replace
// every stored override the file does not name is removed. An import that
// changes nothing writes nothing and re-judges nothing.
func (t *Tables) Import(tx *store.Tx, im *Import) (Imported, error) {
	p, err := t.plan(tx.Read(), im)
	if err != nil {
		return Imported{}, err
	}
	out := p.out
	if out.Added+out.Changed+out.Removed == 0 {
		return out, nil
	}
	if cerr := t.commit(tx, &p.change); cerr != nil {
		return Imported{}, cerr
	}
	tx.Line(slog.LevelInfo, "overrides imported", "added", out.Added, "changed", out.Changed, "removed", out.Removed, "replace", im.Replace)
	if out.Rejudged, err = t.hooks.Rejudge(tx); err != nil {
		return Imported{}, err
	}
	return out, nil
}

// sameRecord reports whether a and b hold the same record, whatever their
// versions and saved-at times.
func sameRecord(a, b *overrideRow) bool {
	return a.SeasonKind == b.SeasonKind && slices.Equal(a.TmdbMovies, b.TmdbMovies) &&
		a.TvdbID == b.TvdbID && a.AniDBID == b.AniDBID && a.SeasonTvdb == b.SeasonTvdb
}

// Export is every override in the overrides.json shape, by AniList id, one
// record per line. Import reads it back as the same set.
func (t *Tables) Export(r *bolttable.ReadTx) ([]byte, error) {
	recs, err := t.Records(r)
	if err != nil {
		return nil, err
	}
	var b bytes.Buffer
	b.WriteByte('[')
	for i := range recs {
		if i > 0 {
			b.WriteByte(',')
		}
		b.WriteString("\n  ")
		b.Write(mapping.RenderOverride(&recs[i]))
	}
	if len(recs) > 0 {
		b.WriteByte('\n')
	}
	b.WriteString("]\n")
	return b.Bytes(), nil
}
