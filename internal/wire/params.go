package wire

import (
	"github.com/cplieger/go/httpwire"
)

// ALID is an AniList anime id in a path. AniList's GraphQL Int is a signed
// 32-bit integer and its ids start at 1.
type ALID int64

// Range bounds an ALID for the generated decoder and the server's binder.
func (ALID) Range() (lo, hi int64) { return 1, 2147483647 }

// SettingsPart is a settings part's name in a path. It bounds only the
// text; which names are parts is internal/settings' decision.
type SettingsPart string

// Bytes bounds a SettingsPart for the generated decoder and the binder.
func (SettingsPart) Bytes() (lo, hi int) { return 1, 16 }

// ComponentID is a health component's id in a path, as GET /api/v1/health
// answers it; which ids exist is the configuration's.
type ComponentID string

// Bytes bounds a ComponentID for the generated decoder and the binder.
func (ComponentID) Bytes() (lo, hi int) { return 1, 256 }

// EntryParams is an entry route's path.
type EntryParams struct {
	ALID ALID `json:"al_id"`
}

// ComponentParams is GET /api/v1/health/{component}'s path.
type ComponentParams struct {
	Component ComponentID `json:"component"`
}

// SettingsParams is GET /api/v1/settings/{part}'s path.
type SettingsParams struct {
	Part SettingsPart `json:"part"`
}

// ActivityKinds is GET /api/v1/activity's kind filter, one kind= per kind.
type ActivityKinds []ActivityFilter

// Count bounds an ActivityKinds for the generated decoder and the binder.
func (ActivityKinds) Count() (lo, hi int) { return 1, 3 }

// Set makes the filter a set: the binder sorts it and drops repeats, so a
// page cursor opens under the same kinds in any order.
func (ActivityKinds) Set() bool { return true }

// ActivityFilter is one kind the activity log's kind filter keeps.
type ActivityFilter string

// ActivityFilter values.
const (
	ActivityFilterPass    ActivityFilter = "pass"
	ActivityFilterProblem ActivityFilter = "problem"
	ActivityFilterGrab    ActivityFilter = "grab"
)

// Values lists the ActivityFilter members in wire order.
func (ActivityFilter) Values() []string {
	return []string{string(ActivityFilterPass), string(ActivityFilterProblem), string(ActivityFilterGrab)}
}

// Bytes bounds an ActivityFilter for the generated decoder and the binder.
func (ActivityFilter) Bytes() (lo, hi int) { return 4, 7 }

// SinceMark is the since parameter, whose one value is mark.
type SinceMark string

// SinceMarkMark is the one SinceMark.
const SinceMarkMark SinceMark = "mark"

// Values lists the SinceMark members in wire order.
func (SinceMark) Values() []string { return []string{string(SinceMarkMark)} }

// Bytes bounds a SinceMark for the generated decoder and the binder.
func (SinceMark) Bytes() (lo, hi int) { return 4, 4 }

// ActivityQuery is GET /api/v1/activity's query, one page of the log. Kind
// narrows the rows to the kinds it lists; Entry keeps only that AniList
// id's grab records; Since mark keeps the rows above the owner's mark and
// adds the totals.
type ActivityQuery struct {
	Entry *ALID         `json:"entry,omitempty"`
	Since *SinceMark    `json:"since,omitempty"`
	Kind  ActivityKinds `json:"kind,omitempty"`
	httpwire.Page
}

// SearchText is a free-text filter.
type SearchText string

// Bytes bounds a SearchText for the generated decoder and the binder.
func (SearchText) Bytes() (lo, hi int) { return 0, 200 }

// TrackerFilter is the Releases tracker filter.
type TrackerFilter string

// TrackerFilter values.
const (
	TrackerNyaa TrackerFilter = "nyaa"
	TrackerAB   TrackerFilter = "ab"
)

// Values lists the TrackerFilter members in wire order.
func (TrackerFilter) Values() []string { return []string{string(TrackerNyaa), string(TrackerAB)} }

// Bytes bounds a TrackerFilter for the generated decoder and the binder.
func (TrackerFilter) Bytes() (lo, hi int) { return 2, 4 }

// LibraryFilter is the Releases library filter.
type LibraryFilter string

// LibraryFilter values.
const (
	LibraryIn          LibraryFilter = "in"
	LibraryOut         LibraryFilter = "out"
	LibraryUnmonitored LibraryFilter = "unmonitored"
)

// Values lists the LibraryFilter members in wire order.
func (LibraryFilter) Values() []string {
	return []string{string(LibraryIn), string(LibraryOut), string(LibraryUnmonitored)}
}

