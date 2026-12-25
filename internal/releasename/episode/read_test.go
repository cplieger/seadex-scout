// SPDX-License-Identifier: GPL-3.0-or-later AND GPL-3.0-only
// SPDX-FileCopyrightText: 2026 cplieger
// SPDX-FileCopyrightText: Sonarr contributors

package episode

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
	"testing/synctest"
	"time"
)

func mustChoose(t *testing.T, set Set, name string) (SetReading, Reading) {
	t.Helper()
	got := Read(t.Context(), set, name)
	rd, ok := chosen(got)
	if !ok {
		t.Fatalf("%q: outcome %v %v, no chosen reading", name, got.Outcome, got.Refusal)
	}
	if got.Outcome != OutcomeRead {
		t.Fatalf("%q: outcome %v with a chosen reading", name, got.Outcome)
	}
	return got, rd
}

func token(rd Reading, c Capture) (Token, bool) {
	for _, tok := range rd.Captures {
		if tok.Capture == c {
			return tok, true
		}
	}
	return Token{}, false
}

// Sonarr's SingleEpisodeParserFixture.should_parse_split_episode at the pin.
func TestReadSplitEpisode(t *testing.T) {
	_, rd := mustChoose(t, SetSonarrV4, "Series.Title.S06E01b.Fade.Out.Fade.in.Part.2.1080p.DSNP.WEB-DL.AAC2.0.H.264-FLUX")
	in := rd.Info
	if rd.Title.Value != "Series Title" || !slices.Equal(in.Seasons, []Range{{First: 6, Last: 6, OK: true}}) || in.Episodes != (Range{First: 1, Last: 1, OK: true}) {
		t.Errorf("title %q seasons %+v episodes %+v, want Series Title 6..6 1..1", rd.Title.Value, in.Seasons, in.Episodes)
	}
	if !in.SplitEpisode || in.FullSeason || in.Absolute.OK {
		t.Errorf("split %v full season %v absolute %+v, want split only", in.SplitEpisode, in.FullSeason, in.Absolute)
	}
}

// Sonarr's DailyEpisodeParserFixture.should_parse_daily_episode_with_multiple_parts.
func TestReadDailyPart(t *testing.T) {
	for name, part := range map[string]int{
		"Series.Title.2015.09.07.Part1.720p.HULU.WEBRip.AAC2.0.H.264-Sonarr":  1,
		"Series.Title.2015.09.07.Part2.720p.HULU.WEBRip.AAC2.0.H.264-Sonarr":  2,
		"Series.Title.2015.09.07.Part.1.720p.HULU.WEBRip.AAC2.0.H.264-Sonarr": 1,
		"Series.Title.2015.09.07.Part.2.720p.HULU.WEBRip.AAC2.0.H.264-Sonarr": 2,
	} {
		t.Run(name, func(t *testing.T) {
			_, rd := mustChoose(t, SetSonarrV4, name)
			if rd.Title.Value != "Series Title" || rd.Info.AirDate != "2015-09-07" || rd.Info.DailyPart != part || !rd.Info.Daily {
				t.Errorf("title %q air date %q part %d daily %v, want Series Title 2015-09-07 %d", rd.Title.Value, rd.Info.AirDate, rd.Info.DailyPart, rd.Info.Daily, part)
			}
		})
	}
}

// TestReadDailyDST: a host in a zone whose clocks jumped at midnight on the
// air date still reads it (America/Sao_Paulo, 4 Nov 2018).
func TestReadDailyDST(t *testing.T) {
	zone, err := time.LoadLocation("America/Sao_Paulo")
	if err != nil {
		t.Fatal(err)
	}
	local := time.Local
	time.Local = zone
	t.Cleanup(func() { time.Local = local })
	_, rd := mustChoose(t, SetSonarrV4, "Series.Title.2018.11.04.720p.HDTV.x264-Grp")
	if rd.Info.AirDate != "2018-11-04" {
		t.Errorf("air date %q, want 2018-11-04", rd.Info.AirDate)
	}
}

// TestReadDailyCutoff pins each line's cutoff: an air date up to local today
// plus 1 day reads on v4 (Parser.cs:1216), plus 14 days on v5
// (Parser.cs:1230), and the day after does not; v5 then reads the name as a
// season title.
func TestReadDailyCutoff(t *testing.T) {
	now = func() time.Time { return time.Date(2026, 12, 17, 23, 30, 0, 0, time.Local) }
	t.Cleanup(func() { now = time.Now })
	for _, tc := range []struct {
		date, want string // want: the chosen reading's kind
		set        Set
	}{
		{"2026.12.17", "daily", SetSonarrV4},
		{"2026.12.18", "daily", SetSonarrV4},
		{"2026.12.19", "none", SetSonarrV4},
		{"2026.12.31", "daily", SetSonarrV5},
		{"2027.01.01", "season title", SetSonarrV5},
	} {
		t.Run(tc.set.String()+" "+tc.date, func(t *testing.T) {
			rd, ok := chosen(Read(t.Context(), tc.set, "Series.Title."+tc.date+".720p.HDTV.x264-Grp"))
			kind := "none"
			switch {
			case ok && rd.Info.Daily:
				kind = "daily"
			case ok && rd.Info.SeasonTitle:
				kind = "season title"
			case ok:
				kind = "another reading"
			}
			if kind != tc.want {
				t.Errorf("chosen %s, want %s", kind, tc.want)
			}
		})
	}
}

// TestReadDailyMonths pins v5's daily months (Parser.cs:1178-1216): a month
// name read through ShortMonths, a name day the month lacks throwing
// InvalidDateException, and a month over 12 swapped with the day after an
// ambiguous pair too, which v4 swaps only for a numeric month
// (Parser.cs:1195), so its date throws there.
func TestReadDailyMonths(t *testing.T) {
	for _, tc := range []struct {
		name, date string
		set        Set
	}{
		{"Show 21st Dec 2025 720p", "2025-12-21", SetSonarrV5},
		{"Series Title 13-05-2017 720p HDTV-Grp", "2017-05-13", SetSonarrV5},
		{"Series Title 13-05-2017 720p HDTV-Grp", "", SetSonarrV4},
		{"Show 31st Feb 2025", "", SetSonarrV5},
	} {
		t.Run(tc.set.String()+" "+tc.name, func(t *testing.T) {
			got := Read(t.Context(), tc.set, tc.name)
			rd, ok := chosen(got)
			if date := rd.Info.AirDate; date != tc.date || tc.date != "" && !slices.Equal(rd.Info.Seasons, []Range{{OK: true}}) {
				t.Errorf("air date %q seasons %+v, want %q at season 0 (chosen %v)", date, rd.Info.Seasons, tc.date, ok)
			}
		})
	}
	if _, rd := mustChoose(t, SetSonarrV5, "Show 31st Feb 2025"); rd.Rule != -1 || rd.Title.Value != "Show 31st Feb 2025" {
		t.Errorf("rule %d title %q, want the season title Show 31st Feb 2025", rd.Rule, rd.Title.Value)
	}
}

// TestReadSeasonLists pins how each line reads several seasons: v4 keeps the
// first as written (Parser.cs:1160), v5 the distinct seasons sorted, a pair
// as every season from the first to the last (Parser.cs:1154-1162), adjacent
// seasons as one range; both flag MultiSeason (oracle rows 3142 and 1078 of
// each line).
func TestReadSeasonLists(t *testing.T) {
	for _, tc := range []struct {
		name string
		want []Range
		set  Set
	}{
		{"Show S05 S01 S03", []Range{{First: 5, Last: 5, OK: true}}, SetSonarrV4},
		{"Show S05 S01 S03", []Range{{First: 1, Last: 1, OK: true}, {First: 3, Last: 3, OK: true}, {First: 5, Last: 5, OK: true}}, SetSonarrV5},
		{"Series Title S01 S04 (1080p BluRay x265 HEVC 10bit AAC 5.1 Vyndros)", []Range{{First: 1, Last: 1, OK: true}}, SetSonarrV4},
		{"Series Title S01 S04 (1080p BluRay x265 HEVC 10bit AAC 5.1 Vyndros)", []Range{{First: 1, Last: 4, OK: true}}, SetSonarrV5},
		{"Show S03 S01 S02 S05", []Range{{First: 1, Last: 3, OK: true}, {First: 5, Last: 5, OK: true}}, SetSonarrV5},
	} {
		t.Run(tc.set.String()+" "+tc.name, func(t *testing.T) {
			_, rd := mustChoose(t, tc.set, tc.name)
			if !slices.Equal(rd.Info.Seasons, tc.want) || !rd.Info.MultiSeason || !rd.Info.FullSeason {
				t.Errorf("seasons %+v multi %v full %v, want %+v, multi, full", rd.Info.Seasons, rd.Info.MultiSeason, rd.Info.FullSeason, tc.want)
			}
		})
	}
}

// TestReadSeasonZero pins v5's start at season 0 (Parser.cs:1034, :1248):
// absolute-only anime and a daily name stay at [0]; v5's
// IsPossibleSpecialEpisode reads the first season, so a titleless S00E05 is a
// possible special and a titleless S01E05 is not (oracle rows 5 and 222).
func TestReadSeasonZero(t *testing.T) {
	zero := []Range{{OK: true}}
	_, anime := mustChoose(t, SetSonarrV5, "[Commie]_Some_Anime_Show_-_11_[65F220B4]")
	if !slices.Equal(anime.Info.Seasons, zero) || anime.Info.Absolute != (Range{First: 11, Last: 11, OK: true}) || anime.Info.MiniSeries {
		t.Errorf("anime: seasons %+v absolute %+v mini %v, want [0] 11 and no mini-series", anime.Info.Seasons, anime.Info.Absolute, anime.Info.MiniSeries)
	}
	_, daily := mustChoose(t, SetSonarrV5, "Series Title 2011 04 18 Emma Roberts HDTV XviD BFF")
	if !slices.Equal(daily.Info.Seasons, zero) || daily.Info.AirDate != "2011-04-18" {
		t.Errorf("daily: seasons %+v air date %q, want [0] 2011-04-18", daily.Info.Seasons, daily.Info.AirDate)
	}
	for name, want := range map[string]bool{"S00E05": true, "S01E05": false} {
		if _, rd := mustChoose(t, SetSonarrV5, name); rd.Info.PossibleSpecial != want {
			t.Errorf("%s: possible special %v, want %v", name, rd.Info.PossibleSpecial, want)
		}
	}
}

