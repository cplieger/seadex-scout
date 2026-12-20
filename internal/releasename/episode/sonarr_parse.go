// SPDX-License-Identifier: GPL-3.0-or-later AND GPL-3.0-only
// SPDX-FileCopyrightText: 2026 cplieger
// SPDX-FileCopyrightText: Sonarr contributors
//
// Modified by cplieger on 17 and 18 Dec 2026: ported to Go from Sonarr
// v4.0.20.3014 (commit cab419ad) and 5.0.0.3119 (commit 5c6c271f): Parser.cs
// and helpers, listed in THIRD_PARTY_NOTICES.md.

package episode

import (
	"errors"
	"maps"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode"

	"github.com/dlclark/regexp2/v2"
	"golang.org/x/text/unicode/norm"
)

type sonarr struct {
	tbl      *table
	compiled func() *rules
}

// newSonarr is the port of t's line: its commit and the rules compiled from
// t on first use, so the two never come from different tables.
func newSonarr(t *table, timeout time.Duration) sonarr {
	return sonarr{tbl: t, compiled: sync.OnceValue(func() *rules { return newRules(t, timeout) })}
}

func (p sonarr) commit() string { return p.tbl.commit }

func (p sonarr) ready() { p.compiled() }

func (p sonarr) titleKey(c *clock, title string) (string, error) {
	return p.compiled().cleanSeriesTitle(c, title)
}

// now is DateTime.Now, Sonarr's clock for the daily cutoff.
var now = time.Now

type rules struct {
	extensions  map[string]bool
	shortMonths map[string]int
	diacritics  map[rune]string // v5: RemoveDiacritics' effective map

	preSubstitution, reportTitle, rejectHashed, seasonFolder []*regex

	reversedTitle, normalize, percent, fileExtension, simpleTitle      *regex
	websitePrefix, websitePostfix, sixDigitAirDate, cleanTorrentSuffix *regex
	cleanQualityBrackets, yearInTitle, requestInfo                     *regex

	seasonTitle seasonTitleRules
	quality     qualityRules
	numbers     []string
	set         Set
}

func newRules(t *table, timeout time.Duration) *rules {
	r := &rules{
		preSubstitution:      mustCompileAll(t.preSubstitution, timeout),
		reportTitle:          mustCompileAll(t.reportTitle, timeout),
		rejectHashed:         mustCompileAll(t.rejectHashed, timeout),
		seasonFolder:         mustCompileAll(t.seasonFolder, timeout),
		reversedTitle:        mustCompile(&t.reversedTitle, timeout),
		normalize:            mustCompile(&t.normalize, timeout),
		percent:              mustCompile(&t.percent, timeout),
		fileExtension:        mustCompile(&t.fileExtension, timeout),
		simpleTitle:          mustCompile(&t.simpleTitle, timeout),
		websitePrefix:        mustCompile(&t.websitePrefix, timeout),
		websitePostfix:       mustCompile(&t.websitePostfix, timeout),
		sixDigitAirDate:      mustCompile(&t.sixDigitAirDate, timeout),
		cleanTorrentSuffix:   mustCompile(&t.cleanTorrentSuffix, timeout),
		cleanQualityBrackets: mustCompile(&t.cleanQualityBrackets, timeout),
		yearInTitle:          mustCompile(&t.yearInTitle, timeout),
		requestInfo:          mustCompile(&t.requestInfo, timeout),
		quality:              compileQuality(t, timeout),
		numbers:              t.numbers,
		extensions:           map[string]bool{".par2": true, ".nzb": true},
		shortMonths:          t.shortMonths,
		set:                  t.set,
	}
	if t.set == SetSonarrV5 {
		r.seasonTitle = compileSeasonTitle(t, timeout)
		// DiacriticMap.BuildIndex: providers in registration order, a later
		// entry winning; Sonarr registers its own after the package's default
		// (StringExtensions.cs:18-21).
		r.diacritics = maps.Clone(t.diacritics)
		maps.Copy(r.diacritics, t.additionalDiacritics)
	}
	for _, e := range t.mediaExtensions {
		r.extensions[strings.ToLower(e)] = true
	}
	return r
}

