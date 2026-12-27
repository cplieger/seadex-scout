// Package overrides owns the store's user.overrides table: the owner's
// mapping override records, each with the version every save raises and its
// saved-at time, validated through mapping.ParseOverride.
package overrides

import (
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"reflect"
	"slices"
	"time"

	"github.com/cplieger/bolttable"
	"github.com/cplieger/go/httpwire"
	"github.com/cplieger/seadex-scout/internal/mapping"
	"github.com/cplieger/seadex-scout/internal/store"
)

// The override ops: a save and a removal, each one transaction whether or not
// its re-judge writes the copies and the feed.
var (
	OpSave   = store.Op{Name: "overrides.save", Kind: store.KindAction}
	OpRemove = store.Op{Name: "overrides.remove", Kind: store.KindAction}
)

// The refusals of Apply and Remove.
var (
	// ErrInvalid matches a body the override rules refused, or one naming
	// an AniList id other than the save's, with the *mapping.OverrideError
	// reachable through errors.As, and a *FileError.
	ErrInvalid = errors.New("overrides: invalid override")
	// ErrStaleVersion matches a *StaleError.
	ErrStaleVersion = errors.New("overrides: the override was saved since it was loaded")
	// ErrNoOverride is a removal of an id with no override.
	ErrNoOverride = errors.New("overrides: no such override")
)

// Owner maps the override routes' refusals to their error codes. ErrTooLarge
// comes before ErrInvalid, which a file refused whole also matches.
var Owner = &httpwire.Owner{
	Name: "overrides",
	Sentinels: map[string]error{
		"ErrInvalid": ErrInvalid, "ErrStaleVersion": ErrStaleVersion, "ErrNoOverride": ErrNoOverride, "ErrTooLarge": ErrTooLarge,
	},
	Types: map[string]reflect.Type{
		"StaleError": reflect.TypeFor[*StaleError](),
		"FileError":  reflect.TypeFor[*FileError](),
	},
	Through: map[string]string{
		"StaleError": "it matches ErrStaleVersion, whose code it answers",
		"FileError":  "it matches ErrInvalid, whose code it answers",
	},
	Codes: []httpwire.OwnerCode{
		{Err: ErrTooLarge, Code: "overrides_too_large"},
		{Err: ErrInvalid, Code: "overrides_invalid"},
		{Err: ErrStaleVersion, Code: "stale_version"},
		{Err: ErrNoOverride, Code: "not_found"},
	},
}

// StaleError is a version check's refusal, with when the newer save was
// made; SavedAt is zero when the newer change was a removal.
type StaleError struct{ SavedAt time.Time }

func (*StaleError) Error() string { return ErrStaleVersion.Error() }

// Is reports ErrStaleVersion.
func (*StaleError) Is(target error) bool { return target == ErrStaleVersion }

// Override is one stored override.
type Override struct {
	SavedAt time.Time
	Record  mapping.Record
	Version uint64
}

// Rejudged is what a save's re-judge changed.
type Rejudged struct {
	Changed int
	Seq     uint64
}

// Hooks are the functions a save or removal calls inside its transaction;
// the composition root passes them.
type Hooks struct {
	// Rejudge re-judges every copy under the overrides tx now holds, ends
	// the dismissals it makes stale and rebuilds the feed. Every copy, not
	// only the entry's: the rebuilt feed renders the offerings of copies of
	// other entries too.
	Rejudge func(tx *store.Tx) (Rejudged, error)
}

// Save is one override save: the record body and the version it was loaded
// at (0 for a new override).
type Save struct {
	Now       time.Time
	Body      []byte
	AniListID int
	Loaded    uint64
}

// Saved is a committed save's answer.
type Saved struct {
	SavedAt  time.Time
	Version  uint64
	Rejudged Rejudged
}

