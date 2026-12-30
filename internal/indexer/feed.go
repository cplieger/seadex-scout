package indexer

import (
	"cmp"
	"fmt"
	"path"
	"regexp"
	"slices"
	"strings"
	"unicode"

	"github.com/cplieger/releasename/episode"
	"github.com/cplieger/seadex-scout/internal/classify"
	"github.com/cplieger/seadex-scout/internal/payload"
	"github.com/cplieger/seadex-scout/internal/release"
	"github.com/cplieger/seadex-scout/internal/seadex"
	"github.com/cplieger/seadex-scout/internal/tagfilter"
)

// EntryInfo is the per-show (per-AniList-id) metadata the compare cycle hands
// the feed writer for title synthesis: the show's own title as its arr knows it
// (or the AniList canonical title as fallback; empty when neither is known),
// its release year, the season the entry maps to, its media kind, and the
// TVDB id its mapping record carries.
type EntryInfo struct {
	Title string
	// SeriesTitle is the Sonarr series the entry is filed under, set only beside
	// TwinEpisodes: the title the release's Sonarr item is labeled with, since
	// Title keeps the entry's own name.
	SeriesTitle string
	// Withheld is why Sonarr is offered nothing under a film's entry.
	Withheld Withheld
	// Seasons are the TVDB seasons this entry's episodes fall into, as runs
	// of entry episodes from the map; nil for a film or when the map names
	// none. The RANGES, never a scalar: three measured
	// entries need 6, 8 and 2 distinct seasons across their packs, so one
	// season per entry mislabels most of them.
	Seasons []SeasonRange
	// TwinEpisodes are the TVDB episodes of season TwinSeason of SeriesTitle
	// this entry is, ascending, nil when the map states none.
	// TwinEntryEpisodes is the entry episode count they answer,
	// 0 when unknown. They let the feed serve a release a second time as
	// "<SeriesTitle> SxxEyy", which Sonarr can parse.
	TwinEpisodes      []int
	TwinEntryEpisodes int
	// TwinSeason is TwinEpisodes' season: 0 for a special, positive only for
	// a film placed on a regular season.
	TwinSeason int
	Year       int
	// Season is the season of the Sonarr series the entry's TVDB route places
	// its releases in (0 is the specials season), and SeasonKnown reports
	// whether one was resolved at all. A film with a TVDB route has one too:
	// its own titles never carry a season, but on the specials season it
	// makes its release a special for every holder (s0Decision).
	Season int
	// TvdbID is the series id the entry's mapping record carries, 0 when it has
	// none. It feeds the rendered tvdbid attribute, which is what lets Sonarr
	// resolve a series it could not parse out of the release title, and an
	// entry with none gets no app-made placement (wantedPlacement).
	TvdbID int
	// SomeSpecials reports that the map names specials for a part of a film
	// and none for the rest, so TwinEpisodes is nil.
	SomeSpecials bool
	SeasonKnown  bool
	Kind         MediaKind
}

// namesEpisodes reports whether the map names episodes of a series this entry
// is, whether or not one release can be labeled as them (twinRun).
func (info *EntryInfo) namesEpisodes() bool {
	return info.TvdbID > 0 && (len(info.TwinEpisodes) > 0 || info.SomeSpecials)
}

// MediaKind is what the producer's typing says an entry is. KindUnknown means
// nothing typed it: it renders as a series does.
type MediaKind uint8

// The media kinds.
const (
	KindUnknown MediaKind = iota
	KindSeries
	KindMovie
)

// SeasonRange is one TVDB season a run of the entry's episodes falls into:
// entry episodes First..Last are season Season, on its episodes from Episode
// on, 0 where the map does not give one each. Part reports that the season has
// episodes of other entries. This package's own copy of the map's fact (it
// imports neither mapping nor align, and EntryInfo is its only channel).
type SeasonRange struct {
	Season  int
	First   int
	Last    int
	Episode int
	Part    bool
}

// contains reports whether the whole episode span first..last sits inside the
// range.
func (r SeasonRange) contains(first, last int) bool {
	return r.First <= first && last <= r.Last
}

