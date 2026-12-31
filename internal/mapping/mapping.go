// Package mapping bridges AniList IDs (what SeaDex keys on) to the arr IDs
// Sonarr and Radarr key on (TVDB, TMDB), using the animap dataset plus the
// owner's override records.
//
// The latest animap release's animap.json is downloaded when its tag changes
// and cached; each load overlays the owner's override records it is given,
// so an owner's record always wins.
package mapping

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"net/http"
	"slices"
	"time"

	"github.com/cplieger/animap/mapread"
	"github.com/cplieger/go/callgate"
	"github.com/cplieger/go/core/textsafe"
	"github.com/cplieger/seadex-scout/internal/appinfo"
	"github.com/cplieger/seadex-scout/internal/degradation"
)

const (
	// DefaultRefresh is the reuse-if-fresh window for the map. 0 asks for the
	// latest release's tag on every Loader.Load, one bodiless request, and
	// downloads only a new tag. A failed check is harmless - the persisted
	// cache is reused stale-on-error and the next load retries.
	DefaultRefresh = 0

	// maxMapBytes bounds the release asset before decode: animap's own encode
	// bound, so no document animap can publish is refused, and 2.5 times the
	// 13.4 MB version 2 document of 2026-10. Fetch holds the body while its
	// decode takes about 2.2 bytes of heap per byte, so a refresh at the cap
	// peaks near 110 MB.
	maxMapBytes = 32 << 20
)

// Loader fetches and caches animap.json and overlays the override records.
// It is not safe for concurrent use.
type Loader struct {
	bind      *callgate.Binding
	log       *slog.Logger
	now       func() time.Time
	refresher mapread.Refresher[projection]
	refresh   time.Duration
}

// SeasonKind reports whether the entry's TVDB placement names a season at
// all, which is a different question from which season it names: an absent
// season and a mapped zero mean opposite things and both leave SeasonTvdb 0.
//
// Three constants, so the pair (mapped-positive, SeasonTvdb 0) is unrepresentable
// rather than merely forbidden: WHICH season stays SeasonTvdb.
type SeasonKind string

const (
	// seasonUnknown is the zero value: a Record no upstream record produced
	// (an override naming no season_kind, the title fallback's zero Record).
	// The animap decoder sets the kind explicitly on both arms, so unknown
	// never means "the upstream was odd".
	seasonUnknown SeasonKind = ""
	// SeasonPresent means the entry's TVDB placement names its season, so
	// SeasonTvdb is it - zero for an entry landing only on season 0 or nowhere.
	SeasonPresent SeasonKind = "present"
	// SeasonAbsent means it names none: an entry with no single TVDB series,
	// on two or more positive seasons, with an episode the map states nothing
	// for, or with no episodes.
	SeasonAbsent SeasonKind = "absent"
)

// Record is the resolved mapping for one AniList entry: its routes, which
// decide the arr, and its season on its TVDB series.
//
// The persisted Cache decodes these json tags through encoding/json, while
// decodeOverrideKey's switch restates the six names as literals. Adding, renaming
// or removing a field REQUIRES the matching edit there and in the overrides
// store's row (internal/overrides TestStoredRecordKeepsEveryField).
type Record struct {
	SeasonKind SeasonKind `json:"season_kind,omitempty"`
	// TmdbMovies is the TMDB movies of the work the entry is wholly, its
	// Radarr route. Canonical form (positive ids only) is a Record invariant,
	// so readers take the slice as-is.
	TmdbMovies []int `json:"tmdb_movies,omitempty"`
	AniListID  int   `json:"anilist_id"`
	// TvdbID is the one TVDB series the entry lands on, its Sonarr route.
	TvdbID int `json:"tvdb_id,omitempty"`
	// AniDBID is the anime the entry is all the regular episodes of, the join
	// key into that anime's facts (Cache.Mappings); 0 means absent. It routes
	// nothing: an override naming it points at the anime's facts, it never
	// carries them.
	AniDBID    int `json:"anidb_id,omitempty"`
	SeasonTvdb int `json:"season_tvdb,omitempty"`
}

// RadarrRoute reports whether the entry has a Radarr route: TMDB movies.
func (r *Record) RadarrRoute() bool { return len(r.TmdbMovies) > 0 }

// SonarrRoute reports whether the entry has a Sonarr route: a TVDB series.
func (r *Record) SonarrRoute() bool { return r.TvdbID > 0 }