// TestReadSpecialPack pins v5's no-episode branch (Parser.cs:1125): a special
// capture makes the pack a special, not a full season (oracle row 3208, which
// v4 reads not at all).
func TestReadSpecialPack(t *testing.T) {
	name := "[Grp] Show Ovation [1080p]"
	_, rd := mustChoose(t, SetSonarrV5, name)
	in := rd.Info
	if rd.Title.Value != "Show" || !in.Special || !in.PossibleSpecial || in.FullSeason || in.Episodes.OK || !slices.Equal(in.Seasons, []Range{{OK: true}}) {
		t.Errorf("title %q special %v possible %v full %v episodes %+v seasons %+v, want Show, a special at [0] with no episode", rd.Title.Value, in.Special, in.PossibleSpecial, in.FullSeason, in.Episodes, in.Seasons)
	}
	if got := Read(t.Context(), SetSonarrV4, name); got.Outcome != OutcomeNoReading {
		t.Errorf("v4: outcome %v, want no reading", got.Outcome)
	}
}

// TestReadTitleKey pins CleanSeriesTitle: articles and punctuation dropped,
// lower case, accents removed (Sonarr's NormalizeSeriesTitleFixture shape).
func TestReadTitleKey(t *testing.T) {
	_, rd := mustChoose(t, SetSonarrV4, "The.Séries.and.Title.S01E01.720p.HDTV.x264-Grp")
	if rd.Title.Value != "The Séries and Title" || rd.TitleKey != "theseriestitle" {
		t.Errorf("title %q key %q, want The Séries and Title, theseriestitle", rd.Title.Value, rd.TitleKey)
	}
}

func TestReadSpansGiven(t *testing.T) {
	name := "Series.Title.S06E01b.Fade.Out.Fade.in.Part.2.1080p.DSNP.WEB-DL.AAC2.0.H.264-FLUX"
	_, rd := mustChoose(t, SetSonarrV4, name)
	if rd.Title.Span != (Span{Origin: OriginGiven, Start: 0, End: 12}) {
		t.Errorf("title span %+v, want given [0,12)", rd.Title.Span)
	}
	season, ok := token(rd, CaptureSeason)
	if !ok || season.Raw != "06" || season.Span != (Span{Origin: OriginGiven, Start: 14, End: 16}) ||
		season.Marker != (Span{Origin: OriginGiven, Start: 13, End: 16}) || season.Form != FormSPrefix {
		t.Errorf("season token %+v, want 06 at [14,16), marker S06 [13,16), S prefix", season)
	}
	ep, ok := token(rd, CaptureEpisode)
	if !ok || ep.Raw != "01" || ep.Number != (Number{Int: 1, OK: true}) || ep.Span != (Span{Origin: OriginGiven, Start: 17, End: 19}) ||
		ep.Marker != (Span{Origin: OriginGiven, Start: 16, End: 19}) || ep.Form != FormEPrefix {
		t.Errorf("episode token %+v, want 01 at [17,19), marker E01 [16,19), E prefix", ep)
	}
	if got := name[ep.Span.Start:ep.Span.End]; got != ep.Raw {
		t.Errorf("name[%d:%d] = %q, want %q", ep.Span.Start, ep.Span.End, got, ep.Raw)
	}
}

// TestReadSpansRewritten pins the splice contract on a PreSubstitution
// rebuild: copied runes keep their spans, a capture holding an inserted rune
// has none.
func TestReadSpansRewritten(t *testing.T) {
	name := "[Grp][中文][Show Name S02][05][1080p]"
	got := Read(t.Context(), SetSonarrV4, name)
	if len(got.Readings) == 0 {
		t.Fatalf("no reading: outcome %v", got.Outcome)
	}
	if got.Subgroup.Value != "Grp" || got.Subgroup.Span != (Span{Origin: OriginGiven, Start: 1, End: 4}) {
		t.Errorf("subgroup %+v, want Grp at [1,4)", got.Subgroup)
	}
	found, inserted := false, false
	for _, rd := range got.Readings {
		for _, tok := range rd.Captures {
			if tok.Raw == "05" {
				found = true
				if tok.Span != (Span{Origin: OriginGiven, Start: 29, End: 31}) {
					t.Errorf("rule %d: %v 05 span %+v, want given [29,31)", rd.Line, tok.Capture, tok.Span)
				}
			}
			if strings.Contains(tok.Raw, "S2") {
				inserted = true
				if tok.Span.Origin != OriginRewritten {
					t.Errorf("rule %d: %v %q holds the inserted S, span %+v", rd.Line, tok.Capture, tok.Raw, tok.Span)
				}
			}
		}
	}
	if !found || !inserted {
		t.Errorf("capture of 05 %v, capture holding the inserted S %v; want both", found, inserted)
	}
}

// TestReadReversed: a reversed name reads as Sonarr reads it forward, and
// its multi-rune captures, whose origins run backwards, have no span.
func TestReadReversed(t *testing.T) {
	_, rd := mustChoose(t, SetSonarrV4, "puorG-462x.VTDH.p027.20E10S.wohS")
	if rd.Title.Value != "Show" || !slices.Equal(rd.Info.Seasons, []Range{{First: 1, Last: 1, OK: true}}) || rd.Info.Episodes != (Range{First: 2, Last: 2, OK: true}) {
		t.Errorf("title %q seasons %+v episodes %+v, want Show S1E2", rd.Title.Value, rd.Info.Seasons, rd.Info.Episodes)
	}
	if rd.Title.Span.Origin != OriginRewritten {
		t.Errorf("title span %+v, want rewritten", rd.Title.Span)
	}
}

// TestReadReversedDash: v5's reversed-title check also takes a dash before
// the E of a reversed S01-E02; v4 reads the same name as written.
func TestReadReversedDash(t *testing.T) {
	const name = "puorG-462x.VTDH.20E-10S.wohS"
	_, rd := mustChoose(t, SetSonarrV5, name)
	if rd.Title.Value != "Show" || rd.Title.Span.Origin != OriginRewritten || !slices.Equal(rd.Info.Seasons, []Range{{First: 1, Last: 1, OK: true}}) || rd.Info.Episodes != (Range{First: 2, Last: 2, OK: true}) {
		t.Errorf("v5: title %+v seasons %+v episodes %+v, want a rewritten Show S1E2", rd.Title, rd.Info.Seasons, rd.Info.Episodes)
	}
	if ep, ok := token(rd, CaptureEpisode); !ok || ep.Span.Origin != OriginRewritten || ep.Marker.Origin != OriginRewritten || ep.Form != FormEPrefix {
		t.Errorf("v5: episode %+v, want E02 with no span", ep)
	}
	if _, rd := mustChoose(t, SetSonarrV4, name); rd.Title.Span != (Span{Origin: OriginGiven, Start: 0, End: 5}) {
		t.Errorf("v4: title %+v, want puorG as written", rd.Title)
	}
}

// TestReadKoreanSuffix: v5's Korean broadcast rewrite takes F1RST beside NEXT
// (oracle row "It's a Series Title.E56.190121.720p-NEXT.mp4" with the other
// group): the date goes and S01 and the E come from the rewrite, so their
// markers have no span. v4 rewrites NEXT only and reads E56 as written.
func TestReadKoreanSuffix(t *testing.T) {
	const name = "It's a Series Title.E56.190121.720p-F1RST.mp4"
	_, rd := mustChoose(t, SetSonarrV5, name)
	if rd.Title != (Text{Value: "It's a Series Title", Span: Span{Origin: OriginGiven, Start: 0, End: 19}}) || !slices.Equal(rd.Info.Seasons, []Range{{First: 1, Last: 1, OK: true}}) || rd.Info.Episodes != (Range{First: 56, Last: 56, OK: true}) {
		t.Errorf("v5: title %+v seasons %+v episodes %+v, want It's a Series Title S1E56", rd.Title, rd.Info.Seasons, rd.Info.Episodes)
	}
	if season, ok := token(rd, CaptureSeason); !ok || season.Span.Origin != OriginRewritten {
		t.Errorf("v5: season %+v, want the inserted 01", season)
	}
	if ep, ok := token(rd, CaptureEpisode); !ok || ep.Span != (Span{Origin: OriginGiven, Start: 21, End: 23}) || ep.Marker.Origin != OriginRewritten || ep.Form != FormEPrefix {
		t.Errorf("v5: episode %+v, want 56 at [21,23) behind an inserted E", ep)
	}
	_, rd = mustChoose(t, SetSonarrV4, name)
	if ep, ok := token(rd, CaptureEpisode); !ok || ep.Marker != (Span{Origin: OriginGiven, Start: 20, End: 23}) {
		t.Errorf("v4: episode %+v, want the marker E56 at [20,23)", ep)
	}
}

