package release

import "testing"

// TestClassifyWords: each family is read in the spellings SeaDex's file names use,
// as one word, and only where most of the names state it.
func TestClassifyWords(t *testing.T) {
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
		"what most names state":       {names: []string{"Show - 01 (x265 FLAC).mkv", "Show - 02 (x265 AAC).mkv", "Show - 03 (x264).mkv"}, want: Words{Video: "x265"}},
		"names that disagree":         {names: []string{"Show - 01 (x264 FLAC).mkv", "Show - 02 (x265 AAC).mkv"}, want: Words{}},
		"words inside other words":    {names: []string{"Scream Conflict AAAV1 Mdts - 01.mkv", "Show S01E10 Bits 110 bits [Shima10Project].mkv"}, want: Words{}},
	} {
		t.Run(name, func(t *testing.T) {
			if got := classify(&Input{Names: tc.names}).Words; got != tc.want {
				t.Errorf("the words of %q = %+v, want %+v", tc.names, got, tc.want)
			}
		})
	}
}

// TestTitleReadsTheSourceFamily: every spelling of one source is one family, in
// the word a title is given for it.
func TestTitleReadsTheSourceFamily(t *testing.T) {
	for title, want := range map[string]Source{
		"[Grp] Show - 01 [BDRip 1080p x265].mkv":          SourceBluray,
		"Show S01E01 ITBD Remux 1080p.mkv":                SourceBluray,
		"Show.2018.UHD.REMUX.2160p.HEVC.mkv":              SourceBluray,
		"Show S01 1080p [Web] [x264] [Grp]":               SourceWebDL,
		"[Grp] Show - 02 (WEB 1080p x264 10-bit AAC).mkv": SourceWebDL,
		"Show.S01E01.1080p.WEBRip.x265-Grp.mkv":           SourceWebRip,
		"[Grp] Show - 07 [HDTV-720p].mkv":                 SourceTV,
		"[Grp] Show - 01 [R2DVD 480p].mkv":                SourceDVD,
		"[Grp] Show - 01 (1080p) [BD3390B4].mkv":          "",
	} {
		if got := Title(title, false).Source; got != want {
			t.Errorf("Title(%q).Source = %q, want %q", title, got, want)
		}
	}
}

// TestClassifyReadsAHeight: every height a name or its picture size states is a
// height, and none is one that only looks like it.
func TestClassifyReadsAHeight(t *testing.T) {
	for name, want := range map[string]string{
		"[EJF] Honey and Clover - 13 [DVD 576p FLAC AC3] [B4038BE1].mkv":           "576p",
		"[Scoped] Fist of the North Star - 055 [BD 540p x264].mkv":                 "540p",
		"[Kagura] Urusei Yatsura - 121 [BDRip 1280x960 x264 Hi10P FLAC].mkv":       "960p",
		"Show.S01E01.1080i.HDTV.mkv":                                               "1080p",
		"[Guin] Claymore 01 (BD 1280x716 HEVC FLAC) [CA612979].mkv":                "720p",
		"[Baws] Violet Evergarden The Movie v2 (BD 4K HEVC TrueHD) [04D69662].mkv": "2160p",
		"[Group] Show - 01 [BD 1080x264 FLAC].mkv":                                 "",
		"[Group] Show 4x02 [WEB].mkv":                                              "",
	} {
		if got := classify(&Input{Names: []string{name}}).Resolution; got != want {
			t.Errorf("resolution of %q = %q, want %q", name, got, want)
		}
	}
	if low, high := ResolutionRank("480p"), ResolutionRank("576p"); low >= high {
		t.Errorf("480p ranks %d and 576p %d, want 576p above", low, high)
	}
}

