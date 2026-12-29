// Package release classifies a media release from its names, notes, and
// metadata into a normalized fingerprint: release group, tracker kind,
// resolution, video codec, dual-audio, and remux-vs-encode. It is pure (it
// operates on strings, not on SeaDex or arr types) so both the SeaDex side and
// the library side can classify into one shared vocabulary and be compared.
package release

import (
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/cplieger/seadex-scout/internal/tracker"
)

// Kind is the remux-vs-encode classification of a release.
type Kind string

const (
	// KindRemux is an untouched stream copy (a BD/BDMV remux).
	KindRemux Kind = "remux"
	// KindEncode is a transcode (x265/x264/HEVC/AVC, CRF/bitrate targeted).
	KindEncode Kind = "encode"
	// KindUnknown is a release that carries neither a remux nor an encode
	// marker; it is surfaced, never auto-dropped.
	KindUnknown Kind = "unknown"
)

// Release is a normalized release fingerprint. Both a SeaDex torrent and a
// library file classify into this shape so they compare in the same vocabulary.
// TrackerType is the obtainability class resolved from the canonical tracker
// vocabulary (internal/tracker), the one home of tracker identity.
type Release struct {
	Group       string       `json:"group,omitempty"`
	Tracker     string       `json:"tracker,omitempty"`
	Resolution  string       `json:"resolution,omitempty"`
	Codec       string       `json:"codec,omitempty"`
	Kind        Kind         `json:"kind,omitempty"`
	TrackerType tracker.Type `json:"tracker_type,omitempty"`
	Reason      string       `json:"reason,omitempty"`
	Source      Source       `json:"-"`
	Words       Words        `json:"-"`
	// Revision is the release revision. Classify never sets it.
	Revision  Revision `json:"revision,omitzero"`
	DualAudio bool     `json:"dual_audio,omitempty"`
}

// Input is the raw material for Classify.
type Input struct {
	Notes      string
	Group      string
	Tracker    string
	VideoCodec string
	Names      []string
	DualAudio  bool
}

// Labelled is a Release by its two labels alone, its group and its tracker:
// what [Reader.Classify] says of them, without reading a file name.
func Labelled(group, trackerName string) Release {
	return Release{Group: groupOrNoGroup(group), Tracker: strings.TrimSpace(trackerName), TrackerType: tracker.TypeOf(trackerName)}
}

// --- Group vocabulary and three-valued overlap ---

// NoGroup is the placeholder release group for a release that specifies none.
// SeaDex already tags some group-less releases with the literal "NOGRP", so
// falling back to it keeps a group-less release a first-class, serializable
// value — in stored findings, dedupe keys, and report cells — instead of an
// empty string that gets skipped.
const NoGroup = "NOGRP"

// noGroupNormalized is NoGroup in NormalizeGroup's canonical lowercase form:
// the one token GroupsOverlap classifies as unknown evidence.
var noGroupNormalized = strings.ToLower(NoGroup)

// groupOrNoGroup trims a release group, falling back to NoGroup when none is
// given, so a group-less release is a first-class comparable value rather than
// an empty string that gets skipped.
func groupOrNoGroup(group string) string {
	if g := strings.TrimSpace(group); g != "" {
		return g
	}
	return NoGroup
}

// noGroupVariants are the spellings of "no release group" (lowercased) that
// NormalizeGroup folds onto noGroupNormalized (the lowercased NoGroup), so a
// SeaDex side or library side using any variant compares equal to a
// group-less release.
var noGroupVariants = map[string]bool{
	"nogrp": true, "nogroup": true, "no-group": true, "no_group": true, "no group": true,
}

// NormalizeGroup is the one group identity both the SeaDex side and the library
// side compare on: lowercased, trimmed, and stripped of the decoration SeaDex
// labels carry while the arrs parse the bare name from the same files. A
// whitespace-separated trailing parenthetical qualifier is dropped
// ("Baws (4k HDR)" is baws) and leading or trailing release-name delimiters
// are trimmed ("-ZR-" is zr); inner characters always survive ("Erai-raws",
// "E.N.D", "SubsPlus+"). It is idempotent. An empty group and every no-group
// spelling variant normalize to the unknown-evidence token, NoGroup lowercased.
func NormalizeGroup(group string) string {
	g := strings.ToLower(strings.TrimSpace(group))
	if g == "" {
		return noGroupNormalized
	}
	g = stripGroupDecoration(g)
	if noGroupVariants[g] {
		return noGroupNormalized
	}
	return g
}

