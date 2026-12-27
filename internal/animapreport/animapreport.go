// Package animapreport builds the links that open animap's prefilled issue
// form for one copy. A link carries only fixed parts, integers, fixed codes,
// the animap release tag checked against animap's tag form and the build
// version, so no upstream text reaches it. The server never fetches a link:
// the person's browser opens it, under the person's own GitHub account.
package animapreport

import (
	"math"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/cplieger/seadex-scout/internal/mapping"
	"github.com/cplieger/seadex-scout/internal/wire"
)

// kinds are the report kinds, in the order a menu lists them when no kind
// is suggested.
var kinds = []wire.ReportKind{
	wire.ReportWrongTVDBPlacement, wire.ReportWrongTMDBMovie, wire.ReportMissingTVDB,
	wire.ReportMissingTMDB, wire.ReportNotPlaced, wire.ReportWrongParts,
}

var labels = map[wire.ReportKind]string{
	wire.ReportWrongTVDBPlacement: "wrong TVDB placement",
	wire.ReportWrongTMDBMovie:     "wrong TMDB movie",
	wire.ReportMissingTVDB:        "missing TVDB link",
	wire.ReportMissingTMDB:        "missing TMDB movie",
	wire.ReportNotPlaced:          "not placed on episodes",
	wire.ReportWrongParts:         "wrong parts",
}

// Kinds returns the six kinds in menu order.
func Kinds() []wire.ReportKind { return slices.Clone(kinds) }

// Label is k's words, as the issue title names it.
func Label(k wire.ReportKind) string { return labels[k] }

// The form's field ids. Placeholder until animap's issue form publishes its
// field ids; adopting them is an edit to this block alone.
const (
	formBase = "https://github.com/cplieger/animap/issues/new"
	template = "report.yml"

	fieldKind       = "kind"
	fieldAniList    = "anilist_id"
	fieldAniDB      = "anidb_id"
	fieldArr        = "arr"
	fieldTVDB       = "tvdb_id"
	fieldSeason     = "tvdb_season"
	fieldFirst      = "episode_first"
	fieldLast       = "episode_last"
	fieldTMDB       = "tmdb_id"
	fieldScoutState = "scout_state"
	fieldRelease    = "animap_release"
	fieldSource     = "source"
)

// releaseTag is the form of animap's release tags (v2026.11.02).
var releaseTag = regexp.MustCompile(`^v\d{4}\.\d{2}\.\d{2}(\.\d{4})?$`)

// buildVersion admits a Go module version or "(devel)".
var buildVersion = regexp.MustCompile(`^(v\d+\.\d+\.\d+([-+][0-9A-Za-z.+-]{1,40})?|\(devel\))$`)

// Copy is what a report says about one copy. Record is the animap record that
// routed the entry, nil when the entry has none, and Facts is
// mapping.Index.MappingFor's answer for it.
type Copy struct {
	Record     *mapping.Record
	Release    string
	Arr        wire.Arr
	Verdict    wire.Verdict
	PlaceCause wire.PlaceCause
	MatchedBy  wire.MatchedBy
	Withheld   wire.FeedWithheld
	Facts      mapping.Mapping
	AniListID  int
}

// Link is one kind's prefilled form URL.
type Link struct {
	Kind wire.ReportKind
	URL  string
}

// Report is a copy's six links, the suggested kind's first, and that kind,
// empty when the copy's state is no gap in animap's mapping.
type Report struct {
	Suggested wire.ReportKind
	Links     []Link
}

// Builder builds reports for one build of the app.
type Builder struct {
	source string
}

// New returns a Builder whose reports name the app at version; a version
// that is not a module version reads "unknown".
func New(version string) Builder {
	if !buildVersion.MatchString(version) {
		version = "unknown"
	}
	return Builder{source: "seadex-scout/" + version}
}

// For returns c's report, and a zero Report when c's AniList id is out of range.
func (b Builder) For(c *Copy) Report {
	if c.AniListID < 1 || c.AniListID > math.MaxInt32 {
		return Report{}
	}
	s := Suggest(c)
	order := kinds
	if s != "" {
		order = append([]wire.ReportKind{s}, slices.DeleteFunc(slices.Clone(kinds), func(k wire.ReportKind) bool { return k == s })...)
	}
	base := b.fields(c)
	out := Report{Suggested: s, Links: make([]Link, len(order))}
	for i, k := range order {
		q := cloneValues(base)
		q.Set(fieldKind, string(k))
		q.Set("template", template)
		q.Set("title", "Report: "+Label(k)+" · AniList "+strconv.Itoa(c.AniListID))
		out.Links[i] = Link{Kind: k, URL: formBase + "?" + q.Encode()}
	}
	return out
}

// Suggest is the kind c's state preselects, and "" when the state is no gap
// in animap's mapping. A verdict decides first, then how the copy was
// matched, then the feed's withheld code.
func Suggest(c *Copy) wire.ReportKind {
	if c.Verdict == wire.VerdictUnattributed &&
		(c.PlaceCause == wire.PlaceNotPlaced || c.PlaceCause == wire.PlaceOrderNoMappingID) {
		return wire.ReportNotPlaced
	}
	if c.MatchedBy == wire.MatchedByTitle {
		switch c.Arr {
		case wire.ArrSonarr:
			return wire.ReportMissingTVDB
		case wire.ArrRadarr:
			return wire.ReportMissingTMDB
		}
	}
	if c.Arr == wire.ArrSonarr && (c.Withheld == wire.WithheldNoStatedRun || c.Withheld == wire.WithheldNoMapping) {
		return wire.ReportNotPlaced
	}
	return ""
}