// EntryInfoFunc resolves the per-show (per-AniList-id) metadata the feed
// writer synthesizes RSS titles and categories from. It is total: an id the
// producer knows nothing about yields the zero EntryInfo (file-name
// fallback, anime category). The compare cycle supplies it; see
// entryInfoFunc for the nil-safe wrapper.
type EntryInfoFunc func(alID int) EntryInfo

// FeedInfo is the persisted metadata the compare cycle hands a feed pass. Its
// zero value is valid: file-name synthesis.
type FeedInfo struct {
	// Entry resolves the per-show metadata; nil yields the zero EntryInfo.
	Entry EntryInfoFunc
	// Tags is the exclude-tags policy the pass asks about the feed surface;
	// its zero value excludes nothing.
	Tags tagfilter.Filter
	// Switches are the Indexer settings' the pass journals and offers under.
	Switches Switches
}

// ref resolves one show's metadata to a fresh addressable value, for the title
// synthesizers that take it by pointer (EntryInfo outgrew the pass-by-value size).
func (f EntryInfoFunc) ref(alID int) *EntryInfo {
	info := f(alID)
	return &info
}

// entryInfoFunc normalizes a possibly-nil per-show metadata callback to a
// total function returning the zero EntryInfo (file-name fallback, anime
// category), so the journal and harvest paths never nil-check it.
func entryInfoFunc(info EntryInfoFunc) EntryInfoFunc {
	if info != nil {
		return info
	}
	return func(int) EntryInfo { return EntryInfo{} }
}

// categoriesFor maps a show's route to its Torznab categories: a film to
// Movies (Radarr), since Sonarr is offered a film only as its twin
// (twinsFor), and everything else to Anime. The unknown case defaults to
// Anime: a single-file OVA looks like a movie by file name, and a special
// mis-routed to Radarr can never match there.
func categoriesFor(isMovie bool) []int {
	if isMovie {
		return []int{catMovies}
	}
	return []int{catAnime}
}

// synthesizeTitle is the title of one curated torrent's RSS item: a film's
// name and year, a show's name with the placement the mapping and the files
// prove (wantedPlacement, where the release's season-0 decision lets it carry
// one: mayPlace) or else the files' own (ownPlacement), and a title made from
// the file's name for an entry with no name. A release with neither placement
// is served without one, never left out.
func synthesizeTitle(t *seadex.Torrent, meta *EntryInfo, mayPlace bool) string {
	title := strings.TrimSpace(meta.Title)
	switch {
	case title == "" && meta.Kind == KindMovie:
		return filmFileTitle(t)
	case title == "":
		return derivedTitle(t, meta, mayPlace)
	case meta.Kind == KindMovie && meta.Year > 0:
		return joinWithRevision([]string{fmt.Sprintf("%s (%d)", title, meta.Year)}, t, true)
	case meta.Kind == KindMovie:
		return joinWithRevision([]string{title}, t, true)
	}
	if w, ok := wantedPlacement(t, meta); ok && mayPlace {
		return headedTitle(title, w, t, false)
	}
	if w, ok := ownPlacement(t, meta); ok {
		return headedTitle(title, w, t, false)
	}
	return joinWithRevision([]string{title}, t, false)
}

// headedTitle is the series title show, renderToken(w) and t's flags, with
// the payload's revision token where joinWithRevision puts it. The token
// starts at byte len(show)+1.
func headedTitle(show string, w wanted, t *seadex.Torrent, film bool) string {
	return joinWithRevision([]string{show, renderToken(w)}, t, film)
}

