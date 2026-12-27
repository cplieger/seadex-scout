package indexer

import (
	"testing"

	"github.com/cplieger/seadex-scout/internal/releasename/episode"
)

// TestReadTitleFacts pins the facts the title policy reads off both Sonarr
// lines, for the shapes seadex-scout builds and the recorded Sonarr rows the
// policy cites (both lines read each as the oracle recorded).
func TestReadTitleFacts(t *testing.T) {
	season1 := lineRead{key: "show", read: true, kind: placeSeason, season: 1, tokenStart: 5, tokenEnd: 8, seriesEnd: 4}
	both := func(l lineRead) [2]lineRead { return [2]lineRead{l, l} }
	tests := []struct {
		name  string
		title string
		want  [2]lineRead
	}{
		{"a whole season", "Show S01 1080p BluRay [Grp]", both(season1)},
		{
			"one episode", "Show S01E05 1080p [Grp]",
			both(lineRead{key: "show", read: true, kind: placeEpisodes, season: 1, first: 5, last: 5, tokenStart: 5, tokenEnd: 11, seriesEnd: 4}),
		},
		{
			"an episode range", "Show S01E01-E12 1080p [Grp]",
			both(lineRead{key: "show", read: true, kind: placeEpisodes, season: 1, first: 1, last: 12, tokenStart: 5, tokenEnd: 15, seriesEnd: 4}),
		},
		{
			"an absolute number, the dash form's marker the number alone", "Show - 05 1080p [Grp]",
			both(lineRead{key: "show", read: true, kind: placeAbsolute, first: 5, last: 5, tokenStart: 7, tokenEnd: 9, seriesEnd: 4}),
		},
		{
			"two whole seasons", "Show S01-S02 1080p [G]",
			both(lineRead{key: "show", read: true, kind: placeOther, tokenStart: 5, tokenEnd: 12, seriesEnd: 4, multiSeason: true}),
		},
		{"a season's extras", "Show S01 1080p EXTRAS", both(lineRead{
			key: "show", read: true, kind: placeSeason, season: 1, tokenStart: 5, tokenEnd: 8, seriesEnd: 4, marker: true,
		})},
		{
			"row 3149: a bare title Sonarr reads an absolute number in", "Mob Psycho 100 1080p [Grp]",
			both(lineRead{key: "mobpsycho", read: true, kind: placeAbsolute, first: 100, last: 100, tokenStart: 11, tokenEnd: 14, seriesEnd: 10}),
		},
		{
			"row 2227: a bare title Sonarr reads S20E16 in", "Kizumonogatari 2016 1080p [G]",
			both(lineRead{key: "kizumonogatari", read: true, kind: placeEpisodes, season: 20, first: 16, last: 16, tokenStart: 15, tokenEnd: 19, seriesEnd: 14}),
		},
		{
			"row 3208: no reading on v4, a special on v5", "[Grp] Show Ovation [1080p]",
			[2]lineRead{{}, {key: "show", read: true, kind: placeOther, seriesStart: 6, seriesEnd: 10, marker: true}},
		},
		{
			"row 2024: no reading on v4, v5's season title of another series", "Show 1080p [Grp]",
			[2]lineRead{{}, {key: "show1080p", read: true, kind: placeNone, seriesEnd: 10}},
		},
		{
			"row 2041: S02E00, a possible special", "Show S02E00 Cut - S01 (1080p)",
			both(lineRead{key: "show", read: true, kind: placeEpisodes, season: 2, tokenStart: 5, tokenEnd: 11, seriesEnd: 4, marker: true, strayNumber: true}),
		},
		{
			"a year season, another rule's numbers inside its token", "Show S2024 1080p [Grp]",
			both(lineRead{key: "show", read: true, kind: placeSeason, season: 2024, tokenStart: 5, tokenEnd: 10, seriesEnd: 4}),
		},
		{
			"a split episode", "Show S01E05a 1080p [Grp]",
			both(lineRead{key: "show", read: true, kind: placeEpisodes, season: 1, first: 5, last: 5, tokenStart: 5, tokenEnd: 11, seriesEnd: 4, marker: true}),
		},
		{
			"a second token another rule reads", "Show S01E05 1080p [S02E05]",
			both(lineRead{key: "show", read: true, kind: placeEpisodes, season: 1, first: 5, last: 5, tokenStart: 5, tokenEnd: 11, seriesEnd: 4, strayNumber: true}),
		},
		{"read by v5 only", "Show S01 1440p [Grp]", [2]lineRead{{}, season1}},
		{
			"a tokenless tracker title, which no v4 rule matches", "[SubsPlease] Show (1080p) [ABCD1234]",
			[2]lineRead{{}, {key: "show", read: true, kind: placeNone, seriesStart: 13, seriesEnd: 17}},
		},
		{
			"a date the rules read, inside v5's season title too", "Show 01.02.2024 1080p [Grp]",
			[2]lineRead{{strayNumber: true}, {key: "show010220241080p", read: true, kind: placeNone, seriesEnd: 21, strayNumber: true}},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := readTitle(t.Context(), tt.title)
			if got.outcome != titleOK {
				t.Fatalf("readTitle(%q) = %v, want titleOK", tt.title, got.outcome)
			}
			for i, set := range sonarrLines {
				if got.lines[i] != tt.want[i] {
					t.Errorf("%s reads %q as %+v, want %+v", set, tt.title, got.lines[i], tt.want[i])
				}
			}
		})
	}
	t.Run("row 135: an episode list beside an absolute list places by neither", func(t *testing.T) {
		got := readTitle(t.Context(), "[RlsGrp] Series Title (2010) - S01E01-02-03 - 001-002-003 - Episode Title HDTV-720p v2")
		for i, set := range sonarrLines {
			if got.outcome != titleOK || got.lines[i].kind != placeOther {
				t.Errorf("%s reads it as %+v, want placeOther", set, got.lines[i])
			}
		}
	})
	t.Run("invalid UTF-8 cannot be read", func(t *testing.T) {
		if got := readTitle(t.Context(), "Show \xff S01 1080p"); got.outcome != titleRefused {
			t.Errorf("readTitle read invalid UTF-8: %+v", got)
		}
	})
}