// read is the set's parse endpoint: ParseTitle (the rewrite steps, then every
// rule's decode), then on v5 ParseSeasonTitle when ParseTitle reads nothing.
func (p sonarr) read(c *clock, name string) (SetReading, error) {
	v := p.compiled()
	out := SetReading{Outcome: OutcomeNoReading}
	ts, ok, err := v.titles(c, name)
	if err == nil && ok {
		out, err = v.readRules(c, ts)
	}
	if err != nil || out.Outcome == OutcomeRead || v.set != SetSonarrV5 {
		return out, err
	}
	r, ok, err := v.parseSeasonTitle(c, name)
	if err != nil || !ok {
		return out, err
	}
	out.Readings = append(out.Readings, r)
	out.Outcome = OutcomeRead
	return out, nil
}

// titles runs ParseTitle's rewrite steps; ok false is Sonarr's null before
// any rule runs.
func (v *rules) titles(c *clock, name string) (ts *titles, ok bool, err error) {
	title := newText(name)
	if ok, err = v.validateBeforeParsing(c, title); err != nil || !ok {
		return nil, false, err
	}
	rev, err := c.isMatch(v.reversedTitle, title)
	if err != nil {
		return nil, false, err
	}
	if rev {
		if title, err = v.reverseTitle(c, title); err != nil {
			return nil, false, err
		}
	}
	releaseTitle, err := v.removeFileExtension(c, title)
	if err != nil {
		return nil, false, err
	}
	releaseTitle = replaceRunes(replaceRunes(releaseTitle, '【', '['), '】', ']')
	for _, re := range v.preSubstitution {
		if releaseTitle, _, err = c.replace(re, releaseTitle); err != nil {
			return nil, false, err
		}
	}
	simple, err := v.simplify(c, releaseTitle)
	if errors.Is(err, errThrow) {
		return nil, false, nil
	}
	if err != nil {
		return nil, false, err
	}
	return &titles{given: title, release: releaseTitle, simple: simple}, true, nil
}

// reverseTitle is ParseTitle's reversed-name step: the name without its
// extension reversed, then the original text from that length on.
func (v *rules) reverseTitle(c *clock, title text) (text, error) {
	wo, err := v.removeFileExtension(c, title)
	if err != nil {
		return text{}, err
	}
	var b builder
	b.copy(reverse(wo, wo.len()), 0, wo.len())
	b.copy(title, min(wo.len(), title.len()), title.len())
	return b.text()
}

func (v *rules) simplify(c *clock, releaseTitle text) (text, error) {
	simple, _, err := c.replace(v.simpleTitle, releaseTitle)
	for _, re := range []*regex{v.websitePrefix, v.websitePostfix, v.cleanTorrentSuffix} {
		if err != nil {
			return text{}, err
		}
		simple, _, err = c.replace(re, simple)
	}
	if err != nil {
		return text{}, err
	}
	var qerr error
	simple, _, err = c.replaceFunc(v.cleanQualityBrackets, simple, func(b *builder, m match) {
		known, kerr := v.quality.known(c, m.m.String())
		if kerr != nil {
			qerr = kerr
			return
		}
		if !known {
			keep(simple)(b, m)
		}
	})
	if qerr != nil {
		return text{}, qerr
	}
	if err != nil {
		return text{}, err
	}
	m, ok, err := c.first(v.sixDigitAirDate, simple)
	if err != nil || !ok {
		return simple, err
	}
	year, month := groupText(simple, m, "airyear").len(), groupText(simple, m, groupAirMonth).len()
	if groupString(m, groupAirMonth) == "00" && groupString(m, groupAirDay) == "00" {
		return simple, nil
	}
	airdate := groupText(simple, m, "airdate")
	return replaceAll(simple, airdate.runes, func(b *builder, occ text) {
		// Every occurrence equals the matched airdate, so fixedDate
		// "20{year}.{month}.{day}" copies this occurrence's own digits.
		b.insert([]rune("20"))
		b.copy(occ, 0, year)
		b.insert([]rune("."))
		b.copy(occ, year, year+month)
		b.insert([]rune("."))
		b.copy(occ, year+month, occ.len())
	})
}

