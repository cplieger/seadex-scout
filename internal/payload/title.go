package payload

import (
	"regexp"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/cplieger/seadex-scout/internal/nametoken"
)

// TitleKind is how Sonarr places a release by its title.
type TitleKind uint8

// The kinds Sonarr's ParseMatchCollection gives a title.
const (
	TitleUnparsed      TitleKind = iota // no rule places it
	TitleEpisodes                       // season and episode numbers: S01E05, 1x05, S01.E05
	TitleAbsolute                       // absolute episode numbers: - 07, 01-12, EP01-12
	TitleFullSeason                     // one whole season: S01, Season 2, [S01]
	TitlePartialSeason                  // part of a season: S01 Part 2
	TitleMultiSeason                    // several seasons: S01-S03, S01 05
	TitleSeasonExtra                    // a season's extras, which Sonarr filters out: S01 EXTRAS
	TitleSpecial                        // a special: a season beside "Special", an OVA, a decimal episode
)

// Placement is what a title states. Season and LastSeason differ only for
// TitleMultiSeason; First and Last are the episode numbers of TitleEpisodes or
// the absolute numbers of TitleAbsolute, 0 otherwise.
type Placement struct {
	Kind               TitleKind
	Season, LastSeason int
	First, Last        int
}

// Title is a title's Placement and the byte span [Start, End) of the token
// that states it, in the title as given: a season word and its number
// ("Season 2", never a bracket around it), an SxxExx run or an absolute
// number run. Start and End are 0 for TitleUnparsed.
type Title struct {
	Placement
	Start, End int
}

// ReadTitle reads a release title the way Sonarr's parser does: its quality
// noise removed (SimpleTitleRegex), then the first rule of its ReportTitleRegex
// table that matches, in the table's order, a rule whose range runs backwards
// giving way to the next (Parser.cs at 7ccafd3a). The table holds the rules a
// SeaDex release title can reach; titleRules cites each one's line.
// testdata/sonarr-titles.tsv holds Sonarr's own readings, which ReadTitle must
// reproduce.
func ReadTitle(title string) Title {
	simple, at := sonarrSimpleTitle(title)
	for _, r := range titleRules {
		m := r.re.FindStringSubmatchIndex(simple)
		if m == nil {
			continue
		}
		t, ok := r.read(simple, m)
		if !ok {
			continue
		}
		tok := 2 * r.re.SubexpIndex("tok")
		t.Start, t.End = at[m[tok]], at[m[tok+1]-1]+1
		if t.Kind == TitleFullSeason {
			t.Kind = seasonKind(title, t.End, r.extras)
		}
		return t
	}
	return Title{}
}

// seasonKind refines a one-season reading as ParseMatchCollection does: an
// extras word right after the season (the rule's extras class, Parser.cs:125
// and :341) makes it a season extra, and "Special" in the text after the season
// makes it a special (Parser.cs:781; that text is the whole title when the
// season ends it, Parser.cs:1242).
func seasonKind(title string, end int, extras string) TitleKind {
	if extras != "" && seasonExtras.MatchString(strings.TrimLeft(title[end:], extras)) {
		return TitleSeasonExtra
	}
	tail := title[end:]
	if tail == "" {
		tail = title
	}
	if specialWord.MatchString(tail) {
		return TitleSpecial
	}
	return TitleFullSeason
}

var (
	seasonExtras = regexp.MustCompile(`^(?:` + nametoken.Alternation([]string{"extras", "subpack"}) + `)`)
	specialWord  = regexp.MustCompile(nametoken.Literal("special"))
)

// titleRule is one ReportTitleRegex rule: its pattern, with the placement
// token in the group "tok", and the kind it reads. extras is the separator
// class an extras word may follow, for the season-only rules that read one.
type titleRule struct {
	re     *regexp.Regexp
	extras string
	kind   TitleKind
}