// HasRoute reports whether the entry reaches either arr by its own ids.
func (r *Record) HasRoute() bool { return r.RadarrRoute() || r.SonarrRoute() }

// SonarrSpecial reports whether the entry's Sonarr copy is a special: on its
// series it lands only on season 0, or nowhere. Invariant: it is true exactly
// when align.RecordSeason offers a record with a TVDB id on season 0, so the
// specials filter and the comparison scope cannot disagree.
func (r *Record) SonarrSpecial() bool {
	return r.SonarrRoute() && r.SeasonPresence() == SeasonPresent && r.SeasonTvdb == 0
}

// HasMappedSeason reports whether the record carries a positive TVDB
// season - the predicate season-exact comparison and the season floor key on.
func (r *Record) HasMappedSeason() bool { return r.SeasonTvdb > 0 }

// SeasonPresence returns the record's season kind in canonical form: any value
// but the two named spellings reads unknown. NewIndex canonicalizes every
// record it serves, so this differs from the field only for a Record that never
// passed through an Index - which is the path a scope dispatch must still read
// as unknown rather than as a fourth state.
func (r *Record) SeasonPresence() SeasonKind { return canonicalSeasonKind(r.SeasonKind) }

// canonicalSeasonKind is the one home of the normalization both Record
// producers and canonicalize share.
func canonicalSeasonKind(k SeasonKind) SeasonKind {
	switch k {
	case SeasonPresent, SeasonAbsent:
		return k
	default:
		return seasonUnknown
	}
}

// canonicalize applies Record's canonical field forms - the single home of the
// rule both producers must agree on, so exact-key lookups and the reverse
// arr-ID catalogue cannot see two differently-shaped Records for one anime.
// Idempotent.
func (r *Record) canonicalize() {
	r.TmdbMovies = positiveInts(r.TmdbMovies)
	r.TvdbID = max(0, r.TvdbID)
	r.AniDBID = max(0, r.AniDBID)
	r.SeasonTvdb = max(0, r.SeasonTvdb)
	r.SeasonKind = canonicalSeasonKind(r.SeasonKind)
	if r.SeasonKind == SeasonAbsent {
		// An override may leave its old number beside the kind that denies it, and
		// the sibling summary would count that as a season the entry holds.
		r.SeasonTvdb = 0
	}
}

// Cache is the persisted mapping state: the records and episode facts one
// animap release yields, its tag, and the refresh's refusal state. One
// document supplies all of it, so every accepted refresh replaces records and
// facts together.
type Cache struct {
	FetchedAt time.Time `json:"fetched_at"`
	// Mappings holds the facts of every anime on a TVDB series, keyed by AniDB
	// id, so a record that is one whole anime, or an override naming that
	// anime, joins them.
	Mappings map[int]Mapping `json:"anidb_facts,omitempty"`
	// AniListMappings holds the facts of every other entry, keyed by AniList
	// id: part of an anime, or several anime.
	AniListMappings map[int]Mapping `json:"anilist_facts,omitempty"`
	// Tag is the release the records came from; a refresh downloads only
	// another tag, or the same one when another build read it: what a record
	// says is worked out by the build.
	Tag   string `json:"tag,omitempty"`
	Build string `json:"build,omitempty"`
	// RefusedTag is the latest release the current or an earlier reader
	// refused, and RefusedReason the refusal's stale_reason. While the
	// latest release is still a tag the current reader refused, it is not
	// downloaded again, so a refusal costs one bodiless request per cycle.
	// A failed check or download records nothing. All three clear on any
	// accepted refresh and on a check finding the cached tag.
	RefusedTag    string   `json:"refused_tag,omitempty"`
	RefusedReason string   `json:"refused_reason,omitempty"`
	Records       []Record `json:"records,omitempty"`
	// RefusedBy is the reader that refused RefusedTag. A refusal by another
	// reader, or by none recorded, is downloaded once more, so an update
	// whose reader accepts the release loads it.
	RefusedBy Reader `json:"refused_by,omitzero"`
}

// Reader names what refused a release: mapread's format version, the decode
// limits it ran under, each zero limit filled with mapread's default, and the
// app build (WithBuild). The zero Reader is no recorded reader.
type Reader struct {
	Build   string         `json:"build,omitempty"`
	Limits  mapread.Limits `json:"limits"`
	Version int            `json:"version"`
}

