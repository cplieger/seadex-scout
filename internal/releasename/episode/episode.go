// SPDX-License-Identifier: GPL-3.0-or-later
// SPDX-FileCopyrightText: 2026 cplieger

package episode

import (
	"context"
	"errors"
	"fmt"
	"time"
	"unicode/utf8"
)

// Set is a rule set: one Sonarr line's patterns and decode, ported as written.
type Set uint8

// The sets this package carries. Each follows its Sonarr line as it evolves,
// best effort; SetReading.Commit names the Sonarr commit its table came from.
const (
	SetSonarrV4 Set = iota + 1 // Sonarr's v4 release line
	SetSonarrV5                // Sonarr's v5 line
)

// none is the String of every type's zero value.
const none = "none"

// String returns the set id: "sonarr-v4", "sonarr-v5", or "none".
func (s Set) String() string {
	switch s {
	case SetSonarrV4:
		return "sonarr-v4"
	case SetSonarrV5:
		return "sonarr-v5"
	}
	return none
}

// Outcome is what a set made of a name.
type Outcome uint8

// The outcomes of Read.
const (
	OutcomeRead      Outcome = iota + 1 // the set chose a reading
	OutcomeNoReading                    // the set reads nothing, as its Sonarr line returns null (or v5's endpoint fails on a season title's quality)
	OutcomeRefused                      // the name was not read; Refusal says why
)

// String returns the outcome in snake_case for a log field.
func (o Outcome) String() string {
	switch o {
	case OutcomeRead:
		return "read"
	case OutcomeNoReading:
		return "no_reading"
	case OutcomeRefused:
		return "refused"
	}
	return none
}

// ReadReason is why a name was refused.
type ReadReason uint8

// The refusals. Each fails safe: a refused name has no facts at all.
const (
	ReasonLength   ReadReason = iota + 1 // over MaxNameLen bytes, or a rewrite grew it past the working cap
	ReasonUTF8                           // not valid UTF-8
	ReasonRune                           // a rune the set cannot read the way its Sonarr line does
	ReasonBudget                         // the set's time budget ran out
	ReasonCanceled                       // ctx was done
)

// String returns the reason in snake_case for a log field.
func (r ReadReason) String() string {
	switch r {
	case ReasonLength:
		return "length"
	case ReasonUTF8:
		return "utf8"
	case ReasonRune:
		return "rune"
	case ReasonBudget:
		return "budget"
	case ReasonCanceled:
		return "canceled"
	}
	return none
}

// MaxNameLen is the longest name, in bytes, that Read reads.
const MaxNameLen = 512

// SetReading is what one set reads in one name.
type SetReading struct {
	Commit   string    // the Sonarr commit the set's table was generated from
	Readings []Reading // every rule that matched the simple title, in rule order, then v5's season-title reading when ParseTitle reads nothing
	Subgroup Text      // the first matching rule's subgroup capture, leading or trailing: its span says where
	CRC      Text      // the first matching rule's release hash
	Set      Set
	Outcome  Outcome
	Refusal  ReadReason // OutcomeRefused only
}

// Reading is one rule's matches and the set's decode of them.
type Reading struct {
	Captures []Token // every reported capture of every match, match by match, in group order
	Title    Text    // the series title as the decode makes it
	TitleKey string  // the set's CleanSeriesTitle of Title.Value, as TitleKey gives it
	Info     Info    // Accepted only: the set's own reading, never this package's verdict
	Rule     int     // index in the set's ReportTitleRegex; -1 for v5's season title
	Line     int     // the rule's donor line at Commit; ParseSeasonTitle's for the season title
	Chosen   bool    // the reading the set's Sonarr line returns; true on at most one Reading
	Accepted bool    // the set's decode returned a reading for this rule's matches
}

// Capture names a pattern group.
type Capture uint8

// The groups the sets' rules capture.
const (
	CaptureTitle Capture = iota + 1
	CaptureSeason
	CaptureEpisode
	CaptureAbsolute
	CaptureSubgroup
	CaptureHash
	CaptureSpecial
	CaptureExtras
	CaptureAirYear
	CaptureAirMonth
	CaptureAirDay
	CaptureAirDate
	CaptureAmbiguousAirMonth
	CaptureAmbiguousAirDay
	CaptureShortAirMonth
	CaptureTitleYear
	CaptureSplitEpisode
	CaptureSeasonPart
	CapturePart
	CaptureEpisodeCount
)

