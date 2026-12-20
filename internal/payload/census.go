package payload

import (
	"math"
	"path"
	"regexp"
	"strconv"
	"strings"

	"github.com/cplieger/seadex-scout/internal/nametoken"
	"github.com/cplieger/seadex-scout/internal/seadex"
)

// EpisodeToken matches a season+episode token (S01E01, S1E1, S01E01-E13, S01E15v2),
// captured in group 1 with its season half in group 2. The three patterns are
// shared read-only; nothing reassigns them.
var EpisodeToken = regexp.MustCompile(
	`((` + nametoken.Literal("S") + `\d{1,2})` + nametoken.Literal("E") + `\d{1,4}` +
		`(?:-` + nametoken.Literal("E") + `?\d{1,4})?(?:` + nametoken.Literal("v") + `\d+)?)` +
		`(?:` + nametoken.NonWordEdge + `|$)`,
)

// AbsoluteEpisode matches an absolute episode number in the fansub "- 07" form
// (optional version suffix), with the episode number captured in group 1. The
// delimiters accept underscores as well as spaces: underscore-named releases
// ("_Show_-_01_") use "_" everywhere a space would sit, and matching only the
// space-dash form made such packs read as a single episode.
var AbsoluteEpisode = regexp.MustCompile(`[\s_]-[\s_](\d{1,4}(?:v\d+)?)(?:[\s_]|$)`)

// EpisodeVersion strips a trailing vN revision from an episode token so a v2
// replacement of the same episode never counts as a second episode. The v is
// the shared case class (nametoken.Literal), which for a letter with no
// non-ASCII fold is exactly what (?i)v was - it reads from the one home rather
// than restating the rule.
var EpisodeVersion = regexp.MustCompile(nametoken.Literal("v") + `\d+$`)

// LastSubmatchIndex returns the submatch index pairs of the LAST non-overlapping match
// of re in s, or nil when there is none.
func LastSubmatchIndex(re *regexp.Regexp, s string) []int {
	all := re.FindAllStringSubmatchIndex(s, -1)
	if len(all) == 0 {
		return nil
	}
	return all[len(all)-1]
}

// StripExt drops a trailing known video extension from a file name, leaving any
// other trailing dotted token (a release name is not a path) intact.
func StripExt(name string) string {
	if !isMediaFile(name) {
		return name
	}
	return name[:len(name)-len(path.Ext(name))]
}

// HasEpisodeEvidence reports whether a path fragment carries an episode
// identity - an SxxExx token or an absolute "- NN" number. It is the ONE
// predicate every episode-evidence reader shares, so they cannot disagree about
// which fragment names the episode.
func HasEpisodeEvidence(s string) bool {
	return EpisodeToken.MatchString(s) || AbsoluteEpisode.MatchString(s)
}

// Census narrows a file list to the population the episode census
// counts over: the episode pool, then content media files only.
func Census(files []seadex.File) []seadex.File {
	files = Population(files)
	kept := make([]seadex.File, 0, len(files))
	for i := range files {
		if ContentMediaFile(files[i].Name) {
			kept = append(kept, files[i])
		}
	}
	return kept
}

// DistinctEpisodes counts the distinct episodes a census population spans,
// keying on the SxxExx token first and the "- NN" absolute-episode form (space-
// or underscore-delimited) as a fallback. Creditless extras (NCED/NCOP) and
// other sidecars carry neither token and are not counted, so an episode bundled
// with its creditless files still reads as a single episode. A file counts by
// the token it owns (OwnEpisodeKeys), a folder's token once per directory that
// holds that folder, as two discs may restart their numbering; one whose only
// token a shared directory carries counts as an episode of its own, per path.
func DistinctEpisodes(census []seadex.File) int {
	own := OwnEpisodeKeys(census)
	seen := make(map[string]struct{})
	for i := range census {
		name, owned := census[i].Name, own(census[i].Name)
		key, ok := episodeKey(owned)
		switch {
		case ok && strings.Contains(owned, "/"):
			full := StripExt(path.Clean(name))
			at := len(full) - len(owned) + tokenStart(owned)
			key += "|" + full[:strings.LastIndexByte(full[:at], '/')+1]
		case !ok:
			if key, ok = episodeKey(EpisodeKeyBase(name)); !ok {
				continue
			}
			key += "|" + EpisodeVersion.ReplaceAllString(StripExt(path.Clean(name)), "")
		}
		seen[key] = struct{}{}
	}
	return len(seen)
}