// TestReadChineseLanguagePacks: v5's two rewrites of a Chinese pack with a
// language bracket, on Sonarr's fixture rows at the v5 commit
// (UnicodeReleaseParserFixture should_parse_full_season_releases and
// should_parse_multi_episode_release). The English title and the numbers are
// copied and keep their spans; an S or E the rewrite writes leaves the
// marker none. v4 has neither rewrite.
func TestReadChineseLanguagePacks(t *testing.T) {
	const pack = "【高清剧集网发布 www.DDHDTV.com】当我飞奔向你[全24集][国语音轨+简繁英字幕].Series.Towards.You.S01.2023.1080p.NF.WEB-DL.H264.DDP2.0-SeeWEB"
	const episodes = "【高清剧集网发布 www.DDHDTV.com】当我飞奔向你[第01-15集][国语配音+中文字幕].Series.Towards.You.S01.2023.2160p.YK.WEB-DL.H265.AAC-BlackTV"
	title := Text{Value: "Series Towards You", Span: Span{Origin: OriginGiven, Start: 101, End: 119}}
	seasons := []Range{{First: 1, Last: 1, OK: true}}
	_, rd := mustChoose(t, SetSonarrV5, pack)
	if rd.Title != title || !slices.Equal(rd.Info.Seasons, seasons) || !rd.Info.FullSeason || rd.Info.Episodes.OK {
		t.Errorf("pack: title %+v seasons %+v full %v episodes %+v, want %+v S1, a full season", rd.Title, rd.Info.Seasons, rd.Info.FullSeason, rd.Info.Episodes, title)
	}
	if season, ok := token(rd, CaptureSeason); !ok || season.Span != (Span{Origin: OriginGiven, Start: 121, End: 123}) || season.Marker.Origin != OriginRewritten {
		t.Errorf("pack: season %+v, want 01 at [121,123) behind an inserted S", season)
	}
	_, rd = mustChoose(t, SetSonarrV5, episodes)
	if rd.Title != title || !slices.Equal(rd.Info.Seasons, seasons) || rd.Info.FullSeason || rd.Info.Episodes != (Range{First: 1, Last: 15, OK: true}) {
		t.Errorf("episodes: title %+v seasons %+v full %v episodes %+v, want %+v S1E1-15", rd.Title, rd.Info.Seasons, rd.Info.FullSeason, rd.Info.Episodes, title)
	}
	first, ok1 := nthToken(rd, CaptureEpisode, 0)
	last, ok2 := nthToken(rd, CaptureEpisode, 1)
	if !ok1 || first.Span != (Span{Origin: OriginGiven, Start: 64, End: 66}) || first.Marker.Origin != OriginRewritten || first.Form != FormEPrefix {
		t.Errorf("episodes: first %+v, want 01 at [64,66) behind an inserted E", first)
	}
	if !ok2 || last.Marker != (Span{Origin: OriginGiven, Start: 67, End: 69}) || last.Form != FormDash {
		t.Errorf("episodes: last %+v, want 15 at [67,69), dash form", last)
	}
	for _, name := range []string{pack, episodes} {
		if got := name[title.Span.Start:title.Span.End]; got != "Series.Towards.You" {
			t.Errorf("name[%d:%d] = %q, want the title as written", title.Span.Start, title.Span.End, got)
		}
		if _, rd := mustChoose(t, SetSonarrV4, name); rd.Title.Value == title.Value {
			t.Errorf("v4 read %q as %q", name, rd.Title.Value)
		}
	}
}

// TestReadYearScreen: v5's YearInTitleRegex passes over a year another one
// follows, so the series year is the ASCII 2024; v4 takes the fullwidth
// ２０２４, which Convert.ToInt32 refuses, and that ends ParseTitle.
func TestReadYearScreen(t *testing.T) {
	const name = "Show ２０２４ 2024 S01E02"
	_, rd := mustChoose(t, SetSonarrV5, name)
	if rd.Title != (Text{Value: "Show ２０２４ 2024", Span: Span{Origin: OriginGiven, Start: 0, End: 22}}) || !slices.Equal(rd.Info.Seasons, []Range{{First: 1, Last: 1, OK: true}}) || rd.Info.Episodes != (Range{First: 2, Last: 2, OK: true}) {
		t.Errorf("v5: title %+v seasons %+v episodes %+v, want Show ２０２４ 2024 S1E2", rd.Title, rd.Info.Seasons, rd.Info.Episodes)
	}
	if got := Read(t.Context(), SetSonarrV4, name); got.Outcome != OutcomeNoReading {
		t.Errorf("v4: outcome %v, want no reading", got.Outcome)
	}
}

// TestReadCompetingRules: rules after the chosen one keep their own decode
// and never change the choice (oracle row "One Piece - 1234": S12E34).
func TestReadCompetingRules(t *testing.T) {
	got, rd := mustChoose(t, SetSonarrV4, "One Piece - 1234 [1080p]")
	if !slices.Equal(rd.Info.Seasons, []Range{{First: 12, Last: 12, OK: true}}) || rd.Info.Episodes != (Range{First: 34, Last: 34, OK: true}) {
		t.Fatalf("chose seasons %+v episodes %+v, want S12E34", rd.Info.Seasons, rd.Info.Episodes)
	}
	later := false
	for _, r := range got.Readings {
		if r.Rule > rd.Rule && r.Accepted && r.Info.Absolute == (Range{First: 1234, Last: 1234, OK: true}) {
			later = true
		}
		if r.Chosen && r.Rule != rd.Rule {
			t.Errorf("rule %d also chosen", r.Rule)
		}
	}
	if !later {
		t.Error("no later accepted reading of absolute 1234")
	}
}

// TestReadExceptionEndsTheChoice: a conversion Sonarr's catch turns into
// "unable to parse" ends the choice (oracle rows "Show ２０２４ S01E01").
func TestReadExceptionEndsTheChoice(t *testing.T) {
	for _, name := range []string{"Show ２０２４ S01E01 1080p", "Show.S01.Part.０２.720p.HDTV-Grp"} {
		t.Run(name, func(t *testing.T) {
			got := Read(t.Context(), SetSonarrV4, name)
			if got.Outcome != OutcomeNoReading {
				t.Fatalf("outcome %v %v, want no reading", got.Outcome, got.Refusal)
			}
			if _, ok := chosen(got); ok {
				t.Error("a reading is chosen")
			}
		})
	}
}

// TestReadInvalidDateEndsTheChoice: an ambiguous date throws
// InvalidDateException, which ends the choice (Parser.cs:1184).
func TestReadInvalidDateEndsTheChoice(t *testing.T) {
	got := Read(t.Context(), SetSonarrV4, "Series Title 04-05-2017 720p HDTV-Grp")
	if _, ok := chosen(got); ok || got.Outcome != OutcomeNoReading {
		t.Errorf("outcome %v, want no reading", got.Outcome)
	}
}

// TestReadQualityPostStep: ParseQuality throws on a version digit .NET
// cannot convert, so an accepted reading is not chosen.
func TestReadQualityPostStep(t *testing.T) {
	got := Read(t.Context(), SetSonarrV4, "Series.Title.S01E01.v٢.720p.HDTV-Grp")
	if len(got.Readings) == 0 || !got.Readings[0].Accepted {
		t.Fatalf("readings %+v, want the first accepted", got.Readings)
	}
	if _, ok := chosen(got); ok || got.Outcome != OutcomeNoReading {
		t.Errorf("outcome %v, want no reading", got.Outcome)
	}
}

func TestReadRefusals(t *testing.T) {
	canceled, cancel := context.WithCancel(t.Context())
	cancel()
	for _, tc := range []struct {
		name string
		ctx  context.Context
		in   string
		want ReadReason
	}{
		{"length", t.Context(), strings.Repeat("a", MaxNameLen+1), ReasonLength},
		{"utf8", t.Context(), "Show.S01E01\xff", ReasonUTF8},
		{"rune", t.Context(), "Show K S01E02 720p", ReasonRune},
		{"rune after .NET 6", t.Context(), "Show\u1C89S01E05-06 1080p", ReasonRune},
		{"canceled", canceled, "Show.S01E01.720p", ReasonCanceled},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := Read(tc.ctx, SetSonarrV4, tc.in)
			if got.Outcome != OutcomeRefused || got.Refusal != tc.want || got.Readings != nil {
				t.Errorf("outcome %v %v readings %d, want refused %v with none", got.Outcome, got.Refusal, len(got.Readings), tc.want)
			}
		})
	}
}

// TestBudget runs in synctest's bubble, where time moves only by a sleep:
// work that ends past the set budget is refused for it on both entry points,
// with no engine call made, work that ends at the budget is not, and an
// engine call after the budget ends is never started.
func TestBudget(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		past := &fakePort{work: func() { time.Sleep(2 * time.Nanosecond) }}
		if got := readSet(t.Context(), SetSonarrV4, past, "Show", time.Nanosecond); got.Outcome != OutcomeRefused || got.Refusal != ReasonBudget {
			t.Errorf("Read past the budget: outcome %v %v, want refused for budget", got.Outcome, got.Refusal)
		}
		if _, err := titleKeyOf(t.Context(), past, "Show", time.Nanosecond); !isRefusal(err, ReasonBudget) {
			t.Errorf("TitleKey past the budget: %v, want a refusal for budget", err)
		}
		at := &fakePort{work: func() { time.Sleep(time.Nanosecond) }}
		if got := readSet(t.Context(), SetSonarrV4, at, "Show", time.Nanosecond); got.Outcome != OutcomeRead {
			t.Errorf("Read at the budget: outcome %v %v, want read", got.Outcome, got.Refusal)
		}
		if key, err := titleKeyOf(t.Context(), at, "Show", time.Nanosecond); key != "key" || err != nil {
			t.Errorf("TitleKey at the budget: %q, %v; want the key", key, err)
		}
		c := newClock(t.Context(), time.Nanosecond)
		time.Sleep(2 * time.Nanosecond)
		if _, err := c.matches(nil, newText("Show")); !errors.Is(err, errBudget) {
			t.Errorf("an engine call after the budget: %v, want errBudget", err)
		}
	})
}

