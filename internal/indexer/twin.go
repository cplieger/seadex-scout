package indexer

import (
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/cplieger/seadex-scout/internal/payload"
	"github.com/cplieger/seadex-scout/internal/seadex"
	"golang.org/x/text/unicode/norm"
)

// twinFragment is the fragment the Sonarr item's GUID carries beside the original
// release's GUID. A fragment is invisible to trackerKeyFromURL and both tracker
// id extractors (they read the path and the torrentid query only), so the twin
// keys to the SAME tracker identity while Prowlarr, which dedupes on the GUID
// string, and Sonarr, which groups by GUID, keep the two items apart.
const twinFragment = "sonarr"

// twinGUID is the Sonarr item's GUID: the original's GUID, "#" and
// twinFragment; empty for an empty GUID. It is the one home of that rule.
func twinGUID(guid string) string {
	if guid == "" {
		return ""
	}
	return guid + "#" + twinFragment
}

// setTwin gives it the twin titled name, none for "", with the twin's GUID
// derived from its own: the one writer of the pair, so the stored twin GUID
// is never a fact of its own.
func (it *item) setTwin(name string) {
	it.SonarrTitle, it.SonarrGUID = name, ""
	if name != "" {
		it.SonarrGUID = twinGUID(it.GUID)
	}
}

// twinDerived reports whether its twin pair is linked as setTwin links it:
// none, or a title with the GUID derived from the item's own. It checks the
// link only, not the title; decode drops a twin whose pair is not linked.
func (it *item) twinDerived() bool {
	if it.SonarrTitle == "" {
		return it.SonarrGUID == ""
	}
	return it.GUID != "" && it.SonarrGUID == twinGUID(it.GUID)
}

// maxTwinEpisode is the highest episode a twin token may name: Sonarr's
// episode capture is \d{2,3}
// (https://github.com/Sonarr/Sonarr/blob/cab419ade8ac7fcab5bf80394ee492abd35d5f5a/src/NzbDrone.Core/Parser/Parser.cs#L175).
const maxTwinEpisode = 999

// twinCandidate is the release's Sonarr item title, SeriesTitle with its
// run's SxxEaa or SxxEaa-Ebb token (Sonarr reads first..last:
// https://github.com/Sonarr/Sonarr/blob/cab419ade8ac7fcab5bf80394ee492abd35d5f5a/src/NzbDrone.Core/Parser/Parser.cs#L1048-L1057),
// built with no read, with its run; ok is false, with no candidate, when the
// mapping states no run t can carry or no series to head it, and when Sonarr
// numbers the series in a non-aired order (no twin is written then).
func twinCandidate(t *seadex.Torrent, info *EntryInfo) (cand candidate, first, last int, ok bool) {
	series := strings.TrimSpace(info.SeriesTitle)
	first, last, ok = twinRun(t, info)
	if !ok || series == "" || info.NonAiredOrder {
		return candidate{}, 0, 0, false
	}
	return headedCandidate(series, wanted{kind: wantEpisodes, season: info.TwinSeason, first: first, last: last}, t), first, last, true
}

// twinRun is the run of TwinSeason episodes torrent t may be labeled as, ok false
// when the entry's episodes are not one consecutive run Sonarr can parse or t
// does not hold exactly that entry: a token claims the whole torrent is those
// episodes, so a season pack carrying the special, one file of a
// multi-episode special, or files naming two real seasons (packSeason) must
// not get it.
func twinRun(t *seadex.Torrent, info *EntryInfo) (first, last int, ok bool) {
	run := info.TwinEpisodes
	if len(run) == 0 || run[0] < 1 || run[len(run)-1] > maxTwinEpisode {
		return 0, 0, false
	}
	if _, oneSeason, named := packSeason(t.Files); named && !oneSeason {
		return 0, 0, false
	}
	for i := 1; i < len(run); i++ {
		if run[i] != run[i-1]+1 {
			return 0, 0, false
		}
	}
	if !holdsOnlyTheEntry(t, info, len(run)) {
		return 0, 0, false
	}
	return run[0], run[len(run)-1], true
}

