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
// count, span and season a reader takes from the files comes from it. Every
// count is a function of the set of census files; only Files and Spans keep
// the census order.
type Episodes struct {
	files []FileEpisode
	ids   []identity
	// unnumbered counts the census files with no token anywhere: each may be
	// another episode, so it supplies no vote to any count. bound and
	// unnumbered are int32 so an Episodes stays a small value. regular and
	// room are the regular votes and whether the files leave room for
	// another (tally).
	bound, unnumbered int32
	regular           int
	restarts, room    bool
}

// identity is one owned token: its span when ok, and local when an owner
// reads it as an absolute number its context season may renumber.
type identity struct {
	span      EpisodeSpan
	ok, local bool
}

// vote is the regular episode, outside season 0, one owning name numbers:
// its form and the span it places.
type vote struct {
	form voteForm
	span EpisodeSpan
}

// voteForm is the numbering a vote is read in.
type voteForm uint8

const (
	// voteSeason is an SxxExx token, placed in its season.
	voteSeason voteForm = iota
	// voteLocal is an absolute number placed in its context season.
	voteLocal
	// voteBare is an absolute number no season places.
	voteBare
)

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
	// shares with other census files carries one; room: the nearest such
	// folder's token states a valid span and the file's stated season
	// (Stated) is not 0, so it could be one more regular episode.
	Owned, Shared, room bool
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
	// a file list can name one identity thousands of times. votes counts the
	// owning names behind each vote.
	named := make(map[alikeName]struct{})
	votes := make(map[vote]int32)
	for i := range census {
		f := readFile(path.Clean(census[i].Name), under)
		e.files = append(e.files, f)
		e.count(&f, index, named, votes)
	}
	e.restarts = e.restarts || overlaps(e.ids)
	season, one, _ := e.StatedSeason()
	e.tally(votes, one && season == 1)
	return e
}

func (e *Episodes) count(f *FileEpisode, index map[string]int, named map[alikeName]struct{}, votes map[vote]int32) {
	switch {
	case f.Shared:
		e.bound++
		e.room = e.room || f.room
		return
	case !f.Owned:
		e.unnumbered++
		return
	}
	at, known := index[f.key]
	if !known {
		at = len(e.ids)
		index[f.key] = at
		e.ids = append(e.ids, identity{span: f.Span, ok: f.SpanOK})
	}
	e.ids[at].local = e.ids[at].local || f.Absolute && f.Contexted
	name := alikeName{f.alike, at}
	if hasName(named, name) {
		return
	}
	named[name] = struct{}{}
	e.bound++
	e.restarts = e.restarts || known
	if v, ok := f.regularVote(); ok {
		votes[v]++
	}
}

// tally sets regular and room from votes, the owning names behind each
// vote. A vote behind two names leaves room: a split or restarted numbering.
// In each season, every SxxExx span and every absolute point is one vote,
// less the most pairs of a point and a distinct span holding it, which are
// one episode in two numbering forms. With s01, the files' only stated
// positive season is 1, and a bare number is a point there. Otherwise bare
// numbers count apart: they may copy placed episodes or be others, so the
// larger of the two counts is proven and both together leave room.
func (e *Episodes) tally(votes map[vote]int32, s01 bool) {
	spans := make(map[int][]EpisodeSpan)
	points := make(map[EpisodeSpan]struct{})
	bare := 0
	for v, names := range votes {
		e.room = e.room || names > 1
		switch {
		case v.form == voteSeason:
			spans[v.span.Season] = append(spans[v.span.Season], v.span)
		case v.form == voteLocal:
			points[v.span] = struct{}{}
		case s01:
			points[EpisodeSpan{Season: 1, First: v.span.First, Last: v.span.First}] = struct{}{}
		default:
			bare++
		}
	}
	bySeason := make(map[int][]int)
	for p := range points {
		bySeason[p.Season] = append(bySeason[p.Season], p.First)
	}
	placed := 0
	for _, s := range spans {
		placed += len(s)
	}
	for season, ns := range bySeason {
		placed += len(ns) - paired(ns, spans[season])
	}
	e.room = e.room || placed > 0 && bare > 0
	e.regular = max(placed, bare)
}