// read turns a match into a Placement, false when a range runs backwards
// (ParseMatchCollection then returns null and the next rule is tried).
func (r titleRule) read(s string, m []int) (Title, bool) {
	num := func(name string) (int, bool) {
		i := 2 * r.re.SubexpIndex(name)
		if i < 0 || m[i] < 0 {
			return 0, false
		}
		n, err := strconv.Atoi(s[m[i]:m[i+1]])
		return n, err == nil
	}
	t := Title{Kind: r.kind}
	switch r.kind {
	case TitleEpisodes:
		t.Season, _ = num("s")
		t.LastSeason = t.Season
		t.First, _ = num("e")
		t.Last = t.First
		if last, ok := num("e2"); ok {
			t.Last = last
		}
		return t, t.Last >= t.First
	case TitleAbsolute:
		if i := 2 * r.re.SubexpIndex("dec"); i >= 0 && m[i] >= 0 {
			return Title{Kind: TitleSpecial}, true
		}
		t.First, _ = num("a")
		t.Last = t.First
		if last, ok := num("a2"); ok {
			t.Last = last
		}
		return t, t.Last >= t.First
	case TitleMultiSeason:
		t.Season, _ = num("s")
		t.LastSeason, _ = num("s2")
		t.Season, t.LastSeason = min(t.Season, t.LastSeason), max(t.Season, t.LastSeason)
		return t, true
	case TitleSpecial:
		return t, true
	default:
		t.Season, _ = num("s")
		t.LastSeason = t.Season
		return t, true
	}
}

// rule compiles one table pattern, where {word} stands for nametoken.Literal
// of that word (the app's case and homograph rule for marker letters) and
// {nw} for one rune .NET's \W matches.
func rule(kind TitleKind, pattern string) titleRule {
	expanded := ruleWord.ReplaceAllStringFunc(pattern, func(w string) string {
		w = w[1 : len(w)-1]
		if w == "nw" {
			return `[^\pL\pN_]`
		}
		return `(?:` + nametoken.Literal(w) + `)`
	})
	return titleRule{re: regexp.MustCompile(expanded), kind: kind}
}

var ruleWord = regexp.MustCompile(`\{[A-Za-z]+\}`)

// seasonOnly is a season-only rule, which reads an extras word after the
// season when the word follows a run of the given separators.
func seasonOnly(extras, pattern string) titleRule {
	r := rule(TitleFullSeason, pattern)
	r.extras = extras
	return r
}

// Shared fragments. Go's regexp has no lookaround, so each rule states
// Sonarr's (?<!\d+) and (?!\d+) by what must sit next to the number, and its
// [-_\W](?<![()\[!]) as one class.
const (
	sub      = `^\[.+?\][-_. ]?`             // the anime rules' [SubGroup] prefix
	optSub   = `^(?:\[.+?\][-_. ]?)?`        // the same prefix, optional
	edge     = `[^()\[!\pL\pN]+`             // separators before a season: [-_\W](?<![()\[!])
	exOr     = `(?:{e}|{x}|{nw}(?:{e}|{x}))` // [ex]|\W[ex]
	notDigit = `(?:\D|$)`
	seasonW  = `(?:{S}|{Season}|{Saison}|{Series}|{Stagione})`
)