type overrideRow struct {
	SeasonKind string       `json:"season_kind,omitempty"`
	TmdbMovies []int        `json:"tmdb_movies,omitempty"`
	TvdbID     int          `json:"tvdb_id,omitempty"`
	AniDBID    int          `json:"anidb_id,omitempty"`
	SeasonTvdb int          `json:"season_tvdb,omitempty"`
	Version    uint64       `json:"version"`
	SavedAt    store.Millis `json:"saved_at"`
}

func (r *overrideRow) Canonicalize() {
	if len(r.TmdbMovies) == 0 {
		r.TmdbMovies = nil
		return
	}
	r.TmdbMovies = slices.Compact(slices.Sorted(slices.Values(r.TmdbMovies)))
}

func rowOf(rec *mapping.Record) overrideRow {
	return overrideRow{
		SeasonKind: string(rec.SeasonKind), TmdbMovies: slices.Clone(rec.TmdbMovies),
		TvdbID: rec.TvdbID, AniDBID: rec.AniDBID, SeasonTvdb: rec.SeasonTvdb,
	}
}

func (r *overrideRow) override(id uint64) Override {
	return Override{
		SavedAt: r.SavedAt.Time(), Version: r.Version,
		Record: mapping.Record{
			AniListID: int(id), SeasonKind: mapping.SeasonKind(r.SeasonKind), TmdbMovies: slices.Clone(r.TmdbMovies), //nolint:gosec // keys are positive AniList ids
			TvdbID: r.TvdbID, AniDBID: r.AniDBID, SeasonTvdb: r.SeasonTvdb,
		},
	}
}

// setKey is the row whose version is the override set's: every save and
// removal raises it. No AniList id is 0, so no override is keyed there.
const setKey uint64 = 0

// Tables is the overrides table, defined by Declare.
type Tables struct {
	hooks Hooks
	rows  *bolttable.Table[uint64, overrideRow]
}

// Declare defines user.overrides on s.
func Declare(s *store.Schema) (*Tables, error) {
	t := &Tables{}
	var err error
	t.rows, err = store.Define[uint64, overrideRow](s, store.Overrides, bolttable.Uint64Key{}, 1)
	return t, err
}

// Bind sets the hooks every later Apply and Remove calls. Call it once,
// before the first.
func (t *Tables) Bind(h Hooks) { t.hooks = h }

// ParseDraft judges body by the override rules a save of aniListID's
// override applies, writing nothing: a refused body answers ErrInvalid
// wrapping the *mapping.OverrideError, as Apply refuses it.
func ParseDraft(body []byte, aniListID int) (mapping.Record, error) {
	rec, err := parseRecord(body)
	if err != nil {
		return mapping.Record{}, fmt.Errorf("%w: %w", ErrInvalid, err)
	}
	if rec.AniListID != aniListID {
		return mapping.Record{}, fmt.Errorf("%w: %w", ErrInvalid, &mapping.OverrideError{
			Field: "anilist_id", Code: mapping.OverrideInvalid, Message: "the record names another AniList id",
		})
	}
	return rec, nil
}

// Apply validates s.Body as ParseDraft does and writes it as s.AniListID's
// override, its version one above the stored one, then re-judges in tx. A
// save loaded at another version answers a *StaleError.
func (t *Tables) Apply(tx *store.Tx, s *Save) (Saved, error) {
	rec, err := ParseDraft(s.Body, s.AniListID)
	if err != nil {
		return Saved{}, err
	}
	key := uint64(s.AniListID) //nolint:gosec // ParseOverride refuses a non-positive id
	stored, found, err := t.rows.Get(tx.Read(), key)
	if err != nil {
		return Saved{}, err
	}
	if stored.Version != s.Loaded {
		return Saved{}, staleOf(&stored, found)
	}
	c := change{now: s.Now, puts: map[uint64]put{key: {row: rowOf(&rec), prior: stored.Version}}}
	if cerr := t.commit(tx, &c); cerr != nil {
		return Saved{}, cerr
	}
	row := c.puts[key].row
	tx.Line(slog.LevelInfo, "override saved", "al_id", s.AniListID, "version", row.Version)
	rj, err := t.hooks.Rejudge(tx)
	if err != nil {
		return Saved{}, err
	}
	return Saved{SavedAt: row.SavedAt.Time(), Version: row.Version, Rejudged: rj}, nil
}

