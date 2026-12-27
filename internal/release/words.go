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
		{regexp.MustCompile(`(?i)hevc|[xh][ ._]?265`), "x265"},
		{regexp.MustCompile(`(?i)avc|[xh][ ._]?264`), "x264"},
	}
	depthWords = []word{{regexp.MustCompile(`(?i)10[ .\-]?bits?|hi10p?|ma10p`), "10bit"}}
	audioWords = []word{
		{regexp.MustCompile(`(?i)truehd`), "TrueHD"},
		{regexp.MustCompile(`(?i)flac`), "FLAC"},
		{regexp.MustCompile(`(?i)opus`), "Opus"},
		{edged(`(?i:dts(?:[ \-.]?hd)?(?:[ \-.]?ma)?)`), "DTS"},
		{regexp.MustCompile(`(?i)e-?ac-?3|ddp`), "EAC3"},
		{edged(`(?i:ac-?3)`), "AC3"},
		{regexp.MustCompile(`(?i)aac`), "AAC"},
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
