package release

import (
	"strings"
	"testing"

	"github.com/cplieger/seadex-scout/internal/tracker"
)

// TestGroupNoGroupFallback covers the NoGroup fallback at the classification
// layer: a release with no group classifies and normalizes to the NoGroup
// sentinel on both sides, so a group-less library file and a group-less SeaDex
// release (or SeaDex's own literal "NOGRP") serialize as the same first-class
// token rather than being skipped. What the sentinel MEANS is the decision
// layer's business: GroupsOverlap treats it as unknown evidence against a named
// group and as a match against itself (see TestGroupsOverlap).
func TestGroupNoGroupFallback(t *testing.T) {
	if got := classify(&Input{Group: ""}).Group; got != NoGroup {
		t.Errorf("Classify empty group = %q, want %q", got, NoGroup)
	}
	if got := classify(&Input{Group: "   "}).Group; got != NoGroup {
		t.Errorf("Classify blank group = %q, want %q", got, NoGroup)
	}
	if got := classify(&Input{Group: "SubsPlease"}).Group; got != "SubsPlease" {
		t.Errorf("Classify must keep a real group, got %q", got)
	}
	if NormalizeGroup("") != NormalizeGroup(NoGroup) {
		t.Errorf("NormalizeGroup(empty)=%q must equal NormalizeGroup(NoGroup)=%q",
			NormalizeGroup(""), NormalizeGroup(NoGroup))
	}
	// A group-less library value and a group-less SeaDex value must match.
	if NormalizeGroup("") != NormalizeGroup(classify(&Input{Group: ""}).Group) {
		t.Error("group-less library and SeaDex releases must normalize equal")
	}
}

// TestClassifyDualAudioStructuredOnly pins the dual-audio sourcing contract:
// the structured Input.DualAudio flag is the only evidence, passed through
// regardless of what the text says. A "dual audio" mention in the names or
// the entry-wide notes never sets it — SeaDex notes describe every release in
// the entry and can even negate the marker ("lacks dual audio"), so text is
// unreliable per-release evidence.
func TestClassifyDualAudioStructuredOnly(t *testing.T) {
	tests := []struct {
		name string
		in   Input
		want bool
	}{
		{name: "structured flag with no text", in: Input{DualAudio: true}, want: true},
		{name: "structured flag wins over negating notes", in: Input{DualAudio: true, Notes: "lacks dual audio"}, want: true},
		{name: "name tag alone is not evidence", in: Input{Names: []string{"Show [Dual Audio]"}}, want: false},
		{name: "hyphenated name tag alone is not evidence", in: Input{Names: []string{"Show [Dual-Audio] 1080p"}}, want: false},
		{name: "notes mention alone is not evidence", in: Input{Notes: "dualaudio release"}, want: false},
		{name: "negated notes mention is not evidence", in: Input{Notes: "lacks dual audio"}, want: false},
		{name: "underscore-delimited name tag is not evidence", in: Input{Names: []string{"Show_1080p_Dual_Audio"}}, want: false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := classify(&tt.in).DualAudio; got != tt.want {
				t.Errorf("DualAudio = %v, want %v", got, tt.want)
			}
		})
	}
}

