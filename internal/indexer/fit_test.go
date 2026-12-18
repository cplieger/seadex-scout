package indexer

import "testing"

// TestWantedOf: the census markers name their placement, and renderToken
// writes it back in the one canonical form; a form it cannot write names
// none.
func TestWantedOf(t *testing.T) {
	tests := []struct {
		marker string
		token  string
		want   wanted
		ok     bool
	}{
		{"S01", "S01", wanted{kind: wantSeason, season: 1}, true},
		{"S1", "S01", wanted{kind: wantSeason, season: 1}, true},
		{"S01E05", "S01E05", wanted{kind: wantEpisodes, season: 1, first: 5, last: 5}, true},
		{"S00E07", "S00E07", wanted{kind: wantEpisodes, season: 0, first: 7, last: 7}, true},
		{"S01E05V2", "S01E05", wanted{kind: wantEpisodes, season: 1, first: 5, last: 5}, true},
		{"S01E05-E06", "S01E05-E06", wanted{kind: wantEpisodes, season: 1, first: 5, last: 6}, true},
		{"S01E05-06", "S01E05-E06", wanted{kind: wantEpisodes, season: 1, first: 5, last: 6}, true},
		{"- 05", "- 05", wanted{kind: wantAbsolute, first: 5, last: 5}, true},
		{"- 123v2", "- 123", wanted{kind: wantAbsolute, first: 123, last: 123}, true},
		{"- 1234", "", wanted{}, false},
		{"S01E06-E05", "", wanted{}, false},
		{"", "", wanted{}, false},
		{"S01 extra", "", wanted{}, false},
	}
	for _, tt := range tests {
		t.Run(tt.marker, func(t *testing.T) {
			got, ok := wantedOf(tt.marker)
			if got != tt.want || ok != tt.ok {
				t.Errorf("wantedOf(%q) = %+v, %v, want %+v, %v", tt.marker, got, ok, tt.want, tt.ok)
			}
			if tok := renderToken(got); ok && tok != tt.token {
				t.Errorf("renderToken(%+v) = %q, want %q", got, tok, tt.token)
			}
		})
	}
}

// TestPlacedAs: a written title passes only when both Sonarr lines read
// exactly the placement it was built for, its token where it was written,
// after the series it names.
func TestPlacedAs(t *testing.T) {
	keys := func(show string) [2]string {
		t.Helper()
		k, ok := showKeys(show)
		if !ok {
			t.Fatalf("showKeys(%q) refused", show)
		}
		return k
	}
	season1 := wanted{kind: wantSeason, season: 1}
	tests := []struct {
		name, title, show string
		w                 wanted
		at                int
		want              bool
	}{
		{"a whole season", "Show S01 1080p BluRay [Grp]", "Show", season1, 5, true},
		{"another series", "Show S01 1080p BluRay [Grp]", "Other Show", season1, 5, false},
		{"another season", "Show S01 1080p BluRay [Grp]", "Show", wanted{kind: wantSeason, season: 2}, 5, false},
		{"the token elsewhere", "Show S01 1080p BluRay [Grp]", "Show", season1, 6, false},
		{"a number in the show title", "Mob Psycho 100 S01 1080p [Grp]", "Mob Psycho 100", season1, 15, true},
		{"one episode", "Show S01E05 1080p [Grp]", "Show", wanted{kind: wantEpisodes, season: 1, first: 5, last: 5}, 5, true},
		{"an absolute number", "Show - 05 1080p [Grp]", "Show", wanted{kind: wantAbsolute, first: 5, last: 5}, 5, true},
		{"rows 1917 and 2478: the series key drops the period", "The Disastrous Life of Saiki K. S00E02 1080p WEB-DL [G]",
			"The Disastrous Life of Saiki K.", wanted{kind: wantEpisodes, season: 0, first: 2, last: 2}, 32, true},
		{"row 2041: a possible special", "Show S02E00 Cut - S01 (1080p)", "Show", wanted{kind: wantEpisodes, season: 2}, 5, false},
		{"a season's extras", "Show S01 1080p EXTRAS", "Show", season1, 5, false},
		{"a second token after the first", "Show S01 x] S02E05 [y 1080p", "Show", season1, 5, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			r := readTitle(t.Context(), tt.title)
			if got := r.placedAs(tt.w, tt.at, keys(tt.show)); got != tt.want {
				t.Errorf("placedAs(%q, %+v at %d, %q) = %v, want %v: %+v", tt.title, tt.w, tt.at, tt.show, got, tt.want, r)
			}
		})
	}
}

// TestUnplaced: a bare title is approved only when neither Sonarr line
// places it and each line that reads it names the show.
func TestUnplaced(t *testing.T) {
	tests := []struct {
		name, title, show string
		want              bool
	}{
		{"read by neither line as a placement", "Show [Grp]", "Show", true},
		{"row 2024: v5 reads another series", "Show 1080p [Grp]", "Show", false},
		{"row 3149: an absolute number", "Mob Psycho 100 1080p [Grp]", "Mob Psycho 100", false},
		{"row 2227: S20E16", "Kizumonogatari 2016 1080p [G]", "Kizumonogatari", false},
		{"row 3208: a special on v5", "[Grp] Show Ovation [1080p]", "Show", false},
		{"invalid UTF-8", "Show \xff [Grp]", "Show", false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			keys, ok := showKeys(tt.show)
			if !ok {
				t.Fatalf("showKeys(%q) refused", tt.show)
			}
			r := readTitle(t.Context(), tt.title)
			if got := r.unplaced(keys); got != tt.want {
				t.Errorf("unplaced(%q, %q) = %v, want %v: %+v", tt.title, tt.show, got, tt.want, r)
			}
		})
	}
}
