package indexer

import "testing"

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
		{"one episode", "Show S01E05 1080p [Grp]",
			both(lineRead{key: "show", read: true, kind: placeEpisodes, season: 1, first: 5, last: 5, tokenStart: 5, tokenEnd: 11, seriesEnd: 4})},
		{"an episode range", "Show S01E01-E12 1080p [Grp]",
			both(lineRead{key: "show", read: true, kind: placeEpisodes, season: 1, first: 1, last: 12, tokenStart: 5, tokenEnd: 15, seriesEnd: 4})},
		{"an absolute number, the dash form's marker the number alone", "Show - 05 1080p [Grp]",
			both(lineRead{key: "show", read: true, kind: placeAbsolute, first: 5, last: 5, tokenStart: 7, tokenEnd: 9, seriesEnd: 4})},
		{"a season's extras", "Show S01 1080p EXTRAS", both(lineRead{
			key: "show", read: true, kind: placeSeason, season: 1, tokenStart: 5, tokenEnd: 8, seriesEnd: 4, marker: true})},
		{"row 3149: a bare title Sonarr reads an absolute number in", "Mob Psycho 100 1080p [Grp]",
			both(lineRead{key: "mobpsycho", read: true, kind: placeAbsolute, first: 100, last: 100, tokenStart: 11, tokenEnd: 14, seriesEnd: 10})},
		{"row 2227: a bare title Sonarr reads S20E16 in", "Kizumonogatari 2016 1080p [G]",
			both(lineRead{key: "kizumonogatari", read: true, kind: placeEpisodes, season: 20, first: 16, last: 16, tokenStart: 15, tokenEnd: 19, seriesEnd: 14})},
		{"row 3208: no reading on v4, a special on v5", "[Grp] Show Ovation [1080p]",
			[2]lineRead{{}, {key: "show", read: true, kind: placeOther, seriesStart: 6, seriesEnd: 10, marker: true}}},
		{"row 2024: no reading on v4, v5's season title of another series", "Show 1080p [Grp]",
			[2]lineRead{{}, {key: "show1080p", read: true, kind: placeNone, seriesEnd: 10}}},
		{"row 2041: S02E00, a possible special", "Show S02E00 Cut - S01 (1080p)",
			both(lineRead{key: "show", read: true, kind: placeEpisodes, season: 2, tokenStart: 5, tokenEnd: 11, seriesEnd: 4, marker: true, strayNumber: true})},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := readTitle(t.Context(), tt.title)
			if !got.ok {
				t.Fatalf("readTitle(%q) could not read it", tt.title)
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
			if !got.ok || got.lines[i].kind != placeOther {
				t.Errorf("%s reads it as %+v, want placeOther", set, got.lines[i])
			}
		}
	})
	t.Run("invalid UTF-8 cannot be read", func(t *testing.T) {
		if got := readTitle(t.Context(), "Show \xff S01 1080p"); got.ok {
			t.Errorf("readTitle read invalid UTF-8: %+v", got)
		}
	})
	t.Run("a show title's key on each line", func(t *testing.T) {
		keys, ok := showKeys("The Disastrous Life of Saiki K.")
		if !ok || keys != [2]string{"thedisastrouslifesaikik", "thedisastrouslifesaikik"} {
			t.Errorf("showKeys = %q, %v, want thedisastrouslifesaikik on both lines", keys, ok)
		}
	})
}