// joinWithRevision joins a synthesized title's head (the show and its season or
// episode marker) to the release flags, with the payload's revision token
// (classify.Files) between the two when the title would otherwise read an
// older one: without it Sonarr reads Version 1 off a pack whose reissued
// episode is v2 and never sees the upgrade. The token is added only before a
// non-empty flag list, because Sonarr reads a trailing bracketed token as the
// release group, and only when the tokened title reads exactly the payload's
// version. film says that the entry is one.
func joinWithRevision(head []string, t *seadex.Torrent, film bool) string {
	rel := classify.Files(t, film)
	flags := releaseFlags(&rel, t)
	plain := strings.Join(slices.Concat(head, flags), " ")
	token := rel.Revision.Token()
	if len(flags) == 0 || token == "" || release.ParseTitleRevision(plain, film).Version >= rel.Revision.Version {
		return plain
	}
	tokened := strings.Join(slices.Concat(head, []string{token}, flags), " ")
	if release.ParseTitleRevision(tokened, film).Version != rel.Revision.Version {
		return plain
	}
	return tokened
}

// withRevision is title with the revision token of t's payload inserted at byte
// at, right after its placement token, when title reads an older revision and
// more text follows (joinWithRevision's trailing-token rule); title unchanged
// when the result would not read that revision exactly.
func withRevision(title string, at int, t *seadex.Torrent, film bool) string {
	rev := classify.Files(t, film).Revision
	token := rev.Token()
	if token == "" || release.ParseTitleRevision(title, film).Version >= rev.Version ||
		!strings.HasPrefix(title[at:], " ") || strings.TrimSpace(title[at:]) == "" {
		return title
	}
	revised := title[:at] + " " + token + title[at:]
	if release.ParseTitleRevision(revised, film).Version != rev.Version {
		return title
	}
	return revised
}

// packSeasonNumber resolves the season a PACK is labeled with, in the one
// precedence both title paths share: none when its files name several real
// seasons (namesSeasons), number fewer than two episodes outside season 0 or
// restart their numbering, else the entry's resolved season
// (fansub numbering is cour-local), else the one season its files are placed
// in (packFilesSeason). ok is false when no source pins a season; each caller
// then supplies its own fallback (no token on the assembled path, the file's
// own season half on the derived one).
func packSeasonNumber(e *payload.Episodes, meta *EntryInfo) (int, bool) {
	switch {
	case namesSeasons(e), e.Regular() < 2, e.Restarts():
		return 0, false
	case meta.SeasonKnown:
		return meta.Season, !outgrows(e, meta)
	}
	return packFilesSeason(e, meta.Seasons)
}

// outgrows reports whether a pack that does not name the entry's season holds more
// than it: its bare numbers stand beside another season's, or it has over half as
// many episodes again as an entry that has its season to itself.
func outgrows(e *payload.Episodes, meta *EntryInfo) bool {
	one, _, named := e.StatedSeason()
	if named && one == meta.Season {
		return false
	}
	bare := slices.ContainsFunc(e.Files(), func(f payload.FileEpisode) bool { return f.Absolute && f.SpanOK && !f.Contexted })
	last := 0
	for _, r := range meta.Seasons {
		if r.Season == meta.Season {
			last = max(last, r.Last)
		}
	}
	return one > 0 && bare || last > 0 && 2*e.Regular() > 3*last && !sharesSeason(meta, meta.Season)
}

// wholeEntry reports whether an unnumbered pack holds the entry: its videos,
// whose names this app reads no number in, are at least as many as the episodes
// the map puts on the entry's one season, extras counted, and not twice as many,
// which can be another season.
func wholeEntry(e *payload.Episodes, meta *EntryInfo) bool {
	if !meta.SeasonKnown || meta.Season < 1 {
		return false
	}
	episodes := 0
	for _, r := range meta.Seasons {
		if r.Season == meta.Season {
			episodes += r.Last - r.First + 1
		}
	}
	n := len(e.Files())
	return episodes > 1 && e.Bound() == 0 && n >= episodes && n < 2*episodes
}

