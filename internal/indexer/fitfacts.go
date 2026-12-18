package indexer

import (
	"context"

	"github.com/cplieger/seadex-scout/internal/releasename/episode"
)

// sonarrLines are the Sonarr lines a title is read on. Sonarr's release
// line (v4) and its development line (v5) both grab from the feed, so a
// title passes a check only when both read it the same way.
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
	season                 int // placeSeason and placeEpisodes
	first, last            int // placeEpisodes and placeAbsolute
	kind                   placeKind
	read                   bool // the line chose a reading
	// marker is a special, OVA, extras or possible-special reading, or such a
	// word a matching rule read outside the series.
	marker bool
	// strayNumber is a season, episode, absolute or date number a matching
	// rule read outside the series and the placement token.
	strayNumber bool
	// rewritten is a span the checks need that has no offsets in the title,
	// because the line read rewritten text there.
	rewritten bool
}

// titleRead is both lines' readings of one title. ok is false when either
// line could not read it (a rune it reads differently, the length, its time
// budget or ctx): the policy then edits and approves nothing.
type titleRead struct {
	lines [len(sonarrLines)]lineRead
	ok    bool
}

// readTitle reads title on both Sonarr lines under ctx.
func readTitle(ctx context.Context, title string) titleRead {
	var out titleRead
	for i, set := range sonarrLines {
		r := episode.Read(ctx, set, title)
		if r.Outcome == episode.OutcomeRefused || r.Outcome == 0 {
			return titleRead{}
		}
		out.lines[i] = lineOf(&r)
	}
	out.ok = true
	return out
}

// lineOf is the policy's facts of one set's reading.
func lineOf(r *episode.SetReading) lineRead {
	var l lineRead
	chosen := -1
	for i := range r.Readings {
		if r.Readings[i].Chosen {
			chosen = i
		}
	}
	if r.Outcome != episode.OutcomeRead || chosen < 0 {
		return l
	}
	c := &r.Readings[chosen]
	l.read, l.key = true, c.TitleKey
	l.seriesStart, l.seriesEnd = c.Title.Span.Start, c.Title.Span.End
	l.rewritten = c.Title.Span.Origin != episode.OriginGiven
	l.kind, l.season, l.first, l.last = placementOf(&c.Info)
	l.marker = c.Info.Special || c.Info.PossibleSpecial || c.Info.SeasonExtra || len(c.Info.SpecialAbsolute) > 0
	numbered := false
	for _, t := range c.Captures {
		if !isNumber(t.Capture) {
			continue
		}
		if t.Marker.Origin != episode.OriginGiven {
			l.rewritten = true
			continue
		}
		if !numbered || t.Marker.Start < l.tokenStart {
			l.tokenStart = t.Marker.Start
		}
		if !numbered || t.Marker.End > l.tokenEnd {
			l.tokenEnd = t.Marker.End
		}
		numbered = true
	}
	if l.kind == placeNone && numbered {
		l.kind = placeOther
	}
	for i := range r.Readings {
		for _, t := range r.Readings[i].Captures {
			inSeries := l.within(t.Span, l.seriesStart, l.seriesEnd)
			switch {
			case t.Capture == episode.CaptureSpecial || t.Capture == episode.CaptureExtras:
				l.marker = l.marker || !inSeries
			case isNumber(t.Capture):
				l.strayNumber = l.strayNumber || !inSeries && !(numbered && l.within(t.Span, l.tokenStart, l.tokenEnd))
			}
		}
	}
	return l
}

// within reports whether s holds offsets inside [start, end) of the title.
func (*lineRead) within(s episode.Span, start, end int) bool {
	return s.Origin == episode.OriginGiven && s.Start >= start && s.End <= end
}

// placementOf is what info places a title as. An absolute reading also
// carries Sonarr's default season 0, which it does not place by.
func placementOf(info *episode.Info) (kind placeKind, season, first, last int) {
	oneSeason := len(info.Seasons) == 1 && info.Seasons[0].First == info.Seasons[0].Last
	switch {
	case info.Daily || info.AirDate != "" || info.MultiSeason || info.PartialSeason ||
		(info.Episodes.OK && info.Absolute.OK):
		return placeOther, 0, 0, 0
	case info.Absolute.OK:
		return placeAbsolute, 0, info.Absolute.First, info.Absolute.Last
	case info.Episodes.OK && oneSeason:
		return placeEpisodes, info.Seasons[0].First, info.Episodes.First, info.Episodes.Last
	case info.Episodes.OK:
		return placeOther, 0, 0, 0
	case info.FullSeason && oneSeason:
		return placeSeason, info.Seasons[0].First, 0, 0
	case len(info.Seasons) == 0:
		return placeNone, 0, 0, 0
	default:
		return placeOther, 0, 0, 0
	}
}

// isNumber reports whether c is a capture that places a title: a season,
// episode, absolute or date number.
func isNumber(c episode.Capture) bool {
	switch c {
	case episode.CaptureSeason, episode.CaptureEpisode, episode.CaptureAbsolute,
		episode.CaptureAirYear, episode.CaptureAirMonth, episode.CaptureAirDay, episode.CaptureAirDate,
		episode.CaptureAmbiguousAirMonth, episode.CaptureAmbiguousAirDay, episode.CaptureShortAirMonth,
		episode.CaptureSeasonPart, episode.CapturePart, episode.CaptureEpisodeCount:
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