func (v *rules) validateBeforeParsing(c *clock, title text) (bool, error) {
	lower := strings.ToLower(title.String())
	if strings.Contains(lower, "password") && strings.Contains(lower, "yenc") {
		return false, nil
	}
	if !slices.ContainsFunc(title.runes, func(r rune) bool { return unicode.IsLetter(r) || unicode.IsDigit(r) }) {
		return false, nil
	}
	wo, err := v.removeFileExtension(c, title)
	if err != nil {
		return false, err
	}
	for _, set := range [][]*regex{v.rejectHashed, v.seasonFolder} {
		for _, re := range set {
			if ok, err := c.isMatch(re, wo); err != nil || ok {
				return false, err
			}
		}
	}
	return true, nil
}

func (v *rules) removeFileExtension(c *clock, t text) (text, error) {
	out, _, err := c.replaceFunc(v.fileExtension, t, func(b *builder, m match) {
		if !v.extensions[strings.ToLower(m.m.String())] {
			keep(t)(b, m)
		}
	})
	return out, err
}

// titles are the texts ParseTitle reads: the name as given (reversed if it
// was), the release title after the extension and pre-substitutions, and
// the simple title the rules match.
type titles struct{ given, release, simple text }

// decoded is one rule's decode: ParseMatchCollection's result, or why none.
type decoded struct {
	err           error // errThrow or errInvalidDate: the decode threw
	releaseTokens text
	info          Info
	accepted      bool
}

func (v *rules) readRules(c *clock, ts *titles) (SetReading, error) {
	out := SetReading{Outcome: OutcomeNoReading}
	choosing := true
	for i, re := range v.reportTitle {
		r, d, ms, err := v.reading(c, i, re, ts)
		if err != nil {
			return SetReading{}, err
		}
		if len(ms) == 0 {
			continue
		}
		if len(out.Readings) == 0 {
			out.Subgroup = textOf(groupText(ts.simple, ms[0], "subgroup"))
			out.CRC = releaseHash(ts.simple, ms[0])
		}
		if choosing {
			if choosing, err = v.choose(c, &r, &d, ts, ms[0]); err != nil {
				return SetReading{}, err
			}
		}
		if r.Chosen {
			out.Outcome = OutcomeRead
		}
		out.Readings = append(out.Readings, r)
	}
	return out, nil
}

// choose takes rule r's decode into the choice and reports whether the
// choice is still open. Sonarr returns the first accepted decode, and any
// throw ends its parse, so either ends the choice; an accepted decode is
// chosen when its post-steps do not throw.
func (v *rules) choose(c *clock, r *Reading, d *decoded, ts *titles, m0 match) (bool, error) {
	switch {
	case d.err != nil:
		return false, nil
	case !d.accepted:
		return true, nil
	}
	chosen, err := v.postSteps(c, &r.Info, d.releaseTokens, ts, m0, r.Title.Value)
	r.Chosen = chosen
	return false, err
}

// reading runs rule i and decodes its matches into its Reading; no matches
// is no Reading.
func (v *rules) reading(c *clock, i int, re *regex, ts *titles) (Reading, decoded, []match, error) {
	ms, err := c.matches(re, ts.simple)
	if err != nil || len(ms) == 0 {
		return Reading{}, decoded{}, nil, err
	}
	seriesName, err := v.seriesName(c, ts.simple, ms[0])
	if err != nil {
		return Reading{}, decoded{}, nil, err
	}
	d, err := v.parseMatchCollection(c, ms, ts, seriesName)
	if err != nil {
		return Reading{}, decoded{}, nil, err
	}
	key, err := v.cleanSeriesTitle(c, seriesName.String())
	if err != nil {
		return Reading{}, decoded{}, nil, err
	}
	r := Reading{
		Rule: i, Line: re.line, Accepted: d.accepted, Captures: v.tokens(ts.simple, re, ms),
		Title: textOf(seriesName), TitleKey: key,
	}
	if d.accepted {
		r.Info = d.info
	}
	return r, d, ms, nil
}