// TestMatchTimeout runs one engine call past its match timeout with no set
// budget: the clock reports it as the budget.
func TestMatchTimeout(t *testing.T) {
	re, err := compile(&pattern{expr: `^(a+)+$`}, time.Millisecond)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := newClock(t.Context(), 0).matches(re, newText(strings.Repeat("a", 40)+"!")); !errors.Is(err, errBudget) {
		t.Errorf("err %v, want errBudget", err)
	}
}

// TestReadAbsentSpans: a name with no subgroup or hash has none, apart from
// an empty capture.
func TestReadAbsentSpans(t *testing.T) {
	got, rd := mustChoose(t, SetSonarrV4, "Show.Name.S01E01.720p.HDTV.x264-Grp")
	none := Span{Origin: OriginNone}
	for what, sp := range map[string]Span{
		"set subgroup": got.Subgroup.Span, "crc": got.CRC.Span,
		"subgroup": rd.Info.Subgroup.Span, "hash": rd.Info.ReleaseHash.Span,
	} {
		if sp != none {
			t.Errorf("%s span %+v, want none", what, sp)
		}
	}
}

// TestReadEmptyTitle: a title group that did not match has no span; one that
// matched nothing, or that the decode trims to nothing, has an empty span at
// its place in the name.
func TestReadEmptyTitle(t *testing.T) {
	for _, tc := range []struct {
		name string
		line int
		want Span
	}{
		{"S03E01.S03E02.720p.HDTV.X264-DIMENSION", 75, Span{Origin: OriginNone}},
		{"S01E05", 291, Span{Origin: OriginGiven}},
		{" - S01E05 - 720p", 223, Span{Origin: OriginGiven, Start: 1, End: 1}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			for _, rd := range Read(t.Context(), SetSonarrV4, tc.name).Readings {
				if rd.Line == tc.line {
					if rd.Title.Value != "" || rd.Title.Span != tc.want {
						t.Errorf("title %+v, want empty with span %+v", rd.Title, tc.want)
					}
					return
				}
			}
			t.Errorf("no reading from rule line %d", tc.line)
		})
	}
}

// TestReadWordMarkers pins the marker of a number the rules read after a
// word, from Sonarr's MiniSeriesEpisodeParserFixture and oracle rows.
func TestReadWordMarkers(t *testing.T) {
	for _, tc := range []struct {
		name, marker string
		capture      Capture
	}{
		{"The.Big.Series.Leader.Part.2.DSR.XviD-SYS", "Part.2", CaptureEpisode},
		{"Series and Show 2012 Part 1 REPACK 720p HDTV x264 2HD", "Part 1", CaptureEpisode},
		{"Series.Name.Part.One.720p.HDTV.x264-Grp", "Part.One", CaptureEpisode},
		{"The.Series.S07.Vol.1.1080p.NF.WEBRip.DD5.1.x264-NTb", "Vol.1", CaptureSeasonPart},
		{"13 Series Se.1 afl.2-3-4 [VTM]", "Se.1", CaptureSeason},
		{"13 Series Se.1 afl.2-3-4 [VTM]", "afl.2", CaptureEpisode},
		{"Series Title - Temporada 1 [HDTV 720p][Cap.101][AC3 5.1 Castellano][www.pctnew.ORG]", "Cap.1", CaptureSeason},
		{"Series / S1E1-10 of 10 [2023, HEVC, HDR10, Dolby Vision, WEB-DL 2160p] [Hybrid] 3 XX + Original", "of 10", CaptureEpisodeCount},
	} {
		t.Run(tc.marker, func(t *testing.T) {
			at := strings.Index(tc.name, tc.marker)
			want := Span{Origin: OriginGiven, Start: at, End: at + len(tc.marker)}
			for _, rd := range Read(t.Context(), SetSonarrV4, tc.name).Readings {
				for _, tok := range rd.Captures {
					if tok.Capture == tc.capture && tok.Marker == want {
						if tok.Form != FormWord {
							t.Errorf("form %v, want word", tok.Form)
						}
						return
					}
				}
			}
			t.Errorf("no capture with marker %q at %+v", tc.marker, want)
		})
	}
}

func TestReadUnknownSet(t *testing.T) {
	if got := Read(t.Context(), Set(0), "Show.S01E01"); got.Outcome != 0 || got.Readings != nil {
		t.Errorf("got %+v, want the zero SetReading", got)
	}
}

// markerPin is one number's marker and form on one report rule's reading of
// a name, as the rule's slots in testdata/markers.txt read them.
type markerPin struct {
	name, marker string
	line         int // the rule's donor line
	capture      Capture
	nth          int // the capture's occurrence among the reading's captures of its kind
	at           int // the marker's byte offset in name
	form         Form
}