// TestGroupsOverlap pins the three-valued group-set comparison's contract: a known group
// shared between the sides (case/whitespace-insensitively) is proven overlap; all-known
// disjoint sets are proven divergence; the NoGroup sentinel (or any spelling variant, the
// empty string included) on BOTH sides is a match; an unknown member on ONE side makes an
// otherwise matchless comparison indeterminate; a known-known match wins outright even
// with unknown members alongside; and an empty side is always None, which no unknown
// member can hide a match against.
func TestGroupsOverlap(t *testing.T) {
	tests := []struct {
		name string
		a    []string
		b    []string
		want Overlap
	}{
		{name: "case and whitespace insensitive known match", a: []string{" SubsPlease "}, b: []string{"subsplease"}, want: OverlapKnown},
		{name: "disjoint known groups are proven divergence", a: []string{"PMR"}, b: []string{"LostYears"}, want: overlapNone},
		{name: "sentinel on both sides is a match", a: []string{""}, b: []string{NoGroup}, want: OverlapKnown},
		{name: "no-group spelling variants on both sides are a match", a: []string{"no-group"}, b: []string{"nogroup"}, want: OverlapKnown},
		{name: "sentinel on both sides beside known misses is a match", a: []string{"PMR", NoGroup}, b: []string{"LostYears", NoGroup}, want: OverlapKnown},
		{name: "unknown library side against a known set is unknown", a: []string{NoGroup}, b: []string{"LostYears"}, want: OverlapUnknown},
		{name: "known library side against an unknown set is unknown", a: []string{"SubsPlease"}, b: []string{NoGroup}, want: OverlapUnknown},
		{name: "unknown member beside a known miss is unknown", a: []string{"SubsPlease", NoGroup}, b: []string{"LostYears"}, want: OverlapUnknown},
		{name: "known-known match wins over unknown members", a: []string{NoGroup, "PMR"}, b: []string{"LostYears", " pmr "}, want: OverlapKnown},
		{name: "empty side never overlaps", a: nil, b: []string{"PMR"}, want: overlapNone},
		{name: "unknown member against an empty side is none", a: []string{NoGroup}, b: nil, want: overlapNone},
		{name: "both sides empty is none", a: nil, b: nil, want: overlapNone},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := GroupsOverlap(tc.a, tc.b); got != tc.want {
				t.Errorf("GroupsOverlap(%v, %v) = %v, want %v", tc.a, tc.b, got, tc.want)
			}
		})
	}
}