// postSteps runs what ParseTitle does after an accepted decode: the Special
// override, ParseQuality's conversions, the subgroup and the hash. It reports
// false when a step throws, which ends Sonarr's parse with no result.
func (v *rules) postSteps(c *clock, info *Info, releaseTokens text, ts *titles, m0 match, seriesTitle string) (bool, error) {
	if info.FullSeason {
		special, err := containsIgnoreCase(releaseTokens, "special")
		if err != nil {
			return false, err
		}
		if special {
			info.FullSeason, info.Special = false, true
			info.PossibleSpecial = possibleSpecialFor(info, seriesTitle)
		}
	}
	if err := v.quality.parseQuality(c, ts.given.String()); err != nil {
		if errors.Is(err, errThrow) {
			return false, nil
		}
		return false, err
	}
	info.Subgroup = textOf(groupText(ts.simple, m0, "subgroup"))
	info.ReleaseHash = releaseHash(ts.simple, m0)
	return true, nil
}

// seriesName is ParseMatchCollection's first two lines.
func (v *rules) seriesName(c *clock, simple text, m0 match) (text, error) {
	name := replaceRunes(replaceRunes(groupText(simple, m0, "title"), '.', ' '), '_', ' ')
	name, _, err := c.replaceFunc(v.requestInfo, name, func(*builder, match) {})
	if err != nil {
		return text{}, err
	}
	return trimText(name, func(r rune) bool { return r == ' ' }), nil
}

// decode is ParseMatchCollection's state: the result being built and
// lastSeasonEpisodeStringIndex.
type decode struct {
	info               Info
	last               int
	episodes, absolute int // the lengths of EpisodeNumbers and AbsoluteEpisodeNumbers
}

// step is how a decode step ends.
type step uint8

const (
	stepOn   step = iota // carry on
	stepNull             // ParseMatchCollection returns null
)

func (v *rules) parseMatchCollection(c *clock, ms []match, ts *titles, seriesName text) (decoded, error) {
	m0 := ms[0]
	airYear, _ := tryParseInt32(groupString(m0, "airyear"))
	// Both branches start at season 0: v4's SeasonNumber default, v5's
	// SeasonNumbers = [0].
	d := decode{last: endIndex(m0, "title"), info: Info{Seasons: []Range{{OK: true}}}}
	var st step
	var err error
	if airYear < 1900 {
		st, err = v.decodeNumbers(&d, ms)
	} else {
		err = v.decodeDaily(&d, m0, airYear)
	}
	if out, done, ferr := ended(st, err); done {
		return out, ferr
	}
	tokens := ts.release
	if d.last < ts.release.len() {
		tokens = ts.release.slice(d.last, ts.release.len())
	}
	if out, done, ferr := ended(stepOn, v.seriesTitleInfo(c, seriesName)); done {
		return out, ferr
	}
	d.info.AbsoluteNumbers = d.info.Absolute.OK
	d.info.PossibleSpecial = possibleSpecialFor(&d.info, seriesName.String())
	return decoded{info: d.info, releaseTokens: tokens, accepted: true}, nil
}

// ended maps a step's outcome to the decode's result: a .NET throw is the
// decode's own outcome, any other error a refusal.
func ended(st step, err error) (decoded, bool, error) {
	switch {
	case errors.Is(err, errThrow), errors.Is(err, errInvalidDate):
		return decoded{err: err}, true, nil
	case err != nil:
		return decoded{}, true, err
	case st == stepNull:
		return decoded{}, true, nil
	}
	return decoded{}, false, nil
}

// decodeNumbers is the season and episode branch (airYear < 1900).
func (v *rules) decodeNumbers(d *decode, ms []match) (step, error) {
	m0 := ms[0]
	for _, m := range ms {
		if st, err := v.decodeMatch(d, m, m0); st != stepOn || err != nil {
			return st, err
		}
	}
	v.decodeSeasons(d, m0)
	return stepOn, nil
}

func (v *rules) decodeMatch(d *decode, m, m0 match) (step, error) {
	ep, abs := captures(m, groupEpisode), captures(m, groupAbsolute)
	if st, err := v.decodeEpisodes(d, m, ep); st != stepOn || err != nil {
		return st, err
	}
	if st, err := decodeAbsolute(d, m, abs); st != stepOn || err != nil {
		return st, err
	}
	if len(ep) == 0 && len(abs) == 0 {
		if err := v.decodeSeason(d, m0); err != nil {
			return stepOn, err
		}
	}
	if len(ep) == 2 && success(m0, groupEpisodeCount) && ep[1].String() == groupString(m0, groupEpisodeCount) {
		d.info.Episodes, d.episodes = Range{}, 0
		d.info.FullSeason = true
	}
	return stepOn, nil
}

