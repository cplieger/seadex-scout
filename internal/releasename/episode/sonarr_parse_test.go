// SPDX-License-Identifier: GPL-3.0-or-later AND GPL-3.0-only
// SPDX-FileCopyrightText: 2026 cplieger
// SPDX-FileCopyrightText: Sonarr contributors

package episode

import (
	"fmt"
	"strings"
	"testing"
)

// TestCleanSeriesTitle runs Sonarr's NormalizeSeriesTitleFixture at the pin,
// the source of every Reading's TitleKey.
func TestCleanSeriesTitle(t *testing.T) {
	cases := map[string]string{
		"Series": "series", "Series (2009)": "series2009", "Series.2010": "series2010",
		"Series_and_Title_Sonarr": "seriestitlesonarr", "CaPitAl": "capital", "peri.od": "period",
		"this.^&%^**$%@#$!That": "thisthat", "test/test": "testtest", "90210": "90210", "24": "24",
		"Test: Something à Deux": "testsomethingdeux", "Parler à": "parlera",
		"The Series": "theseries", "The Series Show With Sonarr Dev": "theseriesshowwithsonarrdev",
		"The.Series.Show": "theseriesshow", "Series Title A": "seriestitlea", "3%": "3percent",
		"Series Top & 100% Coding Developers":     "seriestop100percentcodingdevelopers",
		"Series Title What's Your F@%king Deal?!": "seriestitlewhatsyourfkingdeal",
	}
	add := func(formats []string, word, want string) {
		for _, f := range formats {
			cases[fmt.Sprintf(f, word)] = want
		}
	}
	for _, w := range []string{"the", "and", "or", "an", "of"} {
		add([]string{"word.%s.word", "word %s word", "word-%s-word"}, w, "wordword")
		add([]string{"word.word.%s", "word-word-%s", "word-word %s"}, w, "wordword"+w)
	}
	add([]string{"word.%s.word", "word %s word", "word-%s-word"}, "a", "wordword")
	for _, w := range []string{"the", "and", "or", "a", "an", "of"} {
		add([]string{"word.%sword", "word %sword", "word-%sword", "word%s.word", "word%s-word"}, w, "word"+w+"word")
		add([]string{"%s.word.word", "%s-word-word", "%s word word"}, w, w+"wordword")
	}
	v := unboundedRules(SetSonarrV4)
	for in, want := range cases {
		got, err := v.cleanSeriesTitle(newClock(t.Context(), 0), in)
		if err != nil || got != want {
			t.Errorf("CleanSeriesTitle(%q) = %q, %v; want %q", in, got, err, want)
		}
	}
}

// TestQualityKnown pins ParseQualityName's Unknown for a remux at 360p, 540p
// or 576p (QualityFinder has no BlurayRaw quality at 480), and that
// CleanQualityBrackets keeps such a bracket.
func TestQualityKnown(t *testing.T) {
	v := unboundedRules(SetSonarrV4)
	c := newClock(t.Context(), 0)
	for name, want := range map[string]bool{
		"360p Remux": false, "540p Remux": false, "576p Remux": false, "576p BD Remux": true,
		"480p Remux": true, "720p Remux": true, "360p": true, "1080p Remux": true, "BluRay 360p Remux": true,
	} {
		if got, err := v.quality.known(c, name); err != nil || got != want {
			t.Errorf("known(%q) = %v, %v; want %v", name, got, err, want)
		}
	}
	simple, err := v.simplify(c, newText("Show - 05 [360p Remux]"))
	if err != nil || !strings.Contains(simple.String(), "[360p Remux]") {
		t.Errorf("simple title %q, %v; want the remux bracket kept", simple.String(), err)
	}
}