// TestTitleOfContract: a line that breaks the reader's contract (exactly one
// chosen reading when it read the title, none when it did not) gives no
// facts, so nothing is approved on it.
func TestTitleOfContract(t *testing.T) {
	given := func(start, end int) episode.Span {
		return episode.Span{Start: start, End: end, Origin: episode.OriginGiven}
	}
	reading := func(chosen bool) episode.Reading {
		return episode.Reading{
			Chosen: chosen, Accepted: true, TitleKey: "show",
			Title:    episode.Text{Value: "Show", Span: given(0, 4)},
			Info:     episode.Info{Seasons: []episode.Range{{First: 1, Last: 1, OK: true}}, FullSeason: true},
			Captures: []episode.Token{{Capture: episode.CaptureSeason, Span: given(6, 8), Marker: given(5, 8)}},
		}
	}
	read := func(rs ...episode.Reading) episode.SetReading {
		return episode.SetReading{Outcome: episode.OutcomeRead, Readings: rs}
	}
	none := func(rs ...episode.Reading) episode.SetReading {
		return episode.SetReading{Outcome: episode.OutcomeNoReading, Readings: rs}
	}
	tests := []struct {
		name string
		rs   [2]episode.SetReading
		ok   bool
	}{
		{"one chosen reading, and none on a line with no reading", [2]episode.SetReading{read(reading(true), reading(false)), none(reading(false))}, true},
		{"a reading line with no chosen reading", [2]episode.SetReading{read(reading(false)), none()}, false},
		{"a reading line with two chosen readings", [2]episode.SetReading{read(reading(true), reading(true)), none()}, false},
		{"a chosen reading on a line with no reading", [2]episode.SetReading{read(reading(true)), none(reading(true))}, false},
		{"a refused line", [2]episode.SetReading{read(reading(true)), {Outcome: episode.OutcomeRefused}}, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := titleOf(&tt.rs); (got.outcome == titleOK) != tt.ok {
				t.Errorf("titleOf outcome = %v, want titleOK %v: %+v", got.outcome, tt.ok, got)
			}
		})
	}
}

// TestTitleOfDefersOnlyWhenNoLineRefuses: a line the reader cut short (its
// time budget, the context) defers the title, unless the other line refused
// it for what it is, which is final. A cut line is reported whatever the
// outcome, so the interruption is counted beside a refusal too.
func TestTitleOfDefersOnlyWhenNoLineRefuses(t *testing.T) {
	refused := func(r episode.ReadReason) episode.SetReading {
		return episode.SetReading{Outcome: episode.OutcomeRefused, Refusal: r}
	}
	none := episode.SetReading{Outcome: episode.OutcomeNoReading}
	tests := map[string]struct {
		rs   [2]episode.SetReading
		want titleOutcome
		cut  bool
	}{
		"both lines read nothing":       {[2]episode.SetReading{none, none}, titleOK, false},
		"one line out of time":          {[2]episode.SetReading{refused(episode.ReasonBudget), none}, titleDeferred, true},
		"one line cancelled":            {[2]episode.SetReading{none, refused(episode.ReasonCanceled)}, titleDeferred, true},
		"a refusal after a cut":         {[2]episode.SetReading{refused(episode.ReasonBudget), refused(episode.ReasonRune)}, titleRefused, true},
		"a refusal before a cut":        {[2]episode.SetReading{refused(episode.ReasonLength), refused(episode.ReasonCanceled)}, titleRefused, true},
		"a broken contract after a cut": {[2]episode.SetReading{refused(episode.ReasonBudget), {Outcome: episode.OutcomeRead}}, titleRefused, true},
		"a refusal with no cut":         {[2]episode.SetReading{refused(episode.ReasonUTF8), none}, titleRefused, false},
	}
	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			if got := titleOf(&tc.rs); got.outcome != tc.want || got.cut != tc.cut {
				t.Errorf("titleOf = (%v, cut %v), want (%v, cut %v)", got.outcome, got.cut, tc.want, tc.cut)
			}
		})
	}
}
