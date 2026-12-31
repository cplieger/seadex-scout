package wire

import "reflect"

// The on-screen words of the enums a person reads by name in the Library and
// its Markdown export. internal/wirespec/gen emits them as the browser's
// web/src/labels.gen.ts, so the page and the file read one table.
var (
	verdictLabels = map[Verdict]string{
		VerdictHaveBest:          "On the SeaDex best",
		VerdictHaveAlt:           "On a SeaDex alt",
		VerdictHaveOlderRevision: "Older revision of the best",
		VerdictHaveUnlisted:      "Not a SeaDex release",
		VerdictUnverified:        "Cannot verify",
		VerdictUnattributed:      "Not placed on episodes",
		VerdictWithheld:          "Withheld",
		VerdictNoFile:            "Not downloaded",
		VerdictNotOnSeaDex:       "Not on SeaDex",
	}
	actionLabels = map[Action]string{
		ActionBetterRelease:    "Upgrade",
		ActionNewerRevision:    "Newer revision",
		ActionMixedGroupManual: "Check by hand: several groups",
		ActionUnverifiable:     "Check by hand: untagged release",
		ActionIncomplete:       "SeaDex note: entry incomplete",
		ActionTheoreticalBest:  "SeaDex note: theoretical best only",
		ActionNoneAtBest:       "Nothing to do: on the best",
		ActionNoneFiltered:     "Nothing to do: the better release is hidden by your filter",
		ActionNoneUnobtainable: "Nothing to do: the better release is on a tracker the app cannot announce",
		ActionNoneNotJudged:    "Not judged",
	}
	arrLabels          = map[Arr]string{ArrSonarr: "Sonarr", ArrRadarr: "Radarr"}
	hiddenReasonLabels = map[HiddenReason]string{
		HiddenSpecialsOff:       "hidden: specials off",
		hiddenNotPlacedInSeries: "hidden: the series does not place the film",
		hiddenOtherCopyJudged:   "hidden: another copy is judged",
	}
	lastChangeLabels = map[LastChange]string{
		lastChangeAdded:    "Added",
		LastChangeFound:    "Found",
		lastChangeResolved: "Resolved",
		lastChangeCleared:  "Cleared",
		lastChangeVerdict:  "Verdict changed",
		LastChangeHidden:   "Hidden",
		lastChangeKept:     "Kept",
	}
	scopeLabels = map[Scope]string{
		ScopeSeason: "Season", ScopeEpisodes: "Episodes", scopeSeries: "Whole series", scopeMovie: "Film", scopeOffered: "Among the specials",
	}
	releaseNoteLabels = map[ReleaseNote]string{
		NoteBroken: "broken", NoteIncomplete: "incomplete", NoteURLError: "url error",
		NoteUnknownTracker: "unknown tracker", NoteUnobtainable: "unobtainable", NoteFiltered: "filtered",
	}
)

// Label is v's on-screen word, "" for a code outside the enum.
func (v Verdict) Label() string { return verdictLabels[v] }

// Label is v's on-screen word, "" for a code outside the enum.
func (v Action) Label() string { return actionLabels[v] }

// Label is v's on-screen word, "" for a code outside the enum.
func (v Arr) Label() string { return arrLabels[v] }

// Label is v's on-screen word, "" for a code outside the enum.
func (v HiddenReason) Label() string { return hiddenReasonLabels[v] }

// Label is v's on-screen word, "" for a code outside the enum.
func (v LastChange) Label() string { return lastChangeLabels[v] }

// Label is v's on-screen word, "" for a code outside the enum.
func (v Scope) Label() string { return scopeLabels[v] }

// Label is v's on-screen word, "" for a code outside the enum.
func (v ReleaseNote) Label() string { return releaseNoteLabels[v] }

// LabelTable is one enum's words, Words[i] naming Codes[i], in the enum's
// wire order.
type LabelTable struct {
	Enum  string
	Codes []string
	Words []string
}

// LabelTables is every label table, for the generator.
func LabelTables() []LabelTable {
	return []LabelTable{
		labelTable(verdictLabels), labelTable(actionLabels), labelTable(arrLabels),
		labelTable(hiddenReasonLabels), labelTable(lastChangeLabels), labelTable(releaseNoteLabels), labelTable(scopeLabels),
	}
}

func labelTable[T interface {
	~string
	Values() []string
}](words map[T]string) LabelTable {
	var zero T
	t := LabelTable{Enum: reflect.TypeFor[T]().Name()}
	for _, c := range zero.Values() {
		t.Codes = append(t.Codes, c)
		t.Words = append(t.Words, words[T(c)])
	}
	return t
}
