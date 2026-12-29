package wire

import (
	"time"

	"github.com/cplieger/go/httpwire"
)

// NeedFilter is one need= value: a not-aligned group, or any for all four.
type NeedFilter string

// NeedFilter values.
const (
	NeedAny      NeedFilter = "any"
	NeedUpgrade  NeedFilter = "upgrade"
	NeedManual   NeedFilter = "manual"
	NeedMaybe    NeedFilter = "maybe"
	NeedWithheld NeedFilter = "withheld"
)

// Values lists the NeedFilter members in wire order.
func (NeedFilter) Values() []string {
	return []string{string(NeedAny), string(NeedUpgrade), string(NeedManual), string(NeedMaybe), string(NeedWithheld)}
}

// Bytes bounds a NeedFilter for the generated decoder and the binder.
func (NeedFilter) Bytes() (lo, hi int) { return 3, 8 }

// NeedFilters is the need filter, one need= per group.
type NeedFilters []NeedFilter

// Count bounds a NeedFilters for the generated decoder and the binder.
func (NeedFilters) Count() (lo, hi int) { return 1, 5 }

// Set makes the filter a set, so a cursor opens under its values in any
// order.
func (NeedFilters) Set() bool { return true }

// SeenFilter is one seen= value: new, changed, or a Since box copy group.
type SeenFilter string

// SeenFilter values.
const (
	SeenNew      SeenFilter = "new"
	SeenChanged  SeenFilter = "changed"
	SeenResolved SeenFilter = "resolved"
	SeenVerdict  SeenFilter = "verdict"
	SeenCleared  SeenFilter = "cleared"
	SeenAdded    SeenFilter = "added"
	SeenHidden   SeenFilter = "hidden"
	SeenKept     SeenFilter = "kept"
)

// Values lists the SeenFilter members in wire order.
func (SeenFilter) Values() []string {
	return []string{
		string(SeenNew), string(SeenChanged), string(SeenResolved), string(SeenVerdict),
		string(SeenCleared), string(SeenAdded), string(SeenHidden), string(SeenKept),
	}
}

// Bytes bounds a SeenFilter for the generated decoder and the binder.
func (SeenFilter) Bytes() (lo, hi int) { return 3, 8 }

// SeenFilters is the last-visit filter: new or changed alone, or one seen=
// per copy group; any other mix answers bad_query.
type SeenFilters []SeenFilter

// Count bounds a SeenFilters for the generated decoder and the binder.
func (SeenFilters) Count() (lo, hi int) { return 1, 6 }

// Set makes the filter a set, so a cursor opens under its values in any
// order.
func (SeenFilters) Set() bool { return true }

// ArrFilters is the arr filter, one arr= per arr.
type ArrFilters []Arr

// Count bounds an ArrFilters for the generated decoder and the binder.
func (ArrFilters) Count() (lo, hi int) { return 1, 2 }

// Set makes the filter a set, so a cursor opens under its values in any
// order.
func (ArrFilters) Set() bool { return true }

// VerdictFilters is the verdict filter, one verdict= per verdict.
type VerdictFilters []Verdict

// Count bounds a VerdictFilters for the generated decoder and the binder.
func (VerdictFilters) Count() (lo, hi int) { return 1, 9 }

// Set makes the filter a set, so a cursor opens under its values in any
// order.
func (VerdictFilters) Set() bool { return true }

// ActionFilters is the action filter, one action= per action.
type ActionFilters []Action

// Count bounds an ActionFilters for the generated decoder and the binder.
func (ActionFilters) Count() (lo, hi int) { return 1, 10 }

// Set makes the filter a set, so a cursor opens under its values in any
// order.
func (ActionFilters) Set() bool { return true }

// Flag is a 1-or-0 filter.
type Flag string

// Flag values.
const (
	FlagOn  Flag = "1"
	FlagOff Flag = "0"
)

// Values lists the Flag members in wire order.
func (Flag) Values() []string { return []string{string(FlagOn), string(FlagOff)} }

// Bytes bounds a Flag for the generated decoder and the binder.
func (Flag) Bytes() (lo, hi int) { return 1, 1 }

// Switch is a true-or-false filter on what an arr has a switch for.
type Switch string

// Switch values.
const (
	SwitchOn  Switch = "true"
	SwitchOff Switch = "false"
)

// Values lists the Switch members in wire order.
func (Switch) Values() []string { return []string{string(SwitchOn), string(SwitchOff)} }

// Bytes bounds a Switch for the generated decoder and the binder.
func (Switch) Bytes() (lo, hi int) { return 4, 5 }

// Only is a filter whose one value, 1, lists only the copies it names.
type Only string

// OnlyOn is the one Only.
const OnlyOn Only = "1"

// Values lists the Only members in wire order.
func (Only) Values() []string { return []string{string(OnlyOn)} }

// Bytes bounds an Only for the generated decoder and the binder.
func (Only) Bytes() (lo, hi int) { return 1, 1 }

// LibrarySort is a column code, with a - prefix for descending.
type LibrarySort string