// TestClassifyTakesTheResolutionOfMostNames: a few files of another height, or the
// few that state one at all, do not name the release's.
func TestClassifyTakesTheResolutionOfMostNames(t *testing.T) {
	const sd, hd, silent = "[G] Show - 01 [DVD 576p].mkv", "[G] Show - 02 [BD 1080p].mkv", "[G] Show - 03.mkv"
	for name, tc := range map[string]struct {
		names []string
		want  string
	}{
		"most of them":         {names: []string{sd, hd, hd}, want: "1080p"},
		"one half and another": {names: []string{sd, hd}},
		"beside a silent name": {names: []string{silent, hd}, want: "1080p"},
		"one that states any":  {names: []string{silent, silent, hd}},
	} {
		if got := classify(&Input{Names: tc.names}).Resolution; got != tc.want {
			t.Errorf("%s: resolution = %q, want %q", name, got, tc.want)
		}
	}
}

// TestClassifyReadsTheFoldersForWhatAFileLeavesOut: the file's own word stands,
// the nearest folder's fills in, and a revision is the file's alone.
func TestClassifyReadsTheFoldersForWhatAFileLeavesOut(t *testing.T) {
	names := NewReader(false)
	const file = "Show [WEB 720p x265 FLAC]/Season 1 [BD]/Show - 01 [1080p].mkv"
	got := names.Classify(&Input{Names: []string{file}})
	if got.Resolution != "1080p" || got.Source != SourceBluray || got.Codec != "x265" || got.Words.Audio != "FLAC" {
		t.Errorf("Classify(%q) = %+v, want the file's 1080p, the near folder's BluRay, the far one's x265 and FLAC", file, got)
	}
	if rev := names.Revision("Show REPACK/Show - 01.mkv"); rev != (Revision{1, revisionNone}) {
		t.Errorf("revision = %+v, want an original: the folder's token is not the file's", rev)
	}
}

// TestAFilmIsReadAsRadarrReadsIt: Sonarr alone reads a version after a height.
func TestAFolderOfAnotherSourceMakesNoRemux(t *testing.T) {
	for name, want := range map[string]Kind{
		"Show [BD Remux 1080p]/Show S01E01 [WEB-DL x265 1080p].mkv": KindEncode,
		"Show [BD Remux 1080p]/Show S01E01 [BD 1080p AVC].mkv":      KindRemux,
		"Show [BD Remux 1080p]/Show S01E01.mkv":                     KindRemux,
	} {
		if got := NewReader(false).Classify(&Input{Names: []string{name}}); got.Kind != want {
			t.Errorf("Classify(%q) = %+v, want kind %v", name, got, want)
		}
	}
}

func TestAFilmIsReadAsRadarrReadsIt(t *testing.T) {
	const name = "Show - Title [Bluray-1080p v2][x265]-Grp.mkv"
	if got := ParseRevision(name, false); got.Version != 2 {
		t.Errorf("ParseRevision(%q) for Sonarr = %+v, want version 2", name, got)
	}
	if got := ParseRevision(name, true); got.Explicit() {
		t.Errorf("ParseRevision(%q) for Radarr = %+v, want no token", name, got)
	}
}

// TestClassifyTakesTheKindOfMostNames: a single disc menu makes no remux of the
// encodes beside it.
func TestClassifyTakesTheKindOfMostNames(t *testing.T) {
	const encode, remux = "[G] Show [01][BDRip][Hi10P FLAC][1920x1080].mkv", "[G] Show [Menu][BDRemux][H264 FLAC][1920x1080].mkv"
	for name, tc := range map[string]struct {
		names []string
		want  Kind
	}{
		"a remux among encodes":       {names: []string{remux, encode, encode}, want: KindEncode},
		"an encode among remuxes":     {names: []string{encode, remux, remux}, want: KindRemux},
		"a remux beside silent names": {names: []string{"Show - 01.mkv", "Show - 02.mkv", remux}, want: KindRemux},
	} {
		if got := classify(&Input{Names: tc.names}).Kind; got != tc.want {
			t.Errorf("%s: kind = %q, want %q", name, got, tc.want)
		}
	}
}