// markerPinsV4 and markerPinsV5: names are oracle rows (S01.E.01, 01 ~ 12,
// afl.3 en 4), span seeds, or follow the rule they pin. TestMarkerSites holds
// every site of a marked rule to a pin it decides, so a rule that loses a
// slot fails TestReadMarkers. markerPinsV5 pins the v5 rules v4 lacks.
var markerPinsV4 = []markerPin{
	{"2x04x05.720p.BluRay-FUTV", "2x04", 83, CaptureEpisode, 0, 0, FormX},
	{"2x04x05.720p.BluRay-FUTV", "x05", 83, CaptureEpisode, 1, 4, FormX},
	{"Show.1x05x06.720p.HDTV-Grp", "1x05", 223, CaptureEpisode, 0, 5, FormX},
	{"Show.1x05x06.720p.HDTV-Grp", "x06", 223, CaptureEpisode, 1, 9, FormX},
	{"Show.1xx05.720p.HDTV-Grp", "1xx05", 223, CaptureEpisode, 0, 5, FormX},
	{"Show.S01xE05.720p.HDTV-Grp", "xE05", 223, CaptureEpisode, 0, 8, FormEPrefix},
	{"Show.S02EE05.720p.HDTV-Grp", "EE05", 223, CaptureEpisode, 0, 8, FormEPrefix},
	{"Series.Title.S01.E.01.English.AC3.DL.1080p.BluRay-Sonarr", "S01", 303, CaptureSeason, 0, 13, FormSPrefix},
	{"Series.Title.S01.E.01.English.AC3.DL.1080p.BluRay-Sonarr", "E.01", 303, CaptureEpisode, 0, 17, FormEPrefix},
	{"Show.S01E05-E06.720p.HDTV-Grp", "E06", 223, CaptureEpisode, 1, 12, FormEPrefix},
	{"Show.S01E05-06.720p.HDTV-Grp", "06", 215, CaptureEpisode, 1, 12, FormDash},
	{"Show (S01E05) 720p", "S01", 287, CaptureSeason, 0, 6, FormSPrefix},
	{"[REQ] S01E05 720p HDTV x264-Grp", "S01", 223, CaptureSeason, 0, 6, FormSPrefix},
	{"[Grp] Show - 01 ~ 12 [1080p]", "01", 119, CaptureAbsolute, 0, 13, FormDash},
	{"[Grp] Show - 01 ~ 12 [1080p]", "~ 12", 119, CaptureAbsolute, 1, 16, FormTilde},
	{"[Grp] The Part - 05 [1080p]", "05", 127, CaptureAbsolute, 0, 17, FormDash},
	{"[Grp] Show #05 [1080p]", "#05", 151, CaptureAbsolute, 0, 11, FormHash},
	{"Show [01-02] [1080p] [ABCDEF12]", "[01", 438, CaptureAbsolute, 0, 5, FormBracket},
	{"Show [01-02] [1080p] [ABCDEF12]", "02", 438, CaptureAbsolute, 1, 9, FormDash},
	{"Show.Name.Part:2.720p.HDTV.x264-Grp", "Part:2", 267, CaptureEpisode, 0, 10, FormWord},
	{"Show Name Episode . 12 720p", "Episode . 12", 426, CaptureAbsolute, 0, 10, FormWord},
	{"The Series (2020).2024-04-05.12.34.56", "2020", 67, CaptureTitleYear, 0, 12, FormBare},
	{"The Series (2020).2024-04-05.12.34.56", "2024", 67, CaptureAirYear, 0, 18, FormBare},
	{"Show.2024.04.05.BonusS02E03", "S02", 203, CaptureSeason, 0, 21, FormSPrefix},
	{"Show.2024.04.05.BonusS02E03", "E03", 203, CaptureEpisode, 0, 24, FormEPrefix},
	{"Show.Name.Part#2.720p.HDTV.x264-Grp", "Part#2", 267, CaptureEpisode, 0, 10, FormWord}, // \W takes the #
	{"Show / S1#05 [Group]", "05", 211, CaptureEpisode, 0, 10, FormBare},                    // \W takes the #
	{"Show / (S1[ 05) [Group]", "05", 211, CaptureEpisode, 0, 12, FormBare},
	{"Show / S1-05 [Group]", "05", 211, CaptureEpisode, 0, 10, FormBare}, // \W takes the -, which no slot writes
	{"Show / S1#05-06 of 10 [Group]", "06", 211, CaptureEpisode, 1, 13, FormDash},
	{"Show / S1#05-06 of 10 [Group]", "of 10", 211, CaptureEpisodeCount, 0, 16, FormWord},
	{"Show (S1#05) / Other (S2E01)", "05", 299, CaptureEpisode, 0, 9, FormBare},
	{"Series T Se.3 afl.3 en 4", "Se.3", 402, CaptureSeason, 0, 9, FormWord},
	{"Series T Se.3 afl.3 en 4", "afl.3", 402, CaptureEpisode, 0, 14, FormWord},
	{"Series T Se.3 afl.3 en 4", "4", 402, CaptureEpisode, 1, 23, FormDash},
	{"Show.S01ex05", "ex05", 223, CaptureEpisode, 0, 8, FormX},
	{"Show.S01e.x05", "e.x05", 223, CaptureEpisode, 0, 8, FormX}, // the last letter run decides
	{"Show.Episode.7", "Episode.7", 333, CaptureAbsolute, 0, 5, FormWord},
	{"Show.S01EE05.720p", "EE05", 223, CaptureEpisode, 0, 8, FormEPrefix},
	{"Show.S01xE05.720p", "xE05", 223, CaptureEpisode, 0, 8, FormEPrefix},
	{"Show.S01x05.720p.HDTV-Grp", "x05", 223, CaptureEpisode, 0, 8, FormX},
	{"Show.Name.S01e01-e02.720p", "e02", 223, CaptureEpisode, 1, 17, FormEPrefix},
	{"Show [HDTV][Cap.101-102]", "Cap.1", 357, CaptureSeason, 0, 12, FormWord},
	{"Show [HDTV][Cap.101-102]", "1", 357, CaptureSeason, 1, 20, FormDash},
	{"Show.1x12345", "1", 311, CaptureSeason, 0, 5, FormBare},
	{"Show.1x12345", "1x12345", 311, CaptureEpisode, 0, 5, FormX},
	{"Show.S01.P02.720p", "P02", 243, CaptureSeasonPart, 0, 9, FormOther},
	{"Show Complete Series S01-03 720p", "03", 239, CaptureSeason, 1, 25, FormDash},
	{"Show Complete Series S01-S03", "S03", 239, CaptureSeason, 1, 25, FormSPrefix},
	{"[Grp] Show - 01-02 [ABCDEF12]", "02", 131, CaptureAbsolute, 1, 16, FormDash},
	{"Show.Part.One.HDTV", "Part.One", 271, CaptureEpisode, 0, 5, FormWord},
	{"Show [Season 2]", "Season 2", 454, CaptureSeason, 0, 6, FormWord},
	{"Show #123 720p", "123", 446, CaptureAbsolute, 0, 6, FormBare},    // \W takes the #, which no slot writes
	{"Show [01x05] [Group]", "01", 325, CaptureSeason, 0, 6, FormBare}, // the [ encloses the pair
	{"Show [01x05] [Group]", "01x05", 325, CaptureEpisode, 0, 6, FormX},
	{"Show [S01x05] [Group]", "S01", 325, CaptureSeason, 0, 6, FormSPrefix},
	{"Show [S01x05] [Group]", "x05", 325, CaptureEpisode, 0, 9, FormX},
	{"S03E01.S03E02.720p.HDTV.X264-DIMENSION", "E02", 75, CaptureEpisode, 1, 10, FormEPrefix},
	{"1x01 1x02 Show", "1x02", 79, CaptureEpisode, 1, 5, FormX},
	{"Series.Title.S06E01b.Fade.Out.Fade.in.Part.2.1080p.DSNP.WEB-DL.AAC2.0.H.264-FLUX", "E01", 87, CaptureEpisode, 0, 16, FormEPrefix},
	{"S07E23 .avi", "E23", 91, CaptureEpisode, 0, 3, FormEPrefix},
	{"[Kaleido-subs] Animation - 12 (S01E12) - (WEB 1080p HEVC x265 10-bit E-AC3 2.0) [1ADD8F6D]", "12", 95, CaptureAbsolute, 0, 27, FormDash},
	{"[Dae-P9] Anime Series - 05 - S01E05 - Marrying by Contesting (BD 1080p HEVC FLAC AAC) [Dual Audio] [5BCD56B8]", "05", 99, CaptureAbsolute, 0, 24, FormDash},
	{"[scnzbefnet][509103] 2.Developers.Series.S03E18.720p.HDTV.X264-DIMENSION", "E18", 103, CaptureEpisode, 0, 44, FormEPrefix},
	{"[MGS] - Series Title - Episode 02v2 - [D8B6C90D]", "Episode 02", 107, CaptureAbsolute, 0, 23, FormWord},
	{"[K-F] Some Anime Show 214 10x14", "10x14", 111, CaptureEpisode, 0, 26, FormX},
	{"[K-F] Some Anime Show S10E14 214", "E14", 115, CaptureEpisode, 0, 25, FormEPrefix},
	{"[DameDesuYo] Another Anime With Special Naming (Season 2) - 33 (1280x720 10bit EAC3) [42A12A76].mkv", "Season 2", 123, CaptureSeason, 0, 48, FormWord},
	{"[Vivid] Some Anime Show S01 [Web][MKV][h264 10-bit][1080p][AAC 2.0]", "S01", 135, CaptureSeason, 0, 24, FormSPrefix},
	{"[Judas] Some Anime Show 091-123 [1080p][HEVC x265 10bit][Dual-Audio][Multi-Subs]", "123", 139, CaptureAbsolute, 1, 28, FormDash},
	{"【Grp】 Show - 05 【1080p】", "05", 143, CaptureAbsolute, 0, 17, FormDash},
	{"[HorribleSubs] Some Anime Show 01 - 119 [1080p] [Batch]", "119", 147, CaptureAbsolute, 1, 36, FormDash},
	{"Series.S03E01.S03E02.720p.HDTV.X264-DIMENSION", "E02", 155, CaptureEpisode, 1, 17, FormEPrefix},
	{"Series.Title.2x04.2x05.720p.BluRay-FUTV", "2x05", 159, CaptureEpisode, 1, 18, FormX},
	{"Series Title S01E11.5 [SP]-The Poppies Bloom Red on the Battlefield", "E11", 163, CaptureEpisode, 0, 16, FormEPrefix},
	{"Anime Title - S01E01 - (BD 1080p HEVC FLAC) [Dual Audio] [Group]", "E01", 167, CaptureEpisode, 0, 17, FormEPrefix},
	{"Series Title (2010) - S01E01-02 (001-002) - Episode Title (1) HDTV-720p v2 [RlsGrp]", "002", 171, CaptureAbsolute, 1, 37, FormDash},
	{"The Shadow Series S01 E01-08 WebRip Dual Audio [Hindi 5.1] 720p x264 AAC ESub", "08", 175, CaptureEpisode, 1, 26, FormDash},
	{"Series Title Episode 56 [VOSTFR V2][720p][AAC]-Mystic Z-Team", "Episode 56", 179, CaptureAbsolute, 0, 13, FormWord},
	{"Show - 101.5 [Grp]", "101.5", 183, CaptureAbsolute, 0, 7, FormDash},
	{"Anime Title the Final - 09 (2021) [SubsPlease] [WEBRip] [HD 1080p]", "09", 187, CaptureAbsolute, 0, 24, FormDash},
	{"Series Title - 010 (720p) [27AAA0A0].mkv", "010", 191, CaptureAbsolute, 0, 15, FormDash},
	{"Some Show - 001 [6AFFEF6B]", "001", 195, CaptureAbsolute, 0, 12, FormDash},
	{"Judge Developer 2016 02 25 S20E142", "E142", 199, CaptureEpisode, 0, 30, FormEPrefix},
	{"The.Name.of.the.Series.S01E05-6.PL.1080p.WEBRip.x264-666", "6", 219, CaptureEpisode, 1, 30, FormDash},
	{"Series Week S2009E09 [SDTV].avi", "S2009", 227, CaptureSeason, 0, 12, FormSPrefix},
	{"Show 2016x05 1080p", "2016x05", 231, CaptureEpisode, 0, 5, FormX},
	{"Show.S01.05", "S01", 235, CaptureSeason, 0, 5, FormSPrefix},
	{"[Cheetah-Raws] Super Long Anime - 1000 (YTV 1280x720 x264 AAC)", "1000", 247, CaptureAbsolute, 0, 34, FormDash},
	{"Anime Title - 1004 [Grp]", "1004", 251, CaptureAbsolute, 0, 14, FormDash},
	{"Show.Name.2016.E05.720p", "E05", 255, CaptureEpisode, 0, 15, FormEPrefix},
	{"Series.Title.E07-E08.180612.1080p-NEXT", "E08", 259, CaptureEpisode, 1, 17, FormEPrefix},
	{"Series.Title.2015.09.07.Part.2.720p.HULU.WEBRip.AAC2.0.H.264-Sonarr", "Part.2", 263, CapturePart, 0, 24, FormWord},
	{"Series Title Season 01 Episode 05-06 720p", "Episode 05", 279, CaptureEpisode, 0, 23, FormWord},
	{"Series Title [S01E05] Episode Title", "E05", 283, CaptureEpisode, 0, 17, FormEPrefix},
	{"grp-zoos01e11e12-1080p", "e12", 291, CaptureEpisode, 1, 13, FormEPrefix},
	{"Series Title.S6.E1.E2.Episode Name.1080p.WEB-DL", "E2", 295, CaptureEpisode, 1, 19, FormEPrefix},
	{"Show (S1#05) / Other (S2E01)", "S1", 299, CaptureSeason, 0, 6, FormSPrefix},
	{"Series.S010E16.720p.HDTV.X264-DIMENSION", "S010", 307, CaptureSeason, 0, 7, FormSPrefix},
	{"The Series And The Code - S42 Ep10718 - Ep10722", "Ep10722", 315, CaptureEpisode, 1, 40, FormEPrefix},
	{"Show - S01 - E02 [1080p]", "E02", 319, CaptureEpisode, 0, 13, FormEPrefix},
	{"Series Title S03 - EP14 VOSTFR [1080p] [HardSub] Yass'Kun", "EP14", 329, CaptureAbsolute, 0, 19, FormEPrefix},
	{"[Grp] Show [05.5]", "[05.5", 337, CaptureAbsolute, 0, 11, FormBracket},
	{"221205 ABC123 17研究所！ #17.ts", "#17", 341, CaptureEpisode, 0, 29, FormHash},
	{"Series.Title.S01.2019.720p_Eng-Spa(Latino)_MovieClubMx", "S01", 345, CaptureSeason, 0, 13, FormSPrefix},
	{"Title.the.Series.S02.Special-Inside.Chesters.Mill.HDTV.x264-BAJSKORV", "S02", 349, CaptureSeason, 0, 17, FormSPrefix},
	{"Death.Series.2017.German.DD51.DL.1080p.NetflixHD.x264-TVS", "Series.2017", 353, CaptureSeason, 0, 6, FormWord},
	{"S01E0000", "E0000", 366, CaptureEpisode, 0, 3, FormEPrefix},
	{"Shortland.Series.S22E5363-E5366.HDTV.x264-FiHTV", "E5366", 371, CaptureEpisode, 1, 26, FormEPrefix},
	{"SeriesTitle.E1135.Lasst.den.Mond.am.Himmel.stehen.GERMAN.1080p.WEBRip.x264-Group", "E1135", 394, CaptureAbsolute, 0, 12, FormEPrefix},
	{"series title 7x4 audio latino", "7x4", 406, CaptureEpisode, 0, 13, FormX},
	{"Season.1.05.720p.HDTV", "Season.1", 410, CaptureSeason, 0, 0, FormWord},
	{"11-02 The Series Reaction (HD).m4v", "02", 414, CaptureEpisode, 0, 3, FormDash},
	{"Michiko and Hatchin EP01-12 [1080p]", "12", 418, CaptureAbsolute, 1, 25, FormDash},
	{"Some_Anime_Show_e66_time_is_money_part_one_marking_time", "e66", 422, CaptureAbsolute, 0, 16, FormEPrefix},
	{"Some Anime Show 1-13 (English Dub) [720p]", "13", 430, CaptureAbsolute, 1, 18, FormDash},
	{"Series Title Kai Episodio 13 Audio Latino", "Episodio 13", 434, CaptureAbsolute, 0, 17, FormWord},
	{"Some Anime Show - 031 - The Resolution to Kill [Lunar].avi", "031", 442, CaptureAbsolute, 0, 18, FormDash},
	{"Show - 123 720p", "123", 446, CaptureAbsolute, 0, 7, FormDash},
	{"1x1", "1x1", 458, CaptureEpisode, 0, 0, FormX},
	{"S00E96, S00E100", "S00", 75, CaptureSeason, 0, 0, FormSPrefix},
	{"S01E01-13", "S01", 83, CaptureSeason, 0, 0, FormSPrefix},
	{"Series.Title.S06E01b.Fade.Out.Fade.in.Part.2.1080p.DSNP.WEB-DL.AAC2.0.H.264-FLUX", "S06", 87, CaptureSeason, 0, 13, FormSPrefix},
	{"S01E04", "S01", 91, CaptureSeason, 0, 0, FormSPrefix},
	{"[sam] Anime - 15.5 (S00E01) [BD 1080p FLAC] [3E8D676D]", "S00", 95, CaptureSeason, 0, 20, FormSPrefix},
	{"[sam] Anime - 15.5 (S00E01) [BD 1080p FLAC] [3E8D676D]", "E01", 95, CaptureEpisode, 0, 23, FormEPrefix},
	{"[Dae-P9] Anime Series - 05 - S01E05 - Marrying by Contesting (BD 1080p HEVC FLAC AAC) [Dual Audio] [5BCD56B8]", "S01", 99, CaptureSeason, 0, 29, FormSPrefix},
	{"[Dae-P9] Anime Series - 05 - S01E05 - Marrying by Contesting (BD 1080p HEVC FLAC AAC) [Dual Audio] [5BCD56B8]", "E05", 99, CaptureEpisode, 0, 32, FormEPrefix},
	{"[Grp] Show S01E07 [1080p]", "S01", 103, CaptureSeason, 0, 11, FormSPrefix},
	{"[Dae-P9] Anime Series - 05 - S01E05 - Marrying by Contesting (BD 1080p HEVC FLAC AAC) [Dual Audio] [5BCD56B8]", "05", 111, CaptureAbsolute, 0, 24, FormDash},
	{"[Dae-P9] Anime Series - 05 - S01E05 - Marrying by Contesting (BD 1080p HEVC FLAC AAC) [Dual Audio] [5BCD56B8]", "S01", 111, CaptureSeason, 0, 29, FormSPrefix},
	{"[K-F] Series Title S10E14 214", "S10", 115, CaptureSeason, 0, 19, FormSPrefix},
	{"[MTBB] Series Title - S02E02 - 027 - Episode Title [WEBDL-1080p v2][x264][AAC]", "027", 115, CaptureAbsolute, 0, 31, FormDash},
	{"[DameDesuYo] Another Anime With Special Naming (Season 2) - 33 (1280x720 10bit EAC3) [42A12A76].mkv", "33", 123, CaptureAbsolute, 0, 60, FormDash},
	{"S00E07, S00E12-E13, S00E15", "S00", 155, CaptureSeason, 0, 8, FormSPrefix},
	{"Series Title S01E11.5 [SP]-The Poppies Bloom Red on the Battlefield", "S01", 163, CaptureSeason, 0, 13, FormSPrefix},
	{"S S00E04 [G]", "S00", 167, CaptureSeason, 0, 2, FormSPrefix},
	{"[MTBB] Series Title - S02E02 - 027 - Episode Title [WEBDL-1080p v2][x264][AAC]", "S02", 171, CaptureSeason, 0, 22, FormSPrefix},
	{"[MTBB] Series Title - S02E02 - 027 - Episode Title [WEBDL-1080p v2][x264][AAC]", "E02", 171, CaptureEpisode, 0, 25, FormEPrefix},
	{"Show - S01E01-13 [G]", "S01", 175, CaptureSeason, 0, 7, FormSPrefix},
	{"Show - S01E01-13 [G]", "E01", 175, CaptureEpisode, 0, 10, FormEPrefix},
	{"Judge Developer 2016 02 25 S20E142", "S20", 199, CaptureSeason, 0, 27, FormSPrefix},
	{"Show / S1#05 [Group]", "S1", 211, CaptureSeason, 0, 7, FormSPrefix},
	{"Alias A / Alias B / S01E01-02 of 02 (WEB-DL)", "E01", 211, CaptureEpisode, 0, 23, FormEPrefix},
	{"Show - S01E01-13 [G]", "S01", 215, CaptureSeason, 0, 7, FormSPrefix},
	{"Show - S01E01-13 [G]", "E01", 215, CaptureEpisode, 0, 10, FormEPrefix},
	{"Show - S01E01-13 [G]", "S01", 219, CaptureSeason, 0, 7, FormSPrefix},
	{"Show - S01E01-13 [G]", "E01", 219, CaptureEpisode, 0, 10, FormEPrefix},
	{"x S2016E07", "E07", 227, CaptureEpisode, 0, 7, FormEPrefix},
	{"Series Week S2009E09E10 [SDTV].avi", "E10", 227, CaptureEpisode, 1, 20, FormEPrefix},
	{"Show 2016x05x06 1080p", "x06", 231, CaptureEpisode, 1, 12, FormX},
	{"6662 S1-S4", "S1", 239, CaptureSeason, 0, 5, FormSPrefix},
	{"Show S01 Vol 2", "S01", 243, CaptureSeason, 0, 5, FormSPrefix},
	{"Show S01.E01-E02 1080p", "E01", 259, CaptureEpisode, 0, 9, FormEPrefix},
	{"Show.Season.1.Episode.2.1080p", "Season.1", 279, CaptureSeason, 0, 5, FormWord},
	{"Show [S01E01][1080p].mkv", "S01", 283, CaptureSeason, 0, 6, FormSPrefix},
	{"Show (S01E05) 720p", "E05", 287, CaptureEpisode, 0, 9, FormEPrefix},
	{"S01E04", "S01", 291, CaptureSeason, 0, 0, FormSPrefix},
	{"x S01E05", "S01", 295, CaptureSeason, 0, 2, FormSPrefix},
	{"Босх: Спадок (S2E1) / Series: Legacy (S2E1) (2023) WEB-DL 1080p Ukr/Eng | sub Eng", "E1", 299, CaptureEpisode, 0, 26, FormEPrefix},
	{"Босх: Спадок (S2E1-4) / Series: Legacy (S2E1-4) (2023) WEB-DL 1080p Ukr/Eng | sub Eng", "4", 299, CaptureEpisode, 1, 29, FormDash},
	{"Series.S010E16.720p.HDTV.X264-DIMENSION", "E16", 307, CaptureEpisode, 0, 11, FormEPrefix},
	{"The Series And the Show - S41 E10478 - 2014-08-15", "S41", 311, CaptureSeason, 0, 26, FormSPrefix},
	{"The Series And The Code - S42 Ep10718 - Ep10722", "S42", 315, CaptureSeason, 0, 26, FormSPrefix},
	{"[Grp] Show S01 - E02", "S01", 319, CaptureSeason, 0, 11, FormSPrefix},
	{"Show - [01x02x03] [1080p]", "x03", 325, CaptureEpisode, 1, 13, FormX},
	{"221208 ABC123 Series Title Season 39 ep11.mp4", "Season 39", 341, CaptureSeason, 0, 27, FormWord},
	{"S0E0000", "S0", 366, CaptureSeason, 0, 0, FormSPrefix},
	{"Show S01E1234 [1080p]", "S01", 371, CaptureSeason, 0, 5, FormSPrefix},
	{"Show S2E3", "S2", 406, CaptureSeason, 0, 5, FormSPrefix},
	{"Season.1-05.720p.HDTV", "05", 410, CaptureEpisode, 0, 9, FormDash},
	{"Show EP01-12", "EP01", 418, CaptureAbsolute, 0, 5, FormEPrefix},
	{"S1E1", "S1", 458, CaptureSeason, 0, 0, FormSPrefix},
}

