// SPDX-License-Identifier: GPL-3.0-or-later AND GPL-3.0-only
// SPDX-FileCopyrightText: 2026 cplieger
// SPDX-FileCopyrightText: Sonarr contributors
//
// Modified by cplieger on 18 Dec 2026: ported to Go from Sonarr 5.0.0.3119
// (commit 5c6c271f): Parser.cs ParseSeasonTitle, listed in
// THIRD_PARTY_NOTICES.md.

package episode

import (
	"errors"
	"strings"
	"time"
)

// seasonTitleLine is ParseSeasonTitle's donor line in v5's Parser.cs.
const seasonTitleLine = 851

// seasonTitleRules are ParseSeasonTitle's regexes, compiled on v5 only.
type seasonTitleRules struct {
	specialMarker, releaseMetadata, duplicateSpaces *regex
}

func compileSeasonTitle(t *table, timeout time.Duration) seasonTitleRules {
	return seasonTitleRules{
		specialMarker:   mustCompile(&t.animeSpecialMarker, timeout),
		releaseMetadata: mustCompile(&t.animeSeasonReleaseMetadata, timeout),
		duplicateSpaces: mustCompile(&t.duplicateSpaces, timeout),
	}
}

// parseSeasonTitle is ParseSeasonTitle on the name as given; ok false is its
// null. Its ParseQuality call can throw, which fails v5's parse endpoint;
// that reads as no reading too.
func (v *rules) parseSeasonTitle(c *clock, name string) (Reading, bool, error) {
	release, err := v.removeFileExtension(c, newText(name))
	if err != nil {
		return Reading{}, false, err
	}
	st := &v.seasonTitle
	special, err := c.isMatch(st.specialMarker, release)
	if err != nil || special {
		return Reading{}, false, err
	}
	space := func(b *builder, _ match) { b.insert([]rune{' '}) }
	title, _, err := c.replaceFunc(st.releaseMetadata, release, space)
	if err != nil {
		return Reading{}, false, err
	}
	if title, _, err = c.replaceFunc(st.duplicateSpaces, title, space); err != nil {
		return Reading{}, false, err
	}
	title = trimText(title, isWhiteSpace)
	if title.len() == 0 || strings.ContainsAny(title.String(), "[](){}") {
		return Reading{}, false, nil
	}
	if err = v.quality.parseQuality(c, name); err != nil {
		if errors.Is(err, errThrow) {
			return Reading{}, false, nil
		}
		return Reading{}, false, err
	}
	key, err := v.cleanSeriesTitle(c, title.String())
	if err != nil {
		return Reading{}, false, err
	}
	return Reading{
		Rule: -1, Line: seasonTitleLine, Accepted: true, Chosen: true,
		Title: textOf(title), TitleKey: key,
		Info: Info{SeasonTitle: true, FullSeason: true},
	}, true, nil
}