// holdsOnlyTheEntry reports whether t's files are the entry's whole content and
// nothing else, for a run of runLen TVDB episodes answering entry episodes (0
// when unknown). The census refuses by every file it counts; past a run of one
// it admits only when its files own a token for every episode it counts
// (payload.OwnedEpisodes), and those number entry or runLen. A census that
// recognised none falls back to the payload count, as unrecognised files must
// not pad a partial run. With the count unknown only a film can prove one file
// is the whole entry: a row may name one episode of a several-episode OVA.
func holdsOnlyTheEntry(t *seadex.Torrent, info *EntryInfo, runLen int) bool {
	entry := info.TwinEntryEpisodes
	files := len(payload.Names(t.Files))
	census := payload.Census(t.Files)
	episodes := payload.DistinctEpisodes(census)
	switch {
	case files < 1 || files > max(entry, runLen, 1) || episodes > max(entry, runLen):
		return false
	case entry == 0 && info.Kind != KindMovie:
		return false
	case runLen == 1:
		return true
	case episodes > 0:
		owned := payload.OwnedEpisodes(census)
		return owned == episodes && (owned == entry || owned == runLen)
	}
	return files == entry || files == runLen
}

// twinItem is orig's Sonarr item, titled title, for the RSS feed and a
// proxied search result: a copy with the GUID derived from orig's at render
// time, Anime only (the category the series' Sonarr subscribes to), and its
// twin fields blank so it is not expandable; every other field is orig's.
// twinsFor decides which requester gets it.
func twinItem(orig *item, title string) item {
	twin := *orig
	twin.Title = title
	twin.GUID = twinGUID(orig.guid())
	twin.Categories = []int{catAnime}
	twin.SonarrTitle, twin.SonarrGUID = "", ""
	return twin
}

// titleVote is the unanimous fold over one title of an identity, the twin's or
// the search title: every holder must name the same title. A holder with no
// title on this torrent (abstained) vetoes, because another entry listing the
// torrent means it holds that entry's content too; two different titles veto.
// A twin vote can also be unresolved: a holder's twin is undecided (addUndecided),
// so the vote cannot be unanimous this pass, though a veto still settles it.
// The fold is in memory at every site, so a contested title can never read as
// agreement.
type titleVote struct {
	title      string
	conflict   bool
	abstained  bool
	unresolved bool
}

// vetoed reports whether a holder already vetoed the vote, so no other
// holder's title can change its result.
func (v *titleVote) vetoed() bool { return v.conflict || v.abstained }

func (v *titleVote) add(title string) {
	switch {
	case title == "":
		v.abstained = true
	case v.title == "":
		v.title = title
	case v.title != title:
		v.conflict = true
	}
}

// addUndecided is a holder whose twin is undecided: its check did not
// finish, or no check of this build decided it (ownedRelease.TwinUndecided).
// Its candidate, when known, still vetoes a different one.
func (v *titleVote) addUndecided(candidate string) {
	if candidate != "" {
		v.add(candidate)
	}
	v.unresolved = true
}

// addCandidate is a holder whose candidate no check has decided yet, voted
// as if approved: its title, and a veto when it is not ready (verdict refuses
// it with no read). A check keeps the title, refuses it or leaves it
// undecided, and none of these lifts a veto, so a vote this leaves vetoed
// stays vetoed whatever the checks give.
func (v *titleVote) addCandidate(cand *candidate) {
	v.add(cand.title)
	if !cand.ready {
		v.add("")
	}
}

func (v *titleVote) merge(other titleVote) {
	v.abstained = v.abstained || other.abstained
	v.conflict = v.conflict || other.conflict
	v.unresolved = v.unresolved || other.unresolved
	if other.title == "" {
		return
	}
	switch {
	case v.title == "":
		v.title = other.title
	case v.title != other.title:
		v.conflict = true
	}
}

// resolve is the agreed title, "" unless every holder named it.
func (v titleVote) resolve() string {
	title, _ := v.settle()
	return title
}

// settle is the vote's title and outcome: titleRefused once a holder vetoed,
// titleDeferred while a holder is unresolved, else titleOK with the agreed
// title ("" when no holder voted).
func (v titleVote) settle() (string, titleOutcome) {
	switch {
	case v.vetoed():
		return "", titleRefused
	case v.unresolved:
		return "", titleDeferred
	}
	return v.title, titleOK
}

type catalogueTwin struct {
	key, hash, url string
	size           int64
	alID           int
	split          bool
}