// OwnedEpisodes counts the distinct episodes a census population names by
// tokens its files own (OwnEpisodeKeys): the count that may admit a pack's
// label or a run of episodes, where DistinctEpisodes, which also counts each
// file under a shared token, is the count that refuses one. Each of its keys
// is a DistinctEpisodes key of an owning file less any directory, so it never
// exceeds that count.
func OwnedEpisodes(census []seadex.File) int {
	own := OwnEpisodeKeys(census)
	seen := make(map[string]struct{})
	for i := range census {
		if key, ok := episodeKey(own(census[i].Name)); ok {
			seen[key] = struct{}{}
		}
	}
	return len(seen)
}

// episodeKey is the episode identity base names: its LAST SxxExx token, upper
// case, else its last absolute number, either without a vN revision, and
// false with neither. Scene naming puts the marker after the title, so an
// SxxExx-shaped substring of the title never shadows it.
func episodeKey(base string) (string, bool) {
	if l := LastSubmatchIndex(EpisodeToken, base); l != nil {
		return "e" + EpisodeVersion.ReplaceAllString(strings.ToUpper(base[l[2]:l[3]]), ""), true
	}
	if l := LastSubmatchIndex(AbsoluteEpisode, base); l != nil {
		return "a" + EpisodeVersion.ReplaceAllString(base[l[2]:l[3]], ""), true
	}
	return "", false
}

// tokenStart is the byte offset in base of the token episodeKey reads, its
// last SxxExx token else its last absolute number; base carries one.
func tokenStart(base string) int {
	if l := LastSubmatchIndex(EpisodeToken, base); l != nil {
		return l[2]
	}
	return LastSubmatchIndex(AbsoluteEpisode, base)[2]
}

// EpisodeKeyBase picks the portion of a file's name its episode identity is
// read from: the file's OWN base name when that carries episode evidence
// (an SxxExx token or an absolute "- NN" number), else the full path - so a
// pack whose only episode tokens live in a directory component still keys per
// directory. Reading the full path unconditionally let a shared directory
// token (a batch folder named "... S01E01-E12 ...") shadow every file's own
// absolute number, collapsing a whole season pack onto ONE episode key: the
// pack then read as a single episode and was served titled as episode 1.
func EpisodeKeyBase(name string) string {
	base := StripExt(path.Base(name))
	if HasEpisodeEvidence(base) {
		return base
	}
	return StripExt(name)
}

// OwnEpisodeKeys is, over a census population, the end of a file name its
// own episode token is read from: its base name when that carries episode
// evidence, else the path below the nearest directory another census file
// sits under (EpisodeKeyBase of that end), and "" when that end carries no
// token. Ownership is judged per directory before the token precedence, so a
// batch directory's token names no file and never hides a token on a
// directory below it that the file has to itself.
func OwnEpisodeKeys(census []seadex.File) func(name string) string {
	under := make(map[string]int)
	member := make(map[string]bool, len(census))
	for i := range census {
		name := path.Clean(census[i].Name)
		member[name] = true
		for dir := path.Dir(name); dir != "." && dir != "/"; dir = path.Dir(dir) {
			under[dir]++
		}
	}
	return func(name string) string {
		name = path.Clean(name)
		self := 0
		if member[name] {
			self = 1
		}
		// A directory another file sits under is shared, and so is every
		// directory above it.
		start := len(name) - len(path.Base(name))
		for dir := path.Dir(name); dir != "." && dir != "/" && under[dir] == self; dir = path.Dir(dir) {
			start = len(dir) - len(path.Base(dir))
		}
		if key := EpisodeKeyBase(name[start:]); HasEpisodeEvidence(key) {
			return key
		}
		return ""
	}
}