// packFilesSeason is the one season every census file of a pack is placed
// in: its owned SxxExx season; else its folders' (payload.FileEpisode
// Context), where S00 abstains and a real season places unless the one range
// holding its absolute number names another, which places nothing; else that
// range. A file placed by none, two real seasons, or files that only abstain
// give no season: the app writes no whole S00 label. A real season only
// tokens stating no episode name, on a file or on a folder
// (payload.FileEpisode.SeasonUnproven), places nothing and refuses any other.
func packFilesSeason(e *payload.Episodes, ranges []SeasonRange) (season int, ok bool) {
	unproven := 0
	census := e.Files()
	for i := range census {
		f := &census[i]
		s, placed := filePlacement(f, ranges)
		switch {
		case !placed:
			return 0, false
		case s == 0:
		case f.SeasonUnproven():
			if unproven != 0 && s != unproven {
				return 0, false
			}
			unproven = s
		case season != 0 && s != season:
			return 0, false
		default:
			season = s
		}
	}
	if unproven != 0 && unproven != season {
		return 0, false
	}
	return season, season != 0
}

// filePlacement is the season packFilesSeason places one census file in. A
// number two ranges hold places nothing, a context season included.
func filePlacement(f *payload.FileEpisode, ranges []SeasonRange) (int, bool) {
	if f.Seasoned {
		return f.Season, true
	}
	r, hits := 0, 0
	if f.Absolute && f.SpanOK {
		r, hits = rangeSeason(f.Span, ranges)
	}
	switch {
	case !f.Contexted:
		return r, hits == 1
	case f.Context == 0:
		return 0, true
	case hits > 1 || hits == 1 && r != f.Context:
		return 0, false
	}
	return f.Context, true
}

// rangeSeason is the season of a range holding all of the absolute numbers s,
// with how many ranges do.
func rangeSeason(s payload.EpisodeSpan, ranges []SeasonRange) (season, hits int) {
	for _, r := range ranges {
		if r.contains(s.First, s.Last) {
			season, hits = r.Season, hits+1
		}
	}
	return season, hits
}

// releaseFlags returns the real, verifiable release flags in an arr-parseable
// suffix shape: the resolution, source and Remux the torrent's own file names
// state (rel), "Dual Audio" from SeaDex's structured flag, and the bracketed
// release group. A flag this app does not hold is omitted, never guessed.
// SeaDex's tags name no source or Remux, so the file names are the only evidence
// for them.
func releaseFlags(rel *release.Release, t *seadex.Torrent) []string {
	var flags []string
	remux := rel.Kind == release.KindRemux
	if rel.Resolution != "" {
		flags = append(flags, rel.Resolution)
	}
	// Sonarr picks a resolution for a source it reads without one (QualityParser.cs
	// L129-L283 at 5c6c271) and reads DVD at any resolution (L285-L289), so any
	// other source with no resolution is left out.
	if rel.Resolution != "" || rel.Source == release.SourceDVD {
		if web := rel.Source == release.SourceWebDL || rel.Source == release.SourceWebRip; web && rel.Words.Service != "" {
			flags = append(flags, rel.Words.Service)
		}
		// The flags follow the title head because Sonarr keeps the LAST source
		// match (L114-L115), and a show name can hold a source word.
		flags = append(flags, string(rel.Source))
	}
	// Without a resolution Sonarr and Radarr read no quality from it alone, and it
	// stands where the tracker's title brings the rest (completed).
	if remux {
		flags = append(flags, "Remux")
	}
	// A remux keeps the disc's own video, which these words, an encoder's, do
	// not name.
	if !remux {
		flags = append(flags, rel.Words.Video, rel.Words.Depth)
	}
	flags = append(flags, rel.Words.Audio)
	if t.DualAudio {
		flags = append(flags, "Dual Audio")
	}
	if g := strings.TrimSpace(t.ReleaseGroup); g != "" {
		flags = append(flags, "["+g+"]")
	}
	return slices.DeleteFunc(flags, func(f string) bool { return f == "" })
}

// placeToken is a placement in a title this app writes (renderToken), capture 1.
var placeToken = regexp.MustCompile(`[\s._(](S\d{2,}(?:E\d{2,}(?:-E\d{2,})?)?|- \d{2,3})(?:[\s._()\[]|$)`)

