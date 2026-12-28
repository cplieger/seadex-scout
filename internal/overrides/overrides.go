// Package overrides owns the store's user.overrides table: the owner's
// mapping override records, each with the version every save raises and its
// saved-at time, validated through mapping.ParseOverride.
package overrides

import (
	"errors"
	"fmt"
	"log/slog"
	"reflect"
	"slices"
	"time"

	"github.com/cplieger/go/httpwire"
	"github.com/cplieger/seadex-scout/internal/mapping"
	"github.com/cplieger/seadex-scout/internal/store"
)

// The override ops: a save and a removal, each one transaction whether or not
// its re-judge writes the copies and the feed.
var (
	OpSave   = store.Op{Name: "overrides.save"}
	OpRemove = store.Op{Name: "overrides.remove"}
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

// record is the stored form of an override's mapping.Record.
type record struct {
	SeasonKind string `json:"season_kind,omitempty"`
	TmdbMovies []int  `json:"tmdb_movies,omitempty"`
	TvdbID     int    `json:"tvdb_id,omitempty"`
	AniDBID    int    `json:"anidb_id,omitempty"`
	SeasonTvdb int    `json:"season_tvdb,omitempty"`
}

func recordOf(rec *mapping.Record) record {
	return record{
		SeasonKind: string(rec.SeasonKind), TmdbMovies: slices.Compact(slices.Sorted(slices.Values(rec.TmdbMovies))),
		TvdbID: rec.TvdbID, AniDBID: rec.AniDBID, SeasonTvdb: rec.SeasonTvdb,
	}
}

const selectOverrides = "select al_id, record, version, saved_at from overrides "

func scanOverride(scan store.Scan) (Override, error) {
	var o Override
	var rec record
	var saved store.Millis
	err := scan(&o.Record.AniListID, store.JSON(&rec), &o.Version, &saved)
	o.SavedAt = saved.Time()
	o.Record.SeasonKind, o.Record.TmdbMovies = mapping.SeasonKind(rec.SeasonKind), rec.TmdbMovies
	o.Record.TvdbID, o.Record.AniDBID, o.Record.SeasonTvdb = rec.TvdbID, rec.AniDBID, rec.SeasonTvdb
	return o, err
}

// Tables is the overrides table's one writer.
type Tables struct{ hooks Hooks }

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
	stored, found, err := t.Get(tx.Read(), s.AniListID)
	if err != nil {
		return Saved{}, err
	}
	if stored.Version != s.Loaded {
		return Saved{}, staleOf(&stored, found)
	}
	saved := Override{Record: rec, Version: stored.Version + 1, SavedAt: s.Now}
	if werr := write(tx, []Override{saved}, nil); werr != nil {
		return Saved{}, werr
	}
	tx.Line(slog.LevelInfo, "override saved", "al_id", s.AniListID, "version", saved.Version)
	rj, err := t.hooks.Rejudge(tx)
	if err != nil {
		return Saved{}, err
	}
	return Saved{SavedAt: store.MillisOf(s.Now).Time(), Version: saved.Version, Rejudged: rj}, nil
}

func staleOf(stored *Override, found bool) *StaleError {
	if !found {
		return &StaleError{}
	}
	return &StaleError{SavedAt: stored.SavedAt}
}

// write puts each of puts, deletes the entries of deletes and raises the
// set's version. Every write of overrides goes through it.
func write(tx *store.Tx, puts []Override, deletes []int) error {
	for i := range puts {
		o := &puts[i]
		if _, err := tx.Exec(`insert into overrides (al_id, record, version, saved_at) values (?, ?, ?, ?)
			on conflict (al_id) do update set record = excluded.record, version = excluded.version, saved_at = excluded.saved_at`,
			o.Record.AniListID, store.JSON(recordOf(&o.Record)), o.Version, store.MillisOf(o.SavedAt)); err != nil {
			return err
		}
	}
	for _, id := range deletes {
		if _, err := tx.Exec("delete from overrides where al_id = ?", id); err != nil {
			return err
		}
	}
	tx.Changed(store.TopicOverrides)
	_, err := tx.Exec("update meta set overrides_version = overrides_version + 1")
	return err
}

// SetVersion is the override set's version: 0 before the first save, and
// raised by every save and removal since.
func (*Tables) SetVersion(r *store.ReadTx) (uint64, error) {
	return store.Value[uint64](r, "select overrides_version from meta")
}

// Remove deletes aniListID's override, loaded at version loaded, and
// re-judges in tx. It refuses an id with no override with
// ErrNoOverride and another version with a *StaleError.
func (t *Tables) Remove(tx *store.Tx, aniListID int, loaded uint64) (Rejudged, error) {
	stored, found, err := t.Get(tx.Read(), aniListID)
	switch {
	case err != nil:
		return Rejudged{}, err
	case !found:
		return Rejudged{}, ErrNoOverride
	case stored.Version != loaded:
		return Rejudged{}, staleOf(&stored, true)
	}
	if err := write(tx, nil, []int{aniListID}); err != nil {
		return Rejudged{}, err
	}
	tx.Line(slog.LevelInfo, "override removed", "al_id", aniListID)
	return t.hooks.Rejudge(tx)
}

// Get reads aniListID's override.
func (*Tables) Get(r *store.ReadTx, aniListID int) (o Override, found bool, err error) {
	return store.One(r, scanOverride, selectOverrides+"where al_id = ?", aniListID)
}

// List reads every override, by AniList id.
func (*Tables) List(r *store.ReadTx) ([]Override, error) {
	return store.All(r, scanOverride, selectOverrides+"order by al_id")
}

// Records reads every override's record, by AniList id: the overlay the
// mapping index applies.
func (t *Tables) Records(r *store.ReadTx) ([]mapping.Record, error) {
	all, err := t.List(r)
	out := make([]mapping.Record, len(all))
	for i := range all {
		out[i] = all[i].Record
	}
	return out, err
}