// decodeSeasons reads the first match's seasons, or a mini-series' season 1.
// MultiSeason is v4's flag on more than one distinct season, and v5's
// SeasonNumbers.Count > 1, which is the same test.
func (v *rules) decodeSeasons(d *decode, m0 match) {
	var seasons []int
	for _, s := range captures(m0, groupSeason) {
		if n, ok := tryParseInt32(s.String()); ok {
			seasons = append(seasons, n)
			d.last = max(d.last, s.RuneIndex+s.RuneLength)
		}
	}
	sorted := slices.Compact(slices.Sorted(slices.Values(seasons)))
	d.info.MultiSeason = len(sorted) > 1
	switch {
	case len(seasons) == 0:
		if d.absolute == 0 && d.episodes > 0 {
			d.info.Seasons, d.info.MiniSeries = []Range{{First: 1, Last: 1, OK: true}}, true
		}
	case v.set == SetSonarrV4:
		// v4 (Parser.cs:1160) keeps the first season as written; v5
		// (Parser.cs:1154-1162) the distinct seasons sorted, a pair as every
		// season from the first to the last.
		d.info.Seasons = []Range{{First: seasons[0], Last: seasons[0], OK: true}}
	case len(sorted) == 2:
		d.info.Seasons = []Range{{First: sorted[0], Last: sorted[1], OK: true}}
	default:
		d.info.Seasons = seasonRanges(sorted)
	}
}

// seasonRanges coalesces sorted, distinct seasons into ranges.
func seasonRanges(sorted []int) []Range {
	var out []Range
	for _, n := range sorted {
		if k := len(out) - 1; k >= 0 && out[k].Last+1 == n {
			out[k].Last = n
			continue
		}
		out = append(out, Range{First: n, Last: n, OK: true})
	}
	return out
}

func (v *rules) decodeEpisodes(d *decode, m match, ep []regexp2.Capture) (step, error) {
	if len(ep) == 0 {
		return stepOn, nil
	}
	first, err := v.parseNumber(ep[0].String())
	if err != nil {
		return stepOn, err
	}
	last, err := v.parseNumber(ep[len(ep)-1].String())
	if err != nil {
		return stepOn, err
	}
	if first > last {
		return stepNull, nil
	}
	d.info.Episodes = Range{First: first, Last: last, OK: true}
	d.episodes = last - first + 1
	d.last = max(d.last, ep[len(ep)-1].RuneIndex+ep[len(ep)-1].RuneLength)
	if success(m, "special") {
		d.info.Special = true
	}
	if success(m, "splitepisode") {
		d.info.SplitEpisode = true
	}
	return stepOn, nil
}

func decodeAbsolute(d *decode, m match, abs []regexp2.Capture) (step, error) {
	if len(abs) == 0 {
		return stepOn, nil
	}
	first, err := parseDecimal(abs[0].String())
	if err != nil {
		return stepOn, err
	}
	last, err := parseDecimal(abs[len(abs)-1].String())
	if err != nil {
		return stepOn, err
	}
	if first.cmp(last) > 0 {
		return stepNull, nil
	}
	if !first.integral() || !last.integral() {
		if len(abs) != 1 {
			return stepNull, nil
		}
		d.info.SpecialAbsolute = []string{abs[0].String()}
		d.info.Special = true
		d.last = max(d.last, abs[0].RuneIndex+abs[0].RuneLength)
		return stepOn, nil
	}
	d.info.Absolute = Range{First: first.int(), Last: last.int(), OK: true}
	d.absolute = last.int() - first.int() + 1
	if success(m, "special") {
		d.info.Special = true
	}
	d.last = max(d.last, abs[len(abs)-1].RuneIndex+abs[len(abs)-1].RuneLength)
	return stepOn, nil
}

// decodeSeason reads a match with no episode: an extras pack, a partial
// season, a special (v5) or a full season.
func (v *rules) decodeSeason(d *decode, m0 match) error {
	if !isNullOrWhiteSpace(groupString(m0, "extras")) {
		d.info.SeasonExtra = true
	}
	part := groupString(m0, groupSeasonPart)
	switch {
	case !isNullOrWhiteSpace(part):
		n, err := convertToInt32(part)
		if err != nil {
			return err
		}
		d.info.SeasonPart, d.info.PartialSeason = n, true
	case v.set == SetSonarrV5 && success(m0, "special"):
		// v5 (Parser.cs:1125) reads a special capture here; v4
		// (Parser.cs:1119-1129) goes on to FullSeason.
		d.info.Special = true
	default:
		d.info.FullSeason = true
	}
	return nil
}