// LibrarySort values: each column ascending, then its descending form.
const (
	SortTitle       LibrarySort = "title"
	SortTitleDesc   LibrarySort = "-title"
	SortArr         LibrarySort = "arr"
	SortArrDesc     LibrarySort = "-arr"
	SortVerdict     LibrarySort = "verdict"
	SortVerdictDesc LibrarySort = "-verdict"
	SortAction      LibrarySort = "action"
	SortActionDesc  LibrarySort = "-action"
	SortSize        LibrarySort = "size"
	SortSizeDesc    LibrarySort = "-size"
	SortChange      LibrarySort = "change"
	SortChangeDesc  LibrarySort = "-change"
	SortSpecial     LibrarySort = "special"
	SortSpecialDesc LibrarySort = "-special"
)

// Values lists the LibrarySort members in wire order.
func (LibrarySort) Values() []string {
	return []string{
		string(SortTitle), string(SortTitleDesc), string(SortArr), string(SortArrDesc),
		string(SortVerdict), string(SortVerdictDesc), string(SortAction), string(SortActionDesc),
		string(SortSize), string(SortSizeDesc), string(SortChange), string(SortChangeDesc),
		string(SortSpecial), string(SortSpecialDesc),
	}
}

// Bytes bounds a LibrarySort for the generated decoder and the binder.
func (LibrarySort) Bytes() (lo, hi int) { return 3, 8 }

// LibraryFilters are the Library query's filters, shared by its page, its
// counts and its export. Alt absent reads the owner's Display setting.
type LibraryFilters struct {
	Q         *SearchText    `json:"q,omitempty"`
	Alt       *Flag          `json:"alt,omitempty"`
	Special   *Flag          `json:"special,omitempty"`
	Monitored *Switch        `json:"monitored,omitempty"`
	Ignored   *Only          `json:"ignored,omitempty"`
	Dismissed *Only          `json:"dismissed,omitempty"`
	Hidden    *Only          `json:"hidden,omitempty"`
	Changes   *StoreSeq      `json:"changes,omitempty"`
	Need      NeedFilters    `json:"need,omitempty"`
	Seen      SeenFilters    `json:"seen,omitempty"`
	Arr       ArrFilters     `json:"arr,omitempty"`
	Verdict   VerdictFilters `json:"verdict,omitempty"`
	Action    ActionFilters  `json:"action,omitempty"`
}

// LibraryQuery is GET /api/library's query: the filters, the sort and
// one page.
type LibraryQuery struct {
	Sort *LibrarySort `json:"sort,omitempty"`
	LibraryFilters
	httpwire.Page
}

// LibraryCountsQuery is GET /api/library/counts's query.
type LibraryCountsQuery struct {
	LibraryFilters
}

// ExportFormat is a Library export's file format.
type ExportFormat string

// ExportFormat values.
const (
	ExportMarkdown ExportFormat = "md"
	ExportCSV      ExportFormat = "csv"
	ExportJSON     ExportFormat = "json"
)

// Values lists the ExportFormat members in wire order.
func (ExportFormat) Values() []string {
	return []string{string(ExportMarkdown), string(ExportCSV), string(ExportJSON)}
}

// Bytes bounds an ExportFormat for the generated decoder and the binder.
func (ExportFormat) Bytes() (lo, hi int) { return 2, 4 }

// LibraryExportQuery is GET /api/library/export's query: the filters,
// the sort, the format, and with_hidden adding the hidden copies.
type LibraryExportQuery struct {
	Sort       *LibrarySort `json:"sort,omitempty"`
	WithHidden *Only        `json:"with_hidden,omitempty"`
	Format     ExportFormat `json:"format"`
	LibraryFilters
}

// Library is one page of GET /api/library: the copies the query
// matches, in its order.
type Library struct {
	httpwire.List[LibraryCopy]
	Envelope
}

// LibraryCopy is one Library row: the copy, whether it is new since the
// owner's mark, and its dismissal while one is in force.
type LibraryCopy struct {
	Dismissal *CopyDismissal `json:"dismissal,omitempty"`
	Copy
	New bool `json:"new"`
}

// CopyDismissal is a dismissal in force on the copy it rides on.
type CopyDismissal struct {
	At         time.Time `json:"at"`
	ReleaseKey string    `json:"release_key"`
	Action     Action    `json:"action,omitzero"`
	HeldGroups []string  `json:"held_groups"`
}

// LibraryCounts is GET /api/library/counts's answer. Total counts every
// copy the matcher does not hide, Matched the copies the query matches, and
// each facet value the copies matching the query with that facet's own
// filter set to that value.
type LibraryCounts struct {
	Facets LibraryFacets `json:"facets"`
	Envelope
	Total   Count `json:"total"`
	Matched Count `json:"matched"`
}

// LibraryFacets is one count per value of each rail group, keyed by the
// value's code.
type LibraryFacets struct {
	Need      map[NeedFilter]Count `json:"need"`
	Verdict   map[Verdict]Count    `json:"verdict"`
	Action    map[Action]Count     `json:"action"`
	Arr       map[Arr]Count        `json:"arr"`
	Seen      map[SeenFilter]Count `json:"seen"`
	Special   map[Flag]Count       `json:"special"`
	Monitored map[Switch]Count     `json:"monitored"`
	Ignored   map[Only]Count       `json:"ignored"`
	Dismissed map[Only]Count       `json:"dismissed"`
	Hidden    map[Only]Count       `json:"hidden"`
}