// fetchLimits are the decode limits every download passes to mapread.
var fetchLimits = mapread.Limits{MaxDocumentBytes: maxMapBytes}

// Index is an AniList-ID-keyed lookup over mapping records.
type Index struct {
	byAniList map[int]Record
	// seasonsByTvdb counts, per tvdb id, how many indexed records map each
	// POSITIVE season. Counts rather than a set, so SiblingSeasons can answer
	// "does a SIBLING map this season" for a record that maps it too, which is
	// the cour-split shape.
	seasonsByTvdb map[int]map[int]int
	// mappings and aniListMappings are Cache's two fact maps, reached only
	// through MappingFor so the join keys have one reader. aniListMappings is
	// the index's own copy, because an override deletes its entry.
	mappings        map[int]Mapping
	aniListMappings map[int]Mapping
	overrides       []Record
}

// Overrides is the override overlay the index applied.
func (i *Index) Overrides() []Record {
	if i == nil {
		return nil
	}
	return slices.Clone(i.overrides)
}

// MappingFor returns what the map says about rec's episodes, and false when
// it states no scope fact; its Placements are set either way. A record with
// an AniDB id joins on it; one without joins
// on its AniList id. An override joins through the AniDB id it names: it
// replaces the upstream record wholesale, its facts included. Facts belong
// to animap's series and season, so a record naming another tvdb_id loses
// them, and one naming another season loses the season episodes.
func (i *Index) MappingFor(rec *Record) (Mapping, bool) {
	if i == nil || rec == nil {
		return Mapping{}, false
	}
	var m Mapping
	if rec.AniDBID > 0 {
		m = i.mappings[rec.AniDBID]
	} else {
		m = i.aniListMappings[rec.AniListID]
	}
	if m.SeasonsTvdb != rec.TvdbID {
		m.Seasons, m.SeasonsTvdb = nil, 0
	}
	if m.SpecialsTvdb != rec.TvdbID {
		m.Specials, m.SpecialEpisode, m.SpecialsTvdb, m.SpecialsEpisodes = nil, 0, 0, 0
	}
	if rec.TvdbID != m.EpisodesTvdb || rec.SeasonTvdb != m.EpisodesSeason {
		m.Episodes, m.EpisodesTvdb, m.EpisodesSeason = nil, 0, 0
	}
	if m.PlacementsTvdb != rec.TvdbID {
		m.Placements, m.PlacementsTvdb = nil, 0
	}
	return m, !m.empty()
}

// Lookup returns the record for an AniList ID and whether it was present.
func (i *Index) Lookup(aniListID int) (Record, bool) {
	if i == nil {
		return Record{}, false
	}
	r, ok := i.byAniList[aniListID]
	return r, ok
}

// Len returns the number of indexed records.
func (i *Index) Len() int {
	if i == nil {
		return 0
	}
	return len(i.byAniList)
}

// SiblingSeasons returns the positive TVDB seasons that OTHER records sharing
// rec's tvdb id map, in ascending order, and nil for a record with no tvdb id.
// The record's own season is excluded when it is the only record mapping it, and
// kept when a cour-split sibling maps it too.
//
// A whole-series comparison drops these seasons rather than judging one entry
// against a run it does not cover. Resolving it here keeps align from reading
// the map a second time.
func (i *Index) SiblingSeasons(rec *Record) []int {
	if i == nil || rec == nil {
		return nil
	}
	// NewIndex keys only positive tvdb ids, so a record without one finds no counts.
	counts := i.seasonsByTvdb[rec.TvdbID]
	if len(counts) == 0 {
		return nil
	}
	out := make([]int, 0, len(counts))
	for season, n := range counts {
		if season == rec.SeasonTvdb && n == 1 {
			// The record itself is the only holder, so no sibling maps it.
			continue
		}
		out = append(out, season)
	}
	slices.Sort(out)
	if len(out) == 0 {
		return nil
	}
	return out
}

// ForEachRecord calls fn once per indexed record, in unspecified order. It backs
// the report's reverse (arr-ID) catalogue without materializing a slice copy of
// all ~40k records.
func (i *Index) ForEachRecord(fn func(Record)) {
	if i == nil {
		return
	}
	for _, r := range i.byAniList {
		fn(r)
	}
}

