package indexer

import (
	"cmp"
	"fmt"
	"path"
	"regexp"
	"slices"
	"strings"
	"unicode"

	"github.com/cplieger/seadex-scout/internal/classify"
	"github.com/cplieger/seadex-scout/internal/payload"
	"github.com/cplieger/seadex-scout/internal/release"
	"github.com/cplieger/seadex-scout/internal/seadex"
)

// defaultSeaDexBaseURL is the SeaDex site base the writer builds per-item
// info links under (entryURL) and the reader's InfoURL allowlist is derived
// from (reload.go's seadexInfoHost) - the ONE source for both ends of the
// persisted feed.json contract. It references the canonical constant in
// internal/seadex (the package that owns the SeaDex contract) so it
// cannot drift from it.
const defaultSeaDexBaseURL = seadex.DefaultBaseURL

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
	// Seasons are the TVDB seasons this entry's episodes fall into, as runs
	// of entry episodes from the map; nil for a film, when the map names none
	// or under NonAiredOrder. The RANGES, never a scalar: three measured
	// entries need 6, 8 and 2 distinct seasons across their packs, so one
	// season per entry mislabels most of them.
	Seasons []SeasonRange
	// TwinEpisodes are the TVDB episodes of season TwinSeason of SeriesTitle
	// this entry is, ascending, nil when the map states none or under
	// NonAiredOrder. TwinEntryEpisodes is the entry episode count they answer,
	// 0 when unknown. They let the feed serve a release a second time as
	// "<SeriesTitle> SxxEyy", which Sonarr can parse.
	TwinEpisodes      []int
	TwinEntryEpisodes int
	// TwinSeason is TwinEpisodes' season: 0 for a special, positive only for
	// a film placed on a regular season.
	TwinSeason int
	// SomeSpecials reports that the map names specials for a part of a film
	// and none for the rest, so TwinEpisodes is nil.
	SomeSpecials bool
	Year         int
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
	TvdbID      int
	SeasonKnown bool
	Kind        MediaKind
	// NonAiredOrder reports that Sonarr numbers the series TvdbID names in
	// another order than TheTVDB's aired one. The producer then sets no season
	// fact, the entry's titles get no placement and no twin (wantedPlacement,
	// listingTwin), and a de-curated stored render loses its twin, or leaves
	// the journal when its title is not a film's (applyStoredOrder).
	NonAiredOrder bool
}

// namesEpisodes reports whether the map names episodes of a series this entry
// is, whether or not one release can be labeled as them (twinRun).
func (info *EntryInfo) namesEpisodes() bool {
	return info.TvdbID > 0 && (len(info.TwinEpisodes) > 0 || info.SomeSpecials)
}

// MediaKind is what the producer's typing says an entry is. KindUnknown means
// nothing typed it: it renders as a series does, but is no evidence that a
// stored title is not a film's (applyStoredOrder).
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
// zero value is valid: file-name synthesis, and no series known to use a
// non-aired order.
type FeedInfo struct {
	// Entry resolves the per-show metadata; nil yields the zero EntryInfo.
	Entry EntryInfoFunc
	// NonAiredOrder reports whether Sonarr numbers the series tvdbID names in
	// another order than TheTVDB's aired one; nil reports none.
	NonAiredOrder func(tvdbID int) bool
}

// nonAiredOrder is NonAiredOrder, false for a nil func.
func (f FeedInfo) nonAiredOrder(tvdbID int) bool {
	return f.NonAiredOrder != nil && f.NonAiredOrder(tvdbID)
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
		return joinWithRevision([]string{fmt.Sprintf("%s (%d)", title, meta.Year)}, t)
	case meta.Kind == KindMovie:
		return joinWithRevision([]string{title}, t)
	}
	if w, ok := wantedPlacement(t, meta); ok && mayPlace {
		return headedTitle(title, w, t)
	}
	if w, ok := ownPlacement(t, meta); ok {
		return headedTitle(title, w, t)
	}
	return joinWithRevision([]string{title}, t)
}

