// Package settings is what a person can change about seadex-scout: the sections, what is
// right in them and what a save brings about. The library keeps them.
package settings

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"sync/atomic"
	"time"

	"github.com/cplieger/go/core/sealed"
	"github.com/cplieger/go/sqlitestore"
	"github.com/cplieger/go/sqlitestore/settings"
	"github.com/cplieger/go/storewire/backupapi"
	"github.com/cplieger/go/storewire/settingsapi"
	"github.com/cplieger/seadex-scout/internal/tagfilter"
)

// The names of the sections.
const (
	SectionSonarr  = "sonarr"
	SectionRadarr  = "radarr"
	SectionIndexer = "indexer"
	SectionChecks  = "checks"
	SectionFilters = "filters"
	SectionDisplay = "display"
	SectionLog     = "log"
	SectionGeneral = "general"
	SectionBackups = "backups"
)

// ArrConnection is where Sonarr or Radarr is.
type ArrConnection struct {
	URL Address `json:"url"`
	// PublicURL is where a person's browser reaches it, empty for URL.
	PublicURL Address `json:"public_url"`
	Enabled   bool    `json:"enabled"`
}

// Indexer is where the Torznab feed gets its releases: Prowlarr's address of each tracker.
type Indexer struct {
	NyaaTorznabURL TorznabAddress `json:"nyaa_torznab_url"`
	ABTorznabURL   TorznabAddress `json:"ab_torznab_url"`
}

// Checks is when a quick check comes, and how long the finished ones stay.
type Checks struct {
	// QuickIntervalMinutes is the time between two quick checks unless TriggerOnly.
	QuickIntervalMinutes Minutes `json:"quick_interval_minutes"`
	// KeepDays is how long a finished check stays in the activity log.
	KeepDays Days `json:"keep_days"`
	// TriggerOnly makes no quick check but those that somebody starts.
	TriggerOnly bool `json:"trigger_only"`
}

// Filters is what counts, for every judgement.
type Filters struct {
	// ExcludeTags are SeaDex tags with the places their releases are left out of.
	ExcludeTags    map[Tag][]Surface `json:"exclude_tags"`
	ArrTagsInclude []ArrTag          `json:"arr_tags_include"`
	ArrTagsExclude []ArrTag          `json:"arr_tags_exclude"`
	// Ignore are the entries nobody wants to hear of, by AniList id.
	Ignore           Ignored `json:"ignore"`
	ExcludeRemux     bool    `json:"exclude_remux"`
	RequireDualAudio bool    `json:"require_dual_audio"`
	ExcludeSpecials  bool    `json:"exclude_specials"`
	AnimeBytes       bool    `json:"animebytes"`
}

// Display is how the pages look.
type Display struct {
	// Columns are those of the Library, none for the ones it comes with.
	Columns            []Column `json:"columns"`
	IncludeAltUpgrades bool     `json:"include_alt_upgrades"`
	ShortcutsOff       bool     `json:"shortcuts_off"`
}

// Log is what the app writes about itself.
type Log struct {
	Level LogLevel `json:"level"`
}

// Sections are the settings, a section for each button "Save".
type Sections struct {
	All            *settings.Settings
	Sonarr, Radarr *settings.Section[ArrConnection]
	Indexer        *settings.Section[Indexer]
	Checks         *settings.Section[Checks]
	Filters        *settings.Section[Filters]
	Display        *settings.Section[Display]
	Log            *settings.Section[Log]
	General        *settings.Section[settingsapi.GeneralSettings]
	Backups        *settings.Section[backupapi.Settings]

	held held
}

// held is what Hold kept of each section that a check or a page goes by, nil for none yet.
type held struct {
	sonarr, radarr atomic.Pointer[settings.Stored[ArrConnection]]
	indexer        atomic.Pointer[settings.Stored[Indexer]]
	filters        atomic.Pointer[settings.Stored[Filters]]
	display        atomic.Pointer[settings.Stored[Display]]
}

