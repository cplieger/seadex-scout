package overrides

import (
	"bytes"
	"encoding/json"
	"encoding/json/jsontext"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"maps"
	"reflect"
	"slices"
	"time"

	"github.com/cplieger/seadex-scout/internal/mapping"
	"github.com/cplieger/seadex-scout/internal/store"
)

// The overrides.json bounds, the import route's.
const (
	// MaxFileBytes bounds an overrides.json body.
	MaxFileBytes = 4 << 20
	// MaxFileRecords is the element budget of an overrides.json array:
	// every element counts, a refused or repeated one too.
	MaxFileRecords = 50_000
)

// OpImport is an overrides.json import, one transaction as a save is.
var OpImport = store.Op{Name: "overrides.import"}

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

// Unwrap is the decoder's error behind a file refused whole, nil for none.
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
	raw, err := records(trimmed)
	if err != nil {
		return Parsed{}, err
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

// records are the elements of doc, a JSON array, each as it stands. A key that
// comes twice in one of them is that record's fault (parseRecord), not the file's.
func records(doc []byte) ([]jsontext.Value, error) {
	whole := func(err error) error { return &FileError{Reason: "is not a JSON array of records", cause: err} }
	dec := jsontext.NewDecoder(bytes.NewReader(doc), jsontext.AllowDuplicateNames(true))
	if _, err := dec.ReadToken(); err != nil {
		return nil, whole(err)
	}
	var out []jsontext.Value
	for dec.PeekKind() != ']' {
		if len(out) == MaxFileRecords {
			return nil, &FileError{Reason: fmt.Sprintf("holds more than %d records", MaxFileRecords)}
		}
		v, err := dec.ReadValue()
		if err != nil {
			return nil, whole(err)
		}
		out = append(out, v.Clone())
	}
	if _, err := dec.ReadToken(); err != nil {
		return nil, whole(err)
	}
	if _, err := dec.ReadToken(); err != io.EOF { //nolint:errorlint // the decoder answers io.EOF itself at the end
		return nil, whole(err)
	}
	return out, nil
}

// parseRecord is the one judgement of an override body.
func parseRecord(body []byte) (mapping.Record, error) {
	rec, err := mapping.ParseOverride(body)
	if err != nil {
		return mapping.Record{}, err
	}
	// The record in the form its row stores, so an accepted record equals
	// the stored one.
	rec.TmdbMovies = recordOf(&rec).TmdbMovies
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
	puts    []Override
	deletes []int
	out     Imported
}

// plan is im against the overrides r holds. A file with a refused record
// answers a *FileError listing every refusal.
func (t *Tables) plan(r *store.ReadTx, im *Import) (importPlan, error) {
	if len(im.File.Refused) > 0 {
		return importPlan{}, &FileError{Records: im.File.Refused}
	}
	all, err := t.List(r)
	if err != nil {
		return importPlan{}, err
	}
	stored := make(map[int]*Override, len(all))
	for i := range all {
		stored[all[i].Record.AniListID] = &all[i]
	}
	var p importPlan
	for i := range im.File.Records {
		rec := &im.File.Records[i]
		put := Override{Record: *rec, Version: 1, SavedAt: im.Now}
		if old, found := stored[rec.AniListID]; found {
			delete(stored, rec.AniListID)
			if reflect.DeepEqual(recordOf(&old.Record), recordOf(rec)) {
				p.out.Unchanged++
				continue
			}
			p.out.Changed++
			put.Version = old.Version + 1
		} else {
			p.out.Added++
		}
		p.puts = append(p.puts, put)
	}
	if im.Replace {
		p.deletes = slices.Sorted(maps.Keys(stored))
		p.out.Removed = len(p.deletes)
	}
	return p, nil
}

// PlanImport is the counts Import would answer for im over the overrides r
// holds, refused as Import refuses it, writing nothing.
func (t *Tables) PlanImport(r *store.ReadTx, im *Import) (Imported, error) {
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
	if werr := write(tx, p.puts, p.deletes); werr != nil {
		return Imported{}, werr
	}
	tx.Line(slog.LevelInfo, "overrides imported", "added", out.Added, "changed", out.Changed, "removed", out.Removed, "replace", im.Replace)
	if out.Rejudged, err = t.hooks.Rejudge(tx); err != nil {
		return Imported{}, err
	}
	return out, nil
}

// Export is every override in the overrides.json shape, by AniList id, one
// record per line. Import reads it back as the same set.
func (t *Tables) Export(r *store.ReadTx) ([]byte, error) {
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