// decodeDaily is the daily branch (airYear >= 1900).
func (v *rules) decodeDaily(d *decode, m0 match, year int) error {
	date, err := v.airDate(m0, year)
	if err != nil {
		return err
	}
	for _, g := range []string{"airyear", groupAirMonth, groupAirDay} {
		d.last = max(d.last, endIndex(m0, g))
	}
	d.info.AirDate, d.info.Daily = date, true
	if !success(m0, groupPart) {
		return nil
	}
	d.info.DailyPart, err = convertToInt32(groupString(m0, groupPart))
	return err
}

// airDate is the daily branch's date up to the result. DateTime holds a
// calendar date with no zone, so dates are built and compared in UTC; only
// today's date comes from the local clock.
func (v *rules) airDate(m0 match, year int) (string, error) {
	month, day, err := v.monthDay(m0)
	if err != nil {
		return "", err
	}
	date := time.Date(year, time.Month(month), day, 0, 0, 0, 0, time.UTC)
	if year > 9999 || month < 1 || month > 12 || day < 1 || date.Day() != day || int(date.Month()) != month {
		return "", errInvalidDate
	}
	// The latest date read is today plus 1 day on v4 (Parser.cs:1216), plus
	// 14 on v5 (Parser.cs:1230).
	days := 1
	if v.set == SetSonarrV5 {
		days = 14
	}
	t := now()
	if date.After(time.Date(t.Year(), t.Month(), t.Day()+days, 0, 0, 0, 0, time.UTC)) {
		return "", errInvalidDate
	}
	if date.Before(time.Date(1970, 1, 1, 0, 0, 0, 0, time.UTC)) && isNullOrWhiteSpace(groupString(m0, "titleyear")) {
		return "", errInvalidDate
	}
	return date.Format(time.DateOnly), nil
}

// monthDay reads the month and day: an ambiguous pair both 12 or less
// throws; on v5 a month name outside ShortMonths throws; a month over 12
// swaps with the day, on v4 (Parser.cs:1195) only a numeric month, on v5
// (Parser.cs:1212) any.
func (v *rules) monthDay(m0 match) (month, day int, err error) {
	switch {
	case success(m0, "ambiguousairmonth") && success(m0, "ambiguousairday"):
		month, day, err = monthDayInts(m0, dateGroups{month: "ambiguousairmonth", day: "ambiguousairday"})
		if err == nil && day <= 12 && month <= 12 {
			err = errInvalidDate
		}
		if err != nil || v.set == SetSonarrV4 {
			return month, day, err
		}
	case v.set == SetSonarrV5 && success(m0, "shortairmonth"):
		if month, day, err = v.shortMonthDay(m0); err != nil {
			return 0, 0, err
		}
	default:
		if month, day, err = monthDayInts(m0, dateGroups{month: groupAirMonth, day: groupAirDay}); err != nil {
			return 0, 0, err
		}
	}
	if month > 12 {
		month, day = day, month
	}
	return month, day, nil
}

// shortMonthDay is v5's month name through ShortMonths, then the day. Sonarr
// lowers the name with ToLowerInvariant: no rune the guard admits lowers into
// a month key differently under strings.ToLower.
func (v *rules) shortMonthDay(m0 match) (month, day int, err error) {
	month, ok := v.shortMonths[strings.ToLower(groupString(m0, "shortairmonth"))]
	if !ok {
		return 0, 0, errInvalidDate
	}
	day, err = convertToInt32(groupString(m0, groupAirDay))
	return month, day, err
}

// dateGroups names a daily rule's month and day groups.
type dateGroups struct{ month, day string }

// monthDayInts converts the month group, then the day group, with
// Convert.ToInt32.
func monthDayInts(m0 match, g dateGroups) (month, day int, err error) {
	if month, err = convertToInt32(groupString(m0, g.month)); err != nil {
		return 0, 0, err
	}
	day, err = convertToInt32(groupString(m0, g.day))
	return month, day, err
}

