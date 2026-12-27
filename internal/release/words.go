package release

import "regexp"

// Words are the facts a release name states beside its resolution and source,
// each in the spelling scene names use, "" where the names state none or
// contradict each other.
type Words struct {
	Service string // CR, NF, AMZN, DSNP
	Video   string // AV1, x265, x264
	Depth   string // 10bit
	Audio   string // FLAC, Opus, AAC, EAC3, AC3, DTS, TrueHD
}

// word is one spelling and the pattern that states it; in a family the first
// that matches a name is the name's.
type word struct {
	re   *regexp.Regexp
	text string
}

// lettered matches pattern with no letter beside it but the x of a count, as in
// 2xFLAC, so Octopus names no Opus.
func lettered(pattern string) *regexp.Regexp {
	return regexp.MustCompile(`(?i)(?:^|[^\pL]|\dx)(?:` + pattern + `)(?:$|[^\pL])`)
}

// edged matches pattern as a token of its own.
func edged(pattern string) *regexp.Regexp {
	return regexp.MustCompile(`(?:^|[^\pL\pN])(?:` + pattern + `)(?:$|[^\pL\pN])`)
}

// The services are those SeaDex's file names state (December 2026), in capitals,
// since "cr" and "nf" are parts of words.
var (
	serviceWords = []word{
		{edged(`CR`), "CR"},
		{edged(`NF`), "NF"},
		{edged(`AMZN`), "AMZN"},
		{edged(`DSNP`), "DSNP"},
	}
	videoWords = []word{
		{edged(`AV1`), "AV1"},
		{lettered(`hevc|[xh][ ._]?265`), "x265"},
		{lettered(`avc|[xh][ ._]?264`), "x264"},
	}
	depthWords = []word{{regexp.MustCompile(`(?i)(?:^|\D)10[ .\-]?bits?(?:$|\PL)|hi10p?|ma10p`), "10bit"}}
	audioWords = []word{
		{lettered(`truehd`), "TrueHD"},
		{lettered(`flac`), "FLAC"},
		{lettered(`opus`), "Opus"},
		{edged(`(?i:dts(?:[ \-.]?hd)?(?:[ \-.]?ma)?)`), "DTS"},
		{lettered(`e-?ac-?3|ddp`), "EAC3"},
		{edged(`(?i:ac-?3)`), "AC3"},
		{lettered(`aac`), "AAC"},
	}
)

// ParseWords reads names' Words.
func ParseWords(names []string) Words {
	return Words{
		Service: agreedWord(names, serviceWords),
		Video:   agreedWord(names, videoWords),
		Depth:   agreedWord(names, depthWords),
		Audio:   agreedWord(names, audioWords),
	}
}

// agreedWord is the one word of family the names that state one agree on.
func agreedWord(names []string, family []word) string {
	agreed := ""
	for _, name := range names {
		for _, w := range family {
			if !w.re.MatchString(name) {
				continue
			}
			if agreed != "" && agreed != w.text {
				return ""
			}
			agreed = w.text
			break
		}
	}
	return agreed
}