// FeedWithheld is the code the feed withholds a whole copy for, from the
// releases it renders for the copy's arr: "" when it offers any of them or
// renders none, else their one shared code. Releases withheld for different
// gates answer no_mapping, then no_stated_run, since either one is the copy's
// own mapping gap; any other mix answers "", as no one code describes it.
func FeedWithheld(releases []wire.CopyRelease) wire.FeedWithheld {
	var codes []wire.FeedWithheld
	for _, r := range releases {
		if r.Withheld == "" {
			return ""
		}
		if c := wire.FeedWithheld(r.Withheld); !slices.Contains(codes, c) {
			codes = append(codes, c)
		}
	}
	switch {
	case len(codes) == 1:
		return codes[0]
	case slices.Contains(codes, wire.WithheldNoMapping):
		return wire.WithheldNoMapping
	case slices.Contains(codes, wire.WithheldNoStatedRun):
		return wire.WithheldNoStatedRun
	}
	return ""
}

// fields are the values every kind's link shares.
func (b Builder) fields(c *Copy) url.Values {
	q := url.Values{}
	q.Set(fieldAniList, strconv.Itoa(c.AniListID))
	if slices.Contains(arrs, c.Arr) {
		q.Set(fieldArr, string(c.Arr))
	}
	if r := c.Record; r != nil {
		setPositive(q, fieldAniDB, r.AniDBID)
		if r.SonarrRoute() {
			setPositive(q, fieldTVDB, r.TvdbID)
			if season, first, last, ok := statedRun(r, &c.Facts); ok {
				q.Set(fieldSeason, strconv.Itoa(season))
				q.Set(fieldFirst, strconv.Itoa(first))
				q.Set(fieldLast, strconv.Itoa(last))
			}
		}
		if len(r.TmdbMovies) == 1 {
			setPositive(q, fieldTMDB, r.TmdbMovies[0])
		}
	}
	if state := scoutState(c); state != "" {
		q.Set(fieldScoutState, state)
	}
	if releaseTag.MatchString(c.Release) {
		q.Set(fieldRelease, c.Release)
	}
	q.Set(fieldSource, b.source)
	return q
}

// statedRun is the one TVDB season r names and the run the map states in that
// season's own numbering, special numbers on season 0. ok is false when r names
// no single season or the map states no single consecutive run there, so a
// report never carries a run it would have to invent.
func statedRun(r *mapping.Record, m *mapping.Mapping) (season, first, last int, ok bool) {
	if r.SeasonPresence() != mapping.SeasonPresent {
		return 0, 0, 0, false
	}
	season = r.SeasonTvdb
	switch {
	case season == 0:
		run, _ := m.SpecialRun()
		if len(run) == 0 || run[0] < 1 || !consecutive(run) {
			return 0, 0, 0, false
		}
		return 0, run[0], run[len(run)-1], true
	case len(m.Seasons) == 1 && m.Seasons[0].Season == season:
		s := m.Seasons[0]
		if s.First < 1 || s.Last < s.First {
			return 0, 0, 0, false
		}
		return season, s.First, s.Last, true
	}
	return 0, 0, 0, false
}

func consecutive(run []int) bool {
	for i := 1; i < len(run); i++ {
		if run[i] != run[i-1]+1 {
			return false
		}
	}
	return true
}

// scoutState is the copy's verdict code, then its feed withheld code, each
// sent only when it is one of the wire's codes.
func scoutState(c *Copy) string {
	var parts []string
	if slices.Contains(verdicts, c.Verdict) {
		parts = append(parts, string(c.Verdict))
	}
	if slices.Contains(withheld, c.Withheld) {
		parts = append(parts, string(c.Withheld))
	}
	return strings.Join(parts, ",")
}

func setPositive(q url.Values, key string, v int) {
	if v > 0 {
		q.Set(key, strconv.Itoa(v))
	}
}

func cloneValues(v url.Values) url.Values {
	out := make(url.Values, len(v)+3)
	for k, vs := range v {
		out[k] = slices.Clone(vs)
	}
	return out
}

// The wire codes a link may carry. Invariant: each list holds every constant
// of its wire type (TestCodesMatchTheWire), so a new code is sent once added.
var (
	arrs     = []wire.Arr{wire.ArrSonarr, wire.ArrRadarr}
	verdicts = []wire.Verdict{
		wire.VerdictHaveBest, wire.VerdictHaveAlt, wire.VerdictHaveOlderRevision, wire.VerdictHaveUnlisted,
		wire.VerdictUnverified, wire.VerdictUnattributed, wire.VerdictWithheld, wire.VerdictNoFile,
		wire.VerdictNotOnSeaDex,
	}
	withheld = []wire.FeedWithheld{
		wire.WithheldNoStatedRun, wire.WithheldRunNotConsecutive, wire.WithheldRunOutOfRange,
		wire.WithheldTorrentNotEntryAlone, wire.WithheldContestedTitle, wire.WithheldSeriesNotInSonarr,
		wire.WithheldNoMapping, wire.WithheldFiltered, wire.WithheldUnobtainable,
	}
)