// New describes the sections, whose secrets keys seals; with nil none opens. It panics on
// a description that the library refuses, which is a mistake in this file.
func New(keys *sealed.Sealer) *Sections {
	keys = cmp.Or(keys, &sealed.Sealer{})
	arr := func(name string) *settings.Section[ArrConnection] {
		return &settings.Section[ArrConnection]{Name: name, Check: checkArr, Secrets: []settings.Secret{{Name: arrKey, For: []string{"url"}}}}
	}
	s := &Sections{
		Sonarr: arr(SectionSonarr), Radarr: arr(SectionRadarr),
		Indexer: &settings.Section[Indexer]{Name: SectionIndexer, Check: checkIndexer, Secrets: []settings.Secret{
			{Name: "prowlarr_key", For: []string{"nyaa_torznab_url", "ab_torznab_url"}},
			{Name: "ab_passkey", For: settings.Always}, // it goes only into links on the tracker's own site
		}},
		Checks: &settings.Section[Checks]{Name: SectionChecks, Check: checkChecks, Default: func() Checks { return Checks{QuickIntervalMinutes: 15, KeepDays: 90} }},
		Filters: &settings.Section[Filters]{Name: SectionFilters, Check: checkFilters, Default: func() Filters {
			return Filters{ExcludeTags: map[Tag][]Surface{}, ArrTagsInclude: []ArrTag{}, ArrTagsExclude: []ArrTag{}, Ignore: Ignored{}}
		}},
		Display: &settings.Section[Display]{Name: SectionDisplay, Default: func() Display { return Display{Columns: []Column{}} }},
		Log:     &settings.Section[Log]{Name: SectionLog, Local: true, Default: func() Log { return Log{Level: "info"} }},
		General: settingsapi.General(), Backups: backupapi.Section(),
	}
	var err error
	if s.All, err = settings.New("seadex-scout", keys, s.Sonarr, s.Radarr, s.Indexer, s.Checks, s.Filters, s.Display, s.Log, s.General, s.Backups); err != nil {
		panic(err)
	}
	return s
}

// Parts are the tables of the settings, for the file they are in.
func (s *Sections) Parts() []sqlitestore.Part {
	return []sqlitestore.Part{s.All.Part(), settingsapi.Part()}
}

// ErrInvalid is a stored section of which this version does not take something. What
// depends on it stops until a person has looked.
var ErrInvalid = errors.New("settings: this version does not take a stored value")

// Valid is the value of what Get answers, for the app's own use.
func Valid[T any](st settings.Stored[T], err error) (T, error) { //nolint:gocritic // the store gives it by value
	if err == nil && len(st.Invalid) > 0 {
		err = fmt.Errorf("%w: %q", ErrInvalid, st.Invalid[0].Path)
	}
	return st.Value, err
}

// Hold keeps what of the sections can be read now. While one cannot be, the app goes on by
// what was kept of it: FiltersInUse and its like. Call it with what is in force, never in a
// save, which can still be taken back.
func (s *Sections) Hold(ctx context.Context, q sqlitestore.Queryer) error {
	return errors.Join(
		hold(ctx, q, s.Sonarr, &s.held.sonarr), hold(ctx, q, s.Radarr, &s.held.radarr), hold(ctx, q, s.Indexer, &s.held.indexer),
		hold(ctx, q, s.Filters, &s.held.filters), hold(ctx, q, s.Display, &s.held.display),
	)
}

func hold[T any](ctx context.Context, q sqlitestore.Queryer, section *settings.Section[T], last *atomic.Pointer[settings.Stored[T]]) error {
	st, err := section.Get(ctx, q)
	if err == nil && len(st.Invalid) == 0 {
		last.Store(&st)
	}
	return err
}

func inUse[T any](ctx context.Context, q sqlitestore.Queryer, section *settings.Section[T], last *atomic.Pointer[settings.Stored[T]]) (settings.Stored[T], error) {
	st, err := section.Get(ctx, q)
	if was := last.Load(); err == nil && len(st.Invalid) > 0 && was != nil {
		return *was, nil
	}
	_, err = Valid(st, err)
	return st, err
}

// Values are what every section holds, by its name.
func (s *Sections) Values(ctx context.Context, q sqlitestore.Queryer) (map[string]any, error) {
	all := map[string]any{}
	return all, errors.Join(
		value(ctx, q, s.Sonarr, all), value(ctx, q, s.Radarr, all), value(ctx, q, s.Indexer, all), value(ctx, q, s.Checks, all), value(ctx, q, s.Filters, all),
		value(ctx, q, s.Display, all), value(ctx, q, s.Log, all), value(ctx, q, s.General, all), value(ctx, q, s.Backups, all),
	)
}

func value[T any](ctx context.Context, q sqlitestore.Queryer, section *settings.Section[T], all map[string]any) error {
	st, err := section.Get(ctx, q)
	all[section.Name] = st.Value
	return err
}

