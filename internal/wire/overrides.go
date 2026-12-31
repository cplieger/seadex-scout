package wire

import (
	"encoding/json"
	"time"
)

// Overrides is GET /api/overrides' answer: every override, by AniList id.
type Overrides struct {
	Overrides []OverrideRow `json:"overrides"`
	Envelope
}

// OverrideRow is one AniList id's saved override and the tag a save or
// removal of it sends in If-Match.
type OverrideRow struct {
	Tag      string   `json:"tag"`
	Override Override `json:"override"`
	ALID     ALID     `json:"al_id"`
}

// OverrideBody is an override save's or preview's body: one record in the
// overrides.json shape, which the mapping rules judge.
type OverrideBody struct {
	Record json.RawMessage `json:"record"`
}

// OverrideSaved is PUT /api/overrides/{al_id}'s answer: the override's new
// version, tag and saved-at time, the copies its re-judge changed, and seq,
// the state_seq they carry (0 when it judged nothing). Both are absent in the
// answer to a save that was on the disk already. Unmapped is the entry when the
// saved record names no series and no film, so that nothing in an arr is its copy.
type OverrideSaved struct {
	SavedAt  time.Time  `json:"saved_at"`
	Unmapped []ALID     `json:"unmapped,omitempty"`
	Changed  *Count     `json:"changed,omitempty"`
	Seq      *StoreSeq  `json:"seq,omitempty"`
	Tag      string     `json:"tag"`
	Version  RowVersion `json:"version"`
}

// OverridePreview is POST /api/overrides/{al_id}/preview's answer: each of
// the entry's copies whose judgement the draft changes, by arr; none when
// the draft changes nothing. Tag is the If-Match a save of the draft sends,
// which for an entry that is in no library no other read says. Unmapped is as in
// OverrideSaved.
type OverridePreview struct {
	Tag      string        `json:"tag"`
	Unmapped []ALID        `json:"unmapped,omitempty"`
	Copies   []CopyPreview `json:"copies"`
}

// CopyPreview is one copy's judgement now and under the draft. Before is
// absent for a copy only the draft makes, After for one the draft takes
// away.
type CopyPreview struct {
	Before *CopyJudgement `json:"before,omitempty"`
	After  *CopyJudgement `json:"after,omitempty"`
	Arr    Arr            `json:"arr"`
}

// CopyJudgement is the part of a copy's judgement a mapping override moves:
// the arr item it matched, its scope, its verdict and action, and the
// gates on it, as Copy carries them.
type CopyJudgement struct {
	Shape        CopyShape    `json:"shape"`
	HiddenReason HiddenReason `json:"hidden_reason,omitzero"`
	Verdict      Verdict      `json:"verdict,omitzero"`
	Action       Action       `json:"action,omitzero"`
	PlaceCause   PlaceCause   `json:"place_cause,omitzero"`
	MatchedBy    MatchedBy    `json:"matched_by,omitzero"`
	Withheld     string       `json:"withheld,omitzero"`
	Scope        CopyScope    `json:"scope"`
	Item         SafeInt      `json:"item"`
}

// OverridesImport is POST /api/overrides/import's body: an overrides.json
// file, whether it replaces every override rather than merging by AniList
// id, and whether to answer its counts without writing.
type OverridesImport struct {
	Overrides json.RawMessage `json:"overrides"`
	Replace   bool            `json:"replace"`
	DryRun    bool            `json:"dry_run"`
}

// OverridesImported is an import's counts of records added, updated,
// unchanged and removed, with the copies its re-judge changed and the
// state_seq they carry (0 for a dry run or an import that changed nothing).
// Unmapped are the entries whose record in the file names no series and no film.
type OverridesImported struct {
	Unmapped  []ALID   `json:"unmapped,omitempty"`
	Added     Count    `json:"added"`
	Updated   Count    `json:"updated"`
	Unchanged Count    `json:"unchanged"`
	Removed   Count    `json:"removed"`
	Changed   Count    `json:"changed"`
	Seq       StoreSeq `json:"seq"`
}