// seriesTitleInfo is GetSeriesTitleInfo as far as it can throw: the year
// conversion. Its title fields reach no reading.
func (v *rules) seriesTitleInfo(c *clock, title text) error {
	m, ok, err := c.first(v.yearInTitle, title)
	if err != nil || !ok {
		return err
	}
	_, err = convertToInt32(groupString(m, "year"))
	return err
}

// parseNumber is ParseNumber.
func (v *rules) parseNumber(value string) (int, error) {
	normalized, err := convertToNumerals(normalizeKC(value))
	if err != nil {
		return 0, err
	}
	if n, ok := tryParseInt32(normalized); ok {
		return n, nil
	}
	if i := slices.Index(v.numbers, strings.ToLower(value)); i >= 0 {
		return i, nil
	}
	return 0, errThrow
}

// parseDecimal is ParseDecimal.
func parseDecimal(value string) (decimalValue, error) {
	normalized, err := convertToNumerals(normalizeKC(value))
	if err != nil {
		return decimalValue{}, err
	}
	d, ok := parseDecimalValue(normalized)
	if !ok {
		return decimalValue{}, errThrow
	}
	return d, nil
}

// cleanSeriesTitle is CleanSeriesTitle; its last step is RemoveAccent on v4
// (Parser.cs:856) and RemoveDiacritics on v5 (Parser.cs:926). PercentRegex
// is a plain Regex, so its replacement is the call site's "percent".
func (v *rules) cleanSeriesTitle(c *clock, title string) (string, error) {
	if isNullOrWhiteSpace(title) || tryParseInt64(title) {
		return title, nil
	}
	t, _, err := c.replaceFunc(v.percent, newText(title), func(b *builder, _ match) { b.insert([]rune("percent")) })
	if err != nil {
		return "", err
	}
	t, _, err = c.replace(v.normalize, t)
	if err != nil {
		return "", err
	}
	lower := strings.ToLower(t.String())
	if v.set == SetSonarrV4 {
		return removeAccent(lower), nil
	}
	return v.removeDiacritics(lower), nil
}

// removeDiacritics is Diacritical.Net's RemoveDiacritics: each rune the map
// holds becomes its text. The package walks UTF-16 units, and no key is a
// surrogate, so a rune outside the BMP is kept there as here.
func (v *rules) removeDiacritics(s string) string {
	var b strings.Builder
	for _, r := range s {
		if repl, ok := v.diacritics[r]; ok {
			b.WriteString(repl)
		} else {
			b.WriteRune(r)
		}
	}
	return b.String()
}

// removeAccent is StringExtensions.RemoveAccent: FormD, drop the
// non-spacing marks, then FormC.
func removeAccent(s string) string {
	d := norm.NFD.String(s)
	return norm.NFC.String(strings.Map(func(r rune) rune {
		if unicode.Is(unicode.Mn, r) {
			return -1
		}
		return r
	}, d))
}

// possibleSpecialFor is ParsedEpisodeInfo.IsPossibleSpecialEpisode.
func possibleSpecialFor(info *Info, seriesTitle string) bool {
	episodes := 0
	if info.Episodes.OK {
		episodes = info.Episodes.Last - info.Episodes.First + 1
	}
	noTitle := isNullOrWhiteSpace(seriesTitle)
	season0 := len(info.Seasons) > 0 && info.Seasons[0].First == 0
	return (info.AirDate == "" && noTitle && (episodes == 0 || season0)) ||
		(!noTitle && info.Special) ||
		(episodes == 1 && info.Episodes.First == 0)
}

// releaseHash is GetReleaseHash, with the span of what it keeps.
func releaseHash(simple text, m0 match) Text {
	h := groupText(simple, m0, "hash")
	if !success(m0, "hash") {
		return Text{}
	}
	i, j := 0, h.len()
	isBracket := func(r rune) bool { return r == '[' || r == ']' || r == '(' || r == ')' }
	for i < j && isBracket(h.runes[i]) {
		i++
	}
	for j > i && isBracket(h.runes[j-1]) {
		j--
	}
	kept := h.slice(i, j)
	if kept.String() == "1280x720" {
		return Text{}
	}
	return textOf(kept)
}
