package wire

import (
	"time"

	"github.com/cplieger/go/httpwire"
)

// PartSettings is one settings part: its version, the tag a save of it
// sends in If-Match, and when it was saved, absent while it holds its
// defaults. Exactly the field named by Part is set. Secrets holds the
// part's stored secrets by field path ("sonarr.api_key"), each as its
// state and, in a save's answer, what the save did to it; absent for a part
// with none. No secret's value ever crosses.
type PartSettings struct {
	SavedAt     *time.Time             `json:"saved_at,omitempty"`
	Secrets     map[string]SecretEntry `json:"secrets,omitempty"`
	Connections *ConnectionsSettings   `json:"connections,omitempty"`
	Checks      *ChecksSettings        `json:"checks,omitempty"`
	Filters     *FiltersSettings       `json:"filters,omitempty"`
	Display     *DisplaySettings       `json:"display,omitempty"`
	Indexer     *IndexerSettings       `json:"indexer,omitempty"`
	Part        string                 `json:"part"`
	Tag         string                 `json:"tag"`
	Version     RowVersion             `json:"version"`
}

// Settings is GET /api/settings/{part}'s answer.
type Settings struct {
	PartSettings
	Envelope
}

// SettingsSaved answers a settings save: the part as GET
// /api/settings/{part} then answers it, and on a save that re-judged, how
// many copies changed and the seq those copies carry as their state_seq.
type SettingsSaved struct {
	Changed *Count    `json:"changed,omitempty"`
	Seq     *StoreSeq `json:"seq,omitempty"`
	PartSettings
}

// SettingsSave is PUT /api/settings/{part}'s body: the whole part the path
// names, in the field of that name, and no other field.
type SettingsSave struct {
	Connections *ConnectionsSave `json:"connections,omitempty"`
	Checks      *ChecksSettings  `json:"checks,omitempty"`
	Filters     *FiltersSettings `json:"filters,omitempty"`
	Indexer     *IndexerSave     `json:"indexer,omitempty"`
}

// ConnectionsSave is the Connections part as a save sends it. Each API key
// is write-only: absent keeps the stored key, a value replaces it, and Clear
// lists the paths ("sonarr.api_key") to clear.
type ConnectionsSave struct {
	Sonarr ArrConnectionSave `json:"sonarr"`
	Radarr ArrConnectionSave `json:"radarr"`
	Clear  []string          `json:"clear,omitempty"`
}

// ArrConnectionSave is one arr's connection as a save sends it.
type ArrConnectionSave struct {
	APIKey    *httpwire.Secret `json:"api_key,omitempty"`
	URL       string           `json:"url"`
	PublicURL string           `json:"public_url"`
	Enabled   bool             `json:"enabled"`
}

// IndexerSave is the Indexer part as a save sends it, with its write-only
// secrets as ConnectionsSave's.
type IndexerSave struct {
	ProwlarrKey    *httpwire.Secret `json:"prowlarr_key,omitempty"`
	ABPasskey      *httpwire.Secret `json:"ab_passkey,omitempty"`
	NyaaTorznabURL string           `json:"nyaa_torznab_url"`
	ABTorznabURL   string           `json:"ab_torznab_url"`
	Clear          []string         `json:"clear,omitempty"`
}

// LogLevelSet is POST /api/log-level/set's body.
type LogLevelSet struct {
	Level LogLevel `json:"level"`
}

// StoreVerify answers POST /api/store/verify: each fault a read of the
// whole store found, none in a sound one. The check repairs nothing.
type StoreVerify struct {
	Faults []string `json:"faults"`
}

// SecretEntry is one stored secret's state and, in a save's answer, what
// the save did to it.
type SecretEntry struct {
	State  SecretState  `json:"state"`
	Change SecretChange `json:"change,omitzero"`
}

// ConnectionsSettings is the Sonarr and Radarr connections part.
type ConnectionsSettings struct {
	Sonarr ArrConnection `json:"sonarr"`
	Radarr ArrConnection `json:"radarr"`
}

// ArrConnection is one arr's connection; its API key's state is in the
// part's secrets.
type ArrConnection struct {
	URL       string `json:"url"`
	PublicURL string `json:"public_url"`
	Enabled   bool   `json:"enabled"`
}

// ChecksSettings is the quick-check cadence part.
type ChecksSettings struct {
	QuickIntervalMinutes SafeInt `json:"quick_interval_minutes"`
	TriggerOnly          bool    `json:"trigger_only"`
}

// FiltersSettings is the judgement policy part. ExcludeTags maps a SeaDex
// tag to the surfaces it excludes releases from.
type FiltersSettings struct {
	ExcludeTags      map[string][]string `json:"exclude_tags"`
	ArrTagsInclude   []string            `json:"arr_tags_include"`
	ArrTagsExclude   []string            `json:"arr_tags_exclude"`
	Ignore           []SafeInt           `json:"ignore"`
	ExcludeRemux     bool                `json:"exclude_remux"`
	RequireDualAudio bool                `json:"require_dual_audio"`
	ExcludeSpecials  bool                `json:"exclude_specials"`
	AnimeBytes       bool                `json:"animebytes"`
}

// DisplaySettings is the owner's display part.
type DisplaySettings struct {
	Columns            []string `json:"columns"`
	IncludeAltUpgrades bool     `json:"include_alt_upgrades"`
	ShortcutsOff       bool     `json:"shortcuts_off"`
}

// IndexerSettings is the Torznab feed's part; its secrets' states are in the
// part's secrets.
type IndexerSettings struct {
	NyaaTorznabURL string `json:"nyaa_torznab_url"`
	ABTorznabURL   string `json:"ab_torznab_url"`
}