func staleOf(stored *overrideRow, found bool) *StaleError {
	if !found {
		return &StaleError{}
	}
	return &StaleError{SavedAt: stored.SavedAt.Time()}
}

// change is one write of the override set: the rows to put at now, each
// over the stored version it replaces, and the ids to delete.
type change struct {
	now     time.Time
	puts    map[uint64]put
	deletes []uint64
}

type put struct {
	row   overrideRow
	prior uint64
}

// commit writes c in tx and raises the set's version: each put one version
// above its prior, saved at c.now, and set in c to the row written. Every
// write of user.overrides goes through it.
func (t *Tables) commit(tx *store.Tx, c *change) error {
	for _, key := range slices.Sorted(maps.Keys(c.puts)) {
		p := c.puts[key]
		p.row.Version, p.row.SavedAt = p.prior+1, store.MillisOf(c.now)
		if err := t.rows.Put(tx.Tx, key, &p.row); err != nil {
			return err
		}
		c.puts[key] = p
	}
	for _, key := range c.deletes {
		if _, err := t.rows.Delete(tx.Tx, key); err != nil {
			return err
		}
	}
	set, _, err := t.rows.Get(tx.Read(), setKey)
	if err != nil {
		return err
	}
	return t.rows.Put(tx.Tx, setKey, &overrideRow{Version: set.Version + 1})
}

// SetVersion is the override set's version: 0 before the first save, and
// raised by every save and removal since.
func (t *Tables) SetVersion(r *bolttable.ReadTx) (uint64, error) {
	set, _, err := t.rows.Get(r, setKey)
	return set.Version, err
}

// Remove deletes aniListID's override, loaded at version loaded, and
// re-judges in tx. It refuses an id with no override with
// ErrNoOverride and another version with a *StaleError.
func (t *Tables) Remove(tx *store.Tx, aniListID int, loaded uint64) (Rejudged, error) {
	if aniListID <= 0 {
		return Rejudged{}, ErrNoOverride
	}
	key := uint64(aniListID)
	stored, found, err := t.rows.Get(tx.Read(), key)
	switch {
	case err != nil:
		return Rejudged{}, err
	case !found:
		return Rejudged{}, ErrNoOverride
	case stored.Version != loaded:
		return Rejudged{}, staleOf(&stored, true)
	}
	if err := t.commit(tx, &change{deletes: []uint64{key}}); err != nil {
		return Rejudged{}, err
	}
	tx.Line(slog.LevelInfo, "override removed", "al_id", aniListID)
	return t.hooks.Rejudge(tx)
}

// Get reads aniListID's override.
func (t *Tables) Get(r *bolttable.ReadTx, aniListID int) (o Override, found bool, err error) {
	if aniListID <= 0 {
		return Override{}, false, nil
	}
	key := uint64(aniListID)
	row, found, err := t.rows.Get(r, key)
	if err != nil || !found {
		return Override{}, false, err
	}
	return row.override(key), true, nil
}

// List reads every override, by AniList id.
func (t *Tables) List(r *bolttable.ReadTx) ([]Override, error) {
	var out []Override
	err := t.rows.Scan(r, bolttable.Range{}, func(id uint64, row *overrideRow) (bool, error) {
		if id != setKey {
			out = append(out, row.override(id))
		}
		return true, nil
	})
	return out, err
}

// Records reads every override's record, by AniList id: the overlay the
// mapping index applies.
func (t *Tables) Records(r *bolttable.ReadTx) ([]mapping.Record, error) {
	var out []mapping.Record
	err := t.rows.Scan(r, bolttable.Range{}, func(id uint64, row *overrideRow) (bool, error) {
		if id != setKey {
			out = append(out, row.override(id).Record)
		}
		return true, nil
	})
	return out, err
}