// The numeric groups the decode reads by name.
const (
	groupSeason       = "season"
	groupEpisode      = "episode"
	groupAbsolute     = "absoluteepisode"
	groupSeasonPart   = "seasonpart"
	groupPart         = "part"
	groupEpisodeCount = "episodecount"
	groupAirMonth     = "airmonth"
	groupAirDay       = "airday"
)

// groupCaptures maps each reported group name to its Capture, in the order
// Captures lists them; TestReportedGroups lists every other group a set's
// rules hold.
var groupCaptures = []struct {
	name    string
	capture Capture
	number  bool
}{
	{"title", CaptureTitle, false},
	{groupSeason, CaptureSeason, true},
	{groupEpisode, CaptureEpisode, true},
	{groupAbsolute, CaptureAbsolute, true},
	{"subgroup", CaptureSubgroup, false},
	{"hash", CaptureHash, false},
	{"special", CaptureSpecial, false},
	{"extras", CaptureExtras, false},
	{"airyear", CaptureAirYear, true},
	{groupAirMonth, CaptureAirMonth, true},
	{groupAirDay, CaptureAirDay, true},
	{"airdate", CaptureAirDate, false},
	{"ambiguousairmonth", CaptureAmbiguousAirMonth, true},
	{"ambiguousairday", CaptureAmbiguousAirDay, true},
	{"shortairmonth", CaptureShortAirMonth, false},
	{"titleyear", CaptureTitleYear, true},
	{"splitepisode", CaptureSplitEpisode, false},
	{groupSeasonPart, CaptureSeasonPart, true},
	{groupPart, CapturePart, true},
	{groupEpisodeCount, CaptureEpisodeCount, true},
}

// Token is one capture of one match.
type Token struct {
	Raw     string // the capture's working text
	Number  Number // numeric captures only
	Span    Span   // the capture in the name while its runes come from one interval of it (one-to-one substitutions such as 【 to [ keep it); rewritten otherwise
	Marker  Span   // numbers only: the marker the rule read plus the number (S02, E.05, xE05, 1x05, x06 after another episode, Part#2, P02, [05, ~ 12); the number alone for the dash and bare forms
	Capture Capture
	Form    Form // numbers only
}

// Number is a numeric capture's value as the set's decode reads it.
type Number struct {
	Decimal string // a decimal as written (07.5); empty for an integer
	Int     int
	OK      bool // false: the decode does not read it as a number
}

// Form is how a number is written: what its rule read right before it.
type Form uint8

// The forms of a number.
const (
	FormSPrefix Form = iota + 1 // S02
	FormEPrefix                 // E05, EP05
	FormWord                    // a word: Season 2, Episode 5, Part One, Vol.2
	FormX                       // 1x05
	FormDash                    // after a dash or joining word the rule writes: " - 05", 01-12, "afl.3 en 4"
	FormBracket                 // [05]
	FormHash                    // #05
	FormTilde                   // 01~12
	FormBare                    // no marker: 05 after filler, at the start, or right after other text
	FormOther                   // another one-letter prefix, such as the P of S01.P02
)

// Range is a first..last range as written, never expanded.
type Range struct {
	First, Last int
	OK          bool // false: the reading states none
}

// Origin says whether a Span holds valid offsets.
type Origin uint8

// The origins of a span.
const (
	OriginNone      Origin = iota // absent
	OriginGiven                   // Start and End are byte offsets in the name as given
	OriginRewritten               // the text was rewritten, so it has no offsets in the name
)

// Span is a byte range [Start, End) in the name as given, when Origin is
// OriginGiven.
type Span struct {
	Start, End int
	Origin     Origin
}

// Text is a value with its span.
type Text struct {
	Value string
	Span  Span
}

// Info is the set's own reading for one rule: the fields of its Sonarr line's
// ParsedEpisodeInfo that the reading fills.
type Info struct {
	AirDate         string   // yyyy-MM-dd, for a daily reading
	SpecialAbsolute []string // decimals as written (07.5)
	Seasons         []Range  // sorted, disjoint, never expanded; v4: SeasonNumber as one range, zero included; v5: SeasonNumbers, empty for a season title
	ReleaseHash     Text
	Subgroup        Text
	Episodes        Range
	Absolute        Range
	DailyPart       int
	SeasonPart      int
	FullSeason      bool
	PartialSeason   bool
	MultiSeason     bool
	SeasonExtra     bool
	Special         bool
	SplitEpisode    bool
	MiniSeries      bool
	Daily           bool
	AbsoluteNumbers bool
	PossibleSpecial bool
	SeasonTitle     bool // v5: the name read by ParseSeasonTitle as a season's own title
}