// Source is what an Index is built from: the animap records, the two episode
// fact maps, and the operator's override records.
type Source struct {
	Records []Record
	// Mappings holds each anime's facts keyed by AniDB id.
	Mappings map[int]Mapping
	// AniListMappings holds the facts of a record that is not one whole
	// anime, keyed by its AniList id.
	AniListMappings map[int]Mapping
	// Overrides replace the record of their AniList id wholesale, facts and
	// season included.
	Overrides []Record
}

// NewIndex keys src.Records by AniList ID, admitting only positive IDs (real
// SeaDex lookups use positive AniList IDs, so a zero or negative key could
// never resolve an entry). A later record with the same ID overwrites an
// earlier one, and src.Overrides with a positive ID are applied on top. Mappings is stored as
// given and AniListMappings copied (nil is a valid empty map for either).
func NewIndex(src Source) *Index {
	byAniList := make(map[int]Record, len(src.Records))
	for _, r := range src.Records {
		if r.AniListID > 0 {
			// Canonical form is an INDEX invariant, applied once here rather than
			// re-checked by every accessor: a cache read back from the store reaches
			// NewIndex without it.
			r.canonicalize()
			byAniList[r.AniListID] = r
		}
	}
	aniListMappings := maps.Clone(src.AniListMappings)
	for i := range src.Overrides {
		r := src.Overrides[i]
		if r.AniListID <= 0 {
			continue
		}
		r.canonicalize()
		byAniList[r.AniListID] = r
		delete(aniListMappings, r.AniListID)
	}
	// The sibling summary is accumulated over what is SERVED, so neither a
	// record a later duplicate overwrote nor one an override replaced can
	// contribute its season.
	seasonsByTvdb := make(map[int]map[int]int)
	for _, r := range byAniList {
		if r.TvdbID <= 0 || !r.HasMappedSeason() {
			continue
		}
		seasons := seasonsByTvdb[r.TvdbID]
		if seasons == nil {
			seasons = make(map[int]int)
			seasonsByTvdb[r.TvdbID] = seasons
		}
		seasons[r.SeasonTvdb]++
	}
	return &Index{
		byAniList: byAniList, seasonsByTvdb: seasonsByTvdb,
		mappings: src.Mappings, aniListMappings: aniListMappings,
		overrides: slices.Clone(src.Overrides),
	}
}

// Index is c's index with overrides applied on top, with no refresh.
func (c *Cache) Index(overrides []Record) *Index {
	return NewIndex(Source{
		Records:         c.Records,
		Mappings:        c.Mappings,
		AniListMappings: c.AniListMappings,
		Overrides:       overrides,
	})
}

// indexedRecordCount returns how many records survive into the served index
// (distinct positive AniList IDs, per NewIndex). It is the single spelling of
// the count every records / stale_records attribute reports, so a cache written
// before deduplication cannot over-report the map consumers receive.
func indexedRecordCount(records []Record) int {
	seen := make(map[int]struct{}, len(records))
	for i := range records {
		if records[i].AniListID > 0 {
			seen[records[i].AniListID] = struct{}{}
		}
	}
	return len(seen)
}

// indexedRecords reports how many of the cached records survive into the served
// index (distinct positive AniList IDs) - the one count every mapping log
// attribute reports.
func (c *Cache) indexedRecords() int {
	if c == nil {
		return 0
	}
	return indexedRecordCount(c.Records)
}

// cfg holds the resolved tuning knobs for a Loader.
type cfg struct {
	logger  *slog.Logger
	bind    *callgate.Binding
	now     func() time.Time
	build   string
	refresh time.Duration
}

// Option tunes a Loader built by NewLoader.
type Option func(*cfg)

// WithRefresh sets the reuse-if-fresh window before the loader asks again
// which release is the latest. Defaults to DefaultRefresh (0: every load).
func WithRefresh(d time.Duration) Option {
	return func(c *cfg) { c.refresh = d }
}

// WithClock sets the clock that stamps each cache's FetchedAt and ages it.
// Defaults to time.Now.
func WithClock(now func() time.Time) Option {
	return func(c *cfg) { c.now = now }
}

// WithLogger sets the logger the loader's diagnostics go to. Defaults to
// slog.Default().
func WithLogger(l *slog.Logger) Option {
	return func(c *cfg) { c.logger = l }
}

// WithBuild names the app build whose rules judge and read each release: a
// release another build refused or read is downloaded once more. It should name the app version and nothing that changes per run.
// Defaults to "".
func WithBuild(name string) Option {
	return func(c *cfg) { c.build = name }
}