// NamedEpisodes counts the distinct episodes a census population's files
// name in their own base names, where a folder's token names none.
func NamedEpisodes(census []seadex.File) int {
	seen := make(map[string]struct{})
	for i := range census {
		if key, ok := episodeKey(StripExt(path.Base(census[i].Name))); ok {
			seen[key] = struct{}{}
		}
	}
	return len(seen)
}

// TotalSize sums the byte lengths of a torrent's files, every file counted
// whatever its type. The lengths come from the untrusted SeaDex record, so a
// negative length or a sum past math.MaxInt64 returns 0, which every caller
// reads as an unknown size.
func TotalSize(files []seadex.File) int64 {
	var n int64
	for i := range files {
		length := files[i].Length
		if length < 0 || length > math.MaxInt64-n {
			return 0
		}
		n += length
	}
	return n
}

// EpisodeSpan is the run of episodes one file's token names: an SxxExx token's
// season and episode range, or Season AbsoluteSeason for an absolute "- NN"
// number. First and Last are inclusive and equal for one episode.
type EpisodeSpan struct {
	Season, First, Last int
}

// AbsoluteSeason is the Season of a span read from an absolute "- NN" number.
const AbsoluteSeason = -1

// maxSpanEpisodes bounds one token's range: the regex admits four-digit
// numbers, and a consumer iterates every episode of a span.
const maxSpanEpisodes = 2000

// seasonEpisodeToken splits an upper-cased, version-stripped EpisodeToken match.
var seasonEpisodeToken = regexp.MustCompile(`^S(\d{1,2})E(\d{1,4})(?:-E?(\d{1,4}))?$`)

// Spans returns the episode span of every file in a census population, and
// false when any file names no episode in its base name: no token, a token
// only a directory carries, or a range that runs backwards or past
// maxSpanEpisodes.
func Spans(files []seadex.File) ([]EpisodeSpan, bool) {
	return spansOf(files, func(name string) string {
		if base := StripExt(path.Base(name)); HasEpisodeEvidence(base) {
			return base
		}
		return ""
	})
}

// OwnedSpans is Spans over the tokens the files own (OwnEpisodeKeys), so a
// per-episode directory's token states its one file's episode.
func OwnedSpans(census []seadex.File) ([]EpisodeSpan, bool) {
	return spansOf(census, OwnEpisodeKeys(census))
}

// spansOf is the span each file's key base states (Span), false when one
// states none.
func spansOf(files []seadex.File, key func(name string) string) ([]EpisodeSpan, bool) {
	spans := make([]EpisodeSpan, 0, len(files))
	for i := range files {
		span, ok := Span(key(files[i].Name))
		if !ok {
			return nil, false
		}
		spans = append(spans, span)
	}
	return spans, true
}

// Span reads the episode span of base's last episode token, the one
// DistinctEpisodes keys on, and false when base has none or its range runs
// backwards or past maxSpanEpisodes.
func Span(base string) (EpisodeSpan, bool) {
	if l := LastSubmatchIndex(EpisodeToken, base); l != nil {
		tok := EpisodeVersion.ReplaceAllString(strings.ToUpper(base[l[2]:l[3]]), "")
		m := seasonEpisodeToken.FindStringSubmatch(tok)
		if m == nil {
			return EpisodeSpan{}, false
		}
		season, _ := strconv.Atoi(m[1])
		first, _ := strconv.Atoi(m[2])
		last := first
		if m[3] != "" {
			last, _ = strconv.Atoi(m[3])
		}
		return checkedSpan(season, first, last)
	}
	if l := LastSubmatchIndex(AbsoluteEpisode, base); l != nil {
		n, err := strconv.Atoi(EpisodeVersion.ReplaceAllString(base[l[2]:l[3]], ""))
		if err != nil {
			return EpisodeSpan{}, false
		}
		return checkedSpan(AbsoluteSeason, n, n)
	}
	return EpisodeSpan{}, false
}

func checkedSpan(season, first, last int) (EpisodeSpan, bool) {
	if first <= 0 || last < first || last-first >= maxSpanEpisodes {
		return EpisodeSpan{}, false
	}
	return EpisodeSpan{Season: season, First: first, Last: last}, true
}