// Read reads name with set. A name Refuses refuses, or a ctx done before the
// call, is refused before any work. Otherwise a set's first call compiles its
// rules, which ctx does not interrupt; then the reading runs under ctx, which
// should carry a deadline, and under the set's budget of 250 ms, and a match
// in flight can run about 200 ms past either (one engine call's timeout plus
// the engine's clock tick). A daily reading's cutoff uses the host's local
// clock, as the set's Sonarr line does on its own host. A set this package
// does not carry reads as the zero SetReading.
func Read(ctx context.Context, set Set, name string) SetReading {
	port, ok := ports[set]
	if !ok {
		return SetReading{}
	}
	return readSet(ctx, set, port, name, setBudget)
}

// setBudget bounds one set's engine time on one name.
const setBudget = slowdown * 250 * time.Millisecond

// readSet is Read with the port and the set budget given; a zero budget sets
// none.
func readSet(ctx context.Context, set Set, port porter, name string, budget time.Duration) SetReading {
	var r SetReading
	if reason, refused := timed(ctx, port, name, budget, func(c *clock) (err error) {
		r, err = port.read(c, name)
		return err
	}); refused {
		return SetReading{Set: set, Commit: port.commit(), Outcome: OutcomeRefused, Refusal: reason}
	}
	r.Set, r.Commit = set, port.commit()
	return r
}

// TitleKey is set's CleanSeriesTitle of series text the caller holds, such
// as its own show title, to compare with a Reading's TitleKey on the same
// set. ctx bounds the call as it bounds Read. It refuses with a
// *RefusalError what Refuses refuses, a done ctx and a call over the set's
// time budget; a set this package does not carry is an error.
func TitleKey(ctx context.Context, set Set, title string) (string, error) {
	port, ok := ports[set]
	if !ok {
		return "", fmt.Errorf("episode: no set %d", set)
	}
	return titleKeyOf(ctx, port, title, setBudget)
}

func titleKeyOf(ctx context.Context, port porter, title string, budget time.Duration) (string, error) {
	var key string
	if reason, refused := timed(ctx, port, title, budget, func(c *clock) (err error) {
		key, err = port.titleKey(c, title)
		return err
	}); refused {
		return "", &RefusalError{Reason: reason}
	}
	return key, nil
}

// timed is the call Read and TitleKey share. The clock starts after the
// set's first-use compile, so the budget bounds the work alone, and it is
// checked once more after the work, which can return with no engine call.
func timed(ctx context.Context, port porter, name string, budget time.Duration, work func(*clock) error) (ReadReason, bool) {
	if reason, refused := Refuses(name); refused {
		return reason, true
	}
	if ctx.Err() != nil {
		return ReasonCanceled, true
	}
	port.ready()
	c := newClock(ctx, budget)
	err := work(c)
	if err == nil {
		err = c.check()
	}
	if err != nil {
		return refusalOf(err), true
	}
	return 0, false
}

// RefusalError is TitleKey's refusal of a title, for Reason.
type RefusalError struct {
	Reason ReadReason
}

func (e *RefusalError) Error() string { return "episode: title refused: " + e.Reason.String() }

// porter is one set's port. ready compiles its rules, so a budget measures
// only the call's own work.
type porter interface {
	commit() string
	ready()
	read(c *clock, name string) (SetReading, error)
	titleKey(c *clock, title string) (string, error)
}

var ports = portsOf(matchTimeout)

// portsOf builds every set's port, each keyed by the set its table names.
func portsOf(timeout time.Duration) map[Set]porter {
	out := map[Set]porter{}
	for _, t := range []*table{&sonarrV4Table, &sonarrV5Table} {
		out[t.set] = newSonarr(t, timeout)
	}
	return out
}

// Refuses reports whether Read and TitleKey refuse name before any engine
// work, and why: a name over MaxNameLen bytes, not valid UTF-8, or holding a
// rune no set reads the way its Sonarr line does.
func Refuses(name string) (ReadReason, bool) {
	switch {
	case len(name) > MaxNameLen:
		return ReasonLength, true
	case !utf8.ValidString(name):
		return ReasonUTF8, true
	}
	for _, r := range name {
		if refusedRune(r) {
			return ReasonRune, true
		}
	}
	return 0, false
}

// errRune ends a reading where a rune would make it differ from the set's
// Sonarr line at a step the up-front guard cannot see.
var errRune = errors.New("rune")

func refusalOf(err error) ReadReason {
	switch {
	case errors.Is(err, errCanceled):
		return ReasonCanceled
	case errors.Is(err, errLength):
		return ReasonLength
	case errors.Is(err, errRune):
		return ReasonRune
	}
	return ReasonBudget
}