// FiltersInUse are the filters that count.
func (s *Sections) FiltersInUse(ctx context.Context, q sqlitestore.Queryer) (settings.Stored[Filters], error) {
	return inUse(ctx, q, s.Filters, &s.held.filters)
}

// IndexerInUse is where the feed gets its releases, as it counts.
func (s *Sections) IndexerInUse(ctx context.Context, q sqlitestore.Queryer) (settings.Stored[Indexer], error) {
	return inUse(ctx, q, s.Indexer, &s.held.indexer)
}

// DisplayInUse is how the pages look.
func (s *Sections) DisplayInUse(ctx context.Context, q sqlitestore.Queryer) (settings.Stored[Display], error) {
	return inUse(ctx, q, s.Display, &s.held.display)
}

// Connections are Sonarr and Radarr as one moment of the store has them.
type Connections struct {
	// SonarrTag and RadarrTag change with every save.
	SonarrTag, RadarrTag string
	Sonarr, Radarr       ArrConnection
}

// Tag changes with every save of one of the two.
func (c *Connections) Tag() string { return c.SonarrTag + " " + c.RadarrTag }

// Of is one of the two by its name, with its tag.
func (c *Connections) Of(arr string) (a *ArrConnection, tag string) {
	if arr == SectionRadarr {
		return &c.Radarr, c.RadarrTag
	}
	return &c.Sonarr, c.SonarrTag
}

// Enabled reports whether arr is turned on.
func (c *Connections) Enabled(arr string) bool {
	a, _ := c.Of(arr)
	return a.Enabled
}

// Connections are both as they count.
func (s *Sections) Connections(ctx context.Context, q sqlitestore.Queryer) (Connections, error) {
	sonarr, err1 := inUse(ctx, q, s.Sonarr, &s.held.sonarr)
	radarr, err2 := inUse(ctx, q, s.Radarr, &s.held.radarr)
	return Connections{Sonarr: sonarr.Value, Radarr: radarr.Value, SonarrTag: sonarr.Tag, RadarrTag: radarr.Tag}, errors.Join(err1, err2)
}

// Interval is the time between two quick checks, and false while they come only when
// somebody starts one.
func (c *Checks) Interval() (time.Duration, bool) {
	return time.Duration(c.QuickIntervalMinutes) * time.Minute, !c.TriggerOnly
}

// Kept is how long a finished check stays.
func (c *Checks) Kept() time.Duration { return time.Duration(c.KeepDays) * 24 * time.Hour }

// TagFilter is ExcludeTags as every judgement asks it.
func (f *Filters) TagFilter() tagfilter.Filter {
	by := make(map[string][]tagfilter.Surface, len(f.ExcludeTags))
	for tag, names := range f.ExcludeTags {
		for _, name := range names {
			if s, ok := tagfilter.ParseSurface(string(name)); ok {
				by[string(tag)] = append(by[string(tag)], s)
			}
		}
	}
	return tagfilter.New(by)
}

// IgnoreSet is Ignore as a set.
func (f *Filters) IgnoreSet() map[int]struct{} {
	out := make(map[int]struct{}, len(f.Ignore))
	for _, id := range f.Ignore {
		out[int(id)] = struct{}{}
	}
	return out
}

// SetIgnored puts id into the ignore list, or takes it out.
func (f *Filters) SetIgnored(id int, ignored bool) {
	had := slices.Contains(f.Ignore, AniListID(id))
	switch {
	case ignored && !had:
		f.Ignore = append(f.Ignore, AniListID(id))
	case !ignored:
		f.Ignore = slices.DeleteFunc(f.Ignore, func(x AniListID) bool { return x == AniListID(id) })
	}
}

// Trackers names those that ix has an address for, so the feed is served while there is one.
func (ix *Indexer) Trackers() (all []string) {
	if ix.ABTorznabURL != "" {
		all = append(all, "ab")
	}
	if ix.NyaaTorznabURL != "" {
		all = append(all, "nyaa")
	}
	return all
}

// Configured reports whether the feed is served.
func (ix *Indexer) Configured() bool { return len(ix.Trackers()) > 0 }

// Slog is the level for the log.
func (l *Log) Slog() slog.Level {
	level := slog.LevelInfo
	_ = level.UnmarshalText([]byte(l.Level)) // the type takes no other word, and info stands for one of a later version
	return level
}

// Strings are the texts of a list.
func Strings[S ~string](list []S) []string {
	out := make([]string, len(list))
	for i, s := range list {
		out[i] = string(s)
	}
	return out
}