// specialRun is the special a twin answers: its series' query key
// (seriesQueryKey) and its season-0 run. The zero value answers nothing.
type specialRun struct {
	series      string
	first, last int
}

// answers reports whether the twin answers a special search for series's
// episode ep, 0 asking for every special (specialsRequest).
func (s specialRun) answers(series string, ep int) bool {
	return s.series != "" && s.series == series && (ep == 0 || s.first <= ep && ep <= s.last)
}

// specialVote is the unanimous fold of one identity's holders' specials, as
// titleVote folds their twin titles: a holder naming another special, or
// none, leaves the vote none.
type specialVote struct {
	run          specialRun
	voted, split bool
}

func (v *specialVote) add(run specialRun) {
	switch {
	case !v.voted:
		v.run, v.voted = run, true
	case run != v.run:
		v.split = true
	}
}

func (v *specialVote) merge(other specialVote) {
	if other.voted {
		v.add(other.run)
	}
	v.split = v.split || other.split
}

func (v specialVote) resolve() specialRun {
	if v.split {
		return specialRun{}
	}
	return v.run
}

// seriesQueryKey is Sonarr's clean title, case-folded, of a series title or a
// search's q: a leading "the" dropped, "&" read as "and", apostrophes and dots
// removed, each other run of .NET non-word runes one "+" (so "K-On!" is not
// "Kon"), accents folded, edge separators trimmed
// (https://github.com/Sonarr/Sonarr/blob/cab419ade8ac7fcab5bf80394ee492abd35d5f5a/src/NzbDrone.Core/IndexerSearch/Definitions/SearchCriteriaBase.cs#L28-L42).
func seriesQueryKey(title string) string {
	if rest, ok := cutLeadingThe(title); ok {
		title = rest
	}
	title = strings.ReplaceAll(title, "&", "and")
	var b strings.Builder
	for _, r := range title {
		switch {
		case strings.ContainsRune("'.\u0060\u00B4\u2018\u2019", r):
		case isDotNetWordRune(r):
			b.WriteRune(r)
		case !strings.HasSuffix(b.String(), "+"):
			b.WriteByte('+')
		}
	}
	return strings.ToLower(strings.Trim(removeAccents(b.String()), "+ "))
}

// cutLeadingThe is .NET's ^the\s under IgnoreCase, \s being any Unicode space.
func cutLeadingThe(title string) (string, bool) {
	if len(title) < 4 || !strings.EqualFold(title[:3], "the") {
		return title, false
	}
	r, size := utf8.DecodeRuneInString(title[3:])
	if !unicode.IsSpace(r) {
		return title, false
	}
	return title[3+size:], true
}

// isDotNetWordRune is .NET's \w, [\p{L}\p{Mn}\p{Nd}\p{Pc}], over UTF-16: a rune
// past the BMP is two surrogates to .NET, neither a word character
// (https://learn.microsoft.com/en-us/dotnet/standard/base-types/character-classes-in-regular-expressions#word-character-w).
func isDotNetWordRune(r rune) bool {
	return r < 0x10000 && (unicode.IsLetter(r) || unicode.Is(unicode.Mn, r) || unicode.Is(unicode.Nd, r) || unicode.Is(unicode.Pc, r))
}

// removeAccents is Sonarr's RemoveAccent: decompose, drop every non-spacing
// mark .NET sees in UTF-16 (none past the BMP), recompose
// (https://github.com/Sonarr/Sonarr/blob/cab419ade8ac7fcab5bf80394ee492abd35d5f5a/src/NzbDrone.Common/Extensions/StringExtensions.cs).
func removeAccents(s string) string {
	return norm.NFC.String(strings.Map(func(r rune) rune {
		if r < 0x10000 && unicode.Is(unicode.Mn, r) {
			return -1
		}
		return r
	}, norm.NFD.String(s)))
}

// animeSpecialsQuery matches the q Sonarr sends an Anime-type series for a
// special with no absolute number: the series, then 00. A specials-season or
// several-specials search sends only that, with no season or ep
// (https://github.com/Sonarr/Sonarr/blob/cab419ade8ac7fcab5bf80394ee492abd35d5f5a/src/NzbDrone.Core/Indexers/Newznab/NewznabRequestGenerator.cs#L401-L468).
var animeSpecialsQuery = regexp.MustCompile(`^(.*\S)\s+00$`)

