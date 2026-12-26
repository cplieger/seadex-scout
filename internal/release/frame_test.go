package release

import "testing"

// TestClassifyReadsAFrameSize uses names as SeaDex lists them.
func TestClassifyReadsAFrameSize(t *testing.T) {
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
		"[Group] Show - 01 [Source 720x480 1920x1080].mkv":                           "",
		"[Group] Show - 01 [1080x264 1920x1080].mkv":                                 "1080p",
		"[Group] Show - 01 [1280x7200].mkv":                                          "",
	} {
		t.Run(name, func(t *testing.T) {
			if got := Classify(&Input{Names: []string{name}}).Resolution; got != want {
				t.Errorf("Resolution = %q, want %q", got, want)
			}
		})
	}
}

// TestAStatedResolutionWinsOverAFrameSize: a pack whose files state 1080p is
// 1080p whatever frame size an earlier file or its notes name.
func TestAStatedResolutionWinsOverAFrameSize(t *testing.T) {
	const menu, episode, frame = "[Group] Show - Menu [1280x720].mkv", "[Group] Show - 01 [1080p].mkv", "[Group] Show - 01 [1920x1080].mkv"
	for name, tc := range map[string]struct {
		names []string
		notes string
		want  string
	}{
		"frame size first":             {names: []string{menu, episode}, want: "1080p"},
		"frame size last":              {names: []string{episode, menu}, want: "1080p"},
		"frame sizes alone, the first": {names: []string{menu, frame}, want: "720p"},
		"names over notes":             {names: []string{frame}, notes: "the 720p one", want: "1080p"},
		"frame size in the notes":      {names: []string{"[Group] Show - 01.mkv"}, notes: "1920x1080", want: ""},
	} {
		t.Run(name, func(t *testing.T) {
			if got := Classify(&Input{Names: tc.names, Notes: tc.notes}).Resolution; got != tc.want {
				t.Errorf("Resolution = %q, want %q", got, tc.want)
			}
		})
	}
}