// headedTitle is the series title show, renderToken(w) and t's flags, with
// the payload's revision token where joinWithRevision puts it. The token
// starts at byte len(show)+1.
func headedTitle(show string, w wanted, t *seadex.Torrent) string {
	return joinWithRevision([]string{show, renderToken(w)}, t)
}

// joinWithRevision joins a synthesized title's head (the show and its season or
// episode marker) to the release flags, with the payload's revision token
// (classify.PayloadRevision) between the two when the title would otherwise
// read an older one: without it Sonarr reads Version 1 off a pack whose
// reissued episode is v2 and never sees the upgrade. The token is added only
// before a non-empty flag list, because Sonarr reads a trailing bracketed
// token as the release group, and only when the tokened title reads exactly
// the payload's version.
func joinWithRevision(head []string, t *seadex.Torrent) string {
	flags := releaseFlags(t)
	plain := strings.Join(slices.Concat(head, flags), " ")
	payloadRev := classify.PayloadRevision(t.Files)
	token := payloadRev.Token()
	if len(flags) == 0 || token == "" || release.ParseTitleRevision(plain).Version >= payloadRev.Version {
		return plain
	}
	tokened := strings.Join(slices.Concat(head, []string{token}, flags), " ")
	if release.ParseTitleRevision(tokened).Version != payloadRev.Version {
		return plain
	}
	return tokened
}

// withRevision is title with rev's token inserted at byte at, right after
// its placement token, when title reads an older revision and more text
// follows (joinWithRevision's trailing-token rule); title unchanged when the
// result would not read rev exactly.
func withRevision(title string, at int, rev release.Revision) string {
	token := rev.Token()
	if token == "" || release.ParseTitleRevision(title).Version >= rev.Version ||
		!strings.HasPrefix(title[at:], " ") || strings.TrimSpace(title[at:]) == "" {
		return title
	}
	revised := title[:at] + " " + token + title[at:]
	if release.ParseTitleRevision(revised).Version != rev.Version {
		return title
	}
	return revised
}

// packSeasonNumber resolves the season a PACK is labeled with, in the one
// precedence both title paths share: none when its files name several real
// seasons (namesSeasons), number fewer than two episodes outside season 0 or
// restart their numbering (ownedPack), else the entry's resolved season
// (fansub numbering is cour-local), else the one season its files are placed
// in (packFilesSeason). ok is false when no source pins a season; each caller
// then supplies its own fallback (no token on the assembled path, the file's
// own season half on the derived one).
func packSeasonNumber(t *seadex.Torrent, meta *EntryInfo) (int, bool) {
	switch {
	case namesSeasons(t.Files), !ownedPack(t):
		return 0, false
	case meta.SeasonKnown:
		return meta.Season, true
	}
	return packFilesSeason(t.Files, meta.Seasons)
}