// WithBinding sends each refresh, its release check, download and their
// tries, as one background call on b, so the gate holds and refuses it. Defaults to none:
// every request is sent at once, ungated.
func WithBinding(b *callgate.Binding) Option {
	return func(c *cfg) { c.bind = b }
}

// NewLoader returns a mapping loader reading the latest release of src.
// httpClient must be non-nil for any loader that will fetch; the loader sends
// its requests through a copy carrying seadex-scout's User-Agent.
func NewLoader(httpClient *http.Client, src mapread.Source, opts ...Option) *Loader {
	c := &cfg{refresh: DefaultRefresh, now: time.Now}
	for _, o := range opts {
		if o != nil {
			o(c)
		}
	}
	if c.logger == nil {
		c.logger = slog.Default()
	}
	if httpClient != nil {
		agent := *httpClient
		agent.Transport = userAgent{base: httpClient.Transport}
		httpClient = &agent
	}
	l := &Loader{log: c.logger, bind: c.bind, refresh: c.refresh, now: c.now}
	l.refresher = mapread.Refresher[projection]{
		Client: httpClient, Build: l.project, Source: src, BuildID: c.build, Limits: fetchLimits,
	}
	return l
}

// userAgent sets appinfo.UserAgent on every request it sends; mapread builds
// its requests without one.
type userAgent struct{ base http.RoundTripper }

func (u userAgent) RoundTrip(req *http.Request) (*http.Response, error) {
	req = req.Clone(req.Context())
	req.Header.Set("User-Agent", appinfo.UserAgent)
	base := u.base
	if base == nil {
		base = http.DefaultTransport
	}
	return base.RoundTrip(req)
}

// Load returns the mapping index to use this cycle and the cache to persist. It
// reuses prev when it is still fresh, otherwise downloads the latest release
// when its tag is new, and applies overrides on top. When a refresh fails but prev
// holds at least one indexed record, it returns the stale index with a
// *StaleMapError (match with errors.As); any other error means no usable map.
// Records are canonicalized on a private copy, so every refresh decision and
// the served Index read one representation.
func (l *Loader) Load(ctx context.Context, prev *Cache, overrides []Record) (Cache, *Index, error) {
	canonicalPrev := prev
	if prev != nil {
		clone := *prev
		clone.Records = slices.Clone(prev.Records)
		for i := range clone.Records {
			clone.Records[i].canonicalize()
		}
		canonicalPrev = &clone
	}
	next, err := l.refreshCache(ctx, canonicalPrev)
	idx := next.Index(overrides)
	return next, idx, err
}

// StaleMapError reports a refresh failure where a stale-but-usable cached map
// was returned, so the cycle may still compare against the stale index.
// Consumers discriminate a degraded-but-comparable load with errors.As rather
// than probing the Cache's Records: the loader owns the usability judgment.
type StaleMapError struct {
	// cause is the underlying refresh failure; nil for a release mapread
	// refused before, which is not downloaded again.
	cause error
	// msg describes which refresh step failed (e.g. "refresh failed").
	msg string
	// age is how long ago the stale map was fetched, rounded for logging.
	age time.Duration
	// records is the size of the stale-but-usable record set.
	records int
}

// Error renders the degradation facts as the single prose line the degraded
// cycle logs; stale_map_error_test pins its shape.
func (e *StaleMapError) Error() string {
	if e.cause != nil {
		return fmt.Sprintf("mapping: %s, using stale map (%d records, fetched %s ago): %v", e.msg, e.records, e.age, e.cause)
	}
	return fmt.Sprintf("mapping: %s, using stale map (%d records, fetched %s ago)", e.msg, e.records, e.age)
}

// Unwrap exposes the underlying refresh failure for errors.Is/As chains.
func (e *StaleMapError) Unwrap() error { return e.cause }

// LogAttrs returns the degradation facts Error() flattens into prose as
// structured slog key/value pairs, so callers can emit a queryable degraded-
// cycle line without parsing the message text.
func (e *StaleMapError) LogAttrs() []any {
	return []any{
		"stale_reason", e.msg,
		"stale_age_seconds", e.age.Seconds(),
		"stale_records", e.records,
	}
}

