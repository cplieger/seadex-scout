package indexer

import (
	"fmt"
	"path"
	"regexp"
	"slices"
	"strconv"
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
	Year       int
	// Season is the season number this entry's releases belong to, and SeasonKnown
	// reports whether one was resolved at all.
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
	// twinCandidate), and a de-curated stored render loses its twin, or leaves
	// the journal when its title is not a film's (applyStoredOrder).
	NonAiredOrder bool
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
// entry episodes First..Last are season Season. This package's own copy of
// the map's fact (it imports neither mapping nor align, and EntryInfo is its
// only channel).
type SeasonRange struct {
	Season int
	First  int
	Last   int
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

// synthesizeTitle is the unchecked title of one curated torrent, the order
// renderJournalItem sorts occurrences by and a film's RSS title; rssTitle
// checks every series title it serves.
func synthesizeTitle(t *seadex.Torrent, meta *EntryInfo) string {
	title := strings.TrimSpace(meta.Title)
	switch {
	case title == "" && meta.Kind == KindMovie:
		return filmFileTitle(t)
	case title == "":
		return derivedTitle(t, meta)
	case meta.Kind == KindMovie && meta.Year > 0:
		return joinWithRevision([]string{fmt.Sprintf("%s (%d)", title, meta.Year)}, t)
	case meta.Kind == KindMovie:
		return joinWithRevision([]string{title}, t)
	}
	if w, ok := wantedPlacement(t, meta); ok {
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
// between the two when the title would otherwise read an older revision than
// the newest payload file carries: without it Sonarr reads Version 1 off a pack
// whose reissued episode is v2 and never sees the upgrade. The token is added
// only before a non-empty flag list, because Sonarr reads a trailing bracketed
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
// seasons (Sonarr would take the whole batch as that one season) or own fewer
// than two episodes (ownedPack), else the entry's resolved season (fansub
// numbering is cour-local), else the one season its files are placed in
// (packFilesSeason) unless a shared folder names another. ok is false when no
// source pins a season; each caller then supplies its own fallback (no token
// on the assembled path, the file's own season half on the derived one).
func packSeasonNumber(t *seadex.Torrent, meta *EntryInfo) (int, bool) {
	switch _, ok, named := packSeason(t.Files); {
	case named && !ok, !ownedPack(t):
		return 0, false
	case meta.SeasonKnown:
		return meta.Season, true
	}
	s, ok := packFilesSeason(t.Files, meta.Seasons)
	if !ok || sharedFolderNamesAnother(t.Files, s) {
		return 0, false
	}
	return s, true
}

// sharedFolderNamesAnother reports whether a census file that owns no SxxExx
// token sits under a folder other files share whose last SxxExx token names a
// season other than season: the files' own placement contradicts a folder
// over them, so neither is the pack's label.
func sharedFolderNamesAnother(files []seadex.File, season int) bool {
	census := payload.Census(files)
	own := payload.OwnEpisodeKeys(census)
	for i := range census {
		if payload.EpisodeToken.MatchString(own(census[i].Name)) {
			continue
		}
		if s, ok := fileSeason(payload.EpisodeKeyBase(census[i].Name), nil); ok && s != season {
			return true
		}
	}
	return false
}

// packFilesSeason is the one season every census file of a pack is placed
// in, read from the token the file owns (payload.OwnEpisodeKeys): its last
// SxxExx token, else the one season range holding its absolute "- NN"
// number, so a range never rewrites a token a file name carries. A file
// placed by none of these, or files in two real seasons, give no season; a
// season 0 file abstains beside a real season, as in packSeason.
func packFilesSeason(files []seadex.File, ranges []SeasonRange) (season int, ok bool) {
	census := payload.Census(files)
	own := payload.OwnEpisodeKeys(census)
	for i := range census {
		s, placed := fileSeason(own(census[i].Name), ranges)
		switch {
		case !placed:
			return 0, false
		case s == 0:
			ok = true
		case season != 0 && s != season:
			return 0, false
		default:
			season, ok = s, true
		}
	}
	return season, ok
}

// fileSeason places one file's episode key base: its last SxxExx token's
// season, else the season of the one range holding its absolute number.
func fileSeason(base string, ranges []SeasonRange) (int, bool) {
	if l := payload.LastSubmatchIndex(payload.EpisodeToken, base); l != nil {
		s, err := strconv.Atoi(base[l[4]+1 : l[5]])
		return s, err == nil
	}
	l := payload.LastSubmatchIndex(payload.AbsoluteEpisode, base)
	if l == nil {
		return 0, false
	}
	n, err := strconv.Atoi(payload.EpisodeVersion.ReplaceAllString(base[l[2]:l[3]], ""))
	if err != nil {
		return 0, false
	}
	season, hits := 0, 0
	for _, r := range ranges {
		if r.contains(n, n) {
			season, hits = r.Season, hits+1
		}
	}
	return season, hits == 1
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
		if tok := sonarrSourceTokens[q.Source]; tok != "" {
			flags = append(flags, tok)
		}
		if q.Remux {
			flags = append(flags, "Remux")
		}
	}
	if t.DualAudio {
		flags = append(flags, "Dual Audio")
	}
	if g := strings.TrimSpace(t.ReleaseGroup); g != "" {
		flags = append(flags, "["+g+"]")
	}
	return flags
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

// derivedTitle is the unchecked title of an entry with no show title
// (derive's); derivedApproved checks it.
func derivedTitle(t *seadex.Torrent, meta *EntryInfo) string { return derive(t, meta).title }

// derived is a title made from a file name, with where its placement
// token's numbers sit when it has one.
type derived struct {
	title string
	// base is the file name part the title was made from.
	base       string
	start, end int
	placed     bool
}

// derive is the file-name derivation with the entry's known mapping
// applied: a pack's last episode token collapses to its season label
// (packSeasonNumber) and, when the collapse dropped it, the payload's revision
// token (withRevision); a single release's last SxxExx token gets the entry's
// resolved season (the cour-local correction wantedPlacement applies on the
// assembled path). A single release's absolute "- NN" or marker-less name is
// never relabeled, and a pack whose files name several real seasons keeps its
// name whole.
func derive(t *seadex.Torrent, meta *EntryInfo) derived {
	base, named := fileNameBase(t)
	if !named {
		return derived{title: base}
	}
	if !isPack(t) {
		return deriveEpisode(base, meta)
	}
	if _, ok, named := packSeason(t.Files); named && !ok {
		return derived{title: base, base: base}
	}
	s, labeled := packSeasonNumber(t, meta)
	label := renderToken(wanted{kind: wantSeason, season: s})
	d := derived{title: base, base: base}
	if l := payload.LastSubmatchIndex(payload.EpisodeToken, base); l != nil {
		// Only the LAST episode token collapses: scene naming puts the marker after
		// the title, so an SxxExx-shaped substring of the title is kept verbatim.
		if !labeled {
			d.title = base[:l[2]] + base[l[4]:l[5]] + base[l[3]:]
			return d
		}
		d.title, d.start, d.end, d.placed = base[:l[2]]+label+base[l[3]:], l[2], l[2]+len(label), true
	} else if l := payload.LastSubmatchIndex(payload.AbsoluteEpisode, base); l != nil {
		// Only the LAST absolute token collapses, as above: a " - NN"-shaped title
		// segment is kept. The head keeps its bytes, so the series a reader finds
		// in the file name sits at the same offsets in the title.
		head := strings.TrimRightFunc(base[:l[0]], unicode.IsSpace)
		tail := strings.TrimSpace(multiSpace.ReplaceAllString(base[l[1]:], " "))
		if !labeled {
			d.title = strings.TrimSpace(head + " " + tail)
			return d
		}
		d.start = len(head) + 1
		if head == "" {
			d.start = 0
		}
		d.title, d.end, d.placed = strings.TrimSpace(head+" "+label+" "+tail), d.start+len(label), true
	}
	if d.placed {
		d.title = withRevision(d.title, d.end, classify.PayloadRevision(t.Files))
	}
	return d
}

// filmFileTitle is the title of a film with no title: its representative
// file's own base name, never a folder or a series derivation (derive). A
// film in parts (filmParts) drops the base name's last part number, an SxxExx
// token or an absolute "- NN", and takes the payload's revision token where
// it was, or before the name's first bracket when the number led it
// (withRevision); with no file, the release group.
func filmFileTitle(t *seadex.Torrent) string {
	name := representativeFile(t.Files)
	if name == "" {
		return strings.TrimSpace(t.ReleaseGroup)
	}
	base := strings.TrimSpace(payload.StripExt(path.Base(name)))
	if !filmParts(t, base) {
		return base
	}
	var head, tail string
	if l := payload.LastSubmatchIndex(payload.EpisodeToken, base); l != nil {
		head, tail = base[:l[2]], base[l[3]:]
	} else if l := payload.LastSubmatchIndex(payload.AbsoluteEpisode, base); l != nil {
		head, tail = base[:l[0]], base[l[1]:]
	} else {
		return base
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

// filmParts reports whether a film's files number its parts: two or more
// file names carry part numbers (payload.NamedEpisodes), or base, the
// representative file's name, carries an SxxExx token and the files own two
// or more (payload.OwnedEpisodes). A folder's absolute "- NN" alone never
// numbers a part beside an absolute name, which a year such as "- 2002" can be.
func filmParts(t *seadex.Torrent, base string) bool {
	census := payload.Census(t.Files)
	if payload.NamedEpisodes(census) > 1 {
		return true
	}
	return payload.EpisodeToken.MatchString(base) && payload.OwnedEpisodes(census) > 1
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

// deriveEpisode is derive for a single release: its file name base, the
// season half of its last SxxExx token relabeled to the entry's resolved
// season, its token's numbers ending before a version suffix.
func deriveEpisode(base string, meta *EntryInfo) derived {
	if l := payload.LastSubmatchIndex(payload.EpisodeToken, base); l != nil {
		d := derived{title: base, base: base, start: l[2], end: l[3] - versionLen(base[l[2]:l[3]]), placed: true}
		if meta.SeasonKnown {
			half := renderToken(wanted{kind: wantSeason, season: meta.Season})
			d.title = base[:l[4]] + half + base[l[5]:]
			d.end += len(half) - (l[5] - l[4])
		}
		return d
	}
	if l := payload.LastSubmatchIndex(payload.AbsoluteEpisode, base); l != nil {
		return derived{title: base, base: base, start: l[2], end: l[3] - versionLen(base[l[2]:l[3]]), placed: true}
	}
	return derived{title: base, base: base}
}

// versionLen is the length of token's trailing vN revision, 0 with none.
func versionLen(token string) int {
	if m := payload.EpisodeVersion.FindStringIndex(token); m != nil {
		return len(token) - m[0]
	}
	return 0
}

// packSeason is the season a multi-episode pack's FULL file list names: its
// one REAL (non-zero) season, so a pack bundling S00 specials with an S01
// season labels S01, never the specials bucket its first file happens to sit
// in, and 0 for a pack whose files are all S00 (a specials pack). named is
// false when no media file carries an SxxExx token (an absolute-numbered
// pack); ok is false too when the files name several real seasons, since a
// multi-season pack has no token (renderToken).
func packSeason(files []seadex.File) (season int, ok, named bool) {
	return oneSeason(seasonCounts(files, payload.EpisodeKeyBase))
}

// ownedPackSeason is packSeason's one season over the tokens the files own
// (payload.OwnEpisodeKeys): a batch folder's token names no file's season.
func ownedPackSeason(files []seadex.File) (season int, ok bool) {
	season, ok, _ = oneSeason(seasonCounts(files, payload.OwnEpisodeKeys(payload.Census(files))))
	return season, ok
}

// oneSeason is the one real season a tally names (packSeason's rule).
func oneSeason(counts map[int]int) (season int, ok, named bool) {
	for s := range counts {
		named = true
		switch {
		case s == 0:
		case season != 0:
			return 0, false, true
		default:
			season = s
		}
	}
	return season, named, named
}

// seasonCounts tallies episode files per SxxExx season across the torrent's
// media files, keying each file on the LAST token of the key base key gives
// it (payload.EpisodeKeyBase: the file's own name when it carries an episode
// token, so a batch directory's SxxExx range never speaks for absolute-numbered
// files; scene naming puts the real marker after the title).
func seasonCounts(files []seadex.File, key func(name string) string) map[int]int {
	counts := make(map[int]int)
	// The census population, not the raw list: payload.Census is the one home
	// of that rule (the episode pool, then content media files only), so the
	// season tally and the pack verdict read the same file set by construction.
	files = payload.Census(files)
	for i := range files {
		name := key(files[i].Name)
		l := payload.LastSubmatchIndex(payload.EpisodeToken, name)
		if l == nil {
			continue
		}
		s, err := strconv.Atoi(name[l[4]+1 : l[5]])
		if err != nil {
			continue
		}
		counts[s]++
	}
	return counts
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
	stripped := payload.AbsoluteEpisode.ReplaceAllString(payload.EpisodeToken.ReplaceAllString(s, " "), " ")
	for _, r := range stripped {
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			return true
		}
	}
	return false
}

// packEvidence is the three-valued statement a torrent's FILE LIST makes about
// how many episodes it contains. It exists because a zero episode count is NOT
// proof of a single episode: it equally covers an absent file list and file
// naming outside the two recognized token forms. Any policy that acts on "the
// files say this is not a pack" must be able to tell positive single-episode
// evidence from no evidence at all, which a bool cannot express.
type packEvidence int

const (
	// packEvidenceUnknown is zero recognized episode tokens: absent files, or
	// naming outside the recognized forms. It proves NOTHING. It is the zero
	// value, so an absent census reads as no evidence rather than as a verdict.
	packEvidenceUnknown packEvidence = iota
	// packEvidenceSingle is EXACTLY one distinct recognized token over a
	// non-empty content population - positive proof of one episode.
	packEvidenceSingle
	// packEvidencePack is more than one distinct recognized episode token.
	packEvidencePack
)

// packEvidenceOf grades what a torrent's file list proves about its episode
// count. The distinct-token count is read from payload.Census, the SAME
// population coveredEpisodes counts, so one recognized token implies a
// non-empty population.
func packEvidenceOf(t *seadex.Torrent) packEvidence {
	switch n := payload.DistinctEpisodes(payload.Census(t.Files)); {
	case n > 1:
		return packEvidencePack
	case n == 1:
		return packEvidenceSingle
	default:
		return packEvidenceUnknown
	}
}

// ownedPack reports whether t's files own tokens for two or more episodes
// (payload.OwnedEpisodes): only then may a pack's label or a run of episodes
// rest on its files, where isPack, which counts files under a batch folder's
// token too, only refuses.
func ownedPack(t *seadex.Torrent) bool { return payload.OwnedEpisodes(payload.Census(t.Files)) > 1 }

// isPack reports whether a torrent bundles more than one episode (a real season
// pack) rather than a single episode. SeaDex stores a complete season that was
// never packed as one torrent per episode - each a single-file release - so the
// file count is what separates a pack from a lone episode. The file list ships
// in the SeaDex record, so this needs no torrent fetch.
func isPack(t *seadex.Torrent) bool {
	return packEvidenceOf(t) == packEvidencePack
}

// episodeSpan is the episode span the representative file's own token states
// (payload.OwnEpisodeKeys, payload.Span): a series title's placement and a
// single-episode census's episode.
func episodeSpan(files []seadex.File) (payload.EpisodeSpan, bool) {
	return payload.Span(payload.OwnEpisodeKeys(payload.Census(files))(representativeFile(files)))
}

// representativeFile picks the file name a title is derived from: the first file
// carrying a season+episode token (so extras like NCED/NCOP/creditless files,
// which lack one, are skipped in favour of a real episode), or the first file
// when none match (a movie/single release).
func representativeFile(files []seadex.File) string {
	// Derive the title from the episode population, so a first-listed sample or
	// featurette can never headline the synthesized title while a legitimately
	// shorter first episode still can (a marked sample is dropped by name in
	// payload's type gate, an unmarked bonus video by the census floor).
	own := payload.OwnEpisodeKeys(payload.Census(files))
	files = payload.Population(files)
	if len(files) == 0 {
		return ""
	}
	// Prefer a real episode file (skipping creditless extras/sidecars): first an SxxExx
	// token, then an absolute-numbered episode, each a token the file owns
	// (payload.OwnEpisodeKeys), so a batch directory's token never speaks for a file.
	if name := firstEpisodeFile(files, func(n string) bool {
		return payload.EpisodeToken.MatchString(own(n))
	}); name != "" {
		return name
	}
	if name := firstEpisodeFile(files, func(n string) bool {
		return payload.AbsoluteEpisode.MatchString(own(n))
	}); name != "" {
		return name
	}
	// No episode-marked media file: fall back to the first media file (a movie/
	// single release), then to the first file at all (a sidecar-only list).
	for i := range files {
		if isContentMediaFile(files[i].Name) {
			return files[i].Name
		}
	}
	return files[0].Name
}

// firstEpisodeFile returns the name of the first real media file (not a creditless
// extra or sidecar) whose name satisfies match, or "" when none match.
func firstEpisodeFile(files []seadex.File, match func(string) bool) string {
	for i := range files {
		if !isContentMediaFile(files[i].Name) {
			continue
		}
		if match(files[i].Name) {
			return files[i].Name
		}
	}
	return ""
}

// isContentMediaFile reports whether name is eligible to identify the release
// content, delegating to the shared type predicate in payload (one home for
// "what counts as a content file").
func isContentMediaFile(name string) bool {
	return payload.ContentMediaFile(name)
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