var markerPinsV5 = []markerPin{
	{"[sam] Anime - 15.5 (S00E01) [BD 1080p FLAC] [3E8D676D]", "15.5", 57, CaptureAbsolute, 0, 14, FormDash},
	{"[sam] Anime - 15.5 (S00E01) [BD 1080p FLAC] [3E8D676D]", "S00", 57, CaptureSeason, 0, 20, FormSPrefix},
	{"[sam] Anime - 15.5 (S00E01) [BD 1080p FLAC] [3E8D676D]", "E01", 57, CaptureEpisode, 0, 23, FormEPrefix},
	{"[Dae-P9] Anime Series - 05 - S01E05 - Marrying by Contesting (BD 1080p HEVC FLAC AAC) [Dual Audio] [5BCD56B8]", "05", 61, CaptureAbsolute, 0, 24, FormDash},
	{"[Dae-P9] Anime Series - 05 - S01E05 - Marrying by Contesting (BD 1080p HEVC FLAC AAC) [Dual Audio] [5BCD56B8]", "S01", 61, CaptureSeason, 0, 29, FormSPrefix},
	{"[Dae-P9] Anime Series - 05 - S01E05 - Marrying by Contesting (BD 1080p HEVC FLAC AAC) [Dual Audio] [5BCD56B8]", "E05", 61, CaptureEpisode, 0, 32, FormEPrefix},
	{"[Grp] Show S01E07 [1080p]", "S01", 65, CaptureSeason, 0, 11, FormSPrefix},
	{"[Grp] Show S01E07 [1080p]", "E07", 65, CaptureEpisode, 0, 14, FormEPrefix},
	{"[MGS] - Series Title - Episode 02v2 - [D8B6C90D]", "Episode 02", 69, CaptureAbsolute, 0, 23, FormWord},
	{"[Dae-P9] Anime Series - 05 - S01E05 - Marrying by Contesting (BD 1080p HEVC FLAC AAC) [Dual Audio] [5BCD56B8]", "05", 73, CaptureAbsolute, 0, 24, FormDash},
	{"[Dae-P9] Anime Series - 05 - S01E05 - Marrying by Contesting (BD 1080p HEVC FLAC AAC) [Dual Audio] [5BCD56B8]", "S01", 73, CaptureSeason, 0, 29, FormSPrefix},
	{"[K-F] Series Title 214 10x14", "10x14", 73, CaptureEpisode, 0, 23, FormX},
	{"[Grp] Show S01 E02 E03 [1080p]", "S01", 77, CaptureSeason, 0, 11, FormSPrefix},
	{"[Grp] Show S01 E02 E03 [1080p]", "E02", 77, CaptureEpisode, 0, 15, FormEPrefix},
	{"[RlsGrp] Series Title (2010) - S01E01-02 - 001-002 - Episode Title HDTV-720p v2", "001", 77, CaptureAbsolute, 0, 43, FormDash},
	{"[K-F] Series Title S10E14 214", "S10", 81, CaptureSeason, 0, 19, FormSPrefix},
	{"[K-F] Series Title 10x14 214", "10x14", 81, CaptureEpisode, 0, 19, FormX},
	{"[MTBB] Series Title - S02E02 - 027 - Episode Title [WEBDL-1080p v2][x264][AAC]", "027", 81, CaptureAbsolute, 0, 31, FormDash},
	{"[Grp] Show - 01~13 [1080p]", "01", 85, CaptureAbsolute, 0, 13, FormDash},
	{"[Grp] Show - 01~13 [1080p]", "~13", 85, CaptureAbsolute, 1, 15, FormTilde},
	{"[DameDesuYo] Another Anime With Special Naming (Season 2) - 33 (1280x720 10bit EAC3) [42A12A76].mkv", "Season 2", 89, CaptureSeason, 0, 48, FormWord},
	{"[DameDesuYo] Another Anime With Special Naming (Season 2) - 33 (1280x720 10bit EAC3) [42A12A76].mkv", "33", 89, CaptureAbsolute, 0, 60, FormDash},
	{"[G] Show - 01.mkv", "01", 93, CaptureAbsolute, 0, 11, FormDash},
	{"[Grp] Show S01-S03 [1080p]", "S01", 97, CaptureSeason, 0, 11, FormSPrefix},
	{"[Grp] Show S01-S03 [1080p]", "S03", 97, CaptureSeason, 1, 15, FormSPrefix},
	{"[Grp] Show S01 Part 2 [1080p]", "S01", 101, CaptureSeason, 0, 11, FormSPrefix},
	{"[Grp] Show S01 Part 2 [1080p]", "Part 2", 101, CaptureSeasonPart, 0, 15, FormWord},
	{"[G] Show - 01.mkv", "01", 105, CaptureAbsolute, 0, 11, FormDash},
	{"[Judas] Some Anime Show 091-123 [1080p][HEVC x265 10bit][Dual-Audio][Multi-Subs]", "123", 113, CaptureAbsolute, 1, 28, FormDash},
	{"[G] Show - 01.mkv", "01", 117, CaptureAbsolute, 0, 11, FormDash},
	{"[Grp] Show S03 - 05 [1080p]", "05", 121, CaptureAbsolute, 1, 17, FormDash},
	{"[0]0X00 (S0", "S0", 125, CaptureSeason, 0, 9, FormSPrefix},
	{"[G] Show - 01.mkv", "01", 129, CaptureAbsolute, 0, 11, FormDash},
	{"[MGS] - Series Title - Episode 02v2 - [D8B6C90D]", "Episode 02", 157, CaptureAbsolute, 0, 23, FormWord},
	{"Show - 101.5 [Grp]", "101.5", 161, CaptureAbsolute, 0, 7, FormDash},
	{"Some Show - 001 [6AFFEF6B]", "001", 169, CaptureAbsolute, 0, 12, FormDash},
	{"Some Show - 001 [6AFFEF6B]", "001", 173, CaptureAbsolute, 0, 12, FormDash},
	{"中文.Show.S01E05E06.720p", "S01", 201, CaptureSeason, 0, 12, FormSPrefix},
	{"中文.Show.S01E05E06.720p", "E05", 201, CaptureEpisode, 0, 15, FormEPrefix},
	{"中文.Show.S01E05E06.720p", "E06", 201, CaptureEpisode, 1, 18, FormEPrefix},
	{"6662 S1-S4", "S1", 221, CaptureSeason, 0, 5, FormSPrefix},
	{"6662 S1-S4", "S4", 221, CaptureSeason, 1, 8, FormSPrefix},
	{"[Grp] Show-1001-1004 [1080p]", "1001", 229, CaptureAbsolute, 0, 11, FormDash},
	{"[Grp] Show-1001-1004 [1080p]", "1004", 229, CaptureAbsolute, 1, 16, FormDash},
	{"Series.S010E16.720p.HDTV.X264-DIMENSION", "S010", 267, CaptureSeason, 0, 7, FormSPrefix},
	{"Series.S010E16.720p.HDTV.X264-DIMENSION", "E16", 267, CaptureEpisode, 0, 11, FormEPrefix},
	{"Series.S010E16-E17.720p.HDTV.X264-DIMENSION", "E17", 267, CaptureEpisode, 1, 15, FormEPrefix},
	{"Show (S01E05) 720p", "S01", 283, CaptureSeason, 0, 6, FormSPrefix},
	{"Show (S01E05) 720p", "E05", 283, CaptureEpisode, 0, 9, FormEPrefix},
	{"Show (S1#05) / Other (S2E01)", "S2", 299, CaptureSeason, 0, 22, FormSPrefix},
	{"Show (S1#05) / Other (S2E01)", "E01", 299, CaptureEpisode, 0, 24, FormEPrefix},
	{"Series.S29E161-E165.PDTV.x264-FQM", "E165", 382, CaptureAbsolute, 0, 15, FormEPrefix},
	{"Show EP01-12", "EP01", 418, CaptureAbsolute, 0, 5, FormEPrefix},
	{"Show EP01-12", "12", 418, CaptureAbsolute, 1, 10, FormDash},
	{"Show EP01-12", "EP01", 422, CaptureAbsolute, 0, 5, FormEPrefix},
	{"Show Episode 07 1080p", "Episode 07", 426, CaptureAbsolute, 0, 5, FormWord},
	{"Show - 01-12", "12", 430, CaptureAbsolute, 1, 10, FormDash},
	{"Show Episode 07 1080p", "Episode 07", 434, CaptureAbsolute, 0, 5, FormWord},
	{"Show [07] [1080p]", "[07", 438, CaptureAbsolute, 0, 5, FormBracket},
	{"Series falls - Temporada 1 [HDTV][Cap.111_120]", "Temporada 1", 442, CaptureSeason, 0, 15, FormWord},
	{"x - 07", "07", 446, CaptureAbsolute, 0, 4, FormDash},
	{"x - 07", "07", 450, CaptureAbsolute, 0, 4, FormDash},
	{"Series.S010E16.720p.HDTV.X264-DIMENSION", "S010", 466, CaptureSeason, 0, 7, FormSPrefix},
	{"Series.S010E16.720p.HDTV.X264-DIMENSION", "E16", 466, CaptureEpisode, 0, 11, FormEPrefix},
	{"Series.S010E16E17.720p.HDTV.X264-DIMENSION", "E17", 466, CaptureEpisode, 1, 14, FormEPrefix},
}