// Bytes bounds a LibraryFilter for the generated decoder and the binder.
func (LibraryFilter) Bytes() (lo, hi int) { return 2, 11 }

// ReleaseStatuses is the Releases status filter, one status= per status.
type ReleaseStatuses []ReleaseStatus

// Count bounds a ReleaseStatuses for the generated decoder and the binder.
func (ReleaseStatuses) Count() (lo, hi int) { return 1, 18 }

// Set makes the filter a set: the binder sorts it and drops repeats, so a
// page cursor opens under the same statuses in any order.
func (ReleaseStatuses) Set() bool { return true }

// ReleaseStatus is one status a copy line can show: a grab record state,
// not_grabbed with no record, or unknown while its arr's history cannot be
// read.
type ReleaseStatus string

// ReleaseStatus values: not_grabbed, each grab record state, then unknown.
const (
	ReleaseNotGrabbed     ReleaseStatus = "not_grabbed"
	ReleaseSending        ReleaseStatus = ReleaseStatus(GrabSending)
	ReleaseUnconfirmed    ReleaseStatus = ReleaseStatus(GrabUnconfirmed)
	ReleaseGrabbed        ReleaseStatus = ReleaseStatus(GrabGrabbed)
	ReleaseDownloading    ReleaseStatus = ReleaseStatus(GrabDownloading)
	ReleaseDownloaded     ReleaseStatus = ReleaseStatus(GrabDownloaded)
	ReleaseImportBlocked  ReleaseStatus = ReleaseStatus(GrabImportBlocked)
	ReleaseDownloadFailed ReleaseStatus = ReleaseStatus(GrabDownloadFailed)
	ReleaseNotInQueue     ReleaseStatus = ReleaseStatus(GrabNotInQueue)
	ReleaseNeverQueued    ReleaseStatus = ReleaseStatus(GrabNeverQueued)
	ReleaseUntracked      ReleaseStatus = ReleaseStatus(GrabUntracked)
	ReleaseImported       ReleaseStatus = ReleaseStatus(GrabImported)
	ReleaseFailed         ReleaseStatus = ReleaseStatus(GrabFailed)
	ReleaseIgnored        ReleaseStatus = ReleaseStatus(GrabIgnored)
	ReleaseReplaced       ReleaseStatus = ReleaseStatus(GrabReplaced)
	ReleaseRefused        ReleaseStatus = ReleaseStatus(GrabRefused)
	ReleaseNotSeen        ReleaseStatus = ReleaseStatus(GrabNotSeen)
	ReleaseUnknown        ReleaseStatus = "unknown"
)

// Values lists the ReleaseStatus members in wire order.
func (ReleaseStatus) Values() []string {
	return []string{
		string(ReleaseNotGrabbed),
		string(ReleaseSending),
		string(ReleaseUnconfirmed),
		string(ReleaseGrabbed),
		string(ReleaseDownloading),
		string(ReleaseDownloaded),
		string(ReleaseImportBlocked),
		string(ReleaseDownloadFailed),
		string(ReleaseNotInQueue),
		string(ReleaseNeverQueued),
		string(ReleaseUntracked),
		string(ReleaseImported),
		string(ReleaseFailed),
		string(ReleaseIgnored),
		string(ReleaseReplaced),
		string(ReleaseRefused),
		string(ReleaseNotSeen),
		string(ReleaseUnknown),
	}
}

// Bytes bounds a ReleaseStatus for the generated decoder and the binder.
func (ReleaseStatus) Bytes() (lo, hi int) { return 6, 15 }

// SeaDexFilter is the Releases SeaDex filter.
type SeaDexFilter string

// SeaDexFilter values.
const (
	SeaDexBest SeaDexFilter = "best"
	SeaDexAlt  SeaDexFilter = "alt"
)

// Values lists the SeaDexFilter members in wire order.
func (SeaDexFilter) Values() []string { return []string{string(SeaDexBest), string(SeaDexAlt)} }

// Bytes bounds a SeaDexFilter for the generated decoder and the binder.
func (SeaDexFilter) Bytes() (lo, hi int) { return 3, 4 }

// ReleasesQuery is GET /api/v1/releases's query, one page of the table.
type ReleasesQuery struct {
	Q       *SearchText     `json:"q,omitempty"`
	Tracker *TrackerFilter  `json:"tracker,omitempty"`
	Library *LibraryFilter  `json:"library,omitempty"`
	Status  ReleaseStatuses `json:"status,omitempty"`
	Arr     *Arr            `json:"arr,omitempty"`
	SeaDex  *SeaDexFilter   `json:"seadex,omitempty"`
	httpwire.Page
}
