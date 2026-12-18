package indexer

import (
	"context"

	"github.com/cplieger/seadex-scout/internal/releasename/episode"
)

// sonarrLines are the Sonarr lines every title check reads a title on:
// Sonarr's release line (v4) and its development line (v5) both grab from
// the feed.
var sonarrLines = [...]episode.Set{episode.SetSonarrV4, episode.SetSonarrV5}

// placeKind is what one Sonarr line places a title as.
type placeKind uint8

const (
	// placeNone is a title with no season, episode, absolute or date token:
	// no reading at all, or v5's season title, which numbers nothing.
	placeNone placeKind = iota
	placeSeason
	placeEpisodes
	placeAbsolute
	// placeOther is every other reading (a daily title, a multi-season or
	// partial pack, an episode list beside an absolute one), which the policy
	// never builds or edits.
	placeOther
)

// lineRead is one Sonarr line's reading of a title, in the facts the title
// policy checks. Offsets are bytes of the title as given.
type lineRead struct {
	key string // the line's TitleKey of the series it reads; "" with no reading
	// tokenStart and tokenEnd hold the placement token, from the first
	// number's marker to the last number; zero with no token.
	tokenStart, tokenEnd   int
	seriesStart, seriesEnd int
	// season is Sonarr's season of the reading; an absolute reading's is 0
	// unless the title states another.
	season      int
	first, last int // placeEpisodes and placeAbsolute
	kind        placeKind
	read        bool // the line chose a reading
	// marker is a special, OVA, extras, possible-special or split-episode
	// reading, or such a word any rule read outside the chosen series.
	marker bool
	// strayNumber is a date any rule read outside the placement token, or
	// another season, episode or absolute number it read outside both the
	// chosen series and the token. On a line with no reading every number
	// any rule read is stray.
	strayNumber bool
	// rewritten is a span the checks need that has no offsets in the title,
	// because the line read rewritten text there.
	rewritten bool
}

// titleRead is both lines' readings of one title. ok is false when either
// line could not read it (a rune it reads differently, the length, its time
// budget or ctx) or broke the reader's contract: the policy then edits and
// approves nothing.
type titleRead struct {
	lines [len(sonarrLines)]lineRead
	ok    bool
}

func readTitle(ctx context.Context, title string) titleRead {
	var rs [len(sonarrLines)]episode.SetReading
	for i, set := range sonarrLines {
		rs[i] = episode.Read(ctx, set, title)
		if rs[i].Outcome != episode.OutcomeRead && rs[i].Outcome != episode.OutcomeNoReading {
			return titleRead{}
		}
	}
	return titleOf(&rs)
}

// titleOf is the policy's facts of both lines' readings of one title.
func titleOf(rs *[len(sonarrLines)]episode.SetReading) titleRead {
	var out titleRead
	for i := range rs {
		l, ok := lineOf(&rs[i])
		if !ok {
			return titleRead{}
		}
		out.lines[i] = l
	}
	out.ok = true
	return out
}

// lineOf is the policy's facts of one line's reading r. ok is false when r
// breaks the reader's contract: exactly one chosen reading when the line
// read the title, none when it did not.
func lineOf(r *episode.SetReading) (lineRead, bool) {
	chosen, n := -1, 0
	for i := range r.Readings {
		if r.Readings[i].Chosen {
			chosen, n = i, n+1
		}
	}
	var l lineRead
	switch {
	case r.Outcome == episode.OutcomeRead && n == 1:
		l = chosenFacts(&r.Readings[chosen])
	case r.Outcome == episode.OutcomeNoReading && n == 0:
	default:
		return lineRead{}, false
	}
	for i := range r.Readings {
		for _, t := range r.Readings[i].Captures {
			l.note(&t)
		}
	}
	return l, true
}

// chosenFacts is the series, placement and token of the reading a line
// chose.
func chosenFacts(c *episode.Reading) lineRead {
	l := lineRead{read: true, key: c.TitleKey}
	l.seriesStart, l.seriesEnd = c.Title.Span.Start, c.Title.Span.End
	l.rewritten = c.Title.Span.Origin != episode.OriginGiven
	l.kind, l.season, l.first, l.last = placementOf(&c.Info)
	l.marker = c.Info.Special || c.Info.PossibleSpecial || c.Info.SeasonExtra || len(c.Info.SpecialAbsolute) > 0
	var numbered, rewritten bool
	l.tokenStart, l.tokenEnd, numbered, rewritten = tokenOf(c.Captures)
	l.rewritten = l.rewritten || rewritten
	if l.kind == placeNone && numbered {
		l.kind = placeOther
	}
	return l
}