// TestClassifyKind covers the per-file-evidence-first remux -> encode -> unknown ladder in
// classifyKind: within one text source a delimiter-bounded remux token wins, then an
// encoder marker (codec token, CRF, bitrate, or a generic encode token, the weakest rung).
// The release names win for the file and the entry-wide notes only fill the gap when the
// names carry no marker, so a notes remux cannot override a per-file encode marker. The
// generic encode tokens are delimiter-bounded like the remux tokens, so a bare substring
// inside a longer word (reencode/encoder) is never a marker.
func TestClassifyKind(t *testing.T) {
	tests := []struct {
		name       string
		wantKind   Kind
		wantReason string
		in         Input
	}{
		{name: "remux from name", in: Input{Names: []string{"Show 1080p BDRemux"}}, wantKind: KindRemux, wantReason: "name/notes marker: remux"},
		{name: "remux from hyphenated bd-remux", in: Input{Names: []string{"Show 1080p BD-Remux"}}, wantKind: KindRemux, wantReason: "name/notes marker: remux"},
		{name: "remux from notes", in: Input{Notes: "best remux available"}, wantKind: KindRemux, wantReason: "name/notes marker: remux"},
		{name: "remuxed inflection from notes", in: Input{Notes: "remuxed from the JPBD"}, wantKind: KindRemux, wantReason: "name/notes marker: remux"},
		{name: "remux inside a longer word is not a marker", in: Input{Names: []string{"Show DreamRemuxer 1080p"}}, wantKind: KindUnknown, wantReason: "no remux or encode marker"},
		{name: "per-file encode marker wins over notes remux", in: Input{Names: []string{"Show 1080p x265"}, Notes: "grab the remux"}, wantKind: KindEncode, wantReason: "encoder marker: x265"},
		{name: "notes fill the gap when the name carries no marker", in: Input{Names: []string{"Show 1080p"}, Notes: "crf 18 encode"}, wantKind: KindEncode, wantReason: "encoder marker: crf"},
		{name: "encode from codec token", in: Input{Names: []string{"Show 1080p x265"}}, wantKind: KindEncode, wantReason: "encoder marker: x265"},
		{name: "encode from crf", in: Input{Names: []string{"Show CRF18"}}, wantKind: KindEncode, wantReason: "encoder marker: crf"},
		{name: "encode from dot-separated crf", in: Input{Names: []string{"Show.CRF.18.720p"}}, wantKind: KindEncode, wantReason: "encoder marker: crf"},
		{name: "encode from bitrate", in: Input{Names: []string{"Show 4500 kbps"}}, wantKind: KindEncode, wantReason: "encoder marker: bitrate"},
		{name: "encode from hyphen-joined bitrate", in: Input{Names: []string{"Show 4500-kbps"}}, wantKind: KindEncode, wantReason: "encoder marker: bitrate"},
		{name: "encode from dot-joined bitrate", in: Input{Names: []string{"Show.4500.kbps"}}, wantKind: KindEncode, wantReason: "encoder marker: bitrate"},
		{name: "encode from mbps bitrate", in: Input{Names: []string{"Show 12 mbps"}}, wantKind: KindEncode, wantReason: "encoder marker: bitrate"},
		{name: "encode from compact bitrate without separator", in: Input{Names: []string{"Show 4500kbps"}}, wantKind: KindEncode, wantReason: "encoder marker: bitrate"},
		{name: "mediainfo codec alone is not encode evidence", in: Input{Names: []string{"Show S01E01"}, VideoCodec: "AVC"}, wantKind: KindUnknown, wantReason: "no remux or encode marker"},
		{name: "mediainfo codec does not shadow a written remux marker", in: Input{Names: []string{"Show 1080p Remux"}, VideoCodec: "HEVC"}, wantKind: KindRemux, wantReason: "name/notes marker: remux"},
		{name: "written codec token stays encode evidence with mediainfo present", in: Input{Names: []string{"Show 1080p x264"}, VideoCodec: "HEVC"}, wantKind: KindEncode, wantReason: "encoder marker: x264"},
		{name: "notes codec token fills the kind gap", in: Input{Names: []string{"Show 1080p"}, Notes: "x265"}, wantKind: KindEncode, wantReason: "encoder marker: x265"},
		{name: "encode from generic encode token", in: Input{Names: []string{"Show S01 1080p encode"}}, wantKind: KindEncode, wantReason: "encoder marker: encode"},
		{name: "encode from encoded token", in: Input{Names: []string{"Show 1080p [Encoded]"}}, wantKind: KindEncode, wantReason: "encoder marker: encode"},
		{name: "encode from bdrip token", in: Input{Names: []string{"Show BDRip 1080p"}}, wantKind: KindEncode, wantReason: "encoder marker: encode"},
		{name: "bd ripper is not an encode marker", in: Input{Names: []string{"Show BD Ripper 1080p"}}, wantKind: KindUnknown, wantReason: "no remux or encode marker"},
		{name: "bd ripped is not an encode marker", in: Input{Names: []string{"Show BDRipped"}}, wantKind: KindUnknown, wantReason: "no remux or encode marker"},
		{name: "notes fill the gap with a generic encode token", in: Input{Names: []string{"Show 1080p"}, Notes: "a solid encode"}, wantKind: KindEncode, wantReason: "encoder marker: encode"},
		{name: "remux token wins over a generic encode token", in: Input{Names: []string{"Show BD-Remux encode 1080p"}}, wantKind: KindRemux, wantReason: "name/notes marker: remux"},
		{name: "reencode is not an encode marker", in: Input{Names: []string{"Show reencode 1080p"}}, wantKind: KindUnknown, wantReason: "no remux or encode marker"},
		{name: "reencoded is not an encode marker", in: Input{Names: []string{"Show reencoded 1080p"}}, wantKind: KindUnknown, wantReason: "no remux or encode marker"},
		// Plural forms count: the notes field is prose, where the plural is the natural
		// spelling, so a release whose only kind evidence is a plural statement would
		// otherwise classify unknown - understating the `kind` attribute
		// and the report row, and letting filters.exclude_remux pass a stated
		// remux through.
		{name: "plural remuxes in notes is a remux marker", in: Input{Names: []string{"Show 1080p"}, Notes: "both remuxes are from the JPBD"}, wantKind: KindRemux, wantReason: "name/notes marker: remux"},
		{name: "plural encodes in notes is an encode marker", in: Input{Names: []string{"Show 1080p"}, Notes: "the encodes are fine"}, wantKind: KindEncode, wantReason: "encoder marker: encode"},
		// The plural tail must not admit a bare in-word substring: these stay
		// unmatched exactly as the singular forms above do.
		{name: "remuxs is not a remux marker", in: Input{Names: []string{"Show remuxs 1080p"}}, wantKind: KindUnknown, wantReason: "no remux or encode marker"},
		{name: "encodesomething is not an encode marker", in: Input{Names: []string{"Show encodesomething 1080p"}}, wantKind: KindUnknown, wantReason: "no remux or encode marker"},
		{name: "encoder is not an encode marker", in: Input{Names: []string{"Show 1080p encoder notes"}}, wantKind: KindUnknown, wantReason: "no remux or encode marker"},
		{name: "underscore-delimited bdremux", in: Input{Names: []string{"Show_1080p_BDRemux"}}, wantKind: KindRemux, wantReason: "name/notes marker: remux"},
		{name: "underscore-delimited crf", in: Input{Names: []string{"Show_CRF18"}}, wantKind: KindEncode, wantReason: "encoder marker: crf"},
		{name: "underscore-delimited bitrate", in: Input{Names: []string{"Show_4500_kbps"}}, wantKind: KindEncode, wantReason: "encoder marker: bitrate"},
		{name: "unknown when no marker", in: Input{Names: []string{"Show 1080p"}}, wantKind: KindUnknown, wantReason: "no remux or encode marker"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got := classify(&tc.in)
			if got.Kind != tc.wantKind {
				t.Errorf("Kind = %q, want %q", got.Kind, tc.wantKind)
			}
			if got.Reason != tc.wantReason {
				t.Errorf("Reason = %q, want %q", got.Reason, tc.wantReason)
			}
		})
	}
}