// completeTitle reports whether a title states a quality Sonarr and Radarr read
// as it is: a resolution and a source, or a DVD.
func completeTitle(title string, film bool) bool {
	q := release.Title(title, film)
	return q.Source == release.SourceDVD || q.Resolution != "" && q.Source != ""
}

// completed is title with the resolution, source and Remux it lacks taken from
// the tracker's title of the same release, right after its placement, else
// before its release group; unchanged where the two state different resolutions.
// Nothing else of a tracker's title is used: its season and episode are its
// uploader's.
func completed(title, tracker string, film bool) string {
	own, theirs := release.Title(title, film), release.Title(tracker, film)
	var add []string
	switch {
	case own.Resolution == "":
		add = append(add, theirs.Resolution)
	case theirs.Resolution != "" && theirs.Resolution != own.Resolution:
		return title
	}
	if own.Source == "" && (own.Resolution+theirs.Resolution != "" || theirs.Source == release.SourceDVD) {
		add = append(add, string(theirs.Source))
		own.Source = theirs.Source
	}
	if theirs.Kind == release.KindRemux && own.Kind != release.KindRemux && own.Source != "" && own.Source == theirs.Source {
		add = append(add, "Remux")
	}
	words := strings.Join(slices.DeleteFunc(add, func(w string) bool { return w == "" }), " ")
	if words == "" {
		return title
	}
	at := placedEnd(title)
	if at < 0 {
		at = len(title)
		if i := strings.LastIndex(title, " ["); i > 0 {
			at = i
		}
	}
	return fitsOr(title[:at]+" "+words+title[at:], title)
}

// placedEnd is where title's placement ends, negative for none: a season's before
// a bare number, which can stand in the show's name.
func placedEnd(title string) int {
	end := -1
	for _, m := range placeToken.FindAllStringSubmatchIndex(title, -1) {
		if title[m[2]] == 'S' {
			return m[3]
		}
		if end < 0 {
			end = m[3]
		}
	}
	return end
}

// fitsOr is title, or short when title is over the persisted field cap.
func fitsOr(title, short string) string {
	return cmp.Or(fitsRow(title), short)
}

// multiSpace collapses runs of whitespace left after removing a token.
var multiSpace = regexp.MustCompile(`\s{2,}`)

// ownPlacement is the placement a release's files state themselves: every one
// of them carries an SxxExx token of the same season, the entry's when that is
// known, and together they are a single's episodes, a pack of a positive season,
// or one run of specials. Sonarr imports by these names whatever title it
// grabbed, so they stand where wantedPlacement proves nothing. An entry that is
// not placeable gets none.
func ownPlacement(t *seadex.Torrent, meta *EntryInfo) (wanted, bool) {
	census := payload.EpisodesOf(t.Files)
	spans, ok := oneSeasonSpans(census.Files())
	if !ok || !placeable(meta) || meta.SeasonKnown && meta.Season != spans[0].Season {
		return wanted{}, false
	}
	season := spans[0].Season
	if len(spans) > 1 && census.Restarts() {
		return wanted{}, false
	}
	if season > 0 && len(spans) > 1 {
		return wanted{kind: wantSeason, season: season}, !sharesSeason(meta, season)
	}
	w := wanted{kind: wantEpisodes, season: season, first: spans[0].First, last: spans[0].Last}
	for _, s := range spans[1:] {
		if s.First != w.last+1 {
			return wanted{}, false
		}
		w.last = s.Last
	}
	return w, renderToken(w) != ""
}

// oneSeasonSpans is the distinct episode spans of files, ascending; ok is false
// unless every file states one under the same season.
func oneSeasonSpans(files []payload.FileEpisode) (spans []payload.EpisodeSpan, ok bool) {
	for i := range files {
		if f := &files[i]; !f.Seasoned || !f.SpanOK || f.Season != files[0].Season {
			return nil, false
		}
		spans = append(spans, files[i].Span)
	}
	slices.SortFunc(spans, func(a, b payload.EpisodeSpan) int {
		return cmp.Or(cmp.Compare(a.First, b.First), cmp.Compare(a.Last, b.Last))
	})
	spans = slices.Compact(spans)
	return spans, len(spans) > 0
}

