package release

import "testing"

// TestDetectResolutionReadsAFrameSize uses names as SeaDex lists them.
func TestDetectResolutionReadsAFrameSize(t *testing.T) {
	for name, want := range map[string]string{
		"[Arid] 5 Centimeters per Second (BDRip 1920x1080 Hi10 FLAC) [FD8B6FF2].mkv": "1080p",
		"[Guin] Claymore 01 (BD 1280x716 HEVC FLAC) [CA612979].mkv":                  "720p",
		"[Orphan-M74] Kaitei 3-man Mile (1280 x 544) [C5C78113].mkv":                 "",
		"[Orphan-M74] Kaitei 3-man Mile (1280x544) [C5C78113].mkv":                   "720p",
		"[Kagura] Urusei Yatsura - 001&002 [BDRip 1280x960 x264 Hi10P FLAC].mkv":     "720p",
		"Azumanga Daioh - Eyecatches [BD-DVDRip 1440x1080 x265 FLAC].mkv":            "1080p",
		"[Group] Show - 01 [DVDRip 848x480 x264 AC3].mkv":                            "480p",
		"[Group] Show - 01 [DVDRip 720x576 x264 AC3].mkv":                            "",
		"[Group] Show - 01 [720p 1920x1080].mkv":                                     "720p",
		"[Group] Show - 01 [BD 1080x264 FLAC].mkv":                                   "",
		"[Group] Show - 01 [BD 1600x900].mkv":                                        "",
		"[Group] Show - 01 [BD 3200x1800].mkv":                                       "",
		"[Group] Show - 01 [540p from 1280x720].mkv":                                 "",
		"[Group] Show - 01 [1080x264] [1920x1080].mkv":                               "1080p",
		"[Group] Show - 01 [Source 720x480] [Output 1920x1080].mkv":                  "",
		"[Group] Show 4x02 [WEB].mkv":                                                "",
	} {
		if got := detectResolution(name); got != want {
			t.Errorf("detectResolution(%q) = %q, want %q", name, got, want)
		}
	}
}
