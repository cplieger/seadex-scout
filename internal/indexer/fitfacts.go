package indexer

import (
	"context"
	"errors"
	"slices"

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
	// seasonZero is a reading that names season 0 by a season number it
	// captured, whatever its kind: S00E05, S00, a part of S00, or S00-S01.
	// No other reading is on season 0: an episode with no season number reads
	// season 1, and an absolute number's season 0 is no season.
	seasonZero bool
	// multiSeason is a reading of several whole seasons, such as S01-S02
	// (episode.Info FullSeason and MultiSeason both; Sonarr 5 sets FullSeason
	// alone on a title with no season), which placementOf places as
	// placeOther.
	multiSeason bool
}

// titleOutcome is what a title read, or a check made of reads, came to.
type titleOutcome uint8

const (
	// titleRefused is a definitive no: the text fails readable or a candidate's
	// precheck, a line refused it for what it is or broke the reader's
	// contract, a check's reading is not the one it needs, or a vote is
	// vetoed with no read.
	titleRefused titleOutcome = iota
	// titleOK is a read both lines finished, or a check that approves.
	titleOK
	// titleDeferred is a read nobody finished: the unit's read budget left it
	// unmade, or the reader's own time budget or the context cut it. It is no
	// refusal: the title is decided on a later pass.
	titleDeferred
)

// titleRead is both lines' readings of one title. The policy edits and
// approves nothing unless outcome is titleOK. cut reports a line the reader
// cut short, whatever the outcome: a refusal on the other line still counts
// the interruption.
type titleRead struct {
	lines   [len(sonarrLines)]lineRead
	outcome titleOutcome
	cut     bool
}

// readable reports whether the reader's up-front guard passes text
// (episode.Refuses); titleCheck.read decides whether a call is made.
func readable(text string) bool {
	_, refused := episode.Refuses(text)
	return !refused
}

// readTitle reads title on both lines.
func readTitle(ctx context.Context, title string) titleRead {
	var rs [len(sonarrLines)]episode.SetReading
	for i, set := range sonarrLines {
		rs[i] = episode.Read(ctx, set, title)
	}
	return titleOf(&rs)
}

// cutShort reports whether the reader refused a name for want of time, its
// own budget or the caller's context, rather than for what the name is.
func cutShort(r episode.ReadReason) bool {
	return r == episode.ReasonBudget || r == episode.ReasonCanceled
}

// titleOf is the policy's facts of both lines' readings of one title. A line
// that refused the title for what it is wins over a line that only ran out
// of time: the title is refused, not deferred.
func titleOf(rs *[len(sonarrLines)]episode.SetReading) titleRead {
	var out titleRead
	refused := false
	for i := range rs {
		if rs[i].Outcome == episode.OutcomeRefused && cutShort(rs[i].Refusal) {
			out.cut = true
			continue
		}
		l, ok := lineOf(&rs[i])
		refused = refused || !ok
		out.lines[i] = l
	}
	switch {
	case refused:
		return titleRead{outcome: titleRefused, cut: out.cut}
	case out.cut:
		return titleRead{outcome: titleDeferred, cut: true}
	}
	out.outcome = titleOK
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
	l.multiSeason = c.Info.FullSeason && c.Info.MultiSeason
	l.marker = c.Info.Special || c.Info.PossibleSpecial || c.Info.SeasonExtra || len(c.Info.SpecialAbsolute) > 0
	var numbered, rewritten bool
	l.tokenStart, l.tokenEnd, numbered, rewritten = tokenOf(c.Captures)
	l.rewritten = l.rewritten || rewritten
	l.seasonZero = slices.ContainsFunc(c.Captures, func(t episode.Token) bool {
		return t.Capture == episode.CaptureSeason && t.Number.OK && t.Number.Int == 0
	})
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
// writes, to compare with a reading's key on the same line, under titleOf's
// rule: a line that refuses show for what it is refuses it whatever the other
// line gives, and a line that ran out of time or ctx (cutShort) defers it
// unless the other refuses; cut reports any line cut short, whatever the
// outcome.
func showKeys(ctx context.Context, show string) (keys [len(sonarrLines)]string, out titleOutcome, cut bool) {
	refused := false
	for i, set := range sonarrLines {
		k, err := episode.TitleKey(ctx, set, show)
		switch refusal, ok := errors.AsType[*episode.RefusalError](err); {
		case err == nil:
			keys[i] = k
		case ok && cutShort(refusal.Reason):
			cut = true
		default:
			refused = true
		}
	}
	switch {
	case refused:
		return [len(sonarrLines)]string{}, titleRefused, cut
	case cut:
		return [len(sonarrLines)]string{}, titleDeferred, true
	}
	return keys, titleOK, false
}
