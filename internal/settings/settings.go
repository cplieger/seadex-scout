// Package settings owns the store's user.settings table: one typed row per
// settings part, each with the version every save raises and its saved-at
// time, validated on save into values the rest of the app reads as given.
package settings

import (
	"reflect"
	"slices"
	"time"

	"github.com/cplieger/seadex-scout/internal/store"
	"github.com/cplieger/seadex-scout/internal/tagfilter"
)

// PartName names one settings part; it is the part's row key.
type PartName string

// The settings parts.
const (
	PartConnections PartName = "connections"
	PartChecks      PartName = "checks"
	PartFilters     PartName = "filters"
	PartDisplay     PartName = "display"
	PartIndexer     PartName = "indexer"
	PartSecurity    PartName = "security"
)

// Parts lists every part in settings-screen order.
func Parts() []PartName {
	return []PartName{PartConnections, PartChecks, PartFilters, PartDisplay, PartIndexer, PartSecurity}
}

// ParsePart resolves a part's name.
func ParsePart(name string) (PartName, bool) {
	p := PartName(name)
	return p, slices.Contains(Parts(), p)
}

// Part is one part's value. The six part types implement it.
type Part interface {
	PartName() PartName
	normalize(errs *fieldErrors)
}

// Arr is one arr's connection.
type Arr struct {
	URL       string `json:"url,omitempty" settings:"url"`
	PublicURL string `json:"public_url,omitempty" settings:"url"`
	Enabled   bool   `json:"enabled,omitempty"`
}

// Connections is the Sonarr and Radarr connections part.
type Connections struct {
	Sonarr Arr `json:"sonarr,omitzero"`
	Radarr Arr `json:"radarr,omitzero"`
}

// Enabled reports whether arr ("sonarr" or "radarr") is turned on.
func (c *Connections) Enabled(arr string) bool {
	switch arr {
	case "sonarr":
		return c.Sonarr.Enabled
	case "radarr":
		return c.Radarr.Enabled
	}
	return false
}

// Checks is the quick-check cadence part.
type Checks struct {
	// QuickIntervalMinutes is the quick check's interval while TriggerOnly
	// is false.
	QuickIntervalMinutes int `json:"quick_interval_minutes,omitempty"`
	// CadenceChangedAt is the commit time of the last save that changed the
	// cadence, zero until one does. Apply sets it; a caller's value is
	// replaced.
	CadenceChangedAt store.Millis `json:"cadence_changed_at,omitempty"`
	TriggerOnly      bool         `json:"trigger_only,omitempty"`
}

// Filters is the judgement policy part.
type Filters struct {
	// ExcludeTags maps a SeaDex tag, in tagfilter.Canonical form, to the
	// surfaces it excludes releases from.
	ExcludeTags      map[string][]string `json:"exclude_tags,omitempty" settings:"text"`
	ArrTagsInclude   []string            `json:"arr_tags_include,omitempty" settings:"text"`
	ArrTagsExclude   []string            `json:"arr_tags_exclude,omitempty" settings:"text"`
	Ignore           []int               `json:"ignore,omitempty"`
	ExcludeRemux     bool                `json:"exclude_remux,omitempty"`
	RequireDualAudio bool                `json:"require_dual_audio,omitempty"`
	ExcludeSpecials  bool                `json:"exclude_specials,omitempty"`
	AnimeBytes       bool                `json:"animebytes,omitempty"`
}

// Display is the owner's display part.
type Display struct {
	Columns            []string `json:"columns,omitempty" settings:"text"`
	IncludeAltUpgrades bool     `json:"include_alt_upgrades,omitempty"`
	ShortcutsOff       bool     `json:"shortcuts_off,omitempty"`
}

// The routes an expected caller reads the feed by.
const (
	RouteDirect   = "direct"
	RouteProwlarr = "prowlarr"
)

// NamesTag reports whether ExcludeTags names tag, a tagfilter.Canonical
// tag, on any surface.
func (f *Filters) NamesTag(tag string) bool {
	_, ok := f.ExcludeTags[tag]
	return ok
}

// TagFilter is ExcludeTags as the one policy every surface asks.
func (f *Filters) TagFilter() tagfilter.Filter {
	if len(f.ExcludeTags) == 0 {
		return tagfilter.Filter{}
	}
	bySurface := make(map[string][]tagfilter.Surface, len(f.ExcludeTags))
	for tag, names := range f.ExcludeTags {
		for _, name := range names {
			if s, ok := tagfilter.ParseSurface(name); ok {
				bySurface[tag] = append(bySurface[tag], s)
			}
		}
	}
	return tagfilter.New(bySurface)
}

// IgnoreSet is Ignore as a set; nil when the list is empty.
func (f *Filters) IgnoreSet() map[int]struct{} {
	if len(f.Ignore) == 0 {
		return nil
	}
	out := make(map[int]struct{}, len(f.Ignore))
	for _, id := range f.Ignore {
		out[id] = struct{}{}
	}
	return out
}