// TestClassifyCodec covers codec detection:
// x265/HEVC and x264/AVC
// tokens normalize to the canonical family, the authoritative MediaInfo codec
// wins over a conflicting name token, a name marker wins over a conflicting
// entry-wide notes marker (matching the Kind reason's precedence), the notes
// fill the gap when the name carries no marker, and an absent marker yields "".
func TestClassifyCodec(t *testing.T) {
	tests := []struct {
		name string
		want string
		in   Input
	}{
		{name: "x265 from name", in: Input{Names: []string{"Show 1080p x265"}}, want: "x265"},
		{name: "hevc token maps to x265", in: Input{Names: []string{"Show HEVC"}}, want: "x265"},
		{name: "x264 from name", in: Input{Names: []string{"Show 720p x264"}}, want: "x264"},
		{name: "avc token maps to x264", in: Input{Names: []string{"Show AVC"}}, want: "x264"},
		{name: "bare h265 token maps to x265", in: Input{Names: []string{"Show 1080p h265"}}, want: "x265"},
		{name: "bare h264 token maps to x264", in: Input{Names: []string{"Show 720p h264"}}, want: "x264"},
		{name: "x265 family wins when both families are present", in: Input{Names: []string{"Show x264 x265"}}, want: "x265"},
		{name: "AV1 from name", in: Input{Names: []string{"[FLAV1N] Show - 01 (BD 1080p AV1 Opus).mkv"}}, want: "AV1"},
		{name: "mediainfo AV1 wins over name", in: Input{Names: []string{"Show x265"}, VideoCodec: "AV1"}, want: "AV1"},
		{name: "mediainfo codec wins over name", in: Input{Names: []string{"Show x264"}, VideoCodec: "HEVC"}, want: "x265"},
		{name: "name marker wins over conflicting notes", in: Input{Names: []string{"Show 1080p x264"}, Notes: "an x265 encode also exists"}, want: "x264"},
		{name: "notes fill the gap when name has no marker", in: Input{Names: []string{"Show 1080p"}, Notes: "x265 encode"}, want: "x265"},
		{name: "no codec marker", in: Input{Names: []string{"Show 1080p"}}, want: ""},
		{name: "dotted h.265 token from name", in: Input{Names: []string{"Show 1080p H.265"}}, want: "x265"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := classify(&tc.in).Codec; got != tc.want {
				t.Errorf("Codec = %q, want %q", got, tc.want)
			}
		})
	}
}

// TestClassifyTrackerType covers the obtainability class Classify reads from
// the canonical tracker vocabulary (tracker.TypeOf): public/private/unknown
// mapping, including case/whitespace insensitivity and the empty-string miss.
// The vocabulary's own contract (aliases, the AnimeBytes predicate, the host
// gates) is pinned in internal/tracker; this test pins the wiring.
func TestClassifyTrackerType(t *testing.T) {
	trackerTests := []struct {
		label string
		want  tracker.Type
	}{
		{label: "Nyaa", want: tracker.Public},
		{label: "AnimeTosho", want: tracker.Public},
		{label: "RuTracker", want: tracker.Public},
		{label: "AB", want: tracker.Private},
		{label: "AnimeBytes", want: tracker.Private},
		{label: "  ", want: tracker.Unknown},
		{label: "SomeRandomTracker", want: tracker.Unknown},
		{label: "beyondhd", want: tracker.Unknown},
		{label: "ptp", want: tracker.Unknown},
	}
	for _, tc := range trackerTests {
		if got := classify(&Input{Tracker: tc.label}).TrackerType; got != tc.want {
			t.Errorf("TrackerType(%q) = %q, want %q", tc.label, got, tc.want)
		}
	}
}

