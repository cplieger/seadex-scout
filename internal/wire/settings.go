package wire

import "time"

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
	Security    *SecuritySettings      `json:"security,omitempty"`
	Part        string                 `json:"part"`
	Tag         string                 `json:"tag"`
	Version     RowVersion             `json:"version"`
}

// Settings is GET /api/v1/settings/{part}'s answer.
type Settings struct {
	PartSettings
	Envelope
}

// SettingsSaved answers a settings save: the part as GET
// /api/v1/settings/{part} then answers it, and on a save that re-judged, how
// many copies changed and the seq those copies carry as their state_seq.
type SettingsSaved struct {
	Changed *Count    `json:"changed,omitempty"`
	Seq     *StoreSeq `json:"seq,omitempty"`
	PartSettings
}

// SettingsSave is PUT /api/v1/settings/{part}'s body: the whole part the path
// names, in the field of that name, and no other field.
type SettingsSave struct {
	Connections *ConnectionsSave `json:"connections,omitempty"`
	Checks      *ChecksSettings  `json:"checks,omitempty"`
	Filters     *FiltersSettings `json:"filters,omitempty"`
	Indexer     *IndexerSave     `json:"indexer,omitempty"`
	Security    *SecuritySave    `json:"security,omitempty"`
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
	APIKey    *string `json:"api_key,omitempty"`
	URL       string  `json:"url"`
	PublicURL string  `json:"public_url"`
	Enabled   bool    `json:"enabled"`
}

// IndexerSave is the Indexer part as a save sends it, with its write-only
// secrets as ConnectionsSave's.
type IndexerSave struct {
	ProwlarrKey     *string          `json:"prowlarr_key,omitempty"`
	ABPasskey       *string          `json:"ab_passkey,omitempty"`
	NyaaTorznabURL  string           `json:"nyaa_torznab_url"`
	ABTorznabURL    string           `json:"ab_torznab_url"`
	ExpectedCallers []ExpectedCaller `json:"expected_callers"`
	Clear           []string         `json:"clear,omitempty"`
}

// SecuritySave is the Security part as a save sends it. ConfirmRPIDMove
// consents to ending the passkeys registered under the relying party the
// stored public URL gives; it is never stored.
type SecuritySave struct {
	// Clear lists the secret paths to clear ("oidc.client_secret").
	Clear                  []string `json:"clear,omitempty"`
	PublicURL              string   `json:"public_url"`
	OIDC                   OIDCSave `json:"oidc"`
	SessionIdleMinutes     SafeInt  `json:"session_idle_minutes"`
	SessionAbsoluteMinutes SafeInt  `json:"session_absolute_minutes"`
	RequireSecondFactor    bool     `json:"require_second_factor"`
	ConfirmRPIDMove        bool     `json:"confirm_rp_id_move,omitempty"`
}

// OIDCSave is the single sign-on provider as a save sends it; its client
// secret is write-only, as ConnectionsSave's keys.
type OIDCSave struct {
	ClientSecret *string `json:"client_secret,omitempty"`
	Issuer       string  `json:"issuer"`
	ClientID     string  `json:"client_id"`
	Label        string  `json:"label"`
	// MultiFactorClaim is the ID-token claim, amr or acr, whose
	// MultiFactorValues prove a multi-factor sign-in at the provider; ""
	// names none.
	MultiFactorClaim  string   `json:"multi_factor_claim"`
	MultiFactorValues []string `json:"multi_factor_values"`
	Enabled           bool     `json:"enabled"`
}

// LogLevelSet is PUT /api/v1/log-level's body.
type LogLevelSet struct {
	Level LogLevel `json:"level"`
}

// StoreVerify answers POST /api/v1/store/verify: each table, index or counter
// whose stored state differs from a rescan of its rows, none on a sound
// store. The verify repairs nothing.
type StoreVerify struct {
	Mismatches []StoreMismatch `json:"mismatches"`
}

// StoreMismatch is one mismatch, named namespace.name: Undecodable counts a
// table's rows that do not decode, Missing and Extra an index's entries, and
// a counter whose total differs counts one of each.
type StoreMismatch struct {
	Name        string `json:"name"`
	Missing     Count  `json:"missing"`
	Extra       Count  `json:"extra"`
	Undecodable Count  `json:"undecodable"`
}

// SecretEntry is one stored secret's state and, in a save's answer, what
// the save did to it.
type SecretEntry struct {
	State  SecretState  `json:"state"`
	Change SecretChange `json:"change,omitzero"`
}

// EnvSecret is SEADEX_SCOUT_FEED_KEY's state: the variable it is read from,
// whether a value is set and, once set, the channel it came from.
type EnvSecret struct {
	Env    string       `json:"env"`
	State  SecretState  `json:"state"`
	Source SecretSource `json:"source,omitzero"`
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

// IndexerSettings is the Torznab feed's part with SEADEX_SCOUT_FEED_KEY's
// state; its stored secrets' states are in the part's secrets.
type IndexerSettings struct {
	FeedKey         EnvSecret        `json:"feed_key"`
	NyaaTorznabURL  string           `json:"nyaa_torznab_url"`
	ABTorznabURL    string           `json:"ab_torznab_url"`
	ExpectedCallers []ExpectedCaller `json:"expected_callers"`
}

// ExpectedCaller is one arr's expected read of the feed: by its route, with
// a stored feed key (KeyID) or SEADEX_SCOUT_FEED_KEY's (EnvKey).
type ExpectedCaller struct {
	Arr    Arr        `json:"arr"`
	Route  string     `json:"route"`
	KeyID  FeedKeyRef `json:"key_id,omitzero"`
	EnvKey bool       `json:"env_key"`
}

// SecuritySettings is the sign-in and exposure part.
type SecuritySettings struct {
	PublicURL string `json:"public_url"`
	// OIDCError is the OIDC provider's refusal of the published
	// configuration, "" while none; it is derived and never stored.
	OIDCError string `json:"oidc_error"`
	// OIDCHeld is why access holds single sign-on off under these
	// settings, absent while it does not; it is derived and never stored.
	OIDCHeld               OIDCHeld     `json:"oidc_held,omitempty"`
	OIDC                   OIDCSettings `json:"oidc"`
	SessionIdleMinutes     SafeInt      `json:"session_idle_minutes"`
	SessionAbsoluteMinutes SafeInt      `json:"session_absolute_minutes"`
	// RequireSecondFactor is the one switch asking every account for a
	// second factor at sign-in.
	RequireSecondFactor bool `json:"require_second_factor"`
}

// OIDCSettings is the single sign-on provider; its client secret's state
// is in the part's secrets.
type OIDCSettings struct {
	Issuer            string   `json:"issuer"`
	ClientID          string   `json:"client_id"`
	Label             string   `json:"label"`
	MultiFactorClaim  string   `json:"multi_factor_claim"`
	MultiFactorValues []string `json:"multi_factor_values"`
	Enabled           bool     `json:"enabled"`
}