// ExpectedCaller is one arr's expected read of the feed.
type ExpectedCaller struct {
	Arr   string `json:"arr"`
	Route string `json:"route"`
	// KeyID names a stored feed key; EnvKey names SEADEX_SCOUT_FEED_KEY's
	// instead. Exactly one is set.
	KeyID  uint64 `json:"key_id,omitempty"`
	EnvKey bool   `json:"env_key,omitempty"`
	// RecordedAt is set by Apply, not by the caller.
	RecordedAt store.Millis `json:"recorded_at,omitempty"`
}

// Indexer is the Torznab feed's part.
type Indexer struct {
	NyaaTorznabURL  string           `json:"nyaa_torznab_url,omitempty" settings:"url"`
	ABTorznabURL    string           `json:"ab_torznab_url,omitempty" settings:"url"`
	ExpectedCallers []ExpectedCaller `json:"expected_callers,omitempty" settings:"text"`
}

// Configured reports whether ix names a Prowlarr Torznab URL, so the Torznab
// feed is served.
func (ix *Indexer) Configured() bool {
	return ix.NyaaTorznabURL != "" || ix.ABTorznabURL != ""
}

// Trackers names the trackers ix sets a Prowlarr Torznab URL for, "ab"
// then "nyaa".
func (ix *Indexer) Trackers() []string {
	var out []string
	if ix.ABTorznabURL != "" {
		out = append(out, "ab")
	}
	if ix.NyaaTorznabURL != "" {
		out = append(out, "nyaa")
	}
	return out
}

// OIDC is the single sign-on provider.
type OIDC struct {
	Issuer   string `json:"issuer,omitempty" settings:"url"`
	ClientID string `json:"client_id,omitempty" settings:"text"`
	Label    string `json:"label,omitempty" settings:"text"`
	// MultiFactorClaim names the ID-token claim ("amr" or "acr") whose
	// MultiFactorValues prove a second factor at the provider; empty names
	// none, which holds single sign-on off while a second factor is required.
	MultiFactorClaim  string   `json:"multi_factor_claim,omitempty" settings:"text"`
	MultiFactorValues []string `json:"multi_factor_values,omitempty" settings:"text"`
	Enabled           bool     `json:"enabled,omitempty"`
}

// Security is the sign-in and exposure part.
type Security struct {
	PublicURL              string `json:"public_url,omitempty" settings:"url"`
	OIDC                   OIDC   `json:"oidc,omitzero"`
	SessionIdleMinutes     int    `json:"session_idle_minutes,omitempty"`
	SessionAbsoluteMinutes int    `json:"session_absolute_minutes,omitempty"`
	// SecondFactorOff is negative so a part that omits it, the default,
	// requires a second factor.
	SecondFactorOff bool `json:"second_factor_off,omitempty"`
}

// PartName implements Part.
func (*Connections) PartName() PartName { return PartConnections }

// PartName implements Part.
func (*Checks) PartName() PartName { return PartChecks }

// PartName implements Part.
func (*Filters) PartName() PartName { return PartFilters }

// PartName implements Part.
func (*Display) PartName() PartName { return PartDisplay }

// PartName implements Part.
func (*Indexer) PartName() PartName { return PartIndexer }

// PartName implements Part.
func (*Security) PartName() PartName { return PartSecurity }

var (
	_ Part = (*Connections)(nil)
	_ Part = (*Checks)(nil)
	_ Part = (*Filters)(nil)
	_ Part = (*Display)(nil)
	_ Part = (*Indexer)(nil)
	_ Part = (*Security)(nil)
)

// partTypes are the part schemas, in Parts order.
var partTypes = []reflect.Type{
	reflect.TypeFor[Connections](), reflect.TypeFor[Checks](), reflect.TypeFor[Filters](),
	reflect.TypeFor[Display](), reflect.TypeFor[Indexer](), reflect.TypeFor[Security](),
}

// The field kinds a string-holding field of a part declares in its
// settings tag: how the saved line renders it and whether it may hold where
// a secret is sent.
const (
	kindText = "text"
	kindURL  = "url"
)

// secretTargetPaths returns the path ("part.field.sub") of every field
// holding where a stored secret is sent, sorted.
func secretTargetPaths() []string {
	var out []string
	for _, s := range secretFields {
		for _, t := range s.targets {
			out = append(out, string(s.part)+"."+t)
		}
	}
	slices.Sort(out)
	return slices.Compact(out)
}

// DefaultQuickInterval is the quick check's interval until the owner sets
// one.
const DefaultQuickInterval = 15 * time.Minute

// ChangedAt is CadenceChangedAt as a time, zero while the cadence never
// changed.
func (c *Checks) ChangedAt() time.Time {
	if c.CadenceChangedAt == 0 {
		return time.Time{}
	}
	return c.CadenceChangedAt.Time()
}

// Interval reports the quick-check interval, and false while quick checks
// come only when triggered.
func (c *Checks) Interval() (time.Duration, bool) {
	if c.TriggerOnly {
		return 0, false
	}
	if c.QuickIntervalMinutes <= 0 {
		return DefaultQuickInterval, true
	}
	return time.Duration(c.QuickIntervalMinutes) * time.Minute, true
}