// TestResolutionRank: a resolution ranks by its height, and none is below all.
func TestResolutionRank(t *testing.T) {
	tests := []struct {
		res  string
		want int
	}{
		{res: "2160p", want: 2160},
		{res: "1440p", want: 1440},
		{res: "1080p", want: 1080},
		{res: "720p", want: 720},
		{res: "480p", want: 480},
		{res: "576p", want: 576},
		{res: "", want: 0},
	}
	for _, tc := range tests {
		if got := ResolutionRank(tc.res); got != tc.want {
			t.Errorf("ResolutionRank(%q) = %d, want %d", tc.res, got, tc.want)
		}
	}
}

// TestClassifyUnrecognizedVideoCodecFallsBackToText: a non-empty MediaInfo codec
// outside the known families (VP9) must not short-circuit codec detection — the classifier falls back
// to the name/notes text, and with no text marker either the codec stays empty
// (KindUnknown, never a wrong guess).
func TestClassifyUnrecognizedVideoCodecFallsBackToText(t *testing.T) {
	got := classify(&Input{Names: []string{"Show 1080p x265"}, VideoCodec: "VP9"})
	if got.Codec != "x265" {
		t.Errorf("Codec = %q, want x265 (unrecognized MediaInfo codec must fall back to name detection)", got.Codec)
	}

	got = classify(&Input{Names: []string{"Show 1080p"}, VideoCodec: "VP9"})
	if got.Codec != "" {
		t.Errorf("Codec = %q, want empty for an unrecognized codec with no name marker", got.Codec)
	}
	if got.Kind != KindUnknown {
		t.Errorf("Kind = %q, want %q when no codec or remux marker is present", got.Kind, KindUnknown)
	}
}

// TestNormalizeGroupFoldsNoGroupVariants pins the no-group spelling fold: every
// documented variant (NOGRP, NoGroup, no-group, no_group, "no group", any
// casing) normalizes to the same value as the canonical NoGroup, so a SeaDex
// side and a library side spelling "no group" differently still compare equal.
func TestNormalizeGroupFoldsNoGroupVariants(t *testing.T) {
	want := NormalizeGroup(NoGroup)
	variants := []string{
		"NOGRP", "nogrp", "NoGroup", "nogroup", "NOGROUP",
		"no-group", "No-Group", "no_group", "NO_GROUP", "no group", "No Group",
		" NOGRP ", "",
	}
	for _, v := range variants {
		if got := NormalizeGroup(v); got != want {
			t.Errorf("NormalizeGroup(%q) = %q, want %q", v, got, want)
		}
	}
	if got := NormalizeGroup(" SubsPlease "); got != "subsplease" {
		t.Errorf("NormalizeGroup(SubsPlease) = %q, want subsplease", got)
	}
}

// TestNormalizeGroupStripsSeaDexLabelDecoration pins the label shapes measured
// on the live SeaDex catalogue whose bare name is what the arrs parse from the
// same files: a delimiter wrapper or a trailing delimiter, and a
// whitespace-separated trailing parenthetical qualifier.
func TestNormalizeGroupStripsSeaDexLabelDecoration(t *testing.T) {
	tests := []struct{ label, want string }{
		{label: "-ZR-", want: "zr"},
		{label: "-KS-", want: "ks"},
		{label: "kej_", want: "kej"},
		{label: "succ_", want: "succ"},
		{label: "Baws (1080p SDR)", want: "baws"},
		{label: "Baws (4k HDR)", want: "baws"},
		{label: "Iznjie Biznjie (BD)", want: "iznjie biznjie"},
		{label: " -ZR- ", want: "zr"},
		{label: "-Baws (4k HDR)-", want: "baws"},
		{label: "Baws (BD) (4k HDR)", want: "baws"},
		{label: "-No-Group-", want: NormalizeGroup(NoGroup)},
	}
	for _, tc := range tests {
		if got := NormalizeGroup(tc.label); got != tc.want {
			t.Errorf("NormalizeGroup(%q) = %q, want %q", tc.label, got, tc.want)
		}
	}
}