// titleRules is Sonarr's ReportTitleRegex table in its order, cut to the rules
// a SeaDex release title reaches, each named by its Parser.cs line.
var titleRules = []titleRule{
	// :65 [SubGroup] Title Season+Episode
	rule(TitleEpisodes, sub+`.+?`+edge+`(?P<tok>{S}?(?P<s>\d{1,2})`+exOr+`{1,2}(?P<e>\d{2})(?:`+exOr+`{1,2}(?P<e2>\d{2}))*)(?:{v}\d+)?[_. ]`+notDigit),
	// :85 [SubGroup] Title - Absolute ~ Absolute (a tilde batch)
	rule(TitleAbsolute, sub+`.*?[^-_. ] - [-_. ]?(?P<tok>(?P<a>\d{2,3})\s?~\s?(?P<a2>\d{2,3}))`+notDigit),
	// :93 [SubGroup] Title - Absolute, two digits
	rule(TitleAbsolute, `^\[[^\]]+?\][-_. ]?[^\]]+?[-_. ]{3}(?P<tok>(?P<a>\d{2})(?P<dec>\.\d{1,2})?(?:[-_. ]{3}(?P<a2>\d{2})(?:\.\d{1,2})?)*)(?:$|[^-0-9]|-[^0-9A-Za-z]|-$)`),
	// :97 [SubGroup] multi-season pack
	rule(TitleMultiSeason, sub+`.+?[-_. ]+(?P<tok>{S}(?P<s>\d{1,2})(?:(?:-{S}?|[-_. ]{1,3}{S})(?P<s2>\d{1,2}))+)`+notDigit),
	// :101 [SubGroup] partial season pack
	rule(TitlePartialSeason, sub+`.+?{nw}+(?P<tok>{S}(?P<s>\d{1,2}){nw}+(?:(?:{Part}|{Vol}){nw}?|{p})\d{1,2})`+notDigit),
	// :105 [SubGroup] Title - Absolute, a run such as 01-12
	rule(TitleAbsolute, sub+`[^-]*?[^-_. ] - [-_. ]?(?P<tok>(?P<a>\d{2,3})(?:\.\d{1,2})?(?:[-_. ](?P<a2>\d{2,3})(?:\.\d{1,2})?)*)`+notDigit),
	// :109 [SubGroup] Title S## (full season), with text after the season
	seasonOnly("", sub+`.+?[-_. ]+(?P<tok>{S}(?P<s>\d{1,2}|\d{4}))(?:[^0-9eExX]|[eExX]\D|[eExX]$)`),
	// :125 [SubGroup] Title (Season only), the season in brackets
	seasonOnly("-_. )]", `^(?:\[.+?\][-_. ])?.+?[-_. ]+?[\[(](?P<tok>(?:{S}|{Season}|{Saison}|{Series}|{Stagione}|{Sezon})[-_. ]?(?P<s>\d{1,2}))(?:$|[)\]]|[-_. ]`+notDigit+`)`),
	// :129 [SubGroup] Title Absolute
	rule(TitleAbsolute, sub+`.+?[-_. ]+\(?[-_. ]?#?(?P<tok>(?P<a>\d{2,3})(?P<dec>\.\d{1,2})?(?:(?:[-_. ]#?|#)(?P<a2>\d{2,3})(?:\.\d{1,2})?)*)(?:$|[^-0-9]|-[^0-9A-Za-z]|-$)`),
	// :205 Title S01E05, 1x05, S01E05E06, S01E05-06 (and :145, :153, :193)
	rule(TitleEpisodes, `^.+?`+edge+`(?P<tok>{S}?(?P<s>\d{1,2})`+exOr+`{1,2}(?P<e>\d{2,3})(?:(?:-|{e}|{x}|{nw}(?:{e}|{x})|_){1,2}(?P<e2>\d{2,3}))*)(?:[-_. ]|$)`),
	// :213 Title 2016x05, a four-digit season
	rule(TitleEpisodes, `^.+?`+edge+`(?P<tok>(?P<s>\d{4})(?:{x}|{nw}{x}){1,2}(?P<e>\d{2,4})(?:(?:-|{x}|{nw}{x}|_){1,2}(?P<e2>\d{2,3}))*)`+notDigit),
	// :217 Title S01.05
	rule(TitleEpisodes, `^.+?`+edge+`(?P<tok>{S}(?P<s>\d{2})\.(?P<e>\d{2,3}))(?:[-_. ]|$)`),
	// :221 multi-season pack: S01-S03, S01 05, Season 1 05
	rule(TitleMultiSeason, `^.+?[-_. ]+(?P<tok>(?:{S}|(?:{Season}|{Saison}|{Series}|{Stagione})[_. ])(?P<s>\d{1,2})(?:(?:[-_. ]|[-_. ]{3})(?:{S}|(?:{Season}|{Saison}|{Series}|{Stagione})[_. ])?(?P<s2>\d{1,2}))+)`+notDigit),
	// :225 partial season pack: S01 Part 2
	rule(TitlePartialSeason, `^.+?{nw}+(?P<tok>{S}(?P<s>\d{1,2}){nw}+(?:(?:{Part}|{Vol}){nw}?|{p})\d{1,2})`+notDigit),
	// :275 Season 01 Episode 03
	rule(TitleEpisodes, `[^()\[\pL\pN]+{nw}?(?P<tok>{Season}{nw}?(?P<s>\d{1,2})[^\pL\pN]+{Episode}{nw}[-_. ]?(?P<e>\d{1,2})(?:[-_. ](?P<e2>\d{1,2}))*)`+notDigit),
	// :279 Title [S01E11E12], Title [S01E11-12]
	rule(TitleEpisodes, `[-._ ]+\[(?P<tok>{S}(?P<s>\d{2})(?:{E}|-){1,2}(?P<e>\d{2})(?:(?:{E}|-){1,2}(?P<e2>\d{2}))*)\]`),
	// :287 TitleS01E11E12, no separator before the season
	rule(TitleEpisodes, `(?P<tok>{S}(?P<s>\d{2}){E}(?P<e>\d{2})(?:{E}(?P<e2>\d{2}))*)`+notDigit),
	// :291 S6.E1-E2, S6E1E2, S01 E1: one-digit episodes
	rule(TitleEpisodes, `^.+?[-_. ](?P<tok>{S}(?P<s>\d{1,2}|\d{4})(?:[-_. ](?:{e}|{x})?|{e}|{x})(?P<e>\d{1,2})(?:(?:[-_. ](?:{e}|{x})?|{e}|{x})(?P<e2>\d{1,2}))*)`+notDigit),
	// :303 S1E1, S1-E1, S1.Ep1, S01.Ep.01
	rule(TitleEpisodes, `(?P<tok>{S}(?P<s>\d{1,2})[^\pL\pN]?{E}{p}?[ ._]?(?P<e>\d{1,2}))`+notDigit),
	// :311 S01 - E01
	rule(TitleEpisodes, `^.+?[-_.\s]+(?P<tok>{S}(?P<s>\d{2}){nw}-{nw}{E}(?P<e>\d{2}))`+notDigit),
	// :321 Title S01 - EP14
	rule(TitleAbsolute, `^.+?{S}\d{1,2}[-_. ]{3,}(?:{EP})?(?P<tok>(?P<a>\d{2,3}))(?:\.\d{1,2})?(?:$|[^-0-9])`),
	// :325 Title Episode 1, a one-digit episode
	rule(TitleAbsolute, optSub+`.+?[-_. ]+?{Episode}[-_. ]+?(?P<tok>(?P<a>\d))(?:\.\d{1,2})?`+notDigit),
	// :329 [SubGroup] Title [07]
	rule(TitleAbsolute, sub+`.+?[-_. ]+?\[(?P<tok>(?P<a>\d{2,3}))(?:\.\d{1,2})?\]`),
	// :341 season only: S01, Season 2, Saison 1, Series 3, Stagione 2
	seasonOnly("-_. ", `^.+?[-_. ]+?(?P<tok>`+seasonW+`[-_. ]?(?P<s>\d{1,2}))(?:$|[-_. ]`+notDigit+`)`),
	// :410 mini-series: Part 01, E05
	rule(TitleEpisodes, `^.+?{nw}+(?P<tok>(?:{Part}{nw}?|{e})(?P<e>\d{1,2})(?:{nw}+(?:{Part}{nw}?|{e})(?P<e2>\d{1,2}))*)(?:$|[^0-9)])`),
	// :418 Title EP01-12
	rule(TitleAbsolute, optSub+`.+?[_\s.]+(?:{e}|{ep})(?P<tok>(?P<a>\d{2,3})(?:\.\d{1,2})?-(?P<a2>\d{1,2})(?:\.\d{1,2})?)(?:$|[^-0-9])`),
	// :422 Title E66, EP12
	rule(TitleAbsolute, optSub+`.+?[-_\s.]+(?:{e}|{ep})(?P<tok>(?P<a>\d{2,4})(?:\.\d{1,2})?(?:[-_\s.]+(?:{e}|{ep})(?P<a2>\d{2,4})(?:\.\d{1,2})?)*)[-_. ]`),
	// :426 and :434 Title Episode 01, Episodio 01
	rule(TitleAbsolute, optSub+`.+?[-_. ]+(?:{Episode}|{Episodio})[-_. ]+(?P<tok>(?P<a>\d{2,4})(?:\.\d{1,2})?(?:[-_. ]+(?P<a2>\d{2,4})(?:\.\d{1,2})?)*)(?:$|[^0-9iIpP])`),
	// :430 Title 1-10, a one- or two-digit run
	rule(TitleAbsolute, optSub+`.+?[_. ]+(?P<tok>(?P<a>\d{1,2})(?:\.\d{1,2})?-(?P<a2>\d{1,2})(?:\.\d{1,2})?)(?:$|[^-0-9])`),
	// :438 Title [07]
	rule(TitleAbsolute, optSub+`.+?[-_. ]\[(?P<tok>(?P<a>\d{2,3})(?:\.\d{1,2})?(?:-(?P<a2>\d{2,3})(?:\.\d{1,2})?)*)\][-_. ]`),
	// :446 Title Absolute: any separated two- to four-digit number
	rule(TitleAbsolute, optSub+`.+?[-_. ]+(?P<tok>(?P<a>\d{2,4})(?P<dec>\.\d{1,2})?(?:[-_. ]+(?P<a2>\d{2,4})(?:\.\d{1,2})?)*)(?:$|[^0-9iIpP])`),
	// :450 Title Absolute after any separator but ( [ !
	rule(TitleAbsolute, optSub+`.+?`+edge+`(?P<tok>(?P<a>\d{2,3})(?:\.\d{1,2})?(?:`+edge+`(?P<a2>\d{2,3})(?:\.\d{1,2})?)*)(?:$|[^0-9iIpP])`),
	// :462 [SubGroup] Title OVA, a special
	rule(TitleSpecial, sub+`.+?[-_. ]+(?P<tok>{special}|{ova}|{ovd}|{ncop}|{nced})`),
}