// staleOrFail returns the stale cache wrapped in a *StaleMapError when prev
// holds at least one indexed record (carrying cause when non-nil),
// otherwise the no-cache error - an unusable cache must degrade like no cache
// at all, so the scout preserves findings instead of comparing against an empty
// map. The age is clamped to zero, so a future FetchedAt cannot report a
// misleading negative age.
func (l *Loader) staleOrFail(prev *Cache, staleMsg string, cause, noCache error) (Cache, error) {
	if prev.indexedRecords() > 0 {
		return *prev, &StaleMapError{
			cause:   cause,
			msg:     staleMsg,
			age:     max(time.Duration(0), l.now().Sub(prev.FetchedAt).Round(time.Second)),
			records: indexedRecordCount(prev.Records),
		}
	}
	return *prev, noCache
}

// refusal names the stale_reason of a mapread refusal, "" for a failure that
// judges no release (mapread.Refusal).
func refusal(err error) string {
	switch {
	case errors.Is(err, mapread.ErrProvenance):
		return "refresh provenance refused"
	case errors.Is(err, mapread.ErrRelease):
		return "refresh unexpected release answer"
	case errors.Is(err, mapread.ErrRedirect):
		return "refresh redirect refused"
	case errors.Is(err, mapread.ErrChecksum):
		return "refresh checksum mismatch"
	case errors.Is(err, mapread.ErrVersion):
		return "refresh unsupported schema version"
	case errors.Is(err, mapread.ErrNotDocument):
		return "refresh not an animap document"
	case errors.Is(err, mapread.ErrInvalid):
		return "refresh invalid document"
	case errors.Is(err, mapread.ErrTooLarge):
		return "refresh exceeded size cap"
	}
	return ""
}

// logSafeCause reduces an untrusted-input-derived parse error to log-safe text
// (single-line, control-stripped, capped at maxLoggedErrorBytes) WITHOUT
// discarding its wrap chain, so refusal can still recognize a sentinel on the
// value the caller passes it.
func logSafeCause(err error) error {
	return &sanitizedError{err: err, text: textsafe.SanitizeSingleLineBounded(err.Error(), maxLoggedErrorBytes)}
}

// sanitizedError renders pre-sanitized log-safe text while preserving the
// wrapped cause for errors.Is/As classification. Only Error() reaches a log
// boundary, so the untrusted original text stays out of the log stream.
type sanitizedError struct {
	err  error
	text string
}

func (e *sanitizedError) Error() string { return e.text }
func (e *sanitizedError) Unwrap() error { return e.err }

// refreshCache decides whether to reuse the cache or download the latest
// release, and returns the cache to persist.
func (l *Loader) refreshCache(ctx context.Context, prev *Cache) (Cache, error) {
	// Load(ctx, nil) is the natural representation of "no persisted cache"; an empty
	// Cache makes it take the ordinary initial-fetch route.
	if prev == nil {
		prev = &Cache{}
	}
	age := l.now().Sub(prev.FetchedAt)
	// age >= 0 rejects a future FetchedAt (clock skew or a corrupt state file): a
	// negative age is never fresh, forcing a check.
	usable := prev.indexedRecords() > 0
	current := usable && prev.Build == l.refresher.BuildID
	if age >= 0 && age < l.refresh && current {
		l.log.Debug("mapping: cache fresh, skipping fetch", "records", indexedRecordCount(prev.Records), "age", age.Round(time.Second))
		return *prev, nil
	}
	held, p, out, err := l.refreshHeld(ctx, heldOf(prev, current))
	switch out {
	case mapread.Unchanged:
		return l.reuseCachedRecords(prev), nil
	case mapread.Loaded:
		l.log.Info("mapping: refreshed", "tag", held.Tag, "records", len(p.records), "previous_records", prev.indexedRecords())
		return Cache{
			FetchedAt: l.now(), Tag: held.Tag, Build: l.refresher.BuildID, Records: p.records,
			Mappings: p.mappings, AniListMappings: p.aniListMappings,
		}, nil
	case mapread.StillRefused:
		return l.staleOrFail(prev, prev.RefusedReason, nil,
			fmt.Errorf("mapping: %s and no cache available", prev.RefusedReason))
	case mapread.Rejected:
		next, degraded := l.degradeFetch(prev, err)
		r := held.Refused.Reader
		next.RefusedTag, next.RefusedReason = held.Refused.Tag, failureReason(degraded)
		next.RefusedBy = Reader{Build: r.Build, Limits: r.Limits, Version: r.Version}
		return next, degraded
	default:
		return l.degradeFetch(prev, err)
	}
}

