package payload

import (
	"cmp"
	"fmt"
	"math"
	"path"
	"regexp"
	"slices"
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
// (optional version suffix), captured in group 1. Spaces and underscores both
// delimit it ("_Show_-_01_"). A match takes the delimiter after the number, so
// after "Show - 07" the " - 3" of "Show - 07 - 3 ways" cannot match. An opening
// bracket glued to the number ("- 01[BD]", "- 13(BD)") ends it too, captured
// in group 2, which FileToken leaves after the token. A decimal ("- 21.5", a
// recap) is no token, by design: it is not one of the season's episodes.
var AbsoluteEpisode = regexp.MustCompile(`[\s_]-[\s_](\d{1,4}(?:` + nametoken.Literal("v") + `\d+)?)(?:[\s_]|$|([\[(]))`)

// EpisodeVersion strips a trailing vN revision from an episode token so a v2
// replacement of the same episode never counts as a second episode. The v is
// the shared case class (nametoken.Literal), which for a letter with no
// non-ASCII fold is exactly what (?i)v was - it reads from the one home rather
// than restating the rule.
var EpisodeVersion = regexp.MustCompile(nametoken.Literal("v") + `\d+$`)

// lastSubmatchIndex returns the submatch index pairs of the LAST non-overlapping match
// of re in s, or nil when there is none.
func lastSubmatchIndex(re *regexp.Regexp, s string) []int {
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

// censusOf narrows a file list to the population the episode census
// counts over: the episode pool, then content media files only.
func censusOf(files []seadex.File) []seadex.File {
	files = Population(files)
	kept := make([]seadex.File, 0, len(files))
	for i := range files {
		if contentMediaFile(files[i].Name) {
			kept = append(kept, files[i])
		}
	}
	return kept
}

// Episodes is a census population's one episode reading (EpisodesOf): every
// count, span and season a reader takes from the files comes from it.
type Episodes struct {
	files []FileEpisode
	ids   []identity
	// unnumbered counts the census files with no token anywhere: each may be
	// another episode, so it supplies no vote to any count. regularSlack
	// counts the room Bound has beyond Owned that a regular episode could
	// fill: a further owning name or a Shared file whose path does not state
	// season 0. The counts are int32 so an Episodes stays a small value.
	bound, unnumbered, regularSlack int32
	restarts                        bool
}

// identity is one episode the files own, read from its first owner.
type identity struct {
	span EpisodeSpan
	// local: an owner's absolute number has a context season, so it may be
	// cour-local rather than the series' number. aliasable: every owner's is
	// cour-local in one context season, context; alias: placed there, its
	// numbers fall on an SxxExx identity's episodes, one episode in two
	// numbering forms (markAliases), which a bare owner's number is not.
	context                     int
	ok, local, aliasable, alias bool
	// special: its first owner's path states season 0 (FileEpisode.Stated),
	// also an absolute number under an S00 folder whose span holds it.
	special bool
}

// FileEpisode is one census file's reading.
type FileEpisode struct {
	// Name is the census name, cleaned; Frame is its path up to the end of
	// its owned token's path component, with the token and its revision cut
	// out, which the parts of one film share.
	Name, Frame string
	// key is the identity (identityKey); alike is the name with the
	// extension and the token's revision cut.
	key, alike string
	// Span is the span of the token the file owns, when SpanOK.
	Span EpisodeSpan
	// Season is its owned SxxExx token's season, when Seasoned. Context is
	// the season of the deepest SxxExx token on a folder above its token, when
	// Contexted: for an owned absolute number only when that token's episodes
	// hold the number (a cour-local number); anywhere in its path when it owns
	// no token. ContextSpanOK is whether the token Context is read from states
	// a valid span, which an S02E00 folder does not.
	Season, Context int
	// Owned: the file has a token of its own, in its base name or on a folder
	// no other census file sits under. Shared: it has none, but a folder it
	// shares with other census files carries one.
	Owned, Shared bool
	// Absolute: the owned token is an absolute "- NN" number, not SxxExx.
	// InName: it sits in the base name.
	Absolute, InName                           bool
	SpanOK, Seasoned, Contexted, ContextSpanOK bool
}

// Stated is the season f's path states: its owned season, else its context.
func (f *FileEpisode) Stated() (int, bool) {
	if f.Seasoned {
		return f.Season, true
	}
	return f.Context, f.Contexted
}

// statesSpecials is whether Stated names season 0.
func (f *FileEpisode) statesSpecials() bool {
	s, ok := f.Stated()
	return ok && s == 0
}

// SeasonUnproven reports whether the season Stated gives rests on a token
// that states no episode, such as an S02E00 file or folder: that season may
// refuse another, never place one.
func (f *FileEpisode) SeasonUnproven() bool {
	if f.Seasoned {
		return !f.SpanOK
	}
	return f.Contexted && !f.ContextSpanOK
}

// EpisodesOf reads the census population of files (censusOf) once. A file's
// token is its own when it is in its base name or on a folder no other census
// file sits under, judged per directory before the token precedence (the last
// SxxExx token, else the last absolute number). Files owning one identity are
// one episode only when their names differ by that token's revision alone;
// each other name widens Bound. Such a name, or two owned spans that overlap,
// sets Restarts: a split cannot be told from restarted numbering.
func EpisodesOf(files []seadex.File) Episodes {
	census := censusOf(files)
	under := make(map[string]int)
	for i := range census {
		for dir := path.Dir(path.Clean(census[i].Name)); dir != "." && dir != "/"; dir = path.Dir(dir) {
			under[dir]++
		}
	}
	e := Episodes{files: make([]FileEpisode, 0, len(census))}
	index := make(map[string]int)
	// named holds each identity's owning names (FileEpisode.alike), as a set:
	// a file list can name one identity thousands of times.
	named := make(map[alikeName]struct{})
	for i := range census {
		f := readFile(path.Clean(census[i].Name), under)
		e.files = append(e.files, f)
		e.count(&f, index, named)
	}
	e.restarts = e.restarts || overlaps(e.ids)
	e.markAliases()
	return e
}

// count adds census file f to e's counts.
func (e *Episodes) count(f *FileEpisode, index map[string]int, named map[alikeName]struct{}) {
	at, known := index[f.key]
	switch {
	case !f.Owned && !f.Shared:
		e.unnumbered++
		return
	case f.Shared:
		e.widen(f)
		return
	case !known:
		at = len(e.ids)
		index[f.key] = at
		e.ids = append(e.ids, identity{span: f.Span, ok: f.SpanOK, special: f.statesSpecials(), context: f.Context, aliasable: f.Absolute && f.Contexted})
		e.bound++
	case !hasName(named, alikeName{f.alike, at}):
		e.widen(f)
		e.restarts = true
	}
	named[alikeName{f.alike, at}] = struct{}{}
	id := &e.ids[at]
	local := f.Absolute && f.Contexted
	id.local = id.local || local
	id.aliasable = id.aliasable && local && f.Context == id.context
}

// widen counts f as room for one more identity than the files own: Bound,
// and the regular slack unless f's path states season 0.
func (e *Episodes) widen(f *FileEpisode) {
	e.bound++
	if !f.statesSpecials() {
		e.regularSlack++
	}
}

// markAliases sets identity.alias, looking each aliasable identity up among
// the SxxExx spans of its context season only.
func (e *Episodes) markAliases() {
	var bySeason map[int][]EpisodeSpan
	for i := range e.ids {
		a := &e.ids[i]
		if !a.aliasable || !a.ok {
			continue
		}
		if bySeason == nil {
			bySeason = make(map[int][]EpisodeSpan)
			for j := range e.ids {
				if b := &e.ids[j]; b.ok && b.span.Season != AbsoluteSeason {
					bySeason[b.span.Season] = append(bySeason[b.span.Season], b.span)
				}
			}
		}
		a.alias = slices.ContainsFunc(bySeason[a.context], func(b EpisodeSpan) bool {
			return b.First <= a.span.Last && a.span.First <= b.Last
		})
	}
}

// overlaps reports whether two identities' valid spans share an episode of
// one numbering (a season, or the absolute numbers).
func overlaps(ids []identity) bool {
	spans := make([]EpisodeSpan, 0, len(ids))
	for i := range ids {
		if ids[i].ok {
			spans = append(spans, ids[i].span)
		}
	}
	slices.SortFunc(spans, func(a, b EpisodeSpan) int {
		return cmp.Or(cmp.Compare(a.Season, b.Season), cmp.Compare(a.First, b.First))
	})
	for i := 1; i < len(spans); i++ {
		if spans[i].Season == spans[i-1].Season && spans[i].First <= spans[i-1].Last {
			return true
		}
	}
	return false
}

// alikeName is one owning name of the identity at index id of Episodes.ids.
type alikeName struct {
	name string
	id   int
}

// hasName reports whether named holds n.
func hasName(named map[alikeName]struct{}, n alikeName) bool {
	_, ok := named[n]
	return ok
}

// readFile is one cleaned census name's reading; under counts the census
// files each directory holds.
func readFile(name string, under map[string]int) FileEpisode {
	f := FileEpisode{Name: name}
	full := StripExt(name)
	inName := len(full) - len(StripExt(path.Base(name)))
	start := inName
	if !HasEpisodeEvidence(full[start:]) {
		for dir := path.Dir(name); dir != "." && dir != "/" && under[dir] == 1; dir = path.Dir(dir) {
			start = len(dir) - len(path.Base(dir))
		}
	}
	l, sxx := FileToken(full[start:])
	if l == nil {
		f.Shared = HasEpisodeEvidence(full)
		f.Context, f.Contexted = lastSeason(full)
		_, f.ContextSpanOK = lastSpan(full)
		return f
	}
	at, end := start+l[2], start+l[3]
	component := strings.LastIndexByte(full[:at], '/') + 1
	token := EpisodeVersion.ReplaceAllString(full[at:end], "")
	f.Owned, f.Absolute, f.InName = true, !sxx, at >= inName
	f.Frame = full[:at] + "\x00" + full[end:strings.IndexByte(full[end:]+"/", '/')+end]
	f.Span, f.SpanOK = spanOf(token, sxx)
	f.key = identityKey(token, sxx, f.Span, f.SpanOK)
	f.alike = full[:at] + token + full[end:]
	if sxx {
		f.Season, f.Seasoned = lastSeason(token)
	} else if folder, ok := lastSpan(full[:component]); ok && f.SpanOK && folder.First <= f.Span.First && f.Span.First <= folder.Last {
		f.Context, f.Contexted, f.ContextSpanOK = folder.Season, true, true
	}
	return f
}

// identityKey is an owned token's identity: its parsed span when valid, so
// two spellings of one episode are one, else its form and upper-cased text.
func identityKey(token string, sxx bool, span EpisodeSpan, ok bool) string {
	switch {
	case ok:
		return fmt.Sprintf("%d:%d-%d", span.Season, span.First, span.Last)
	case sxx:
		return "e" + strings.ToUpper(token)
	default:
		return "a" + token
	}
}

// FileToken is the episode token a census identity reads in s, as the
// submatch pairs of its last SxxExx token (EpisodeToken, sxx true), else of
// its last absolute number (AbsoluteEpisode), whose match ends before an
// opening bracket glued to the number; nil with neither.
func FileToken(s string) (l []int, sxx bool) {
	if l := lastSubmatchIndex(EpisodeToken, s); l != nil {
		return l, true
	}
	abs := lastSubmatchIndex(AbsoluteEpisode, s)
	if abs == nil {
		return nil, false
	}
	if abs[4] >= 0 {
		abs[1] = abs[4]
	}
	return abs[:4], false
}

// lastSeason is the season of s's last SxxExx token, false with none.
func lastSeason(s string) (int, bool) {
	l := lastSubmatchIndex(EpisodeToken, s)
	if l == nil {
		return 0, false
	}
	m := seasonEpisodeToken.FindStringSubmatch(EpisodeVersion.ReplaceAllString(strings.ToUpper(s[l[2]:l[3]]), ""))
	if m == nil {
		return 0, false
	}
	season, err := strconv.Atoi(m[1])
	return season, err == nil
}

// lastSpan is the span of s's last SxxExx token, false with none or an
// invalid one.
func lastSpan(s string) (EpisodeSpan, bool) {
	l := lastSubmatchIndex(EpisodeToken, s)
	if l == nil {
		return EpisodeSpan{}, false
	}
	return spanOf(EpisodeVersion.ReplaceAllString(s[l[2]:l[3]], ""), true)
}

// Files is each census file's reading, in census order.
func (e Episodes) Files() []FileEpisode { return e.files }

// Owned is the number of distinct identities the files own, one per owned
// token whether or not it states a valid span, so a range such as
// S01E01-E12 is one. Beside Bound it tells whether one name owns each
// identity and no folder token is shared; a file with no token anywhere
// counts in neither.
func (e Episodes) Owned() int { return len(e.ids) }

// Regular is the number of owned identities whose token states a valid
// span outside season 0 (identity.special), an alias counting once: the
// count a positive season's label rests on. An owned token that states
// none, such as episode 0, or a numbered special counts in Owned and Bound
// only.
func (e Episodes) Regular() int {
	n := 0
	for i := range e.ids {
		if id := &e.ids[i]; id.ok && !id.alias && !id.special {
			n++
		}
	}
	return n
}

// Bound is the most identities the tokens can hold, the count that refuses:
// Owned, plus one for each further name an identity is owned under, plus one
// for each Shared file.
func (e Episodes) Bound() int { return int(e.bound) }

// Restarts reports whether an episode is owned under two names that differ by
// more than its revision, or two owned spans overlap: a split, restarted
// numbering or an extra numbered alike, which no count can tell apart.
func (e Episodes) Restarts() bool { return e.restarts }

// Single is the span of the one episode the files hold, the one reading of
// "one episode": Bound is 1, no census file lacks a token (it could be
// another episode), and the token states a valid span that is not a
// cour-local absolute number (an owner's context season may renumber it).
func (e Episodes) Single() (EpisodeSpan, bool) {
	if e.bound != 1 || len(e.ids) != 1 || e.unnumbered != 0 || e.ids[0].local {
		return EpisodeSpan{}, false
	}
	return e.ids[0].span, e.ids[0].ok
}

// Spans is one span per owned episode, in census order. ok is false when a
// census file owns no token stating a valid span, on Restarts, or when an
// owned absolute number may be cour-local (Single's rule).
func (e Episodes) Spans() ([]EpisodeSpan, bool) {
	if e.restarts || slices.ContainsFunc(e.files, func(f FileEpisode) bool { return !f.Owned || !f.SpanOK }) {
		return nil, false
	}
	spans := make([]EpisodeSpan, 0, len(e.ids))
	for i := range e.ids {
		if e.ids[i].local {
			return nil, false
		}
		spans = append(spans, e.ids[i].span)
	}
	return spans, true
}

// Inexact reports whether the numbering restarts (Restarts), or the files
// hold at most one episode outside season 0 (Regular) without being one
// readable episode (Single): an owned token states none or is cour-local, or
// another file could be another episode. With no owned token, two or more
// files that could be episodes are inexact.
func (e Episodes) Inexact() bool {
	switch {
	case e.restarts:
		return true
	case e.Regular() > 1:
		return false
	case len(e.ids) > 0:
		_, single := e.Single()
		return !single
	}
	return e.bound+e.unnumbered > 1
}

// RefutesSeason reports whether the files prove they are no whole positive
// season: they own a token, no further owning name or shared folder token
// could hold a regular episode (regularSlack), and at most one owned token
// states a valid span outside season 0 (Regular), as one episode, one
// S01E01-E02 file, one episode beside an episode 0 or a numbered special. A
// census file with no token supplies no episode a season could count.
func (e Episodes) RefutesSeason() bool {
	return len(e.ids) > 0 && e.regularSlack == 0 && e.Regular() <= 1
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

// spanOf is the span of one version-stripped episode token, SxxExx (sxx) or
// an absolute number, and false when its range runs backwards or past
// maxSpanEpisodes or names episode 0.
func spanOf(token string, sxx bool) (EpisodeSpan, bool) {
	if !sxx {
		n, err := strconv.Atoi(token)
		if err != nil {
			return EpisodeSpan{}, false
		}
		return checkedSpan(AbsoluteSeason, n, n)
	}
	m := seasonEpisodeToken.FindStringSubmatch(strings.ToUpper(token))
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

func checkedSpan(season, first, last int) (EpisodeSpan, bool) {
	if first <= 0 || last < first || last-first >= maxSpanEpisodes {
		return EpisodeSpan{}, false
	}
	return EpisodeSpan{Season: season, First: first, Last: last}, true
}
