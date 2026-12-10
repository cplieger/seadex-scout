package release

import (
	"regexp"
	"strings"

	"github.com/cplieger/seadex-scout/internal/nametoken"
)

// Source is the media source family a release name states, "" when it states
// none.
type Source string

// The source families, named after Sonarr's quality sources.
const (
	SourceBluray Source = "bluray"
	SourceWebDL  Source = "webdl"
	SourceWebRip Source = "webrip"
	SourceTV     Source = "tv"
	SourceDVD    Source = "dvd"
)

// sourceFamilies is each family's token alternation in match-preference order:
// at one position the first family wins, so HD-DVD reads as Blu-ray and WEB-Rip
// as WEBRip. Files cited are TRaSH Guides' Sonarr custom formats at
// https://github.com/TRaSH-Guides/Guides/tree/d65a3014a7e46ca11a22d6f528dc92f7a9c2638d/docs/json/sonarr/cf
// and lines are Sonarr's SourceRegex in
// https://github.com/Sonarr/Sonarr/blob/5c6c271fdabaf3f6dda17511672f1f2ad7596ec5/src/NzbDrone.Core/Parser/QualityParser.cs
var sourceFamilies = []struct {
	source Source
	tokens string
}{
	// cc.json L16, hdr.json L15; Sonarr L20.
	{SourceWebRip, nametoken.Literal("web") + `[-_. ]?` + nametoken.Literal("rip")},
	// cc.json L16; Sonarr L19. Bare WEB only in capitals (scene.json L20): "Web"
	// is a word in BD names ("Web Preview") and a group (anime-lq-groups.json
	// L1114 U3-Web); DL alone is German dual language (german-dl-undefined.json L33).
	{SourceWebDL, nametoken.Literal("web") + `[-_. ]?` + nametoken.Literal("dl") + `|WEB`},
	// br-disk.json L18 (Blu-ray, BD, HD-DVD, BDRip); Sonarr L18, L22-L23 (BDMux,
	// BRRip) and L61 (BD1080); region discs such as USBD and JPBD in capitals.
	{SourceBluray, nametoken.Literal("blu") + `[-_. ]?` + nametoken.Literal("ray") +
		`|` + nametoken.Literal("hd") + `[-_. ]?` + nametoken.Literal("dvd") +
		`|` + nametoken.Literal("bd") + `(?:` + nametoken.Alternation([]string{"rip", "mux", "remux"}) + `)?` +
		`|` + nametoken.Literal("bd") + `(?:720|1080|2160)` + nametoken.Literal("p") + `?` +
		`|` + nametoken.Literal("brrip") + `|[A-Z]{2}BD`},
	// TRaSH has no HDTV format; Sonarr L21 (HDTV) and L59 (HD-TV).
	{SourceTV, nametoken.Literal("hd") + `[-_. ]?` + nametoken.Literal("tv")},
	// anime-bd-tier-01.json L28-L33 (DVD), br-disk.json L18; Sonarr L24.
	{SourceDVD, `(?:` + nametoken.Literal("r") + `\d)?` + nametoken.Literal("dvd") + `(?:` + nametoken.Literal("rip") + `)?`},
}

// reSource matches one delimiter-bounded source token, capture group i+1 being
// sourceFamilies[i]. The edges keep a group name (BlurayDesuYo,
// anime-bd-tier-07.json L87) and a CRC ([BD3390B4]) from reading as a source.
var reSource = regexp.MustCompile(func() string {
	groups := make([]string, len(sourceFamilies))
	for i, f := range sourceFamilies {
		groups[i] = "(" + f.tokens + ")"
	}
	return `(?:^|` + nametoken.NonWordEdge + `)(?:` + strings.Join(groups, "|") + `)(?:$|` + nametoken.NonWordEdge + `)`
}())

// ParseSource returns the family of the last source token in text, as Sonarr
// keeps its last source match (QualityParser.cs L114-L115), or "" for none.
func ParseSource(text string) Source {
	var last Source
	// Each search restarts on the remaining text so the delimiter a match took
	// as its trailing edge still opens the next token (BluRay.WEB-DL), which
	// FindAll's non-overlapping matches would skip.
	for pos := 0; pos < len(text); {
		m := reSource.FindStringSubmatchIndex(text[pos:])
		if m == nil {
			break
		}
		for i := range sourceFamilies {
			if m[2*i+2] >= 0 {
				last = sourceFamilies[i].source
				break
			}
		}
		pos += m[1]
	}
	return last
}