// markerPins is each set's pins. A v4 pin also pins v5's copy of its rule
// when v5 keeps the rule as written, at the copy's line.
var markerPins = map[Set][]markerPin{
	SetSonarrV4: markerPinsV4,
	SetSonarrV5: append(keptPins(markerPinsV4), markerPinsV5...),
}

// keptPins is each v4 pin whose rule v5 keeps with the same pattern and
// options, moved to the line of v5's copy.
func keptPins(pins []markerPin) []markerPin {
	var out []markerPin
	for _, p := range pins {
		i := slices.IndexFunc(sonarrV4Table.reportTitle, func(r pattern) bool { return r.line == p.line })
		if i < 0 {
			continue
		}
		v4 := sonarrV4Table.reportTitle[i]
		if j := slices.IndexFunc(sonarrV5Table.reportTitle, func(r pattern) bool { return r.expr == v4.expr && r.opts == v4.opts }); j >= 0 {
			p.line = sonarrV5Table.reportTitle[j].line
			out = append(out, p)
		}
	}
	return out
}

// TestReadMarkers pins each number's marker and form on its rule's reading.
func TestReadMarkers(t *testing.T) {
	for set, pins := range markerPins {
		t.Run(set.String(), func(t *testing.T) {
			for _, tc := range pins {
				t.Run(tc.marker, func(t *testing.T) {
					if diff := tc.differs(Read(t.Context(), set, tc.name).Readings); diff != "" {
						t.Error(diff)
					}
				})
			}
		})
	}
}