// NamesGroup reports whether text names group (NormalizeGroup) as a word of its own,
// a hyphen inside a word included: "FFF-Remux" does not name FFF.
func NamesGroup(text, group string) bool {
	inWord := func(r rune) bool { return unicode.IsLetter(r) || unicode.IsNumber(r) }
	name := NormalizeGroup(group)
	before, rest, found := strings.Cut(strings.ToLower(text), name)
	for found {
		last, _ := utf8.DecodeLastRuneInString(strings.TrimSuffix(before, "-"))
		next, _ := utf8.DecodeRuneInString(strings.TrimPrefix(rest, "-"))
		if !inWord(last) && !inWord(next) {
			return true
		}
		before, rest, found = strings.Cut(rest, name)
	}
	return false
}

// isGroupDelimiter reports whether r belongs to the release-name delimiter
// alphabet (whitespace, '.', '_', '-'): at a label's edge such a rune is
// decoration, and every other rune is part of the name.
func isGroupDelimiter(r rune) bool {
	return unicode.IsSpace(r) || r == '.' || r == '_' || r == '-'
}

// stripGroupDecoration applies the qualifier drop and the delimiter trim until
// neither changes the label, so the result is a fixed point. Each step is
// refused when it would leave no letter or number, so a label made only of
// punctuation ("-__-'", "_") keeps its own spelling instead of collapsing.
func stripGroupDecoration(g string) string {
	for {
		next := g
		if dropped := dropGroupQualifier(next); hasLetterOrNumber(dropped) {
			next = dropped
		}
		if trimmed := strings.TrimFunc(next, isGroupDelimiter); hasLetterOrNumber(trimmed) {
			next = trimmed
		}
		if next == g {
			return g
		}
		g = next
	}
}

// dropGroupQualifier removes one trailing "(...)" that whitespace separates
// from the name before it. A qualifier holding a parenthesis of its own is
// kept, since cutting at its inner "(" would leave an unbalanced name.
func dropGroupQualifier(g string) string {
	if !strings.HasSuffix(g, ")") {
		return g
	}
	open := strings.LastIndexByte(g, '(')
	if open <= 0 || strings.ContainsRune(g[open+1:len(g)-1], ')') {
		return g
	}
	if before, _ := utf8.DecodeLastRuneInString(g[:open]); !unicode.IsSpace(before) {
		return g
	}
	return g[:open]
}

func hasLetterOrNumber(s string) bool {
	return strings.ContainsFunc(s, func(r rune) bool {
		return unicode.IsLetter(r) || unicode.IsNumber(r)
	})
}

// Overlap is the three-valued outcome of comparing two release-group sets.
type Overlap int

const (
	// overlapNone means every member on both sides is known evidence and no
	// group is shared: a proven divergence.
	overlapNone Overlap = iota
	// OverlapKnown means a known group on one side is present, known, on the
	// other: proven common membership. Known evidence wins outright, whatever
	// unknown members ride along in either set. NoGroup on both sides also
	// counts as a match.
	OverlapKnown
	// OverlapUnknown means the comparison is indeterminate: no known group is
	// shared, and exactly one side carries an unknown member (NoGroup) while
	// the other side is non-empty — the unknown member could be any group,
	// including one that would make the sets overlap, so neither overlap nor
	// divergence is proven.
	OverlapUnknown
)

// groupEvidence partitions one group set into its known members (normalized
// via NormalizeGroup, as a set) and whether it carries unknown evidence (a
// member that normalizes to the NoGroup sentinel). Both sides of
// GroupsOverlap share this partition so the normalization rule lives in
// exactly one place.
func groupEvidence(groups []string) (known map[string]struct{}, unknown bool) {
	known = make(map[string]struct{}, len(groups))
	for _, group := range groups {
		normalized := NormalizeGroup(group)
		if normalized == noGroupNormalized {
			unknown = true
			continue
		}
		known[normalized] = struct{}{}
	}
	return known, unknown
}

// GroupsOverlap is the shared three-valued group-set comparison the compare
// and audit layers key alignment on, comparing both sides normalized
// (NormalizeGroup) so the overlap decision lives in exactly one place.
func GroupsOverlap(a, b []string) Overlap {
	knownA, unknownA := groupEvidence(a)
	knownB, unknownB := groupEvidence(b)
	for group := range knownA {
		if _, ok := knownB[group]; ok {
			return OverlapKnown
		}
	}
	if unknownA && unknownB {
		return OverlapKnown
	}
	if (unknownA && len(b) > 0) || (unknownB && len(a) > 0) {
		return OverlapUnknown
	}
	return overlapNone
}

// ResolutionRank is the height in pixels of a resolution as a [Release] holds it
// ("1080p"), 0 for none; higher is better.
func ResolutionRank(res string) int {
	n, _ := strconv.Atoi(strings.TrimSuffix(res, "p"))
	return n
}
