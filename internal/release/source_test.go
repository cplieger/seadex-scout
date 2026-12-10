package release

import "testing"

// TestParseSource pins the source reading against the TRaSH Guides and Sonarr
// rules ParseSource cites, on real SeaDex name shapes and their edge cases.
func TestParseSource(t *testing.T) {
	tests := []struct {
		name, text string
		want       Source
	}{
		{"Bluray word", "Show S04E01 2022 1080p Bluray REMUX AVC -ZR-.mkv", SourceBluray},
		{"Blu-ray hyphenated", "[Grp] Show [Blu-ray][1080p]", SourceBluray},
		{"BD in brackets", "[smol] Monogatari - S08E02 (BD 1080p HEVC Opus) [2F60C34A].mkv", SourceBluray},
		{"BD compact with resolution", "[Grp] Show - 01 [BD1080p].mkv", SourceBluray},
		{"BDRip", "[Grp] Show - 01 [BDRip 1080p x265].mkv", SourceBluray},
		{"BD-Remux", "Show.S01E01.1080p.BD-Remux.mkv", SourceBluray},
		{"HD-DVD is Blu-ray, not DVD", "Show HD-DVD 1080p.mkv", SourceBluray},
		{"region disc prefix", "Show S01E01 ITBD Remux 1080p.mkv", SourceBluray},
		{"Web Preview inside a BD release", "Show - Web Preview 01 [BD 1080p AAC].mkv", SourceBluray},
		{"last token wins over an earlier DVD", "Show (BD&DVD CM) [BDRip 1080p].mkv", SourceBluray},
		{"CRC starting with BD reads nothing", "[Grp] Show - 01 (1080p) [BD3390B4].mkv", ""},
		{"group name containing Bluray reads nothing", "[BlurayDesuYo] Show - 01 (1080p).mkv", ""},
		{"WEB-DL", "Show.S01E01.1080p.CR.WEB-DL.AAC2.0.H.264-VARYG.mkv", SourceWebDL},
		{"bare WEB in capitals", "[LostYears] Railgun T - 02 (WEB 1080p x264 10-bit AAC) [94794818].mkv", SourceWebDL},
		{"last token wins over an earlier BluRay", "Show.1080p.BluRay.WEB-DL.mkv", SourceWebDL},
		{"lowercase web is a word", "Show - the web of lies (1080p).mkv", ""},
		{"Web group name reads nothing", "[U3-Web] Show - 01 (1080p).mkv", ""},
		{"German DL alone reads nothing", "Show S01E01 German DL 1080p.mkv", ""},
		{"WEBRip", "TRIGUN.STAMPEDE.S01E01.1080p.WEBRip.x265-ZeroBuild.mkv", SourceWebRip},
		{"WEB-Rip hyphenated", "Show - 01 [WEB-Rip 720p].mkv", SourceWebRip},
		{"HDTV", "[xDTK] Divine Gate - 07 [HDTV-720p] [Dual-Audio].mkv", SourceTV},
		{"DVDRip", "[Pookie] Air Gear - 01 [DVDRip 768x576 x264 FLAC].mkv", SourceDVD},
		{"region DVD", "Show - 01 [R2DVD 480p].mkv", SourceDVD},
		{"no source token", "[SubsPlease] Show - 01 (1080p) [EBC6B5E1].mkv", ""},
		{"empty", "", ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := ParseSource(tt.text); got != tt.want {
				t.Errorf("ParseSource(%q) = %q, want %q", tt.text, got, tt.want)
			}
		})
	}
}