// TestNormalizeGroupKeepsRealNames pins the labels whose punctuation is part of
// the name: inner delimiters and symbols, a trailing symbol outside the
// delimiter alphabet, a parenthesis not separated by whitespace, a qualifier
// with nested or unbalanced parentheses, non-ASCII letters and numbers, and
// labels made only of punctuation. Each only folds case.
func TestNormalizeGroupKeepsRealNames(t *testing.T) {
	labels := []string{
		"Erai-raws", "Okay-Subs", "Bunny-Apocalypse", "A&C", "GSK_kun", "E.N.D",
		"SubsPlus+", "cal@izuAnime", "Team ONIBE", "Yūrei", "7³ACG", "μtw-Kaleido",
		"Shirσ", "GetNasu'd", "No.0.Is.No.1.In.My.Heart", "Delicio.us",
		"VCB-Studio | Underwater", "Anime-Koi & MTBB", "Lv.99 Villain",
		"Foo(BD)", "(BD)", "Foo (a (b))", "a (b) c)", "-__-'", "_", "Hi10p-Meakes",
	}
	for _, label := range labels {
		if got, want := NormalizeGroup(label), strings.ToLower(label); got != want {
			t.Errorf("NormalizeGroup(%q) = %q, want %q", label, got, want)
		}
	}
}

// TestGroupsOverlapMatchesDecoratedSeaDexLabel pins the comparison the
// normalization exists for: a library holding the group the arr parsed reads
// as holding the SeaDex group the label decorates.
func TestGroupsOverlapMatchesDecoratedSeaDexLabel(t *testing.T) {
	tests := []struct{ seadex, library string }{
		{seadex: "-ZR-", library: "ZR"},
		{seadex: "-KS-", library: "KS"},
		{seadex: "Baws (1080p SDR)", library: "Baws"},
	}
	for _, tc := range tests {
		if got := GroupsOverlap([]string{tc.seadex}, []string{tc.library}); got != OverlapKnown {
			t.Errorf("GroupsOverlap([%q], [%q]) = %v, want OverlapKnown", tc.seadex, tc.library, got)
		}
	}
}

// TestClassifyResolution: a height is read from the names alone, never from the
// entry-wide notes, and a longer token that holds one states none.
func TestClassifyResolution(t *testing.T) {
	tests := []struct {
		name string
		want string
		in   Input
	}{
		{name: "2160p from name", in: Input{Names: []string{"Show 2160p HEVC"}}, want: "2160p"},
		{name: "1440p from name", in: Input{Names: []string{"Show 1440p"}}, want: "1440p"},
		{name: "1080p from name", in: Input{Names: []string{"Show 1080p"}}, want: "1080p"},
		{name: "720p from name", in: Input{Names: []string{"Show 720p"}}, want: "720p"},
		{name: "480p from name", in: Input{Names: []string{"Show 480p"}}, want: "480p"},
		{name: "notes give none", in: Input{Names: []string{"Show"}, Notes: "the 720p is better"}, want: ""},
		{name: "no resolution marker", in: Input{Names: []string{"Show HEVC"}}, want: ""},
		{name: "resolution inside a longer token is not a marker", in: Input{Names: []string{"Show x1080py"}}, want: ""},
		{name: "underscore-delimited resolution", in: Input{Names: []string{"Show_1080p_x265"}}, want: "1080p"},
		{name: "bracketed BD_1080p tag", in: Input{Names: []string{"Show [BD_1080p]"}}, want: "1080p"},
		{name: "compact BD1080p spelling", in: Input{Names: []string{"Show [BD1080p]"}}, want: "1080p"},
		{name: "preceding digit is not a resolution boundary", in: Input{Names: []string{"Show 21080p"}}, want: ""},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := classify(&tc.in).Resolution; got != tc.want {
				t.Errorf("Resolution = %q, want %q", got, tc.want)
			}
		})
	}
}