// sonarrSimpleTitle is the title Sonarr's rules read: 【 and 】 as [ and ]
// (Parser.cs:725), and its quality noise deleted (SimpleTitleRegex,
// Parser.cs:542). at maps each byte of the result to its offset in title.
func sonarrSimpleTitle(title string) (simple string, at []int) {
	var b strings.Builder
	at = make([]int, 0, len(title))
	noise := simpleNoise(title)
	for i := 0; i < len(title); {
		if len(noise) > 0 && i == noise[0][0] {
			i, noise = noise[0][1], noise[1:]
			continue
		}
		r, size := utf8.DecodeRuneInString(title[i:])
		switch r {
		case '【':
			b.WriteByte('[')
			at = append(at, i)
		case '】':
			b.WriteByte(']')
			at = append(at, i)
		default:
			b.WriteString(title[i : i+size])
			for k := range size {
				at = append(at, i+k)
			}
		}
		i += size
	}
	return b.String(), at
}

// simpleNoise returns the spans SimpleTitleRegex deletes.
func simpleNoise(title string) [][]int {
	var spans [][]int
	for _, m := range simpleNoiseRe.FindAllStringSubmatchIndex(title, -1) {
		if m[2] >= 0 && !bitDepthNoise(title, m) {
			continue
		}
		spans = append(spans, m[:2])
	}
	return spans
}

// bitDepthNoise applies the lookarounds of SimpleTitleRegex's bit-depth
// alternative, (?<![a-f0-9])(8|10)[ -]?(b(?![a-z0-9])|bit), to a match m of
// it, since Go's regexp cannot look at the bytes around a match.
func bitDepthNoise(title string, m []int) bool {
	if m[0] > 0 && isHex(title[m[0]-1]) {
		return false
	}
	bareB := title[m[3]-1] == 'b' || title[m[3]-1] == 'B'
	return !bareB || m[1] == len(title) || !isWordByte(title[m[1]])
}

var simpleNoiseRe = regexp.MustCompile(`(?i)(?:480|540|576|720|1080|1440|2160)[ip]|[xh][\W_]?26[456]|dd\W?5\W1|[<>?*]|848x480|1280x720|1920x1080|3840x2160|4096x2160|((?:8|10)[ -]?(?:bit|b))`)

func isHex(c byte) bool {
	return '0' <= c && c <= '9' || 'a' <= c && c <= 'f' || 'A' <= c && c <= 'F'
}

func isWordByte(c byte) bool {
	return '0' <= c && c <= '9' || 'a' <= c && c <= 'z' || 'A' <= c && c <= 'Z'
}
