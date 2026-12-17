package payload

import (
	"os"
	"strconv"
	"strings"
	"testing"
)

// TestReadTitleAgreesWithSonarr: ReadTitle reads every title of
// testdata/sonarr-titles.tsv with the kind, seasons and episode numbers
// Sonarr's own rule table gives it (the file's header names its source).
func TestReadTitleAgreesWithSonarr(t *testing.T) {
	data, err := os.ReadFile("testdata/sonarr-titles.tsv")
	if err != nil {
		t.Fatal(err)
	}
	kinds := map[string]TitleKind{
		"episodes": TitleEpisodes, "absolute": TitleAbsolute, "full-season": TitleFullSeason,
		"partial-season": TitlePartialSeason, "multi-season": TitleMultiSeason,
		"season-extra": TitleSeasonExtra, "special": TitleSpecial, "unparsed": TitleUnparsed,
	}
	rows := 0
	for line := range strings.Lines(string(data)) {
		if strings.HasPrefix(line, "#") {
			continue
		}
		f := strings.Split(strings.TrimSuffix(line, "\n"), "\t")
		if len(f) != 6 {
			t.Fatalf("row %q has %d columns, want 6", line, len(f))
		}
		kind, ok := kinds[f[1]]
		if !ok {
			t.Fatalf("row %q: unknown kind %q", f[0], f[1])
		}
		want := Placement{Kind: kind}
		want.Season, want.LastSeason = listBounds(t, f[2])
		switch kind {
		case TitleEpisodes:
			want.First, want.Last = listBounds(t, f[3])
		case TitleAbsolute:
			want.First, want.Last = listBounds(t, f[4])
		}
		got := ReadTitle(f[0])
		if got.Placement != want {
			t.Errorf("ReadTitle(%q) = %+v, want %+v (Sonarr, Parser.cs:%s)", f[0], got.Placement, want, f[5])
		}
		rows++
	}
	if rows < 150 {
		t.Errorf("read %d rows, want the whole corpus", rows)
	}
}

func listBounds(t *testing.T, list string) (first, last int) {
	t.Helper()
	if list == "" {
		return 0, 0
	}
	parts := strings.Split(list, ",")
	first, err := strconv.Atoi(parts[0])
	if err != nil {
		t.Fatal(err)
	}
	last, err = strconv.Atoi(parts[len(parts)-1])
	if err != nil {
		t.Fatal(err)
	}
	return first, last
}

// TestReadTitleSpan pins the token span in the title as given: the season
// word and number without the brackets around them, the whole episode or
// absolute run, a token that spans removed quality noise, and offsets past
// multibyte text and a 【】 bracket.
func TestReadTitleSpan(t *testing.T) {
	for _, tc := range []struct{ title, token string }{
		{"[Grp] Show [S01][1080p]", "S01"},
		{"[Grp] Show (Season 2) [1080p]", "Season 2"},
		{"Show Season 2", "Season 2"},
		{"Show - S01 [1080p][x265]-GRP", "S01"},
		{"Show S01E01-E12", "S01E01-E12"},
		{"[Grp] Show - 01-12 [1080p]", "01-12"},
		{"[Grp] Show - 01 ~ 12 [1080p]", "01 ~ 12"},
		{"Show S01 1080p 05", "S01"},
		{"Show - S01 05", "S01 05"},
		{"進撃の巨人 - 07 [1080p]", "07"},
		{"【Grp】 進撃の巨人 S01E05 [1080p]", "S01E05"},
		{"[Grp] Show S01 1080p Special", "S01"},
	} {
		got := ReadTitle(tc.title)
		if got.Kind == TitleUnparsed || tc.title[got.Start:got.End] != tc.token {
			t.Errorf("ReadTitle(%q) token = %q (%+v), want %q", tc.title, tc.title[got.Start:got.End], got, tc.token)
		}
	}
}

// TestReadTitleSonarrPrecedence pins the readings that depend on the rule
// order rather than on one pattern: a [SubGroup] title reaches the anime rules
// first, so the same separated season and episode is a full season with a
// group and an episode without one, and a range read backwards falls through
// to the next rule.
func TestReadTitleSonarrPrecedence(t *testing.T) {
	for _, tc := range []struct {
		title string
		want  Placement
	}{
		{"[Grp] Show S01 - E02 [1080p]", Placement{Kind: TitleFullSeason, Season: 1, LastSeason: 1}},
		{"Show - S01 - E02 [1080p]", Placement{Kind: TitleEpisodes, Season: 1, LastSeason: 1, First: 2, Last: 2}},
		{"[Grp] Show S01Remastered [1080p]", Placement{Kind: TitleFullSeason, Season: 1, LastSeason: 1}},
		{"Show S01Remastered 1080p", Placement{}},
		{"Show - S01E09-E03", Placement{Kind: TitleEpisodes, Season: 1, LastSeason: 1, First: 9, Last: 9}},
		{"[Grp] Show - 12 ~ 01 [1080p]", Placement{Kind: TitleAbsolute, First: 12, Last: 12}},
		{"Mob Psycho 100 S01 1080p", Placement{Kind: TitleFullSeason, Season: 1, LastSeason: 1}},
	} {
		if got := ReadTitle(tc.title); got.Placement != tc.want {
			t.Errorf("ReadTitle(%q) = %+v, want %+v", tc.title, got.Placement, tc.want)
		}
	}
}