// TestClassifyUnderscoreDelimitedName pins the underscore-normalization fix
// across the full fingerprint at once: a raw scene name delimited entirely by
// underscores (the shape Go regexp word boundaries cannot tokenize) must
// yield the same Release an equivalent space-delimited name does — resolution,
// kind, and reason together, not merely no-panic behavior. The Dual_Audio name
// tag stays inert: dual-audio is sourced only from the structured input flag,
// never from text.
func TestClassifyUnderscoreDelimitedName(t *testing.T) {
	got := classify(&Input{Names: []string{"Show_1080p_BDRemux_Dual_Audio"}})
	if got.Resolution != "1080p" {
		t.Errorf("Resolution = %q, want 1080p", got.Resolution)
	}
	if got.Kind != KindRemux {
		t.Errorf("Kind = %q, want %q", got.Kind, KindRemux)
	}
	if got.Reason != "name/notes marker: remux" {
		t.Errorf("Reason = %q, want name/notes marker: remux", got.Reason)
	}
	if got.DualAudio {
		t.Error("DualAudio = true, want false: a name tag is not structured dual-audio evidence")
	}
}

// TestClassifyTrackerPassthrough pins the Tracker field's passthrough
// contract in Classify: the raw source tracker label is whitespace-trimmed
// but otherwise preserved verbatim (casing and unknown names included), since
// the field is serialized into findings and log attributes as the source
// spelled it while classification happens separately via TrackerType.
func TestClassifyTrackerPassthrough(t *testing.T) {
	tests := []struct {
		in   string
		want string
	}{
		{in: " Nyaa ", want: "Nyaa"},
		{in: "AB", want: "AB"},
		{in: "  ", want: ""},
		{in: "SomeRandomTracker", want: "SomeRandomTracker"},
	}
	for _, tc := range tests {
		if got := classify(&Input{Tracker: tc.in}).Tracker; got != tc.want {
			t.Errorf("Classify(Tracker: %q).Tracker = %q, want %q", tc.in, got, tc.want)
		}
	}
}

// TestClassifyMultiNameEvidence pins Classify's whole-Names-list evidence
// aggregation: markers carried only by a LATER element of the Names slice
// (the shape classify.TorrentFileNames and library's sceneName+relPath pair
// produce) must still classify - resolution, kind, and codec together - so a
// regression to reading only Names[0] cannot survive. The existing tables all
// pass a single name, and classify's own multi-file test carries its marker
// in the first element, so only this test covers the later-element direction.
func TestClassifyMultiNameEvidence(t *testing.T) {
	got := classify(&Input{Names: []string{"Show S01E01", "Show S01E02 1080p BDRemux x265"}})
	if got.Resolution != "1080p" {
		t.Errorf("Resolution = %q, want 1080p from a later Names element", got.Resolution)
	}
	if got.Kind != KindRemux {
		t.Errorf("Kind = %q, want %q from a later Names element", got.Kind, KindRemux)
	}
	if got.Codec != "x265" {
		t.Errorf("Codec = %q, want x265 from a later Names element", got.Codec)
	}
}

// TestClassifyEarlierNameEvidenceRetained pins the evidence accumulator's
// retention contract: markers observed in an EARLIER Names element survive
// marker-less later elements (each observe call ORs into the accumulated flags, never
// overwrites them). TestClassifyMultiNameEvidence covers only the later-element pickup
// direction, so a per-element re-evaluation (last element wins) passes it; this covers
// the retention direction.
func TestClassifyEarlierNameEvidenceRetained(t *testing.T) {
	got := classify(&Input{Names: []string{"Show S01E01 1080p BDRemux x265", "Show S01E02"}})
	if got.Resolution != "1080p" {
		t.Errorf("Resolution = %q, want 1080p retained from the first Names element", got.Resolution)
	}
	if got.Kind != KindRemux {
		t.Errorf("Kind = %q, want %q retained from the first Names element", got.Kind, KindRemux)
	}
	if got.Codec != "x265" {
		t.Errorf("Codec = %q, want x265 retained from the first Names element", got.Codec)
	}
}

func TestNamesGroup(t *testing.T) {
	for _, tc := range []struct {
		text, group string
		want        bool
	}{
		{"-ZR- ", "-ZR-", true},
		{"[FFF] and MTBB ", "FFF", true},
		{"FFF-Remux ", "FFF", false},
		{"FFF-Remux ", "FFF-Remux", true},
		{"Not-CBT ", "CBT", false},
		{"Baws (4k HDR)+hydes ", "hydes", true},
		{"The samurai's cut ", "sam", false},
	} {
		if got := NamesGroup(tc.text, tc.group); got != tc.want {
			t.Errorf("NamesGroup(%q, %q) = %t, want %t", tc.text, tc.group, got, tc.want)
		}
	}
}