// specialsRequest reads a Sonarr special search: the series it names and the
// episode it asks for, 0 for every special (the anime "<series> 00" query).
func specialsRequest(q url.Values) (series string, ep int, ok bool) {
	season, episode := strings.TrimSpace(q.Get("season")), strings.TrimSpace(q.Get("ep"))
	if isSpecialsSeason(season) {
		ep, err := strconv.Atoi(episode)
		return q.Get("q"), ep, err == nil && ep >= 1
	}
	m := animeSpecialsQuery.FindStringSubmatch(strings.TrimSpace(q.Get("q")))
	if season != "" || episode != "" || m == nil {
		return "", 0, false
	}
	return m[1], 0, true
}

// answerSpecial answers a Sonarr special search ahead of proxied, so the item
// cap cannot crowd it out: first the proxied twins whose special answers it
// (searchResult.special), which carry live peers, then the twins only the
// curation holds (catalogueAnswer), since a tracker query for
// "<Series> S00Exx" cannot find a release named after its film. added counts
// those.
func (c *curation) answerSpecial(q url.Values, scope, abPasskey string, proxied []searchResult) (out []searchResult, added int) {
	series, ep, ok := specialsRequest(q)
	if !ok {
		return proxied, 0
	}
	key := seriesQueryKey(series)
	rendered := c.catalogueAnswer(key, ep, scope, abPasskey, proxied)
	out = make([]searchResult, 0, len(proxied)+len(rendered))
	for j := range proxied {
		if proxied[j].special.answers(key, ep) {
			out = append(out, proxied[j])
		}
	}
	for j := range rendered {
		out = append(out, searchResult{item: rendered[j]})
	}
	for j := range proxied {
		if !proxied[j].special.answers(key, ep) {
			out = append(out, proxied[j])
		}
	}
	return out, len(rendered)
}

// catalogueAnswer is the catalogue twins of series that answer its episode
// ep: each row of this scope a lookup folds like a proxied result into a twin
// that answers it (renderCatalogueTwin), unless a proxied result holds the
// row's release.
func (c *curation) catalogueAnswer(series string, ep int, scope, abPasskey string, proxied []searchResult) []item {
	held := proxiedIdentities(proxied)
	var out []item
	for i := range c.twins[series] {
		ct := &c.twins[series][i]
		if scopeOfKey(ct.key) != scope || held[ct.key] || held[ct.hash] {
			continue
		}
		if it, ok := c.renderCatalogueTwin(ct, series, ep, scope, abPasskey); ok {
			out = append(out, it)
		}
	}
	return out
}

func (c *curation) renderCatalogueTwin(ct *catalogueTwin, series string, ep int, scope, abPasskey string) (item, bool) {
	if ct.split {
		return item{}, false
	}
	verdict := c.lookup(scope, ct.hash, ct.url, ct.url)
	dl, resolved := downloadURLForScope(scope, ct.url, abPasskey)
	if !verdict.special.answers(series, ep) || !resolved {
		return item{}, false
	}
	// No PubDate: the curation holds no torrent date, and the zero date renders
	// as the epoch, which neither moves between snapshots nor holds a delay profile.
	it := item{
		Title: verdict.sonarrTitle, GUID: twinGUID(ct.url), DownloadURL: dl, InfoHash: ct.hash,
		Size: ct.size, TvdbID: verdict.tvdbID, Categories: []int{catAnime},
		DownloadVolumeFactor: dvfAlt,
	}
	if verdict.isBest {
		it.DownloadVolumeFactor = dvfBest
	}
	if ct.alID > 0 {
		it.InfoURL = entryURL(ct.alID)
	}
	return it, true
}

// proxiedIdentities is the tracker keys and info hashes items carry; a twin
// keys to its original's identity (twinFragment).
func proxiedIdentities(items []searchResult) map[string]bool {
	ids := make(map[string]bool, 2*len(items))
	for i := range items {
		it := &items[i]
		for _, id := range []string{trackerKeyFromURL(it.InfoURL), trackerKeyFromURL(it.GUID), validInfoHash(it.InfoHash)} {
			ids[id] = true
		}
	}
	delete(ids, "")
	return ids
}