// sharesSeason reports whether the entry is a part of season (SeasonRange.Part),
// whose label would claim the other entries' episodes.
func sharesSeason(meta *EntryInfo, season int) bool {
	return slices.ContainsFunc(meta.Seasons, func(r SeasonRange) bool { return r.Season == season && r.Part })
}

// derivedTitle is the title of an entry with no show title, from its file
// name, with the placement synthesizeTitle gives a show in place of the name's
// own episode, else with every season and episode taken out (unplacedName), as
// for an entry that is not placeable. A single keeps its own episode, under the
// entry's season when that is known.
func derivedTitle(t *seadex.Torrent, meta *EntryInfo, mayPlace bool) string {
	base, counted, named := fileNameBase(t)
	n := payload.ReadName(base, counted)
	switch {
	case !named:
		return base
	case !n.Stated() || !placeable(meta):
		return unplacedName(base, t.ReleaseGroup, &n)
	}
	w, proven := wantedPlacement(t, meta)
	if proven && mayPlace {
		if w.kind == wantAbsolute {
			return base
		}
		return relabel(base, &n, renderToken(w), t)
	}
	if own, ok := ownPlacement(t, meta); ok {
		return relabel(base, &n, renderToken(own), t)
	}
	return unplacedName(base, t.ReleaseGroup, &n)
}

// emptyBrackets and danglingDash are what a removed mark leaves.
var (
	emptyBrackets = regexp.MustCompile(`\[\s*\]|\(\s*\)`)
	danglingDash  = regexp.MustCompile(`\s-\s*([\[(]|$)`)
)

// unplacedName is base with every mark of its reading n taken out, and then what
// reads as one without them ("S01E05 E07"), since a season without its number
// would claim the whole season; for a name that is nothing else, group, else base.
func unplacedName(base, group string, n *payload.NameReading) string {
	name, marks := base, n.Marks
	for len(marks) > 0 {
		name = danglingDash.ReplaceAllString(unmarked(name, marks, 0), " $1")
		name = strings.TrimSpace(multiSpace.ReplaceAllString(name, " "))
		marks = payload.ReadName(name, false).Marks
	}
	if !hasText(name) {
		return cmp.Or(strings.TrimSpace(group), base)
	}
	return name
}

// unmarked is s, which begins at offset at of the name marks were read in,
// without them, the separators around them and the brackets they leave empty.
func unmarked(s string, marks []episode.Mark, at int) string {
	for _, m := range slices.Backward(marks) {
		s = strings.TrimRightFunc(s[:m.From-at], partSeparator) + " " + strings.TrimLeft(s[m.To-at:], " ._")
	}
	if len(marks) == 0 {
		return s
	}
	return emptyBrackets.ReplaceAllString(s, " ")
}

// unboxed is head and tail without the brackets that held nothing but what
// stood between the two.
func unboxed(head, tail string) (before, after string, alone bool) {
	before, opens := strings.CutSuffix(strings.TrimRightFunc(head, partSeparator), "[")
	after, closes := strings.CutPrefix(strings.TrimLeftFunc(tail, partSeparator), "]")
	if !opens || !closes {
		return head, tail, false
	}
	return before, after, true
}

// allBrackets is a text that is nothing but brackets, the last one's text apart.
var allBrackets = regexp.MustCompile(`^((?:\s*\[[^\[\]]*\])*)\s*\[([^\[\]]*)\]\s*$`)

// openTitle is front, what stands before a name's episode. Where that is nothing
// but brackets, the last one's text is the title and loses them, unless it is
// group.
func openTitle(front, group string) string {
	m := allBrackets.FindStringSubmatch(front)
	if len(m) == 0 || release.NormalizeGroup(m[2]) == release.NormalizeGroup(group) {
		return strings.TrimSpace(front)
	}
	return strings.TrimSpace(m[1] + " " + m[2])
}