// wholeEntry reports whether an unnumbered pack holds the entry: its videos,
// whose names this app reads no number in, are at least as many as the episodes
// the map puts on the entry's one season, extras counted, and not twice as many,
// which can be another season.
func wholeEntry(t *seadex.Torrent, meta *EntryInfo) bool {
	if !meta.SeasonKnown || meta.Season < 1 {
		return false
	}
	episodes := 0
	for _, r := range meta.Seasons {
		if r.Season == meta.Season {
			episodes += r.Last - r.First + 1
		}
	}
	e := payload.EpisodesOf(t.Files)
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
func packFilesSeason(files []seadex.File, ranges []SeasonRange) (season int, ok bool) {
	unproven := 0
	census := payload.EpisodesOf(files).Files()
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
		r, hits = rangeSeason(f.Span.First, ranges)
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

// rangeSeason is the season of a range holding absolute number n, with how
// many ranges hold it.
func rangeSeason(n int, ranges []SeasonRange) (season, hits int) {
	for _, r := range ranges {
		if r.contains(n, n) {
			season, hits = r.Season, hits+1
		}
	}
	return season, hits
}

// releaseFlags returns the real, verifiable release flags in an arr-parseable
// suffix shape: the resolution, source and Remux the torrent's own file names
// state, "Dual Audio" from SeaDex's structured flag, and the bracketed release
// group. A flag this app does not hold is omitted, never guessed. SeaDex's tags
// name no source or Remux, so the file names are the only evidence for them.
func releaseFlags(t *seadex.Torrent) []string {
	var flags []string
	// payload.Names owns which files vote, shared with the daemon.
	q := classify.FileQuality(t.Files)
	if q.Resolution != "" {
		flags = append(flags, q.Resolution)
	}
	// Sonarr picks a resolution for a source it reads without one (QualityParser.cs
	// L129-L283 at 5c6c271) and reads DVD at any resolution (L285-L289), so any
	// other source with no resolution is left out.
	if q.Resolution != "" || q.Source == release.SourceDVD {
		if web := q.Source == release.SourceWebDL || q.Source == release.SourceWebRip; web && q.Words.Service != "" {
			flags = append(flags, q.Words.Service)
		}
		if tok := sonarrSourceTokens[q.Source]; tok != "" {
			flags = append(flags, tok)
		}
		if q.Remux {
			flags = append(flags, "Remux")
		}
	}
	// A remux keeps the disc's own video, which these words, an encoder's, do
	// not name.
	if !q.Remux {
		flags = append(flags, q.Words.Video, q.Words.Depth)
	}
	flags = append(flags, q.Words.Audio)
	if t.DualAudio {
		flags = append(flags, "Dual Audio")
	}
	if g := strings.TrimSpace(t.ReleaseGroup); g != "" {
		flags = append(flags, "["+g+"]")
	}
	return slices.DeleteFunc(flags, func(f string) bool { return f == "" })
}

// placeToken is a placement in a title this app writes (renderToken), capture 1.
var placeToken = regexp.MustCompile(`[\s._](S\d{2,}(?:E\d{2,}(?:-E\d{2,})?)?|- \d{2,3})(?:[\s._(\[]|$)`)

// completeTitle reports whether a title states a quality Sonarr and Radarr read
// as it is: a resolution and a source, or a DVD.
func completeTitle(title string) bool {
	q := classify.TitleQuality(title)
	return q.Source == release.SourceDVD || q.Resolution != "" && q.Source != ""
}

// completed is title with the resolution, source and Remux it lacks taken from
// the tracker's title of the same release, right after its placement, else
// before its release group; unchanged where the two state different resolutions.
// Nothing else of a tracker's title is used: its season and episode are its
// uploader's.
func completed(title, tracker string) string {
	own, theirs := classify.TitleQuality(title), classify.TitleQuality(tracker)
	var add []string
	switch {
	case own.Resolution == "":
		add = append(add, theirs.Resolution)
	case theirs.Resolution != "" && theirs.Resolution != own.Resolution:
		return title
	}
	if own.Source == "" && (own.Resolution+theirs.Resolution != "" || theirs.Source == release.SourceDVD) {
		add = append(add, sonarrSourceTokens[theirs.Source])
		own.Source = theirs.Source
	}
	if theirs.Remux && !own.Remux && own.Source != "" && own.Source == theirs.Source {
		add = append(add, "Remux")
	}
	words := strings.Join(slices.DeleteFunc(add, func(w string) bool { return w == "" }), " ")
	if words == "" {
		return title
	}
	at := len(title)
	if m := placeToken.FindStringSubmatchIndex(title); m != nil {
		at = m[3]
	} else if i := strings.LastIndex(title, " ["); i > 0 {
		at = i
	}
	return fitsOr(title[:at]+" "+words+title[at:], title)
}

// fitsOr is title, or short when title is over the persisted field cap.
func fitsOr(title, short string) string {
	return cmp.Or(fitsRow(title), short)
}

// sonarrSourceTokens spells each source as Sonarr's SourceRegex reads it
// (https://github.com/Sonarr/Sonarr/blob/5c6c271fdabaf3f6dda17511672f1f2ad7596ec5/src/NzbDrone.Core/Parser/QualityParser.cs#L17-L30).
// The flags follow the title head because Sonarr keeps the LAST source match
// (L114-L115), and a show name can hold a source word; " Remux" satisfies
// RemuxRegex's leading delimiter (L66).
var sonarrSourceTokens = map[release.Source]string{
	release.SourceBluray: "BluRay",
	release.SourceWebDL:  "WEB-DL",
	release.SourceWebRip: "WEBRip",
	release.SourceTV:     "HDTV",
	release.SourceDVD:    "DVD",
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
// last token, else with every token taken out (unplacedName), as for an entry
// that is not placeable. A single keeps its own token, under the entry's season
// when that is known.
func derivedTitle(t *seadex.Torrent, meta *EntryInfo, mayPlace bool) string {
	base, named := fileNameBase(t)
	l, sxx := payload.FileToken(base)
	switch {
	case !named:
		return base
	case l == nil || !placeable(meta):
		return unplacedName(base, t.ReleaseGroup)
	}
	w, proven := wantedPlacement(t, meta)
	if proven && mayPlace {
		if w.kind == wantAbsolute {
			return base
		}
		return relabel(base, l, sxx, renderToken(w), t)
	}
	if own, ok := ownPlacement(t, meta); ok {
		return relabel(base, l, sxx, renderToken(own), t)
	}
	return unplacedName(base, t.ReleaseGroup)
}

// seasonMark is a season on its own in a file name (Show S2 - 05), which without
// its number would claim the whole season; emptyBrackets and danglingDash are what
// a removed token leaves.
var (
	seasonMark    = regexp.MustCompile(`(?i)([\s._\-\[(])(?:S|Season[\s._])\d{1,2}(?:-(?:S|Season[\s._])?\d{1,2})*([\s._\-\[\]()]|$)`)
	emptyBrackets = regexp.MustCompile(`\[\s*\]|\(\s*\)`)
	danglingDash  = regexp.MustCompile(`\s-\s*([\[(]|$)`)
)

// unplacedName is base with every episode token and season mark taken out; for a
// name that is nothing else, group, else base. What is taken out and the spaces
// it leaves can bring another token to light ("Show -  07"), so it looks again.
func unplacedName(base, group string) string {
	if !hasNonTokenText(base) {
		return cmp.Or(strings.TrimSpace(group), base)
	}
	name := withoutTokens(base)
	for l, _ := payload.FileToken(name); l != nil; l, _ = payload.FileToken(name) {
		name = withoutTokens(name)
	}
	return cmp.Or(name, strings.TrimSpace(group), base)
}

// withoutTokens is name without the episode tokens and season marks it shows,
// and tidied up.
func withoutTokens(name string) string {
	for l, sxx := payload.FileToken(name); l != nil; l, sxx = payload.FileToken(name) {
		start, end := l[0], l[1]
		if sxx {
			start, end = l[2], l[3]
		}
		name = strings.TrimRightFunc(name[:start], partSeparator) + " " + strings.TrimLeft(name[end:], " ._")
	}
	for seasonMark.MatchString(name) {
		name = seasonMark.ReplaceAllString(name, "$1$2")
	}
	name = emptyBrackets.ReplaceAllString(name, " ")
	return strings.TrimSpace(multiSpace.ReplaceAllString(danglingDash.ReplaceAllString(name, " $1"), " "))
}

// relabel is base with its last episode token, at FileToken's submatches l,
// replaced by label, and the payload's revision token after it when the
// label dropped it (withRevision).
func relabel(base string, l []int, sxx bool, label string, t *seadex.Torrent) string {
	title, end := base[:l[2]]+label+base[l[3]:], l[2]+len(label)
	if !sxx {
		head, tail := absoluteSides(base, l)
		title = strings.TrimSpace(head + " " + label + " " + tail)
		end = strings.Index(title, label) + len(label)
		if head != "" {
			end = len(head) + 1 + len(label)
		}
	}
	return withRevision(title, end, classify.PayloadRevision(t.Files))
}

// absoluteSides is base around its last absolute token, at FileToken's
// submatches l. Only that token goes, as with an SxxExx token: a
// " - NN"-shaped title segment is kept. The head keeps its bytes, so the
// series a reader finds in the file name sits at the same offsets in the
// title.
func absoluteSides(base string, l []int) (head, tail string) {
	head = strings.TrimRightFunc(base[:l[0]], unicode.IsSpace)
	return head, strings.TrimSpace(multiSpace.ReplaceAllString(base[l[1]:], " "))
}

// filmFileTitle is the title of a film with no title: its representative
// file's own base name, never a folder or a series derivation (derivedTitle). A
// film in parts (filmParts) drops the base name's last part number, an SxxExx
// token or an absolute "- NN", and takes the payload's revision token where it
// was, or before the name's first bracket when the number led it
// (withRevision); with no file, the release group.
func filmFileTitle(t *seadex.Torrent) string {
	name := representativeFile(t.Files)
	if name == "" {
		return strings.TrimSpace(t.ReleaseGroup)
	}
	base := strings.TrimSpace(payload.StripExt(path.Base(name)))
	if !filmParts(t, name) {
		return base
	}
	var head, tail string
	switch l, sxx := payload.FileToken(base); {
	case l == nil:
		return base
	case sxx:
		head, tail = base[:l[2]], base[l[3]:]
	default:
		head, tail = base[:l[0]], base[l[1]:]
	}
	head = strings.TrimRightFunc(head, partSeparator)
	tail = strings.TrimLeftFunc(multiSpace.ReplaceAllString(tail, " "), partSeparator)
	title, at := tail, strings.IndexAny(tail, "([")-1
	if head != "" {
		title, at = strings.TrimRightFunc(head+" "+tail, unicode.IsSpace), len(head)
	}
	if at < 0 {
		return title
	}
	return withRevision(title, at, classify.PayloadRevision(t.Files))
}

// filmParts reports whether a film's files number two or more parts: distinct
// valid spans in the representative token's form and frame, its path with
// only the number changed (payload.FileEpisode.Frame), whose path component
// must name a title, so a bonus, another folder or another title never
// corroborates a part; an absolute number counts only in a file name, since a
// folder's "- NN" may be a year such as "- 2002".
func filmParts(t *seadex.Torrent, name string) bool {
	files := payload.EpisodesOf(t.Files).Files()
	at := slices.IndexFunc(files, func(f payload.FileEpisode) bool { return f.Name == name })
	if at < 0 || !files[at].Owned {
		return false
	}
	rep := &files[at]
	if !strings.ContainsFunc(rep.Frame[strings.LastIndexByte(rep.Frame, '/')+1:], unicode.IsLetter) {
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

// fileNameBase is the representative file's title base (titleBase), and
// named true; with no such file, the release group and false.
func fileNameBase(t *seadex.Torrent) (base string, named bool) {
	name := representativeFile(t.Files)
	if name == "" {
		return strings.TrimSpace(t.ReleaseGroup), false
	}
	return strings.TrimSpace(titleBase(name)), true
}

// packSeason is the season a multi-episode pack's FULL file list names: its
// one REAL (non-zero) season, so a pack bundling S00 specials with an S01
// season labels S01, never the specials bucket its first file happens to sit
// in, and 0 for a pack whose files are all S00 (a specials pack). Each census
// file votes the season its path states (payload.FileEpisode.Stated), a
// folder's included, so any season stated refuses another. named is false
// when none states one; ok is false too when the files name several real
// seasons, since a multi-season pack has no token (renderToken).
func packSeason(files []seadex.File) (season int, ok, named bool) {
	return payload.EpisodesOf(files).StatedSeason()
}

// namesSeasons reports whether the files name two or more real seasons
// (packSeason): no one-season label or claim fits them.
func namesSeasons(files []seadex.File) bool {
	_, ok, named := packSeason(files)
	return named && !ok
}

// titleBase picks the path fragment a DERIVED title headlines with: the file's
// own base name, or the nearest ancestor directory component when the base
// carries no episode evidence and that directory carries both episode evidence
// AND text of its own.
func titleBase(name string) string {
	base := payload.StripExt(path.Base(name))
	if payload.HasEpisodeEvidence(base) {
		return base
	}
	// Walk the ancestors nearest-first over ONE cleaned split, so a component is
	// never re-derived and path.Dir is never called per step.
	for _, component := range slices.Backward(strings.Split(path.Dir(name), "/")) {
		if component == "" {
			continue
		}
		if payload.HasEpisodeEvidence(component) && hasNonTokenText(component) {
			return component
		}
	}
	return base
}

// hasNonTokenText reports whether a path fragment carries letters or digits
// beyond its episode tokens - i.e. whether it could name a show at all. A
// fragment that is nothing but its token ("S01E01") is not a release name.
func hasNonTokenText(s string) bool {
	for before := ""; s != before; { // a token glued to another shows once that is gone
		before, s = s, payload.AbsoluteEpisode.ReplaceAllString(payload.EpisodeToken.ReplaceAllString(s, " "), " ")
	}
	for _, r := range s {
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			return true
		}
	}
	return false
}

// ownedPack reports whether t's files number two or more episodes outside
// season 0 and their numbering never restarts (payload.Episodes.Regular):
// only then may a pack's label rest on its files, where isPack only refuses.
func ownedPack(t *seadex.Torrent) bool {
	e := payload.EpisodesOf(t.Files)
	return e.Regular() > 1 && !e.Restarts()
}

// isPack reports whether a torrent may bundle more than one episode rather
// than hold a single one: its census can hold two or more
// (payload.Episodes.Bound). SeaDex stores a complete season that was never
// packed as one torrent per episode, so the file list separates the two.
func isPack(t *seadex.Torrent) bool {
	return payload.EpisodesOf(t.Files).Bound() > 1
}

// episodeSpan is the span of the one episode a census holds
// (payload.Episodes.Single).
func episodeSpan(files []seadex.File) (payload.EpisodeSpan, bool) {
	return payload.EpisodesOf(files).Single()
}

// representativeFile picks the file name a title is derived from, from the
// episode population, so a first-listed sample or featurette never headlines
// it while a shorter first episode still can: the first census file owning an
// SxxExx token, then one owning an absolute number (a batch folder's token
// speaks for no file), each first among tokens that state a valid span, so an
// episode 0 headlines only a list with no numbered episode; else the first
// census file (a film), else the first file of the population (a sidecar-only
// list). A census name is cleaned.
func representativeFile(files []seadex.File) string {
	census := payload.EpisodesOf(files).Files()
	for _, spanned := range [...]bool{true, false} {
		for _, absolute := range [...]bool{false, true} {
			if i := slices.IndexFunc(census, func(f payload.FileEpisode) bool {
				return f.Owned && f.Absolute == absolute && (f.SpanOK || !spanned)
			}); i >= 0 {
				return census[i].Name
			}
		}
	}
	if len(census) > 0 {
		return census[0].Name
	}
	if pool := payload.Population(files); len(pool) > 0 {
		return pool[0].Name
	}
	return ""
}

// entryURL is the SeaDex entry page for an AniList id under the canonical
// site base (seadex.DefaultBaseURL, the same constant defaultSeaDexBaseURL -
// and through it the reader's InfoURL allowlist - is derived from), or "" when
// the id is unknown - the per-item info URL (the feed <comments>), so the
// operator can see why a release is curated. The URL rule is the shared
// SeaDex contract in internal/seadex; this is a thin delegate, like
// validInfoHash.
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
// items journaled in the same rebuild keep catalogue order). The persisted
// journal is deliberately bounded by AGE alone (feedJournalMaxAge,
// journal.go), never by count: growJournal marks every new identity seen
// before this runs, so evicting an item here would permanently deny it RSS
// exposure (the publication log can never re-admit it). Size caps apply only at
// render/serve time (applyPaging + maxItems, query.go), evicting from the
// rendered view, and maxFeedBytes bounds the persisted snapshot as a whole.
func sortFeed(items []journalItem) []journalItem {
	slices.SortStableFunc(items, func(a, b journalItem) int {
		return b.FirstSeen.Compare(a.FirstSeen)
	})
	return items
}