// paired is the most pairs of a point of points and a distinct span of spans
// holding it: spans by their last episode, each taking the lowest free point
// it holds.
func paired(points []int, spans []EpisodeSpan) int {
	slices.Sort(points)
	slices.SortFunc(spans, func(a, b EpisodeSpan) int { return cmp.Compare(a.Last, b.Last) })
	// free[i] leads to the first unpaired point at index i or after.
	free := make([]int, len(points)+1)
	for i := range free {
		free[i] = i
	}
	next := func(i int) int {
		for free[i] != i {
			free[i] = free[free[i]]
			i = free[i]
		}
		return i
	}
	n := 0
	for _, s := range spans {
		at, _ := slices.BinarySearch(points, s.First)
		if i := next(at); i < len(points) && points[i] <= s.Last {
			free[i] = i + 1
			n++
		}
	}
	return n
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
		f.Context, f.Contexted = lastSeason(full)
		_, f.ContextSpanOK = lastSpan(full)
		var valid bool
		valid, f.Shared = sharedToken(full)
		f.room = valid && !f.statesSeasonZero()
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

func (f *FileEpisode) regularVote() (vote, bool) {
	switch {
	case !f.Owned || !f.SpanOK || f.statesSeasonZero():
		return vote{}, false
	case !f.Absolute:
		return vote{voteSeason, f.Span}, true
	case f.Contexted:
		return vote{voteLocal, EpisodeSpan{Season: f.Context, First: f.Span.First, Last: f.Span.Last}}, true
	}
	return vote{voteBare, f.Span}, true
}

// sharedToken reads the token of the nearest folder of full that carries
// one, by FileToken over the path from that folder on: found, and whether it
// states a valid span.
func sharedToken(full string) (valid, found bool) {
	for end := strings.LastIndexByte(full, '/'); end >= 0; end = strings.LastIndexByte(full[:end], '/') {
		start := strings.LastIndexByte(full[:end], '/') + 1
		if l, sxx := FileToken(full[start:]); l != nil {
			_, valid = spanOf(EpisodeVersion.ReplaceAllString(full[start+l[2]:start+l[3]], ""), sxx)
			return valid, true
		}
	}
	return false, false
}

func (f *FileEpisode) statesSeasonZero() bool {
	s, ok := f.Stated()
	return ok && s == 0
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

// StatedSeason is the one real season the census files' paths state
// (FileEpisode.Stated, OneSeason).
func (e Episodes) StatedSeason() (season int, ok, named bool) {
	return OneSeason(e.files, (*FileEpisode).Stated)
}

// OneSeason is the one real season the files' seasons name, each read by
// season. named and ok hold when any file states a season, and ok fails
// again when two positive seasons differ. Season 0 abstains beside a
// positive season; with no other, the season is 0.
func OneSeason(files []FileEpisode, season func(*FileEpisode) (int, bool)) (one int, ok, named bool) {
	for i := range files {
		s, stated := season(&files[i])
		switch {
		case !stated:
		case !named:
			one, named = s, true
		case s == 0:
		case one == 0:
			one = s
		case s != one:
			return 0, false, true
		}
	}
	return one, named, named
}

// Owned is the number of distinct identities the files own, one per owned
// token whether or not it states a valid span, so a range such as
// S01E01-E12 is one. Beside Bound it tells whether one name owns each
// identity and no folder token is shared; a file with no token anywhere
// counts in neither.
func (e Episodes) Owned() int { return len(e.ids) }

// Regular is the least number of regular episodes, those outside season 0,
// the owning names prove (tally): the count a positive season's label rests
// on. A range file is one vote; a number paired with an SxxExx span that
// holds it, one episode in two numbering forms, adds none. A token that
// states no episode, such as episode 0, or a special counts in Owned and
// Bound only. Two placements of one raw token are two votes, so Regular may
// pass Owned, never Bound.
func (e Episodes) Regular() int { return e.regular }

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
// prove neither one readable episode (Single) nor two regular ones
// (Regular): an owned token states none or is cour-local, a number may copy
// another, or another file could be another episode. With no owned token,
// two or more files that could be episodes are inexact.
func (e Episodes) Inexact() bool {
	switch {
	case e.restarts:
		return true
	case e.regular > 1:
		return false
	case len(e.ids) > 0:
		_, single := e.Single()
		return !single
	}
	return e.bound+e.unnumbered > 1
}

// RefutesSeason reports whether the files prove they are no whole positive
// season: they own a token, Regular is at most one, and they leave no room
// for another regular episode (tally), as for one episode, one S01E01-E02
// file, or one episode beside an episode 0, a special or its own copy in
// another numbering form. A census file with no token supplies no episode a
// season could count.
func (e Episodes) RefutesSeason() bool {
	return len(e.ids) > 0 && !e.room && e.regular <= 1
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
