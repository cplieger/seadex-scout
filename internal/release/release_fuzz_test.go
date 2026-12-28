package release

import (
	"regexp"
	"strings"
	"testing"

	"github.com/cplieger/seadex-scout/internal/tracker"
)

// reFrameOnly is a name with 1920x1080 and no other digit pair a resolution
// could be read from.
var reFrameOnly = regexp.MustCompile(`^[^0-9]*[0-9]{0,2}[^0-9]* \(BDRip 1920x1080 [^0-9]*[0-9]{0,2}[^0-9]*\)$`)

// FuzzClassify fuzzes the pure classifier over untrusted SeaDex/arr strings (release
// names, entry notes, group, tracker, MediaInfo codec) and asserts the bounded-output and
// cross-function invariants compare and audit rely on, each stated at its own assertion.
// Two worth naming: the classified group always matches its own raw group under
// GroupsOverlap (a known group matches itself, and an untagged release normalizes to the
// NoGroup sentinel on both sides, which is a match), and no text can set DualAudio, whose
// only source is the structured input flag left unset here.
func FuzzClassify(f *testing.F) {
	f.Add("Show 1080p BDRemux [Dual Audio]", "best remux available", "PMR", "Nyaa", "")
	f.Add("Show x265 crf18", "", "", "AB", "HEVC")
	f.Add("", "", "", "", "")
	f.Add("Show.720p.AVC.4500 kbps", "notes", "NOGRP", "SomeTracker", "")
	f.Add("Individual Circumstances 2160p", "", "  ", "animetosho", "h.264")
	f.Add("Show S01 PREMUX 1080p", "", "PMR", "Nyaa", "")
	f.Add("Show 1080p x265", "grab the remux", "LostYears", "AB", "")
	f.Add("Show 480p", "crf 18 encode", "no_group", "RuTracker", "avc")
	f.Add("[-ZR-] Show - 01 [1080p].mkv", "", "-ZR-", "Nyaa", "")
	f.Add("Show 2160p", "", "Baws (4k HDR)", "AB", "HEVC")
	f.Add("Show", "", "-__-'", "Nyaa", "")
	f.Add("Show - 01 (BDRip 1920x1080 Hi10 FLAC)", "", "Arid", "Nyaa", "")
	f.Add("Show - 01 [Source 720x480 1920x1080]", "1280x720", "Grp", "Nyaa", "")
	f.Fuzz(func(t *testing.T, name, notes, group, trackerName, codec string) {
		rel := Classify(&Input{Names: []string{name}, Notes: notes, Group: group, Tracker: trackerName, VideoCodec: codec})

		switch rel.Kind {
		case KindRemux, KindEncode, KindUnknown:
		default:
			t.Errorf("Kind = %q outside the enum", rel.Kind)
		}
		switch rel.TrackerType {
		case tracker.Public, tracker.Private, tracker.Unknown:
		default:
			t.Errorf("TrackerType = %q outside the enum", rel.TrackerType)
		}
		if rel.Codec != "" && rel.Codec != "x265" && rel.Codec != "x264" {
			t.Errorf("Codec = %q, want one of \"\", x265, x264", rel.Codec)
		}
		switch rel.Resolution {
		case "", "2160p", "1440p", "1080p", "720p", "480p":
		default:
			t.Errorf("Resolution = %q outside the parsed set", rel.Resolution)
		}
		if rel.Resolution != "" && ResolutionRank(rel.Resolution) <= 0 {
			t.Errorf("ResolutionRank(%q) = %d, want > 0 for a parsed resolution", rel.Resolution, ResolutionRank(rel.Resolution))
		}
		// A lone frame size gives its resolution, and a stated one wins over it.
		if reFrameOnly.MatchString(name) {
			if rel.Resolution != "1080p" {
				t.Errorf("Resolution = %q for the frame size alone in %q, want 1080p", rel.Resolution, name)
			}
			stated := Classify(&Input{Names: []string{name, "[720p]"}, Notes: notes})
			if stated.Resolution != "720p" {
				t.Errorf("Resolution = %q for %q beside a stated 720p, want 720p", stated.Resolution, name)
			}
		}
		if rel.Group == "" {
			t.Errorf("Group is empty for raw group %q; the NOGRP fallback must always apply", group)
		}
		if rel.Reason == "" {
			t.Error("Reason is empty; every classification must record why")
		}
		if rel.DualAudio {
			t.Errorf("DualAudio = true from text alone (name %q, notes %q); the structured input flag is the only source", name, notes)
		}

		ng := NormalizeGroup(rel.Group)
		if ng == "" {
			t.Errorf("NormalizeGroup(%q) = empty; a classified group must normalize non-empty", rel.Group)
		}
		if NormalizeGroup(ng) != ng {
			t.Errorf("NormalizeGroup not idempotent: %q -> %q", ng, NormalizeGroup(ng))
		}
		if overlap := GroupsOverlap([]string{rel.Group}, []string{group}); overlap != OverlapKnown {
			t.Errorf("classified group %q against its own raw group %q = %v, want OverlapKnown", rel.Group, group, overlap)
		}

		// Contract: per-file name evidence wins for the file, so a
		// delimiter-bounded remux token in the NAME must always classify remux
		// (a space-bounded token is a conservative sufficient condition that
		// does not reimplement the production tokenizer).
		if strings.Contains(" "+strings.ToLower(name)+" ", " remux ") && rel.Kind != KindRemux {
			t.Errorf("bounded remux marker in name but Kind = %q", rel.Kind)
		}
	})
}
