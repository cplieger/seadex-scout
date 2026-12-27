package release

import "testing"

// TestParseWords: each family is read in the spellings SeaDex's file names use,
// as one word, and only where the names agree.
func TestParseWords(t *testing.T) {
	for name, tc := range map[string]struct {
		names []string
		want  Words
	}{
		"a web release": {
			names: []string{"[Erai-raws] Show - 10 [1080p CR WEB-DL AVC AAC][MultiSub][DB2B862C].mkv"},
			want:  Words{Service: "CR", Video: "x264", Audio: "AAC"},
		},
		"an encode with its depth in one word": {
			names: []string{"[G] Show - 01 [Ma10p_1080p][x265_flac].mkv"},
			want:  Words{Video: "x265", Depth: "10bit", Audio: "FLAC"},
		},
		"Hi10P and AVC": {
			names: []string{"Show S01E01 (BD 1080p AVC Hi10P Opus).mkv"},
			want:  Words{Video: "x264", Depth: "10bit", Audio: "Opus"},
		},
		"H.265 with dots and Dolby Digital Plus": {
			names: []string{"Show.S01E01.1080p.NF.WEB-DL.DDP2.0.H.265-G.mkv"},
			want:  Words{Service: "NF", Video: "x265", Audio: "EAC3"},
		},
		"AV1 beside a lossless track": {
			names: []string{"Show S01E01 (BD 1080p AV1 TrueHD FLAC).mkv"},
			want:  Words{Video: "AV1", Audio: "TrueHD"},
		},
		"DTS-HD MA":                   {names: []string{"Show - 01 [BD Remux DTS-HD MA].mkv"}, want: Words{Audio: "DTS"}},
		"AC3 is not EAC3":             {names: []string{"Show - 01 (DVD AC3).mkv", "Show - 02 (DVD AC-3).mkv"}, want: Words{Audio: "AC3"}},
		"a name without one abstains": {names: []string{"Show - 01 (x264).mkv", "Show - 02.mkv"}, want: Words{Video: "x264"}},
		"names that disagree":         {names: []string{"Show - 01 (x264 FLAC).mkv", "Show - 02 (x265 AAC).mkv"}, want: Words{}},
		"words inside other words":    {names: []string{"Scream Conflict AAAV1 Mdts - 01.mkv"}, want: Words{}},
	} {
		t.Run(name, func(t *testing.T) {
			if got := ParseWords(tc.names); got != tc.want {
				t.Errorf("ParseWords(%q) = %+v, want %+v", tc.names, got, tc.want)
			}
		})
	}
}

// TestStatesQuality: a resolution or a DVD is a quality Sonarr reads; a source
// alone is none.
func TestStatesQuality(t *testing.T) {
	for title, want := range map[string]bool{
		"Show S01 1080p BluRay [G]": true, "Show S01 1920x1080 [G]": false, "Show S01 DVD [G]": true, "Show S01 BluRay [G]": false, "Show S01 [G]": false,
	} {
		if got := StatesQuality(title); got != want {
			t.Errorf("StatesQuality(%q) = %v, want %v", title, got, want)
		}
	}
}
