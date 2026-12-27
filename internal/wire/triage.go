package wire

import (
	"errors"
	"strings"

	"github.com/cplieger/go/jsonx"
)

// DismissalParams is a dismissal route's path: the copy it names.
type DismissalParams struct {
	Arr  Arr  `json:"arr"`
	ALID ALID `json:"al_id"`
}

// ReleaseKey is a copy's release_key in a body: the digest of the releases
// SeaDex recommends for it.
type ReleaseKey string

// Bytes bounds a ReleaseKey for the generated decoder and the binder.
func (ReleaseKey) Bytes() (lo, hi int) { return 32, 32 }

// UnmarshalText accepts only the one form of a ReleaseKey: 32 lowercase
// hexadecimal characters.
func (k *ReleaseKey) UnmarshalText(text []byte) error {
	if len(text) != 32 || strings.Trim(string(text), "0123456789abcdef") != "" {
		return errors.New("a release key is 32 lowercase hexadecimal characters")
	}
	*k = ReleaseKey(text)
	return nil
}

// Refusal is the field code the binder answers for a ReleaseKey it refuses.
func (ReleaseKey) Refusal() string { return string(CodeBadReleaseKey) }

// DismissalSet is PUT /api/v1/triage/dismissals/{al_id}/{arr}'s body: the copy's
// release_key as the screen showed it.
type DismissalSet struct {
	ReleaseKey ReleaseKey `json:"release_key"`
}

// DismissalItem is one copy of a bulk dismiss.
type DismissalItem struct {
	ReleaseKey ReleaseKey `json:"release_key"`
	Arr        Arr        `json:"arr"`
	ALID       ALID       `json:"al_id"`
}

// DismissalItems are a bulk dismiss's copies.
type DismissalItems []DismissalItem

// Count bounds a bulk dismiss for the generated decoder and the binder.
func (DismissalItems) Count() (lo, hi int) { return 1, 500 }

// DismissalBulkSet is POST /api/v1/triage/dismissals's body, each copy listed
// once.
type DismissalBulkSet struct {
	Items DismissalItems `json:"items"`
}

// RestoreItem is one copy of a bulk Show again.
type RestoreItem struct {
	Arr  Arr  `json:"arr"`
	ALID ALID `json:"al_id"`
}

// RestoreItems are a bulk Show again's copies.
type RestoreItems []RestoreItem

// Count bounds a bulk Show again for the generated decoder and the binder.
func (RestoreItems) Count() (lo, hi int) { return 1, 500 }

// DismissalBulkClear is POST /api/v1/triage/dismissals/restore's body, each
// copy listed once.
type DismissalBulkClear struct {
	Items RestoreItems `json:"items"`
}

// DismissalOutcome is what a bulk write did to one copy.
type DismissalOutcome string

// DismissalOutcome values.
const (
	OutcomeDismissed        DismissalOutcome = "dismissed"
	OutcomeRestored         DismissalOutcome = "restored"
	OutcomeChanged          DismissalOutcome = "changed"
	OutcomeNothingToDismiss DismissalOutcome = "nothing_to_dismiss"
	OutcomeNotFound         DismissalOutcome = "not_found"
)

// Values lists the DismissalOutcome members in wire order.
func (DismissalOutcome) Values() []string {
	return []string{
		string(OutcomeDismissed),
		string(OutcomeRestored),
		string(OutcomeChanged),
		string(OutcomeNothingToDismiss),
		string(OutcomeNotFound),
	}
}

// DismissalResult is one copy's outcome in a bulk answer.
type DismissalResult struct {
	Arr     Arr              `json:"arr"`
	Outcome DismissalOutcome `json:"outcome"`
	ALID    ALID             `json:"al_id"`
}

// DismissalBulkResult answers a bulk dismiss or Show again, every item's
// outcome in body order from one transaction. Skipped counts the items whose
// outcome is neither dismissed nor restored.
type DismissalBulkResult struct {
	Items   []DismissalResult `json:"items"`
	Skipped Count             `json:"skipped"`
}

// StoreSeq is a store counter: a change sequence value, the store's
// revision or its feed generation.
type StoreSeq int64

// Range bounds a StoreSeq for the generated decoder and the server's binder.
func (StoreSeq) Range() (lo, hi int64) { return 0, jsonx.MaxSafeInteger }

// LastSeenSet is PUT /api/v1/me/last-seen's body: the tab's view cursor.
type LastSeenSet struct {
	Seq StoreSeq `json:"seq"`
}

// LastSeenUndo is POST /api/v1/me/last-seen/undo's body: the seq this tab's
// mark set.
type LastSeenUndo struct {
	UndoOf StoreSeq `json:"undo_of"`
}

// IgnoreSaved answers an ignore or unignore: the Filters part's version
// after it, and how many copies its re-judge changed.
type IgnoreSaved struct {
	Version RowVersion `json:"version"`
	Changed Count      `json:"changed"`
}