// tokenOf is the span of a reading's placement token, from the first
// number's marker to the last number's. numbered is false with no number;
// rewritten reports a number with no offsets in the title.
func tokenOf(caps []episode.Token) (start, end int, numbered, rewritten bool) {
	for _, t := range caps {
		if !isNumber(t.Capture) {
			continue
		}
		m := t.Marker
		if m.Origin == episode.OriginNone {
			m = t.Span // the whole-date capture carries no Marker
		}
		if m.Origin != episode.OriginGiven {
			rewritten = true
			continue
		}
		if !numbered || m.Start < start {
			start = m.Start
		}
		if !numbered || m.End > end {
			end = m.End
		}
		numbered = true
	}
	return start, end, numbered, rewritten
}

// note records what one capture of any rule on the line says beyond the
// chosen reading: a marker word outside the chosen series, or a stray
// number (lineRead).
func (l *lineRead) note(t *episode.Token) {
	inSeries := l.read && within(t.Span, l.seriesStart, l.seriesEnd)
	inToken := l.tokenEnd > l.tokenStart && within(t.Span, l.tokenStart, l.tokenEnd)
	switch {
	case t.Capture == episode.CaptureSpecial || t.Capture == episode.CaptureExtras || t.Capture == episode.CaptureSplitEpisode:
		l.marker = l.marker || !inSeries
	case isDate(t.Capture):
		l.strayNumber = l.strayNumber || !inToken
	case isNumber(t.Capture):
		l.strayNumber = l.strayNumber || !inSeries && !inToken
	}
}

// within reports whether s holds offsets inside [start, end) of the title.
func within(s episode.Span, start, end int) bool {
	return s.Origin == episode.OriginGiven && s.Start >= start && s.End <= end
}

// placementOf is what info places a title as. An absolute reading carries
// Sonarr's season too, 0 by default.
func placementOf(info *episode.Info) (kind placeKind, season, first, last int) {
	oneSeason := len(info.Seasons) == 1 && info.Seasons[0].First == info.Seasons[0].Last
	switch {
	case info.Daily || info.AirDate != "" || info.MultiSeason || info.PartialSeason ||
		info.Episodes.OK && info.Absolute.OK:
		return placeOther, 0, 0, 0
	case len(info.Seasons) == 0 && !info.Episodes.OK && !info.Absolute.OK:
		return placeNone, 0, 0, 0
	case !oneSeason:
		return placeOther, 0, 0, 0
	case info.Absolute.OK:
		return placeAbsolute, info.Seasons[0].First, info.Absolute.First, info.Absolute.Last
	case info.Episodes.OK:
		return placeEpisodes, info.Seasons[0].First, info.Episodes.First, info.Episodes.Last
	case info.FullSeason:
		return placeSeason, info.Seasons[0].First, 0, 0
	default:
		return placeOther, 0, 0, 0
	}
}

// isNumber reports whether c is a capture that places a title: a season,
// episode, absolute or date number.
func isNumber(c episode.Capture) bool {
	switch c {
	case episode.CaptureSeason, episode.CaptureEpisode, episode.CaptureAbsolute,
		episode.CaptureSeasonPart, episode.CapturePart, episode.CaptureEpisodeCount:
		return true
	default:
		return isDate(c)
	}
}

// isDate reports whether c is a capture of an air date or one of its parts.
func isDate(c episode.Capture) bool {
	switch c {
	case episode.CaptureAirYear, episode.CaptureAirMonth, episode.CaptureAirDay, episode.CaptureAirDate,
		episode.CaptureAmbiguousAirMonth, episode.CaptureAmbiguousAirDay, episode.CaptureShortAirMonth:
		return true
	default:
		return false
	}
}

// showKeys are each line's TitleKey of show, the series title seadex-scout
// writes, to compare with a reading's key on the same line; ok is false
// when a line refuses show.
func showKeys(show string) (keys [len(sonarrLines)]string, ok bool) {
	for i, set := range sonarrLines {
		k, err := episode.TitleKey(set, show)
		if err != nil {
			return keys, false
		}
		keys[i] = k
	}
	return keys, true
}