// relabel is base with the episode of its reading n replaced by label, its
// other marks taken out, and the payload's revision token after the label,
// which dropped it (withRevision). A label that would stand alone in brackets
// loses them, and a title that stands only there its own: Sonarr reads no name
// in "[Title][S01][BDRIP]", and only the first episode of "[S01E01-E12]".
func relabel(base string, n *payload.NameReading, label string, t *seadex.Torrent) string {
	m := n.Marks[n.At]
	head, tail := unmarked(base[:m.From], n.Marks[:n.At], 0), unmarked(base[m.To:], n.Marks[n.At+1:], m.To)
	if before, after, alone := unboxed(head, tail); alone {
		head, tail = openTitle(before, t.ReleaseGroup)+" ", " "+strings.TrimLeft(after, " ")
	}
	// A number on its own takes the dash before it along: "Show - 05".
	if !strings.ContainsAny(base[m.From:m.To], "sSxX") {
		if head = strings.TrimRightFunc(head, partSeparator); head != "" {
			head += " "
		}
		tail = " " + strings.TrimLeft(multiSpace.ReplaceAllString(tail, " "), " _")
	}
	title := strings.TrimRightFunc(head+label+tail, unicode.IsSpace)
	return withRevision(title, len(head)+len(label), t, false)
}

// filmFileTitle is the title of a film with no title: its representative
// file's own base name, never a folder or a series derivation (derivedTitle). A
// film in parts (filmParts) drops the base name's part number, and takes the
// payload's revision token where it was, or before the name's first bracket when
// the number led it (withRevision); with no file, the release group.
func filmFileTitle(t *seadex.Torrent) string {
	f := representativeFile(t.Files)
	if f.Name == "" {
		return strings.TrimSpace(t.ReleaseGroup)
	}
	base := strings.TrimSpace(payload.StripExt(path.Base(f.Name)))
	n := payload.ReadName(base, f.Counted)
	if !n.Stated() || !filmParts(t, &f) {
		return base
	}
	m := n.Marks[n.At]
	head, tail, _ := unboxed(base[:m.From], base[m.To:])
	head = strings.TrimRightFunc(head, partSeparator)
	tail = strings.TrimLeftFunc(multiSpace.ReplaceAllString(tail, " "), partSeparator)
	title, at := tail, strings.IndexAny(tail, "([")-1
	if head != "" {
		title, at = strings.TrimRightFunc(head+" "+tail, unicode.IsSpace), len(head)
	}
	if at < 0 {
		return title
	}
	return withRevision(title, at, t, true)
}

// filmParts reports whether a film's files number two or more parts: distinct
// valid spans in the representative token's form and frame, its path with
// only the number changed (payload.FileEpisode.Frame), whose path component
// must name a title, so a bonus, another folder or another title never
// corroborates a part; an absolute number counts only in a file name, since a
// folder's "- NN" may be a year such as "- 2002".
func filmParts(t *seadex.Torrent, rep *payload.FileEpisode) bool {
	files := payload.EpisodesOf(t.Files).Files()
	if !rep.Owned || !strings.ContainsFunc(rep.Frame[strings.LastIndexByte(rep.Frame, '/')+1:], unicode.IsLetter) {
		return false
	}
	parts := make(map[payload.EpisodeSpan]bool)
	for i := range files {
		if f := &files[i]; f.Owned && f.SpanOK && f.Absolute == rep.Absolute && f.Frame == rep.Frame && (!f.Absolute || f.InName) {
			parts[f.Span] = true
		}
	}
	return len(parts) > 1
}

// partSeparator reports whether r may border a dropped part number: a space,
// a dot, an underscore or the dash of an absolute "- NN".
func partSeparator(r rune) bool { return unicode.IsSpace(r) || strings.ContainsRune("._-", r) }

// fileNameBase is the representative file's title base (titleBase), whether a
// bare number of it counts (payload.ReadName), and named true; with no such
// file, the release group and false.
func fileNameBase(t *seadex.Torrent) (base string, counted, named bool) {
	f := representativeFile(t.Files)
	if f.Name == "" {
		return strings.TrimSpace(t.ReleaseGroup), false, false
	}
	return strings.TrimSpace(titleBase(&f)), f.Counted, true
}