// differs says how a pin's rule reads its number otherwise in rds; "" when
// it reads it as pinned.
func (p markerPin) differs(rds []Reading) string {
	i := slices.IndexFunc(rds, func(rd Reading) bool { return rd.Line == p.line })
	if i < 0 {
		return fmt.Sprintf("%q: rule line %d does not read it", p.name, p.line)
	}
	tok, ok := nthToken(rds[i], p.capture, p.nth)
	if !ok {
		return fmt.Sprintf("%q: no capture %d of kind %d", p.name, p.nth, p.capture)
	}
	want := Span{Origin: OriginGiven, Start: p.at, End: p.at + len(p.marker)}
	if tok.Marker != want || tok.Form != p.form {
		return fmt.Sprintf("%q: marker %+v form %v, want %+v %v", p.name, tok.Marker, tok.Form, want, p.form)
	}
	return ""
}

// TestMarkerSites: every site of every marked rule decides a pin, which
// reads otherwise with that site cut from its rule. Sites of one group are
// cut one at a time.
func TestMarkerSites(t *testing.T) {
	for set, pins := range markerPins {
		t.Run(set.String(), func(t *testing.T) {
			v := unboundedRules(set)
			for i, re := range v.reportTitle {
				for s := range re.sites {
					cut, r := *v, *re
					r.sites = slices.Delete(slices.Clone(re.sites), s, s+1)
					cut.reportTitle = slices.Clone(v.reportTitle)
					cut.reportTitle[i] = &r
					if !slices.ContainsFunc(pins, func(p markerPin) bool { return p.line == re.line && p.differs(readWith(t, &cut, p.name)) != "" }) {
						t.Errorf("rule line %d: no pin decided by site %d (%s)", re.line, s, re.sites[s].group)
					}
				}
			}
		})
	}
}

func readWith(t *testing.T, v *rules, name string) []Reading {
	t.Helper()
	c := newClock(t.Context(), 0)
	ts, ok, err := v.titles(c, name)
	if err != nil || !ok {
		t.Fatalf("%q: no titles, %v", name, err)
	}
	sr, err := v.readRules(c, ts)
	if err != nil {
		t.Fatalf("%q: %v", name, err)
	}
	return sr.Readings
}

func nthToken(rd Reading, c Capture, n int) (Token, bool) {
	for _, tok := range rd.Captures {
		if tok.Capture != c {
			continue
		}
		if n == 0 {
			return tok, true
		}
		n--
	}
	return Token{}, false
}

// TestReadSubgroupTrailing: the first rule's subgroup is reported where it
// is, here after the episode (rule line 179).
func TestReadSubgroupTrailing(t *testing.T) {
	got, rd := mustChoose(t, SetSonarrV4, "Show.Episode.12.[Group]")
	want := Text{Value: "Group", Span: Span{Origin: OriginGiven, Start: 17, End: 22}}
	if rd.Line != 179 || got.Subgroup != want || rd.Info.Subgroup != want {
		t.Errorf("line %d subgroup %+v, info %+v; want line 179 and %+v", rd.Line, got.Subgroup, rd.Info.Subgroup, want)
	}
}

// TestReadTitleRewrittenEmpty: a title RequestInfoRegex deletes whole is
// empty with no offsets (rule line 295 captures [REQ] as the title).
func TestReadTitleRewrittenEmpty(t *testing.T) {
	for _, rd := range Read(t.Context(), SetSonarrV4, "[REQ] S01E05 720p HDTV x264-Grp").Readings {
		if rd.Line == 295 {
			if rd.Title != (Text{Span: Span{Origin: OriginRewritten}}) {
				t.Errorf("title %+v, want empty and rewritten", rd.Title)
			}
			return
		}
	}
	t.Error("no reading from rule line 295")
}

// TestReadCultureRunes: on both lines, a season pack whose release tokens
// hold a rune Sonarr's culture compare ignores, or reads as a letter of
// "special", is refused; one with certified runes reads.
func TestReadCultureRunes(t *testing.T) {
	for _, set := range []Set{SetSonarrV4, SetSonarrV5} {
		t.Run(set.String(), func(t *testing.T) {
			for _, r := range []string{"\u061c", "\u0640", "\u180e", "\u200b"} {
				got := Read(t.Context(), set, "Show.S01.Spe"+r+"cial.720p.HDTV.x264-Grp")
				if got.Outcome != OutcomeRefused || got.Refusal != ReasonRune {
					t.Errorf("U+%04X: outcome %v %v, want refused rune", []rune(r)[0], got.Outcome, got.Refusal)
				}
			}
			for _, name := range []string{"Show.S01.Specia\u1ddd.720p.HDTV.x264-Grp", "Show.S01.Special\ufe0f.720p.HDTV.x264-Grp"} {
				if got := Read(t.Context(), set, name); got.Outcome != OutcomeRefused || got.Refusal != ReasonRune {
					t.Errorf("%q: outcome %v %v, want refused rune", name, got.Outcome, got.Refusal)
				}
			}
			if got := Read(t.Context(), set, "Show.S01.720p.HDTV.x264-Grp\t\u1de4pecial"); got.Outcome != OutcomeRefused || got.Refusal != ReasonRune {
				t.Errorf("a combining s after a tab: outcome %v %v, want refused rune", got.Outcome, got.Refusal)
			}
			_, rd := mustChoose(t, set, "Show.S01.Special.720p.HDTV.x264-Grp")
			if !rd.Info.Special || rd.Info.FullSeason {
				t.Errorf("special %v full season %v, want a special", rd.Info.Special, rd.Info.FullSeason)
			}
			_, rd = mustChoose(t, set, "[Grp] \u9032\u6483\u306e\u5de8\u4eba S01 [1080p]")
			if !rd.Info.FullSeason {
				t.Errorf("full season %v, want a season pack", rd.Info.FullSeason)
			}
		})
	}
}

// TestReplaceAllCap: the six-digit date rewrite refuses a text it grows past
// maxWorkingRunes, as every other rewrite does.
func TestReplaceAllCap(t *testing.T) {
	grow := func(b *builder, occ text) {
		b.insert([]rune("20"))
		b.copy(occ, 0, occ.len())
	}
	in := newText(strings.Repeat("123456 ", maxWorkingRunes/7))
	if _, err := replaceAll(in, []rune("123456"), grow); !errors.Is(err, errLength) {
		t.Errorf("err %v, want errLength", err)
	}
	if out, err := replaceAll(newText("a 123456"), []rune("123456"), grow); err != nil || out.String() != "a 20123456" {
		t.Errorf("got %q, %v; want a 20123456", out.String(), err)
	}
}

// cancelAt is a context that reads as canceled from a given time on. The
// engine calls below run past their match timeout, which is longer, so the
// check before a call sees a live context and the check after it a canceled
// one, however often either check reads Err.
type cancelAt struct {
	context.Context
	at      time.Time
	sawLive bool
}

func (c *cancelAt) Err() error {
	if time.Now().Before(c.at) {
		c.sawLive = true
		return nil
	}
	return context.Canceled
}

// TestMatchTimeoutCanceled: a caller cancel seen after an engine call that
// timed out reads as canceled, not as the budget: in first, in the first
// call of matches, and in its call for the next match.
func TestMatchTimeoutCanceled(t *testing.T) {
	const timeout = 100 * time.Millisecond
	re, err := compile(&pattern{expr: `b|(a+)+$`}, timeout)
	if err != nil {
		t.Fatal(err)
	}
	stuck := newText(strings.Repeat("a", 40) + "!")
	next := newText("b" + strings.Repeat("a", 40) + "!")
	for name, call := range map[string]func(*clock) error{
		"first":         func(c *clock) error { _, _, err := c.first(re, stuck); return err },
		"matches first": func(c *clock) error { _, err := c.matches(re, stuck); return err },
		"matches next":  func(c *clock) error { _, err := c.matches(re, next); return err },
	} {
		t.Run(name, func(t *testing.T) {
			if err := call(newClock(t.Context(), 0)); !errors.Is(err, errBudget) {
				t.Fatalf("no cancel: err %v, want the engine's timeout as errBudget", err)
			}
			ctx := &cancelAt{Context: t.Context(), at: time.Now().Add(timeout / 2)}
			err := call(newClock(ctx, 0))
			if !ctx.sawLive {
				t.Fatal("the context was canceled before the engine call")
			}
			if !errors.Is(err, errCanceled) {
				t.Errorf("late cancel: err %v, want errCanceled", err)
			}
		})
	}
}