// heldOf is what prev holds for the refresher. A cache that is empty or read by
// another build holds no tag, so an unchanged latest release is not affirmed as
// a map with nothing to serve or with older rules; its refusal is still held, so a latest release this reader refused
// is not downloaded again.
func heldOf(prev *Cache, current bool) mapread.Held {
	var h mapread.Held
	if current {
		h.Tag = prev.Tag
	}
	if by := prev.RefusedBy; prev.RefusedTag != "" && by != (Reader{}) {
		h.Refused = &mapread.Refused{
			Tag:    prev.RefusedTag,
			Reader: mapread.Reader{Build: by.Build, Limits: by.Limits, Version: by.Version},
		}
	}
	return h
}

// refreshHeld runs one Refresh, as one background call on the loader's
// binding when it has one. A call the gate refuses is Failed.
func (l *Loader) refreshHeld(ctx context.Context, held mapread.Held) (next mapread.Held, p projection, out mapread.Outcome, err error) {
	if l.bind == nil {
		return l.refresher.Refresh(ctx, held)
	}
	next, out = held, mapread.Failed
	err = l.bind.Call(ctx, callgate.Background, func(ctx context.Context) error {
		var refreshErr error
		next, p, out, refreshErr = l.refresher.Refresh(ctx, held)
		return refreshErr
	})
	return next, p, out, err
}

// reuseCachedRecords keeps a usable cache whose tag is still the latest
// release, with a bumped timestamp. That affirms the cached map is current, so
// any refusal ends here.
func (l *Loader) reuseCachedRecords(prev *Cache) Cache {
	l.log.Debug("mapping: release unchanged, reusing cache", "records", indexedRecordCount(prev.Records), "tag", prev.Tag)
	refreshed := *prev
	refreshed.FetchedAt = l.now()
	refreshed.RefusedTag, refreshed.RefusedReason, refreshed.RefusedBy = "", "", Reader{}
	return refreshed
}

// reasonFetchFailed is the stale_reason of a refresh that failed without a
// mapread refusal: a transport failure, a truncated body, a status.
const reasonFetchFailed = "refresh failed"

// failureReason is err's stale_reason: a mapread refusal's own, else
// reasonFetchFailed.
func failureReason(err error) string {
	if reason := refusal(err); reason != "" {
		return reason
	}
	return reasonFetchFailed
}

// degradeFetch degrades a failed check, download or projection to the kept
// map under its fixed stale_reason. The cause carries text a server chose (a
// decode error naming a key), so it is made log-safe first.
func (l *Loader) degradeFetch(prev *Cache, err error) (Cache, error) {
	err = logSafeCause(err)
	reason := failureReason(err)
	return l.staleOrFail(prev, reason, err, fmt.Errorf("mapping: %s and no cache available: %w", reason, err))
}

// project is the refresher's Build: it reads a release mapread verified (its
// checksum, provenance, schema version and shape; animap's own publish check
// refuses a shrink its maintainer did not accept) as the Index serves it.
func (l *Loader) project(f *mapread.Fetched) (projection, error) {
	// A body past maxMapBytes is a PERSISTENT refresh refusal that never
	// self-heals, so warn while refreshes still succeed.
	if degradation.ApproachingLimit(f.Bytes, maxMapBytes) {
		l.log.Warn("mapping: animap body approaching the download size cap; a body past it refuses every refresh and freezes the map stale",
			"bytes", f.Bytes, "cap", maxMapBytes)
	}
	p, err := project(f.Document, maxAnimeEpisodes)
	if err != nil {
		return p, err
	}
	if degradation.ApproachingLimit(int64(p.animeEpisodes), maxAnimeEpisodes) {
		l.log.Warn("mapping: animap anime episodes approaching the projection cap; a document past it refuses every refresh and freezes the map stale",
			"episodes", p.animeEpisodes, "cap", maxAnimeEpisodes)
	}
	return p, nil
}

// maxLoggedErrorBytes bounds untrusted-input-derived parse-error text before
// it reaches a log emit boundary (the anilist sanitizeUpstreamMessage policy).
const maxLoggedErrorBytes = 200

// positiveInts returns in with non-positive entries dropped, matching the
// canonical TmdbMovies form, so an override record and an animap record agree
// on the exact TMDB keys downstream lookups use.
func positiveInts(in []int) []int {
	var out []int
	for _, v := range in {
		if v > 0 {
			out = append(out, v)
		}
	}
	return out
}