// namesSeasons reports whether the files name two or more real seasons
// (payload.Episodes.StatedSeason): no one-season label or claim fits them.
func namesSeasons(e *payload.Episodes) bool {
	_, ok, named := e.StatedSeason()
	return named && !ok
}

// titleBase picks the path fragment a DERIVED title headlines with: the file's
// own base name, or the nearest ancestor directory component when the base
// carries no episode evidence and that directory carries both episode evidence
// AND text of its own.
func titleBase(f *payload.FileEpisode) string {
	base := payload.StripExt(path.Base(f.Name))
	if f.InName {
		return base
	}
	// Walk the ancestors nearest-first over ONE cleaned split, so a component is
	// never re-derived and path.Dir is never called per step.
	for _, component := range slices.Backward(strings.Split(path.Dir(f.Name), "/")) {
		if n := payload.ReadName(component, false); n.Stated() && hasText(unmarked(component, n.Marks, 0)) {
			return component
		}
	}
	return base
}

// hasText reports whether s holds a letter or a digit, so that it could name a
// show at all.
func hasText(s string) bool {
	return strings.ContainsFunc(s, func(r rune) bool { return unicode.IsLetter(r) || unicode.IsDigit(r) })
}

// isPack reports whether a torrent may bundle more than one episode rather
// than hold a single one: its census can hold two or more
// (payload.Episodes.Bound). SeaDex stores a complete season that was never
// packed as one torrent per episode, so the file list separates the two.
func isPack(t *seadex.Torrent) bool {
	return payload.EpisodesOf(t.Files).Bound() > 1
}

// representativeFile picks the file name a title is derived from, from the
// episode population, so a first-listed sample or featurette never headlines
// it while a shorter first episode still can: the first census file owning a
// token with a season, then one owning an absolute number (a batch folder's token
// speaks for no file), each first among tokens that state a valid span, so an
// episode 0 headlines only a list with no numbered episode; else the first
// census file (a film), else the first file of the population (a sidecar-only
// list), else the zero value. A census name is cleaned.
func representativeFile(files []seadex.File) payload.FileEpisode {
	census := payload.EpisodesOf(files).Files()
	for _, spanned := range [...]bool{true, false} {
		for _, absolute := range [...]bool{false, true} {
			if i := slices.IndexFunc(census, func(f payload.FileEpisode) bool {
				return f.Owned && f.Absolute == absolute && (f.SpanOK || !spanned)
			}); i >= 0 {
				return census[i]
			}
		}
	}
	if len(census) > 0 {
		return census[0]
	}
	if pool := payload.Population(files); len(pool) > 0 {
		return payload.FileEpisode{Name: pool[0].Name}
	}
	return payload.FileEpisode{}
}

// entryURL is the SeaDex entry page of an AniList id, "" for an unknown one: an
// item's info URL (the feed's <comments>), so a person can see why it is listed.
func entryURL(alID int) string {
	return seadex.EntryURL(alID)
}

// validInfoHash returns h lowercased when it is a 40-char SHA-1 hex info hash,
// else "". SeaDex publishes the literal string "<redacted>" for AnimeBytes info
// hashes (private tracker), so this keeps a bogus value out of the feed's
// infohash attr; AB items are grabbed via their id-based download URL regardless.
func validInfoHash(h string) string {
	return seadex.ValidInfoHash(h)
}

// sortFeed orders a journal feed newest-first by first-seen time (stable, so
// items journaled in the same rebuild keep catalogue order). The journal is
// bounded by AGE alone (feedJournalMaxAge), never by count: growJournal marks
// every new identity seen before this runs, so an item evicted here would
// never reach RSS again. A size cap applies only as the feed is served
// (applyPaging, maxItems).
func sortFeed(items []journalItem) []journalItem {
	slices.SortStableFunc(items, func(a, b journalItem) int {
		return b.FirstSeen.Compare(a.FirstSeen)
	})
	return items
}
