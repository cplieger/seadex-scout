// SPDX-License-Identifier: GPL-3.0-or-later AND GPL-3.0-only
// SPDX-FileCopyrightText: 2026 cplieger
// SPDX-FileCopyrightText: Sonarr contributors

package episode

import "testing"

// TestReadSeasonTitle pins v5's fallback to ParseSeasonTitle (Parser.cs:851)
// when ParseTitle reads nothing: the name as given, its file extension and
// bracketed metadata removed, spaces joined, trimmed. A title left as one
// interval of the name keeps its span; v4 has no fallback.
func TestReadSeasonTitle(t *testing.T) {
	for _, tc := range []struct {
		name, title string
		span        Span
	}{
		{"[Grp] The Crimson Blossom [1080p]", "The Crimson Blossom", Span{Origin: OriginGiven, Start: 6, End: 25}},
		{"The Crimson Blossom [Group (Subs)]", "The Crimson Blossom", Span{Origin: OriginGiven, Start: 0, End: 19}},
		{"Series Title (2018) Complete 360p HDTV AAC H.264-NEXT", "Series Title Complete 360p HDTV AAC H.264-NEXT", Span{Origin: OriginRewritten}},
		{"Show  Title [x].mkv", "Show Title", Span{Origin: OriginRewritten}},
		{"Show\tTitle", "Show\tTitle", Span{Origin: OriginGiven, Start: 0, End: 10}},
		{"Show [v2]", "Show", Span{Origin: OriginGiven, Start: 0, End: 4}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, rd := mustChoose(t, SetSonarrV5, tc.name)
			if rd.Rule != -1 || rd.Line != seasonTitleLine || !rd.Accepted || len(rd.Captures) != 0 || !got.Readings[len(got.Readings)-1].Chosen {
				t.Errorf("rule %d line %d accepted %v captures %d, want the last reading, rule -1 at line %d with none", rd.Rule, rd.Line, rd.Accepted, len(rd.Captures), seasonTitleLine)
			}
			if rd.Title.Value != tc.title || rd.Title.Span != tc.span {
				t.Errorf("title %q span %+v, want %q %+v", rd.Title.Value, rd.Title.Span, tc.title, tc.span)
			}
			in := rd.Info
			if !in.SeasonTitle || !in.FullSeason || in.Seasons != nil || in.Episodes.OK || in.Special || in.PossibleSpecial || in.MultiSeason {
				t.Errorf("info %+v, want a full season title with no season, episode or special", in)
			}
			if v4 := Read(t.Context(), SetSonarrV4, tc.name); v4.Outcome != OutcomeNoReading {
				t.Errorf("v4: outcome %v, want no reading", v4.Outcome)
			}
		})
	}
}

// TestReadSeasonTitleKey: the season title's TitleKey is v5's CleanSeriesTitle
// of its title, the Diacritical.Net fold included.
func TestReadSeasonTitleKey(t *testing.T) {
	_, rd := mustChoose(t, SetSonarrV5, "[Grp] Æon Flux")
	if rd.Rule != -1 || rd.Title.Value != "Æon Flux" || rd.TitleKey != "aeonflux" {
		t.Errorf("rule %d title %q key %q, want the season title Æon Flux keyed aeonflux", rd.Rule, rd.Title.Value, rd.TitleKey)
	}
}

// TestReadSeasonTitleNull pins ParseSeasonTitle's nulls, and its
// ParseQuality throw on a version digit .NET cannot convert, which fails the
// endpoint: each reads as no reading.
func TestReadSeasonTitleNull(t *testing.T) {
	for _, name := range []string{
		"The Crimson Blossom [Tag OVA Bonus]", // AnimeSpecialMarkerRegex
		"Show [unclosed",                      // a bracket left
		"Show []",                             // AnimeSeasonReleaseMetadataRegex takes no empty bracket
		"[Grp]",                               // blank once the metadata is removed
		"Show [v٢]",                           // ParseQuality throws
	} {
		t.Run(name, func(t *testing.T) {
			got := Read(t.Context(), SetSonarrV5, name)
			if _, ok := chosen(got); ok || got.Outcome != OutcomeNoReading {
				t.Errorf("outcome %v, want no reading", got.Outcome)
			}
		})
	}
}
